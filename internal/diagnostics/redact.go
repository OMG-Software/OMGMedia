package diagnostics

import (
	"cmp"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The rule is that whatever isn't known to be harmless is replaced: a header,
// an element or an attribute has to be on a list for its text to be kept. What
// is kept is searched for addresses and the like all the same.
//
// The same thing gets the same replacement everywhere, so that it can still be
// seen, for instance, that a device plays the film that it was sent.

// kind is a kind of private thing.
type kind string

const (
	title     kind = "Title"
	name      kind = "Name"
	text      kind = "Text"
	serial    kind = "Serial"
	secret    kind = "Secret"
	host      kind = "host"
	id        kind = "uuid"
	mac       kind = "mac"
	ipv4      kind = "ipv4"
	ipv6      kind = "ipv6"
	email     kind = "person"
	parameter kind = "value"
)

type redactor struct {
	given  map[kind]map[string]string
	known  map[string]kind // things to look for anywhere, in lower case
	search *regexp.Regexp  // finds them; nil if it has to be made
}

func newRedactor() *redactor {
	return &redactor{given: map[kind]map[string]string{}, known: map[string]kind{}}
}

// generic words can be the name of a library or a film, but give nothing away.
// Without them, what's left would say less about the device.
var generic = strings.Fields(`action audio album artist avi browse camera container control device devices dlna event false film films folder general get
	genre home http image images item items library local media mkv movie movies mp3 mp4 mpeg music null object open other photo photos picture
	pictures play player playlist playlists post result root search server service services shared show shows soap stop storage subscribe test text
	track true upnp url urn video videos xml yes admin user guest none unknown`)

const maxKnown = 20_000

// remember looks out for something everywhere, whatever it's in.
func (r *redactor) remember(k kind, s string) {
	s = same(s)
	if utf8.RuneCountInString(s) < 3 || len(s) > 500 || slices.Contains(generic, s) || len(r.known) >= maxKnown {
		return
	}
	if len(s) < 5 && strings.Trim(s, "0123456789") == "" {
		return // it could be any number
	}
	if _, ok := r.known[s]; !ok {
		r.known[s], r.search = k, nil
	}
}

// same returns what texts have in common that say the same, such as a title and
// the name of its file.
func same(s string) string { return strings.TrimSpace(gaps.ReplaceAllString(strings.ToLower(s), " ")) }

func (r *redactor) replace(k kind, original string) string {
	key := same(original)
	if k == secret || k == parameter { // whose case can make a difference
		key = original
	}
	if key == "" {
		return original
	}
	if r.given[k] == nil {
		r.given[k] = map[string]string{}
	}
	if s, ok := r.given[k][key]; ok {
		return s
	}
	n := len(r.given[k]) + 1
	var s string
	switch k {
	case id:
		s = fmt.Sprintf("00000000-0000-4000-8000-%012d", n)
	case mac:
		s = fmt.Sprintf("02:00:00:00:%02x:%02x", n>>8&0xff, n&0xff)
	case ipv4: // from the addresses that are for examples
		s = fmt.Sprintf("192.0.2.%d", n)
		if n > 254 {
			s = fmt.Sprintf("198.51.100.%d", (n-1)%254+1)
		}
	case ipv6:
		s = fmt.Sprintf("2001:db8::%x", n)
	case email:
		s = fmt.Sprintf("person-%d@example.com", n)
	case host:
		s = fmt.Sprintf("host-%d.example", n)
	default:
		s = fmt.Sprintf("%s-%d", k, n)
	}
	r.given[k][key] = s
	return s
}

var (
	gaps      = regexp.MustCompile(`[\s_.+-]+`)
	uuidLike  = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{8,12}`)
	macLike   = regexp.MustCompile(`(?i)\b[0-9a-f]{2}([:-])[0-9a-f]{2}(?:[:-][0-9a-f]{2}){4}\b`)
	ipv4Like  = regexp.MustCompile(`\b\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}\b`)
	ipv6Like  = regexp.MustCompile(`(?i)[0-9a-f]{0,4}(?::[0-9a-f]{0,4}){2,7}(?:%[0-9a-z]+)?`)
	emailLike = regexp.MustCompile(`(?i)[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}`)
	urlLike   = regexp.MustCompile(`(?i)\bhttps?://[^\s<>"']+`)
	pathLike  = regexp.MustCompile(`(?i)(?:/(?:home|users|media|mnt|run|srv|volumes?\d*|share|var|data)/|\b[a-z]:\\)[^"<>|;,]*`)
	// longLike finds what may be a serial number or a secret.
	longLike = regexp.MustCompile(`[A-Za-z0-9_-]{8,}`)
	// samsungName finds what follows the marks of Samsung's devices, where the
	// owner's name for the device goes.
	samsungName = regexp.MustCompile(`(SEC_HHP_(?:\[[A-Z]{2,4}\]|(?:TV|BD|HT|PC)-)?)([^/]*)`)
	// harmless looks like a serial number, but isn't one.
	harmless = regexp.MustCompile(`(?i)DLNA\.ORG_(?:FLAGS=[0-9a-f]+|PN=[A-Z0-9_]{1,64})`)
)

