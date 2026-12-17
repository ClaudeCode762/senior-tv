package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

const master = `#EXTM3U
#EXT-X-STREAM-INF:BANDWIDTH=2147200,CODECS="avc1.4d401f,mp4a.40.2",RESOLUTION=640x360,AUDIO="a"
360.m3u8
#EXT-X-STREAM-INF:BANDWIDTH=8500800,RESOLUTION=1920x1080,AUDIO="a"
1080.m3u8
#EXT-X-STREAM-INF:BANDWIDTH=5491200,RESOLUTION=1280x720,AUDIO="a"
720.m3u8
`

func TestPickBitrate(t *testing.T) {
	vs := parseMaster(strings.NewReader(master))
	if len(vs) != 3 {
		t.Fatalf("variants: %d", len(vs))
	}
	if got := pickBitrate(vs, 720); got != 5491200 {
		t.Errorf("720: %d", got)
	}
	if got := pickBitrate(vs, 240); got != 2147200 {
		t.Errorf("fallback lowest: %d", got)
	}
}

func testBase() *ChannelFile {
	return &ChannelFile{Version: 1, Channels: []Channel{
		{ID: "daserste", Name: "Das Erste", Group: "national", Rank: 1, Sources: []Source{{"hls", "u1"}}},
		{ID: "zdf", Name: "ZDF", Group: "national", Rank: 2, Sources: []Source{{"hls", "u2"}}},
		{ID: "3sat", Name: "3sat", Group: "national", Rank: 10, Sources: []Source{{"hls", "u3"}}},
		{ID: "wdr", Name: "WDR", Group: "regional", Rank: 35, Regions: []string{"NW"}, Sources: []Source{{"hls", "u4"}}},
		{ID: "hr", Name: "hr-fernsehen", Group: "regional", Rank: 22, Regions: []string{"HE"}, Sources: []Source{{"hls", "u5"}}},
	}}
}

func TestDefaultOrderRegion(t *testing.T) {
	cfg := defaultConfig()
	cfg.Region = "NW"
	base := testBase()
	reconcile(base, cfg)
	vis := visibleChannels(base, cfg)
	var names []string
	for _, c := range vis {
		names = append(names, c.ID)
	}
	if strings.Join(names, ",") != "daserste,zdf,wdr,3sat" {
		t.Fatalf("order: %v", names)
	}
}

func TestReconcileNewChannelHidden(t *testing.T) {
	cfg := defaultConfig()
	base := testBase()
	reconcile(base, cfg)
	base.Channels = append(base.Channels, Channel{ID: "neu", Name: "Neu", Group: "national", Rank: 5, Sources: []Source{{"hls", "x"}}})
	if !reconcile(base, cfg) {
		t.Fatal("expected change")
	}
	for _, c := range visibleChannels(base, cfg) {
		if c.ID == "neu" {
			t.Fatal("new channel must be hidden")
		}
	}
	if cfg.Order[len(cfg.Order)-1] != "neu" {
		t.Fatal("new channel must be appended")
	}
}

func TestSatImport(t *testing.T) {
	m3u := `#EXTM3U
#EXTINF:0,Das Erste HD
rtsp://sat.ip/?src=1&freq=11494&pol=h&msys=dvbs2&sr=22000&pids=0,5100,5101,5102
#EXTINF:0,RTL Television
rtsp://sat.ip/?src=1&freq=12188&pol=h&msys=dvbs&sr=27500&pids=0,44,163,104
#EXTINF:0,Bayern 3
rtsp://sat.ip/?src=1&freq=12266&pol=h&msys=dvbs&sr=27500&pids=0,33
`
	cfg := defaultConfig()
	base := testBase()
	reconcile(base, cfg)
	res := importSatIPM3U(parseM3U(strings.NewReader(m3u)), base, cfg, "192.168.1.5")
	if len(res.Matched) != 1 || len(res.Added) != 1 || res.Skipped != 1 {
		t.Fatalf("%+v", res)
	}
	if !strings.HasPrefix(cfg.SatIP.URLs["daserste"], "rtsp://192.168.1.5/") {
		t.Fatalf("host not replaced: %s", cfg.SatIP.URLs["daserste"])
	}
	cfg.SatIP.Enabled = true
	reconcile(base, cfg)
	all := allChannels(base, cfg)
	if all["daserste"].Sources[0].Type != "satip" {
		t.Fatal("sat source must come first")
	}
	cfg.SourcePref["daserste"] = "ip"
	if orderedSources(all["daserste"], cfg)[0].Type != "hls" {
		t.Fatal("ip preference ignored")
	}
}

