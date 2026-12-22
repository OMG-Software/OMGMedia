package subtitle

import (
	"cmp"
	"errors"
	"html"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxFile is the most that's read of a file with subtitles. Real ones are
	// far below it, apart from those with fonts inside.
	MaxFile = 16 << 20

	maxCues   = 50_000
	maxText   = 2000     // characters in one
	maxMarkup = 64 << 10 // bytes in one, with everything that isn't shown
	maxSpans  = 200      // in one, as each takes far more memory than its text
	maxStyles = 5000
	maxFields = 100
	// These are for all cues of a file together. The longest novels have three
	// million characters, and the longest films a tenth of that.
	allText  = 4 << 20 // bytes
	allSpans = 400_000
	maxTime  = 100 * time.Hour
)

// ErrNothing means that there are no subtitles in what should have some.
var ErrNothing = errors.New("there are no subtitles in it")

// Cue is something to show for a while.
type Cue struct {
	Start, End time.Duration
	Top        bool // at the top of the picture, as when something is written below
	Text       []Span
}

// Span is part of a cue's text, in one style. Lines are divided by \n. The text
// is just that: whatever it looks like, it's not markup.
type Span struct {
	Text  string
	Style Style
}

// Style is any of these together.
type Style uint8

const (
	Bold Style = 1 << iota
	Italic
	Underline
)

// Parse reads the subtitles in a file, whatever kind of file it is. frameRate
// is that of the film, or 0 if it isn't known; few files need it. Parts that
// make no sense are left out.
func Parse(text string, frameRate float64) ([]Cue, error) {
	start := strings.TrimSpace(text[:min(len(text), 4096)])
	var found cueList
	switch {
	case strings.HasPrefix(start, "WEBVTT"):
		found = parseTimed(text, true)
	case isASS(text):
		found = parseASS(text)
	case microDVD.MatchString(start):
		found = parseMicroDVD(text, frameRate)
	default:
		found = parseTimed(text, false)
	}
	cues := found.cues
	slices.SortStableFunc(cues, func(a, b Cue) int { return cmp.Compare(a.Start, b.Start) })
	if len(cues) == 0 {
		return nil, ErrNothing
	}
	return cues, nil
}

// cueList is what has been found in a file so far.
type cueList struct {
	cues        []Cue
	text, spans int // in all of them
}

func (l *cueList) full() bool {
	return len(l.cues) >= maxCues || l.text >= allText || l.spans >= allSpans
}

// add keeps a cue if there's anything in it, and reports whether it did.
func (l *cueList) add(c Cue) bool {
	c.Text = tidy(c.Text)
	if len(c.Text) == 0 || c.Start < 0 || c.End <= c.Start || c.End > maxTime || l.full() {
		return false
	}
	for _, s := range c.Text {
		l.text += len(s.Text)
	}
	l.spans += len(c.Text)
	l.cues = append(l.cues, c)
	return true
}

// tidy joins spans of the same style, and takes out empty lines, which would
// end a cue in most kinds of file.
func tidy(spans []Span) []Span {
	var out []Span
	room := maxText
	start := true // of a line
	for _, s := range spans {
		var b strings.Builder
		for _, r := range s.Text {
			if room == 0 {
				break
			}
			if start && unicode.IsSpace(r) {
				continue
			}
			start = r == '\n'
			b.WriteRune(r)
			room--
		}
		if b.Len() == 0 {
			continue
		}
		if n := len(out); n > 0 && (out[n-1].Style == s.Style || n == maxSpans) {
			out[n-1].Text += b.String()
		} else {
			out = append(out, Span{b.String(), s.Style})
		}
	}
	for len(out) > 0 {
		last := &out[len(out)-1]
		if last.Text = strings.TrimRightFunc(last.Text, unicode.IsSpace); last.Text != "" {
			break
		}
		out = out[:len(out)-1]
	}
	return out
}

const clock = `(?:(\d{1,3}):)?(\d{1,2}):(\d{1,2})(?:[,.:](\d{1,3}))?`

