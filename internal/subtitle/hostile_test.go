package subtitle

import (
	"strings"
	"testing"
	"time"
)

// Nothing that fits in a file may keep the server busy for long.
func TestHostile(t *testing.T) {
	const size = 1 << 20
	fill := func(start, part string) string { return start + strings.Repeat(part, (size-len(start))/len(part)) }
	const event = "[Events]\nFormat: Start, End, Text\nDialogue: 0:00:01.00,0:00:02.00,"
	for name, text := range map[string]string{
		"times":              fill("", "00:00:01,000 --> 00:00:02,000\na\n"),
		"numbers":            fill("00:00:01,000 --> 00:00:02,000\n", "1\n"),
		"digits":             fill("", "1"),
		"open tags":          fill("00:00:01,000 --> 00:00:02,000\n", "<b "),
		"tags":               fill("00:00:01,000 --> 00:00:02,000\n", "<b>"),
		"braces":             fill("00:00:01,000 --> 00:00:02,000\n", "{"),
		"codes":              fill("00:00:01,000 --> 00:00:02,000\n", "{\\an8}"),
		"entities":           fill("00:00:01,000 --> 00:00:02,000\n", "&#1"),
		"open codes in ASS":  fill(event, "{"),
		"codes in ASS":       fill(event, "{\\i1}"),
		"a long code in ASS": fill(event+"{", "\\i1"),
		"events":             fill("[Events]\n", "Dialogue: 0,0:00:01.00,0:00:02.00,,,0,0,0,,a\n"),
		"many commas":        fill("[Events]\n", "Format: "+strings.Repeat(",", 1000)+"\n"),
		"frames":             fill("{1}{1}25\n", "{1}{2}{y:i}|"),
		"lines of frames":    fill("{1}{1}25\n", "{1}{2}a\n"),
		"nothing":            fill("", "\n"),
		"spaces":             fill("", " "),
		"high bytes":         fill("", "\xe9"),
		"mixed bytes":        fill("", "\xe9a\x81\xff"),
	} {
		start := time.Now()
		decoded, _ := Decode([]byte(text), "")
		cues, _ := Parse(decoded, 25)
		if len(cues) > maxCues {
			t.Errorf("%s: %d cues", name, len(cues))
		}
		_, _ = Drawable(decoded, 25)
		took := time.Since(start)
		t.Log(name, took)
		if took > 30*time.Second { // it's well under one, but not on every machine
			t.Errorf("%s: took %v", name, took)
		}
	}
}
