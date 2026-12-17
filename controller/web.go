package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

//go:embed web
var webFS embed.FS

func (app *App) routes() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(webFS, "web")
	files := http.FileServer(http.FS(static))

	mux.HandleFunc("/api/state", app.apiState)
	mux.HandleFunc("/api/config", app.apiConfig)
	mux.HandleFunc("/api/channels", app.apiChannels)
	mux.HandleFunc("/api/play", app.apiPlay)
	mux.HandleFunc("/api/learn", app.apiLearn)
	mux.HandleFunc("/api/keymap/reset", app.apiKeymapReset)
	mux.HandleFunc("/api/wifi/scan", app.apiWifiScan)
	mux.HandleFunc("/api/wifi/connect", app.apiWifiConnect)
	mux.HandleFunc("/api/satip/discover", app.apiSatDiscover)
	mux.HandleFunc("/api/satip/import", app.apiSatImport)
	mux.HandleFunc("/api/satip/clear", app.apiSatClear)
	mux.HandleFunc("/api/extra", app.apiExtra)
	mux.HandleFunc("/api/update-channels", app.apiUpdateChannels)
	mux.HandleFunc("/api/backup", app.apiBackup)
	mux.HandleFunc("/api/logs", app.pageLogs)
	mux.HandleFunc("/api/update", app.apiUpdate)
	mux.HandleFunc("/api/restore", app.apiRestore)
	mux.HandleFunc("/api/system", app.apiSystem)
	mux.HandleFunc("/api/bt/status", app.apiBTStatus)
	mux.HandleFunc("/api/bt/scan", app.apiBTScan)
	mux.HandleFunc("/api/bt/pair", app.apiBTAction)
	mux.HandleFunc("/api/bt/connect", app.apiBTAction)
	mux.HandleFunc("/api/bt/remove", app.apiBTAction)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// captive portal: any foreign host name (hotspot DNS points everything here) → our page
		host := r.Host
		if i := strings.LastIndexByte(host, ':'); i > 0 && !strings.Contains(host[i:], "]") {
			host = host[:i]
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") && !app.isOwnHost(host) {
			http.Redirect(w, r, "http://10.42.0.1/", http.StatusFound)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			mux.ServeHTTP(w, r)
			return
		}
		files.ServeHTTP(w, r)
	})
}

func (app *App) isOwnHost(h string) bool {
	h = strings.ToLower(strings.Trim(h, "[]"))
	if h == "" || h == "localhost" || h == app.hostname || h == app.hostname+".local" || h == "10.42.0.1" {
		return true
	}
	// any IP literal is fine (relatives may type the IP shown on the TV)
	return strings.Trim(h, "0123456789.:abcdef") == ""
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func httpErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func readJSON(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(v)
}

func onlyPost(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		httpErr(w, http.StatusMethodNotAllowed, "POST erwartet")
		return false
	}
	return true
}

type channelInfo struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Group   string   `json:"group"`
	Hidden  bool     `json:"hidden"`
	Number  int      `json:"number"` // 0 = not visible
	Sources []string `json:"sources"`
	Extra   bool     `json:"extra"`
	Usable  bool     `json:"usable"`
	Regions []string `json:"regions,omitempty"`
}

func (app *App) channelInfos(cfg *Config) []channelInfo {
	base := app.tv.Base()
	all := allChannels(base, cfg)
	hidden := toSet(cfg.Hidden)
	vis := visibleChannels(base, cfg)
	num := map[string]int{}
	for i, c := range vis {
		num[c.ID] = i + 1
	}
	extra := map[string]bool{}
	for _, c := range cfg.ExtraChannels {
		extra[c.ID] = true
	}
	var out []channelInfo
	for _, id := range cfg.Order {
		c, ok := all[id]
		if !ok {
			continue
		}
		_, h := hidden[id]
		ci := channelInfo{ID: id, Name: c.Name, Group: c.Group, Hidden: h, Number: num[id],
			Extra: extra[id], Usable: hasUsableSource(c, cfg), Regions: c.Regions}
		for _, s := range orderedSources(c, cfg) {
			ci.Sources = append(ci.Sources, s.Type)
		}
		out = append(out, ci)
	}
	return out
}

