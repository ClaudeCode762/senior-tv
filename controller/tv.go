package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ovBanner = 10
	ovClock  = 11
	ovStatus = 12
	ovSetup  = 13
)

// TV is the central state machine: which channel plays, overlays, error handling.
type TV struct {
	mpv   *MPV
	store *Store
	log   *EventLog

	mu        sync.Mutex
	cfg       *Config
	base      *ChannelFile
	state     State
	list      []*Channel
	cur       int // index in list, -1 = nothing
	prev      int
	srcIdx    int
	playing   bool // true once mpv reported playback
	loadGen   int
	digits    string
	digitTmr  *time.Timer
	bannerTmr *time.Timer
	lastKey   time.Time
	lastZap   time.Time
	sleeping  bool
	asking    bool
	loadedGen int         // loadGen whose stream mpv has opened (file-loaded)
	holdCode  string      // key currently held (for long press)
	holdTimer *time.Timer // fires after LongPress
	// OnLongPress is called (in its own goroutine) when OK/Info is held for LongPress.
	OnLongPress func()
	// OnPower is called (in its own goroutine) for the power key.
	OnPower   func()
	status    string // currently shown status message
	lastPos   float64
	stallSecs int

	learn chan string // non-nil while the web interface waits for a key
	extra string      // extra status line (e.g. hotspot info)
	setup *SetupInfo  // first-setup screen with QR codes (nil = hidden)
	tvOff bool        // Fernseher per CEC ausgeschaltet
	proxy *StreamProxy
}

func NewTV(m *MPV, store *Store, cfg *Config, base *ChannelFile, elog *EventLog) *TV {
	tv := &TV{mpv: m, store: store, cfg: cfg, base: base, cur: -1, prev: -1, log: elog, lastKey: time.Now()}
	tv.state = store.LoadState()
	tv.rebuildLocked()
	return tv
}

func (tv *TV) rebuildLocked() {
	var curID string
	if tv.cur >= 0 && tv.cur < len(tv.list) {
		curID = tv.list[tv.cur].ID
	}
	tv.list = visibleChannels(tv.base, tv.cfg)
	tv.cur = tv.indexOf(curID)
	tv.prev = -1
}

func (tv *TV) indexOf(id string) int {
	for i, c := range tv.list {
		if c.ID == id {
			return i
		}
	}
	return -1
}

// OnMPVStart is called whenever mpv (re)starts: apply settings, play current channel.
func (tv *TV) OnMPVStart() {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	tv.applySettingsLocked()
	tv.drawSetupLocked()
	idx := tv.cur
	if idx < 0 {
		start := tv.cfg.StartChannel
		if start == "last" || start == "" {
			start = tv.state.LastChannel
		}
		idx = tv.indexOf(start)
		if idx < 0 && len(tv.list) > 0 {
			idx = 0
		}
	}
	if tv.sleeping {
		tv.showStatusLocked("Ausgeschaltet", "Taste drücken zum Einschalten")
		return
	}
	tv.playLocked(idx, true)
	tv.updateClockLocked()
}

func (tv *TV) applySettingsLocked() {
	c := tv.cfg
	_ = tv.mpv.Set("sub-scale", c.SubScale)
	_ = tv.mpv.Set("alang", "de,deu,ger")
	tv.applyChannelSettingsLocked()
}

func (tv *TV) applyChannelSettingsLocked() {
	id := ""
	if tv.cur >= 0 && tv.cur < len(tv.list) {
		id = tv.list[tv.cur].ID
	}
	vol := tv.cfg.Volume + tv.cfg.ChannelVolume[id]
	if vol < 0 {
		vol = 0
	}
	if vol > 130 {
		vol = 130
	}
	_ = tv.mpv.Set("volume", vol)
	subs := tv.cfg.Subtitles
	if v, ok := tv.cfg.SubtitlesFor[id]; ok {
		subs = v
	}
	_ = tv.mpv.Set("sub-visibility", subs)
	if subs {
		_ = tv.mpv.Set("sid", "auto")
	}
}

