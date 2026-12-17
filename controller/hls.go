package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type hlsVariant struct {
	Bandwidth int
	Height    int
	URI       string
}

type hlsMaster struct {
	Variants []hlsVariant
	// SeparateAudio: audio comes as its own rendition (EXT-X-MEDIA TYPE=AUDIO with URI),
	// so the master playlist must be played to get sound.
	SeparateAudio bool
}

func parseMaster(r io.Reader) []hlsVariant { return parseMasterFull(r).Variants }

func parseMasterFull(r io.Reader) hlsMaster {
	var m hlsMaster
	out := []hlsVariant{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	pending := -1
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "#EXT-X-MEDIA:") {
			a := parseAttrs(strings.TrimPrefix(line, "#EXT-X-MEDIA:"))
			if a["TYPE"] == "AUDIO" && a["URI"] != "" {
				m.SeparateAudio = true
			}
			continue
		}
		if line != "" && !strings.HasPrefix(line, "#") {
			if pending >= 0 {
				out[pending].URI = line
				pending = -1
			}
			continue
		}
		if !strings.HasPrefix(line, "#EXT-X-STREAM-INF:") {
			continue
		}
		attrs := parseAttrs(strings.TrimPrefix(line, "#EXT-X-STREAM-INF:"))
		v := hlsVariant{}
		v.Bandwidth, _ = strconv.Atoi(attrs["BANDWIDTH"])
		if res := attrs["RESOLUTION"]; res != "" {
			if i := strings.IndexByte(res, 'x'); i > 0 {
				v.Height, _ = strconv.Atoi(res[i+1:])
			}
		}
		if v.Bandwidth > 0 {
			out = append(out, v)
			pending = len(out) - 1
		}
	}
	m.Variants = out
	return m
}

func parseAttrs(s string) map[string]string {
	m := map[string]string{}
	for len(s) > 0 {
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			break
		}
		key := strings.TrimSpace(s[:eq])
		s = s[eq+1:]
		var val string
		if strings.HasPrefix(s, `"`) {
			end := strings.IndexByte(s[1:], '"')
			if end < 0 {
				val, s = s[1:], ""
			} else {
				val, s = s[1:end+1], s[end+2:]
			}
		} else {
			end := strings.IndexByte(s, ',')
			if end < 0 {
				val, s = s, ""
			} else {
				val, s = s[:end], s[end:]
			}
		}
		m[key] = val
		s = strings.TrimPrefix(s, ",")
	}
	return m
}

// pickBitrate returns the bandwidth of the best variant with height <= maxHeight.
// The value is passed to mpv as --hls-bitrate so that mpv keeps the separate
// audio and subtitle renditions of the master playlist.
// Returns 0 if nothing could be determined (mpv then uses its default).
func pickBitrate(vs []hlsVariant, maxHeight int) int {
	best, lowest := 0, 0
	for _, v := range vs {
		if lowest == 0 || v.Bandwidth < lowest {
			lowest = v.Bandwidth
		}
		if v.Height > 0 && v.Height <= maxHeight && v.Bandwidth > best {
			best = v.Bandwidth
		}
	}
	if best == 0 {
		return lowest
	}
	return best
}

func resolveHLSBitrate(ctx context.Context, url string, maxHeight int) int {
	br, _ := resolveHLS(ctx, url, maxHeight)
	return br
}

