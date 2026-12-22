package upnp

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

var here = netip.MustParseAddr("127.0.0.1")

// remote serves each path's text, as another device would.
func remote(t *testing.T, pages map[string]string) (address string) {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		text, ok := pages[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if to, ok := strings.CutPrefix(text, "to "); ok {
			http.Redirect(w, r, to, http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, text)
	}))
	t.Cleanup(s.Close)
	return s.URL
}

const transport = "urn:schemas-upnp-org:service:AVTransport:1"

func describing(base, services string) string {
	return `<?xml version="1.0"?><root xmlns="urn:schemas-upnp-org:device-1-0">` + base + `<device>
		<friendlyName>Speaker</friendlyName><UDN>uuid:outer</UDN>
		<deviceList><device><friendlyName> Living &amp; dining` + "\u202e\n" + ` room </friendlyName><manufacturer>M & M</manufacturer>
		<modelName>X1</modelName><UDN>uuid:tv</UDN><serviceList>` + services + `</serviceList></device></deviceList></device></root>`
}

func service(control, events string) string {
	return `<service><serviceType>` + transport + `</serviceType><SCPDURL>/s.xml</SCPDURL><controlURL>` + control +
		`</controlURL><eventSubURL>` + events + `</eventSubURL></service>`
}

func TestDescribe(t *testing.T) {
	c := &Client{HTTP: NewHTTPClient(nil)}
	for name, tt := range map[string]struct {
		page            string
		control, events string // relative to the server; "" for none
	}{
		"absolute paths": {describing("", service("/c", "/e")), "/c", "/e"},
		"relative paths": {describing("", service("c", "e?x=1")), "/dir/c", "/dir/e?x=1"},
		"with a base":    {describing("<URLBase>BASE/other/</URLBase>", service("c", "")), "/other/c", ""},
		"foreign base":   {describing("<URLBase>http://192.168.1.1/</URLBase>", service("/c", "")), "/c", ""},
		"foreign events": {describing("", service("/c", "http://192.168.1.1/e")), "/c", ""},
		"foreign":        {describing("", service("http://192.168.1.1/c", "/e")), "", ""},
		"a host name":    {describing("", service("http://localhost/c", "/e")), "", ""},
		"HTTPS":          {describing("", service("https://127.0.0.1/c", "/e")), "", ""},
		"a file":         {describing("", service("file:///etc/passwd", "/e")), "", ""},
		"a login":        {describing("", service("http://a:b@127.0.0.1/c", "/e")), "", ""},
	} {
		pages := map[string]string{}
		base := remote(t, pages)
		pages["/dir/d.xml"] = strings.ReplaceAll(tt.page, "BASE", base)
		d, err := c.Describe(t.Context(), base+"/dir/d.xml", "tv", here)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if d.Name != "Living & dining room" || d.Manufacturer != "M & M" || d.Model != "X1" {
			t.Errorf("%s: got %+v", name, d)
		}
		s := d.Service("urn:schemas-upnp-org:service:AVTransport:3")
		if tt.control == "" {
			if s != nil {
				t.Errorf("%s: found %+v", name, s)
			}
			continue
		}
		if s == nil || s.Control.String() != base+tt.control || (s.Events == nil) != (tt.events == "") || (s.Events != nil && s.Events.String() != base+tt.events) {
			t.Errorf("%s: found %+v", name, s)
		}
	}
}

func TestDescribeRefuses(t *testing.T) {
	c := &Client{HTTP: NewHTTPClient(nil)}
	good := describing("", service("/c", "/e"))
	base := remote(t, map[string]string{
		"/good": good, "/moved": "to /good", "/long": good + strings.Repeat(" ", maxAnswer), "/rubbish": "\x00\x01", "/empty": "",
		"/deep": strings.Repeat("<root><device>", 20_000), "/html": "<html></html>",
	})
	for _, tt := range []struct{ location, id, from string }{
		{base + "/good", "another", "127.0.0.1"},
		{base + "/good", "tv", "192.168.1.20"}, // someone else's address
		{base + "/moved", "tv", "127.0.0.1"},
		{base + "/long", "tv", "127.0.0.1"},
		{base + "/rubbish", "tv", "127.0.0.1"},
		{base + "/empty", "tv", "127.0.0.1"},
		{base + "/deep", "tv", "127.0.0.1"},
		{base + "/html", "tv", "127.0.0.1"},
		{base + "/missing", "tv", "127.0.0.1"},
		{"http://8.8.8.8/d.xml", "tv", "8.8.8.8"}, // not on this network
		{"http://localhost/", "tv", "127.0.0.1"},
		{"not an address", "tv", "127.0.0.1"},
	} {
		if d, err := c.Describe(t.Context(), tt.location, tt.id, netip.MustParseAddr(tt.from)); err == nil {
			t.Errorf("%s from %s gave %+v", tt.location, tt.from, d)
		} else if strings.Contains(err.Error(), "://") {
			t.Errorf("the error has a whole address: %v", err)
		}
	}
}

