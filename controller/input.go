package main

import (
	"encoding/binary"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Linux input event types/codes (linux/input-event-codes.h)
const (
	evKey      = 0x01
	evAbs      = 0x03
	absHat0X   = 0x10
	absHat0Y   = 0x11
	keyPressed = 1
	keyRepeat  = 2
)

// Actions understood by the controller.
var actionNames = map[string]string{
	"next":     "Nächster Sender",
	"prev":     "Vorheriger Sender",
	"info":     "Info (Sendername + Uhrzeit)",
	"back":     "Zurück zum letzten Sender",
	"vol_up":   "Lauter",
	"vol_down": "Leiser",
	"mute":     "Stumm",
	"power":    "Fernseher ein/aus (per HDMI-CEC)",
	"0":        "Ziffer 0", "1": "Ziffer 1", "2": "Ziffer 2", "3": "Ziffer 3", "4": "Ziffer 4",
	"5": "Ziffer 5", "6": "Ziffer 6", "7": "Ziffer 7", "8": "Ziffer 8", "9": "Ziffer 9",
}

func defaultKeymap() map[string]string {
	k := map[string]string{}
	set := func(a string, codes ...int) {
		for _, c := range codes {
			k[strconv.Itoa(c)] = a
		}
	}
	// Tastatur / USB-Fernbedienung / FLIRC
	set("next", 103, 104, 402, 78)     // KEY_UP, KEY_PAGEUP, KEY_CHANNELUP, KEY_KPPLUS
	set("prev", 108, 109, 403, 74)     // KEY_DOWN, KEY_PAGEDOWN, KEY_CHANNELDOWN, KEY_KPMINUS
	set("info", 28, 96, 352, 358, 353) // ENTER, KPENTER, KEY_OK, KEY_INFO, KEY_SELECT
	set("back", 14, 1, 158, 405)       // BACKSPACE, ESC, KEY_BACK, KEY_LAST
	set("vol_up", 115, 106)            // KEY_VOLUMEUP, KEY_RIGHT
	set("vol_down", 114, 105)          // KEY_VOLUMEDOWN, KEY_LEFT
	set("mute", 113)                   // KEY_MUTE
	digits := [][]int{
		{11, 82, 0x200}, {2, 79, 0x201}, {3, 80, 0x202}, {4, 81, 0x203}, {5, 75, 0x204},
		{6, 76, 0x205}, {7, 77, 0x206}, {8, 71, 0x207}, {9, 72, 0x208}, {10, 73, 0x209},
	}
	for d, codes := range digits {
		set(strconv.Itoa(d), codes...)
	}
	// Gamecontroller
	set("next", 0x220)        // BTN_DPAD_UP
	set("prev", 0x221)        // BTN_DPAD_DOWN
	set("vol_down", 0x222)    // BTN_DPAD_LEFT
	set("vol_up", 0x223)      // BTN_DPAD_RIGHT
	set("info", 0x130, 0x13b) // BTN_SOUTH (A), BTN_START
	set("back", 0x131)        // BTN_EAST (B)
	set("back", 174)          // KEY_EXIT (z. B. Kernel-CEC-Weiterleitung)
	k["hat_up"], k["hat_down"] = "next", "prev"
	for _, c := range powerKeyCodes {
		k[c] = "power"
	}
	defaultAndroidKeymap(k)
	k["hat_left"], k["hat_right"] = "vol_down", "vol_up"
	defaultCECKeymap(k)
	return k
}

// powerKeyCodes: KEY_POWER, KEY_SLEEP, KEY_WAKEUP, KEY_POWER2. They switch the
// TV via CEC – never the Raspberry Pi (logind ignores them, see install.sh).
var powerKeyCodes = []string{"116", "142", "143", "356"}

type KeyEvent struct {
	Code    string // keymap key: decimal keycode or hat_*
	Repeat  bool
	Release bool // key released (only used for long-press detection)
}

// Input watches /dev/input/event* (hotplug by polling) and emits key events.
type Input struct {
	Events chan KeyEvent
	mu     sync.Mutex
	open   map[string]bool
}

func NewInput() *Input {
	return &Input{Events: make(chan KeyEvent, 32), open: map[string]bool{}}
}

func (in *Input) Run() {
	for {
		paths, _ := filepath.Glob("/dev/input/event*")
		for _, p := range paths {
			in.mu.Lock()
			isOpen := in.open[p]
			if !isOpen {
				in.open[p] = true
			}
			in.mu.Unlock()
			if !isOpen {
				go in.readDevice(p)
			}
		}
		time.Sleep(2 * time.Second)
	}
}

func (in *Input) readDevice(path string) {
	defer func() {
		in.mu.Lock()
		delete(in.open, path)
		in.mu.Unlock()
	}()
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	log.Printf("Eingabegerät: %s (%s)", path, deviceName(path))
	// struct input_event = struct timeval + u16 type + u16 code + s32 value
	tvSize := int(unsafe.Sizeof(syscall.Timeval{}))
	size := tvSize + 8
	buf := make([]byte, size*16)
	hatX, hatY := int32(0), int32(0)
	for {
		n, err := f.Read(buf)
		if err != nil {
			log.Printf("Eingabegerät entfernt: %s", path)
			return
		}
		for off := 0; off+size <= n; off += size {
			e := buf[off+tvSize : off+size]
			typ := binary.LittleEndian.Uint16(e[0:2])
			code := binary.LittleEndian.Uint16(e[2:4])
			val := int32(binary.LittleEndian.Uint32(e[4:8]))
			switch typ {
			case evKey:
				switch val {
				case keyPressed, keyRepeat:
					in.emit(KeyEvent{Code: strconv.Itoa(int(code)), Repeat: val == keyRepeat})
				case 0:
					in.emit(KeyEvent{Code: strconv.Itoa(int(code)), Release: true})
				}
			case evAbs:
				switch code {
				case absHat0Y:
					if val != hatY && val != 0 {
						if val < 0 {
							in.emit(KeyEvent{Code: "hat_up"})
						} else {
							in.emit(KeyEvent{Code: "hat_down"})
						}
					}
					hatY = val
				case absHat0X:
					if val != hatX && val != 0 {
						if val < 0 {
							in.emit(KeyEvent{Code: "hat_left"})
						} else {
							in.emit(KeyEvent{Code: "hat_right"})
						}
					}
					hatX = val
				}
			}
		}
	}
}

func (in *Input) emit(ev KeyEvent) {
	select {
	case in.Events <- ev:
	default:
	}
}

func deviceName(eventPath string) string {
	b, err := os.ReadFile(filepath.Join("/sys/class/input", filepath.Base(eventPath), "device/name"))
	if err != nil {
		return "?"
	}
	return string(trimNL(b))
}

func trimNL(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b
}

func listInputDevices() []string {
	paths, _ := filepath.Glob("/dev/input/event*")
	var out []string
	for _, p := range paths {
		n := deviceName(p)
		if n == "Power Button" || n == "Sleep Button" || n == "PC Speaker" || n == "?" {
			continue
		}
		out = append(out, n)
	}
	return out
}

// defaultAndroidKeymap: Android key codes ("a<code>") sent by the Fire TV app.
func defaultAndroidKeymap(k map[string]string) {
	set := func(a string, codes ...int) {
		for _, c := range codes {
			k["a"+strconv.Itoa(c)] = a
		}
	}
	set("next", 19, 166, 92)     // DPAD_UP, CHANNEL_UP, PAGE_UP
	set("prev", 20, 167, 93)     // DPAD_DOWN, CHANNEL_DOWN, PAGE_DOWN
	set("vol_down", 21)          // DPAD_LEFT (Lautstärke regelt sonst der Fernseher)
	set("vol_up", 22)            // DPAD_RIGHT
	set("info", 23, 66, 160, 85) // DPAD_CENTER, ENTER, NUMPAD_ENTER, PLAY_PAUSE
	set("back", 4, 111, 89, 229) // BACK, ESCAPE, REWIND, LAST_CHANNEL
	for d := 0; d <= 9; d++ {
		set(strconv.Itoa(d), 7+d) // KEYCODE_0..9
	}
}
