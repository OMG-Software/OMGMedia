package upnp

import (
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "write the golden files")

// golden compares text with a file in testdata.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, []byte(got+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got+"\n" != string(want) {
		t.Errorf("%s differs. If that's right, run the test with -update.\ngot:\n%s\nwant:\n%s", name, got, want)
	}
}

// wellFormed checks that a parser can read it all.
func wellFormed(t *testing.T, text string) {
	t.Helper()
	d := xml.NewDecoder(strings.NewReader(text))
	for {
		if _, err := d.Token(); err == io.EOF {
			return
		} else if err != nil {
			t.Fatalf("%v in %s", err, text)
		}
	}
}

func TestDIDL(t *testing.T) {
	video := Resource{
		URL: "http://192.0.2.1:8200/media/7.mkv", Size: 5 << 30, Duration: 2*time.Hour + 3*time.Minute + 4*time.Second + 56*time.Millisecond,
		BitRate: 8_000_000, SampleRate: 48000, Channels: 6, Width: 1920, Height: 1080,
		ProtocolInfo: ProtocolInfo{MIMEType: "video/x-matroska", Seek: SeekBytes},
	}
	objects := []Object{
		{ID: "l1", ParentID: "0", Title: `Films & "Series" <new>`, Class: StorageFolder, Container: true, Children: 3},
		{ID: "c4", ParentID: "l1", Title: "Björk's album", Class: "object.container.album.musicAlbum", Container: true, Artist: "Björk",
			Art: []Art{{"http://192.0.2.1:8200/art/c4?a=1&b=2", "JPEG_TN"}}},
		{ID: "i7", ParentID: "c9", Title: "عربي עברית", Class: "object.item.videoItem", Date: "2019-01-01", Resources: []Resource{video}},
		{ID: "i8", ParentID: "c9", Title: "Emoji 🎬👨‍👩‍👧", Class: "object.item.audioItem.musicTrack", Artist: "A", AlbumArtist: "B", Album: "C", Track: 4},
		{ID: "i9", ParentID: "c9", Title: "bad\xff\x00\x1b\ntext\uFFFE", Class: "object.item.imageItem.photo", Resources: []Resource{
			{URL: "u", ProtocolInfo: ProtocolInfo{MIMEType: "image/jpeg", Profile: "JPEG_TN", Seek: SeekBytes, Converted: true, Image: true}}}},
	}
	for name, filter := range map[string]string{
		"didl-all.xml":      "*",
		"didl-required.xml": "@id,dc:title",
		"didl-some.xml":     "dc:creator, res@size ,container@childCount,upnp:artist",
	} {
		got := DIDL(objects, ParseFilter(filter))
		wellFormed(t, got)
		golden(t, name, strings.ReplaceAll(got, "><", ">\n<"))
	}
	if DIDL(objects, ParseFilter("")) != DIDL(objects, ParseFilter("*")) {
		t.Error("an empty filter should ask for everything")
	}
}

// Devices disagree about subtitles, so what they get depends on what they ask
// for and on what's known about them.
func TestCaptions(t *testing.T) {
	film := func(forms CaptionForms) []Object {
		return []Object{{
			ID: "i7", ParentID: "c9", Title: "Film", Class: "object.item.videoItem",
			Resources:    []Resource{{URL: "http://192.0.2.1:8200/media/7.mkv", Size: 5, ProtocolInfo: ProtocolInfo{MIMEType: "video/x-matroska", Seek: SeekBytes}}},
			Captions:     []Caption{{"http://192.0.2.1:8200/subtitles/i7/s1.srt?a&b"}, {"http://192.0.2.1:8200/subtitles/i7/s2.srt"}},
			CaptionForms: forms,
		}}
	}
	usual := CaptionForms{Resource: true}
	for _, tt := range []struct {
		name, filter string
		forms        CaptionForms
	}{
		{"captions-usual.xml", "*", usual},
		{"captions-all.xml", "*", AnyCaption},
		{"captions-samsung-asked.xml", "dc:title,sec:CaptionInfoEx", usual},
		{"captions-pv-asked.xml", "res,res@pv:subtitleFileUri,res@pv:subtitleFileType", usual},
		{"captions-dot.xml", "", CaptionForms{Dot: true}},
	} {
		got := DIDL(film(tt.forms), ParseFilter(tt.filter))
		wellFormed(t, got)
		golden(t, tt.name, strings.ReplaceAll(got, "><", ">\n<"))
	}
	if got := DIDL(film(AnyCaption), ParseFilter("dc:title,upnp:class")); strings.Contains(got, "<res") || strings.Contains(got, "xmlns:pv") {
		t.Errorf("sent what wasn't asked for: %s", got)
	}
	none := film(AnyCaption)
	none[0].Captions = nil
	if got := DIDL(none, ParseFilter("*")); strings.Contains(got, "sec:") || strings.Contains(got, "pv:") {
		t.Errorf("without subtitles: %s", got)
	}
}

