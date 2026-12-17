package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"regexp"
	"strings"
	"testing"
	"time"
)

// fakeSatIP is a minimal SAT>IP server: answers SETUP/PLAY/OPTIONS/TEARDOWN and
// sends the given TS data as RTP packets (7 TS packets each) to the client port.
func fakeSatIP(t testing.TB, ts []byte, loop bool) (addr string, seen chan string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	seen = make(chan string, 32)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serveFake(c, ts, loop, seen)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return ln.Addr().String(), seen
}

var reClientPort = regexp.MustCompile(`client_port=(\d+)`)

func serveFake(c net.Conn, ts []byte, loop bool, seen chan string) {
	defer c.Close()
	rd := bufio.NewReader(c)
	var port string
	stop := make(chan struct{})
	defer close(stop)
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			return
		}
		req := strings.Fields(line)
		cseq := ""
		for {
			h, _ := rd.ReadString('\n')
			h = strings.TrimSpace(h)
			if h == "" {
				break
			}
			if strings.HasPrefix(h, "CSeq:") {
				cseq = strings.TrimSpace(h[5:])
			}
			if m := reClientPort.FindStringSubmatch(h); m != nil {
				port = m[1]
			}
		}
		select {
		case seen <- req[0] + " " + req[1]:
		default:
		}
		extra := ""
		if req[0] == "SETUP" {
			extra = "Session: 12345678;timeout=30\r\ncom.ses.streamID: 7\r\nTransport: RTP/AVP;unicast;client_port=" + port + "-0\r\n"
		}
		fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n%s\r\n", cseq, extra)
		if req[0] == "PLAY" {
			go func() {
				u, err := net.Dial("udp", "127.0.0.1:"+port)
				if err != nil {
					return
				}
				defer u.Close()
				seq := uint16(0)
				for {
					for off := 0; off < len(ts); off += 188 * 7 {
						end := off + 188*7
						if end > len(ts) {
							end = len(ts)
						}
						pkt := append([]byte{0x80, 33, byte(seq >> 8), byte(seq), 0, 0, 0, 0, 0, 0, 0, 1}, ts[off:end]...)
						seq++
						if _, err := u.Write(pkt); err != nil {
							return
						}
						select {
						case <-stop:
							return
						default:
						}
						time.Sleep(200 * time.Microsecond)
					}
					if !loop {
						return
					}
				}
			}()
		}
		if req[0] == "TEARDOWN" {
			return
		}
	}
}

func TestSatIPClient(t *testing.T) {
	ts := make([]byte, 188*70)
	for i := 0; i < len(ts); i += 188 {
		ts[i] = 0x47
		ts[i+1] = byte(i / 188)
	}
	addr, seen := fakeSatIP(t, ts, false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rd, err := startSatIP(ctx, "rtsp://"+addr+"/?src=1&freq=11494&pol=h&msys=dvbs2&sr=22000&pids=0,5100,5101")
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(ts))
	if _, err := io.ReadFull(rd, got); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(got); i += 188 {
		if got[i] != 0x47 || got[i+1] != byte(i/188) {
			t.Fatalf("TS packet %d corrupt", i/188)
		}
	}
	rd.Close()
	var reqs []string
	timeout := time.After(2 * time.Second)
	for len(reqs) < 3 {
		select {
		case r := <-seen:
			reqs = append(reqs, r)
		case <-timeout:
			t.Fatalf("requests: %v", reqs)
		}
	}
	if !strings.HasPrefix(reqs[0], "SETUP rtsp://"+addr+"/?src=1") || reqs[1] != "PLAY rtsp://"+addr+"/stream=7" || !strings.HasPrefix(reqs[2], "TEARDOWN") {
		t.Fatalf("unexpected RTSP sequence: %v", reqs)
	}
}

func TestRTPPayload(t *testing.T) {
	p, ok := rtpPayload(append([]byte{0x80, 33, 0, 1, 0, 0, 0, 0, 0, 0, 0, 1}, 0x47, 1, 2))
	if !ok || len(p) != 3 || p[0] != 0x47 {
		t.Fatal(p, ok)
	}
	if _, ok := rtpPayload([]byte{0x40, 1}); ok {
		t.Fatal("invalid packet accepted")
	}
}
