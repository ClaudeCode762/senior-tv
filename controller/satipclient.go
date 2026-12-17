package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Minimaler SAT>IP-Client (RTSP + RTP/UDP). Der empfangene MPEG-TS wird über einen
// lokalen HTTP-Endpunkt an mpv gegeben (http://127.0.0.1:<port>/satip?u=<rtsp-url>),
// den mpv/ffmpeg zuverlässig demultiplexen.

type satipSession struct {
	conn     net.Conn
	rd       *bufio.Reader
	base     string // rtsp://host:port
	session  string
	streamID string
	timeout  time.Duration
	cseq     int
	mu       sync.Mutex
}

func (s *satipSession) request(method, uri string, hdr map[string]string) (int, map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cseq++
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s RTSP/1.0\r\nCSeq: %d\r\n", method, uri, s.cseq)
	if s.session != "" {
		fmt.Fprintf(&b, "Session: %s\r\n", s.session)
	}
	for k, v := range hdr {
		fmt.Fprintf(&b, "%s: %s\r\n", k, v)
	}
	b.WriteString("\r\n")
	_ = s.conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(s.conn, b.String()); err != nil {
		return 0, nil, err
	}
	status, err := s.rd.ReadString('\n')
	if err != nil {
		return 0, nil, err
	}
	f := strings.Fields(status)
	if len(f) < 2 || !strings.HasPrefix(f[0], "RTSP/") {
		return 0, nil, fmt.Errorf("ungültige RTSP-Antwort: %q", status)
	}
	code, _ := strconv.Atoi(f[1])
	headers := map[string]string{}
	for {
		line, err := s.rd.ReadString('\n')
		if err != nil {
			return 0, nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if i := strings.IndexByte(line, ':'); i > 0 {
			headers[strings.ToLower(strings.TrimSpace(line[:i]))] = strings.TrimSpace(line[i+1:])
		}
	}
	if n, _ := strconv.Atoi(headers["content-length"]); n > 0 {
		_, _ = io.CopyN(io.Discard, s.rd, int64(n))
	}
	return code, headers, nil
}

// startSatIP opens a SAT>IP session and returns a reader with raw MPEG-TS.
func startSatIP(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "rtsp" {
		return nil, errors.New("keine rtsp-Adresse")
	}
	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "554")
	}
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		return nil, err
	}
	// RTCP-Port (RTP-Port + 1) – nur reservieren, Inhalt wird ignoriert
	rtpPort := udp.LocalAddr().(*net.UDPAddr).Port
	rtcp, _ := net.ListenUDP("udp4", &net.UDPAddr{Port: rtpPort + 1})

	d := net.Dialer{Timeout: 5 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		udp.Close()
		if rtcp != nil {
			rtcp.Close()
		}
		return nil, fmt.Errorf("Receiver nicht erreichbar: %w", err)
	}
	s := &satipSession{conn: conn, rd: bufio.NewReader(conn), base: "rtsp://" + host, timeout: 60 * time.Second}
	cleanup := func() {
		conn.Close()
		udp.Close()
		if rtcp != nil {
			rtcp.Close()
		}
	}
	setupURI := s.base + "/" + strings.TrimPrefix(u.RequestURI(), "/")
	code, h, err := s.request("SETUP", setupURI, map[string]string{
		"Transport": fmt.Sprintf("RTP/AVP;unicast;client_port=%d-%d", rtpPort, rtpPort+1),
	})
	if err != nil || code != 200 {
		cleanup()
		if err == nil {
			err = fmt.Errorf("SETUP abgelehnt (RTSP %d) – Tuner belegt, oder der Receiver empfängt diesen Sender nicht (z. B. Satelliten-Liste an einer FRITZ!Box Cable)?", code)
		}
		return nil, err
	}
	sess := h["session"]
	if i := strings.IndexByte(sess, ';'); i >= 0 {
		for _, p := range strings.Split(sess[i+1:], ";") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(p), "timeout="); ok {
				if t, _ := strconv.Atoi(v); t > 0 {
					s.timeout = time.Duration(t) * time.Second
				}
			}
		}
		sess = sess[:i]
	}
	s.session = sess
	s.streamID = h["com.ses.streamid"]
	playURI := s.base + "/"
	if s.streamID != "" {
		playURI = s.base + "/stream=" + s.streamID
	}
	if code, _, err = s.request("PLAY", playURI, nil); err != nil || code != 200 {
		cleanup()
		if err == nil {
			err = fmt.Errorf("PLAY abgelehnt (RTSP %d)", code)
		}
		return nil, err
	}

	pr, pw := io.Pipe()
	done := make(chan struct{})
	var once sync.Once
	stop := func() {
		once.Do(func() {
			close(done)
			_, _, _ = s.request("TEARDOWN", playURI, nil)
			cleanup()
			_ = pw.Close()
		})
	}
	// Keep-alive
	go func() {
		t := time.NewTicker(s.timeout / 2)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				stop()
				return
			case <-t.C:
				if _, _, err := s.request("OPTIONS", playURI, nil); err != nil {
					log.Printf("SAT>IP keep-alive: %v", err)
				}
			}
		}
	}()
	// RTP → TS
	go func() {
		defer stop()
		buf := make([]byte, 65536)
		for {
			_ = udp.SetReadDeadline(time.Now().Add(10 * time.Second))
			n, err := udp.Read(buf)
			if err != nil {
				_ = pw.CloseWithError(fmt.Errorf("kein Signal vom Receiver: %w", err))
				return
			}
			payload, ok := rtpPayload(buf[:n])
			if !ok || len(payload) == 0 {
				continue
			}
			if _, err := pw.Write(payload); err != nil {
				return // Leser (mpv) weg
			}
		}
	}()
	return &satipReader{pr: pr, stop: stop}, nil
}