func TestDefaultKeymap(t *testing.T) {
	k := defaultKeymap()
	for code, want := range map[string]string{"103": "next", "402": "next", "2": "1", "11": "0", "79": "1", "304": "info", "hat_down": "prev"} {
		if k[code] != want {
			t.Errorf("%s → %s, want %s", code, k[code], want)
		}
	}
}

func TestCECMonitorParse(t *testing.T) {
	out := "Initial Event: State Change: PA: 1.0.0.0, LA mask: 0x0010, Conn Info: yes\n" +
		"Received from TV to Playback Device 1 (0 to 4): USER_CONTROL_PRESSED (0x44):\n" +
		"\tui-cmd: up (0x01)\n" +
		"\tSequence: 0 Rx Timestamp: 100.000s\n" +
		"Received from TV to Playback Device 1 (0 to 4): USER_CONTROL_RELEASED (0x45)\n" +
		"\tSequence: 0 Rx Timestamp: 100.200s\n" +
		"Received from TV to all (0 to 15): STANDBY (0x36)\n" +
		"\tSequence: 0 Rx Timestamp: 105.000s\n"
	var msgs []cecMsg
	parseCECMonitor(bufio.NewScanner(strings.NewReader(out)), func(m cecMsg) { msgs = append(msgs, m) })
	if len(msgs) != 3 {
		t.Fatalf("got %d messages: %+v", len(msgs), msgs)
	}
	if msgs[0].Opcode != 0x44 || msgs[0].From != 0 || msgs[0].To != 4 {
		t.Errorf("first: %+v", msgs[0])
	}
	if u := reUICmd.FindStringSubmatch(msgs[0].Args[0]); u == nil || u[1] != "01" {
		t.Errorf("ui-cmd not parsed: %v", msgs[0].Args)
	}
	if msgs[2].Opcode != cecStandby || msgs[2].To != 15 {
		t.Errorf("standby: %+v", msgs[2])
	}
	if p := rePwr.FindStringSubmatch("\tpwr-state: standby (0x01)"); p == nil || p[1] != "standby" {
		t.Error("pwr-state")
	}
	if parsePhysAddr("Physical Address           : 1.0.0.0\n") != "1.0.0.0" {
		t.Error("phys addr")
	}
	k := defaultKeymap()
	if k["cec_01"] != "next" || k["cec_23"] != "3" || k["cec_00"] != "info" {
		t.Error("cec keymap")
	}
}

func TestConfigMigrationV1(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/config.json", []byte(`{"version":1,"keymap":{"103":"next"},"cec_enabled":false}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c, _ := (&Store{dir: dir}).LoadConfig()
	if !c.CECEnabled || c.Keymap["cec_01"] != "next" || c.Keymap["103"] != "next" || c.Version != configVersion {
		t.Fatalf("migration failed: %+v", c)
	}
}

func TestBuiltinAstraList(t *testing.T) {
	cf, err := loadChannelFile("../channels/channels.json")
	if err != nil {
		t.Fatal(err)
	}
	cfg := defaultConfig()
	reconcile(cf, cfg)
	res := importSatIPM3U(parseM3U(strings.NewReader(builtinAstraM3U)), cf, cfg, "192.168.1.20")
	// alle öffentlich-rechtlichen außer DW (nicht auf Sat) müssen zugeordnet werden
	for _, c := range cf.Channels {
		if c.ID == "dw" {
			continue
		}
		u, ok := cfg.SatIP.URLs[c.ID]
		if !ok {
			t.Errorf("%s (%s) hat keine SAT>IP-Quelle", c.Name, c.ID)
			continue
		}
		if !strings.HasPrefix(u, "rtsp://192.168.1.20/?src=1&freq=") {
			t.Errorf("%s: %s", c.ID, u)
		}
	}
	if len(res.Added) < 15 {
		t.Errorf("Privatsender: %v", res.Added)
	}
}