// tidy replaces what looks private in a text that's otherwise fine.
func (r *redactor) tidy(s string) string {
	if s == "" {
		return s
	}
	// The addresses go first, as they have most of the others in them.
	return outside(urlLike, s, r.url, func(s string) string {
		s = samsungName.ReplaceAllStringFunc(s, func(m string) string {
			parts := samsungName.FindStringSubmatch(m)
			if strings.TrimSpace(parts[2]) == "" || strings.HasPrefix(parts[2], string(name)+"-") {
				return m
			}
			return parts[1] + r.whole(name, parts[2])
		})
		s = r.names(s)
		s = emailLike.ReplaceAllStringFunc(s, func(m string) string { return r.replace(email, m) })
		s = uuidLike.ReplaceAllStringFunc(s, func(m string) string { return r.replace(id, m) })
		s = macLike.ReplaceAllStringFunc(s, r.mac)
		s = ipv4Like.ReplaceAllStringFunc(s, r.ip)
		s = ipv6Like.ReplaceAllStringFunc(s, r.ip)
		s = pathLike.ReplaceAllStringFunc(s, func(m string) string { return r.replace(text, m) })
		return outside(harmless, s, func(s string) string { return s }, func(s string) string {
			return longLike.ReplaceAllStringFunc(s, func(m string) string {
				if random(m) && !r.ours(m) {
					return r.replace(serial, m)
				}
				return m
			})
		})
	})
}

// outside applies one function to what an expression finds, and another to the
// rest.
func outside(e *regexp.Regexp, s string, in, out func(string) string) string {
	var b strings.Builder
	last := 0
	for _, at := range e.FindAllStringIndex(s, -1) {
		b.WriteString(out(s[last:at[0]]))
		b.WriteString(in(s[at[0]:at[1]]))
		last = at[1]
	}
	b.WriteString(out(s[last:]))
	return b.String()
}

// ours reports whether something is a replacement.
func (r *redactor) ours(s string) bool {
	for _, given := range r.given {
		for _, g := range given {
			if g == s {
				return true
			}
		}
	}
	return false
}

func (r *redactor) mac(m string) string {
	return r.replace(mac, strings.NewReplacer(":", "", "-", "").Replace(m))
}

func (r *redactor) ip(m string) string {
	a, err := netip.ParseAddr(m)
	if err != nil {
		return m
	}
	a = a.WithZone("")
	switch {
	case a.Is4() && (a.IsUnspecified() || a.IsLoopback() || a.IsMulticast()), a.Is6() && a.IsUnspecified():
		return m
	case a.Is4():
		if slices.ContainsFunc(slices.Collect(mapValues(r.given[ipv4])), func(s string) bool { return s == m }) {
			return m
		}
		return r.replace(ipv4, m)
	case strings.HasPrefix(m, "2001:db8::"):
		return m
	}
	return r.replace(ipv6, a.String())
}

func mapValues(m map[string]string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for _, v := range m {
			if !yield(v) {
				return
			}
		}
	}
}

// random reports whether a word looks made up by a program, such as a serial
// number, a token, or a MAC address without its colons.
func random(s string) bool {
	digits, letters, hex := 0, 0, 0
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9':
			digits++
			hex++
		case unicode.IsLetter(c):
			letters++
			if strings.ContainsRune("abcdefABCDEF", c) {
				hex++
			}
		}
	}
	// Shorter ones are often the models of TVs.
	return (digits >= 3 && letters > 0 && len(s) >= 16) ||
		(hex == len(s) && digits > 0 && (letters > 0 || len(s) == 12))
}

