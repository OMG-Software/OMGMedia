package device

import (
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
)

var quiet = slog.New(slog.DiscardHandler)

// folder makes one with profiles in it.
func folder(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestOurProfiles(t *testing.T) {
	files, err := fs.Glob(builtIn, "profiles/*")
	if err != nil || len(files) < 2 {
		t.Fatalf("%v, %v", files, err)
	}
	all := LoadProfiles("", quiet).List()
	if len(all) != len(files) || all[0].ID != DefaultID {
		t.Errorf("%d profiles from %d files, and the first is %s", len(all), len(files), all[0].ID)
	}
	names := map[string]bool{}
	for _, p := range all {
		if p.Evidence == "" {
			t.Errorf("%s doesn't say where it comes from", p.ID)
		}
		if p.Tested && p.ID != "ffmpeg" {
			t.Errorf("%s: nobody has tried that device; see the compatibility table in the plan", p.ID)
		}
		if names[p.Name] {
			t.Errorf("there are two called %s", p.Name)
		}
		names[p.Name] = true
	}
}

// What an unknown device gets must stay as careful as it is.
func TestDefault(t *testing.T) {
	p := Unknown()
	want := playback.Capabilities{
		Containers: []playback.ContainerSupport{
			{Name: media.MP4, Video: []string{"h264", "mpeg4"}, Audio: []string{"aac", "mp3", "ac3"}},
			{Name: media.MPEGTS, Video: []string{"h264", "mpeg2video"}, Audio: []string{"aac", "ac3", "mp3", "mp2"}},
			{Name: media.Matroska, Video: []string{"h264"}, Audio: []string{"aac", "ac3", "mp3"}},
			{Name: "mpeg", Video: []string{"mpeg2video", "mpeg1video"}, Audio: []string{"mp2", "ac3", "mp3"}},
			{Name: "avi", Video: []string{"mpeg4", "h264"}, Audio: []string{"mp3", "ac3"}},
			{Name: media.MP3, Audio: []string{"mp3"}},
			{Name: media.ADTS, Audio: []string{"aac"}},
			{Name: "wav", Audio: []string{"pcm_s16le"}},
			{Name: "flac", Audio: []string{"flac"}},
		},
		Video:  map[string]playback.VideoLimits{"h264": {Width: 1920, Height: 1080, BitDepth: 8, Level: 42}},
		HDR:    []string{},
		Photos: []string{"jpeg"}, Subtitles: playback.TextMaybe,
	}
	if got := p.Capabilities(); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if p.First != Suitable || p.TitleDot || !reflect.DeepEqual(p.Captions, []Caption{CaptionResource}) || strings.Join(p.AssumedSound, " ") != "aac ac3 mp2 mp3 pcm_s16le" {
		t.Errorf("got %+v", p)
	}
	for _, m := range media.MIMETypes() {
		if p.MIMEType(m) != m {
			t.Errorf("%s is %s", m, p.MIMEType(m))
		}
	}
	// It knows nothing about a renderer that it's used for.
	said := playback.Capabilities{HDR: []string{media.HLG}, Subtitles: playback.TextShown}
	if got := p.Correct(said); !reflect.DeepEqual(got, said) {
		t.Errorf("corrected to %+v", got)
	}
}

func TestMatchingHeaders(t *testing.T) {
	all := LoadProfiles("", quiet)
	for _, tt := range []struct{ header, value, want string }{
		{"User-Agent", "DLNADOC/1.50 SEC_HHP_[TV] UE65JU7000/1.0 UPnP/1.0", "samsung"},
		{"User-Agent", "DLNADOC/1.50 SEC_HHP_[PC]LPC001/1.0", "samsung-pc"},
		{"User-Agent", "DLNADOC/1.50 SEC_HHP_BD-D5100/1.0", "samsung-disc-player"},
		{"User-Agent", "dlnadoc/1.50 sec_hhp_[tv]", "samsung"},
		{"User-Agent", "SamsungWiselinkPro/1.0", "samsung-older"},
		{"User-Agent", "Linux/2.6.31-1.0 UPnP/1.0 DLNADOC/1.50 INTEL_NMPR/2.0 LGE_DLNA_SDK/1.5.0", "lg"},
		{"User-Agent", "Linux/3.0.13 UPnP/1.0 LGE_DLNA_SDK/1.6.0 [TV][LG]42LW5700/04.02.00", "lg-1.6"},
		{"X-AV-Client-Info", `av=5.0; cn="Sony Corporation"; mn="Blu-ray Disc Player"; mv="2.0"`, "sony-disc-player"},
		{"X-AV-Client-Info", `av=5.0; cn="Sony Computer Entertainment Inc."; mn="PLAYSTATION 3"; mv="1.0"`, "playstation-3"},
		{"User-Agent", "PLAYSTATION 3", "playstation-3"},
		{"User-Agent", "Xbox/2.0.17559.0 UPnP/1.0 Xbox/2.0.17559.0", "xbox-360"},
		{"User-Agent", "Lavf/63.1.103", "ffmpeg"},
		{"User-Agent", "VLC/3.0", ""}, {"User-Agent", "", ""}, {"X-Other", "SEC_HHP_[TV]", ""},
	} {
		got := ""
		if p := all.ForHeaders(http.Header{http.CanonicalHeaderKey(tt.header): {tt.value}}); p != nil {
			got = p.ID
		}
		if got != tt.want {
			t.Errorf("%s: %s is %q, want %q", tt.header, tt.value, got, tt.want)
		}
	}
	if p := all.ForDescription(Description{Name: "TV", Maker: "Samsung Electronics", Model: "UE65"}); p != nil {
		t.Errorf("there's no evidence for %s from a description", p.ID)
	}
}

func TestOwnProfiles(t *testing.T) {
	dir := folder(t, map[string]string{
		"den.toml": `
name = "The one in the den"
first = "converted"
assumed_sound = ["aac"]
hdr = ["hlg"]
photos = ["png"]
[[match]]
maker = "ACME"
model = "one"
[[match]]
user_agent = "SEC_HHP_"
headers = { "x-kind" = "den" }
[[plays]]
container = "mp4"
video = ["hevc"]
audio = ["*"]
[video.hevc]
width = 1280
height = 720
frame_rate = 29.97
[audio.aac]
channels = 2
[subtitles]
shown = "yes"
announce = ["pv"]
[mime_types]
"video/x-matroska" = "video/x-other"
`,
		"broad.toml":   "name = 'Broad'\n[[match]]\nmaker = 'acme'\n",
		"samsung.toml": "name = 'My Samsung'\n[[match]]\nuser_agent = 'hhp'\n[subtitles]\nannounce = []\n",
		"default.toml": "name = 'My default'\n[mime_types]\n\"audio/flac\" = \"audio/x-flac\"\n",
		"notes.txt":    "not a profile", ".hidden.toml": "nor this",
	})
	all := LoadProfiles(dir, quiet)
	if p := all.Problems(); len(p) != 0 {
		t.Fatalf("problems: %+v", p)
	}
	den := all.ForDescription(Description{Maker: "Acme Ltd", Model: "Model One"})
	if den == nil || den.ID != "den" || !den.Own || den.Tested {
		t.Fatalf("got %+v", den)
	}
	want := playback.Capabilities{
		Containers: []playback.ContainerSupport{{Name: "mp4", Video: []string{"hevc"}, Audio: []string{"*"}}},
		Video:      map[string]playback.VideoLimits{"hevc": {Width: 1280, Height: 720, FrameRate: 29.97}},
		Audio:      map[string]playback.AudioLimits{"aac": {Channels: 2}},
		HDR:        []string{"hlg"}, Photos: []string{"png"}, Subtitles: playback.TextShown,
	}
	if !reflect.DeepEqual(den.Capabilities(), want) || !reflect.DeepEqual(den.Correct(playback.Capabilities{}), want) {
		t.Errorf("it plays %+v", den.Capabilities())
	}
	if den.First != Converted || den.MIMEType("video/x-matroska") != "video/x-other" || den.MIMEType("audio/flac") != "audio/x-flac" || len(den.Captions) != 1 {
		t.Errorf("got %+v", den)
	}
	if p := all.ForDescription(Description{Maker: "acme", Model: "two"}); p == nil || p.ID != "broad" {
		t.Errorf("another of theirs is %+v", p)
	} else if got := p.Correct(want); !reflect.DeepEqual(got, want) {
		t.Errorf("a profile that says nothing corrected it to %+v", got)
	}
	// Both parts of a match count, and the user's own come first, even if ours
	// says more.
	h := http.Header{"User-Agent": {"SEC_HHP_BD"}, "X-Kind": {"Den"}}
	if p := all.ForHeaders(h); p == nil || p.ID != "den" {
		t.Errorf("got %+v", p)
	}
	h.Del("X-Kind")
	if p := all.ForHeaders(h); p == nil || p.ID != "samsung" || len(p.Captions) != 0 || p.MIMEType("video/x-matroska") != "video/x-matroska" {
		t.Errorf("got %+v", p)
	}
	d := all.Default()
	if d.Name != "My default" || !reflect.DeepEqual(d.Capabilities(), Unknown().Capabilities()) || d.MIMEType("audio/flac") != "audio/x-flac" {
		t.Errorf("the default is %+v", d)
	}

	if err := os.Remove(filepath.Join(dir, "samsung.toml")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "den.toml"), []byte("oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	all.Reload()
	if all.Get("den") != nil || len(all.Problems()) != 1 || all.Get("samsung").Own {
		t.Errorf("after a change: %+v, %+v", all.Get("den"), all.Problems())
	}
}

func TestBrokenProfiles(t *testing.T) {
	const ok = "name = 'x'\n"
	for name, tt := range map[string]struct{ text, want string }{
		"not TOML":            {"name = 'x'\nname x", "line 2: "},
		"wrong kind":          {"name = 5", "name"},
		"no name":             {"", "it needs a name"},
		"unknown setting":     {ok + "frist = 'original'", "there's no setting called frist"},
		"unknown inside":      {ok + "[[plays]]\ncontainer='mp4'\nvideo=['h264']\nvidoe=['x']", "there's no setting called plays.vidoe"},
		"first":               {ok + "first = 'best'", "first must be suitable, original or converted"},
		"container":           {ok + "[[plays]]\ncontainer='matroska'\nvideo=['h264']", `no container called "matroska"; use one of`},
		"no codecs":           {ok + "[[plays]]\ncontainer='mp4'", "mp4: it needs codecs"},
		"codec":               {ok + "[[plays]]\ncontainer='mp4'\nvideo=['H.264']", `"H.264" can't be a codec`},
		"limits":              {ok + "[video.h264]\nwidth = -1", "can't be less than nothing"},
		"half a size":         {ok + "[video.h264]\nwidth = 1920", "both the width and the height"},
		"channels":            {ok + "[audio.aac]\nchannels = -2", "can't be less than nothing"},
		"hdr":                 {ok + "hdr = ['hdr11']", `hdr: there's no "hdr11"`},
		"photos":              {ok + "photos = ['jpg']", `photos: there's no "jpg"`},
		"subtitles":           {ok + "subtitles.shown = 'maybe'", "yes, no or unknown"},
		"announce":            {ok + "subtitles.announce = ['lg']", `subtitles.announce: there's no "lg"`},
		"type we don't send":  {ok + "[mime_types]\n'video/mkv' = 'video/x-mkv'", `no file is sent as "video/mkv"`},
		"not a type":          {ok + "[mime_types]\n'video/mp4' = \"video/mp4\\r\\nX: y\"", "isn't a type"},
		"empty match":         {ok + "[[match]]", "match 1: it asks for nothing"},
		"short match":         {ok + "[[match]]\nuser_agent = 'a'", "must have from 3 to 200 characters"},
		"empty header":        {ok + "[[match]]\nheaders = { X-A = '' }", "a header needs some text"},
		"bad header":          {ok + "[[match]]\nheaders = { 'X A' = 'abc' }", `"X A" can't be a header`},
		"two kinds of match":  {ok + "[[match]]\nuser_agent = 'abc'\nmaker = 'abc'", "give each a match of its own"},
		"several things":      {"first = 'x'", "\n"},
		"too large":           {ok + "evidence = '" + strings.Repeat("x", maxFile) + "'", "larger than 64 kB"},
		"a long name":         {"name = '" + strings.Repeat("x", 201) + "'", "at most 200 characters"},
		"binary":              {"\x00\xff\xfe", ""},
		"sound":               {ok + "assumed_sound = ['AAC!']", "can't be a codec"},
		"everything in lists": {ok + "assumed_sound = [" + strings.Repeat("'aac',", 65) + "]", "at most 64 codecs"},
	} {
		dir := folder(t, map[string]string{"broken.toml": tt.text, "good.toml": ok})
		all := LoadProfiles(dir, quiet)
		problems := all.Problems()
		if len(problems) != 1 || problems[0].File != "broken.toml" || !strings.Contains(problems[0].Error, tt.want) || problems[0].Error == "" {
			t.Errorf("%s: %+v", name, problems)
		}
		if all.Get("broken") != nil || all.Get("good") == nil || all.Get("samsung") == nil {
			t.Errorf("%s: it spoiled the others", name)
		}
	}

	dir := folder(t, map[string]string{"Bad Name.toml": ok, "default.toml": ok + "[[match]]\nmaker = 'abc'"})
	if err := os.Mkdir(filepath.Join(dir, "folder.toml"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("nowhere", filepath.Join(dir, "link.toml")); err != nil {
		t.Fatal(err)
	}
	all := LoadProfiles(dir, quiet)
	if len(all.Problems()) != 4 || all.Default().Own {
		t.Errorf("problems: %+v", all.Problems())
	}
	if runtime.GOOS == "windows" {
		return // it says that there's no folder, which is no problem
	}
	if all = LoadProfiles(filepath.Join(dir, "Bad Name.toml"), quiet); len(all.Problems()) != 1 || all.Default() == nil {
		t.Errorf("a file for a folder: %+v", all.Problems())
	}
}

// TestChromecasts checks which profile each model gets. The names are those that
// pychromecast lists.
func TestChromecasts(t *testing.T) {
	all := LoadProfiles("", quiet)
	for model, want := range map[string]string{
		"Chromecast": "chromecast", "Chromecast HD": "chromecast", "Chromecast Ultra": "chromecast-ultra", "Google Nest Hub": "nest-hub",
		"Google Nest Hub Max": "nest-hub-max", "Google TV Streamer": "google-tv-streamer", "Google Home Mini": DefaultID, "BRAVIA 4K GB": DefaultID,
	} {
		got := DefaultID
		if p := all.ForDescription(Description{Name: "Chromecast in the kitchen", Model: model}); p != nil {
			got = p.ID
		}
		if got != want {
			t.Errorf("%s: got %s, want %s", model, got, want)
		}
	}
}
