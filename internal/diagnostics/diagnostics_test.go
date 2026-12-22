package diagnostics

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

var tv = netip.MustParseAddr("192.168.7.23")

// private is all that mustn't be in a bundle, whatever it was in.
var private = []string{
	"192.168.7.23", "192.168.7.5", "10.11.12.13", "fe80::1c2d:3eff:fe4f:5a6b", "1c2d:3eff",
	"a4:b1:c1:22:33:44", "a4-b1-c1-22-33-44", "a4b1c1223344", "a4b1c1",
	"6f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0", "6f1e2d3c", "a5b4c3d2e1f0",
	"Jo's telly", "Jo&apos;s", "Jo%27s", "telly", "Bjørn", "The Secret Film", "Secret%20Film", "Secret_Film", "A Private Song", "Hidden Artist",
	"SN0042XYZ", "5012345678900", "jo@example.org", "hal9000", "/home/jo", "Holiday 2019", "Kitchen",
	"q7Zk93LmWx02RtYpBv55", "dGhpcyBpcyBhIHNlY3JldA0", "sessionvalue", "hunter2", "2019-07-14",
}

const description = `<?xml version="1.0"?>
<!-- made for Jo's telly -->
<root xmlns="urn:schemas-upnp-org:device-1-0" xmlns:dlna="urn:schemas-dlna-org:device-1-0" configId="12">
  <specVersion><major>1</major><minor>0</minor></specVersion>
  <URLBase>http://192.168.7.23:9197/</URLBase>
  <device>
    <deviceType>urn:schemas-upnp-org:device:MediaRenderer:1</deviceType>
    <friendlyName>[TV] Jo&apos;s telly</friendlyName>
    <manufacturer>Acme Electronics</manufacturer>
    <modelName>UE40D7000</modelName>
    <modelNumber>KDL-40EX523</modelNumber>
    <modelDescription>Telly for Bjørn</modelDescription>
    <serialNumber>SN0042XYZ</serialNumber>
    <UDN>uuid:6f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0</UDN>
    <UPC>5012345678900</UPC>
    <sec:deviceID xmlns:sec="http://www.sec.co.kr/dlna">SN0042XYZ</sec:deviceID>
    <vendorExtra owner="Bjørn">a4b1c1223344</vendorExtra>
    <serviceList><service>
      <serviceType>urn:schemas-upnp-org:service:AVTransport:1</serviceType>
      <controlURL>/upnp/control/AVTransport1</controlURL>
      <eventSubURL>/dev/6f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0/event?token=q7Zk93LmWx02RtYpBv55</eventSubURL>
    </service></serviceList>
  </device>
</root>`

const didl = `<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/">` +
	`<item id="i10" parentID="v3" restricted="1"><dc:title>The Secret Film</dc:title><upnp:class>object.item.videoItem.movie</upnp:class>` +
	`<dc:creator>Hidden Artist</dc:creator><dc:date>2019-07-14</dc:date><upnp:album>Holiday 2019</upnp:album><dc:description>By &amp; for Bjørn</dc:description>` +
	`<upnp:albumArtURI>http://192.168.7.5:8200/art/thumb/i10.jpg</upnp:albumArtURI>` +
	`<res protocolInfo="http-get:*:video/mp4:DLNA.ORG_PN=AVC_MP4_BL_CIF15_AAC_520;DLNA.ORG_OP=01;DLNA.ORG_FLAGS=01700000000000000000000000000000" size="734003200" duration="1:45:07.250">http://192.168.7.5:8200/cast/dGhpcyBpcyBhIHNlY3JldA0/media.mp4</res></item></DIDL-Lite>`

func soap(body string) string {
	return `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>` + body + `</s:Body></s:Envelope>`
}

func quote(s string) string { return escape(s, `"`) }