// names replaces what's known to be private.
func (r *redactor) names(s string) string {
	if len(r.known) == 0 || s == "" {
		return s
	}
	if r.search == nil {
		all := make([]string, 0, len(r.known))
		for k := range r.known {
			all = append(all, k)
		}
		// The longest first, or a part of one would be found in its place.
		slices.SortFunc(all, func(a, b string) int { return cmp.Or(len(b)-len(a), strings.Compare(a, b)) })
		for i, k := range all {
			all[i] = strings.ReplaceAll(regexp.QuoteMeta(k), " ", gaps.String())
		}
		r.search = regexp.MustCompile("(?i)" + strings.Join(all, "|"))
	}
	var b strings.Builder
	last := 0
	for at := 0; at < len(s); {
		found := r.search.FindStringIndex(s[at:])
		if found == nil {
			break
		}
		from, to := at+found[0], at+found[1]
		if !apart(s, from, to) {
			_, size := utf8.DecodeRuneInString(s[from:])
			at = from + size
			continue
		}
		b.WriteString(s[last:from])
		b.WriteString(r.found(s[from:to]))
		last, at = to, to
	}
	return b.String() + s[last:]
}

func (r *redactor) found(s string) string {
	k, ok := r.known[same(s)]
	if !ok {
		k = text // it's the same but for its case, as in ß and SS
	}
	return r.replace(k, s)
}

// apart reports whether a part of a text is a word of its own.
func apart(s string, from, to int) bool {
	word := func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) }
	before, _ := utf8.DecodeLastRuneInString(s[:from])
	first, _ := utf8.DecodeRuneInString(s[from:])
	last, _ := utf8.DecodeLastRuneInString(s[:to])
	after, _ := utf8.DecodeRuneInString(s[to:])
	return (from == 0 || !word(before) || !word(first)) && (to == len(s) || !word(last) || !word(after))
}

// secretAfter are the parts of our own paths that a secret follows.
var secretAfter = []string{"cast", "notify"}

// namespaces are addresses that only name something.
var namespaces = []string{"http://schemas.xmlsoap.org/", "http://purl.org/", "http://www.w3.org/", "http://www.sec.co.kr", "http://www.pv.com/"}

var (
	// homes finds the paths of files on someone's computer.
	homes     = regexp.MustCompile(`(?i)^(.*?)/((?:home|users|mnt|volumes?\d*|shares?)/.*)$`)
	files     = regexp.MustCompile(`(?i)^(.*)\.(mp4|m4v|mkv|avi|mov|ts|m2ts|mpe?g|wmv|flv|webm|mp3|flac|m4a|aac|ogg|opus|wav|wma|jpe?g|png|gif|bmp|webp|srt|vtt|ass|smi)$`)
	plainName = regexp.MustCompile(`(?i)^(?:[a-z]{0,3}\d{0,12}|media|converted|prepared|subtitles|icon.{0,12}|logo.{0,12})$`)
)