func TestUserSatipList(t *testing.T) {
	m3u := "#EXTM3U\n#EXTINF:0,1. Das Erste HD\nsatip://192.168.178.97/?src=1&freq=11494&pol=h&msys=dvbs2&sr=22000&pids=0,17,18,5100,5101,5102,5104\n" +
		"#EXTINF:0,6. Pro Sieben\nsatip://192.168.178.97/?src=1&freq=12545&pol=h&msys=dvbs&sr=22000&fec=56&pids=0,17,18,97,511,512,33\n"
	cfg := defaultConfig()
	base := testBase()
	reconcile(base, cfg)
	res := importSatIPM3U(parseM3U(strings.NewReader(m3u)), base, cfg, "10.0.0.5")
	if len(res.Matched) != 1 || len(res.Added) != 1 || res.Added[0] != "Pro Sieben" {
		t.Fatalf("%+v", res)
	}
	if !strings.HasPrefix(cfg.SatIP.URLs["daserste"], "rtsp://10.0.0.5/?src=1") {
		t.Fatal(cfg.SatIP.URLs["daserste"])
	}
}

func TestBluetoothParse(t *testing.T) {
	out := "\x1b[0;94m[bluetooth]\x1b[0m# Device AA:BB:CC:DD:EE:01 FLIRC Remote\nDevice aa:bb:cc:dd:ee:02 Xbox Wireless Controller\nDevice AA:BB:CC:DD:EE:01 dup\ngarbage\n"
	list := parseBTDevices(stripANSI(out))
	if len(list) != 2 || list[0].Name != "FLIRC Remote" || list[1].MAC != "AA:BB:CC:DD:EE:02" {
		t.Fatalf("devices: %+v", list)
	}
	d := list[1]
	parseBTInfo(&d, "Device AA:BB:CC:DD:EE:02 (public)\n\tName: Xbox Wireless Controller\n\tAlias: Xbox\n\tIcon: input-gaming\n\tPaired: yes\n\tTrusted: no\n\tConnected: yes\n\tRSSI: 0xffffffc4 (-60)\n")
	if d.Icon != "input-gaming" || !d.Paired || !d.Connected || d.Trusted || d.RSSI != -60 || d.Name != "Xbox Wireless Controller" {
		t.Fatalf("info: %+v", d)
	}
	if _, ok := validMAC("aa:bb:cc:dd:ee:ff; rm -rf /"); ok {
		t.Fatal("bad MAC accepted")
	}
}

func TestLongPress(t *testing.T) {
	old := LongPress
	LongPress = 50 * time.Millisecond
	defer func() { LongPress = old }()
	tv := &TV{cfg: &Config{Keymap: map[string]string{"28": "info"}}}
	fired := make(chan bool, 2)
	tv.OnLongPress = func() { fired <- true }
	// kurz gedrückt: kein Auslösen
	tv.mu.Lock()
	tv.startHoldLocked("28")
	tv.mu.Unlock()
	tv.HandleKey(KeyEvent{Code: "28", Release: true})
	time.Sleep(100 * time.Millisecond)
	if len(fired) != 0 {
		t.Fatal("short press fired")
	}
	// gehalten: auslösen
	tv.mu.Lock()
	tv.startHoldLocked("28")
	tv.mu.Unlock()
	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Fatal("long press not fired")
	}
}

func TestPowerKeyNeverShutsDown(t *testing.T) {
	km := defaultKeymap()
	for _, c := range powerKeyCodes {
		if km[c] != "power" {
			t.Fatalf("key %s = %q", c, km[c])
		}
	}
	c := &Config{Version: 2, Keymap: map[string]string{"28": "info"}}
	c.fillDefaults()
	if c.Keymap["116"] != "power" {
		t.Fatalf("migration: %v", c.Keymap)
	}
	tv := &TV{cfg: &Config{Keymap: km}}
	called := make(chan bool, 1)
	tv.OnPower = func() { called <- true }
	tv.HandleKey(KeyEvent{Code: "116"})
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("power not handled")
	}
}

