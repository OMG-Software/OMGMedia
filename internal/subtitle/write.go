package subtitle

import (
	"fmt"
	"strings"
	"time"
)

// Shift returns the cues for a film that starts at from, instead of at its own
// start. Those that are over by then are left out.
func Shift(cues []Cue, from time.Duration) []Cue {
	if from <= 0 {
		return cues
	}
	var out []Cue
	for _, c := range cues {
		if c.End > from {
			c.Start, c.End = max(0, c.Start-from), c.End-from
			out = append(out, c)
		}
	}
	return out
}

func timestamp(d time.Duration, fraction string) string {
	ms := d.Milliseconds()
	return fmt.Sprintf("%02d:%02d:%02d%s%03d", ms/3600_000, ms/60_000%60, ms/1000%60, fraction, ms%1000)
}

// ends returns a time after start, even once both are rounded.
func ends(c Cue, unit time.Duration) time.Duration { return max(c.End, c.Start.Truncate(unit)+unit) }

// styled writes text with a tag around each style. escape makes sure that the
// text itself can't be taken for one.
func styled(spans []Span, escape func(string) string) string {
	var b strings.Builder
	tags := []struct {
		style Style
		name  string
	}{{Bold, "b"}, {Italic, "i"}, {Underline, "u"}}
	for _, s := range spans {
		for _, t := range tags {
			if s.Style&t.style != 0 {
				b.WriteString("<" + t.name + ">")
			}
		}
		b.WriteString(escape(s.Text))
		for i := len(tags) - 1; i >= 0; i-- {
			if s.Style&tags[i].style != 0 {
				b.WriteString("</" + tags[i].name + ">")
			}
		}
	}
	return b.String()
}

var escapeVTT = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace

// VTTText returns a cue's text as WebVTT has it. Nothing in it is markup but
// what we put there.
func (c Cue) VTTText() string { return styled(c.Text, escapeVTT) }

// VTT writes WebVTT, which browsers and Chromecasts show.
func VTT(cues []Cue) string {
	var b strings.Builder
	b.WriteString("WEBVTT\n")
	for _, c := range cues {
		place := ""
		if c.Top {
			place = " line:0"
		}
		fmt.Fprintf(&b, "\n%s --> %s%s\n%s\n", timestamp(c.Start, "."), timestamp(ends(c, time.Millisecond), "."), place, c.VTTText())
	}
	return b.String()
}

// SRT writes SubRip, which nearly every device that shows subtitles reads. It
// has no way to write a < that isn't markup, but nor do devices know much
// markup.
func SRT(cues []Cue) string {
	arrows := strings.NewReplacer("-->", "→").Replace
	var b strings.Builder
	for i, c := range cues {
		fmt.Fprintf(&b, "%d\r\n%s --> %s\r\n%s\r\n\r\n", i+1, timestamp(c.Start, ","), timestamp(ends(c, time.Millisecond), ","),
			strings.ReplaceAll(styled(c.Text, arrows), "\n", "\r\n"))
	}
	return b.String()
}

// The places and sizes in what we write for drawing are on a picture this
// high.
const assHeader = `[Script Info]
ScriptType: v4.00+
WrapStyle: 0
ScaledBorderAndShadow: yes
PlayResX: 1280
PlayResY: 720

[V4+ Styles]
Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding
Style: Default,Sans,44,&H00FFFFFF,&H00FFFFFF,&H00000000,&H80000000,0,0,0,0,100,100,0,0,1,2.5,1,2,80,80,40,1

[Events]
Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text
`

// ASS writes what ffmpeg can draw onto a picture.
func ASS(cues []Cue) string {
	// A backslash starts a code, unless something invisible comes between.
	escape := strings.NewReplacer(`\`, "\\\u2060", "{", `\{`, "}", `\}`, "\n", `\N`).Replace
	when := func(d time.Duration) string {
		cs := d.Milliseconds() / 10
		return fmt.Sprintf("%d:%02d:%02d.%02d", cs/360_000, cs/6000%60, cs/100%60, cs%100)
	}
	var b strings.Builder
	b.WriteString(assHeader)
	for _, c := range cues {
		fmt.Fprintf(&b, "Dialogue: 0,%s,%s,Default,,0,0,0,,", when(c.Start), when(ends(c, 10*time.Millisecond)))
		if c.Top {
			b.WriteString(`{\an8}`)
		}
		for _, s := range c.Text {
			codes, back := "", ""
			for _, t := range []struct {
				style Style
				name  string
			}{{Bold, "b"}, {Italic, "i"}, {Underline, "u"}} {
				if s.Style&t.style != 0 {
					codes, back = codes+`\`+t.name+"1", back+`\`+t.name+"0"
				}
			}
			if codes != "" {
				codes, back = "{"+codes+"}", "{"+back+"}"
			}
			b.WriteString(codes + escape(s.Text) + back)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// Drawable returns the subtitles in a file in a form for ffmpeg to draw. What's
// ASS already keeps its look, but only its own three sections: files can hold
// fonts as well, and those are programs of a kind that nobody has checked.
func Drawable(text string, frameRate float64) (string, error) {
	cues, err := Parse(text, frameRate)
	if err != nil {
		return "", err
	}
	if !isASS(text) {
		return ASS(cues), nil
	}
	var b strings.Builder
	keep := false
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") { // whatever follows, as libass isn't strict
			switch strings.ToLower(line) {
			case "[script info]", "[v4 styles]", "[v4+ styles]", "[events]":
				keep = true
			default:
				keep = false
			}
		}
		if keep {
			b.WriteString(line + "\n")
		}
	}
	return b.String(), nil
}