// url replaces what's private in an address, or only a path.
func (r *redactor) url(s string) string {
	s = strings.TrimSpace(s)
	for _, known := range namespaces {
		if strings.HasPrefix(s, known) && len(s) < 100 && !strings.ContainsAny(s, "?#%") {
			return s
		}
	}
	u, err := url.Parse(s)
	if err != nil {
		return r.replace(text, s)
	}
	if u.Host != "" {
		address, port := u.Hostname(), u.Port()
		if _, err := netip.ParseAddr(address); err == nil {
			address = r.ip(address)
		} else if !strings.HasSuffix(address, ".example") {
			address = r.replace(host, address)
		}
		if u.Host = address; port != "" {
			u.Host = net.JoinHostPort(address, port)
		} else if strings.Contains(address, ":") {
			u.Host = "[" + address + "]"
		}
	}
	if u.User != nil {
		u.User = url.User(r.replace(secret, u.User.String()))
	}
	if u.Opaque != "" {
		u.Opaque = r.tidy(u.Opaque)
	}
	whole := u.EscapedPath()
	if m := homes.FindStringSubmatch(whole); m != nil {
		whole = m[1] + "/" + r.replace(text, m[2])
	}
	parts := strings.Split(whole, "/")
	for i, part := range parts {
		plain, err := url.PathUnescape(part)
		if err != nil {
			plain = part
		}
		if i > 0 && slices.Contains(secretAfter, parts[i-1]) && part != "" {
			parts[i] = r.replace(secret, plain)
			continue
		}
		if m := files.FindStringSubmatch(plain); m != nil && !plainName.MatchString(m[1]) {
			parts[i] = r.whole(title, m[1]) + "." + m[2]
			continue
		}
		// What's in a path is as good as text that anyone could have written.
		if clean := r.tidy(strings.ReplaceAll(plain, "/", " ")); clean != plain || strings.ContainsAny(clean, " \\") || len(clean) > 60 {
			if clean == plain {
				clean = r.replace(text, plain)
			}
			parts[i] = url.PathEscape(clean)
		}
	}
	path := strings.Join(parts, "/")
	if u.RawPath, u.Path = "", path; strings.Contains(path, "%") {
		if plain, err := url.PathUnescape(path); err == nil {
			u.Path, u.RawPath = plain, path
		}
	}
	if u.RawQuery != "" {
		var out []string
		for pair := range strings.SplitSeq(u.RawQuery, "&") {
			key, value, ok := strings.Cut(pair, "=")
			if !ok || random(key) {
				out = append(out, r.replace(parameter, pair))
				continue
			}
			if strings.Trim(value, "0123456789") != "" || len(value) > 4 {
				value = r.replace(parameter, value)
			}
			out = append(out, r.tidy(key)+"="+value)
		}
		u.RawQuery = strings.Join(out, "&")
	}
	if u.Fragment != "" {
		u.Fragment, u.RawFragment = r.replace(parameter, u.Fragment), ""
	}
	return u.String()
}

// How to treat the text of something.
type rule int

const (
	unknown   rule = iota // it goes
	plainly               // it stays, but for what looks private
	number                // it stays if it's made up of numbers
	address               // it's a URL, or the path of one
	addresses             // it's some, in angle brackets
	nested                // it's more XML, or a number
	question              // it stays, but for what's in quotation marks
	date                  // only its form stays
	aTitle
	aName
	aSerial
	anID
	anyKind // depends on what's around it
)

func rules(all map[rule]string) map[string]rule {
	out := map[string]rule{}
	for rule, names := range all {
		for n := range strings.FieldsSeq(strings.ToLower(names)) {
			out[n] = rule
		}
	}
	return out
}

// elements says what's in an element, by its name without a prefix.
var elements = rules(map[rule]string{
	plainly: `deviceType modelName modelNumber manufacturer serviceType serviceId X_DLNADOC X_DLNACAP ProductCap X_ProductCap mimetype
		name direction relatedStateVariable dataType allowedValue defaultValue
		BrowseFlag Filter SortCriteria SortCaps SearchCaps ObjectID ContainerID ParentID Id
		Speed Unit Channel CurrentTransportState CurrentTransportStatus CurrentSpeed TransportState TransportStatus TransportPlaySpeed
		CurrentTransportActions Actions PlayMedium RecordMedium WriteStatus RecordMediumWriteStatus RecQualityMode CurrentPlayMode PlayMode
		CurrentRecordQualityMode PossiblePlaybackStorageMedia PossibleRecordStorageMedia PossibleRecordQualityModes
		Source Sink ProtocolInfo SourceProtocolInfo SinkProtocolInfo RemoteProtocolInfo PeerConnectionManager Direction Status CurrentConnectionIDs ConnectionIDs
		faultcode faultstring errorCode errorDescription class storageMedium CategoryType PresetName CurrentPresetNameList PresetNameList
		contentType Feature`,
	number: `major minor width height depth minimum maximum step StartingIndex RequestedCount NumberReturned TotalMatches UpdateID SystemUpdateID
		ContainerUpdateIDs InstanceID DesiredVolume CurrentVolume Volume VolumeDB DesiredMute CurrentMute Mute NrTracks MediaDuration Track
		NumberOfTracks CurrentTrack TrackDuration CurrentTrackDuration CurrentMediaDuration RelTime AbsTime RelCount AbsCount RelativeTimePosition
		AbsoluteTimePosition RelativeCounterPosition AbsoluteCounterPosition Target PosSecond RcsID AVTransportID PeerConnectionID ConnectionID
		originalTrackNumber storageUsed storageFree storageTotal ValidationSucceededUpdateID ValidationRevokedUpdateID AuthorizationGrantedUpdateID
		AuthorizationDeniedUpdateID Brightness Contrast Sharpness Loudness configId A_ARG_TYPE_InstanceID`,
	address: `SCPDURL controlURL eventSubURL presentationURL URLBase url CurrentURI NextURI AVTransportURI NextAVTransportURI TrackURI CurrentTrackURI
		res albumArtURI icon CaptionInfo CaptionInfoEx modelURL manufacturerURL URI`,
	nested:   `Result CurrentURIMetaData NextURIMetaData AVTransportURIMetaData NextAVTransportURIMetaData TrackMetaData CurrentTrackMetaData LastChange FeatureList`,
	question: `SearchCriteria`,
	date:     `date`,
	aTitle:   `title album description longDescription modelDescription`,
	aName:    `friendlyName artist creator author actor director producer composer publisher genre playlist`,
	aSerial:  `serialNumber UPC DeviceID RegistrationReqMsg RegistrationRespMsg`,
	anID:     `UDN`,
})