func TestFritzBoxCable(t *testing.T) {
	hd := "#EXTM3U\n#EXTINF:0,Das Erste HD\n#EXTVLCOPT:network-caching=1000\nrtsp://192.168.178.1:554/?avm=1&freq=330&bw=8&msys=dvbc&mtype=256qam&sr=6900&specinv=1&pids=0,16,17,18,20,5100,5101,5102\n" +
		"#EXTINF:0,ZDF HD\n#EXTVLCOPT:network-caching=1000\nrtsp://192.168.178.1:554/?avm=1&freq=450&bw=8&msys=dvbc&mtype=256qam&sr=6900&specinv=1&pids=0,16,17,18,20,6100,6110\n"
	sd := "#EXTM3U\n#EXTINF:0,Das Erste\nrtsp://192.168.178.1:554/?avm=1&freq=114&msys=dvbc&mtype=256qam&sr=6900&pids=0,16,101,102\n" +
		"#EXTINF:0,RTL Television\nrtsp://192.168.178.1:554/?avm=1&freq=138&msys=dvbc&mtype=256qam&sr=6900&pids=0,16,201,202\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dvbc/tvhd.m3u":
			io.WriteString(w, hd)
		case "/dvbc/tvsd.m3u":
			io.WriteString(w, sd)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	old := fritzLists
	defer func() { fritzLists = old }()
	_ = port
	// Testserver läuft nicht auf Port 80: Pfade mit Port-Umweg aufrufen
	content := ""
	for _, p := range old {
		resp, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		content += string(b) + "\n"
	}
	cfg := defaultConfig()
	base := testBase()
	reconcile(base, cfg)
	cfg.SatIP.URLs = map[string]string{"daserste": "rtsp://old/"}
	res := importSatIPM3U(parseM3U(strings.NewReader(content)), base, cfg, host)
	if u := cfg.SatIP.URLs["daserste"]; !strings.Contains(u, "freq=330") || !strings.Contains(u, "avm=1") || !strings.HasPrefix(u, "rtsp://"+host) {
		t.Fatalf("Das Erste: HD-Adresse erwartet, alte ersetzt: %s", u)
	}
	if !strings.Contains(cfg.SatIP.URLs["zdf"], "freq=450") {
		t.Fatalf("zdf: %v", cfg.SatIP.URLs)
	}
	if len(res.Added) != 1 || res.Added[0] != "RTL Television" {
		t.Fatalf("added: %+v", res)
	}
	if !isFritz("FRITZ!Box 6591 Cable", "") || !isFritz("x", "DVBC-4") || isFritz("EyeTV Netstream 4Sat", "DVBS2-4") {
		t.Fatal("isFritz")
	}
}

func TestNewerVersion(t *testing.T) {
	cases := []struct {
		cur, latest string
		want        bool
	}{
		{"v0.1.0", "v0.2.0", true},
		{"v0.2.0", "v0.2.0", false},
		{"v0.10.0", "v0.9.9", false},
		{"v1.0.0", "v1.0.1", true},
		{"dc94d6f", "v0.1.0", true},
		{"dev", "v0.1.0", true},
		{"v0.1.0-3-gabcdef", "v0.1.0", false},
		{"v0.1.0-3-gabcdef", "v0.1.1", true},
		{"v0.1.0", "nightly", false},
	}
	for _, c := range cases {
		if got := newerVersion(c.cur, c.latest); got != c.want {
			t.Errorf("newerVersion(%q,%q)=%v", c.cur, c.latest, got)
		}
	}
}

func TestResolveHLSDirect(t *testing.T) {
	muxed := "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1000000,RESOLUTION=640x360\nlow/index.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=3000000,RESOLUTION=1280x720\nhd/index.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=6000000,RESOLUTION=1920x1080\nfhd/index.m3u8\n"
	sep := "#EXTM3U\n#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"a\",NAME=\"Deutsch\",DEFAULT=YES,URI=\"audio.m3u8\"\n#EXT-X-STREAM-INF:BANDWIDTH=3000000,RESOLUTION=1280x720,AUDIO=\"a\"\nhd.m3u8\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/muxed/master.m3u8":
			io.WriteString(w, muxed)
		case "/sep/master.m3u8":
			io.WriteString(w, sep)
		}
	}))
	defer srv.Close()
	br, direct := resolveHLS(context.Background(), srv.URL+"/muxed/master.m3u8", 720)
	if br != 3000000 || direct != srv.URL+"/muxed/hd/index.m3u8" {
		t.Fatalf("muxed: %d %q", br, direct)
	}
	br, direct = resolveHLS(context.Background(), srv.URL+"/sep/master.m3u8", 720)
	if br != 3000000 || direct != "" {
		t.Fatalf("separate audio must keep master: %d %q", br, direct)
	}
}

