package fcast

import (
	"net/netip"
	"testing"
	"unicode/utf8"

	"github.com/OMG-Software/OMGMedia/internal/mdns"
)

func FuzzAbout(f *testing.F) {
	f.Add("FCast-Kitchen", "App", "4", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	f.Add("\xff", "\x00", "3", "")
	f.Fuzz(func(t *testing.T, name, app, version, key string) {
		d, ok := about(mdns.Instance{Name: name, From: netip.MustParseAddr("192.0.2.1"), Port: 46899, Text: map[string]string{"appname": app, "v": version, "fp": key}})
		if ok && (d.Info.Name == "" || !utf8.ValidString(d.Info.Name+d.Info.Model) || (d.Key != "" && len(d.Key) != 32)) {
			t.Errorf("got %+v", d)
		}
		if version == "4" && ok && d.Key == "" {
			t.Error("it would be used without encryption")
		}
	})
}
