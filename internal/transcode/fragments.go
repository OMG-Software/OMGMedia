package transcode

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"
)

// fragments reads the fragmented MP4 that ffmpeg writes. It only looks at what
// it needs to divide the stream into pieces: when each fragment starts with a
// whole frame, and how long it lasts.
type fragments struct {
	r      *bufio.Reader
	tracks map[uint32]*mp4Track
	main   uint32 // the track that times are taken from: the video if there is one
}

type mp4Track struct {
	video     bool
	timescale uint32
	duration  uint32 // of a sample, unless it says otherwise
	flags     uint32
}

// fragment is what comes before the media itself.
type fragment struct {
	header []byte // to send before the media
	media  int64  // bytes, which are to be read next
	length time.Duration
	whole  bool // it starts with a whole frame
}

const (
	maxHeader = 8 << 20   // of a box that we keep in memory
	maxMedia  = 512 << 20 // of about a second of film
)

var errMP4 = errors.New("unexpected data from ffmpeg")

// box reads a box's header. It returns the header as it was, and the size of
// what follows it.
func (f *fragments) box() (kind string, header []byte, size int64, err error) {
	header = make([]byte, 8, 16)
	if _, err := io.ReadFull(f.r, header); err != nil {
		return "", nil, 0, err // io.EOF if that was the end
	}
	n := uint64(binary.BigEndian.Uint32(header))
	if n == 1 {
		header = header[:16]
		if _, err := io.ReadFull(f.r, header[8:]); err != nil {
			return "", nil, 0, errMP4
		}
		n = binary.BigEndian.Uint64(header[8:])
	}
	if n < uint64(len(header)) || n > maxMedia {
		return "", nil, 0, errMP4
	}
	return string(header[4:8]), header, int64(n) - int64(len(header)), nil
}

// keep reads the rest of a box, and returns all of it.
func (f *fragments) keep(header []byte, size int64) ([]byte, error) {
	if size > maxHeader {
		return nil, errMP4
	}
	all := append(header, make([]byte, size)...)
	if _, err := io.ReadFull(f.r, all[len(header):]); err != nil {
		return nil, errMP4
	}
	return all, nil
}

// start reads what comes before the first fragment, which a player needs before
// any other part.
func (f *fragments) start() ([]byte, error) {
	var all []byte
	for {
		kind, header, size, err := f.box()
		if err != nil {
			return nil, err
		}
		data, err := f.keep(header, size)
		if err != nil {
			return nil, err
		}
		all = append(all, data...)
		if kind == "moov" {
			return all, f.readTracks(data[len(header):])
		}
	}
}

// next reads up to the next fragment's media. It returns io.EOF at the end.
func (f *fragments) next() (fragment, error) {
	for {
		kind, header, size, err := f.box()
		if err != nil {
			return fragment{}, err
		}
		if kind != "moof" {
			// Such as an index, which is no use to anyone.
			if _, err := io.CopyN(io.Discard, f.r, size); err != nil {
				return fragment{}, errMP4
			}
			continue
		}
		data, err := f.keep(header, size)
		if err != nil {
			return fragment{}, err
		}
		out := fragment{header: data}
		if out.length, out.whole, err = f.read(data[len(header):]); err != nil {
			return fragment{}, err
		}
		kind, header, size, err = f.box()
		if err != nil || kind != "mdat" {
			return fragment{}, errMP4
		}
		out.header, out.media = append(out.header, header...), size
		return out, nil
	}
}

