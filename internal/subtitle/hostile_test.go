package subtitle

import (
	"runtime"
	"strings"
	"testing"
	"time"
)

// remembered returns how much memory stays in use for what do returns, and how
// much was used on the way at most, about.
func remembered(t *testing.T, do func() any) (kept, most uint64) {
	t.Helper()
	runtime.GC()
	var before, now runtime.MemStats
	runtime.ReadMemStats(&before)
	stop, peak := make(chan struct{}), make(chan uint64)
	go func() {
		var most uint64
		for {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			most = max(most, m.HeapAlloc)
			select {
			case <-stop:
				peak <- most
				return
			case <-time.After(2 * time.Millisecond):
			}
		}
	}()
	result := do()
	close(stop)
	most = <-peak
	runtime.GC()
	runtime.ReadMemStats(&now)
	runtime.KeepAlive(result)
	less := func(a, b uint64) uint64 { return a - min(a, b) }
	return less(now.HeapAlloc, before.HeapAlloc), less(most, before.HeapAlloc)
}

// A file may not take many times its size in memory. Devices ask for subtitles
// without a login.
func TestMemory(t *testing.T) {
	fill := func(start, part string) string { return start + strings.Repeat(part, (MaxFile-len(start))/len(part)) }
	for name, text := range map[string]string{
		"lines of MicroDVD":  fill("{1}{2}", "|"),
		"lines with styles":  fill("{1}{2}", "a|/b|"),
		"many of those":      fill("", "{1}{2}"+strings.Repeat("a|/b|", 100)+"\n"),
		"styles":             fill("", "00:00:01,000 --> 00:00:02,000\n"+strings.Repeat("<i>x</i>y", 900)+"\n\n"),
		"one long line":      fill("00:00:01,000 --> 00:00:02,000\n", "<i>x</i>"),
		"codes in ASS":       fill("[Events]\nFormat: Start, End, Text\nDialogue: 0:00:01.00,0:00:02.00,", "{\\i1}a{\\i0}b"),
		"styles in ASS":      fill("[V4+ Styles]\nFormat: Name\n", "Style:\u00e9\u00e8\n"),
		"a format":           fill("[Events]\nFormat: ", ","),
		"events for nothing": fill("[Events]\nFormat: Start, End, Text\n", "Dialogue: 0:00:01.00,0:00:01.00,a\n"),
	} {
		kept, most := remembered(t, func() any {
			cues, _ := Parse(text, 25)
			return cues
		})
		t.Logf("%s: keeps %d MB, and takes up to %d MB", name, kept>>20, most>>20)
		if kept > 64<<20 || most > 400<<20 {
			t.Errorf("%s: keeps %d MB, and takes up to %d MB", name, kept>>20, most>>20)
		}
	}
}

// Nothing that fits in a file may keep the server busy for long.
func TestHostile(t *testing.T) {
	size := 1 << 20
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