// attributes says the same about attributes. Those of LastChange have the
// value of what their element is named after.
var attributes = rules(map[rule]string{
	plainly: `protocolInfo resolution id parentID refID profileID type subtitleFileType encodingStyle role channel name version`,
	number:  `restricted searchable childCount size duration bitrate nrAudioChannels sampleFrequency bitsPerSample colorDepth configId`,
	address: `subtitleFileUri importUri`,
	anyKind: `val`,
})

var (
	numeric  = regexp.MustCompile(`(?i)^(?:[-+]?[\d.,:/ ]*|true|false|yes|no|NOT_IMPLEMENTED|(?:REL|ABS)_(?:TIME|COUNT)|TRACK_NR)$`)
	quoted   = regexp.MustCompile(`"(?:[^"\\]|\\.)*"?`)
	brackets = regexp.MustCompile(`<[^<>]*>`)
	digit    = regexp.MustCompile(`\d`)
)

const maxNested = 4

// apply deals with a text by a rule.
func (r *redactor) apply(how rule, s string, depth int) string {
	if strings.TrimSpace(s) == "" {
		return s
	}
	if numeric.MatchString(s) && how != aSerial && how != date && how != aTitle && how != aName && how != unknown {
		if ipv4Like.MatchString(s) {
			return r.tidy(s)
		}
		return s
	}
	switch how {
	case plainly:
		return r.tidy(s)
	case address:
		return r.url(s)
	case addresses:
		return brackets.ReplaceAllStringFunc(r.outsideBrackets(s), func(m string) string { return "<" + r.url(m[1:len(m)-1]) + ">" })
	case nested:
		if !strings.HasPrefix(strings.TrimSpace(s), "<") || depth >= maxNested {
			return r.replace(text, s)
		}
		out, _ := r.xml(s, depth+1)
		return out
	case question:
		return quoted.ReplaceAllStringFunc(s, func(m string) string {
			inner := strings.Trim(m, `"`)
			if strings.HasPrefix(inner, "object.") || slices.Contains(generic, strings.ToLower(inner)) || inner == "" {
				return m
			}
			return `"` + r.replace(title, inner) + `"`
		})
	case date:
		return digit.ReplaceAllString(r.tidy(onlyDate(s)), "1")
	case aTitle:
		return r.whole(title, s)
	case aName:
		return r.whole(name, s)
	case aSerial:
		return r.whole(serial, s)
	case anID:
		if uuidLike.MatchString(s) {
			return r.tidy(s)
		}
		prefix := ""
		if strings.HasPrefix(s, "uuid:") {
			prefix, s = "uuid:", s[5:]
		}
		return prefix + r.replace(serial, s)
	}
	return r.replace(text, s)
}

// whole replaces all of a text. If it's the same as something that's looked
// for everywhere, it has to get the same replacement.
func (r *redactor) whole(k kind, s string) string {
	if found, ok := r.known[same(s)]; ok {
		k = found
	}
	return r.replace(k, s)
}

