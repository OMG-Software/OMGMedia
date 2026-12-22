package subtitle

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// list puts cues in short, with styles as tags.
func list(cues []Cue) string {
	var b strings.Builder
	for _, c := range cues {
		top := ""
		if c.Top {
			top = "^"
		}
		fmt.Fprintf(&b, "%g-%g%s %s\n", c.Start.Seconds(), c.End.Seconds(), top, strings.ReplaceAll(styled(c.Text, strings.ToUpper), "\n", "|"))
	}
	return b.String()
}

func TestParse(t *testing.T) {
	for _, tt := range []struct {
		name, text, want string
	}{
		{"SRT", "1\n00:00:01,000 --> 00:00:02,500\nHello\nthere\n\n2\n00:01:00,000 --> 01:00:01,040\n<i>Yes</i>, <B>no</B>\n",
			"1-2.5 HELLO|THERE\n60-3601.04 <i>YES</i>, <b>NO</b>\n"},
		{"SRT in a hurry", "00:01.5-->0:3.25\na\n\n\n\n00:00:04.000 --> 00:00:05.000 X1:1 X2:2\nb", "1.5-3.25 A\n4-5 B\n"},
		{"empty lines and numbers in the text", "1\n00:00:01,000 --> 00:00:02,000\nfirst\n\nsecond\n\n7\n\n2\n00:00:03,000 --> 00:00:04,000\n42\n\n3\n00:00:05,000 --> 00:00:06,000\n\n4\n00:00:07,000 --> 00:00:08,000\nlast",
			"1-2 FIRST|SECOND|7\n3-4 42\n7-8 LAST\n"},
		{"out of order, and impossible", "00:00:05,000 --> 00:00:06,000\nb\n\n00:00:01,000 --> 00:00:02,000\na\n\n00:00:09,000 --> 00:00:08,000\nc\n\n999:00:00,000 --> 999:00:01,000\nd",
			"1-2 A\n5-6 B\n"},
		{"SRT with codes of ASS", "00:00:01,000 --> 00:00:02,000\n{\\an8}up {here}\n", "1-2^ UP {HERE}\n"},
		{"tags", "00:00:01,000 --> 00:00:02,000\n<font color=\"#fff\">I <3 you</font> <b><i>both</b> i</i> &amp; &lt;b&gt; <wow>\n",
			"1-2 I <3 YOU <b><i>BOTH</i></b><i> I</i> & <B> <WOW>\n"},
		{"hidden characters", "00:00:01,000 --> 00:00:02,000\na&#0;b&#10;&#10;c&NewLine;&NewLine;d\n", "1-2 A\uFFFDB|C|D\n"},
		{"WebVTT", "WEBVTT - a title\nKind: captions\n\nSTYLE\n::cue { color: red }\n\nNOTE\n00:00:00.000 is no cue\n\nintro\n00:01.000 --> 00:02.000 align:left line:5%\n<v Ann>Hi <00:01.500><c.loud>there</c>\n\n2\n00:00:03.000 --> 00:00:04.000 line:90%\n<ruby>a<rt>b</rt></ruby> &amp; c\nd\n\nnot shown\n",
			"1-2^ HI THERE\n3-4 AB & C|D\n"},
		{"ASS", `[Script Info]
Title: x
[V4+ Styles]
Format: Name, Fontname, Fontsize, Italic, Bold, Alignment
Style: Default,Arial,20,0,-1,2
Style: Sign,Arial,20,-1,0,8
[Fonts]
fontname: evil.ttf
Dialogue: 0,0:00:00.00,0:00:01.00,Default,,0,0,0,,not an event
[Events]
Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text
Comment: 0,0:00:01.00,0:00:02.00,Default,,0,0,0,,hidden
Dialogue: 0,0:00:03.50,0:00:04.00,Default,,0,0,0,,{\pos(1,2)\an8}one, two\Nthree\h{\i1}four{\i0}
Dialogue: 1,0:00:03.50,0:00:04.00,Default,,0,0,0,,{\blur3}one, two\Nthree\h{\i1}four{\i0}
Dialogue: 0,0:00:01.00,0:00:02.00,Sign,,0,0,0,,sign {\r}more {\b1\iclip(1)}bold{\b}
Dialogue: 0,0:00:05.00,0:00:06.00,Default,,0,0,0,,{\p1}m 0 0 l 100 0{\p0}
Dialogue: 0,0:00:05.00,0:00:06.00,Default,,0,0,0,,{\an2\an8}low {open
Dialogue: nonsense
`, "1-2^ <i>SIGN MORE </i><b><i>BOLD</i></b>\n3.5-4^ ONE, TWO|THREE\u00a0<i>FOUR</i>\n5-6 LOW {OPEN\n"},
		{"SSA", "[Script Info]\nScriptType: v4.00\n[V4 Styles]\nFormat: Name, Alignment\nStyle: Up,6\n[Events]\nFormat: Marked, Start, End, Style, Text\nDialogue: Marked=0,0:00:01.00,0:00:02.00,Up,hello, you\n",
			"1-2^ HELLO, YOU\n"},
		{"MicroDVD", "{1}{1}25\n{25}{50}{Y:i}one|two\n{75}{100}{c:$0000ff}{y:b}three|/four\n{125}{}five\nnonsense\n",
			"1-2 <i>ONE|TWO</i>\n3-4 <b>THREE</b><i>|FOUR</i>\n5-8 FIVE\n"},
	} {
		cues, err := Parse(tt.text, 0)
		if err != nil {
			t.Errorf("%s: %v", tt.name, err)
			continue
		}
		if got := list(cues); got != tt.want {
			t.Errorf("%s: got\n%swant\n%s", tt.name, got, tt.want)
		}
	}
	if cues, err := Parse("{100}{200}a", 50); err != nil || cues[0].Start != 2*time.Second {
		t.Errorf("with the film's frame rate: %v, %v", cues, err)
	}
	for _, text := range []string{"", "nothing", "WEBVTT\n\n", "[Script Info]\n[Events]\n", "\x00\x00\x01\xba" + strings.Repeat("\xff\x00", 1000)} {
		if _, err := Parse(text, 0); !errors.Is(err, ErrNothing) {
			t.Errorf("%.20q: %v", text, err)
		}
	}
	long, err := Parse("00:00:01,000 --> 00:00:02,000\n"+strings.Repeat("é", 10_000), 0)
	if err != nil || !long[0].valid() || len([]rune(long[0].plain())) != maxText {
		t.Error("a very long text isn't cut")
	}
}