func (tv *TV) playLocked(idx int, force bool) {
	if len(tv.list) == 0 {
		tv.showStatusLocked("Keine Sender eingerichtet", "Bitte über das Webinterface einrichten")
		return
	}
	if idx < 0 {
		idx = 0
	}
	idx %= len(tv.list)
	if idx == tv.cur && !force {
		tv.showBannerLocked()
		return
	}
	if tv.cur >= 0 && tv.cur != idx {
		tv.prev = tv.cur
	}
	tv.cur = idx
	tv.srcIdx = 0
	tv.state.LastChannel = tv.list[idx].ID
	go tv.store.SaveState(tv.state)
	tv.showBannerLocked()
	tv.loadSourceLocked()
}

// startTimeout: how long a source may take to start playing. Small boards
// (Pi Zero W / Zero 2 W, Pi 1–3) need far longer for TLS and probing.
func startTimeout() time.Duration {
	if slowDevice() {
		return 60 * time.Second
	}
	return 25 * time.Second
}

var slowOnce sync.Once
var slow bool

func slowDevice() bool {
	slowOnce.Do(func() {
		if runtime.NumCPU() == 1 {
			slow = true
			return
		}
		b, _ := os.ReadFile("/proc/device-tree/model")
		m := string(b)
		for _, k := range []string{"Zero", "Raspberry Pi 3", "Raspberry Pi 2", "Raspberry Pi Model"} {
			if strings.Contains(m, k) {
				slow = true
			}
		}
	})
	return slow
}

// loadSourceLocked starts the current source of the current channel.
func (tv *TV) loadSourceLocked() {
	ch := tv.list[tv.cur]
	srcs := orderedSources(ch, tv.cfg)
	if tv.srcIdx >= len(srcs) {
		tv.srcIdx = 0
		tv.log.Add(fmt.Sprintf("%s: kein Empfang über alle Quellen – neuer Versuch in 15 s", ch.Name))
		tv.showStatusLocked("Kein Empfang", "Bitte kurz warten …")
		_, _ = tv.mpv.Command("stop")
		gen := tv.loadGen + 1
		tv.loadGen = gen
		time.AfterFunc(15*time.Second, func() {
			tv.mu.Lock()
			defer tv.mu.Unlock()
			if tv.loadGen == gen && !tv.sleeping && !tv.tvOff {
				tv.loadSourceLocked()
			}
		})
		return
	}
	src := srcs[tv.srcIdx]
	tv.loadGen++
	gen := tv.loadGen
	tv.playing = false
	tv.stallSecs = 0
	tv.lastPos = -1
	tv.applyChannelSettingsLocked()
	maxH := tv.cfg.MaxHeight
	audioPref := tv.cfg.AudioPref
	tuner := tv.cfg.SatIPTuner
	go func() {
		target := src.URL
		bitrate := "max"
		switch src.Type {
		case "satip":
			if strings.HasPrefix(src.URL, "rtsp://") && tv.proxy != nil {
				target = tv.proxy.URL(withTuner(src.URL, tuner)) // eigener SAT>IP-Client → lokaler HTTP-Stream
			}
		case "hls":
			br, direct := resolveHLS(context.Background(), src.URL, maxH)
			if br > 0 {
				bitrate = strconv.Itoa(br)
			}
			switch {
			case direct != "":
				target = direct // Ton im Video: Variante direkt
			case br > 0 && tv.proxy != nil:
				// getrennter Ton: verkleinerte Playlist (eine Qualität, eine Tonspur)
				target = tv.proxy.HLSURL(src.URL, maxH, audioPref)
			}
		}
		tv.mu.Lock()
		defer tv.mu.Unlock()
		if gen != tv.loadGen {
			return // user switched meanwhile
		}
		_ = tv.mpv.Set("hls-bitrate", bitrate)
		if _, err := tv.mpv.Command("loadfile", target, "replace"); err != nil {
			log.Printf("loadfile: %v", err)
		}
		// if nothing plays in time, try the next source; once the stream is
		// open (file-loaded) it gets extra time to buffer the first picture
		var check func(extended bool)
		check = func(extended bool) {
			tv.mu.Lock()
			defer tv.mu.Unlock()
			if gen != tv.loadGen || tv.playing || tv.sleeping || tv.tvOff {
				return
			}
			if !extended && tv.loadedGen == gen {
				time.AfterFunc(30*time.Second, func() { check(true) })
				return
			}
			tv.log.Add(fmt.Sprintf("%s: Zeitüberschreitung (%s)", ch.Name, src.Type))
			tv.srcIdx++
			tv.loadSourceLocked()
		}
		time.AfterFunc(startTimeout(), func() { check(false) })
	}()
}