func TestProtocolInfo(t *testing.T) {
	for want, p := range map[string]ProtocolInfo{
		"http-get:*:video/mp4:DLNA.ORG_OP=01;DLNA.ORG_CI=0;DLNA.ORG_FLAGS=01700000000000000000000000000000":                      {MIMEType: "video/mp4", Seek: SeekBytes},
		"http-get:*:audio/mpeg:DLNA.ORG_PN=MP3;DLNA.ORG_OP=10;DLNA.ORG_CI=1;DLNA.ORG_FLAGS=01700000000000000000000000000000":     {MIMEType: "audio/mpeg", Profile: "MP3", Seek: SeekTime, Converted: true},
		"http-get:*:image/jpeg:DLNA.ORG_PN=JPEG_SM;DLNA.ORG_OP=00;DLNA.ORG_CI=0;DLNA.ORG_FLAGS=00F00000000000000000000000000000": {MIMEType: "image/jpeg", Profile: "JPEG_SM", Seek: NoSeek, Image: true},
	} {
		if got := p.String(); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
}

func TestDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0: "0:00:00.000", 90 * time.Second: "0:01:30.000", 100*time.Hour + 5*time.Millisecond: "100:00:00.005", -time.Second: "0:00:00.000",
	} {
		if got := Duration(d); got != want {
			t.Errorf("%s: got %s", d, got)
		}
	}
}

const serviceType = "urn:schemas-upnp-org:service:Echo:1"

func device() *Device {
	echo := &Service{
		Name: "Echo", Type: serviceType, ID: "urn:upnp-org:serviceId:Echo",
		Events: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, r.Method) }),
		Variables: []Variable{
			{Name: "Text", Type: "string"}, {Name: "Count", Type: "ui4", Events: true},
			{Name: "Mode", Type: "string", Allowed: []string{"Loud", "Quiet"}},
		},
		Actions: []Action{{
			Name: "Say", In: []Argument{{"What", "Text"}, {"Times", "Count"}, {"How", "Mode"}}, Out: []Argument{{"Said", "Text"}, {"Total", "Count"}},
			Do: func(_ *http.Request, in map[string]string) ([]string, error) {
				switch in["What"] {
				case "unknown":
					return nil, &Error{701, "No such object"}
				case "broken":
					return nil, errors.New("secret detail")
				}
				return []string{in["What"] + in["How"], in["Times"]}, nil
			},
		}},
	}
	return &Device{
		Type: "urn:schemas-upnp-org:device:MediaServer:1", UUID: "00112233-4455-6677-8899-aabbccddeeff", Name: "Jo's <TV> & more",
		Manufacturer: "M", ManufacturerURL: "http://m.example/", Description: "D", Model: "Model", ModelURL: "http://m.example/m", DLNA: "DMS-1.50",
		Icons:    []Icon{{"/icon.png", "image/png", 48, []byte("png")}},
		Services: []*Service{echo}, Log: slog.New(slog.DiscardHandler),
	}
}

func TestDescriptions(t *testing.T) {
	d := device()
	mux := http.NewServeMux()
	d.Register(mux)
	get := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		if w.Code != 200 {
			t.Errorf("%s %s: status %d", method, path, w.Code)
		}
		return w
	}
	for name, path := range map[string]string{"device.xml": DescriptionPath, "service.xml": "/Echo/description.xml"} {
		w := get("GET", path)
		wellFormed(t, w.Body.String())
		golden(t, name, strings.ReplaceAll(w.Body.String(), "><", ">\n<"))
		if got := w.Header().Get("Content-Type"); got != `text/xml; charset="utf-8"` {
			t.Errorf("%s has type %s", path, got)
		}
	}
	if got := get("GET", "/icon.png").Body.String(); got != "png" {
		t.Errorf("the icon is %q", got)
	}
	if got := get("SUBSCRIBE", "/Echo/events").Body.String(); got != "SUBSCRIBE" {
		t.Errorf("got %q", got)
	}
}

func envelope(body string) string {
	return `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body>` + body + `</s:Body></s:Envelope>`
}

func say(arguments string) string {
	return envelope(`<u:Say xmlns:u="` + serviceType + `">` + arguments + `</u:Say>`)
}

