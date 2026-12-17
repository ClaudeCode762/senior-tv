package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// HDMI-CEC über cec-ctl (Paket v4l-utils):
//   - Senior-TV meldet sich als Wiedergabegerät „Senior-TV“ am Fernseher an
//   - Tasten der TV-Fernbedienung (USER_CONTROL_PRESSED) werden wie USB-Tasten behandelt
//     (Keymap-Codes "cec_XX", im Webinterface anlernbar)
//   - Fernseher aus (STANDBY) → Stream stoppen; Fernseher an → weiterspielen und
//     als aktive Quelle melden, damit der TV die Tasten an uns schickt
//
// Der Monitor-Modus braucht CAP_NET_ADMIN (im systemd-Dienst als AmbientCapability gesetzt).

type CEC struct {
	app    *App
	dev    string
	mu     sync.Mutex
	status CECStatus

	lastCode string
	lastAt   time.Time
	relTimer *time.Timer
}

// armRelease emits a release for code unless the TV repeats the press soon.
// Not every TV sends "User Control Released", but all repeat a held key.
func (c *CEC) armRelease(code string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.relTimer != nil {
		c.relTimer.Stop()
	}
	c.relTimer = time.AfterFunc(700*time.Millisecond, func() {
		c.app.tv.HandleKey(KeyEvent{Code: code, Release: true})
	})
}

type CECStatus struct {
	Available bool   `json:"available"` // /dev/cec* und cec-ctl vorhanden
	Device    string `json:"device"`
	PhysAddr  string `json:"phys_addr"` // z. B. 1.0.0.0 (f.f.f.f = kein HDMI-Kabel/TV)
	TVPower   string `json:"tv_power"`  // on | standby | unknown
	TVName    string `json:"tv_name"`
	LastKey   string `json:"last_key"`
	Error     string `json:"error,omitempty"`
}

func NewCEC(app *App) *CEC {
	return &CEC{app: app}
}

func (c *CEC) Status() CECStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

func (c *CEC) setStatus(fn func(s *CECStatus)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fn(&c.status)
}

func findCECDevice() string {
	devs, _ := filepath.Glob("/dev/cec*")
	if len(devs) == 0 {
		return ""
	}
	return devs[0]
}

func (c *CEC) ctl(timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "cec-ctl", append([]string{"-d", c.dev}, args...)...).CombinedOutput()
	return string(out), err
}

// Run configures the adapter and processes CEC messages. Never returns.
func (c *CEC) Run() {
	if _, err := exec.LookPath("cec-ctl"); err != nil {
		return
	}
	for {
		if !c.app.tv.Config().CECEnabled {
			c.setStatus(func(s *CECStatus) { *s = CECStatus{} })
			time.Sleep(10 * time.Second)
			continue
		}
		c.dev = findCECDevice()
		if c.dev == "" {
			c.setStatus(func(s *CECStatus) { *s = CECStatus{} })
			time.Sleep(30 * time.Second)
			continue
		}
		c.setStatus(func(s *CECStatus) { s.Available, s.Device, s.Error = true, c.dev, "" })
		if err := c.configure(); err != nil {
			c.setStatus(func(s *CECStatus) { s.Error = err.Error() })
			time.Sleep(30 * time.Second)
			continue
		}
		stop := make(chan struct{})
		go c.pollPower(stop)
		err := c.monitor()
		close(stop)
		if err != nil {
			c.setStatus(func(s *CECStatus) { s.Error = err.Error() })
		}
		time.Sleep(5 * time.Second)
	}
}

func (c *CEC) configure() error {
	// --no-rc-passthrough: Tasten nur über den Monitor auswerten (sonst doppelt über evdev)
	out, err := c.ctl(15*time.Second, "--playback", "--osd-name", "Senior-TV", "--no-rc-passthrough")
	if err != nil {
		return fmt.Errorf("CEC-Einrichtung fehlgeschlagen: %s", strings.TrimSpace(lastLine(out)))
	}
	pa := parsePhysAddr(out)
	c.setStatus(func(s *CECStatus) { s.PhysAddr = pa })
	if name, err := c.ctl(5*time.Second, "--to", "0", "--give-osd-name"); err == nil {
		if m := reOSDName.FindStringSubmatch(name); m != nil {
			c.setStatus(func(s *CECStatus) { s.TVName = m[1] })
		}
	}
	c.app.log.Add("HDMI-CEC aktiv (Adresse " + pa + ")")
	return nil
}