// HandleMPVEvent reacts to mpv events (playback started / failed).
func (tv *TV) HandleMPVEvent(ev map[string]any) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	switch ev["event"] {
	case "file-loaded":
		tv.loadedGen = tv.loadGen
		go tv.selectAudio(tv.cfg.AudioPref)
	case "playback-restart":
		if !tv.playing {
			tv.playing = true
			tv.clearStatusLocked()
		}
	case "end-file":
		reason, _ := ev["reason"].(string)
		if reason == "error" && tv.cur >= 0 && !tv.sleeping && !tv.tvOff {
			ch := tv.list[tv.cur]
			msg := fmt.Sprintf("%v", ev["file_error"])
			if tv.proxy != nil {
				if e := tv.proxy.TakeErr(); e != "" {
					msg = "SAT>IP: " + e
				}
			}
			tv.log.Add(fmt.Sprintf("%s: Stream-Fehler (%s)", ch.Name, msg))
			tv.srcIdx++
			tv.loadSourceLocked()
		} else if reason == "eof" && tv.cur >= 0 && !tv.sleeping && !tv.tvOff {
			// live streams should never end – reload
			tv.loadSourceLocked()
		}
	}
}

// Watchdog: every 5 s check that time-pos advances; reload after 30 s stall.
func (tv *TV) Watchdog() {
	for range time.Tick(5 * time.Second) {
		tv.mu.Lock()
		if tv.sleeping || tv.tvOff || !tv.playing || tv.cur < 0 {
			tv.mu.Unlock()
			continue
		}
		tv.mu.Unlock()
		v, err := tv.mpv.Get("time-pos")
		pos, _ := v.(float64)
		tv.mu.Lock()
		if err == nil && pos != tv.lastPos {
			tv.lastPos = pos
			tv.stallSecs = 0
		} else {
			tv.stallSecs += 5
			if tv.stallSecs >= 30 {
				tv.log.Add(fmt.Sprintf("%s: Bild hängt – neu laden", tv.list[tv.cur].Name))
				tv.showStatusLocked("Kein Empfang", "Bitte kurz warten …")
				tv.loadSourceLocked()
			}
		}
		tv.mu.Unlock()
	}
}

// Ticker: clock overlay + sleep timer.
func (tv *TV) Ticker() {
	for range time.Tick(15 * time.Second) {
		tv.mu.Lock()
		tv.updateClockLocked()
		if h := tv.cfg.SleepHours; h > 0 && !tv.sleeping && !tv.tvOff {
			idle := time.Since(tv.lastKey)
			limit := time.Duration(h) * time.Hour
			if idle > limit+5*time.Minute {
				tv.sleeping, tv.asking = true, false
				tv.loadGen++
				_, _ = tv.mpv.Command("stop")
				tv.log.Add("Automatisch ausgeschaltet (keine Taste gedrückt)")
				tv.showStatusLocked("Ausgeschaltet", "Taste drücken zum Einschalten")
			} else if idle > limit && !tv.asking {
				tv.asking = true
				tv.showStatusLocked("Schauen Sie noch?", "Bitte eine Taste drücken")
			}
		}
		tv.mu.Unlock()
	}
}

// HandleKey processes one key event from the remote.
// LongPress is how long OK/Info must be held to open the setup WiFi.
var LongPress = 5 * time.Second

func (tv *TV) startHoldLocked(code string) {
	if tv.holdTimer != nil {
		tv.holdTimer.Stop()
	}
	tv.holdCode = code
	var t *time.Timer
	t = time.AfterFunc(LongPress, func() {
		tv.mu.Lock()
		fire := tv.holdTimer == t
		tv.holdTimer = nil
		cb := tv.OnLongPress
		tv.mu.Unlock()
		if fire && cb != nil {
			cb()
		}
	})
	tv.holdTimer = t
}

