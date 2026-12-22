package media

import "testing"

func TestLanguage(t *testing.T) {
	for name, want := range map[string]string{
		"en": "en", "eng": "en", "English": "en", " EN ": "en", "en-GB": "en-GB", "en_gb": "en-GB", "fre": "fr", "fra": "fr", "français": "fr",
		"ger": "de", "zh-hans": "zh-Hans", "zh-Hant-TW": "zh-Hant", "chs": "zh-Hans", "es-419": "es-419", "pob": "pt-BR",
		"en-nonsense": "en", "": "", "und": "", "x": "", "film": "", "-": "", "en-": "en",
	} {
		if got := Language(name); got != want {
			t.Errorf("%q: got %q, want %q", name, got, want)
		}
	}
	for _, tt := range []struct {
		a, b string
		same bool
	}{{"eng", "en-GB", true}, {"fre", "fra", true}, {"en", "fr", false}, {"", "", false}, {"qqq", "qqq", false}} {
		if SameLanguage(tt.a, tt.b) != tt.same {
			t.Errorf("%q and %q", tt.a, tt.b)
		}
	}
}

func TestSubtitles(t *testing.T) {
	info := &Info{Streams: []Stream{
		{Index: 0, Type: VideoStream}, {Index: 2, Type: SubtitleStream, Codec: "subrip", Language: "eng", Default: true},
		{Index: 3, Type: SubtitleStream, Codec: "hdmv_pgs_subtitle", Title: "English (Forced)"},
		{Index: 4, Type: SubtitleStream, Codec: "ass", Title: "English [SDH]"}, {Index: 5, Type: SubtitleStream, Codec: "eia_608", Title: "Unforced"},
	}}
	all := Subtitles(info, []Subtitle{{ID: "s7", Codec: "subrip", Path: "a.srt"}})
	if len(all) != 5 || all[0].ID != "s7" || !all[0].Beside() || all[1].ID != "e2" || all[1].Beside() || !all[1].Default || !all[1].Text() ||
		!all[2].Forced || all[2].Text() || !all[2].Pictures() || !all[3].HearingImpaired || !all[3].Styled() ||
		all[4].Text() || all[4].Pictures() || all[4].Forced {
		t.Errorf("got %+v", all)
	}
	if s, ok := SubtitleNamed(all, "e3"); !ok || s.Index != 3 {
		t.Error("can't find e3")
	}
	if _, ok := SubtitleNamed(all, "e0"); ok {
		t.Error("found a picture")
	}
	if len(Subtitles(nil, nil)) != 0 {
		t.Error("found something in nothing")
	}
}

func TestChoose(t *testing.T) {
	text := func(id, language string) Subtitle { return Subtitle{ID: id, Codec: "subrip", Language: language} }
	with := func(s Subtitle, change func(*Subtitle)) Subtitle { change(&s); return s }
	forced := func(s *Subtitle) { s.Forced = true }
	impaired := func(s *Subtitle) { s.HearingImpaired = true }
	pictures := func(s *Subtitle) { s.Codec = "dvd_subtitle" }
	marked := func(s *Subtitle) { s.Default = true }
	for i, tt := range []struct {
		all      []Subtitle
		sound    string
		language string
		impaired bool
		want     string
	}{
		{[]Subtitle{with(text("a", "eng"), marked), text("b", "fre")}, "eng", "", false, ""}, // nobody asked
		{[]Subtitle{with(text("a", "eng"), marked), text("b", "fre")}, "eng", "fr", false, "b"},
		{[]Subtitle{text("a", "eng"), text("b", "fre")}, "eng", "off", false, ""},
		{[]Subtitle{text("a", "eng"), text("b", "fre")}, "eng", "de", false, ""},
		{[]Subtitle{text("a", "eng"), with(text("b", "eng"), forced)}, "eng", "", false, "b"},
		{[]Subtitle{text("a", "eng"), with(text("b", "eng"), forced)}, "eng", "off", false, "b"},
		{[]Subtitle{with(text("b", "eng"), forced), text("a", "eng")}, "eng", "en", false, "a"}, // which has it all
		{[]Subtitle{with(text("b", "fre"), forced)}, "eng", "", false, ""},                      // for the French version
		{[]Subtitle{with(text("b", ""), forced)}, "eng", "", false, "b"},
		{[]Subtitle{with(text("b", "eng"), func(s *Subtitle) { forced(s); pictures(s) })}, "eng", "", false, ""},
		{[]Subtitle{with(text("a", "eng"), impaired), text("b", "eng")}, "", "en", false, "b"},
		{[]Subtitle{text("b", "eng"), with(text("a", "eng"), impaired)}, "", "en", true, "a"},
		{[]Subtitle{with(text("a", "eng"), impaired)}, "", "en", false, "a"},
		{[]Subtitle{with(text("a", "eng"), pictures), with(text("b", "eng"), impaired)}, "", "en", false, "b"},
		{[]Subtitle{with(text("a", "eng"), pictures)}, "", "en", false, "a"},
		{[]Subtitle{text("a", "pt-BR"), text("b", "pt")}, "", "pt", false, "b"},
		{[]Subtitle{text("a", "pt-BR")}, "", "pt", false, "a"},
		{[]Subtitle{text("a", "eng"), text("b", "")}, "", "und", false, "b"},
		{[]Subtitle{{ID: "a", Codec: "eia_608", Language: "eng"}}, "", "en", false, ""},
		{nil, "eng", "en", false, ""},
	} {
		got, ok := Choose(tt.all, tt.sound, SubtitleChoice{tt.language, tt.impaired})
		if got.ID != tt.want || ok != (tt.want != "") {
			t.Errorf("%d: got %q, want %q", i, got.ID, tt.want)
		}
	}
	if c := ChoiceOf(with(text("a", "eng"), impaired)); c != (SubtitleChoice{"en", true}) {
		t.Errorf("remembers %+v", c)
	}
	if c := ChoiceOf(with(text("a", "eng"), forced)); c != (SubtitleChoice{}) {
		t.Errorf("remembers %+v for a forced track", c)
	}
	if c := ChoiceOf(text("a", "")); c.Language != UnknownLanguage {
		t.Errorf("remembers %+v", c)
	}
}
