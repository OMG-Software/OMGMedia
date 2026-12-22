// Package flat reads and writes FlatBuffers, as far as version 4 of FCast needs
// them.
//
// Google's Go library for those trusts what it reads, and stops the program at
// an offset that points outside. We need a dozen small tables, so this reads
// them with every offset checked.
//
// A table is a list of numbered fields that can be missing. Another table, a
// text or a list is an offset to where it is. Everything is little-endian, and
// aligned to its own size. https://flatbuffers.dev/internals has the details.
package flat

import (
	"encoding/binary"
	"maps"
	"math"
	"slices"
	"unicode/utf8"
)

const (
	maxStrings = 64 // in a list, of those that we care about
	maxText    = 64 << 10
)

// Table is somewhere in a buffer. The zero value has no fields.
type Table struct {
	b      []byte
	at     int
	fields []byte // the offsets of its fields
}

func u16(b []byte, at int) (int, bool) {
	if at < 0 || at > len(b)-2 {
		return 0, false
	}
	return int(binary.LittleEndian.Uint16(b[at:])), true
}

func u32(b []byte, at int) (uint32, bool) {
	if at < 0 || at > len(b)-4 {
		return 0, false
	}
	return binary.LittleEndian.Uint32(b[at:]), true
}

// follow returns where an offset leads. It only ever leads forward.
func follow(b []byte, at int) (int, bool) {
	n, ok := u32(b, at)
	if !ok || n == 0 || uint64(n) > uint64(len(b)-at) {
		return 0, false
	}
	return at + int(n), true
}

// Root returns the table that a buffer starts with.
func Root(b []byte) (Table, bool) {
	at, ok := follow(b, 0)
	if !ok {
		return Table{}, false
	}
	return tableAt(b, at)
}

func tableAt(b []byte, at int) (Table, bool) {
	back, ok := u32(b, at)
	if !ok {
		return Table{}, false
	}
	list := int64(at) - int64(int32(back))
	if list < 0 || list > int64(len(b)) {
		return Table{}, false
	}
	size, ok := u16(b, int(list))
	if !ok || size < 4 || size%2 != 0 || size > len(b)-int(list) {
		return Table{}, false
	}
	return Table{b, at, b[int(list)+4 : int(list)+size]}, true
}

// field returns where a field of some size is, if it's there.
func (t Table) field(n, size int) (int, bool) {
	offset, ok := u16(t.fields, 2*n)
	if !ok || offset == 0 || t.at+offset > len(t.b)-size {
		return 0, false
	}
	return t.at + offset, true
}

// Byte returns 0 for what's missing.
func (t Table) Byte(n int) byte {
	if at, ok := t.field(n, 1); ok {
		return t.b[at]
	}
	return 0
}

// Uint32 returns a number, and whether it's there.
func (t Table) Uint32(n int) (uint32, bool) {
	at, ok := t.field(n, 4)
	if !ok {
		return 0, false
	}
	return u32(t.b, at)
}

// Float returns one of 32 bits, and whether it's there.
func (t Table) Float(n int) (float64, bool) {
	bits, ok := t.Uint32(n)
	return float64(math.Float32frombits(bits)), ok
}

// Uint64 returns a number, or a struct with nothing else in it.
func (t Table) Uint64(n int) (uint64, bool) {
	at, ok := t.field(n, 8)
	if !ok {
		return 0, false
	}
	return binary.LittleEndian.Uint64(t.b[at:]), true
}

// Table returns another table, and whether it's there.
func (t Table) Table(n int) (Table, bool) {
	at, ok := t.field(n, 4)
	if !ok {
		return Table{}, false
	}
	if at, ok = follow(t.b, at); !ok {
		return Table{}, false
	}
	return tableAt(t.b, at)
}

func textAt(b []byte, at int) string {
	n, ok := u32(b, at)
	if !ok || n > maxText || int(n) > len(b)-at-4 {
		return ""
	}
	if text := string(b[at+4 : at+4+int(n)]); utf8.ValidString(text) {
		return text
	}
	return ""
}