func (tv *TV) HandleKey(ev KeyEvent) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if ev.Release {
		if ev.Code == tv.holdCode && tv.holdTimer != nil {
			tv.holdTimer.Stop()
			tv.holdTimer = nil
		}
		return
	}
	if !ev.Repeat && tv.learn == nil && tv.cfg.Keymap[ev.Code] == "info" {
		tv.startHoldLocked(ev.Code)
	}
	if tv.learn != nil && !ev.Repeat {
		select {
		case tv.learn <- ev.Code:
		default:
		}
		return
	}
	action, ok := tv.cfg.Keymap[ev.Code]
	if !ok {
		return
	}
	tv.lastKey = time.Now()
	if action == "power" {
		if !ev.Repeat && tv.OnPower != nil {
			go tv.OnPower()
		}
		return
	}
	if tv.tvOff {
		tv.tvOff = false
		tv.playLocked(tv.cur, true)
		return
	}
	if tv.asking {
		tv.asking = false
		tv.clearStatusLocked()
		return
	}
	if tv.sleeping {
		if ev.Repeat {
			return
		}
		tv.sleeping = false
		tv.clearStatusLocked()
		tv.playLocked(tv.cur, true)
		return
	}
	switch action {
	case "next", "prev":
		if ev.Repeat && time.Since(tv.lastZap) < time.Duration(tv.cfg.RepeatMS)*time.Millisecond {
			return
		}
		if !ev.Repeat && time.Since(tv.lastZap) < 150*time.Millisecond {
			return // Prellschutz
		}
		tv.lastZap = time.Now()
		n := len(tv.list)
		if n == 0 {
			return
		}
		if action == "next" {
			tv.playLocked((tv.cur+1)%n, false)
		} else {
			tv.playLocked((tv.cur-1+n)%n, false)
		}
	case "info":
		if !ev.Repeat {
			tv.showBannerLocked()
		}
	case "back":
		if !ev.Repeat && tv.prev >= 0 && tv.prev < len(tv.list) {
			tv.playLocked(tv.prev, false)
		}
	case "vol_up", "vol_down":
		d := 5
		if action == "vol_down" {
			d = -5
		}
		v := tv.cfg.Volume + d
		if v < 0 {
			v = 0
		}
		if v > 130 {
			v = 130
		}
		tv.cfg.Volume = v
		tv.applyChannelSettingsLocked()
		go tv.store.SaveConfig(tv.cfg)
		tv.flashLocked(fmt.Sprintf("Lautstärke %d", v))
	case "mute":
		if !ev.Repeat {
			_, _ = tv.mpv.Command("cycle", "mute")
			if m, _ := tv.mpv.Get("mute"); m == true {
				tv.flashLocked("Ton aus")
			} else {
				tv.flashLocked("Ton an")
			}
		}
	default:
		if len(action) == 1 && action[0] >= '0' && action[0] <= '9' && tv.cfg.DirectDial && !ev.Repeat {
			tv.digits += action
			if len(tv.digits) > 2 {
				tv.digits = action
			}
			tv.flashLocked(tv.digits + " –")
			if tv.digitTmr != nil {
				tv.digitTmr.Stop()
			}
			tv.digitTmr = time.AfterFunc(1500*time.Millisecond, func() {
				tv.mu.Lock()
				defer tv.mu.Unlock()
				n, _ := strconv.Atoi(tv.digits)
				tv.digits = ""
				if n >= 1 && n <= len(tv.list) {
					tv.playLocked(n-1, false)
				} else {
					tv.flashLocked(fmt.Sprintf("Sender %d gibt es nicht", n))
				}
			})
		}
	}
}

// ---- overlays ----

func (tv *TV) fs(base float64) int { return int(base * tv.cfg.OSDScale) }

func assEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "{", `\{`)
	return strings.ReplaceAll(s, "}", `\}`)
}

func (tv *TV) bannerText(text string) string {
	return fmt.Sprintf(`{\an7\pos(50,40)\fs%d\bord%d\shad0\1c&HFFFFFF&\3c&H000000&\b1}%s`,
		tv.fs(64), tv.fs(5), assEscape(text))
}

func (tv *TV) showBannerLocked() {
	if tv.cur < 0 || tv.cur >= len(tv.list) {
		return
	}
	text := fmt.Sprintf("%d  %s", tv.cur+1, tv.list[tv.cur].Name)
	sub := time.Now().Format("15:04") + " Uhr"
	ass := tv.bannerText(text) + "\n" + fmt.Sprintf(`{\an7\pos(54,%d)\fs%d\bord%d\shad0\1c&HDDDDDD&\3c&H000000&}%s`,
		40+tv.fs(80), tv.fs(40), tv.fs(4), assEscape(sub))
	tv.setBannerLocked(ass, tv.osd("banner", text, sub), time.Duration(tv.cfg.OSDSeconds)*time.Second)
}

