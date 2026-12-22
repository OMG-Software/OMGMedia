package cast

import (
	"net/netip"
	"testing"
	"unicode/utf8"

	"github.com/OMG-Software/OMGMedia/internal/mdns"
)

func FuzzDescribe(f *testing.F) {
	f.Add("0123456789abcdef0123456789abcdef", "Kitchen\x00", "Chromecast", "4101")
	f.Fuzz(func(t *testing.T, id, name, model, can string) {
		d, ok := describe(mdns.Instance{From: netip.MustParseAddr("192.0.2.1"), Port: 8009, Text: map[string]string{"id": id, "fn": name, "md": model, "ca": can}})
		if ok && (d.Info.Name == "" || !utf8.ValidString(d.Info.Name+d.Info.Model+d.Info.ID)) {
			t.Errorf("got %+v", d.Info)
		}
	})
}
