package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Bluetooth pairs Bluetooth remotes, keyboards and gamepads via bluetoothctl.
// Paired HID devices appear as /dev/input/event* and are handled by Input.
type Bluetooth struct {
	mu   sync.Mutex
	busy bool
}

type BTDevice struct {
	MAC       string `json:"mac"`
	Name      string `json:"name"`
	Icon      string `json:"icon"` // input-keyboard, input-gaming, …
	Paired    bool   `json:"paired"`
	Connected bool   `json:"connected"`
	Trusted   bool   `json:"trusted"`
	RSSI      int    `json:"rssi,omitempty"`
}

type BTStatus struct {
	Available bool       `json:"available"` // Adapter + bluetoothctl vorhanden
	Powered   bool       `json:"powered"`
	Busy      bool       `json:"busy"`
	Devices   []BTDevice `json:"devices"` // gekoppelte Geräte
}

var reMAC = regexp.MustCompile(`^[0-9A-F]{2}(:[0-9A-F]{2}){5}$`)

func validMAC(s string) (string, bool) {
	s = strings.ToUpper(strings.TrimSpace(s))
	return s, reMAC.MatchString(s)
}

func btctl(timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "bluetoothctl", args...).CombinedOutput()
	return stripANSI(string(out)), err
}

var reANSI = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]|\x01|\x02|\r`)

func stripANSI(s string) string { return reANSI.ReplaceAllString(s, "") }

// parseBTDevices parses "Device AA:BB:… Name" lines.
func parseBTDevices(out string) []BTDevice {
	var list []BTDevice
	seen := map[string]bool{}
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if i := strings.Index(l, "Device "); i >= 0 {
			l = l[i+len("Device "):]
		} else {
			continue
		}
		mac, name, _ := strings.Cut(l, " ")
		mac, ok := validMAC(mac)
		if !ok || seen[mac] {
			continue
		}
		seen[mac] = true
		list = append(list, BTDevice{MAC: mac, Name: strings.TrimSpace(name)})
	}
	return list
}

// parseBTInfo fills d from "bluetoothctl info" output.
func parseBTInfo(d *BTDevice, out string) {
	for _, l := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(l), ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch k {
		case "Name", "Alias":
			if d.Name == "" || d.Name == strings.ReplaceAll(d.MAC, ":", "-") || k == "Name" {
				d.Name = v
			}
		case "Icon":
			d.Icon = v
		case "Paired":
			d.Paired = v == "yes"
		case "Connected":
			d.Connected = v == "yes"
		case "Trusted":
			d.Trusted = v == "yes"
		case "RSSI":
			fmt.Sscanf(v, "%d", &d.RSSI)
			if strings.Contains(v, "(") { // "0xffffffc4 (-60)"
				if i := strings.Index(v, "("); i >= 0 {
					fmt.Sscanf(v[i+1:], "%d", &d.RSSI)
				}
			}
		}
	}
}

func btAvailable() bool {
	if _, err := exec.LookPath("bluetoothctl"); err != nil {
		return false
	}
	out, err := btctl(5*time.Second, "list")
	return err == nil && strings.Contains(out, "Controller ")
}

func (b *Bluetooth) Status() BTStatus {
	st := BTStatus{Available: btAvailable()}
	b.mu.Lock()
	st.Busy = b.busy
	b.mu.Unlock()
	if !st.Available {
		return st
	}
	if out, err := btctl(5*time.Second, "show"); err == nil {
		st.Powered = strings.Contains(out, "Powered: yes")
	}
	out, _ := btctl(5*time.Second, "devices", "Paired")
	if !strings.Contains(out, "Device ") {
		out, _ = btctl(5*time.Second, "paired-devices") // ältere BlueZ-Versionen
	}
	for _, d := range parseBTDevices(out) {
		if info, err := btctl(5*time.Second, "info", d.MAC); err == nil {
			parseBTInfo(&d, info)
		}
		st.Devices = append(st.Devices, d)
	}
	return st
}

func (b *Bluetooth) begin() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.busy {
		return fmt.Errorf("Bluetooth ist gerade beschäftigt – bitte kurz warten")
	}
	b.busy = true
	return nil
}

func (b *Bluetooth) end() {
	b.mu.Lock()
	b.busy = false
	b.mu.Unlock()
}

func btPowerOn() {
	_ = exec.Command("rfkill", "unblock", "bluetooth").Run()
	_, _ = btctl(5*time.Second, "power", "on")
}

// Scan searches for nearby devices for d and returns the unpaired ones,
// input devices (remotes, keyboards, gamepads) first.
func (b *Bluetooth) Scan(d time.Duration) ([]BTDevice, error) {
	if err := b.begin(); err != nil {
		return nil, err
	}
	defer b.end()
	btPowerOn()
	secs := int(d / time.Second)
	_, _ = btctl(d+10*time.Second, "--timeout", fmt.Sprint(secs), "scan", "on")
	out, err := btctl(5*time.Second, "devices")
	if err != nil {
		return nil, fmt.Errorf("bluetoothctl: %v", err)
	}
	var list []BTDevice
	for _, dev := range parseBTDevices(out) {
		if info, err := btctl(5*time.Second, "info", dev.MAC); err == nil {
			parseBTInfo(&dev, info)
		}
		if dev.Paired {
			continue
		}
		list = append(list, dev)
	}
	sort.SliceStable(list, func(i, j int) bool {
		ii, ij := strings.HasPrefix(list[i].Icon, "input-"), strings.HasPrefix(list[j].Icon, "input-")
		if ii != ij {
			return ii
		}
		ni, nj := list[i].Name != "" && !reMAC.MatchString(strings.ReplaceAll(list[i].Name, "-", ":")),
			list[j].Name != "" && !reMAC.MatchString(strings.ReplaceAll(list[j].Name, "-", ":"))
		if ni != nj {
			return ni
		}
		return list[i].RSSI > list[j].RSSI
	})
	return list, nil
}

// btSession drives an interactive bluetoothctl (needed for pairing: the
// agent must stay registered while the device pairs).
type btSession struct {
	cmd   *exec.Cmd
	in    io.WriteCloser
	lines chan string
}

func newBTSession() (*btSession, error) {
	cmd := exec.Command("bluetoothctl")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	s := &btSession{cmd: cmd, in: in, lines: make(chan string, 256)}
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			select {
			case s.lines <- stripANSI(sc.Text()):
			default:
			}
		}
		close(s.lines)
	}()
	return s, nil
}

func (s *btSession) send(cmd string) { _, _ = io.WriteString(s.in, cmd+"\n") }

// wait returns the first line containing one of ok (true) or fail (false).
func (s *btSession) wait(timeout time.Duration, ok, fail []string) (bool, string) {
	t := time.After(timeout)
	for {
		select {
		case l, open := <-s.lines:
			if !open {
				return false, "bluetoothctl beendet"
			}
			for _, k := range ok {
				if strings.Contains(l, k) {
					return true, l
				}
			}
			for _, k := range fail {
				if strings.Contains(l, k) {
					return false, strings.TrimSpace(l)
				}
			}
		case <-t:
			return false, "Zeitüberschreitung"
		}
	}
}

func (s *btSession) close() {
	s.send("quit")
	done := make(chan struct{})
	go func() { _ = s.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = s.cmd.Process.Kill()
	}
}

// Pair pairs, trusts (auto-reconnect) and connects a device.
func (b *Bluetooth) Pair(mac string) error {
	mac, ok := validMAC(mac)
	if !ok {
		return fmt.Errorf("ungültige Geräteadresse")
	}
	if err := b.begin(); err != nil {
		return err
	}
	defer b.end()
	btPowerOn()
	s, err := newBTSession()
	if err != nil {
		return fmt.Errorf("bluetoothctl: %v", err)
	}
	defer s.close()
	s.send("agent NoInputNoOutput")
	s.send("default-agent")
	s.send("pairable on")
	s.send("scan on") // Gerät muss sichtbar sein
	s.wait(4*time.Second, []string{mac}, nil)
	s.send("pair " + mac)
	if ok, msg := s.wait(40*time.Second,
		[]string{"Pairing successful", "AlreadyExists", "Paired: yes"},
		[]string{"Failed to pair", "not available", "AuthenticationFailed", "ConnectionAttemptFailed"}); !ok {
		s.send("scan off")
		return fmt.Errorf("Koppeln fehlgeschlagen: %s – Gerät in den Kopplungsmodus versetzen und erneut versuchen", msg)
	}
	s.send("scan off")
	s.send("trust " + mac)
	s.wait(5*time.Second, []string{"trust succeeded", "Trusted: yes"}, []string{"Failed"})
	s.send("connect " + mac)
	if ok, msg := s.wait(20*time.Second,
		[]string{"Connection successful", "Connected: yes"},
		[]string{"Failed to connect"}); !ok {
		return fmt.Errorf("gekoppelt, aber nicht verbunden (%s) – Taste auf der Fernbedienung drücken", msg)
	}
	return nil
}

// Remove unpairs a device.
func (b *Bluetooth) Remove(mac string) error {
	mac, ok := validMAC(mac)
	if !ok {
		return fmt.Errorf("ungültige Geräteadresse")
	}
	if err := b.begin(); err != nil {
		return err
	}
	defer b.end()
	out, err := btctl(10*time.Second, "remove", mac)
	if err != nil && !strings.Contains(out, "not available") {
		return fmt.Errorf("Entfernen fehlgeschlagen: %s", strings.TrimSpace(out))
	}
	return nil
}

// Connect reconnects a paired device.
func (b *Bluetooth) Connect(mac string) error {
	mac, ok := validMAC(mac)
	if !ok {
		return fmt.Errorf("ungültige Geräteadresse")
	}
	if err := b.begin(); err != nil {
		return err
	}
	defer b.end()
	btPowerOn()
	out, err := btctl(20*time.Second, "connect", mac)
	if err != nil || !strings.Contains(out, "successful") {
		return fmt.Errorf("Verbinden fehlgeschlagen – Taste auf der Fernbedienung drücken")
	}
	return nil
}

// KeepPowered switches the adapter on at start (Raspberry Pi OS keeps it off
// until configured) so trusted remotes can reconnect by themselves.
func (b *Bluetooth) KeepPowered() {
	if !btAvailable() {
		return
	}
	btPowerOn()
}
