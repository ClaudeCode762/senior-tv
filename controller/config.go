package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

const configVersion = 4

// Config is everything the relatives can change in the web interface.
type Config struct {
	Version   int    `json:"version"`
	SetupDone bool   `json:"setup_done"`
	Region    string `json:"region"` // Bundesland-Kürzel, z. B. "NW"

	Order        []string `json:"order"`         // Sender-IDs in Anzeige-Reihenfolge
	Hidden       []string `json:"hidden"`        // ausgeblendete Sender-IDs
	Known        []string `json:"known"`         // alle IDs, die der Nutzer schon gesehen hat (neue → ausgeblendet)
	StartChannel string   `json:"start_channel"` // "last" oder Sender-ID

	Subtitles     bool              `json:"subtitles"`
	SubtitlesFor  map[string]bool   `json:"subtitles_for"` // Abweichung je Sender
	SubScale      float64           `json:"sub_scale"`
	AudioPref     string            `json:"audio_pref"` // normal | klare_sprache | audiodeskription
	OSDScale      float64           `json:"osd_scale"`
	OSDSeconds    int               `json:"osd_seconds"`
	ShowClock     bool              `json:"show_clock"`
	Volume        int               `json:"volume"`
	ChannelVolume map[string]int    `json:"channel_volume"` // Korrektur in Prozentpunkten
	MaxHeight     int               `json:"max_height"`     // 0 = automatisch (720)
	DirectDial    bool              `json:"direct_dial"`
	RepeatMS      int               `json:"repeat_ms"`
	Keymap        map[string]string `json:"keymap"` // Linux-Keycode (oder hat_*) → Aktion
	SleepHours    int               `json:"sleep_hours"`
	CECEnabled    bool              `json:"cec_enabled"` // HDMI-CEC benutzen
	CECStandby    bool              `json:"cec_standby"` // Fernseher aus → Wiedergabe stoppen
	CECKeys       bool              `json:"cec_keys"`    // Tasten der TV-Fernbedienung benutzen
	SourcePref    map[string]string `json:"source_pref"` // je Sender: auto | ip | sat
	ExtraChannels []Channel         `json:"extra_channels"`
	SatIP         SatIPConfig       `json:"satip"`
	SatIPTuner    int               `json:"satip_tuner"` // 0 = Receiver wählt, sonst fester Tuner (fe=)
	ChannelsURL   string            `json:"channels_url"`
}

type SatIPConfig struct {
	Enabled bool              `json:"enabled"`
	Host    string            `json:"host"`
	Name    string            `json:"name"`
	URLs    map[string]string `json:"urls"` // Sender-ID → SAT>IP-URL
}

func defaultConfig() *Config {
	return &Config{
		Version:       configVersion,
		Region:        "",
		StartChannel:  "last",
		SubScale:      1.0,
		AudioPref:     "normal",
		OSDScale:      1.0,
		OSDSeconds:    5,
		Volume:        100,
		MaxHeight:     720,
		DirectDial:    true,
		RepeatMS:      400,
		SleepHours:    0,
		CECEnabled:    true,
		CECStandby:    true,
		CECKeys:       true,
		Keymap:        defaultKeymap(),
		SubtitlesFor:  map[string]bool{},
		ChannelVolume: map[string]int{},
		SourcePref:    map[string]string{},
		SatIP:         SatIPConfig{URLs: map[string]string{}},
		ChannelsURL:   defaultChannelsURL,
	}
}

// defaultChannelsURL: nightly channel list update source (can be changed in the web interface).
const defaultChannelsURL = "https://raw.githubusercontent.com/ClaudeCode762/senior-tv/main/channels/channels.json"

func (c *Config) fillDefaults() {
	d := defaultConfig()
	if c.SubScale <= 0 {
		c.SubScale = d.SubScale
	}
	if c.OSDScale <= 0 {
		c.OSDScale = d.OSDScale
	}
	if c.OSDSeconds <= 0 {
		c.OSDSeconds = d.OSDSeconds
	}
	if c.Volume <= 0 || c.Volume > 130 {
		c.Volume = d.Volume
	}
	if c.MaxHeight <= 0 {
		c.MaxHeight = d.MaxHeight
	}
	if c.RepeatMS <= 0 {
		c.RepeatMS = d.RepeatMS
	}
	if c.AudioPref == "" {
		c.AudioPref = d.AudioPref
	}
	if c.StartChannel == "" {
		c.StartChannel = d.StartChannel
	}
	if len(c.Keymap) == 0 {
		c.Keymap = d.Keymap
	}
	if c.Version < 2 { // v2: HDMI-CEC
		c.CECEnabled, c.CECStandby, c.CECKeys = true, true, true
		defaultCECKeymap(c.Keymap)
	}
	if c.Version < 4 { // v4: Fire-TV-Fernbedienung
		am := map[string]string{}
		defaultAndroidKeymap(am)
		for code, a := range am {
			if _, ok := c.Keymap[code]; !ok {
				c.Keymap[code] = a
			}
		}
	}
	if c.Version < 3 { // v3: Ein/Aus-Taste schaltet den Fernseher per CEC
		for _, code := range powerKeyCodes {
			if _, ok := c.Keymap[code]; !ok {
				c.Keymap[code] = "power"
			}
		}
	}
	if c.SubtitlesFor == nil {
		c.SubtitlesFor = map[string]bool{}
	}
	if c.ChannelVolume == nil {
		c.ChannelVolume = map[string]int{}
	}
	if c.SourcePref == nil {
		c.SourcePref = map[string]string{}
	}
	if c.SatIP.URLs == nil {
		c.SatIP.URLs = map[string]string{}
	}
	c.Version = configVersion
}

// State is runtime data that changes often (kept separate from Config).
type State struct {
	LastChannel string `json:"last_channel"`
}

type Store struct {
	dir string
	mu  sync.Mutex
}

func (s *Store) path(name string) string { return filepath.Join(s.dir, name) }

// LoadConfig reads config.json; if broken it falls back to config.last-good.json.
func (s *Store) LoadConfig() (*Config, string) {
	for _, name := range []string{"config.json", "config.last-good.json"} {
		c := defaultConfig()
		b, err := os.ReadFile(s.path(name))
		if err != nil {
			continue
		}
		if err := json.Unmarshal(b, c); err != nil {
			continue
		}
		c.fillDefaults()
		if name != "config.json" {
			return c, "Einstellungen waren beschädigt – letzte funktionierende Version geladen."
		}
		return c, ""
	}
	return defaultConfig(), ""
}

func (s *Store) SaveConfig(c *Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b, err := os.ReadFile(s.path("config.json")); err == nil && json.Valid(b) {
		_ = writeAtomic(s.path("config.last-good.json"), b)
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(s.path("config.json"), b)
}

func (s *Store) LoadState() State {
	var st State
	if b, err := os.ReadFile(s.path("state.json")); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

func (s *Store) SaveState(st State) {
	b, _ := json.Marshal(st)
	_ = writeAtomic(s.path("state.json"), b)
}

func (s *Store) Reset() error {
	var errs []error
	for _, n := range []string{"config.json", "config.last-good.json", "state.json"} {
		if err := os.Remove(s.path(n)); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