// onlyDate leaves out what doesn't belong in a date.
func onlyDate(s string) string {
	return strings.Map(func(c rune) rune {
		if strings.ContainsRune("0123456789-:.TZ+", c) {
			return c
		}
		return -1
	}, s)
}

func (r *redactor) outsideBrackets(s string) string {
	return outside(brackets, s, func(s string) string { return s }, func(s string) string {
		if strings.TrimSpace(s) == "" {
			return s
		}
		return r.replace(text, s)
	})
}

var attribute = regexp.MustCompile(`([^\s=<>"'/]+)(\s*=\s*)("[^"]*"|'[^']*')`)

// xml redacts a document, but keeps how it was written, as that's often what a
// device trips over. It stops at the first thing that's wrong with it. whole is
// set if there was none.
func (r *redactor) xml(s string, depth int) (out string, whole bool) {
	d := xml.NewDecoder(strings.NewReader(s))
	d.Strict = false
	d.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	var b strings.Builder
	var open []string
	for {
		start := d.InputOffset()
		t, err := d.RawToken()
		if err != nil {
			return b.String(), err == io.EOF && len(open) == 0
		}
		raw := s[start:d.InputOffset()]
		switch t := t.(type) {
		case xml.StartElement:
			if raw == "" {
				continue
			}
			b.WriteString(r.tag(raw, t, depth))
			open = append(open, strings.ToLower(t.Name.Local))
		case xml.EndElement:
			b.WriteString(raw) // which is empty after <this/>
			if len(open) == 0 || open[len(open)-1] != strings.ToLower(t.Name.Local) {
				return b.String(), false
			}
			open = open[:len(open)-1]
		case xml.CharData:
			value := string(t)
			if strings.TrimSpace(value) == "" {
				b.WriteString(raw)
				continue
			}
			how := unknown
			if len(open) > 0 {
				how = elements[open[len(open)-1]]
			}
			b.WriteString(escape(r.apply(how, value, depth), raw))
		case xml.ProcInst:
			if t.Target == "xml" {
				b.WriteString(raw)
			}
		}
		// Comments and the like are left out.
	}
}

// tag redacts the attributes of an element.
func (r *redactor) tag(raw string, t xml.StartElement, depth int) string {
	values := map[string]string{}
	for _, a := range t.Attr {
		full := a.Name.Local
		if a.Name.Space != "" {
			full = a.Name.Space + ":" + a.Name.Local
		}
		values[full] = a.Value
	}
	left := outside(attribute, raw, func(m string) string {
		parts := attribute.FindStringSubmatch(m)
		full := parts[1]
		value, ok := values[full]
		if !ok {
			return ""
		}
		how, local := unknown, strings.ToLower(full[strings.LastIndex(full, ":")+1:])
		switch {
		case full == "xmlns" || strings.HasPrefix(full, "xmlns:"):
			how = plainly
			if strings.HasPrefix(value, "http") {
				how = address
			}
		case attributes[local] == anyKind:
			how = elements[strings.ToLower(t.Name.Local)]
		default:
			how = attributes[local]
		}
		quote := parts[3][:1]
		return full + parts[2] + quote + escape(r.apply(how, value, depth), quote) + quote
	}, func(s string) string { return s })
	// What isn't written the proper way can't be told apart.
	if rest := attribute.ReplaceAllString(left, ""); strings.ContainsAny(rest, `="'`) || len(strings.Fields(strings.Trim(rest, "</>"))) > 1 {
		end := ">"
		if strings.HasSuffix(raw, "/>") {
			end = "/>"
		}
		return "<" + strings.Fields(strings.Trim(raw, "</>"))[0] + end
	}
	return left
}

// escape writes a text the way that it was written.
func escape(s, like string) string {
	pairs := []string{"&", "&amp;", "<", "&lt;", ">", "&gt;"}
	switch {
	case strings.Contains(like, "&quot;"), like == `"`:
		pairs = append(pairs, `"`, "&quot;")
	case strings.Contains(like, "&#34;"):
		pairs = append(pairs, `"`, "&#34;")
	}
	switch {
	case strings.Contains(like, "&apos;"), like == `'`:
		pairs = append(pairs, "'", "&apos;")
	case strings.Contains(like, "&#39;"):
		pairs = append(pairs, "'", "&#39;")
	}
	return strings.NewReplacer(pairs...).Replace(s)
}
