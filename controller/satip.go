package main

import (
	"bufio"
	"context"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type SatIPServer struct {
	Host     string `json:"host"`
	Name     string `json:"name"`
	Location string `json:"location"`
	Tuners   string `json:"tuners"` // e.g. "DVBS2-4"
}

// DiscoverSatIP sends an SSDP M-SEARCH for SAT>IP servers in the local network.
func DiscoverSatIP(timeout time.Duration) []SatIPServer {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		return nil
	}
	defer conn.Close()
	msg := "M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: urn:ses-com:device:SatIPServer:1\r\n\r\n"
	dst := &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: 1900}
	for i := 0; i < 2; i++ {
		_, _ = conn.WriteToUDP([]byte(msg), dst)
	}
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	seen := map[string]bool{}
	var out []SatIPServer
	buf := make([]byte, 4096)
	for {
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			break
		}
		loc := ""
		sc := bufio.NewScanner(strings.NewReader(string(buf[:n])))
		for sc.Scan() {
			line := sc.Text()
			if i := strings.IndexByte(line, ':'); i > 0 && strings.EqualFold(strings.TrimSpace(line[:i]), "location") {
				loc = strings.TrimSpace(line[i+1:])
			}
		}
		if loc == "" || seen[loc] {
			continue
		}
		seen[loc] = true
		u, err := url.Parse(loc)
		if err != nil {
			continue
		}
		s := SatIPServer{Host: u.Hostname(), Location: loc, Name: u.Hostname()}
		describeSatIP(&s)
		out = append(out, s)
	}
	return out
}

func describeSatIP(s *SatIPServer) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, s.Location, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	var d struct {
		Device struct {
			FriendlyName string `xml:"friendlyName"`
			ModelName    string `xml:"modelName"`
			Cap          string `xml:"X_SATIPCAP"`
		} `xml:"device"`
	}
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&d); err == nil {
		if d.Device.FriendlyName != "" {
			s.Name = d.Device.FriendlyName
		}
		if d.Device.ModelName != "" && d.Device.ModelName != s.Name {
			s.Name += " (" + d.Device.ModelName + ")"
		}
		s.Tuners = d.Device.Cap
	}
}

type M3UEntry struct {
	Name string
	URL  string
}

func parseM3U(r io.Reader) []M3UEntry {
	var out []M3UEntry
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	name := ""
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "#EXTINF"):
			if i := strings.LastIndexByte(line, ','); i >= 0 {
				name = strings.TrimSpace(line[i+1:])
			}
		case line == "" || strings.HasPrefix(line, "#"):
		default:
			if name != "" {
				out = append(out, M3UEntry{Name: name, URL: line})
			}
			name = ""
		}
	}
	return out
}

// ImportResult describes what an M3U import did.
type ImportResult struct {
	Matched []string `json:"matched"` // existing channels that got a SAT>IP source
	Added   []string `json:"added"`   // new channels (e.g. private channels)
	Skipped int      `json:"skipped"` // radio, duplicates, encrypted …
}

// importSatIPM3U assigns SAT>IP URLs to known channels by name; unknown TV channels
// are added as extra channels (group "private" if they look like one).
func importSatIPM3U(entries []M3UEntry, base *ChannelFile, cfg *Config, host string) ImportResult {
	var res ImportResult
	byName := map[string]string{}
	for _, c := range base.Channels {
		byName[normName(c.Name)] = c.ID
		for _, alias := range satAliases[c.ID] {
			byName[normName(alias)] = c.ID
		}
	}
	existingExtra := map[string]bool{}
	for _, c := range cfg.ExtraChannels {
		existingExtra[c.ID] = true
		byName[normName(c.Name)] = c.ID
	}
	if cfg.SatIP.URLs == nil {
		cfg.SatIP.URLs = map[string]string{}
	}
	for _, e := range entries {
		u := e.URL
		if host != "" {
			u = strings.ReplaceAll(u, "sat.ip", host) // some receivers export a placeholder host
		}
		if !strings.HasPrefix(u, "rtsp://") && !strings.HasPrefix(u, "http://") {
			res.Skipped++
			continue
		}
		key := normName(e.Name)
		if id, ok := byName[key]; ok {
			if _, dup := cfg.SatIP.URLs[id]; !dup {
				cfg.SatIP.URLs[id] = u
				res.Matched = append(res.Matched, e.Name)
			} else {
				res.Skipped++
			}
			continue
		}
		if !looksLikeTV(e.Name) {
			res.Skipped++
			continue
		}
		id := "sat-" + key
		if existingExtra[id] {
			res.Skipped++
			continue
		}
		existingExtra[id] = true
		byName[key] = id
		cfg.ExtraChannels = append(cfg.ExtraChannels, Channel{ID: id, Name: e.Name, Group: "private", Rank: 200})
		cfg.SatIP.URLs[id] = u
		res.Added = append(res.Added, e.Name)
	}
	return res
}

var satAliases = map[string][]string{
	"daserste":     {"Das Erste HD", "ARD", "Das Erste"},
	"zdf":          {"ZDF HD"},
	"3sat":         {"3sat HD"},
	"arte":         {"arte HD", "ARTE"},
	"phoenix":      {"phoenix HD"},
	"tagesschau24": {"tagesschau24 HD"},
	"one":          {"ONE HD", "One"},
	"zdfneo":       {"zdf_neo HD", "zdfneo HD", "ZDFneo"},
	"zdfinfo":      {"ZDFinfo HD", "zdfinfo"},
	"kika":         {"KiKA HD", "KIKA HD"},
	"ardalpha":     {"ARD alpha HD", "ARD-alpha", "BR-alpha"},
	"hr":           {"hr-fernsehen HD", "HR Fernsehen"},
	"sr":           {"SR Fernsehen HD", "SR Fernsehen"},
	"wdr":          {"WDR HD Köln", "WDR HD", "WDR Köln"},
	"br-sued":      {"BR Fernsehen Süd HD", "BR Süd HD"},
	"br-nord":      {"BR Fernsehen Nord HD", "BR Nord HD"},
	"ndr-nds":      {"NDR FS NDS HD", "NDR Niedersachsen HD"},
	"ndr-sh":       {"NDR FS SH HD", "NDR Schleswig-Holstein HD"},
	"ndr-hh":       {"NDR FS HH HD", "NDR Hamburg HD"},
	"ndr-mv":       {"NDR FS MV HD", "NDR Mecklenburg-Vorpommern HD"},
	"mdr-sn":       {"MDR Sachsen HD"},
	"mdr-st":       {"MDR Sachsen-Anhalt HD", "MDR S-Anhalt HD"},
	"mdr-th":       {"MDR Thüringen HD"},
	"rbb-berlin":   {"rbb Berlin HD"},
	"rbb-bb":       {"rbb Brandenburg HD"},
	"swr-bw":       {"SWR BW HD", "SWR Baden-Württemberg HD"},
	"swr-rp":       {"SWR RP HD", "SWR Rheinland-Pfalz HD"},
	"dw":           {"DW", "Deutsche Welle"},
}

func looksLikeTV(name string) bool {
	l := strings.ToLower(name)
	for _, radio := range []string{"radio", "fm", "dlf", "deutschlandfunk", "bayern 1", "bayern 3", "antenne", "wdr 2", "wdr 4", "ndr 2", "swr3", "hr3", "1live"} {
		if strings.Contains(l, radio) {
			return false
		}
	}
	return true
}