func TestCall(t *testing.T) {
	var got string
	device := &Device{Log: slog.New(slog.DiscardHandler), Services: []*Service{{
		Name: "AVTransport", Type: transport,
		Variables: []Variable{{Name: "S", Type: "string"}, {Name: "N", Type: "ui4"}},
		Actions: []Action{{
			Name: "Set", In: []Argument{{"InstanceID", "N"}, {"Title", "S"}}, Out: []Argument{{"Answer", "S"}},
			Do: func(r *http.Request, in map[string]string) ([]string, error) {
				got = in["Title"]
				if got == "no" {
					return nil, &Error{701, "Transition not available"}
				}
				return []string{"<" + got + ">"}, nil
			},
		}},
	}}}
	mux := http.NewServeMux()
	device.Register(mux)
	s := httptest.NewServer(mux)
	defer s.Close()
	c := &Client{HTTP: NewHTTPClient(nil)}
	control, _ := url.Parse(s.URL + "/AVTransport/control")
	service := &RemoteService{Type: transport, Control: control}

	const title = `Tom & "Jerry" <1940> 🎬`
	answer, err := c.Call(t.Context(), service, "Set", "InstanceID", "0", "Title", title)
	if err != nil || got != title || answer["Answer"] != "<"+title+">" {
		t.Errorf("sent %q, got %v, %v", got, answer, err)
	}
	_, err = c.Call(t.Context(), service, "Set", "InstanceID", "0", "Title", "no")
	if fault, ok := errors.AsType[*Error](err); !ok || fault.Code != 701 || fault.Description != "Transition not available" {
		t.Errorf("a refusal gave %v", err)
	}
	if _, err = c.Call(t.Context(), service, "Dance"); err == nil {
		t.Error("an unknown action worked")
	}
	if n, err := c.Maximum(t.Context(), service, "Volume"); n != 0 || err != nil {
		t.Errorf("no description gave %d, %v", n, err)
	}
}

func TestRequestOnTheWire(t *testing.T) {
	var request *http.Request
	var body string
	s := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		request, body = r, string(data)
	}))
	defer s.Close()
	control, _ := url.Parse(s.URL)
	c := &Client{HTTP: NewHTTPClient(nil)}
	_, _ = c.Call(t.Context(), &RemoteService{Type: transport, Control: control}, "Seek", "InstanceID", "0", "Unit", "REL_TIME", "Target", "1:02:03")
	golden(t, "call.xml", body)
	if h := request.Header; h.Get("SOAPACTION") != `"`+transport+`#Seek"` || h.Get("Content-Type") != `text/xml; charset="utf-8"` ||
		len(h["User-Agent"]) != 1 || request.ContentLength != int64(len(body)) || !request.Close {
		t.Errorf("headers are %v", h)
	}
}

func TestStrangeAnswers(t *testing.T) {
	envelope := func(body string) string {
		return `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body>` + body + `</s:Body></s:Envelope>`
	}
	for name, tt := range map[string]struct {
		status int
		body   string
		want   string // the answer's X, or what's in the error
		code   int
	}{
		"usual":           {200, envelope(`<u:GetResponse xmlns:u="t"><X>1</X></u:GetResponse>`), "1", 0},
		"other prefixes":  {200, `<Envelope><Body><GetResponse><X>1</X></GetResponse></Body></Envelope>`, "1", 0},
		"unescaped &":     {200, envelope(`<GetResponse><X>a&b</X></GetResponse>`), "a&b", 0},
		"rubbish after":   {200, envelope(`<GetResponse><X>1</X></GetResponse>`) + "\x00\x00", "1", 0},
		"fault":           {500, envelope(`<s:Fault><detail><UPnPError><errorCode> 718 </errorCode><errorDescription>No</errorDescription></UPnPError></detail></s:Fault>`), "No", 718},
		"fault, no error": {500, envelope(`<s:Fault><faultstring>?</faultstring></s:Fault>`), "no reason", 501},
		"fault with 200":  {200, envelope(`<s:Fault><detail><UPnPError><errorCode>701</errorCode></UPnPError></detail></s:Fault>`), "701", 701},
		"another answer":  {200, envelope(`<SetResponse/>`), "SetResponse", 0},
		"HTML":            {404, `<html>Not found</html>`, "404", 0},
		"empty":           {200, ``, "read the answer", 0},
		"empty error":     {500, ``, "500", 0},
		"document type":   {200, `<!DOCTYPE x [<!ENTITY e "y">]>` + envelope(`<GetResponse><X>&e;</X></GetResponse>`), "document type", 0},
		"too long":        {200, envelope(`<GetResponse><X>` + strings.Repeat("x", maxAnswer) + `</X></GetResponse>`), "too long", 0},
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tt.status)
			_, _ = io.WriteString(w, tt.body)
		}))
		control, _ := url.Parse(s.URL)
		answer, err := (&Client{HTTP: NewHTTPClient(nil)}).Call(t.Context(), &RemoteService{Type: transport, Control: control}, "Get")
		s.Close()
		fault, _ := errors.AsType[*Error](err)
		if fault == nil {
			fault = &Error{}
		}
		if got := fmt.Sprint(answer["X"], err); !strings.Contains(got, tt.want) || fault.Code != tt.code {
			t.Errorf("%s: got %q, %v", name, answer["X"], err)
		}
	}
}

