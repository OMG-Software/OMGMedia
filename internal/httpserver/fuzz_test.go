package httpserver

import (
	"net/netip"
	"os"
	"regexp"
	"strings"
	"testing"
)

func FuzzHosts(f *testing.F) {
	for _, s := range []string{"localhost:8080", "[::1]:80", "192.0.2.1", "evil.example", "evil.example:80:80", "media.home", "[fe80::1%25eth0]:1", "localhost.evil.example"} {
		f.Add(s)
	}
	hosts := Hosts{"media.home"}
	f.Fuzz(func(t *testing.T, s string) {
		if !hosts.Allow(s) {
			return
		}
		// A website's own name has letters and a dot, and nothing else has.
		name := strings.TrimSuffix(strings.ToLower(s), ".")
		if h, _, ok := strings.Cut(name, ":"); ok {
			name = strings.TrimSuffix(h, ".")
		}
		if _, err := netip.ParseAddr(name); err == nil || !website.MatchString(name) || name == "media.home" {
			return
		}
		if own, _ := os.Hostname(); name != strings.ToLower(own) && !strings.HasSuffix(name, ".local") {
			t.Errorf("%q was let in", s)
		}
	})
}

var website = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`)
