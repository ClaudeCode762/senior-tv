package main

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const hotspotCon = "SeniorTV-Einrichtung"

func nmcli(timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "nmcli", args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func haveNM() bool {
	_, err := exec.LookPath("nmcli")
	return err == nil
}

// splitTerse splits nmcli -t output (":" separated, "\:" escaped).
func splitTerse(line string) []string {
	var out []string
	var cur strings.Builder
	esc := false
	for _, r := range line {
		switch {
		case esc:
			cur.WriteRune(r)
			esc = false
		case r == '\\':
			esc = true
		case r == ':':
			out = append(out, cur.String())
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	return append(out, cur.String())
}

type NetStatus struct {
	Available    bool   `json:"available"`    // NetworkManager present
	Connectivity string `json:"connectivity"` // full | limited | none | …
	WifiDevice   string `json:"wifi_device"`
	WifiSSID     string `json:"wifi_ssid"`
	WifiSignal   int    `json:"wifi_signal"`
	Wired        bool   `json:"wired"`
	Hotspot      bool   `json:"hotspot"`
	IPs          string `json:"ips"`
}

func netStatus() NetStatus {
	st := NetStatus{Available: haveNM()}
	if !st.Available {
		return st
	}
	if out, err := nmcli(5*time.Second, "-t", "-f", "CONNECTIVITY", "general"); err == nil {
		st.Connectivity = strings.TrimSpace(out)
	}
	if out, err := nmcli(5*time.Second, "-t", "-f", "DEVICE,TYPE,STATE,CONNECTION", "device"); err == nil {
		for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
			f := splitTerse(l)
			if len(f) < 4 {
				continue
			}
			switch f[1] {
			case "wifi":
				st.WifiDevice = f[0]
				if f[3] == hotspotCon {
					st.Hotspot = true
				} else if strings.HasPrefix(f[2], "connected") {
					st.WifiSSID = f[3]
				}
			case "ethernet":
				if strings.HasPrefix(f[2], "connected") {
					st.Wired = true
				}
			}
		}
	}
	if st.WifiSSID != "" {
		if out, err := nmcli(8*time.Second, "-t", "-f", "IN-USE,SIGNAL", "dev", "wifi", "list", "--rescan", "no"); err == nil {
			for _, l := range strings.Split(out, "\n") {
				f := splitTerse(l)
				if len(f) >= 2 && f[0] == "*" {
					st.WifiSignal, _ = strconv.Atoi(f[1])
				}
			}
		}
	}
	if out, err := exec.Command("hostname", "-I").Output(); err == nil {
		st.IPs = strings.TrimSpace(string(out))
	}
	return st
}

type WifiNet struct {
	SSID     string `json:"ssid"`
	Signal   int    `json:"signal"`
	Security string `json:"security"`
}

func wifiScan() ([]WifiNet, error) {
	out, err := nmcli(20*time.Second, "-t", "-f", "SSID,SIGNAL,SECURITY", "dev", "wifi", "list", "--rescan", "yes")
	if err != nil {
		return nil, err
	}
	best := map[string]WifiNet{}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		f := splitTerse(l)
		if len(f) < 3 || f[0] == "" || f[0] == hotspotCon {
			continue
		}
		sig, _ := strconv.Atoi(f[1])
		if old, ok := best[f[0]]; !ok || sig > old.Signal {
			best[f[0]] = WifiNet{SSID: f[0], Signal: sig, Security: f[2]}
		}
	}
	var list []WifiNet
	for _, n := range best {
		list = append(list, n)
	}
	sortSlice(list, func(a, b WifiNet) bool { return a.Signal > b.Signal })
	return list, nil
}

// wifiConnect stops the hotspot and connects to the given network.
// If the connection fails, the hotspot is started again.
func wifiConnect(ssid, password string) error {
	_, _ = nmcli(10*time.Second, "con", "down", hotspotCon)
	args := []string{"--wait", "40", "dev", "wifi", "connect", ssid}
	if password != "" {
		args = append(args, "password", password)
	}
	if _, err := nmcli(50*time.Second, args...); err != nil {
		_, _ = nmcli(10*time.Second, "con", "delete", ssid)
		_ = hotspotUp()
		return fmt.Errorf("Verbindung mit „%s“ fehlgeschlagen – Passwort prüfen", ssid)
	}
	return nil
}

func (app *App) closeHotspot() {
	app.hotspotMu.Lock()
	app.manualHotspot = time.Time{}
	app.hotspotMu.Unlock()
	app.log.Add("Einrichtungs-WLAN geschlossen")
	_, _ = nmcli(15*time.Second, "con", "down", hotspotCon)
	app.tv.SetSetup(nil)
}

func hotspotUp() error {
	// Raspberry Pi OS liefert das WLAN in NetworkManager ausgeschaltet aus
	_, _ = nmcli(10*time.Second, "radio", "wifi", "on")
	_, err := nmcli(30*time.Second, "con", "up", hotspotCon)
	return err
}

// savedWifi reports whether a WiFi profile other than the setup hotspot exists.
func savedWifi() bool {
	out, err := nmcli(5*time.Second, "-t", "-f", "NAME,TYPE", "con", "show")
	if err != nil {
		return true // im Zweifel normal abwarten
	}
	for _, l := range strings.Split(out, "\n") {
		f := splitTerse(l)
		if len(f) >= 2 && f[1] == "802-11-wireless" && f[0] != hotspotCon {
			return true
		}
	}
	return false
}

// ToggleHotspot is bound to a long press on OK/Info.
func (app *App) ToggleHotspot() {
	if haveNM() && netStatus().Hotspot {
		app.closeHotspot()
		return
	}
	app.OpenHotspot()
}

// OpenHotspot opens the setup WiFi on request (long press on OK, web button).
// It closes again after 15 minutes if a normal WiFi is configured.
func (app *App) OpenHotspot() {
	if !haveNM() {
		return
	}
	app.log.Add("Einrichtungs-WLAN von Hand geöffnet")
	app.tv.SetExtra("Einrichtungs-WLAN wird geöffnet …")
	app.hotspotMu.Lock()
	app.manualHotspot = time.Now()
	app.hotspotMu.Unlock()
	if err := hotspotUp(); err != nil {
		app.log.Add("Einrichtungs-WLAN konnte nicht gestartet werden: " + err.Error())
		app.tv.SetExtra("Einrichtungs-WLAN konnte nicht gestartet werden")
		return
	}
	app.tv.SetExtra("")
	app.tv.SetSetup(hotspotSetupInfo())
}

func hotspotSetupInfo() *SetupInfo {
	return &SetupInfo{
		Always: true,
		Title:  "Einrichtung mit dem Handy",
		QRs: []QRItem{
			{"1. WLAN verbinden", "WIFI:T:nopass;S:" + hotspotCon + ";;"},
			{"2. Einrichtung öffnen", "http://10.42.0.1/"},
		},
		Lines: []string{"WLAN: " + hotspotCon + " (ohne Passwort)", "Adresse: http://10.42.0.1",
			"Zum Schließen: OK-Taste 5 Sekunden halten oder 15 Minuten warten"},
	}
}

// NetManager opens the setup hotspot when there is no network for a while
// and shows connection hints on the TV.
func (app *App) NetManager() {
	if !haveNM() {
		for {
			app.showSetupQR(netStatus())
			time.Sleep(15 * time.Second)
		}
	}
	_, _ = nmcli(10*time.Second, "radio", "wifi", "on")
	offlineSince := time.Now()
	for {
		st := netStatus()
		online := st.Connectivity == "full" || st.Connectivity == "limited" || st.Wired || st.WifiSSID != ""
		switch {
		case st.Hotspot:
			app.tv.SetExtra("")
			app.hotspotMu.Lock()
			manual := app.manualHotspot
			app.hotspotMu.Unlock()
			if !manual.IsZero() && time.Since(manual) > 15*time.Minute && savedWifi() {
				app.closeHotspot()
				break
			}
			app.tv.SetSetup(hotspotSetupInfo())
		case online:
			offlineSince = time.Now()
			app.tv.SetExtra("")
			app.showSetupQR(st)
		default:
			app.tv.SetExtra("Keine Internetverbindung – bitte Router prüfen")
			wait := 10 * time.Minute
			switch {
			case !savedWifi():
				// kein WLAN eingerichtet und kein Kabel: sofort Einrichtungs-WLAN
				wait = 15 * time.Second
			case !app.tv.Config().SetupDone:
				wait = 45 * time.Second
			}
			if st.WifiDevice != "" && time.Since(offlineSince) > wait {
				app.log.Add("Keine Verbindung – Einrichtungs-WLAN wird geöffnet")
				if err := hotspotUp(); err != nil {
					app.log.Add("Einrichtungs-WLAN konnte nicht gestartet werden: " + err.Error())
				}
				offlineSince = time.Now()
			}
		}
		time.Sleep(15 * time.Second)
	}
}

// showSetupQR shows a QR code to the web interface as long as setup is not finished.
func (app *App) showSetupQR(st NetStatus) {
	if app.tv.Config().SetupDone {
		app.tv.SetSetup(nil)
		return
	}
	ip := firstField(st.IPs)
	if ip == "?" {
		ip = outboundIP()
	}
	hostport := ip
	if app.webPort != "" {
		hostport = net.JoinHostPort(ip, app.webPort)
	}
	url := "http://" + hostport + "/"
	if ip == "" || ip == "?" {
		url = "http://" + app.hostname + ".local/"
	}
	lines := []string{"oder im Browser öffnen: " + strings.TrimSuffix(url, "/")}
	if !app.isApp() { // Fire TV: kein mDNS-Name
		lines = append(lines, "bzw. http://"+app.hostname+".local")
	}
	app.tv.SetSetup(&SetupInfo{
		Title: "Willkommen! Bitte einmal einrichten",
		QRs:   []QRItem{{"Mit dem Handy scannen", url}},
		Lines: lines,
	})
}

func firstField(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return "?"
}

// outboundIP finds the local address used for internet traffic without
// sending anything (works where interface listing is not allowed, e.g. Android).
func outboundIP() string {
	c, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return "?"
	}
	defer c.Close()
	if a, ok := c.LocalAddr().(*net.UDPAddr); ok && !a.IP.IsLoopback() {
		return a.IP.String()
	}
	return "?"
}

// useDNS makes Go's resolver ask the given servers (Android has no /etc/resolv.conf).
func useDNS(servers []string) {
	var list []string
	for _, s := range servers {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, _, err := net.SplitHostPort(s); err != nil {
			s = net.JoinHostPort(s, "53")
		}
		list = append(list, s)
	}
	list = append(list, "1.1.1.1:53", "8.8.8.8:53")
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			var err error
			for _, s := range list {
				var c net.Conn
				if c, err = d.DialContext(ctx, network, s); err == nil {
					return c, nil
				}
			}
			return nil, err
		},
	}
}
