package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

type Source struct {
	Type string `json:"type"` // hls | satip | url
	URL  string `json:"url"`
}

type Channel struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Group   string   `json:"group,omitempty"`   // national | regional | private | extra
	Regions []string `json:"regions,omitempty"` // Bundesländer, für die das der Regionalsender ist
	Rank    int      `json:"rank,omitempty"`    // Standard-Reihenfolge (kleiner = weiter vorn)
	Sources []Source `json:"sources"`
}

type ChannelFile struct {
	Version  int       `json:"version"`
	Channels []Channel `json:"channels"`
}

func loadChannelFile(path string) (*ChannelFile, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cf ChannelFile
	if err := json.Unmarshal(b, &cf); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(cf.Channels) == 0 {
		return nil, fmt.Errorf("%s: keine Sender", path)
	}
	return &cf, nil
}

var regionNames = map[string]string{
	"BW": "Baden-Württemberg", "BY": "Bayern", "BE": "Berlin", "BB": "Brandenburg",
	"HB": "Bremen", "HH": "Hamburg", "HE": "Hessen", "MV": "Mecklenburg-Vorpommern",
	"NI": "Niedersachsen", "NW": "Nordrhein-Westfalen", "RP": "Rheinland-Pfalz",
	"SL": "Saarland", "SN": "Sachsen", "ST": "Sachsen-Anhalt", "SH": "Schleswig-Holstein",
	"TH": "Thüringen",
}

// allChannels merges shipped channels, user-defined extra channels and SAT>IP URLs.
func allChannels(base *ChannelFile, cfg *Config) map[string]*Channel {
	m := map[string]*Channel{}
	for i := range base.Channels {
		c := base.Channels[i]
		c.Sources = append([]Source(nil), c.Sources...)
		m[c.ID] = &c
	}
	for i := range cfg.ExtraChannels {
		c := cfg.ExtraChannels[i]
		c.Sources = append([]Source(nil), c.Sources...)
		if c.Group == "" {
			c.Group = "extra"
		}
		m[c.ID] = &c
	}
	if cfg.SatIP.Enabled {
		for id, u := range cfg.SatIP.URLs {
			if c, ok := m[id]; ok {
				c.Sources = append([]Source{{Type: "satip", URL: u}}, c.Sources...)
			}
		}
	}
	return m
}

// defaultOrder: Das Erste, ZDF, eigener Regionalsender, dann nach Rang.
// Fremde Regionalsender sind ausgeblendet.
func defaultOrder(base *ChannelFile, cfg *Config) (order, hidden []string) {
	all := allChannels(base, cfg)
	list := make([]*Channel, 0, len(all))
	for _, c := range all {
		list = append(list, c)
	}
	isOwnRegion := func(c *Channel) bool {
		for _, r := range c.Regions {
			if r == cfg.Region {
				return true
			}
		}
		return false
	}
	key := func(c *Channel) int {
		r := c.Rank
		if r == 0 {
			r = 1000
		}
		if c.Group == "regional" {
			if isOwnRegion(c) {
				return 3 // Platz 3
			}
			return 500 + r
		}
		return r
	}
	sortSlice(list, func(a, b *Channel) bool {
		ka, kb := key(a), key(b)
		if ka != kb {
			return ka < kb
		}
		return a.Name < b.Name
	})
	ownSeen := false
	for _, c := range list {
		order = append(order, c.ID)
		if c.Group == "regional" {
			if isOwnRegion(c) && !ownSeen {
				ownSeen = true
				continue
			}
			hidden = append(hidden, c.ID)
		}
	}
	return
}

// reconcile adds channels unknown to the user's order (new in update) at the end, hidden.
func reconcile(base *ChannelFile, cfg *Config) bool {
	all := allChannels(base, cfg)
	changed := false
	if len(cfg.Order) == 0 {
		cfg.Order, cfg.Hidden = defaultOrder(base, cfg)
		cfg.Known = nil
		for id := range all {
			cfg.Known = append(cfg.Known, id)
		}
		return true
	}
	known := toSet(cfg.Known)
	inOrder := toSet(cfg.Order)
	def, _ := defaultOrder(base, cfg)
	for _, id := range def {
		if _, ok := inOrder[id]; ok {
			continue
		}
		cfg.Order = append(cfg.Order, id)
		if _, wasKnown := known[id]; !wasKnown {
			cfg.Hidden = append(cfg.Hidden, id)
		}
		changed = true
	}
	for id := range all {
		if _, ok := known[id]; !ok {
			cfg.Known = append(cfg.Known, id)
			changed = true
		}
	}
	return changed
}

// visibleChannels returns the channel list as the TV shows it (number = index+1).
func visibleChannels(base *ChannelFile, cfg *Config) []*Channel {
	all := allChannels(base, cfg)
	hidden := toSet(cfg.Hidden)
	var out []*Channel
	for _, id := range cfg.Order {
		c, ok := all[id]
		if !ok {
			continue
		}
		if _, h := hidden[id]; h {
			continue
		}
		if !hasUsableSource(c, cfg) {
			continue
		}
		out = append(out, c)
	}
	return out
}

func hasUsableSource(c *Channel, cfg *Config) bool {
	for _, s := range orderedSources(c, cfg) {
		if s.URL != "" {
			return true
		}
	}
	return false
}

// orderedSources applies the per-channel source preference (auto | ip | sat).
func orderedSources(c *Channel, cfg *Config) []Source {
	pref := cfg.SourcePref[c.ID]
	var sat, other []Source
	for _, s := range c.Sources {
		if s.Type == "satip" {
			if cfg.SatIP.Enabled {
				sat = append(sat, s)
			}
		} else {
			other = append(other, s)
		}
	}
	switch pref {
	case "ip":
		if len(other) > 0 {
			return other
		}
		return sat
	case "sat":
		if len(sat) > 0 {
			return sat
		}
		return other
	}
	return append(sat, other...)
}

func toSet(l []string) map[string]struct{} {
	m := make(map[string]struct{}, len(l))
	for _, s := range l {
		m[s] = struct{}{}
	}
	return m
}

func sortSlice[T any](s []T, less func(a, b T) bool) {
	// insertion sort – lists are tiny
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && less(s[j], s[j-1]); j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func normName(s string) string {
	s = strings.ToLower(s)
	for _, suf := range []string{" hd", " sd", " uhd", " fernsehen", "-fernsehen", " tv"} {
		s = strings.TrimSuffix(s, suf)
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == 'ä' || r == 'ö' || r == 'ü' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