func TestWrite(t *testing.T) {
	cues, err := Parse("1\n00:00:01,000 --> 00:00:03,000\n{\\an8}<b>Fish</b> &lt;i&gt; & chips -->\n{braces} C:\\N\n\n2\n01:00:05,120 --> 01:00:06,000\n<i>x</i>\n", 0)
	if err != nil {
		t.Fatal(err)
	}
	const vtt = "WEBVTT\n\n00:00:01.000 --> 00:00:03.000 line:0\n<b>Fish</b> &lt;i&gt; &amp; chips --&gt;\n{braces} C:\\N\n\n01:00:05.120 --> 01:00:06.000\n<i>x</i>\n"
	if got := VTT(cues); got != vtt {
		t.Errorf("WebVTT is\n%s", got)
	}
	const srt = "1\r\n00:00:01,000 --> 00:00:03,000\r\n<b>Fish</b> <i> & chips →\r\n{braces} C:\\N\r\n\r\n2\r\n01:00:05,120 --> 01:00:06,000\r\n<i>x</i>\r\n\r\n"
	if got := SRT(cues); got != srt {
		t.Errorf("SRT is\n%s", got)
	}
	ass := ASS(cues)
	for _, want := range []string{
		"Dialogue: 0,0:00:01.00,0:00:03.00,Default,,0,0,0,,{\\an8}{\\b1}Fish{\\b0} <i> & chips -->\\N\\{braces\\} C:\\\u2060N\n",
		"Dialogue: 0,1:00:05.12,1:00:06.00,Default,,0,0,0,,{\\i1}x{\\i0}\n",
	} {
		if !strings.Contains(ass, want) {
			t.Errorf("no %q in\n%s", want, ass)
		}
	}
	for from, want := range map[time.Duration]string{
		0: "1-3^", 2 * time.Second: "0-1^", 3 * time.Second: "3602.12-3603", time.Hour: "5.12-6", 2 * time.Hour: "",
	} {
		var got []string
		for _, c := range Shift(cues, from) {
			first, _, _ := strings.Cut(list([]Cue{c}), " ")
			got = append(got, first)
		}
		if first := strings.Join(got[:min(1, len(got))], ""); first != want {
			t.Errorf("from %v: starts with %q, want %q", from, first, want)
		}
	}
}

