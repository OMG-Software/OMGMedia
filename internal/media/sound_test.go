package media

import (
	"slices"
	"strings"
	"testing"
)

func TestSounds(t *testing.T) {
	sound := func(index int, language, title string, first bool) Stream {
		return Stream{Index: index, Type: AudioStream, Codec: "aac", Language: language, Title: title, Default: first}
	}
	film := &Info{Streams: []Stream{
		{Index: 0, Type: VideoStream, Codec: "h264"},
		sound(1, "jpn", "", false), sound(2, "eng", "Commentary by the director", false), sound(3, "eng", "Stereo", true),
		sound(4, "por", "", false), sound(5, "pt-BR", "", false), sound(6, "ger", "Audio Description", false),
	}}
	for language, want := range map[string]string{
		"": "a3", "en": "a3", "en-US": "a3", "ja": "a1", "pt": "a4", "pt-BR": "a5", "pt-PT": "a4", "fr": "a3",
		"de": "a6", // better that than no German at all
	} {
		if got, ok := ChooseSound(film, language); !ok || got.SoundID() != want {
			t.Errorf("%q: got %s, want %s", language, got.SoundID(), want)
		}
	}
	// The film's own comes after one that's simply the film's.
	film.Streams[3].Default, film.Streams[2].Default = false, true
	if got, _ := ChooseSound(film, "en"); got.SoundID() != "a3" {
		t.Errorf("got %s", got.SoundID())
	}
	if got, _ := ChooseSound(film, ""); got.SoundID() != "a2" {
		t.Errorf("without a choice: got %s", got.SoundID())
	}
	var ids []string
	for _, s := range film.Sounds() {
		ids = append(ids, s.SoundID())
		if same, ok := SoundNamed(film, s.SoundID()); !ok || same.Index != s.Index {
			t.Errorf("%s is %+v", s.SoundID(), same)
		}
	}
	if !slices.IsSorted(ids) || len(ids) != 6 {
		t.Errorf("IDs are %s", strings.Join(ids, " "))
	}
	for _, id := range []string{"", "a0", "a9", "3", "a", "e3"} {
		if _, ok := SoundNamed(film, id); ok {
			t.Errorf("there's a track %q", id)
		}
	}
	for _, none := range []*Info{nil, {}, {Streams: film.Streams[:1]}} {
		if _, ok := ChooseSound(none, "en"); ok || len(none.Sounds()) != 0 {
			t.Errorf("%+v has sound", none)
		}
	}
	if SoundChoice(sound(1, "ger", "", false)) != "de" || SoundChoice(sound(1, "und", "", false)) != "" {
		t.Error("the wrong choice is remembered")
	}
}
