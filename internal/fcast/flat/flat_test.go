package flat

import (
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
)

// golden is a packet of FCast laid out as Google's library does it, from the
// description of the format: ProgressChanged, at 5 seconds of an hour. It was
// put together by hand, as we have no such library to make one.
const golden = "10000000" + "00000000" + // where the table is; padding
	"0800" + "0c00" + "0700" + "0800" + // the packet's list: its size, the table's, and where the fields are
	"08000000" + "000000" + "02" + "0c000000" + // how far back the list is, padding, the type, where the message is
	"0800" + "1400" + "0400" + "0c00" + // the message's list
	"08000000" + "404b4c0000000000" + "00a493d600000000"

func TestReading(t *testing.T) {
	b, err := hex.DecodeString(golden)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := Root(b)
	if !ok || p.Byte(0) != 2 {
		t.Fatalf("got %+v, %t", p, ok)
	}
	m, ok := p.Table(1)
	if at, has := m.Uint64(0); !ok || !has || at != 5_000_000 {
		t.Errorf("the position is %d", at)
	}
	if length, has := m.Uint64(1); !has || length != 3_600_000_000 {
		t.Errorf("the length is %d", length)
	}
	if _, has := m.Uint64(2); has || m.Text(3) != "" || m.Byte(100) != 0 || m.Texts(2) != nil {
		t.Error("there's a field that isn't there")
	}
	// Tables that are alike can share a list, which is then further on.
	b = append(b[:16], append([]byte{0xf0, 0xff, 0xff, 0xff}, b[20:]...)...)
	b = append(b[:32], b[8:16]...)
	copy(b[24:], []byte{0, 0, 0, 0})
	if p, ok := Root(b); !ok || p.Byte(0) != 2 {
		t.Error("can't read a list that comes after its table")
	}
}

var everything = Fields{
	0: byte(7), 1: "text", 2: true, 3: uint64(1 << 40), 4: float32(0.25), 5: []string{"a", "", "ccc"},
	7: Fields{0: "inside", 1: uint32(9)}, 8: Fields(nil), 9: "",
}

func check(t *testing.T, b []byte) {
	t.Helper()
	r, ok := Root(b)
	if !ok || r.Byte(0) != 7 || r.Text(1) != "text" || r.Byte(2) != 1 || r.Text(9) != "" || r.Byte(6) != 0 {
		t.Errorf("read back %+v", r)
	}
	if n, ok := r.Uint64(3); !ok || n != 1<<40 {
		t.Errorf("the number is %d", n)
	}
	if n, ok := r.Float(4); !ok || n != 0.25 {
		t.Errorf("the fraction is %g", n)
	}
	if all := r.Texts(5); !reflect.DeepEqual(all, []string{"a", "ccc"}) {
		t.Errorf("the list is %q", all)
	}
	inside, _ := r.Table(7)
	if n, ok := inside.Uint32(1); !ok || n != 9 || inside.Text(0) != "inside" {
		t.Errorf("the table in it is %+v", inside)
	}
	if _, ok := r.Table(8); !ok {
		t.Error("the empty table isn't there")
	}
}

func TestWriting(t *testing.T) {
	b := Write(everything)
	check(t, b)
	// Other libraries insist on this.
	var walk func(Table, Fields)
	walk = func(r Table, fields Fields) {
		if r.at%4 != 0 {
			t.Errorf("a table is at %d", r.at)
		}
		for n, value := range fields {
			at, ok := r.field(n, 1)
			switch v := value.(type) {
			case uint64:
				ok = ok && at%8 == 0
			case byte, bool:
			case string:
				ok = v == "" || ok && at%4 == 0
				if where, _ := follow(b, at); v != "" && (where%4 != 0 || b[where+4+len(v)] != 0) {
					t.Errorf("a text at %d isn't as it should be", where)
				}
			case Fields:
				inside, _ := r.Table(n)
				walk(inside, v)
			default:
				ok = ok && at%4 == 0
			}
			if !ok {
				t.Errorf("field %d is at %d", n, at)
			}
		}
	}
	r, _ := Root(b)
	walk(r, everything)
}

func TestStrange(t *testing.T) {
	long := Write(Fields{0: strings.Repeat("x", maxText+1), 1: "\xff", 2: make([]string, maxStrings+1)})
	r, _ := Root(long)
	if r.Text(0) != "" || r.Text(1) != "" {
		t.Error("read a text that's too long, or none")
	}
	b := Write(everything)
	for n := range b { // cut off anywhere
		read(b[:n])
	}
	for at := range b { // with any byte changed
		for _, wrong := range []byte{0, 1, 0x7f, 0x80, 0xff} {
			other := append([]byte{}, b...)
			other[at] = wrong
			read(other)
		}
	}
}

// read reads all that there could be, at any type. It must not panic.
func read(b []byte) (n int) {
	var walk func(Table, int)
	walk = func(r Table, deep int) {
		for i := range 12 {
			_, _ = r.Uint32(i)
			_, _ = r.Uint64(i)
			_, _ = r.Float(i)
			n += int(r.Byte(i)) + len(r.Text(i)) + len(r.Texts(i))
			if inside, ok := r.Table(i); ok && deep < 3 {
				walk(inside, deep+1)
			}
		}
	}
	if r, ok := Root(b); ok {
		walk(r, 0)
	}
	return n
}

func FuzzRead(f *testing.F) {
	b, _ := hex.DecodeString(golden)
	f.Add(b)
	f.Add(Write(everything))
	f.Fuzz(func(_ *testing.T, b []byte) { read(b) })
}