func (app *App) apiState(w http.ResponseWriter, r *http.Request) {
	cfg := app.tv.Config()
	writeJSON(w, map[string]any{
		"version":  version,
		"status":   app.tv.Status(),
		"config":   cfg,
		"channels": app.channelInfos(&cfg),
		"regions":  regionNames,
		"actions":  actionNames,
		"devices":  listInputDevices(),
		"network":  netStatus(),
		"cec":      app.cec.Status(),
		"log":      app.log.List(),
		"hostname": app.hostname,
	})
}

// apiConfig: POST with a partial config object; only known simple fields are taken over.
func (app *App) apiConfig(w http.ResponseWriter, r *http.Request) {
	if !onlyPost(w, r) {
		return
	}
	var in map[string]json.RawMessage
	if err := readJSON(r, &in); err != nil {
		httpErr(w, 400, "Ungültige Daten")
		return
	}
	allowed := map[string]bool{
		"setup_done": true, "region": true, "start_channel": true, "subtitles": true, "subtitles_for": true,
		"sub_scale": true, "audio_pref": true, "osd_scale": true, "osd_seconds": true, "show_clock": true,
		"volume": true, "channel_volume": true, "max_height": true, "direct_dial": true, "repeat_ms": true,
		"sleep_hours": true, "source_pref": true, "channels_url": true,
		"cec_enabled": true, "cec_standby": true, "cec_keys": true, "satip_tuner": true,
	}
	for k := range in {
		if !allowed[k] {
			httpErr(w, 400, "Unbekannte Einstellung: "+k)
			return
		}
	}
	b, _ := json.Marshal(in)
	var regionChanged bool
	err := app.tv.UpdateConfig(func(c *Config) {
		old := c.Region
		_ = json.Unmarshal(b, c)
		if _, ok := in["region"]; ok && c.Region != old {
			regionChanged = true
			// new region → default order again (own regional channel on 3)
			c.Order, c.Hidden = defaultOrder(app.tv.base, c)
		}
	})
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	if regionChanged {
		app.log.Add("Bundesland geändert – Senderliste neu sortiert")
	}
	if _, ok := in["satip_tuner"]; ok {
		go app.tv.ReloadSource()
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (app *App) apiChannels(w http.ResponseWriter, r *http.Request) {
	if !onlyPost(w, r) {
		return
	}
	var in struct {
		Order  []string `json:"order"`
		Hidden []string `json:"hidden"`
	}
	if err := readJSON(r, &in); err != nil || len(in.Order) == 0 {
		httpErr(w, 400, "Ungültige Senderliste")
		return
	}
	err := app.tv.UpdateConfig(func(c *Config) {
		c.Order, c.Hidden = in.Order, in.Hidden
		if c.Hidden == nil {
			c.Hidden = []string{}
		}
	})
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (app *App) apiPlay(w http.ResponseWriter, r *http.Request) {
	if !onlyPost(w, r) {
		return
	}
	var in struct {
		ID string `json:"id"`
	}
	_ = readJSON(r, &in)
	if !app.tv.PlayID(in.ID) {
		httpErr(w, 404, "Sender ist nicht sichtbar")
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (app *App) apiLearn(w http.ResponseWriter, r *http.Request) {
	if !onlyPost(w, r) {
		return
	}
	var in struct {
		Action string `json:"action"`
	}
	_ = readJSON(r, &in)
	if _, ok := actionNames[in.Action]; !ok {
		httpErr(w, 400, "Unbekannte Aktion")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	code, ok := app.tv.Learn(ctx)
	if !ok {
		httpErr(w, 408, "Keine Taste gedrückt")
		return
	}
	_ = app.tv.UpdateConfig(func(c *Config) { c.Keymap[code] = in.Action })
	writeJSON(w, map[string]string{"code": code, "action": in.Action})
}

func (app *App) apiKeymapReset(w http.ResponseWriter, r *http.Request) {
	if !onlyPost(w, r) {
		return
	}
	_ = app.tv.UpdateConfig(func(c *Config) { c.Keymap = defaultKeymap() })
	writeJSON(w, map[string]bool{"ok": true})
}

func (app *App) apiWifiScan(w http.ResponseWriter, r *http.Request) {
	list, err := wifiScan()
	if err != nil {
		httpErr(w, 500, "WLAN-Suche fehlgeschlagen")
		return
	}
	writeJSON(w, list)
}

func (app *App) apiWifiConnect(w http.ResponseWriter, r *http.Request) {
	if !onlyPost(w, r) {
		return
	}
	var in struct {
		SSID     string `json:"ssid"`
		Password string `json:"password"`
	}
	if err := readJSON(r, &in); err != nil || in.SSID == "" {
		httpErr(w, 400, "WLAN-Name fehlt")
		return
	}
	// answer first: when connected via hotspot, the browser loses the connection
	writeJSON(w, map[string]string{"message": "Verbinde … Das Einrichtungs-WLAN wird jetzt geschlossen. Danach im Heim-WLAN http://" + app.hostname + ".local öffnen."})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	go func() {
		time.Sleep(time.Second)
		if err := wifiConnect(in.SSID, in.Password); err != nil {
			app.log.Add(err.Error())
		} else {
			app.log.Add("Verbunden mit WLAN „" + in.SSID + "“")
		}
	}()
}

// pageLogs shows the systemd journal as plain text:
// /api/logs (Senior-TV), ?w=system, ?w=previous, ?w=kernel (vorheriger Start),
// &n=Zeilen, &download=1.
func (app *App) pageLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	n := 500
	if v, err := strconv.Atoi(q.Get("n")); err == nil && v > 0 && v <= 20000 {
		n = v
	}
	if app.isApp() { // Fire TV: kein journald – Protokolldatei der App
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		b, _ := os.ReadFile(filepath.Join(filepath.Dir(app.dataDir), "controller.log"))
		lines := strings.Split(string(b), "\n")
		if len(lines) > n {
			lines = lines[len(lines)-n:]
		}
		_, _ = io.WriteString(w, strings.Join(lines, "\n"))
		return
	}
	args := []string{"--no-pager", "-o", "short-iso", "-n", strconv.Itoa(n)}
	name := "seniortv"
	switch q.Get("w") {
	case "system":
		args = append(args, "-b")
		name = "system"
	case "previous":
		args = append(args, "-b", "-1")
		name = "vorheriger-start"
	case "kernel":
		args = append(args, "-k", "-b")
		name = "kernel"
	default:
		args = append(args, "-b", "-u", "seniortv.service", "-u", "seniortv-wifi.service")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "journalctl", args...).CombinedOutput()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if q.Get("download") != "" {
		w.Header().Set("Content-Disposition", `attachment; filename="seniortv-`+name+"-"+time.Now().Format("2006-01-02-1504")+`.log"`)
	}
	if err != nil && len(out) == 0 {
		fmt.Fprintf(w, "Systemprotokoll nicht verfügbar (%v).\n\nEreignisse von Senior-TV:\n", err)
		for _, e := range app.log.List() {
			fmt.Fprintf(w, "%s %s\n", e.Time.Format("2006-01-02 15:04:05"), e.Text)
		}
		return
	}
	_, _ = w.Write(out)
}

func (app *App) apiBTStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, app.bt.Status())
}

func (app *App) apiBTScan(w http.ResponseWriter, r *http.Request) {
	if !onlyPost(w, r) {
		return
	}
	list, err := app.bt.Scan(12 * time.Second)
	if err != nil {
		httpErr(w, 409, err.Error())
		return
	}
	if list == nil {
		list = []BTDevice{}
	}
	writeJSON(w, list)
}

func (app *App) apiBTAction(w http.ResponseWriter, r *http.Request) {
	if !onlyPost(w, r) {
		return
	}
	var in struct {
		MAC string `json:"mac"`
	}
	_ = readJSON(r, &in)
	var err error
	msg := ""
	switch r.URL.Path {
	case "/api/bt/pair":
		err, msg = app.bt.Pair(in.MAC), "Gekoppelt – die Tasten können jetzt unter „Tasten anlernen“ belegt werden."
	case "/api/bt/connect":
		err, msg = app.bt.Connect(in.MAC), "Verbunden."
	case "/api/bt/remove":
		err, msg = app.bt.Remove(in.MAC), "Gerät entfernt."
	}
	if err != nil {
		httpErr(w, 409, err.Error())
		return
	}
	app.log.Add("Bluetooth: " + msg + " (" + in.MAC + ")")
	writeJSON(w, map[string]string{"message": msg})
}

func (app *App) apiSatDiscover(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, DiscoverSatIP(3*time.Second))
}

func (app *App) apiSatImport(w http.ResponseWriter, r *http.Request) {
	if !onlyPost(w, r) {
		return
	}
	var in struct {
		Host    string `json:"host"`
		Name    string `json:"name"`
		URL     string `json:"url"`      // M3U-Adresse am Receiver
		Content string `json:"content"`  // oder hochgeladene M3U-Datei
		Builtin bool   `json:"builtin"`  // mitgelieferte Astra-19,2°-Liste
		Fritz   bool   `json:"fritz"`    // Senderlisten der FRITZ!Box Cable (DVB-C)
		ShowNew bool   `json:"show_new"` // neue Sender (Privatsender) gleich einblenden
	}
	if err := readJSON(r, &in); err != nil {
		httpErr(w, 400, "Ungültige Daten")
		return
	}
	content := in.Content
	if in.Builtin {
		content = builtinAstraM3U
		if in.Host == "" {
			httpErr(w, 400, "Bitte zuerst den Receiver auswählen oder seine IP-Adresse eintragen")
			return
		}
	}
	if in.Fritz {
		if in.Host == "" {
			httpErr(w, 400, "Bitte die IP-Adresse der FRITZ!Box eintragen (meist 192.168.178.1)")
			return
		}
		c, err := fetchFritzLists(r.Context(), in.Host)
		if err != nil {
			httpErr(w, 502, err.Error())
			return
		}
		content = c
		if in.Name == "" {
			in.Name = "FRITZ!Box"
		}
	}
	if content == "" && in.URL != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, in.URL, nil)
		if err != nil {
			httpErr(w, 400, "Ungültige Adresse")
			return
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			httpErr(w, 502, "Senderliste konnte nicht geladen werden: "+err.Error())
			return
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		content = string(b)
	}
	entries := parseM3U(strings.NewReader(content))
	if len(entries) == 0 {
		httpErr(w, 400, "Keine Sender in der Liste gefunden")
		return
	}
	var res ImportResult
	err := app.tv.UpdateConfig(func(c *Config) {
		c.SatIP.Enabled = true
		if in.Host != "" {
			c.SatIP.Host = in.Host
		}
		if in.Name != "" {
			c.SatIP.Name = in.Name
		}
		res = importSatIPM3U(entries, app.tv.base, c, c.SatIP.Host)
		if in.ShowNew {
			// neue Sender direkt sichtbar ans Ende der Liste
			c.Order = append(c.Order, res.AddedIDs...)
			c.Known = append(c.Known, res.AddedIDs...)
		}
	})
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	app.log.Add(fmt.Sprintf("SAT>IP-Senderliste importiert: %d zugeordnet, %d neu", len(res.Matched), len(res.Added)))
	writeJSON(w, res)
}

func (app *App) apiSatClear(w http.ResponseWriter, r *http.Request) {
	if !onlyPost(w, r) {
		return
	}
	_ = app.tv.UpdateConfig(func(c *Config) {
		ids := map[string]bool{}
		for id := range c.SatIP.URLs {
			ids[id] = true
		}
		var keep []Channel
		for _, ch := range c.ExtraChannels {
			if !strings.HasPrefix(ch.ID, "sat-") {
				keep = append(keep, ch)
			}
		}
		c.ExtraChannels = keep
		c.SatIP = SatIPConfig{URLs: map[string]string{}}
	})
	writeJSON(w, map[string]bool{"ok": true})
}

// apiExtra adds or removes a user-defined channel (own stream URL).
func (app *App) apiExtra(w http.ResponseWriter, r *http.Request) {
	if !onlyPost(w, r) {
		return
	}
	var in struct {
		Remove string `json:"remove"`
		Name   string `json:"name"`
		URL    string `json:"url"`
	}
	if err := readJSON(r, &in); err != nil {
		httpErr(w, 400, "Ungültige Daten")
		return
	}
	if in.Remove == "" && (in.Name == "" || !(strings.HasPrefix(in.URL, "http://") || strings.HasPrefix(in.URL, "https://") || strings.HasPrefix(in.URL, "rtsp://"))) {
		httpErr(w, 400, "Name und Adresse (http/https/rtsp) angeben")
		return
	}
	err := app.tv.UpdateConfig(func(c *Config) {
		if in.Remove != "" {
			var keep []Channel
			for _, ch := range c.ExtraChannels {
				if ch.ID != in.Remove {
					keep = append(keep, ch)
				}
			}
			c.ExtraChannels = keep
			delete(c.SatIP.URLs, in.Remove)
			return
		}
		typ := "url"
		if strings.Contains(in.URL, ".m3u8") {
			typ = "hls"
		}
		id := fmt.Sprintf("user-%d", time.Now().Unix())
		c.ExtraChannels = append(c.ExtraChannels, Channel{ID: id, Name: in.Name, Group: "extra", Rank: 900,
			Sources: []Source{{Type: typ, URL: in.URL}}})
		c.Order = append(c.Order, id)
		c.Known = append(c.Known, id)
	})
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (app *App) apiUpdateChannels(w http.ResponseWriter, r *http.Request) {
	if !onlyPost(w, r) {
		return
	}
	msg, err := app.updateChannels()
	if err != nil {
		httpErr(w, 502, err.Error())
		return
	}
	writeJSON(w, map[string]string{"message": msg})
}

func (app *App) apiBackup(w http.ResponseWriter, r *http.Request) {
	cfg := app.tv.Config()
	w.Header().Set("Content-Disposition", `attachment; filename="seniortv-einstellungen.json"`)
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(cfg)
}

func (app *App) apiRestore(w http.ResponseWriter, r *http.Request) {
	if !onlyPost(w, r) {
		return
	}
	var c Config
	if err := readJSON(r, &c); err != nil || c.Version == 0 {
		httpErr(w, 400, "Das ist keine gültige Sicherungsdatei")
		return
	}
	err := app.tv.UpdateConfig(func(cur *Config) { *cur = c })
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	app.log.Add("Einstellungen aus Sicherung wiederhergestellt")
	writeJSON(w, map[string]bool{"ok": true})
}

func (app *App) apiSystem(w http.ResponseWriter, r *http.Request) {
	if !onlyPost(w, r) {
		return
	}
	var in struct {
		Action string `json:"action"`
	}
	_ = readJSON(r, &in)
	switch in.Action {
	case "reboot":
		writeJSON(w, map[string]string{"message": "Gerät startet neu …"})
		go func() { time.Sleep(time.Second); _ = exec.Command("systemctl", "reboot").Run() }()
	case "hotspot":
		writeJSON(w, map[string]string{"message": "Einrichtungs-WLAN „" + hotspotCon + "“ wird geöffnet – diese Verbindung kann dabei abbrechen."})
		go func() { time.Sleep(time.Second); app.OpenHotspot() }()
	case "restart-player":
		writeJSON(w, map[string]string{"message": "Wiedergabe wird neu gestartet …"})
		go func() { _, _ = app.mpv.Command("quit") }()
	case "factory-reset":
		if err := app.store.Reset(); err != nil {
			httpErr(w, 500, err.Error())
			return
		}
		app.log.Add("Werkseinstellungen wiederhergestellt")
		writeJSON(w, map[string]string{"message": "Zurückgesetzt. Das Programm startet neu …"})
		go func() { time.Sleep(time.Second); app.exit(0) }()
	default:
		httpErr(w, 400, "Unbekannte Aktion")
	}
}