var (
	rePhys    = regexp.MustCompile(`Physical Address\s*:\s*([0-9a-f]\.[0-9a-f]\.[0-9a-f]\.[0-9a-f])`)
	reOSDName = regexp.MustCompile(`name:\s*(.+)`)
	reHeader  = regexp.MustCompile(`^Received from .*\((\d+) to (\d+)\):\s*([A-Z_]+)\s*\(0x([0-9a-f]{2})\)`)
	reUICmd   = regexp.MustCompile(`ui-cmd:\s*.*\(0x([0-9a-f]{2})\)`)
	rePwr     = regexp.MustCompile(`pwr-state:\s*([a-z-]+)`)
	rePathArg = regexp.MustCompile(`phys-addr:\s*([0-9a-f]\.[0-9a-f]\.[0-9a-f]\.[0-9a-f])`)
)

func parsePhysAddr(out string) string {
	if m := rePhys.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}

// cecMsg is one received message from the cec-ctl monitor output.
type cecMsg struct {
	From, To int
	Name     string
	Opcode   int
	Args     []string
}

// parseCECMonitor reads cec-ctl --monitor output and emits complete messages.
func parseCECMonitor(sc *bufio.Scanner, emit func(cecMsg)) {
	var cur *cecMsg
	flush := func() {
		if cur != nil {
			emit(*cur)
			cur = nil
		}
	}
	for sc.Scan() {
		line := sc.Text()
		if m := reHeader.FindStringSubmatch(line); m != nil {
			flush()
			from, _ := strconv.Atoi(m[1])
			to, _ := strconv.Atoi(m[2])
			op, _ := strconv.ParseInt(m[4], 16, 32)
			cur = &cecMsg{From: from, To: to, Name: m[3], Opcode: int(op)}
			continue
		}
		if cur != nil && (strings.HasPrefix(line, "\t") || strings.HasPrefix(line, " ")) {
			cur.Args = append(cur.Args, strings.TrimSpace(line))
			continue
		}
		flush()
	}
	flush()
}

func (c *CEC) monitor() error {
	cmd := exec.Command("cec-ctl", "-d", c.dev, "--monitor")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	sc := bufio.NewScanner(out)
	parseCECMonitor(sc, c.handle)
	return cmd.Wait()
}

const (
	cecUserControlPressed = 0x44
	cecUserControlRelease = 0x45
	cecStandby            = 0x36
	cecRequestActiveSrc   = 0x85
	cecSetStreamPath      = 0x86
	cecRoutingChange      = 0x80
	cecReportPowerStatus  = 0x90
	cecImageViewOn        = 0x04
	cecTextViewOn         = 0x0d
)

func (c *CEC) handle(m cecMsg) {
	cfg := c.app.tv.Config()
	if m.From != 0 { // nur Nachrichten vom Fernseher
		return
	}
	switch m.Opcode {
	case cecUserControlRelease:
		c.mu.Lock()
		code := c.lastCode
		if c.relTimer != nil {
			c.relTimer.Stop()
		}
		c.mu.Unlock()
		if code != "" {
			c.app.tv.HandleKey(KeyEvent{Code: code, Release: true})
		}
	case cecStandby:
		c.setStatus(func(s *CECStatus) { s.TVPower = "standby" })
		if cfg.CECStandby {
			c.app.tv.CECStandby()
		}
	case cecUserControlPressed:
		c.tvOn()
		for _, a := range m.Args {
			if u := reUICmd.FindStringSubmatch(a); u != nil {
				code := "cec_" + u[1]
				c.mu.Lock()
				repeat := code == c.lastCode && time.Since(c.lastAt) < 600*time.Millisecond
				c.lastCode, c.lastAt = code, time.Now()
				c.status.LastKey = code
				c.mu.Unlock()
				if cfg.CECKeys {
					c.app.tv.HandleKey(KeyEvent{Code: code, Repeat: repeat})
					c.armRelease(code)
				}
			}
		}
	case cecRequestActiveSrc, cecRoutingChange, cecImageViewOn, cecTextViewOn:
		c.tvOn()
	case cecSetStreamPath:
		c.tvOn()
		for _, a := range m.Args {
			if p := rePathArg.FindStringSubmatch(a); p != nil && p[1] == c.Status().PhysAddr {
				c.announce()
			}
		}
	case cecReportPowerStatus:
		for _, a := range m.Args {
			if p := rePwr.FindStringSubmatch(a); p != nil {
				c.powerState(p[1])
			}
		}
	}
}