// recorded returns the files of a bundle, after a device has said all of it.
func recorded(t *testing.T) (map[string][]byte, string) {
	t.Helper()
	r := &Recorder{}
	r.Start("dlna:tv", tv)
	ask := func(method, path, from, body, contentType, answer string, headers ...string) {
		t.Helper()
		q := httptest.NewRequest(method, path, strings.NewReader(body))
		q.RemoteAddr, q.Host = from, "192.168.7.5:8200"
		for i := 0; i < len(headers); i += 2 {
			q.Header[headers[i]] = append(q.Header[headers[i]], headers[i+1])
		}
		w := httptest.NewRecorder()
		r.Handler(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			if got, err := io.ReadAll(q.Body); err != nil || string(got) != body {
				t.Errorf("the handler got %q, %v", got, err)
			}
			w.Header().Set("Content-Type", contentType)
			w.Header()["CaptionInfo.sec"] = []string{"http://192.168.7.5:8200/cast/dGhpcyBpcyBhIHNlY3JldA0/subtitles.srt"}
			_, _ = io.WriteString(w, answer)
		})).ServeHTTP(w, q)
		if w.Body.String() != answer {
			t.Errorf("the device got %q", w.Body)
		}
	}
	const from = "192.168.7.23:40000"
	ask("POST", "/ContentDirectory/control", from,
		soap(`<u:Search xmlns:u="urn:schemas-upnp-org:service:ContentDirectory:1"><ContainerID>0</ContainerID><SearchCriteria>upnp:class derivedfrom &quot;object.item.videoItem&quot; and dc:title contains &quot;Secret Film&quot;</SearchCriteria><Filter>*</Filter><StartingIndex>0</StartingIndex></u:Search>`),
		`text/xml; charset="utf-8"`,
		soap(`<u:SearchResponse xmlns:u="urn:schemas-upnp-org:service:ContentDirectory:1"><Result>`+quote(didl)+`</Result><NumberReturned>1</NumberReturned><TotalMatches>1</TotalMatches></u:SearchResponse>`),
		"User-Agent", "DLNADOC/1.50 SEC_HHP_[TV] Jo's telly/1.0", "X-Owner", "Bjørn", "Cookie", "id=sessionvalue", "Authorization", "Basic hunter2",
		"X-AV-Client-Info", `av=5.0; cn="Sony Corporation"; mn="BRAVIA KDL-40EX523"; mv="1.7";`, "X-AV-Physical-Unit-Info", `pa="Kitchen"`,
		"From", "jo@example.org", "SOAPACTION", `"urn:schemas-upnp-org:service:ContentDirectory:1#Search"`)
	ask("SUBSCRIBE", "/ContentDirectory/events", from, "", "text/plain", "", "CALLBACK", "<http://192.168.7.23:9000/a4b1c1223344/cb?x=q7Zk93LmWx02RtYpBv55>", "NT", "upnp:event", "TIMEOUT", "Second-1800")
	ask("GET", "/media/i10.mp4", from, "", "video/mp4", "The Secret Film as bytes", "Range", "bytes=0-", "Referer", "http://hal9000.lan/The%20Secret%20Film")
	ask("NOTIFY", "/notify/dGhpcyBpcyBhIHNlY3JldA0", from,
		`<e:propertyset xmlns:e="urn:schemas-upnp-org:event-1-0"><e:property><LastChange>`+quote(`<Event xmlns="urn:schemas-upnp-org:metadata-1-0/AVT/"><InstanceID val="0"><TransportState val="PLAYING"/><CurrentTrackMetaData val="`+quote(didl)+`"/><AVTransportURI val="http://192.168.7.5:8200/cast/dGhpcyBpcyBhIHNlY3JldA0/media.mp4"/><X_Seen val="a4-b1-c1-22-33-44"/></InstanceID></Event>`)+`</LastChange></e:property></e:propertyset>`,
		"text/plain", "", "SID", "uuid:6f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0")
	ask("POST", "/x", from, `<a><title>The Secret Film</title><b owner=Bjørn>jo@example.org</b><c>Kitchen`, "text/html", "Kitchen")
	ask("POST", "/x", from, "not XML at all, says Bjørn", "text/xml", `{"owner":"Bjørn"}`)
	ask("GET", "/The%20Secret%20Film/home/jo/Secret_Film.mkv", from, "", "text/plain", "", "User-Agent", "Player/1.0 (Jo's telly; fe80::1c2d:3eff:fe4f:5a6b; 10.11.12.13; hal9000; A4:B1:C1:22:33:44; /home/jo/x)")
	ask("GET", "/prepared/i12.mp4", from, "", "video/mp4", "The Secret Film as bytes", "Range", "bytes=0-")
	ask("GET", "/media/i11.mp4", "192.168.7.99:1", "", "text/plain", "", "User-Agent", "Another device")

	client := &http.Client{Transport: r.Transport(trip(func(q *http.Request) (*http.Response, error) {
		if q.Body != nil {
			if _, err := io.Copy(io.Discard, q.Body); err != nil {
				return nil, err
			}
		}
		if q.URL.Path == "/gone" {
			return nil, errors.New("gone")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/xml"}, "Server": {"SHP, UPnP/1.0, Acme UPnP SDK/1.0"}, "Set-Cookie": {"sessionvalue"}}, Body: io.NopCloser(strings.NewReader(description)), Request: q}, nil
	}))}
	resp, err := client.Get("http://192.168.7.23:9197/dmr")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := io.ReadAll(resp.Body); string(got) != description {
		t.Errorf("we got %q", got)
	}
	resp.Body.Close()
	resp, err = client.Post("http://192.168.7.23:9197/upnp/control/AVTransport1", "text/xml",
		strings.NewReader(soap(`<u:SetAVTransportURI xmlns:u="urn:schemas-upnp-org:service:AVTransport:1"><InstanceID>0</InstanceID><CurrentURI>http://192.168.7.5:8200/cast/dGhpcyBpcyBhIHNlY3JldA0/media.mp4</CurrentURI><CurrentURIMetaData>`+quote(didl)+`</CurrentURIMetaData></u:SetAVTransportURI>`)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if _, err := client.Get("http://192.168.7.23:9197/gone"); err == nil {
		t.Error("no error")
	}
	if resp, err = client.Get("http://192.168.7.88/dmr"); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	var out bytes.Buffer
	if err := r.Bundle(&out, Private{Names: []string{"Jo's telly", "Bjørn", "hal9000", "Kitchen", "video", "TV"}, Titles: []string{"A Private Song"}}); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	var all strings.Builder
	for _, f := range z.File {
		in, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(in)
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = data
		fmt.Fprintf(&all, "== %s\n%s\n", f.Name, data)
	}
	return files, all.String()
}

type trip func(*http.Request) (*http.Response, error)

func (f trip) RoundTrip(q *http.Request) (*http.Response, error) { return f(q) }

func TestNothingPrivateIsLeft(t *testing.T) {
	_, all := recorded(t)
	lower := strings.ToLower(all)
	unescaped, _ := url.PathUnescape(strings.ReplaceAll(lower, "%", "%25"))
	for _, p := range private {
		if at := strings.Index(lower, strings.ToLower(p)); at >= 0 || strings.Contains(unescaped, strings.ToLower(p)) {
			at = max(at, 0)
			t.Errorf("%q is still there: …%s…", p, all[max(0, at-80):min(len(all), at+80)])
		}
	}
	if t.Failed() {
		t.Log(all)
	}
}

func TestWhatIsLeft(t *testing.T) {
	files, all := recorded(t)
	for _, want := range []string{
		"UE40D7000", "KDL-40EX523", "Acme Electronics", "/upnp/control/AVTransport1", "SEC_HHP_[TV]", `cn="Sony Corporation"; mn="BRAVIA`,
		"DLNA.ORG_PN=AVC_MP4_BL_CIF15_AAC_520;DLNA.ORG_OP=01;DLNA.ORG_FLAGS=01700000000000000000000000000000", "http-get:*:video/mp4:",
		"object.item.videoItem.movie", `size=&quot;734003200&quot;`, "1:45:07.250", "/media/i10.mp4", "/prepared/i12.mp4", "bytes=0-", "Second-1800", "#Search",
		`derivedfrom &quot;object.item.videoItem&quot; and dc:title contains &quot;Title-`, "NT: upnp:event", "SHP, UPnP/1.0",
		"24 bytes", "Cookie: Text-", "HTTP/1.1 200 OK", "Look through this before you share it", "/gone: no answer", "PLAYING", "1111-11-11",
		"the rest, as it isn't proper XML", `s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"`,
	} {
		if !strings.Contains(all, want) {
			t.Errorf("%q isn't there", want)
		}
	}
	if strings.Contains(all, "Another device") {
		t.Error("it recorded another device")
	}
	if len(files) != 1+8*2+3*2-1 {
		t.Errorf("there are %d files", len(files))
	}
	// The film is the same one wherever it's named, and so is its secret.
	for word, times := range map[string]int{"/cast/Secret-1/media.mp4": 5, "uuid:00000000-0000-4000-8000-000000000001": 2, "Title-2": 6} {
		if got := strings.Count(all, word); got < times {
			t.Errorf("%q is there %d times", word, got)
		}
	}
	if t.Failed() {
		t.Log(all)
	}
}

func TestReadingABundle(t *testing.T) {
	files, _ := recorded(t)
	all, err := Read(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 11 || all[0].FromUs || !all[8].FromUs || all[10].Response != nil {
		t.Fatalf("read %+v", all)
	}
	first := all[0]
	body, err := io.ReadAll(first.Request.Body)
	if err != nil || first.Request.Method != "POST" || first.Request.URL.Path != "/ContentDirectory/control" || !bytes.Contains(body, []byte("</s:Envelope>")) ||
		first.Request.Header.Get("SOAPAction") != `"urn:schemas-upnp-org:service:ContentDirectory:1#Search"` || first.Request.Host != "192.0.2.1:8200" {
		t.Errorf("request %+v, %s, %v", first.Request, body, err)
	}
	if body, err := io.ReadAll(first.Response.Body); err != nil || first.Response.StatusCode != 200 || !bytes.HasSuffix(body, []byte("</s:Envelope>")) {
		t.Errorf("answer %+v, %s, %v", first.Response, body, err)
	}
	for _, broken := range []string{"", "GET / HTTP/1.1\r\n", "rubbish\r\n\r\n"} {
		if _, err := Read(map[string][]byte{"001-in-request.http": []byte(broken)}); err == nil {
			t.Errorf("%q was read", broken)
		}
	}
}

func TestLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Recorder{}
		if _, ok := r.State(); ok {
			t.Error("it's recording without being told to")
		}
		if err := r.Bundle(io.Discard, Private{}); !errors.Is(err, ErrNone) {
			t.Errorf("error %v", err)
		}
		size := 10
		ask := func() State {
			q := httptest.NewRequest("POST", "/x", strings.NewReader("<a>"+strings.Repeat("x", size)+"</a>"))
			q.RemoteAddr = "[::ffff:192.168.7.23]:1"
			r.Handler(http.HandlerFunc(func(_ http.ResponseWriter, q *http.Request) { _, _ = io.Copy(io.Discard, q.Body) })).ServeHTTP(httptest.NewRecorder(), q)
			s, _ := r.State()
			return s
		}
		r.Start("tv", tv)
		if s := ask(); s.Exchanges != 1 || s.Stopped {
			t.Errorf("state %+v", s)
		}
		time.Sleep(MaxTime)
		if s := ask(); s.Exchanges != 1 || !s.Stopped || s.Full {
			t.Errorf("after the time: %+v", s)
		}
		r.Start("tv", tv)
		for range MaxExchanges + 5 {
			ask()
		}
		if s := ask(); s.Exchanges != MaxExchanges || !s.Stopped || !s.Full {
			t.Errorf("after many: %+v", s)
		}
		r.Start("tv", tv)
		size = maxBody - 100
		for range MaxSize/maxBody + 5 {
			ask()
		}
		if s := ask(); s.Size > MaxSize || !s.Full {
			t.Errorf("after large ones: %+v", s)
		}
		r.Start("tv", tv)
		size = maxBody * 2
		if s := ask(); s.Size > MaxSize/2 || s.Stopped {
			t.Errorf("after one that's too large: %+v", s)
		}
		r.Stop()
		if s := ask(); s.Exchanges != 1 || !s.Stopped {
			t.Errorf("after stopping: %+v", s)
		}
		r.Discard()
		if _, ok := r.State(); ok {
			t.Error("it's still there")
		}
	})
}