func (tv *TV) flashLocked(text string) {
	tv.setBannerLocked(tv.bannerText(text), tv.osd("banner", text, ""), 2*time.Second)
}

func (tv *TV) setBannerLocked(ass string, osd map[string]any, d time.Duration) {
	tv.mpv.Overlay(ovBanner, ass, osd)
	if tv.bannerTmr != nil {
		tv.bannerTmr.Stop()
	}
	tv.bannerTmr = time.AfterFunc(d, func() { tv.mpv.Overlay(ovBanner, "", nil) })
}

// osd: structured overlay for the player app (Fire TV).
func (tv *TV) osd(kind, title, sub string) map[string]any {
	return map[string]any{"kind": kind, "title": title, "sub": sub, "extra": tv.extra, "scale": tv.cfg.OSDScale}
}

func (tv *TV) showStatusLocked(title, sub string) {
	tv.status = title
	ass := fmt.Sprintf(`{\an5\pos(640,330)\fs%d\bord%d\shad0\b1\1c&HFFFFFF&\3c&H000000&}%s`, tv.fs(72), tv.fs(5), assEscape(title))
	if sub != "" {
		ass += "\n" + fmt.Sprintf(`{\an5\pos(640,%d)\fs%d\bord%d\shad0\1c&HDDDDDD&\3c&H000000&}%s`, 330+tv.fs(90), tv.fs(44), tv.fs(4), assEscape(sub))
	}
	if tv.extra != "" {
		ass += "\n" + fmt.Sprintf(`{\an2\pos(640,690)\fs%d\bord3\shad0\1c&HFFFFFF&\3c&H000000&}%s`, tv.fs(34), assEscape(tv.extra))
	}
	tv.mpv.Overlay(ovStatus, ass, tv.osd("status", title, sub))
}

func (tv *TV) clearStatusLocked() {
	tv.status = ""
	tv.mpv.Overlay(ovStatus, "", nil)
}

func (tv *TV) updateClockLocked() {
	if !tv.cfg.ShowClock {
		tv.mpv.Overlay(ovClock, "", nil)
		return
	}
	now := time.Now().Format("15:04")
	tv.mpv.Overlay(ovClock, fmt.Sprintf(`{\an9\pos(1240,30)\fs%d\bord3\shad0\1c&HFFFFFF&\3c&H000000&}%s`,
		tv.fs(44), now), tv.osd("clock", now, ""))
}

// SetSetup shows (or with nil hides) the first-setup screen with QR codes.
func (tv *TV) SetSetup(s *SetupInfo) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if s.key() == tv.setup.key() {
		return
	}
	tv.setup = s
	tv.drawSetupLocked()
}

func (tv *TV) drawSetupLocked() {
	if tv.setup == nil || (tv.cfg.SetupDone && !tv.setup.Always) {
		tv.mpv.Overlay(ovSetup, "", nil)
		return
	}
	o := tv.osd("setup", tv.setup.Title, "")
	qrs := []map[string]string{}
	for _, q := range tv.setup.QRs {
		qrs = append(qrs, map[string]string{"label": q.Label, "data": q.Data})
	}
	o["qrs"], o["lines"] = qrs, tv.setup.Lines
	tv.mpv.Overlay(ovSetup, assSetup(tv.setup), o)
}

// SetExtra sets a permanent hint at the bottom of status screens (e.g. hotspot details).
func (tv *TV) SetExtra(s string) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if tv.extra == s {
		return
	}
	tv.extra = s
	if s != "" && (tv.status == "" || !tv.playing) {
		tv.showStatusLocked(firstNonEmpty(tv.status, "Einrichtung"), "")
	} else if s == "" && tv.status == "Einrichtung" {
		tv.clearStatusLocked()
	}
}

func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}

// ---- used by the web interface ----

// ReloadSource starts the current channel again (e.g. after a tuner change).
func (tv *TV) ReloadSource() {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if tv.cur >= 0 && !tv.sleeping && !tv.tvOff {
		tv.srcIdx = 0
		tv.loadSourceLocked()
	}
}

func (tv *TV) Config() Config {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	return *tv.cfg
}