var (
	timing     = regexp.MustCompile(`^\s*` + clock + `\s*--?>\s*` + clock + `(?:\s+(.*))?$`)
	number     = regexp.MustCompile(`^\s*\d+\s*$`)
	lineAtTop  = regexp.MustCompile(`(?:^|\s)line:(?:\d|[1-3]?\d(?:\.\d+)?%)(?:,|\s|$)`)
	blockStart = regexp.MustCompile(`^(NOTE|STYLE|REGION)(\s|$)`)
)

// at reads the four parts of a time.
func at(parts []string) time.Duration {
	n := func(s string) time.Duration {
		v, _ := strconv.Atoi(s) // digits only, or nothing
		return time.Duration(v)
	}
	fraction := n(parts[3] + strings.Repeat("0", 3-len(parts[3])))
	return n(parts[0])*time.Hour + n(parts[1])*time.Minute + n(parts[2])*time.Second + fraction*time.Millisecond
}

// parseTimed reads SRT and WebVTT, which differ little. In SRT, there can be
// empty lines within the text of careless files. In WebVTT they always end it.
func parseTimed(text string, strict bool) (found cueList) {
	var current *Cue
	var lines []string
	finish := func(next bool) {
		if current == nil {
			return
		}
		// The number of the next cue isn't part of this one.
		if n := len(lines); next && n > 0 && number.MatchString(lines[n-1]) && (n == 1 || strings.TrimSpace(lines[n-2]) == "") {
			lines = lines[:n-1]
		}
		var top bool
		if current.Text, top = markup(strings.Join(lines, "\n")); top {
			current.Top = true
		}
		found.add(*current)
		current, lines = nil, nil
	}
	for line := range strings.SplitSeq(text, "\n") {
		if found.full() {
			break
		}
		if m := timing.FindStringSubmatch(line); m != nil {
			finish(true)
			current = &Cue{Start: at(m[1:5]), End: at(m[5:9]), Top: strict && lineAtTop.MatchString(m[9])}
			continue
		}
		if strict && (strings.TrimSpace(line) == "" || blockStart.MatchString(line)) {
			finish(false)
			continue
		}
		if current != nil && len(lines) < maxText {
			lines = append(lines, line)
		}
	}
	finish(false)
	return found
}

// tags are those that stand for something in SRT or WebVTT. Others are left in
// the text, as someone may have meant them to be read.
var tags = regexp.MustCompile(`(?i)<(/?)(i|b|u|s|em|strong|font|c|v|lang|ruby|rt|span|p|br)(?:[\s.][^<>]*|/)?>|<\d[\d:.]*>|\{([^{}]*)\}`)