func (c *CEC) tvOn() { c.powerState("on") }

func (c *CEC) powerState(state string) {
	if strings.HasPrefix(state, "to-on") {
		state = "on"
	}
	if strings.HasPrefix(state, "to-standby") {
		state = "standby"
	}
	prev := c.Status().TVPower
	c.setStatus(func(s *CECStatus) { s.TVPower = state })
	switch {
	case state == "on" && prev != "on":
		c.app.tv.CECWake()
		c.announce()
	case state == "standby" && prev != "standby" && c.app.tv.Config().CECStandby:
		c.app.tv.CECStandby()
	}
}

// TogglePower switches the TV on or to standby (power key on the remote).
// Without CEC only playback is paused/resumed. Never shuts down the device.
func (c *CEC) TogglePower() {
	st := c.Status()
	cfg := c.app.tv.Config()
	usable := st.Available && cfg.CECEnabled && st.PhysAddr != "" && st.PhysAddr != "f.f.f.f"
	if st.TVPower == "on" || (!usable && !c.app.tv.TVOff()) {
		c.app.log.Add("Ein/Aus-Taste: Fernseher aus")
		if usable {
			go func() { _, _ = c.ctl(5*time.Second, "--to", "0", "--standby") }()
			c.setStatus(func(s *CECStatus) { s.TVPower = "standby" })
		}
		c.app.tv.CECStandby()
		return
	}
	c.app.log.Add("Ein/Aus-Taste: Fernseher an")
	if usable {
		go func() {
			_, _ = c.ctl(5*time.Second, "--to", "0", "--image-view-on")
			c.announce()
		}()
		c.setStatus(func(s *CECStatus) { s.TVPower = "on" })
	}
	c.app.tv.CECWake()
}

// announce tells the TV that we are the active source (so it forwards remote keys).
func (c *CEC) announce() {
	pa := c.Status().PhysAddr
	if pa == "" || pa == "f.f.f.f" {
		return
	}
	go func() {
		_, _ = c.ctl(5*time.Second, "--to", "15", "--active-source", "phys-addr="+pa)
	}()
}

// pollPower asks the TV for its power state (many TVs don't announce standby/on).
func (c *CEC) pollPower(stop chan struct{}) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		out, err := c.ctl(5*time.Second, "--to", "0", "--give-device-power-status")
		if err == nil {
			if p := rePwr.FindStringSubmatch(out); p != nil {
				c.powerState(p[1])
			}
		}
		select {
		case <-stop:
			return
		case <-t.C:
		}
	}
}

// CEC-Tastencodes (UI Command) → Aktionen
func defaultCECKeymap(k map[string]string) {
	set := func(a string, codes ...int) {
		for _, c := range codes {
			k[fmt.Sprintf("cec_%02x", c)] = a
		}
	}
	set("info", 0x00, 0x35) // Select/OK, Display Information
	set("next", 0x01, 0x30) // Up, Channel Up
	set("prev", 0x02, 0x31) // Down, Channel Down
	set("vol_down", 0x03)   // Left
	set("vol_up", 0x04)     // Right
	set("back", 0x0d, 0x32) // Exit, Previous Channel
	for d := 0; d <= 9; d++ {
		set(strconv.Itoa(d), 0x20+d)
	}
}
