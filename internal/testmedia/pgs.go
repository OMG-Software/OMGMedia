package testmedia

import (
	"encoding/binary"
	"image"
	"time"
)

// Segment types in a PGS (Blu-ray) subtitle stream.
const (
	pgsPalette     = 0x14
	pgsObject      = 0x15
	pgsComposition = 0x16
	pgsWindow      = 0x17
	pgsEnd         = 0x80
)

// PGS returns a .sup file with subtitles for a screen of some size. They are a
// white box, which shows from the first time until the second, and so on. It's
// written by hand because ffmpeg can't make image subtitles from text.
func PGS(screen image.Point, box image.Rectangle, times ...time.Duration) []byte {
	screenW, screenH := uint16(screen.X), uint16(screen.Y)
	x, y, w, h := uint16(box.Min.X), uint16(box.Min.Y), uint16(box.Dx()), uint16(box.Dy())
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

	if len(times) > 0 && times[0] > 0 {
		// ffmpeg takes the first for the start of the film.
		segment(0, pgsComposition, u16(screenW, screenH), []byte{0x10}, u16(0), []byte{0x80, 0, 0, 0})
		segment(0, pgsEnd)
	}
	for i := 0; i+1 < len(times); i += 2 {
		clock := func(d time.Duration) uint32 { return uint32(d * 90 / time.Millisecond) } // 90 kHz
		show, hide := clock(times[i]), clock(times[i+1])
		// Show: new epoch, one object at x, y.
		segment(show, pgsComposition, u16(screenW, screenH), []byte{0x10}, u16(uint16(i+1)), []byte{0x80, 0, 0, 1}, u16(0), []byte{0, 0}, u16(x, y))
		segment(show, pgsWindow, window)
		segment(show, pgsPalette, []byte{0, 0, 1, 235, 128, 128, 255}) // colour 1: opaque white
		segment(show, pgsObject, u16(0), []byte{0, 0xC0, byte(size >> 16), byte(size >> 8), byte(size)}, u16(w, h), pixels)
		segment(show, pgsEnd)

		// Hide: a composition with no objects.
		segment(hide, pgsComposition, u16(screenW, screenH), []byte{0x10}, u16(uint16(i+2)), []byte{0x00, 0, 0, 0})
		segment(hide, pgsWindow, window)
		segment(hide, pgsEnd)
	}
	return out
}