// children calls do for each box in data.
func children(data []byte, do func(kind string, body []byte) error) error {
	for len(data) > 0 {
		if len(data) < 8 {
			return errMP4
		}
		n := binary.BigEndian.Uint32(data)
		if n < 8 || uint64(n) > uint64(len(data)) {
			return errMP4
		}
		if err := do(string(data[4:8]), data[8:n]); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

// field reads the 32-bit number at a place in a box.
func field(body []byte, at int) (uint32, error) {
	if at < 0 || at+4 > len(body) {
		return 0, errMP4
	}
	return binary.BigEndian.Uint32(body[at:]), nil
}

func (f *fragments) readTracks(moov []byte) error {
	f.tracks = map[uint32]*mp4Track{}
	err := children(moov, func(kind string, body []byte) error {
		switch kind {
		case "trak":
			return f.readTrack(body)
		case "mvex":
			return children(body, func(kind string, body []byte) error {
				if kind != "trex" {
					return nil
				}
				id, err := field(body, 4)
				duration, err2 := field(body, 12)
				flags, err3 := field(body, 20)
				if t := f.tracks[id]; t != nil {
					t.duration, t.flags = duration, flags
				}
				return errors.Join(err, err2, err3)
			})
		}
		return nil
	})
	if err == nil && f.main == 0 {
		err = fmt.Errorf("%w: no tracks", errMP4)
	}
	return err
}

func (f *fragments) readTrack(trak []byte) error {
	var id uint32
	t := &mp4Track{}
	err := children(trak, func(kind string, body []byte) (err error) {
		switch kind {
		case "tkhd":
			at := 12
			if len(body) > 0 && body[0] == 1 {
				at = 20
			}
			id, err = field(body, at)
		case "mdia":
			err = children(body, func(kind string, body []byte) (err error) {
				switch kind {
				case "mdhd":
					at := 12
					if len(body) > 0 && body[0] == 1 {
						at = 20
					}
					t.timescale, err = field(body, at)
				case "hdlr":
					if len(body) < 12 {
						return errMP4
					}
					t.video = string(body[8:12]) == "vide"
				}
				return err
			})
		}
		return err
	})
	if err != nil {
		return err
	}
	if id == 0 || t.timescale == 0 {
		return errMP4
	}
	f.tracks[id] = t
	if f.main == 0 || (t.video && !f.tracks[f.main].video) {
		f.main = id
	}
	return nil
}

// read finds how long a fragment lasts, and what it starts with.
func (f *fragments) read(moof []byte) (length time.Duration, whole bool, err error) {
	main := f.tracks[f.main]
	if main == nil {
		return 0, false, errMP4
	}
	first := true
	err = children(moof, func(kind string, body []byte) error {
		if kind != "traf" {
			return nil
		}
		var id uint32
		duration, flags := main.duration, main.flags
		var total uint64
		err := children(body, func(kind string, body []byte) (err error) {
			switch kind {
			case "tfhd":
				var has uint32
				if has, err = field(body, 0); err != nil {
					return err
				}
				if id, err = field(body, 4); err != nil {
					return err
				}
				at := 8
				for _, part := range []struct {
					bit  uint32
					size int
					into *uint32
				}{{0x1, 8, nil}, {0x2, 4, nil}, {0x8, 4, &duration}, {0x10, 4, nil}, {0x20, 4, &flags}} {
					if has&part.bit == 0 {
						continue
					}
					if part.into != nil {
						if *part.into, err = field(body, at); err != nil {
							return err
						}
					}
					at += part.size
				}
			case "trun":
				if id != f.main {
					return nil
				}
				sum, sync, err := readRun(body, duration, flags)
				if err != nil {
					return err
				}
				total += sum
				if first {
					whole, first = sync, false
				}
			}
			return err
		})
		if id == f.main {
			length += time.Duration(float64(total) / float64(main.timescale) * float64(time.Second))
		}
		return err
	})
	return length, whole && !first, err
}

// readRun adds up the samples in a trun box, and reports whether the first can
// be decoded by itself.
func readRun(body []byte, duration, flags uint32) (total uint64, sync bool, err error) {
	has, err := field(body, 0)
	if err != nil {
		return 0, false, err
	}
	count, err := field(body, 4)
	if err != nil {
		return 0, false, err
	}
	at := 8
	if has&0x1 != 0 { // where the data is
		at += 4
	}
	first := flags
	if has&0x4 != 0 {
		if first, err = field(body, at); err != nil {
			return 0, false, err
		}
		at += 4
	}
	size := 0
	for _, bit := range []uint32{0x100, 0x200, 0x400, 0x800} {
		if has&bit != 0 {
			size += 4
		}
	}
	if size == 0 {
		return uint64(count) * uint64(duration), first&0x10000 == 0, nil
	}
	if uint64(count)*uint64(size) > uint64(max(0, len(body)-at)) {
		return 0, false, errMP4
	}
	for i := range int(count) {
		d := duration
		p := at + i*size
		if has&0x100 != 0 {
			d, _ = field(body, p) // the size has been checked
			p += 4
		}
		if has&0x200 != 0 {
			p += 4
		}
		if i == 0 && has&0x400 != 0 {
			first, _ = field(body, p)
		}
		total += uint64(d)
	}
	return total, first&0x10000 == 0, nil // the bit means it needs another frame
}