func TestDrawable(t *testing.T) {
	text := "[Script Info]\nTitle: x\n [FONTS] and more\nfontname: a.ttf\n!!!\n[Aegisub Project Garbage]\nAudio File: /etc/passwd\n[V4+ Styles]\nFormat: Name\nStyle: Big\n[Graphics]\nfilename: b\n" +
		"[Events]\nFormat: Start, End, Style, Text\nDialogue: 0:00:01.00,0:00:02.00,Big,{\\pos(1,1)}hello\n[Fonts]\nfontname: c.ttf\n"
	got, err := Drawable(text, 0)
	if err != nil {
		t.Fatal(err)
	}
	if want := "[Script Info]\nTitle: x\n[V4+ Styles]\nFormat: Name\nStyle: Big\n[Events]\nFormat: Start, End, Style, Text\nDialogue: 0:00:01.00,0:00:02.00,Big,{\\pos(1,1)}hello\n"; got != want {
		t.Errorf("got\n%s", got)
	}
	if got, err := Drawable("00:00:01,000 --> 00:00:02,000\nhi", 0); err != nil || !strings.HasSuffix(got, ",,hi\n") {
		t.Errorf("SRT: %v\n%s", err, got)
	}
	if _, err := Drawable("junk", 0); !errors.Is(err, ErrNothing) {
		t.Errorf("junk: %v", err)
	}
}

// Whatever a file holds, what we write is well-formed, and has no markup that
// isn't ours.
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"1\n00:00:01,000 --> 00:00:02,500\n<i>a</i> <script>alert(1)</script>\n\n2\n",
		"WEBVTT\n\n00:01.000 --> 00:02.000 line:0\n<v Ann>Hi &lt;b&gt; &#60;img&#62;\n",
		"[Script Info]\n[V4+ Styles]\nFormat: Name, Alignment\nStyle: a,8\n[Events]\nDialogue: 0,0:00:01.00,0:00:02.00,a,,0,0,0,,{\\an8\\i1}x\\Ny{\\p1}m 0 0\n",
		"{1}{1}25\n{25}{50}{Y:i}one|/two\n", "\xff\xfe1\x00", "[Script Info]\n[Fonts]\nx: y\n[Events]\n",
	} {
		f.Add([]byte(s), "en")
	}
	f.Fuzz(func(t *testing.T, data []byte, language string) {
		text, _ := Decode(data, language)
		cues, err := Parse(text, 25)
		if drawn, drawErr := Drawable(text, 25); (err == nil) != (drawErr == nil) || strings.Contains(strings.ToLower(drawn), "\n[fonts") {
			t.Fatalf("to draw: %v\n%s", drawErr, drawn)
		}
		if err != nil {
			return
		}
		for _, c := range cues {
			if !c.valid() {
				t.Fatalf("bad cue: %+v", c)
			}
			bare := strings.NewReplacer("<b>", "", "</b>", "", "<i>", "", "</i>", "", "<u>", "", "</u>", "").Replace(c.VTTText())
			if strings.ContainsAny(bare, "<>") {
				t.Fatalf("markup in %q", bare)
			}
		}
		if strings.Contains(VTT(cues), `{\`) {
			return // that would be read as a code, which only matters here
		}
		// Reading what we wrote gives as many again, or else it was misread.
		for name, written := range map[string]string{"WebVTT": VTT(cues), "ASS": ASS(cues)} {
			again, err := Parse(written, 25)
			if err != nil || len(again) != len(cues) && name == "WebVTT" {
				t.Fatalf("%s: %d cues became %d (%v):\n%s", name, len(cues), len(again), err, written)
			}
		}
		_ = SRT(Shift(cues, time.Second))
	})
}
