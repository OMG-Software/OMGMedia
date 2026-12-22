package mediaserver

import (
	"strings"
	"testing"
)

func FuzzParseID(f *testing.F) {
	for _, s := range []string{"i1", "l2-artist", "c9223372036854775807", "p1", "i01", "i-1", "0", "l1-", "é1", "i1.mp4"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if id, ok := parseID(s); ok && (id.String() != s || id.key <= 0) {
			t.Errorf("%q was read as %s", s, id)
		}
		if id, ok := fileID(s); ok && !strings.HasPrefix(s, id.String()) {
			t.Errorf("%q was read as %s", s, id)
		}
	})
}

func FuzzParseSort(f *testing.F) {
	f.Add("+upnp:album,-dc:date")
	f.Add("+-dc:title,,")
	f.Fuzz(func(t *testing.T, s string) {
		all, err := parseSort(s)
		if err != nil && all != nil || len(all) > len(sortable) {
			t.Errorf("%q gave %v, %v", s, all, err)
		}
		for _, o := range all {
			if o.By == "" {
				t.Errorf("%q sorts by nothing", s)
			}
		}
	})
}