func TestControl(t *testing.T) {
	mux := http.NewServeMux()
	device().Register(mux)
	const good = `<What>a &amp; &lt;b&gt;</What><Times>3</Times><How>Loud</How>`
	const header = `"` + serviceType + `#Say"`
	const said = `<Said>a &amp; &lt;b&gt;Loud</Said><Total>3</Total>`
	for _, tt := range []struct {
		name, header, body string
		status             int
		want               string
	}{
		{"good", header, say(good), 200, `<u:SayResponse xmlns:u="` + serviceType + `">` + said + `</u:SayResponse>`},
		{"no quotes round the header", strings.Trim(header, `"`), say(good), 200, said},
		{"no header", "", say(good), 200, said},
		{"other prefixes", header, `<Envelope xmlns="http://schemas.xmlsoap.org/soap/envelope/"><Header><x><y/></x></Header><Body><Say xmlns="` + serviceType + `">` + good + `</Say></Body></Envelope>`, 200, said},
		{"extra argument", header, say(good + `<More>1<b>2</b></More>`), 200, said},
		{"spaces and leading zeros", header, say(`<What></What><Times> 007 </Times><How> Quiet </How>`), 200, `<Said>Quiet</Said><Total>7</Total>`},
		{"rubbish at the end", header, say(good) + "\x00\x00", 200, said},

		{"unknown action", `"` + serviceType + `#Sing"`, envelope(`<u:Sing xmlns:u="` + serviceType + `"/>`), 500, `<errorCode>401</errorCode>`},
		{"other service", `"urn:other#Say"`, say(good), 500, `<errorCode>401</errorCode>`},
		{"other service, no header", "", envelope(`<u:Say xmlns:u="urn:other">` + good + `</u:Say>`), 500, `<errorCode>401</errorCode>`},
		{"header and body differ", `"` + serviceType + `#Sing"`, say(good), 500, `<errorCode>401</errorCode>`},
		{"missing argument", header, say(`<What>a</What><Times>3</Times>`), 500, `<errorCode>402</errorCode>`},
		{"not a number", header, say(`<What>a</What><Times>x</Times><How>Loud</How>`), 500, `<errorCode>402</errorCode>`},
		{"negative", header, say(`<What>a</What><Times>-1</Times><How>Loud</How>`), 500, `<errorCode>402</errorCode>`},
		{"too big", header, say(`<What>a</What><Times>4294967296</Times><How>Loud</How>`), 500, `<errorCode>402</errorCode>`},
		{"not allowed", header, say(`<What>a</What><Times>1</Times><How>Shrill</How>`), 500, `<errorCode>402</errorCode>`},
		{"action's own error", header, say(`<What>unknown</What><Times>1</Times><How>Loud</How>`), 500, `<errorCode>701</errorCode><errorDescription>No such object</errorDescription>`},
		{"our fault", header, say(`<What>broken</What><Times>1</Times><How>Loud</How>`), 500, `<errorCode>501</errorCode><errorDescription>Action Failed</errorDescription>`},

		{"empty", header, "", 400, ""},
		{"not XML", header, "hello", 400, ""},
		{"not SOAP", header, "<a/>", 400, ""},
		{"nothing in the body", header, envelope(""), 400, ""},
		{"cut off", header, say(good)[:200], 400, ""},
		{"argument twice", header, say(good + `<What>b</What>`), 400, ""},
		{"document type", header, `<!DOCTYPE x [<!ENTITY a "aaaa"><!ENTITY b "&a;&a;">]>` + say(`<What>&b;</What>`), 400, ""},
		{"unknown entity", header, say(`<What>&xxe;</What><Times>1</Times><How>Loud</How>`), 400, ""},
		{"huge", header, say(`<What>` + strings.Repeat("x", maxRequest) + `</What>`), 413, ""},
	} {
		r := httptest.NewRequest("POST", "/Echo/control", strings.NewReader(tt.body))
		if tt.header != "" {
			r.Header.Set("SOAPACTION", tt.header)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.want) {
			t.Errorf("%s: got %d %s", tt.name, w.Code, w.Body)
		}
		if strings.Contains(w.Body.String(), "secret") {
			t.Errorf("%s: gave away internals: %s", tt.name, w.Body)
		}
		if tt.status == 200 || tt.status == 500 {
			wellFormed(t, w.Body.String())
			const ext = "EXT: "
			var headers strings.Builder
			if err := w.Header().Write(&headers); err != nil || !strings.Contains(headers.String(), ext) || w.Header().Get("Content-Length") != fmt.Sprint(w.Body.Len()) {
				t.Errorf("%s: headers are %v", tt.name, w.Header())
			}
		}
	}
}

func TestFaultIsWhole(t *testing.T) {
	w := httptest.NewRecorder()
	sendFault(w, ErrInvalidArgs)
	golden(t, "fault.xml", w.Body.String())
}

func FuzzParseCall(f *testing.F) {
	f.Add(say(`<What>a</What>`))
	f.Add(envelope(""))
	f.Add(`<a><b><c><d><e>`)
	f.Fuzz(func(t *testing.T, text string) {
		c, err := parseCall(xml.NewDecoder(strings.NewReader(text)))
		if err == nil && c.action == "" {
			t.Errorf("no action in %q, but no error", text)
		}
	})
}
