package testmedia

import "encoding/binary"

// addEXIF adds an EXIF segment to a JPEG, with orientation 6 and a date.
func addEXIF(jpeg []byte) []byte {
	const (
		date    = "2024:07:14 18:30:05\x00"
		ifd     = 8
		exifIFD = ifd + 2 + 2*12 + 4
		dateAt  = exifIFD + 2 + 12 + 4
	)
	le := binary.LittleEndian
	entry := func(b []byte, tag, kind uint16, count, value uint32) []byte {
		b = le.AppendUint16(b, tag)
		b = le.AppendUint16(b, kind)
		b = le.AppendUint32(b, count)
		return le.AppendUint32(b, value)
	}
	tiff := le.AppendUint32([]byte("II*\x00"), ifd)
	tiff = le.AppendUint16(tiff, 2)
	tiff = entry(tiff, 0x0112, 3, 1, 6)       // orientation
	tiff = entry(tiff, 0x8769, 4, 1, exifIFD) // pointer to the next table
	tiff = le.AppendUint32(tiff, 0)
	tiff = le.AppendUint16(tiff, 1)
	tiff = entry(tiff, 0x9003, 2, uint32(len(date)), dateAt) // date taken
	tiff = le.AppendUint32(tiff, 0)
	tiff = append(tiff, date...)

	body := append([]byte("Exif\x00\x00"), tiff...)
	out := append([]byte{}, jpeg[:2]...) // start marker
	out = append(out, 0xFF, 0xE1)
	out = binary.BigEndian.AppendUint16(out, uint16(len(body)+2))
	out = append(out, body...)
	return append(out, jpeg[2:]...)
}
