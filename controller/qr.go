package main

import (
	"fmt"
	"strings"

	"rsc.io/qr"
)

// QRItem is one QR code on the setup screen.
type QRItem struct {
	Label string
	Data  string
}

// SetupInfo describes the full-screen setup hint shown on the TV during first setup.
type SetupInfo struct {
	Always bool // auch nach abgeschlossener Einrichtung zeigen (Einrichtungs-WLAN aktiv)
	Title  string
	QRs    []QRItem
	Lines  []string
}

func (s *SetupInfo) key() string {
	if s == nil {
		return ""
	}
	return fmt.Sprint(s.Title, s.QRs, s.Lines)
}

// assQR renders a QR code as an ASS vector drawing at (x,y) with roughly the given size.
func assQR(data string, x, y, size int) (string, int) {
	code, err := qr.Encode(data, qr.M)
	if err != nil {
		return "", 0
	}
	n := code.Size
	const quiet = 4
	m := size / (n + 2*quiet)
	if m < 3 {
		m = 3
	}
	total := m * (n + 2*quiet)
	var b strings.Builder
	// white background including quiet zone
	fmt.Fprintf(&b, `{\an7\pos(%d,%d)\bord0\shad0\1c&HFFFFFF&\p1}m 0 0 l %d 0 l %d %d l 0 %d{\p0}`+"\n", x, y, total, total, total, total)
	// black modules
	fmt.Fprintf(&b, `{\an7\pos(%d,%d)\bord0\shad0\1c&H000000&\p1}`, x, y)
	for row := 0; row < n; row++ {
		for col := 0; col < n; col++ {
			if !code.Black(col, row) {
				continue
			}
			px, py := (col+quiet)*m, (row+quiet)*m
			fmt.Fprintf(&b, "m %d %d l %d %d l %d %d l %d %d ", px, py, px+m, py, px+m, py+m, px, py+m)
		}
	}
	b.WriteString(`{\p0}`)
	return b.String(), total
}

// assSetup renders the whole setup screen (1280x720 coordinates).
func assSetup(s *SetupInfo) string {
	var b strings.Builder
	// dark background
	b.WriteString(`{\an7\pos(0,0)\bord0\shad0\1c&H202020&\1a&H10&\p1}m 0 0 l 1280 0 l 1280 720 l 0 720{\p0}` + "\n")
	fmt.Fprintf(&b, `{\an8\pos(640,40)\fs60\b1\bord0\shad0\1c&HFFFFFF&}%s`+"\n", assEscape(s.Title))
	qrSize := 300
	if len(s.QRs) == 1 {
		qrSize = 340
	}
	gap := 120
	width := len(s.QRs)*qrSize + (len(s.QRs)-1)*gap
	x := (1280 - width) / 2
	for _, q := range s.QRs {
		ass, total := assQR(q.Data, x, 130, qrSize)
		b.WriteString(ass + "\n")
		fmt.Fprintf(&b, `{\an8\pos(%d,%d)\fs34\bord0\shad0\1c&HFFFFFF&}%s`+"\n", x+total/2, 130+total+12, assEscape(q.Label))
		x += qrSize + gap
	}
	y := 560
	for _, l := range s.Lines {
		fmt.Fprintf(&b, `{\an8\pos(640,%d)\fs36\bord0\shad0\1c&HDDDDDD&}%s`+"\n", y, assEscape(l))
		y += 46
	}
	return b.String()
}