func TestMaximum(t *testing.T) {
	base := remote(t, map[string]string{"/s.xml": `<scpd><serviceStateTable>
		<stateVariable><name>Mute</name></stateVariable>
		<stateVariable><name>Volume</name><allowedValueRange><minimum>0</minimum><maximum> 40 </maximum></allowedValueRange></stateVariable>
		</serviceStateTable></scpd>`})
	u, _ := url.Parse(base + "/s.xml")
	c := &Client{HTTP: NewHTTPClient(nil)}
	for variable, want := range map[string]int{"Volume": 40, "Mute": 0, "Other": 0} {
		if n, err := c.Maximum(t.Context(), &RemoteService{Description: u}, variable); n != want || err != nil {
			t.Errorf("%s: got %d, %v", variable, n, err)
		}
	}
}

func TestParseFormats(t *testing.T) {
	got := ParseFormats("http-get:*:video/mp4:DLNA.ORG_PN=AVC_MP4_BL;DLNA.ORG_OP=01, http-get:*:Audio/L16;rate=44100:DLNA.ORG_PN=LPCM," +
		"http-get:*:video/x-matroska:*,http-get:*:video/x-matroska:*,rtsp-rtp-udp:*:video/mp4:*,http-get:*:*:*,,:::,rubbish," +
		"http-get:*:video:*,http-get:*:image/jpeg,\n http-get:*:audio/mpeg:a:b:c")
	want := []Format{{"video/mp4", "AVC_MP4_BL"}, {"audio/l16", "LPCM"}, {"video/x-matroska", ""}, {"*", ""}, {"image/jpeg", ""}, {"audio/mpeg", ""}}
	if !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
	var many strings.Builder
	for i := range 3 * maxFormats {
		fmt.Fprintf(&many, "http-get:*:video/x%d:*,", i)
	}
	if n := len(ParseFormats(many.String())); n != maxFormats {
		t.Errorf("kept %d", n)
	}
}

func TestTimes(t *testing.T) {
	for text, want := range map[string]time.Duration{
		"0:01:02": 62 * time.Second, "00:01:02.500": 62*time.Second + 500*time.Millisecond, " 12:00:00 ": 12 * time.Hour,
		"0:00:00.": 0, "0:00:01.5e300": time.Second, "0:00:01.5e9": time.Second, "0:00:01.F1/2": time.Second,
		"NOT_IMPLEMENTED": -1, "": -1, "1:02": -1, "-1:00:00": -1, "0:99999999:00": -1, "1:2:3:4": -1,
	} {
		got, ok := ParseTime(text)
		if !ok {
			got = -1
		}
		if got != want {
			t.Errorf("%q: got %s", text, got)
		}
	}
	for d, want := range map[time.Duration]string{0: "0:00:00", -time.Second: "0:00:00", 3725*time.Second + 999*time.Millisecond: "1:02:05"} {
		if got := Time(d); got != want {
			t.Errorf("%s: got %s", d, got)
		}
	}
}

func FuzzParseFormats(f *testing.F) {
	f.Add("http-get:*:video/mp4:DLNA.ORG_PN=X;,http-get:*:*:*")
	f.Fuzz(func(t *testing.T, list string) {
		for _, format := range ParseFormats(list) {
			if format.MIMEType != "*" && !strings.Contains(format.MIMEType, "/") {
				t.Errorf("%q gave %+v", list, format)
			}
		}
	})
}