// A device can fill a recording with what looks like serial numbers. Ten times as
// many may take about ten times as long, but not a hundred times.
func TestManySerialNumbers(t *testing.T) {
	redact := func(n int) time.Duration {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "%08dab ", i)
		}
		start := time.Now()
		out, _ := newRedactor().xml("<modelName>"+b.String()+"</modelName>", 0)
		if strings.Contains(out, "00000042ab") {
			t.Fatalf("they're still there: %.100s", out)
		}
		return time.Since(start)
	}
	var few, many time.Duration
	for range 4 { // as something else may keep the computer busy
		few, many = redact(4000), redact(40_000)
		if many < 35*few {
			return
		}
	}
	t.Errorf("4000 took %s, and ten times as many %s", few, many)
}

// Whatever a device puts in a place that isn't known mustn't come through.
func FuzzRedact(f *testing.F) {
	f.Add("Ann's <film>", "x")
	f.Add("]]>", `" b="`)
	f.Add("&amp;", "'")
	f.Fuzz(func(t *testing.T, value, more string) {
		const mark = "Zebra Crossing"
		doc := "<a><unknown one=\"" + quote(more+mark) + "\">" + quote(value+mark) + "</unknown><dc:title>" + quote(mark+value) + "</dc:title>" + value + "</a>"
		red := newRedactor()
		out, _ := red.xml(doc, 0)
		if strings.Contains(out, mark) && !strings.Contains(value+more, mark) {
			t.Errorf("%q became %q", doc, out)
		}
	})
}
