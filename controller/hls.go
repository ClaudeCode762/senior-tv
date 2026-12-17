package main

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type hlsVariant struct {
	Bandwidth int
	Height    int
}

func parseMaster(r io.Reader) []hlsVariant {
	var out []hlsVariant
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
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
		}
	}
	return out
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
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0
	}
	return pickBitrate(parseMaster(io.LimitReader(resp.Body, 1<<20)), maxHeight)
}