// markup reads the text of a cue in SRT or WebVTT. It reports whether the text
// belongs at the top.
func markup(text string) (spans []Span, top bool) {
	text = text[:min(len(text), maxMarkup)]
	var depth [3]int // of bold, italic and underlined
	style := func() (s Style) {
		for i, n := range depth {
			if n > 0 {
				s |= 1 << i
			}
		}
		return s
	}
	write := func(text string) { spans = append(spans, Span{html.UnescapeString(text), style()}) }
	from := 0
	for _, m := range tags.FindAllStringSubmatchIndex(text, -1) {
		if m[6] >= 0 { // {\an8} and the like, which players borrowed from ASS
			code := text[m[6]:m[7]]
			if !strings.HasPrefix(code, `\`) {
				continue
			}
			write(text[from:m[0]])
			from = m[1]
			if alignedTop(code) {
				top = true
			}
			continue
		}
		write(text[from:m[0]])
		from = m[1]
		if m[4] < 0 {
			continue // a time, for karaoke
		}
		step := 1
		if m[2] < m[3] {
			step = -1
		}
		which := -1
		switch strings.ToLower(text[m[4]:m[5]]) {
		case "b", "strong":
			which = 0
		case "i", "em":
			which = 1
		case "u":
			which = 2
		case "br":
			write("\n")
		}
		if which >= 0 {
			depth[which] = max(0, depth[which]+step)
		}
	}
	write(text[from:])
	return clearText(spans), top
}

// clearText cleans what entities stood for, such as &#0;.
func clearText(spans []Span) []Span {
	for i := range spans {
		spans[i].Text = clean(spans[i].Text)
	}
	return spans
}

var microDVD = regexp.MustCompile(`^\{(\d{1,8})\}\{(\d{0,8})\}(.*)$`)

func init() { microDVD = regexp.MustCompile(`(?m)` + microDVD.String()) }

var microDVDStyle = regexp.MustCompile(`\{([yYcCfFsSpPoOhH]):([^{}]*)\}`)

// parseMicroDVD reads files that count frames instead of time. Some start by
// saying how fast those go.
func parseMicroDVD(text string, frameRate float64) (found cueList) {
	if frameRate <= 0 {
		frameRate = 23.976
	}
	for i, m := range microDVD.FindAllStringSubmatch(text, maxCues) {
		from, _ := strconv.Atoi(m[1])
		to, _ := strconv.Atoi(m[2])
		if i == 0 && from <= 1 && to <= 1 {
			if rate, err := strconv.ParseFloat(strings.TrimSpace(m[3]), 64); err == nil && rate >= 5 && rate <= 240 {
				frameRate = rate
				continue
			}
		}
		if m[2] == "" {
			to = from + int(3*frameRate)
		}
		when := func(frame int) time.Duration {
			return time.Duration(float64(frame) / frameRate * float64(time.Second)).Round(time.Millisecond)
		}
		c := Cue{Start: when(from), End: when(to)}
		var all Style // {Y:i} is for every line, and {y:i} for one
		for n, line := range strings.Split(m[3][:min(len(m[3]), maxMarkup)], "|") {
			style := all
			for _, code := range microDVDStyle.FindAllStringSubmatch(line, -1) {
				if !strings.EqualFold(code[1], "y") {
					continue
				}
				var s Style
				for _, r := range strings.ToLower(code[2]) {
					s |= map[rune]Style{'b': Bold, 'i': Italic, 'u': Underline}[r]
				}
				if style |= s; code[1] == "Y" {
					all |= s
				}
			}
			line = microDVDStyle.ReplaceAllString(line, "")
			if rest, ok := strings.CutPrefix(line, "/"); ok {
				line, style = rest, style|Italic
			}
			if n > 0 {
				line = "\n" + line
			}
			c.Text = append(c.Text, Span{line, style})
		}
		found.add(c)
	}
	return found
}

func isASS(text string) bool {
	for _, section := range []string{"[Script Info]", "[Events]"} {
		if i := strings.Index(text[:min(len(text), 64<<10)], section); i >= 0 && strings.TrimSpace(text[:i]) == "" {
			return true
		}
	}
	// Some start with a comment.
	return strings.HasPrefix(strings.TrimSpace(text[:min(len(text), 4096)]), ";") && strings.Contains(text, "[Script Info]")
}

// assStyle is what matters to us of a style in ASS.
type assStyle struct {
	style Style
	top   bool
}

// parseASS reads the words of ASS and SSA, and leaves out how they're drawn.
func parseASS(text string) (found cueList) {
	styles := map[string]assStyle{}
	section := ""
	var format []string
	type line struct {
		start, end time.Duration
		text       string
	}
	seen := map[line]bool{}
	for raw := range strings.SplitSeq(text, "\n") {
		if found.full() {
			break
		}
		raw = strings.TrimSpace(raw)
		if strings.HasPrefix(raw, "[") {
			section, format = strings.ToLower(raw), nil
			continue
		}
		key, value, ok := strings.Cut(raw, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch key = strings.ToLower(strings.TrimSpace(key)); {
		case key == "format":
			format = nil
			for name := range strings.SplitSeq(value, ",") {
				if len(format) == maxFields {
					break
				}
				format = append(format, strings.ToLower(strings.TrimSpace(name)))
			}
		case key == "style" && strings.HasSuffix(section, "styles]") && len(styles) < maxStyles:
			f := fields(format, value)
			on := func(name string) bool { return f[name] != "" && f[name] != "0" }
			var s assStyle
			for name, is := range map[string]Style{"bold": Bold, "italic": Italic, "underline": Underline} {
				if on(name) {
					s.style |= is
				}
			}
			// SSA counts places in another way.
			a, _ := strconv.Atoi(f["alignment"])
			if s.top = a >= 7 && a <= 9; !strings.Contains(section, "+") {
				s.top = a >= 5 && a <= 7
			}
			// Bold is a matter of taste, and here it's only for emphasis.
			s.style &^= Bold
			styles[strings.TrimPrefix(f["name"], "*")] = s
		case key == "dialogue" && section == "[events]":
			if format == nil {
				format = strings.Fields("layer start end style name marginl marginr marginv effect text")
			}
			f := fields(format, value)
			start, ok1 := assTime(f["start"])
			end, ok2 := assTime(f["end"])
			if !ok1 || !ok2 {
				continue
			}
			c := Cue{Start: start, End: end}
			c.Text, c.Top = assText(f["text"], styles[strings.TrimPrefix(f["style"], "*")])
			// The same words are often drawn twice, for a shadow or a glow.
			var words strings.Builder
			for _, s := range c.Text {
				words.WriteString(s.Text)
			}
			if l := (line{start, end, words.String()}); !seen[l] && found.add(c) {
				seen[l] = true
			}
		}
	}
	return found
}

// fields divides a line into what the format says it holds. The last field may
// have commas in it.
func fields(format []string, value string) map[string]string {
	f := map[string]string{}
	if len(format) == 0 {
		return f
	}
	for i, v := range strings.SplitN(value, ",", len(format)) {
		f[format[i]] = strings.TrimSpace(v)
	}
	return f
}

var assClock = regexp.MustCompile(`^(\d{1,3}):(\d{1,2}):(\d{1,2})(?:[.:](\d{1,3}))?$`)

func assTime(s string) (time.Duration, bool) {
	m := assClock.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	return at(m[1:]), true
}

var assCode = regexp.MustCompile(`\\(an?\d+|[ibup]\d*|r[^\\]*)`)

func alignedTop(codes string) bool {
	for _, m := range assCode.FindAllStringSubmatch(codes, -1) {
		if top, ok := alignment(m[1]); ok {
			return top
		}
	}
	return false
}

// alignment reads an8 or the older a6. Of several, the first counts.
func alignment(code string) (top, ok bool) {
	if v, found := strings.CutPrefix(code, "an"); found {
		return v == "7" || v == "8" || v == "9", true
	}
	if v, found := strings.CutPrefix(code, "a"); found {
		return v == "5" || v == "6" || v == "7", true
	}
	return false, false
}

func assText(text string, base assStyle) (spans []Span, top bool) {
	text = text[:min(len(text), maxMarkup)]
	style, top, placed, drawing := base.style, base.top, false, false
	write := func(s string) {
		if !drawing && s != "" {
			spans = append(spans, Span{strings.NewReplacer(`\N`, "\n", `\n`, "\n", `\h`, "\u00a0").Replace(s), style})
		}
	}
	for text != "" {
		open := strings.IndexByte(text, '{')
		if open < 0 {
			write(text)
			break
		}
		length := strings.IndexByte(text[open:], '}')
		if length < 0 {
			write(text)
			break
		}
		write(text[:open])
		codes := text[open+1 : open+length]
		text = text[open+length+1:]
		for _, m := range assCode.FindAllStringSubmatch(codes, -1) {
			code := m[1]
			if t, ok := alignment(code); ok {
				if !placed {
					top, placed = t, true
				}
				continue
			}
			on := len(code) > 1 && code[1:] != "0"
			set := func(s Style) {
				switch {
				case len(code) == 1: // back to how it was
					style = style&^s | base.style&s
				case on:
					style |= s
				default:
					style &^= s
				}
			}
			switch code[0] {
			case 'i':
				set(Italic)
			case 'b':
				set(Bold)
			case 'u':
				set(Underline)
			case 'p':
				drawing = on // shapes, which are written as if they were text
			case 'r':
				style = base.style
			}
		}
	}
	return spans, top
}

// plain returns the text without its styles.
func (c Cue) plain() string {
	var b strings.Builder
	for _, s := range c.Text {
		b.WriteString(s.Text)
	}
	return b.String()
}

// valid reports whether a cue keeps to what Parse promises.
func (c Cue) valid() bool {
	text := c.plain()
	return c.Start >= 0 && c.End > c.Start && c.End <= maxTime && text != "" && utf8.ValidString(text) &&
		utf8.RuneCountInString(text) <= maxText && !strings.Contains(text, "\n\n") && !strings.ContainsAny(text, "\x00\r") && !math.Signbit(c.End.Seconds())
}
