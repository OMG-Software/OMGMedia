package upnp

import (
	"net/netip"
	"net/url"
	"testing"
	"time"
	"unicode/utf8"
)

func FuzzTimes(f *testing.F) {
	for _, s := range []string{"0:05:35.1", "npt=335.1-", "npt=0:05:35.1-0:06:00", "npt=1e300-", "65535:65535:65535.9999999", "npt=0:00:00.1e300-", "npt=-1-"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if d, ok := ParseTime(s); d < 0 || (!ok && d != 0) || d > 100_000*time.Hour {
			t.Errorf("%q is %s", s, d)
		}
		if d, ok := ParseTimeSeek(s); d < 0 || (!ok && d != 0) || d > 100_000*time.Hour {
			t.Errorf("from %q is %s", s, d)
		}
	})
}

func FuzzParseFilter(f *testing.F) {
	f.Add("*")
	f.Add("dc:title,res@size,@childCount,container@searchable")
	f.Fuzz(func(t *testing.T, s string) {
		if filter := ParseFilter(s); s == "" && !filter.has("res") {
			t.Error("an empty filter leaves something out")
		}
	})
}

// FuzzDevice stands for whatever a device answers.
func FuzzDevice(f *testing.F) {
	f.Add([]byte(`<root><URLBase>http://192.0.2.1:80/x/</URLBase><device><UDN>uuid:a</UDN><friendlyName>TV &amp &</friendlyName><serviceList><service>` +
		`<serviceType>s</serviceType><SCPDURL>/d.xml</SCPDURL><controlURL>c</controlURL><eventSubURL>http://192.0.2.2/e</eventSubURL></service></serviceList></device></root>`))
	f.Add([]byte(`<root><device><deviceList><device><UDN>a</UDN><serviceList><service><controlURL>//192.0.2.1:0/</controlURL></service></serviceList></device></deviceList></device></root>`))
	f.Add([]byte(`<scpd><serviceStateTable><stateVariable><name>Volume</name><allowedValueRange><maximum> 30 </maximum></allowedValueRange></stateVariable></serviceStateTable></scpd>`))
	f.Add([]byte(`<Envelope><Body><Fault><detail><UPnPError><errorCode>701</errorCode><errorDescription>no</errorDescription></UPnPError></detail></Fault></Body></Envelope>`))
	from := netip.MustParseAddr("192.0.2.1")
	at := &url.URL{Scheme: "http", Host: "192.0.2.1:49152", Path: "/a/d.xml"}
	f.Fuzz(func(t *testing.T, body []byte) {
		fit := func(s string) {
			if !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxName {
				t.Errorf("%q can be shown", s)
			}
		}
		if d, err := parseDescription(body, at, from, "a"); err == nil {
			fit(d.Name)
			fit(d.Manufacturer)
			fit(d.Model)
			for _, s := range d.Services {
				for _, u := range []*url.URL{s.Control, s.Description, s.Events} {
					if u != nil && (u.Hostname() != "192.0.2.1" || u.Scheme != "http" || u.User != nil) {
						t.Errorf("it would be sent to %s", u)
					}
				}
			}
		}
		_, _ = parseMaximum(body, "Volume")
		fit(parseFault(body).Description)
		_, _ = parseCall(lenient(body))
	})
}
