package diagnostics

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
)

const (
	leftOut = "X-Omgmedia-Left-Out"
	about   = "about.txt"
)

// headers says what's in a header. The names of others are kept, but not what
// they say.
var headers = rules(map[rule]string{
	plainly: `Accept Accept-Encoding Accept-Ranges Cache-Control Connection Content-Encoding Content-Type EXT Icy-MetaData Keep-Alive Man MX NT NTS Pragma
		Range Content-Range Content-Length Server SID SOAPAction Timeout Transfer-Encoding User-Agent X-User-Agent Vary Allow
		contentFeatures.dlna.org getcontentFeatures.dlna.org transferMode.dlna.org TimeSeekRange.dlna.org availableSeekRange.dlna.org
		realTimeInfo.dlna.org playSpeed.dlna.org X-AV-Client-Info getCaptionInfo.sec getMediaInfo.sec MediaInfo.sec X-Content-Type-Options
		Cross-Origin-Resource-Policy Seq Retry-After ` + leftOut,
	address:   `CaptionInfo.sec Location Content-Location`,
	addresses: `Callback`,
})

func (r *redactor) header(h http.Header) http.Header {
	out := http.Header{}
	for _, name := range slices.Sorted(maps.Keys(h)) {
		values := h[name]
		how := headers[strings.ToLower(name)]
		if how == unknown {
			if name = r.tidy(name); strings.ContainsAny(name, " :\r\n") {
				continue
			}
		}
		for _, v := range values {
			out[name] = append(out[name], oneLine(r.apply(how, v, 0)))
		}
	}
	return out
}

func oneLine(s string) string { return strings.NewReplacer("\r", " ", "\n", " ").Replace(s) }

// learn looks for what's private in everything, before any of it is replaced:
// what's named in one place can turn up in others.
func (r *redactor) learn(text string, depth int) {
	d := xml.NewDecoder(strings.NewReader(text))
	d.Strict = false
	d.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	at := ""
	one := func(how rule, value string) {
		switch how {
		case aTitle:
			r.remember(title, value)
		case aName:
			r.remember(name, value)
		case aSerial:
			r.remember(serial, value)
		case anID:
			if !uuidLike.MatchString(value) {
				r.remember(serial, strings.TrimPrefix(value, "uuid:"))
			}
		case nested:
			if depth < maxNested {
				r.learn(value, depth+1)
			}
		}
	}
	for {
		t, err := d.RawToken()
		if err != nil {
			return
		}
		switch t := t.(type) {
		case xml.StartElement:
			at = strings.ToLower(t.Name.Local)
			for _, a := range t.Attr {
				if attributes[strings.ToLower(a.Name.Local)] == anyKind {
					one(elements[at], a.Value)
				}
			}
		case xml.CharData:
			one(elements[at], string(t))
		case xml.EndElement:
			at = ""
		}
	}
}

// Private is what the server knows not to give away.
type Private struct {
	Names  []string // of people, devices, libraries and the server
	Titles []string
}

// Bundle writes a ZIP file with what has been recorded, without what's private.
func (r *Recorder) Bundle(w io.Writer, p Private) error {
	state, all, err := r.snapshot()
	if err != nil {
		return err
	}
	red := newRedactor()
	for _, n := range p.Names {
		red.remember(name, n)
	}
	for _, t := range p.Titles {
		red.remember(title, t)
	}
	for _, x := range all {
		red.learn(string(x.body.kept), 0)
		red.learn(string(x.answerBody.kept), 0)
	}
	z := zip.NewWriter(w)
	add := func(name string, data []byte) error {
		f, err := z.Create(name) // which has no date
		if err == nil {
			_, err = f.Write(data)
		}
		return err
	}
	var list strings.Builder
	for i, x := range all {
		way, who := "in", "the device asks"
		if x.ours {
			way, who = "out", "we ask"
		}
		request, path := red.request(x)
		answer := "no answer"
		base := fmt.Sprintf("%03d-%s-", i+1, way)
		if err := add(base+"request.http", request); err != nil {
			return err
		}
		if x.status != 0 {
			answer = fmt.Sprint(x.status)
			if err := add(base+"response.http", red.response(x)); err != nil {
				return err
			}
		}
		fmt.Fprintf(&list, "%03d %7.1f s  %-15s %s %s: %s\n", i+1, x.after.Seconds(), who, x.method, path, answer)
	}
	why := "someone stopped it"
	switch {
	case state.Full:
		why = "it was full, so the end is missing"
	case !state.Stopped:
		why = "it hadn't ended yet"
	case state.Ends.Sub(state.Started) >= MaxTime:
		why = fmt.Sprintf("it had gone on for %d minutes", int(MaxTime.Minutes()))
	}
	if err := add(about, fmt.Appendf(nil, `What a device and OMGMedia said to each other.

Look through this before you share it. A program has replaced what looked
private: titles, names, addresses, serial numbers and secrets. It can't know
everything that's private to you, such as a name in a place where names don't
belong. These are still here: the maker and the model of the device, how your
folders are arranged, and how large and how long your files are.

Each request and each answer is in a file of its own, "in" if the device asked
and "out" if we did. The same thing has the same replacement in all of them.
Headers are in alphabetical order, and %s says what was left out.

It ended because %s.

%s`, leftOut, why, list.String())); err != nil {
		return err
	}
	return z.Close()
}