// reduceMaster rewrites a master playlist to just the variant for maxHeight
// and one audio rendition (chosen by pref), with absolute URLs. The player
// then opens two playlists instead of every variant, audio and subtitle
// playlist – a big difference on a Raspberry Pi Zero.
func reduceMaster(body string, base *url.URL, maxHeight int, pref string) (string, bool) {
	m := parseMasterFull(strings.NewReader(body))
	br := pickBitrate(m.Variants, maxHeight)
	if br == 0 {
		return "", false
	}
	abs := func(u string) string {
		if r, err := base.Parse(u); err == nil {
			return r.String()
		}
		return u
	}
	var want []string
	switch pref {
	case "klare_sprache":
		want = []string{"klare sprache", "qks"}
	case "audiodeskription":
		want = []string{"audiodeskription", "audio description", "qad"}
	}
	type media struct{ attrs map[string]string }
	var audio []media
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	var variantLine, variantURI string
	for i := 0; i < len(lines); i++ {
		l := strings.TrimSpace(lines[i])
		switch {
		case strings.HasPrefix(l, "#EXT-X-MEDIA:"):
			a := parseAttrs(strings.TrimPrefix(l, "#EXT-X-MEDIA:"))
			if a["TYPE"] == "AUDIO" && a["URI"] != "" {
				audio = append(audio, media{a})
			}
		case strings.HasPrefix(l, "#EXT-X-STREAM-INF:") && variantLine == "":
			a := parseAttrs(strings.TrimPrefix(l, "#EXT-X-STREAM-INF:"))
			if bw, _ := strconv.Atoi(a["BANDWIDTH"]); bw == br {
				for j := i + 1; j < len(lines); j++ {
					n := strings.TrimSpace(lines[j])
					if n != "" && !strings.HasPrefix(n, "#") {
						variantLine, variantURI = a2line(a), abs(n)
						break
					}
				}
			}
		}
	}
	if variantLine == "" {
		return "", false
	}
	group := parseAttrs(strings.TrimPrefix(variantLine, "#EXT-X-STREAM-INF:"))["AUDIO"]
	var pick map[string]string
	for _, a := range audio {
		if group != "" && a.attrs["GROUP-ID"] != group {
			continue
		}
		name := strings.ToLower(a.attrs["NAME"] + " " + a.attrs["LANGUAGE"])
		for _, w := range want {
			if strings.Contains(name, w) {
				pick = a.attrs
			}
		}
		if pick == nil && a.attrs["DEFAULT"] == "YES" {
			pick = a.attrs
		}
	}
	if pick == nil {
		for _, a := range audio {
			if group == "" || a.attrs["GROUP-ID"] == group {
				pick = a.attrs
				break
			}
		}
	}
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:4\n#EXT-X-INDEPENDENT-SEGMENTS\n")
	if pick != nil {
		b.WriteString(fmt.Sprintf("#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=%q,NAME=%q,LANGUAGE=%q,DEFAULT=YES,AUTOSELECT=YES,URI=%q\n",
			pick["GROUP-ID"], pick["NAME"], pick["LANGUAGE"], abs(pick["URI"])))
	}
	b.WriteString(variantLine + "\n" + variantURI + "\n")
	return b.String(), true
}

// a2line rebuilds an EXT-X-STREAM-INF line without subtitle/closed-caption groups.
func a2line(a map[string]string) string {
	keys := []string{"BANDWIDTH", "AVERAGE-BANDWIDTH", "CODECS", "RESOLUTION", "FRAME-RATE", "AUDIO"}
	quoted := map[string]bool{"CODECS": true, "AUDIO": true}
	var parts []string
	for _, k := range keys {
		v, ok := a[k]
		if !ok {
			continue
		}
		if quoted[k] {
			v = strconv.Quote(v)
		}
		parts = append(parts, k+"="+v)
	}
	return "#EXT-X-STREAM-INF:" + strings.Join(parts, ",")
}

// fetchMaster loads a master playlist; returns body and final URL.
func fetchMaster(ctx context.Context, rawURL string) (string, *url.URL, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return string(b), resp.Request.URL, err
}

// resolveHLS picks the variant for maxHeight. If the audio is muxed into the
// variants, it also returns the variant's own playlist URL: playing it directly
// spares the player from opening every variant of the master playlist, which
// takes very long on a Raspberry Pi Zero (one TLS handshake per playlist).
func resolveHLS(ctx context.Context, rawURL string, maxHeight int) (bitrate int, direct string) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, ""
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, ""
	}
	m := parseMasterFull(io.LimitReader(resp.Body, 1<<20))
	bitrate = pickBitrate(m.Variants, maxHeight)
	if m.SeparateAudio || bitrate == 0 {
		return bitrate, ""
	}
	for _, v := range m.Variants {
		if v.Bandwidth == bitrate && v.URI != "" {
			if u, err := resp.Request.URL.Parse(v.URI); err == nil {
				return bitrate, u.String()
			}
		}
	}
	return bitrate, ""
}
