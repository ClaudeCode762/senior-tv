package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// MPV runs one mpv process in idle mode and talks to it over the JSON IPC socket.
type MPV struct {
	Socket string
	Args   []string
	Events chan map[string]any

	mu      sync.Mutex
	conn    net.Conn
	nextID  int64
	pending map[int64]chan map[string]any
	cmd     *exec.Cmd
	// fallback: configured video output failed, use plain DRM output instead
	fallback bool
	// OnLog receives mpv's warning/error lines (shown under "Ereignisse").
	OnLog func(string)
	// AppListen: instead of starting mpv, wait for a player app (Fire TV) to
	// connect on this TCP address. It speaks the same JSON protocol (subset).
	AppListen string
}

func NewMPV(socket string, extraArgs []string) *MPV {
	return &MPV{
		Socket:  socket,
		Args:    extraArgs,
		Events:  make(chan map[string]any, 64),
		pending: map[int64]chan map[string]any{},
	}
}

// Run starts mpv and restarts it whenever it exits. It never returns.
func (m *MPV) Run(onStart func()) {
	if m.AppListen != "" {
		m.runApp(onStart)
		return
	}
	for {
		if err := m.startOnce(); err != nil {
			log.Printf("mpv: %v", err)
			time.Sleep(3 * time.Second)
			continue
		}
		if !m.fallback && !m.videoOK() {
			log.Printf("mpv: Videoausgabe %q nicht verfügbar – weiche auf vo=drm aus", m.Args)
			m.fallback = true
			_ = m.cmd.Process.Kill()
		} else {
			onStart()
		}
		err := m.cmd.Wait()
		log.Printf("mpv beendet: %v – Neustart", err)
		m.mu.Lock()
		if m.conn != nil {
			m.conn.Close()
			m.conn = nil
		}
		m.mu.Unlock()
		time.Sleep(2 * time.Second)
	}
}

func (m *MPV) startOnce() error {
	_ = os.Remove(m.Socket)
	args := append([]string{
		"--idle=yes",
		"--force-window=yes",
		"--input-ipc-server=" + m.Socket,
		"--no-input-terminal", // Meldungen (Warnungen/Fehler) weiter auf stderr
		"--term-osd=no",
		"--ytdl=no", // kein yt-dlp-Versuch (auf dem Pi Zero sehr langsam)
		"--msg-level=all=warn",
		"--fullscreen=yes",
		"--osc=no",
		"--input-default-bindings=no",
		"--input-vo-keyboard=no",
		"--keep-open=no",
		"--cache=yes",
		"--demuxer-max-bytes=24MiB",
		"--demuxer-max-back-bytes=4MiB",
		"--network-timeout=15",
		"--slang=de,deu,ger",
		"--sub-visibility=no",
		"--osd-level=0",
		"--cursor-autohide=always",
		"--audio-fallback-to-null=yes", // ohne Soundkarte trotzdem Bild zeigen
	}, m.Args...)
	if m.fallback {
		args = append(args, "--vo=drm", "--drm-mode=preferred")
	}
	m.cmd = exec.Command("mpv", args...)
	m.cmd.Stdout = os.Stdout
	if pr, pw, err := os.Pipe(); err == nil {
		m.cmd.Stderr = pw
		go m.forwardLog(pr, pw)
	} else {
		m.cmd.Stderr = os.Stderr
	}
	m.cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM} // mpv ends with the controller
	if err := m.cmd.Start(); err != nil {
		return err
	}
	var conn net.Conn
	var err error
	for i := 0; i < 100; i++ {
		conn, err = net.Dial("unix", m.Socket)
		if err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		_ = m.cmd.Process.Kill()
		_ = m.cmd.Wait()
		return fmt.Errorf("IPC-Socket nicht erreichbar: %w", err)
	}
	m.mu.Lock()
	m.conn = conn
	m.mu.Unlock()
	go m.readLoop(conn)
	return nil
}