func TestReduceMaster(t *testing.T) {
	master := `#EXTM3U
#EXT-X-VERSION:4
#EXT-X-MEDIA:TYPE=AUDIO,LANGUAGE="de",NAME="Deutsch",AUTOSELECT=YES,DEFAULT=YES,GROUP-ID="program_audio",URI="masteraudio1.m3u8"
#EXT-X-MEDIA:TYPE=AUDIO,LANGUAGE="de",NAME="Klare Sprache",AUTOSELECT=YES,DEFAULT=NO,GROUP-ID="program_audio",URI="masteraudio2.m3u8"
#EXT-X-MEDIA:TYPE=SUBTITLES,NAME="Deutsch",DEFAULT=YES,GROUP-ID="subs",URI="mastersubs.m3u8"
#EXT-X-STREAM-INF:BANDWIDTH=2147200,CODECS="avc1.4d401f,mp4a.40.2",RESOLUTION=640x360,AUDIO="program_audio",SUBTITLES="subs"
master360p1200.m3u8
#EXT-X-I-FRAME-STREAM-INF:BANDWIDTH=1003200,RESOLUTION=640x360,URI="i.m3u8"
#EXT-X-STREAM-INF:BANDWIDTH=8500800,CODECS="avc1.64002a,mp4a.40.2",RESOLUTION=1920x1080,AUDIO="program_audio",SUBTITLES="subs"
master1080p5000.m3u8
#EXT-X-STREAM-INF:BANDWIDTH=5491200,CODECS="avc1.640020,mp4a.40.2",RESOLUTION=1280x720,FRAME-RATE=50.000,AUDIO="program_audio",SUBTITLES="subs"
master720p3200.m3u8
`
	base, _ := url.Parse("https://cdn.example/live/de/master.m3u8")
	out, ok := reduceMaster(master, base, 720, "normal")
	if !ok || !strings.Contains(out, "https://cdn.example/live/de/master720p3200.m3u8") ||
		!strings.Contains(out, `URI="https://cdn.example/live/de/masteraudio1.m3u8"`) ||
		strings.Contains(out, "1080") || strings.Contains(out, "subs") || strings.Contains(out, "audio2") {
		t.Fatalf("normal:\n%s", out)
	}
	out, _ = reduceMaster(master, base, 720, "klare_sprache")
	if !strings.Contains(out, "masteraudio2.m3u8") || strings.Contains(out, "masteraudio1") {
		t.Fatalf("klare sprache:\n%s", out)
	}
}

func TestAppPlayerProtocol(t *testing.T) {
	m := NewMPV("", nil)
	m.AppListen = "127.0.0.1:18556"
	started := make(chan bool, 1)
	go m.Run(func() { started <- true })
	var c net.Conn
	var err error
	for i := 0; i < 50; i++ {
		if c, err = net.Dial("tcp", m.AppListen); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	<-started
	// Fake-App: beantwortet jeden Befehl, merkt sich den letzten
	got := make(chan map[string]any, 4)
	go func() {
		sc := bufio.NewScanner(c)
		for sc.Scan() {
			var msg map[string]any
			_ = json.Unmarshal(sc.Bytes(), &msg)
			got <- msg
			b, _ := json.Marshal(map[string]any{"request_id": msg["request_id"], "error": "success", "data": 1.5})
			c.Write(append(b, '\n'))
		}
	}()
	if v, err := m.Get("time-pos"); err != nil || v != 1.5 {
		t.Fatalf("get: %v %v", v, err)
	}
	<-got
	m.Overlay(ovBanner, "x", map[string]any{"kind": "banner", "title": "1  Das Erste"})
	msg := <-got
	cmd, _ := msg["command"].(map[string]any)
	osd, _ := cmd["osd"].(map[string]any)
	if osd["title"] != "1  Das Erste" {
		t.Fatalf("overlay: %v", msg)
	}
	c.Write([]byte(`{"event":"key","code":"a19","action":"down"}` + "\n"))
	select {
	case ev := <-m.Events:
		if ev["code"] != "a19" {
			t.Fatalf("event %v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("no key event")
	}
	if km := defaultKeymap(); km["a19"] != "next" || km["a7"] != "0" || km["a23"] != "info" {
		t.Fatal("android keymap")
	}
}

func TestWithTuner(t *testing.T) {
	in := "rtsp://10.0.0.5/?src=1&freq=11494&pol=h&msys=dvbs2&sr=22000&pids=0,5100"
	if got := withTuner(in, 0); got != in {
		t.Fatalf("auto changed url: %s", got)
	}
	want := "rtsp://10.0.0.5/?src=1&freq=11494&pol=h&msys=dvbs2&sr=22000&pids=0,5100&fe=3"
	if got := withTuner(in, 3); got != want {
		t.Fatalf("got %s", got)
	}
	if got := withTuner(in+"&fe=1", 2); got != strings.Replace(want, "fe=3", "fe=2", 1) {
		t.Fatalf("replace: %s", got)
	}
}