func (r *redactor) request(x exchange) (_ []byte, path string) {
	path = r.url(x.path)
	if x.path == "*" {
		path = "*"
	}
	h := r.header(x.header)
	host := r.url("//" + x.host)
	h["Host"] = []string{strings.TrimPrefix(host, "//")}
	proto := "HTTP/1.1"
	if x.proto == "HTTP/1.0" {
		proto = x.proto
	}
	return r.message(token(x.method)+" "+path+" "+proto, h, x.body), path
}

// token leaves out what can't be part of a method.
func token(s string) string {
	return strings.Map(func(c rune) rune {
		if c >= 'A' && c <= 'Z' || c == '-' {
			return c
		}
		return -1
	}, s[:min(len(s), 20)])
}

func (r *redactor) response(x exchange) []byte {
	return r.message(fmt.Sprintf("HTTP/1.1 %03d %s", x.status, http.StatusText(x.status)), r.header(x.answer), x.answerBody)
}

func (r *redactor) message(first string, h http.Header, b *body) []byte {
	var content, note string
	if len(b.kept) > 0 {
		var whole bool
		if content, whole = r.xml(string(b.kept), 0); !whole {
			note = "the rest, as it isn't proper XML"
		}
	}
	switch {
	case b.cut:
		note = "the rest, as there was too much"
	case b.size > 0 && len(b.kept) == 0:
		note = fmt.Sprintf("%d bytes", b.size)
	}
	if note != "" {
		h[leftOut] = []string{note}
	}
	// Its length has changed, and it's all in one piece now.
	delete(h, "Transfer-Encoding")
	if len(b.kept) > 0 {
		h["Content-Length"] = []string{fmt.Sprint(len(content))}
	}
	var out bytes.Buffer
	out.WriteString(first + "\r\n")
	for _, name := range slices.Sorted(maps.Keys(h)) {
		for _, v := range h[name] {
			fmt.Fprintf(&out, "%s: %s\r\n", name, v)
		}
	}
	out.WriteString("\r\n" + content)
	return out.Bytes()
}

// Exchange is a request from a bundle, and its answer.
type Exchange struct {
	Name     string // such as 001-in
	FromUs   bool
	Request  *http.Request
	Response *http.Response // nil if there was no answer
}

// Read reads the files of a bundle, such as one that's unpacked as test data.
func Read(files map[string][]byte) ([]Exchange, error) {
	var all []Exchange
	for _, file := range slices.Sorted(maps.Keys(files)) {
		base, ok := strings.CutSuffix(file, "-request.http")
		if !ok {
			continue
		}
		x := Exchange{Name: base, FromUs: strings.HasSuffix(base, "-out")}
		head, body, err := parts(files[file])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if x.Request, err = http.ReadRequest(head); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		x.Request.Body, x.Request.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		if data, ok := files[base+"-response.http"]; ok {
			head, body, err := parts(data)
			if err != nil {
				return nil, fmt.Errorf("%s-response.http: %w", base, err)
			}
			if x.Response, err = http.ReadResponse(head, x.Request); err != nil {
				return nil, fmt.Errorf("%s-response.http: %w", base, err)
			}
			x.Response.Body = io.NopCloser(bytes.NewReader(body))
		}
		all = append(all, x)
	}
	return all, nil
}

// parts separates the start of a message from its body, whose length may not
// be what the headers say.
func parts(data []byte) (head *bufio.Reader, body []byte, err error) {
	start, body, ok := bytes.Cut(data, []byte("\r\n\r\n"))
	if !ok {
		return nil, nil, io.ErrUnexpectedEOF
	}
	return bufio.NewReader(bytes.NewReader(append(slices.Clone(start), "\r\n\r\n"...))), body, nil
}
