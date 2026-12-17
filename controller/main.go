package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var version = "dev"

type App struct {
	tv       *TV
	cec      *CEC
	mpv      *MPV
	store    *Store
	log      *EventLog
	hostname string
	dataDir  string
	shipped  string
	exit     func(int)
	bt       *Bluetooth
	webPort  string // Port des Webinterface, falls nicht 80 (Fire TV: 8080)

	hotspotMu     sync.Mutex
	manualHotspot time.Time // Einrichtungs-WLAN von Hand geöffnet (schließt nach 15 min)
}

func main() {
	dataDir := flag.String("data", "/var/lib/seniortv", "Verzeichnis für Einstellungen")
	channels := flag.String("channels", "/usr/share/seniortv/channels.json", "mitgelieferte Senderliste")
	listen := flag.String("listen", ":80", "Adresse des Webinterface")
	mpvConf := flag.String("mpv-config", "/etc/seniortv/mpv.conf", "zusätzliche mpv-Optionen (eine pro Zeile)")
	socket := flag.String("socket", "/run/seniortv/mpv.sock", "mpv-IPC-Socket")
	satipProxy := flag.String("satip-proxy", "127.0.0.1:8554", "lokale Adresse für SAT>IP-Streams an mpv")
	showVersion := flag.Bool("version", false, "Version ausgeben")
	appPlayer := flag.String("app-player", "", "Player-App statt mpv: TCP-Adresse, auf der die App sich verbindet (Fire TV), z. B. 127.0.0.1:8556")
	dnsServers := flag.String("dns", "", "DNS-Server, kommagetrennt (Android hat kein /etc/resolv.conf)")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	log.SetFlags(0)
	if *dnsServers != "" {
		useDNS(strings.Split(*dnsServers, ","))
	}

	app := &App{store: &Store{dir: *dataDir}, log: &EventLog{}, dataDir: *dataDir, shipped: *channels, exit: os.Exit}
	app.hostname, _ = os.Hostname()
	_ = os.MkdirAll(filepath.Dir(*socket), 0o755)
	_ = os.MkdirAll(*dataDir, 0o755)

	cfg, warn := app.store.LoadConfig()
	if warn != "" {
		app.log.Add(warn)
	}
	base, err := app.loadChannels()
	if err != nil {
		log.Fatalf("Senderliste: %v", err)
	}
	if reconcile(base, cfg) {
		_ = app.store.SaveConfig(cfg)
	}

	if _, port, err := net.SplitHostPort(*listen); err == nil && port != "80" {
		app.webPort = port
	}
	app.mpv = NewMPV(*socket, readMPVArgs(*mpvConf))
	app.mpv.AppListen = *appPlayer
	app.mpv.OnLog = func(l string) { app.log.Add(l) }
	app.tv = NewTV(app.mpv, app.store, cfg, base, app.log)
	app.tv.proxy = &StreamProxy{Addr: *satipProxy}
	go app.tv.proxy.Run()
	app.log.Add("Senior-TV " + version + " gestartet")

	app.tv.OnLongPress = app.ToggleHotspot
	app.tv.OnPower = func() { app.cec.TogglePower() }
	app.bt = &Bluetooth{}
	go app.bt.KeepPowered()
	go app.mpv.Run(app.tv.OnMPVStart)
	go func() {
		for ev := range app.mpv.Events {
			if ev["event"] == "key" { // Taste von der Player-App (Fire-TV-Fernbedienung)
				code, _ := ev["code"].(string)
				action, _ := ev["action"].(string)
				app.tv.HandleKey(KeyEvent{Code: code, Repeat: action == "repeat", Release: action == "up"})
				continue
			}
			app.tv.HandleMPVEvent(ev)
		}
	}()
	in := NewInput()
	go in.Run()
	go func() {
		for ev := range in.Events {
			app.tv.HandleKey(ev)
		}
	}()
	go app.tv.Watchdog()
	go app.tv.Ticker()
	go app.NetManager()
	go app.channelUpdater()
	app.cec = NewCEC(app)
	go app.cec.Run()

	srv := &http.Server{Addr: *listen, Handler: app.routes(), ReadHeaderTimeout: 10 * time.Second}
	log.Printf("Webinterface auf %s", *listen)
	for {
		err := srv.ListenAndServe()
		log.Printf("Webserver: %v – neuer Versuch", err)
		time.Sleep(5 * time.Second)
	}
}

// readMPVArgs reads "option=value" lines (mpv.conf syntax) and turns them into --option=value.
func readMPVArgs(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var args []string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		args = append(args, "--"+strings.TrimPrefix(line, "--"))
	}
	return args
}

// loadChannels prefers the (newer) downloaded list in the data dir.
func (app *App) loadChannels() (*ChannelFile, error) {
	shipped, errShipped := loadChannelFile(app.shipped)
	updated, errUpdated := loadChannelFile(filepath.Join(app.dataDir, "channels.json"))
	switch {
	case errUpdated == nil && (errShipped != nil || updated.Version >= shipped.Version):
		return updated, nil
	case errShipped == nil:
		return shipped, nil
	}
	return nil, errShipped
}

// updateChannels downloads the channel list from cfg.ChannelsURL.
func (app *App) updateChannels() (string, error) {
	cfg := app.tv.Config()
	if cfg.ChannelsURL == "" {
		return "", fmt.Errorf("Keine Adresse für Senderlisten-Updates eingestellt")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.ChannelsURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("Senderliste nicht erreichbar: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("Senderliste nicht erreichbar (HTTP %d)", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", err
	}
	var cf ChannelFile
	if err := json.Unmarshal(b, &cf); err != nil || len(cf.Channels) < 3 {
		return "", fmt.Errorf("Senderliste ist ungültig – alte Liste bleibt")
	}
	cur := app.tv.Base()
	if cf.Version < cur.Version {
		return "Senderliste ist bereits aktuell", nil
	}
	old, _ := json.Marshal(cur)
	norm, _ := json.Marshal(&cf)
	if bytes.Equal(old, norm) {
		return "Senderliste ist bereits aktuell", nil
	}
	if err := writeAtomic(filepath.Join(app.dataDir, "channels.json"), b); err != nil {
		return "", err
	}
	app.tv.SetBase(&cf)
	msg := fmt.Sprintf("Senderliste aktualisiert (Version %d, %d Sender)", cf.Version, len(cf.Channels))
	app.log.Add(msg)
	return msg, nil
}

// channelUpdater checks once a day at night (03:xx) for a new channel list.
func (app *App) channelUpdater() {
	for {
		now := time.Now()
		next := time.Date(now.Year(), now.Month(), now.Day(), 3, 17, 0, 0, now.Location())
		if !next.After(now) {
			next = next.Add(24 * time.Hour)
		}
		time.Sleep(time.Until(next))
		if app.tv.Config().ChannelsURL != "" {
			if _, err := app.updateChannels(); err != nil {
				app.log.Add(err.Error())
			}
		}
	}
}
