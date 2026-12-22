package testmedia

import "encoding/binary"

// Segment types in a PGS (Blu-ray) subtitle stream.
const (
	pgsPalette     = 0x14
	pgsObject      = 0x15
	pgsComposition = 0x16
	pgsWindow      = 0x17
	pgsEnd         = 0x80
)

// pgsSubtitle returns a .sup file showing a white box from 0.2 s to 1.8 s.
// It is written by hand because ffmpeg can't make image subtitles from text.
func pgsSubtitle() []byte {
	const (
		screenW, screenH = 320, 180
		x, y, w, h       = 80, 140, 160, 24
		show, hide       = 18000, 162000 // 90 kHz clock
	)
	be := binary.BigEndian
	u16 := func(values ...uint16) []byte {
		var b []byte
		for _, v := range values {
			b = be.AppendUint16(b, v)
		}
		return b
	}

	var out []byte
	segment := func(pts uint32, kind byte, parts ...[]byte) {
		var body []byte
		for _, p := range parts {
			body = append(body, p...)
		}
		out = append(out, "PG"...)
		out = be.AppendUint32(out, pts)
		out = be.AppendUint32(out, 0) // decoding time, unused
		out = append(out, kind)
		out = be.AppendUint16(out, uint16(len(body)))
		out = append(out, body...)
	}

	// Each row is one run of w pixels in colour 1, then an end-of-line mark.
	var pixels []byte
	for range h {
		pixels = append(pixels, 0x00, 0xC0|byte(w>>8), byte(w&0xFF), 0x01, 0x00, 0x00)
	}
	window := append([]byte{1, 0}, u16(x, y, w, h)...)
	size := len(pixels) + 4 // includes the width and height

	// Show: new epoch, one object at x, y.
	segment(show, pgsComposition, u16(screenW, screenH), []byte{0x10}, u16(0), []byte{0x80, 0, 0, 1}, u16(0), []byte{0, 0}, u16(x, y))
	segment(show, pgsWindow, window)
	segment(show, pgsPalette, []byte{0, 0, 1, 235, 128, 128, 255}) // colour 1: opaque white
	segment(show, pgsObject, u16(0), []byte{0, 0xC0, byte(size >> 16), byte(size >> 8), byte(size)}, u16(w, h), pixels)
	segment(show, pgsEnd)

	// Hide: a composition with no objects.
	segment(hide, pgsComposition, u16(screenW, screenH), []byte{0x10}, u16(1), []byte{0x00, 0, 0, 0})
	segment(hide, pgsWindow, window)
	segment(hide, pgsEnd)
	return out
}