// UpdateConfig applies fn to the config, saves and applies it live.
func (tv *TV) UpdateConfig(fn func(c *Config)) error {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	fn(tv.cfg)
	tv.cfg.fillDefaults()
	reconcile(tv.base, tv.cfg)
	if err := tv.store.SaveConfig(tv.cfg); err != nil {
		return err
	}
	tv.rebuildLocked()
	tv.applySettingsLocked()
	tv.updateClockLocked()
	tv.drawSetupLocked()
	if tv.cur < 0 && len(tv.list) > 0 && !tv.sleeping {
		tv.playLocked(0, true)
	}
	return nil
}

func (tv *TV) SetBase(cf *ChannelFile) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	tv.base = cf
	if reconcile(tv.base, tv.cfg) {
		_ = tv.store.SaveConfig(tv.cfg)
	}
	tv.rebuildLocked()
}

func (tv *TV) Base() *ChannelFile {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	return tv.base
}

// CECStandby: the TV was switched off – stop streaming (saves bandwidth).
func (tv *TV) CECStandby() {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if tv.tvOff {
		return
	}
	tv.tvOff = true
	tv.loadGen++
	_, _ = tv.mpv.Command("stop")
	tv.log.Add("Fernseher ausgeschaltet – Wiedergabe pausiert")
}

// TVOff reports whether playback is paused because the TV is off.
func (tv *TV) TVOff() bool {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	return tv.tvOff
}

// CECWake: the TV was switched on – continue with the current channel.
func (tv *TV) CECWake() {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if !tv.tvOff {
		return
	}
	tv.tvOff = false
	tv.lastKey = time.Now()
	tv.log.Add("Fernseher eingeschaltet – Wiedergabe läuft weiter")
	if tv.sleeping {
		tv.sleeping, tv.asking = false, false
		tv.clearStatusLocked()
	}
	tv.playLocked(tv.cur, true)
}

func (tv *TV) PlayID(id string) bool {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	i := tv.indexOf(id)
	if i < 0 {
		return false
	}
	tv.sleeping, tv.asking = false, false
	tv.clearStatusLocked()
	tv.playLocked(i, true)
	return true
}

type Status struct {
	Number   int    `json:"number"`
	Channel  string `json:"channel"`
	ID       string `json:"id"`
	Source   string `json:"source"`
	Playing  bool   `json:"playing"`
	Sleeping bool   `json:"sleeping"`
	Message  string `json:"message"`
}

func (tv *TV) Status() Status {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	s := Status{Playing: tv.playing, Sleeping: tv.sleeping || tv.tvOff, Message: tv.status}
	if tv.cur >= 0 && tv.cur < len(tv.list) {
		c := tv.list[tv.cur]
		s.Number, s.Channel, s.ID = tv.cur+1, c.Name, c.ID
		if srcs := orderedSources(c, tv.cfg); tv.srcIdx < len(srcs) {
			s.Source = srcs[tv.srcIdx].Type
		}
	}
	return s
}

// Learn waits for the next key press (for the "Taste anlernen" function).
func (tv *TV) Learn(ctx context.Context) (string, bool) {
	ch := make(chan string, 1)
	tv.mu.Lock()
	tv.learn = ch
	tv.mu.Unlock()
	defer func() {
		tv.mu.Lock()
		tv.learn = nil
		tv.mu.Unlock()
	}()
	select {
	case code := <-ch:
		return code, true
	case <-ctx.Done():
		return "", false
	}
}

// selectAudio picks "Klare Sprache" or "Audiodeskription" tracks by title if wanted.
func (tv *TV) selectAudio(pref string) {
	var want []string
	switch pref {
	case "klare_sprache":
		want = []string{"klare sprache", "qks"}
	case "audiodeskription":
		want = []string{"audiodeskription", "audio description", "qad"}
	default:
		return
	}
	v, err := tv.mpv.Get("track-list")
	if err != nil {
		return
	}
	tracks, _ := v.([]any)
	for _, t := range tracks {
		m, _ := t.(map[string]any)
		if m["type"] != "audio" {
			continue
		}
		label := strings.ToLower(fmt.Sprint(m["title"], " ", m["lang"]))
		for _, w := range want {
			if strings.Contains(label, w) {
				_ = tv.mpv.Set("aid", m["id"])
				return
			}
		}
	}
}