// Text returns "" for what's missing or no text.
func (t Table) Text(n int) string {
	at, ok := t.field(n, 4)
	if ok {
		at, ok = follow(t.b, at)
	}
	if !ok {
		return ""
	}
	return textAt(t.b, at)
}

// Texts returns the first few in a list, without those that are no text.
func (t Table) Texts(n int) []string {
	at, ok := t.field(n, 4)
	if ok {
		at, ok = follow(t.b, at)
	}
	if !ok {
		return nil
	}
	count, _ := u32(t.b, at)
	var all []string
	for i := range int(min(count, maxStrings)) {
		if where, ok := follow(t.b, at+4+4*i); ok {
			if text := textAt(t.b, where); text != "" {
				all = append(all, text)
			}
		}
	}
	return all
}

// Fields are what to write in a table, by their numbers. Each is a bool, byte,
// uint32, uint64, float32, string, []string or Fields, which is another table.
type Fields map[int]any

// Write makes a buffer with one table and all that's in it. A text of nothing
// isn't written.
func Write(fields Fields) []byte {
	w := &writer{b: make([]byte, 4, 512)}
	w.point(0, w.table(fields))
	return w.b
}

type writer struct{ b []byte }

func (w *writer) align(size int) {
	for len(w.b)%size != 0 {
		w.b = append(w.b, 0)
	}
}

// point has the offset at one place lead to another, further on.
func (w *writer) point(from, to int) {
	binary.LittleEndian.PutUint32(w.b[from:], uint32(to-from))
}

func (w *writer) table(fields Fields) int {
	numbers := slices.Sorted(maps.Keys(fields))
	last := -1
	if len(numbers) > 0 {
		last = numbers[len(numbers)-1]
	}
	w.align(2)
	list := len(w.b)
	w.b = append(w.b, make([]byte, 4+2*(last+1))...)
	w.align(8) // which suits any field
	start := len(w.b)
	w.b = binary.LittleEndian.AppendUint32(w.b, uint32(start-list))
	type later struct {
		at    int
		value any
	}
	var rest []later
	for _, n := range numbers {
		size := 4
		switch v := fields[n].(type) {
		case string:
			if v == "" {
				continue
			}
		case bool, byte:
			size = 1
		case uint64:
			size = 8
		}
		w.align(size)
		at := len(w.b)
		binary.LittleEndian.PutUint16(w.b[list+4+2*n:], uint16(at-start))
		switch v := fields[n].(type) {
		case bool:
			w.b = append(w.b, 0)
			if v {
				w.b[at] = 1
			}
		case byte:
			w.b = append(w.b, v)
		case uint32:
			w.b = binary.LittleEndian.AppendUint32(w.b, v)
		case float32:
			w.b = binary.LittleEndian.AppendUint32(w.b, math.Float32bits(v))
		case uint64:
			w.b = binary.LittleEndian.AppendUint64(w.b, v)
		default:
			w.b = append(w.b, 0, 0, 0, 0)
			rest = append(rest, later{at, v})
		}
	}
	binary.LittleEndian.PutUint16(w.b[list:], uint16(4+2*(last+1)))
	binary.LittleEndian.PutUint16(w.b[list+2:], uint16(len(w.b)-start))
	for _, l := range rest {
		switch v := l.value.(type) {
		case string:
			w.point(l.at, w.text(v))
		case []string:
			w.point(l.at, w.texts(v))
		case Fields:
			w.point(l.at, w.table(v))
		default:
			panic("flat: can't write this kind of field") // it's a mistake in this program
		}
	}
	return start
}

func (w *writer) text(s string) int {
	w.align(4)
	at := len(w.b)
	w.b = binary.LittleEndian.AppendUint32(w.b, uint32(len(s)))
	w.b = append(append(w.b, s...), 0)
	return at
}

func (w *writer) texts(all []string) int {
	w.align(4)
	at := len(w.b)
	w.b = binary.LittleEndian.AppendUint32(w.b, uint32(len(all)))
	w.b = append(w.b, make([]byte, 4*len(all))...)
	for i, s := range all {
		w.point(at+4+4*i, w.text(s))
	}
	return at
}
