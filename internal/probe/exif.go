package probe

import (
	"encoding/binary"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/rootfile"
)

// EXIF tags.
const (
	tagOrientation = 0x0112
	tagDateTime    = 0x0132 // last changed
	tagExifIFD     = 0x8769
	tagDateTaken   = 0x9003
)

// readEXIF returns the orientation (1 to 8) and date taken of the JPEG at
// path, or zero values for whatever isn't there.
func readEXIF(path string) (orientation int, taken time.Time) {
	f, _, err := rootfile.Open(filepath.Split(path))
	if err != nil {
		return 0, time.Time{}
	}
	defer f.Close()
	return parseEXIF(findEXIF(f))
}

// Orientation returns the EXIF orientation of the picture at path, 1 to 8, or 0
// if it has none.
func Orientation(path string) int {
	orientation, _ := readEXIF(path)
	return orientation
}

// findEXIF returns the TIFF data in a JPEG's EXIF segment, or nil.
func findEXIF(r io.Reader) []byte {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:2]); err != nil || head[0] != 0xFF || head[1] != 0xD8 {
		return nil
	}
	// EXIF comes in the first few segments, before the picture itself.
	for range 16 {
		if _, err := io.ReadFull(r, head[:]); err != nil || head[0] != 0xFF || head[1] == 0xDA {
			return nil
		}
		size := int(binary.BigEndian.Uint16(head[2:])) - 2
		if size < 0 {
			return nil
		}
		body := make([]byte, size) // at most 64 KiB
		if _, err := io.ReadFull(r, body); err != nil {
			return nil
		}
		if tiff, ok := strings.CutPrefix(string(body), "Exif\x00\x00"); ok && head[1] == 0xE1 {
			return []byte(tiff)
		}
	}
	return nil
}

func parseEXIF(tiff []byte) (orientation int, taken time.Time) {
	if len(tiff) < 8 {
		return 0, time.Time{}
	}
	var order binary.ByteOrder
	switch string(tiff[:4]) {
	case "II*\x00":
		order = binary.LittleEndian
	case "MM\x00*":
		order = binary.BigEndian
	default:
		return 0, time.Time{}
	}

	date := func(entry []byte) time.Time {
		const layout = "2006:01:02 15:04:05"
		offset := uint64(order.Uint32(entry[8:]))
		if offset+uint64(len(layout)) > uint64(len(tiff)) {
			return time.Time{}
		}
		t, err := time.Parse(layout, string(tiff[offset:offset+uint64(len(layout))]))
		if err != nil {
			return time.Time{} // often all zeros or spaces
		}
		return t
	}

	var changed time.Time
	readIFD := func(offset uint32, visit func(tag uint16, entry []byte)) {
		if uint64(offset)+2 > uint64(len(tiff)) {
			return
		}
		rest := tiff[offset:]
		count := int(order.Uint16(rest))
		rest = rest[2:]
		for range count {
			if len(rest) < 12 {
				return
			}
			visit(order.Uint16(rest), rest[:12])
			rest = rest[12:]
		}
	}
	var exif uint32
	readIFD(order.Uint32(tiff[4:]), func(tag uint16, entry []byte) {
		switch tag {
		case tagOrientation:
			if v := order.Uint16(entry[8:]); v >= 1 && v <= 8 {
				orientation = int(v)
			}
		case tagDateTime:
			changed = date(entry)
		case tagExifIFD:
			exif = order.Uint32(entry[8:])
		}
	})
	if exif != 0 {
		readIFD(exif, func(tag uint16, entry []byte) {
			if tag == tagDateTaken {
				taken = date(entry)
			}
		})
	}
	if taken.IsZero() {
		taken = changed
	}
	return orientation, taken
}