// runApp accepts the player app's connection (one at a time).
func (m *MPV) runApp(onStart func()) {
	for {
		ln, err := net.Listen("tcp", m.AppListen)
		if err != nil {
			log.Printf("Player-Schnittstelle: %v", err)
			time.Sleep(3 * time.Second)
			continue
		}
		for {
			conn, err := ln.Accept()
			if err != nil {
				log.Printf("Player-Schnittstelle: %v", err)
				break
			}
			log.Printf("Player-App verbunden")
			m.mu.Lock()
			if m.conn != nil {
				m.conn.Close()
			}
			m.conn = conn
			m.mu.Unlock()
			go func(c net.Conn) {
				onStart()
			}(conn)
			m.readLoop(conn)
			log.Printf("Player-App getrennt")
			m.mu.Lock()
			if m.conn == conn {
				m.conn = nil
			}
			m.mu.Unlock()
			conn.Close()
		}
		ln.Close()
	}
}

func (m *MPV) readLoop(conn net.Conn) {
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var msg map[string]any
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			continue
		}
		if idf, ok := msg["request_id"].(float64); ok && msg["event"] == nil {
			m.mu.Lock()
			ch := m.pending[int64(idf)]
			delete(m.pending, int64(idf))
			m.mu.Unlock()
			if ch != nil {
				ch <- msg
			}
			continue
		}
		if _, ok := msg["event"]; ok {
			select {
			case m.Events <- msg:
			default: // drop if nobody listens
			}
		}
	}
}

// forwardLog copies mpv's stderr to our log and passes errors on to OnLog
// (each distinct line at most once a minute).
func (m *MPV) forwardLog(r, w *os.File) {
	defer r.Close()
	go func() {
		// close our write end once mpv has inherited it
		time.Sleep(2 * time.Second)
		w.Close()
	}()
	seen := map[string]time.Time{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" {
			continue
		}
		fmt.Fprintln(os.Stderr, "mpv: "+l)
		if m.OnLog == nil || time.Since(seen[l]) < time.Minute {
			continue
		}
		seen[l] = time.Now()
		if len(seen) > 200 {
			seen = map[string]time.Time{}
		}
		m.OnLog("Player: " + l)
	}
}

// videoOK reports whether mpv opened its (idle) video window. With
// --force-window the VO is created right away; if it failed, current-vo
// stays empty and nothing would ever show on the TV.
func (m *MPV) videoOK() bool {
	for i := 0; i < 30; i++ {
		v, err := m.Get("current-vo")
		if err == nil {
			if s, _ := v.(string); s != "" {
				return true
			}
		}
		if m.cmd.ProcessState != nil {
			return false
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

func (m *MPV) Command(args ...any) (any, error) {
	m.mu.Lock()
	if m.conn == nil {
		m.mu.Unlock()
		return nil, errors.New("mpv läuft nicht")
	}
	m.nextID++
	id := m.nextID
	ch := make(chan map[string]any, 1)
	m.pending[id] = ch
	var cmd any = args
	if len(args) == 1 {
		if named, ok := args[0].(map[string]any); ok {
			cmd = named // mpv named-argument form
		}
	}
	b, _ := json.Marshal(map[string]any{"command": cmd, "request_id": id})
	_, err := m.conn.Write(append(b, '\n'))
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	select {
	case resp := <-ch:
		if e, _ := resp["error"].(string); e != "success" {
			return nil, fmt.Errorf("mpv %v: %s", args[0], e)
		}
		return resp["data"], nil
	case <-time.After(5 * time.Second):
		m.mu.Lock()
		delete(m.pending, id)
		m.mu.Unlock()
		return nil, errors.New("mpv antwortet nicht")
	}
}

func (m *MPV) Set(prop string, val any) error {
	_, err := m.Command("set_property", prop, val)
	return err
}

func (m *MPV) Get(prop string) (any, error) {
	return m.Command("get_property", prop)
}

// Overlay shows ASS text in a 1280x720 coordinate system. Empty text removes it.
// Overlay shows an OSD layer. mpv draws the ASS text; the player app draws
// from the structured osd data instead (nil/empty ass hides the layer).
func (m *MPV) Overlay(id int, ass string, osd map[string]any) {
	if ass == "" {
		cmd := map[string]any{"name": "osd-overlay", "id": id, "format": "none", "data": ""}
		_, _ = m.Command(cmd)
		return
	}
	cmd := map[string]any{
		"name": "osd-overlay", "id": id, "format": "ass-events",
		"data": ass, "res_x": 1280, "res_y": 720, "z": id,
	}
	if m.AppListen != "" && osd != nil {
		cmd["osd"] = osd
	}
	_, _ = m.Command(cmd)
}
