package gena

import "testing"

func FuzzParseTimeout(f *testing.F) {
	for _, s := range []string{"Second-1800", "infinite", "Second-9223372036854775807", "Second--1", "Second-0"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if d := parseTimeout(s); d < shortest || d > length {
			t.Errorf("%q lasts %s", s, d)
		}
	})
}