type satipReader struct {
	pr   *io.PipeReader
	stop func()
}

func (r *satipReader) Read(p []byte) (int, error) { return r.pr.Read(p) }
func (r *satipReader) Close() error {
	r.stop()
	return r.pr.Close()
}

// rtpPayload strips the RTP header (incl. CSRCs, extension, padding).
func rtpPayload(b []byte) ([]byte, bool) {
	if len(b) < 12 || b[0]>>6 != 2 {
		return nil, false
	}
	cc := int(b[0] & 0x0f)
	off := 12 + 4*cc
	if b[0]&0x10 != 0 { // extension
		if len(b) < off+4 {
			return nil, false
		}
		off += 4 + 4*int(uint16(b[off+2])<<8|uint16(b[off+3]))
	}
	end := len(b)
	if b[0]&0x20 != 0 && end > 0 { // padding
		end -= int(b[end-1])
	}
	if off > end {
		return nil, false
	}
	return b[off:end], true
}

// withTuner pins a SAT>IP request to one tuner (frontend, "fe=") of the receiver.
func withTuner(rtspURL string, fe int) string {
	if fe <= 0 {
		return rtspURL
	}
	u, err := url.Parse(rtspURL)
	if err != nil {
		return rtspURL
	}
	// Reihenfolge der Parameter beibehalten, nur fe= ersetzen/anhängen
	var parts []string
	for _, p := range strings.Split(u.RawQuery, "&") {
		if p != "" && !strings.HasPrefix(p, "fe=") {
			parts = append(parts, p)
		}
	}
	parts = append(parts, "fe="+strconv.Itoa(fe))
	u.RawQuery = strings.Join(parts, "&")
	return u.String()
}

// StreamProxy serves SAT>IP streams on localhost for mpv.
type StreamProxy struct {
	Addr string
	mu   sync.Mutex
	cur  io.Closer // only one SAT>IP stream at a time (one tuner per device)
	err  string    // last SAT>IP error, for the event log
}

// TakeErr returns and clears the last SAT>IP error.
func (p *StreamProxy) TakeErr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	e := p.err
	p.err = ""
	return e
}

func (p *StreamProxy) URL(rtspURL string) string {
	return "http://" + p.Addr + "/satip?u=" + url.QueryEscape(rtspURL)
}

// HLSURL: reduced master playlist (one variant, one audio track) for the player.
func (p *StreamProxy) HLSURL(master string, maxHeight int, audioPref string) string {
	return "http://" + p.Addr + "/hls.m3u8?u=" + url.QueryEscape(master) +
		"&h=" + strconv.Itoa(maxHeight) + "&a=" + url.QueryEscape(audioPref)
}

func (p *StreamProxy) Run() {
	mux := http.NewServeMux()
	mux.HandleFunc("/hls.m3u8", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		master := q.Get("u")
		if !strings.HasPrefix(master, "http://") && !strings.HasPrefix(master, "https://") {
			http.Error(w, "bad url", http.StatusBadRequest)
			return
		}
		h, _ := strconv.Atoi(q.Get("h"))
		if h <= 0 {
			h = 720
		}
		body, base, err := fetchMaster(r.Context(), master)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		out, ok := reduceMaster(body, base, h, q.Get("a"))
		if !ok { // unbekanntes Format: Original mit absoluten Adressen weiterreichen
			http.Redirect(w, r, master, http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, _ = io.WriteString(w, out)
	})
	mux.HandleFunc("/satip", func(w http.ResponseWriter, r *http.Request) {
		target := r.URL.Query().Get("u")
		p.mu.Lock()
		if p.cur != nil {
			_ = p.cur.Close() // vorherigen Sender freigeben (Tuner)
			p.cur = nil
		}
		p.mu.Unlock()
		rd, err := startSatIP(r.Context(), target)
		if err != nil {
			log.Printf("SAT>IP: %v", err)
			p.mu.Lock()
			p.err = err.Error()
			p.mu.Unlock()
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		p.mu.Lock()
		p.cur = rd
		p.mu.Unlock()
		defer func() {
			_ = rd.Close()
			p.mu.Lock()
			if p.cur == rd {
				p.cur = nil
			}
			p.mu.Unlock()
		}()
		w.Header().Set("Content-Type", "video/mp2t")
		w.WriteHeader(http.StatusOK)
		buf := make([]byte, 188*512)
		for {
			n, err := rd.Read(buf)
			if n > 0 {
				if _, werr := w.Write(buf[:n]); werr != nil {
					return
				}
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
			}
			if err != nil {
				return
			}
		}
	})
	for {
		err := http.ListenAndServe(p.Addr, mux)
		log.Printf("SAT>IP-Proxy: %v", err)
		time.Sleep(5 * time.Second)
	}
}
