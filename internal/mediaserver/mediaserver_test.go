package mediaserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"flag"
	"fmt"
	"image/jpeg"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/library"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/probe"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/subtitle"
	"github.com/OMG-Software/OMGMedia/internal/testmedia"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
)

var update = flag.Bool("update", false, "write the golden files")

const testUUID = "00112233-4455-6677-8899-aabbccddeeff"

// sampleDir holds the generated media, which takes a while to make.
var sampleDir string

func TestMain(m *testing.M) {
	flag.Parse()
	dir, err := os.MkdirTemp("", "omgmedia-mediaserver-")
	if err != nil {
		panic(err)
	}
	sampleDir = filepath.Join(dir, "media")
	code := m.Run()
	if err := os.RemoveAll(dir); err != nil {
		panic(err)
	}
	os.Exit(code)
}

func samples(t *testing.T) string {
	t.Helper()
	if _, err := os.Stat(sampleDir); err != nil {
		if err := os.CopyFS(sampleDir, os.DirFS(testmedia.Dir(t))); err != nil {
			t.Fatal(err)
		}
	}
	return sampleDir
}

type fixture struct {
	*testing.T
	db     *store.Store
	server *Server
	http   *httptest.Server
	agent  string // the User-Agent, if not Go's
	book   *device.Book

	videos, music, photos store.Library
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(to), 0o755)
	}
	if err == nil {
		err = os.WriteFile(to, data, 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// converter returns one that's running, and checks that nothing is left of it
// at the end.
func converter(t *testing.T) *transcode.Manager {
	t.Helper()
	m, err := transcode.New(transcode.Config{
		FFmpeg: "ffmpeg", FFprobe: "ffprobe", Dir: filepath.Join(t.TempDir(), "transcode"), DiskLimit: 100 << 20, MaxJobs: 3,
		Encoder: transcode.Software, Log: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	started, done := make(chan struct{}), make(chan struct{})
	go func() { close(started); _ = m.Run(ctx); close(done) }()
	<-started
	t.Cleanup(func() {
		cancel()
		<-done
		if left, _ := os.ReadDir(m.Dir); len(left) > 0 {
			t.Errorf("left behind: %v", left)
		}
	})
	return m
}

// friends is a title that has to be escaped with care.
var friends = func() string {
	if runtime.GOOS == "windows" {
		return "Film & 'Friends'" // no name can have a " there
	}
	return `Film & "Friends"`
}()

// newFixture serves three shared libraries of real files.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	source, root := samples(t), t.TempDir()
	for from, to := range map[string]string{
		"h264-aac.mp4":     "videos/" + friends + " (2019).mp4",
		"h264-ac3.mkv":     "videos/Show/Season 1/Show S01E01 Pilot.mkv",
		"hevc-eac3.mkv":    "videos/Show/Season 1/Show S01E02.mkv",
		"tone.mp3":         "music/a/tone.mp3",
		"tone.flac":        "music/a/tone.flac",
		"tone.m4a":         "music/plain.m4a",
		"photo.jpg":        "photos/photo.jpg",
		"photo.png":        "photos/photo.png",
		"photo-turned.jpg": "photos/2024/turned.jpg",
	} {
		copyFile(t, filepath.Join(source, from), filepath.Join(root, to))
	}
	for name, text := range map[string]string{
		"Show S01E01 Pilot.fr.forced.srt": "1\n00:00:00,500 --> 00:00:01,000\n\xc9t\xe9 forc\xe9\n", // in Windows-1252
		"Show S01E01 Pilot.en.srt":        "1\n00:00:00,500 --> 00:00:01,000\nHello\n\n2\n00:00:01,500 --> 00:00:02,000\nA < b\n",
		"Show S01E01 Pilot.de.ass":        "[Events]\nFormat: Start, End, Text\nDialogue: 0:00:00.50,0:00:01.00,{\\i1}Hallo\n",
	} {
		if err := os.WriteFile(filepath.Join(root, "videos/Show/Season 1", name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f := &fixture{T: t, db: db}
	for kind, lib := range map[media.LibraryKind]*store.Library{media.Videos: &f.videos, media.Music: &f.music, media.Photos: &f.photos} {
		l, err := library.New("My "+string(kind), kind, filepath.Join(root, string(kind)), true)
		if err != nil {
			t.Fatal(err)
		}
		if *lib, err = db.AddLibrary(t.Context(), l); err != nil {
			t.Fatal(err)
		}
		f.scan(*lib)
	}
	cache, err := artwork.OpenCache(t.TempDir(), 10<<20, "ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	if f.book, err = device.OpenBook(t.Context(), db, device.LoadProfiles("", log), log); err != nil {
		t.Fatal(err)
	}
	f.server = New(Config{
		Visit:   f.book.Visit,
		Library: db.Shared(), Artwork: cache, Convert: converter(t), Subtitles: subtitles(t), UUID: testUUID, Name: "Test & server", Log: slog.New(slog.DiscardHandler),
	})
	f.http = httptest.NewServer(f.server.Handler())
	t.Cleanup(f.http.Close)
	return f
}

func (f *fixture) scan(lib store.Library) {
	f.Helper()
	s := library.Scanner{Store: f.db, Prober: probe.Prober{Program: "ffprobe"}, Log: slog.New(slog.DiscardHandler), Settle: -1}
	if _, err := s.Scan(f.Context(), lib, func(string) {}); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) share(lib store.Library, shared bool) {
	f.Helper()
	lib.DLNAVisible = shared
	if err := f.db.UpdateLibrary(f.Context(), lib); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) do(method, address, body string, header ...string) (*http.Response, string) {
	f.Helper()
	if strings.HasPrefix(address, "/") {
		address = f.http.URL + address
	}
	r, err := http.NewRequest(method, address, strings.NewReader(body))
	if err != nil {
		f.Fatal(err)
	}
	if f.agent != "" {
		r.Header.Set("User-Agent", f.agent)
	}
	for i := 0; i < len(header); i += 2 {
		if header[i] == "Host" {
			r.Host = header[i+1]
		} else {
			r.Header[header[i]] = []string{header[i+1]}
		}
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		f.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		f.Fatal(err)
	}
	return resp, string(data)
}

// call carries out an action. It returns the values that come back, or the
// error code.
func (f *fixture) call(service, action string, arguments ...string) (out map[string]string, code int) {
	f.Helper()
	kind := "urn:schemas-upnp-org:service:" + service + ":1"
	if service == "MediaReceiverRegistrar" {
		kind = "urn:microsoft.com:service:X_MS_MediaReceiverRegistrar:1"
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:%s xmlns:u="%s">`, action, kind)
	for i := 0; i < len(arguments); i += 2 {
		fmt.Fprintf(&b, "<%s>", arguments[i])
		if err := xml.EscapeText(&b, []byte(arguments[i+1])); err != nil {
			f.Fatal(err)
		}
		fmt.Fprintf(&b, "</%s>", arguments[i])
	}
	fmt.Fprintf(&b, `</u:%s></s:Body></s:Envelope>`, action)
	resp, body := f.do("POST", "/"+service+"/control", b.String(), "SOAPACTION", `"`+kind+"#"+action+`"`, "Content-Type", `text/xml; charset="utf-8"`)

	var answer struct {
		Body struct {
			Code    int `xml:"Fault>detail>UPnPError>errorCode"`
			Content struct {
				Values []struct {
					XMLName xml.Name
					Text    string `xml:",chardata"`
				} `xml:",any"`
			} `xml:",any"`
		}
	}
	if err := xml.Unmarshal([]byte(body), &answer); err != nil {
		f.Fatalf("%s: status %d: %v in %s", action, resp.StatusCode, err, body)
	}
	if (resp.StatusCode == 500) != (answer.Body.Code != 0) || (resp.StatusCode != 200 && resp.StatusCode != 500) {
		f.Fatalf("%s: status %d with %s", action, resp.StatusCode, body)
	}
	out = map[string]string{}
	for _, v := range answer.Body.Content.Values {
		out[v.XMLName.Local] = v.Text
	}
	return out, answer.Body.Code
}

type object struct {
	XMLName  xml.Name
	ID       string   `xml:"id,attr"`
	ParentID string   `xml:"parentID,attr"`
	Children int      `xml:"childCount,attr"`
	Title    string   `xml:"title"`
	Class    string   `xml:"class"`
	Album    string   `xml:"album"`
	Art      []string `xml:"albumArtURI"`
	Caption  []string `xml:"CaptionInfoEx"` // Samsung's
	Res      []struct {
		URL          string `xml:",chardata"`
		CaptionURL   string `xml:"subtitleFileUri,attr"` // PacketVideo's
		ProtocolInfo string `xml:"protocolInfo,attr"`
		Size         int64  `xml:"size,attr"`
		Resolution   string `xml:"resolution,attr"`
		Duration     string `xml:"duration,attr"`
	} `xml:"res"`
}

// original returns the address of the file as it is.
func (o object) original() string {
	for _, r := range o.Res {
		if strings.Contains(r.URL, "/media/") {
			return r.URL
		}
	}
	return ""
}

type result struct {
	objects []object
	total   int
	code    int
}

func (r result) titles() string {
	var all []string
	for _, o := range r.objects {
		all = append(all, o.Title)
	}
	return strings.Join(all, ", ")
}

func (r result) get(t testing.TB, title string) object {
	t.Helper()
	i := slices.IndexFunc(r.objects, func(o object) bool { return o.Title == title })
	if i < 0 {
		t.Fatalf("no %q in %q", title, r.titles())
	}
	return r.objects[i]
}

func (f *fixture) result(out map[string]string, code int) result {
	f.Helper()
	if code != 0 {
		return result{code: code}
	}
	var didl struct {
		Objects []object `xml:",any"`
	}
	if err := xml.Unmarshal([]byte(out["Result"]), &didl); err != nil {
		f.Fatalf("%v in %s", err, out["Result"])
	}
	if out["NumberReturned"] != strconv.Itoa(len(didl.Objects)) || out["UpdateID"] == "" {
		f.Errorf("said it returned %s of %d objects, update ID %q", out["NumberReturned"], len(didl.Objects), out["UpdateID"])
	}
	total, err := strconv.Atoi(out["TotalMatches"])
	if err != nil {
		f.Error(err)
	}
	return result{didl.Objects, total, 0}
}

func (f *fixture) browse(id, flag string, start, count int, sort string) result {
	f.Helper()
	return f.result(f.call("ContentDirectory", "Browse", "ObjectID", id, "BrowseFlag", flag, "Filter", "*",
		"StartingIndex", strconv.Itoa(start), "RequestedCount", strconv.Itoa(count), "SortCriteria", sort))
}

func (f *fixture) children(id string) result {
	f.Helper()
	return f.browse(id, browseChildren, 0, 0, "")
}

func (f *fixture) search(id, criteria string) result {
	f.Helper()
	return f.result(f.call("ContentDirectory", "Search", "ContainerID", id, "SearchCriteria", criteria, "Filter", "*",
		"StartingIndex", "0", "RequestedCount", "0", "SortCriteria", ""))
}

// walk visits everything below a container. It checks that each object says
// the same about itself as its container does.
func (f *fixture) walk(id string, visit func(object)) {
	f.Helper()
	for _, o := range f.children(id).objects {
		if o.ParentID != id {
			f.Errorf("%s is in %s but says it's in %s", o.ID, id, o.ParentID)
		}
		self := f.browse(o.ID, browseMetadata, 0, 1, "")
		if len(self.objects) != 1 || self.total != 1 || self.objects[0].Title != o.Title || self.objects[0].Class != o.Class ||
			self.objects[0].ID != o.ID || self.objects[0].Children != o.Children {
			f.Errorf("%s is listed as %+v but describes itself as %+v", o.ID, o, self)
		} else if home := f.children(self.objects[0].ParentID); !slices.ContainsFunc(home.objects, func(h object) bool { return h.ID == o.ID }) {
			f.Errorf("%s says it's in %s, which doesn't list it", o.ID, self.objects[0].ParentID)
		}
		visit(o)
		if o.XMLName.Local == "container" {
			if n := f.children(o.ID).total; n != o.Children {
				f.Errorf("%s says it holds %d but holds %d", o.ID, o.Children, n)
			}
			f.walk(o.ID, visit)
		}
	}
}

// subtitles returns a cache that's running.
func subtitles(t *testing.T) *subtitle.Cache {
	t.Helper()
	c, err := subtitle.OpenCache(t.TempDir(), 1<<20, "ffmpeg", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return c
}

func TestDescriptions(t *testing.T) {
	f := newFixture(t)
	_, description := f.do("GET", "/device.xml", "")
	var root struct {
		Device struct {
			Icons    []string `xml:"iconList>icon>url"`
			Services []struct {
				Description string `xml:"SCPDURL"`
				Control     string `xml:"controlURL"`
			} `xml:"serviceList>service"`
		} `xml:"device"`
	}
	if err := xml.Unmarshal([]byte(description), &root); err != nil {
		t.Fatal(err)
	}
	documents := map[string]string{"device.xml": description}
	for _, s := range root.Device.Services {
		_, text := f.do("GET", s.Description, "")
		documents[strings.Split(s.Description, "/")[1]+".xml"] = text
		if resp, _ := f.do("POST", s.Control, "x"); resp.StatusCode != 400 {
			t.Errorf("%s: status %d", s.Control, resp.StatusCode)
		}
	}
	for _, icon := range root.Device.Icons {
		if resp, data := f.do("GET", icon, ""); resp.StatusCode != 200 || http.DetectContentType([]byte(data)) != resp.Header.Get("Content-Type") {
			t.Errorf("%s: status %d", icon, resp.StatusCode)
		}
	}
	if len(documents) != 4 || len(root.Device.Icons) != 4 {
		t.Fatalf("found %d documents and %d icons", len(documents), len(root.Device.Icons))
	}
	for name, text := range documents {
		text = strings.ReplaceAll(text, "><", ">\n<") + "\n"
		path := filepath.Join("testdata", name)
		if *update {
			if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if text != string(want) {
			t.Errorf("%s differs. If that's right, run the test with -update.\n%s", name, text)
		}
	}
}

func TestBrowse(t *testing.T) {
	f := newFixture(t)
	root := f.children("0")
	if len(root.objects) != 3 || root.total != 3 {
		t.Fatalf("the root holds %+v", root)
	}
	if self := f.browse("0", browseMetadata, 0, 0, "").objects[0]; self.ID != "0" || self.ParentID != "-1" || self.Title != "Test & server" || self.Children != 3 {
		t.Errorf("the root is %+v", self)
	}
	seen := map[string]object{}
	f.walk("0", func(o object) { seen[o.ID] = o })
	items := 0
	for _, o := range seen {
		if o.XMLName.Local == "item" {
			items++
		}
	}
	if items != 9 {
		t.Errorf("found %d different items", items)
	}

	videos := objectID{'l', f.videos.ID, ""}.String()
	if got := f.children(videos).titles(); got != "All videos, Series, Folders" {
		t.Errorf("videos holds %s", got)
	}
	if got := f.children(videos + "-all").titles(); !strings.Contains(got, friends) {
		t.Errorf("all videos are %s", got)
	}
	series := f.children(videos+"-series").get(t, "Show")
	season := f.children(series.ID).get(t, "Season 1")
	if got := f.children(season.ID).titles(); got != "Pilot, Episode 2" {
		t.Errorf("the season holds %s", got)
	}
	if got := f.children(objectID{'l', f.music.ID, ""}.String()).titles(); got != "Artists, Albums, All songs, Folders" {
		t.Errorf("music holds %s", got)
	}
	if got := f.children(objectID{'l', f.photos.ID, ""}.String()).titles(); got != "By date, All photos and videos, Folders" {
		t.Errorf("photos holds %s", got)
	}
}

func TestBrowsePagesAndSorting(t *testing.T) {
	f := newFixture(t)
	all := objectID{'l', f.videos.ID, everything}.String()
	film := friends
	for _, tt := range []struct {
		id           string
		start, count int
		sort, want   string
		total        int
	}{
		{all, 0, 0, "+dc:title", "Episode 2, " + film + ", Pilot", 3},
		{all, 0, 2, "-dc:title", "Pilot, " + film, 3},
		{all, 2, 2, "dc:title", "Pilot", 3},
		{all, 3, 2, "+dc:title", "", 3},
		{all, 4294967295, 4294967295, "", "", 3},
		{all, 0, 1, "-dc:date,+dc:title", film, 3},
		{"0", 0, 0, "+dc:title", "My music, My photos, My videos", 3},
		{"0", 0, 2, "-dc:title", "My videos, My photos", 3},
		{"0", 1, 1, "+dc:title", "My photos", 3},
		{"0", 7, 1, "", "", 3},
	} {
		got := f.browse(tt.id, browseChildren, tt.start, tt.count, tt.sort)
		if got.titles() != tt.want || got.total != tt.total {
			t.Errorf("%+v: got %s of %d", tt, got.titles(), got.total)
		}
	}
}

func TestBrowseErrors(t *testing.T) {
	f := newFixture(t)
	item := f.children(objectID{'l', f.videos.ID, everything}.String()).objects[0].ID
	for _, tt := range []struct {
		id, flag, sort string
		want           int
	}{
		{"", browseMetadata, "", 701}, {"nonsense", browseMetadata, "", 701}, {"c99999", browseMetadata, "", 701}, {"i99999", browseMetadata, "", 701},
		{"l99", browseMetadata, "", 701}, {"c99999", browseChildren, "", 701}, {"i99999", browseChildren, "", 701}, {"l99", browseChildren, "", 701},
		{"l99-all", browseChildren, "", 701}, {"l1-nothing", browseChildren, "", 701}, {"l1-nothing", browseMetadata, "", 701}, {"c1-all", browseChildren, "", 701},
		{"l01", browseChildren, "", 701}, {"l-1", browseChildren, "", 701}, {"x1", browseChildren, "", 701}, {"i99999999999999999999", browseMetadata, "", 701},
		{"../../etc/passwd", browseMetadata, "", 701}, {"1' OR '1'='1", browseChildren, "", 701}, {"é", browseChildren, "", 701},
		{item, browseChildren, "", 710}, {"0", "BrowseEverything", "", 402}, {"0", browseChildren, "+upnp:genre", 709}, {"0", browseChildren, "+", 709},
	} {
		if got := f.browse(tt.id, tt.flag, 0, 0, tt.sort); got.code != tt.want {
			t.Errorf("%+v: got %d %+v", tt, got.code, got)
		}
	}
	if _, code := f.call("ContentDirectory", "DestroyObject", "ObjectID", item); code != 401 {
		t.Errorf("an action we don't have gave %d", code)
	}
	if _, code := f.call("ContentDirectory", "Browse", "ObjectID", "0"); code != 402 {
		t.Errorf("missing arguments gave %d", code)
	}
}

func TestEmptyViewsStillOpen(t *testing.T) {
	f := newFixture(t)
	root := f.videos.Root
	if err := os.RemoveAll(filepath.Join(root, "Show")); err != nil {
		t.Fatal(err)
	}
	f.scan(f.videos)
	id := objectID{'l', f.videos.ID, ""}.String()
	if got := f.children(id).titles(); got != "All videos, Folders" {
		t.Errorf("got %s", got)
	}
	// A TV may still be showing it.
	if got := f.children(id + "-series"); got.code != 0 || got.total != 0 {
		t.Errorf("got %+v", got)
	}
	if got := f.browse(id+"-series", browseMetadata, 0, 0, ""); got.titles() != "Series" {
		t.Errorf("got %+v", got)
	}
}

func TestSearch(t *testing.T) {
	f := newFixture(t)
	music := objectID{'l', f.music.ID, ""}.String()
	songs := f.children(music + "-all")
	tagged := songs.objects[slices.IndexFunc(songs.objects, func(o object) bool { return o.Album != "" })]
	folder := f.children(f.children(objectID{'l', f.videos.ID, ""}.String()).get(t, "Folders").ID).get(t, "Show")
	for _, tt := range []struct {
		id, criteria string
		total, code  int
	}{
		{"0", `upnp:class derivedfrom "object.item"`, 9, 0},
		{"0", `upnp:class derivedfrom "object.item.videoItem"`, 3, 0},
		{"0", `(upnp:class derivedfrom "object.item.audioItem") and (@refID exists false)`, 3, 0},
		{"0", `upnp:class derivedfrom "object.item.audioItem" and @refID exists true`, 0, 0},
		{"0", `upnp:class = "object.item.imageItem.photo"`, 3, 0},
		{"0", `upnp:class = "object.item.imageItem"`, 0, 0},
		{"0", `upnp:class derivedfrom "object.item" and dc:title contains "PILOT"`, 1, 0},
		{"0", "\tdc:title\n=\"" + strings.ReplaceAll(strings.ToLower(friends), `"`, `\"`) + `"`, 1, 0},
		{"0", `dc:title = "Pilot" or dc:title = "Episode 2" and upnp:class = "nothing"`, 1, 0}, // "and" comes first
		{"0", `(dc:title = "Pilot" or dc:title = "Episode 2") and upnp:class derivedfrom "object.item"`, 2, 0},
		{"0", `upnp:class derivedfrom "object.item" and upnp:album = "` + tagged.Album + `"`, 2, 0},
		{"0", `upnp:genre = "Rock"`, 0, 0},
		{"0", `upnp:class derivedfrom "object.container.album.musicAlbum"`, 1, 0},
		{music, `upnp:class derivedfrom "object.item"`, 3, 0},
		{music + "-all", `*`, 3, 0},
		{music, `upnp:class derivedfrom "object.item.videoItem"`, 0, 0},
		{folder.ID, `upnp:class derivedfrom "object.item"`, 2, 0},

		{"c99999", `*`, 0, 710}, {"i1", `*`, 0, 710}, {"l99", `*`, 0, 710}, {"l1-nothing", "*", 0, 710}, {"?", "*", 0, 710},
		{"0", `dc:title`, 0, 708}, {"0", `dc:title contains`, 0, 708}, {"0", `dc:title contains love`, 0, 708}, {"0", `dc:title contains "love`, 0, 708},
		{"0", `dc:title like "love"`, 0, 708}, {"0", `(dc:title = "a"`, 0, 708}, {"0", `dc:title = "a")`, 0, 708}, {"0", `dc:title = "a" and`, 0, 708},
		{"0", `dc:title = "a" ""`, 0, 708}, {"0", `dc:title exists "true"x`, 0, 708}, {"0", `dc:title exists maybe`, 0, 708}, {"0", `"dc:title" = "a"`, 0, 708},
		{"0", `res@size > "5"`, 0, 708}, {"0", `@id = "0"`, 0, 708}, {"0", `* and *`, 0, 708},
		{"0", strings.Repeat("(", 1000), 0, 708}, {"0", strings.Repeat(`dc:title = "a" or `, 60) + `dc:title = "a"`, 0, 708},
		{"0", `dc:title = "` + strings.Repeat("a", maxCriteria) + `"`, 0, 708},
	} {
		got := f.search(tt.id, tt.criteria)
		if got.total != tt.total || got.code != tt.code || len(got.objects) != tt.total {
			t.Errorf("%s in %s: got %d (%s), error %d; want %d, %d", tt.criteria, tt.id, got.total, got.titles(), got.code, tt.total, tt.code)
		}
	}
	// What's found says where it belongs.
	pilot := f.search("0", `dc:title = "Pilot"`).get(t, "Pilot")
	if home := f.children(pilot.ParentID); home.get(t, "Pilot").ID != pilot.ID {
		t.Errorf("it isn't in %s", pilot.ParentID)
	}
}

func TestCapabilities(t *testing.T) {
	f := newFixture(t)
	for _, tt := range []struct{ service, action, out, want string }{
		{"ContentDirectory", "GetSortCapabilities", "SortCaps", "dc:title"},
		{"ContentDirectory", "GetSearchCapabilities", "SearchCaps", "upnp:class"},
		{"ConnectionManager", "GetProtocolInfo", "Source", "http-get:*:video/x-matroska:*"},
		{"ConnectionManager", "GetCurrentConnectionIDs", "ConnectionIDs", "0"},
	} {
		out, code := f.call(tt.service, tt.action)
		if code != 0 || !strings.Contains(out[tt.out], tt.want) {
			t.Errorf("%s: %d, %v", tt.action, code, out)
		}
	}
	// Everything they claim has to work.
	for _, p := range sortable {
		if got := f.browse(objectID{'l', f.music.ID, everything}.String(), browseChildren, 0, 0, "-"+p); got.total != 3 {
			t.Errorf("sorting by %s: %+v", p, got)
		}
	}
	for _, p := range searchable {
		if got := f.search("0", p+` exists true or `+p+` = "x"`); got.code != 0 {
			t.Errorf("searching by %s: %+v", p, got)
		}
	}
	out, code := f.call("ConnectionManager", "GetCurrentConnectionInfo", "ConnectionID", "0")
	if code != 0 || out["Direction"] != "Output" || out["RcsID"] != "-1" {
		t.Errorf("%d, %v", code, out)
	}
	if _, code := f.call("ConnectionManager", "GetCurrentConnectionInfo", "ConnectionID", "5"); code != 706 {
		t.Errorf("an unknown connection gave %d", code)
	}
	for _, action := range []string{"IsAuthorized", "IsValidated"} {
		if out, code := f.call("MediaReceiverRegistrar", action, "DeviceID", ""); code != 0 || out["Result"] != "1" {
			t.Errorf("%s: %d, %v", action, code, out)
		}
	}
}

// TestProtocolInfoIsHonest checks that what's sent is what was advertised.
func TestProtocolInfoIsHonest(t *testing.T) {
	f := newFixture(t)
	source, _ := f.call("ConnectionManager", "GetProtocolInfo")
	formats := strings.Split(source["Source"], ",")
	names := map[string]string{}
	f.walk("0", func(o object) {
		for _, u := range o.Art {
			if resp, _ := f.do("GET", u, ""); resp.StatusCode != 200 && o.XMLName.Local == "item" {
				t.Errorf("%s: status %d", u, resp.StatusCode)
			}
		}
		for _, res := range o.Res {
			parts := strings.SplitN(res.ProtocolInfo, ":", 4)
			if strings.Contains(res.URL, subtitlePath) {
				resp, body := f.do("GET", res.URL, "")
				if res.ProtocolInfo != "http-get:*:text/srt:*" || !slices.Contains(formats, res.ProtocolInfo) || resp.Header.Get("Content-Type") != parts[2] || !strings.Contains(body, " --> ") {
					t.Errorf("%s is listed as %s and sent as %v: %q", res.URL, res.ProtocolInfo, resp.Header, body)
				}
				continue
			}
			resp, body := f.do("GET", res.URL, "", "getcontentFeatures.dlna.org", "1")
			if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != parts[2] || resp.Header.Get("Contentfeatures.dlna.org") != parts[3] {
				t.Errorf("%s: status %d, headers %v, but it was listed as %s", res.URL, resp.StatusCode, resp.Header, res.ProtocolInfo)
			}
			if res.Size != 0 && res.Size != int64(len(body)) {
				t.Errorf("%s has %d bytes, not %d", res.URL, len(body), res.Size)
			}
			profile, _, _ := strings.Cut(strings.TrimPrefix(parts[3], "DLNA.ORG_PN="), ";")
			known := "http-get:*:" + parts[2] + ":"
			if !slices.Contains(formats, known+"*") || (strings.HasPrefix(parts[3], "DLNA.ORG_PN") && !slices.Contains(formats, known+"DLNA.ORG_PN="+profile)) {
				t.Errorf("GetProtocolInfo doesn't list %s", res.ProtocolInfo)
			}
			if strings.Contains(res.URL, "/converted/") {
				if parts[3] != "DLNA.ORG_OP=10;DLNA.ORG_CI=1;DLNA.ORG_FLAGS=01700000000000000000000000000000" || res.Size != 0 || resp.ContentLength >= 0 {
					t.Errorf("%s is listed as %+v and sent with %v", res.URL, res, resp.Header)
				}
			} else if res.URL == o.original() {
				names[filepath.Ext(res.URL)] = parts[3][:strings.Index(parts[3], ";")]
			}
			if size, ok := sizes[profile]; ok {
				config, err := jpeg.DecodeConfig(strings.NewReader(body))
				if err != nil || config.Width > size.Width || config.Height > size.Height {
					t.Errorf("%s is %dx%d, %v, which isn't %s", res.URL, config.Width, config.Height, err, profile)
				}
			}
		}
	})
	want := map[string]string{
		".mp4": "DLNA.ORG_OP=01", ".mkv": "DLNA.ORG_OP=01", ".flac": "DLNA.ORG_OP=01", // nothing is proved
		".mp3": "DLNA.ORG_PN=MP3", ".m4a": "DLNA.ORG_PN=AAC_ISO_320", ".jpg": "DLNA.ORG_PN=JPEG_LRG", ".png": "DLNA.ORG_PN=PNG_LRG",
	}
	if fmt.Sprint(names) != fmt.Sprint(want) {
		t.Errorf("got  %v\nwant %v", names, want)
	}
}

func TestPlaying(t *testing.T) {
	f := newFixture(t)
	film := f.children(objectID{'l', f.videos.ID, everything}.String()).objects[0]
	photo := f.children(objectID{'l', f.photos.ID, everything}.String()).objects[0]
	_, whole := f.do("GET", film.original(), "")
	last := len(whole) - 1

	resp, body := f.do("GET", film.original(), "", "Range", "bytes=100-199")
	if resp.StatusCode != 206 || body != whole[100:200] || resp.Header.Get("Content-Range") != fmt.Sprintf("bytes 100-199/%d", len(whole)) {
		t.Errorf("a range: status %d, %d bytes, %v", resp.StatusCode, len(body), resp.Header)
	}
	const mode, features, seek, speed = "transferMode.dlna.org", "getcontentFeatures.dlna.org", "TimeSeekRange.dlna.org", "PlaySpeed.dlna.org"
	for _, tt := range []struct {
		method, url string
		header      []string
		status      int
		mode        string
	}{
		{"HEAD", film.original(), nil, 200, "Streaming"},
		{"GET", film.original(), []string{mode, "Streaming"}, 200, "Streaming"},
		{"GET", film.original(), []string{mode, "Background"}, 200, "Background"},
		{"GET", film.original(), []string{mode, "Interactive"}, 406, ""},
		{"GET", film.original(), []string{mode, "Teleport"}, 406, ""},
		{"GET", film.original(), []string{features, "2"}, 400, ""},
		{"GET", film.original(), []string{seek, "npt=10.0-"}, 406, ""},
		{"GET", film.original(), []string{speed, "speed=2"}, 406, ""},
		{"GET", film.original(), []string{seek, "npt=0.0-", "Range", "bytes=0-"}, 206, "Streaming"},
		{"GET", film.original(), []string{"Range", fmt.Sprintf("bytes=%d-", last+1)}, 416, "Streaming"},
		{"GET", photo.Res[0].URL, nil, 200, "Interactive"},
		{"GET", photo.Res[0].URL, []string{mode, "Streaming"}, 406, ""},
		{"GET", photo.Res[1].URL, []string{mode, "Interactive"}, 200, "Interactive"},
		{"HEAD", photo.Res[1].URL, []string{mode, "Background"}, 200, "Background"},
		{"POST", film.original(), nil, 405, ""},
		{"GET", "/media/i99999.mp4", nil, 404, ""},
		{"GET", "/media/c1.mp4", nil, 404, ""},
		{"GET", "/media/..%2f..%2fetc%2fpasswd", nil, 404, ""},
		{"GET", "/art/JPEG_TN/l1.jpg", nil, 404, ""},
		{"GET", "/art/HUGE/" + film.ID + ".jpg", nil, 404, ""},
		{"GET", "/", nil, 404, ""},
	} {
		resp, body := f.do(tt.method, tt.url, "", tt.header...)
		if resp.StatusCode != tt.status || resp.Header.Get("Transfermode.dlna.org") != tt.mode {
			t.Errorf("%s %s %v: status %d, headers %v", tt.method, tt.url, tt.header, resp.StatusCode, resp.Header)
		}
		if tt.method == "HEAD" && (body != "" || resp.ContentLength <= 0) {
			t.Errorf("HEAD %s: %d bytes, Content-Length %d", tt.url, len(body), resp.ContentLength)
		}
	}
}

// raw sends a request as it is, and returns the head of the answer.
func (f *fixture) raw(request string) string {
	f.Helper()
	c, err := net.Dial("tcp", f.http.Listener.Addr().String())
	if err != nil {
		f.Fatal(err)
	}
	defer c.Close()
	if _, err := io.WriteString(c, request); err != nil {
		f.Fatal(err)
	}
	var head strings.Builder
	in := bufio.NewReader(c)
	for !strings.HasSuffix(head.String(), "\r\n\r\n") {
		line, err := in.ReadString('\n')
		head.WriteString(line)
		if err != nil {
			f.Fatalf("%v after %q", err, head.String())
		}
	}
	return head.String()
}

// TestHeadersOnTheWire uses a plain connection, as Go's client tidies up the
// case of names, which is just what matters here.
func TestHeadersOnTheWire(t *testing.T) {
	f := newFixture(t)
	song := f.children(objectID{'l', f.music.ID, ""}.String() + "-all").objects[0]
	u, err := url.Parse(song.Res[0].URL)
	if err != nil {
		t.Fatal(err)
	}
	host := f.http.Listener.Addr().String()
	converted, err := url.Parse(f.children(objectID{'l', f.videos.ID, everything}.String()).get(t, "Pilot").Res[1].URL)
	if err != nil {
		t.Fatal(err)
	}
	const subscribe = "SUBSCRIBE /ContentDirectory/events HTTP/1.1\r\nHost: x\r\nCALLBACK: <http://127.0.0.1:9/>\r\nNT: upnp:event\r\n\r\n"
	for _, tt := range []struct {
		request string
		want    []string
	}{
		{"GET " + u.Path + " HTTP/1.1\r\nHost: " + host + "\r\ngetcontentFeatures.dlna.org: 1\r\nRange: bytes=0-9\r\n\r\n",
			[]string{"HTTP/1.1 206 ", "contentFeatures.dlna.org: DLNA.ORG_", "transferMode.dlna.org: Streaming\r\n", "Content-Length: 10\r\n", "Accept-Ranges: bytes\r\n"}},
		{"GET " + u.Path + " HTTP/1.0\r\n\r\n", // no Host, as old devices may do
			[]string{"HTTP/1.0 200 ", "contentFeatures.dlna.org: ", "Content-Length: "}},
		{"HEAD " + converted.Path + " HTTP/1.1\r\nHost: " + host + "\r\nTimeSeekRange.dlna.org: npt=0.5-\r\n\r\n", // DLNA wants these names just so
			[]string{"HTTP/1.1 206 ", "contentFeatures.dlna.org: DLNA.ORG_OP=10;DLNA.ORG_CI=1;", "transferMode.dlna.org: Streaming\r\n", "TimeSeekRange.dlna.org: npt=0:00:00.500-/*\r\n", "Accept-Ranges: none\r\n"}},
		{"GET /device.xml HTTP/1.1\r\nHost: " + host + "\r\n\r\n",
			[]string{"HTTP/1.1 200 ", "EXT: \r\n", "Content-Type: text/xml; charset=\"utf-8\"\r\n", "Server: ", " UPnP/1.0 ", "Content-Length: "}},
		{strings.Replace(subscribe, "Host: x", "Host: "+host, 1), []string{"HTTP/1.1 503 "}}, // as Run isn't running
	} {
		head := f.raw(tt.request)
		for _, want := range tt.want {
			if !strings.Contains(head, want) {
				t.Errorf("%q isn't in the answer to %q:\n%s", want, tt.request, head)
			}
		}
		for _, never := range []string{"Access-Control", "Transfer-Encoding: chunked", "Set-Cookie"} {
			if strings.Contains(head, never) {
				t.Errorf("%s in the answer to %q:\n%s", never, tt.request, head)
			}
		}
	}
}

func TestPrivateLibraries(t *testing.T) {
	f := newFixture(t)
	private := objectID{'l', f.photos.ID, ""}.String()
	// Remember every address in the library while it's shared.
	ids, addresses := []string{private}, []string{}
	collect := func(o object) {
		ids = append(ids, o.ID)
		for _, r := range o.Res {
			addresses = append(addresses, r.URL)
		}
		addresses = append(addresses, o.Art...)
	}
	f.walk(private, collect)
	if len(ids) < 10 || len(addresses) < 10 {
		t.Fatalf("only found %d objects and %d addresses", len(ids), len(addresses))
	}
	before, _ := f.call("ContentDirectory", "GetSystemUpdateID")
	f.share(f.photos, false)
	after, _ := f.call("ContentDirectory", "GetSystemUpdateID")
	if before["Id"] == after["Id"] {
		t.Error("devices weren't told")
	}

	for _, id := range ids {
		for _, flag := range []string{browseMetadata, browseChildren} {
			if got := f.browse(id, flag, 0, 0, ""); got.code != 701 {
				t.Errorf("%s of %s: %d %+v", flag, id, got.code, got.objects)
			}
		}
		if got := f.search(id, "*"); got.code != 710 {
			t.Errorf("searching %s: %d %+v", id, got.code, got.objects)
		}
	}
	for _, a := range addresses {
		for _, method := range []string{"GET", "HEAD"} {
			if resp, _ := f.do(method, a, ""); resp.StatusCode != 404 {
				t.Errorf("%s %s: status %d", method, a, resp.StatusCode)
			}
		}
	}
	if got := f.search("0", `upnp:class derivedfrom "object.item.imageItem" or dc:title contains "photo"`); got.total != 0 {
		t.Errorf("search found %s", got.titles())
	}
	if got := f.children("0").titles(); strings.Contains(got, "photos") {
		t.Errorf("the root holds %s", got)
	}
	// Guess every ID there could be.
	for i := range 60 {
		for _, what := range "lci" {
			got := f.browse(string(what)+strconv.Itoa(i), browseMetadata, 0, 0, "")
			if len(got.objects) == 1 && slices.Contains(ids, got.objects[0].ID) {
				t.Errorf("guessed %+v", got.objects[0])
			}
		}
	}
	f.share(f.photos, true)
	if got := f.children(private); got.total != 3 {
		t.Errorf("shared again: %+v", got)
	}
}

// TestCasting is about files that a user plays on a device. Those can be from
// a library that isn't shared.
func TestCasting(t *testing.T) {
	f := newFixture(t)
	f.share(f.videos, false)
	f.share(f.music, false)
	var log bytes.Buffer
	const film, song, converted = "FILMSECRET", "SONGSECRET", "CONVERTEDSECRET"
	paths := map[string]string{film: "videos/Film", song: "music/a/tone.mp3", converted: "videos/Film"}
	server := New(Config{
		Library: f.db.Shared(), Artwork: f.server.Artwork, UUID: testUUID, Name: "x", Log: slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Convert: f.server.Convert, Subtitles: f.server.Subtitles,
		Cast: func(ctx context.Context, token string) (Cast, error) {
			for _, lib := range []store.Library{f.videos, f.music} {
				items, _, err := f.db.Items(ctx, lib.ID, store.Page{})
				if err != nil {
					return Cast{}, err
				}
				for _, i := range items {
					file, info, err := f.db.ItemFile(ctx, i.ID)
					if err == nil && paths[token] != "" && strings.HasPrefix(string(lib.Kind)+"/"+file.Path, paths[token]) {
						c := Cast{ID: "1", Device: "TV", Item: i, Library: lib, File: file, Info: info}
						if token == converted {
							plan := playback.Decide(playback.Media{Kind: media.Video, Container: media.MP4, Info: info}, device.Unknown().Capabilities(),
								playback.Preferences{Outputs: []string{media.MPEGTS}, Failed: true})
							c.Plan, c.Start = &plan, time.Second
						}
						return c, nil
					}
				}
			}
			return Cast{}, store.ErrNotFound
		},
		Notify: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusPreconditionFailed) }),
	})
	f.http.Close()
	f.http = httptest.NewServer(server.Handler())
	t.Cleanup(f.http.Close)

	resp, _ := f.do("GET", "/cast/"+film+"/media.mp4", "", "getcontentFeatures.dlna.org", "1", "Range", "bytes=0-9")
	if resp.StatusCode != 206 || resp.ContentLength != 10 || resp.Header.Get("Content-Type") != "video/mp4" ||
		resp.Header.Get("transferMode.dlna.org") != "Streaming" || !strings.Contains(resp.Header.Get("contentFeatures.dlna.org"), "DLNA.ORG_OP=01") {
		t.Errorf("film: status %d, %v", resp.StatusCode, resp.Header)
	}
	for path, want := range map[string]int{
		film + "/art.jpg": 200, song + "/media.mp3": 200, song + "/media.mp4": 404, film + "/media": 404, film + "/": 404, film: 404,
		converted + "/converted.ts": 200, converted + "/media.mp4": 404, converted + "/converted.mp4": 404, film + "/converted.ts": 404,
		film + "/other": 404, "guess/media.mp4": 404, "guess/art.jpg": 404, film + "/../media.mp4": 404, film + "/media.mp4/x": 404,
	} {
		for _, method := range []string{"GET", "HEAD"} {
			if resp, _ := f.do(method, "/cast/"+path, ""); resp.StatusCode != want {
				t.Errorf("%s %s: status %d, want %d", method, path, resp.StatusCode, want)
			}
		}
	}
	resp, body := f.do("GET", "/cast/"+converted+"/converted.ts", "", "getcontentFeatures.dlna.org", "1", "Range", "bytes=0-")
	codecs, length := contains(t, body)
	if resp.StatusCode != 200 || resp.ContentLength >= 0 || resp.Header.Get("contentFeatures.dlna.org") != "DLNA.ORG_OP=10;DLNA.ORG_CI=1;DLNA.ORG_FLAGS=01700000000000000000000000000000" ||
		codecs != "h264 aac" || length > 2.5 {
		t.Errorf("converted: status %d, %v, %s, %.1f seconds", resp.StatusCode, resp.Header, codecs, length)
	}
	if jobs := f.server.Convert.List(); len(jobs) != 1 || jobs[0].For[0] != "TV" {
		t.Errorf("converting %+v", jobs)
	}
	if resp, _ := f.do("POST", "/cast/"+film+"/media.mp4", ""); resp.StatusCode != 405 {
		t.Errorf("POST: status %d", resp.StatusCode)
	}
	if resp, _ := f.do("NOTIFY", "/notify/EVENTSECRET", ""); resp.StatusCode != 412 {
		t.Errorf("NOTIFY: status %d", resp.StatusCode)
	}
	f.do("GET", "//cast/"+film+"/media.mp4", "")
	if strings.Contains(log.String(), "SECRET") || !strings.Contains(log.String(), "/cast/.../media.mp4") {
		t.Errorf("logged %s", log.String())
	}
}

func TestOnlyForTheLocalNetwork(t *testing.T) {
	f := newFixture(t)
	for _, tt := range []struct {
		from, host string
		want       int
	}{
		{"192.168.1.20:5000", "192.168.1.5:8200", 200}, {"192.168.1.20:5000", "", 200}, {"127.0.0.1:5000", "localhost:8200", 200},
		{"[fe80::1%eth0]:5000", "[fe80::2]:8200", 200},
		{"203.0.113.9:5000", "192.168.1.5:8200", 403}, {"[2001:db8::1]:5000", "192.168.1.5:8200", 403}, {"nonsense", "192.168.1.5:8200", 403},
		{"192.168.1.20:5000", "evil.example:8200", 421}, // DNS rebinding
	} {
		for _, path := range []string{"/device.xml", "/icons/48.png"} {
			r := httptest.NewRequest("GET", path, nil)
			r.RemoteAddr, r.Host = tt.from, tt.host
			w := httptest.NewRecorder()
			f.server.Handler().ServeHTTP(w, r)
			if w.Code != tt.want {
				t.Errorf("%s from %s to %q: status %d, want %d", path, tt.from, tt.host, w.Code, tt.want)
			}
		}
	}
	for _, path := range []string{"/api/v1/libraries", "/api/v1/setup", "/healthz", "/index.html", "/rest/ping", "/rest/getOpenSubsonicExtensions.view", "//rest/ping"} {
		if resp, _ := f.do("GET", path, ""); resp.StatusCode != 404 {
			t.Errorf("%s: status %d", path, resp.StatusCode)
		}
	}
}

// TestEvents subscribes with a real connection, then changes a library.
func TestEvents(t *testing.T) {
	f := newFixture(t)
	events := make(chan string, 10)
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_, value, _ := bytes.Cut(body, []byte("<SystemUpdateID>"))
		value, _, _ = bytes.Cut(value, []byte("<"))
		events <- r.Method + " " + r.Header.Get("Seq") + " " + string(value)
	}))
	defer device.Close()
	stopped := make(chan error)
	ctx, stop := context.WithCancel(t.Context())
	go func() { stopped <- f.server.Run(ctx) }()
	for status := 0; status != 200; { // until it's running
		resp, _ := f.do("SUBSCRIBE", "/ContentDirectory/events", "", "CALLBACK", "<"+device.URL+"/>", "NT", "upnp:event")
		status = resp.StatusCode
	}

	now, _ := f.call("ContentDirectory", "GetSystemUpdateID")
	if got := <-events; got != "NOTIFY 0 "+now["Id"] {
		t.Errorf("the first event was %q", got)
	}
	f.share(f.music, false)
	now, _ = f.call("ContentDirectory", "GetSystemUpdateID")
	for got := range events { // one may come from before the change
		if strings.HasSuffix(got, " "+now["Id"]) {
			break
		}
	}
	stop()
	if err := <-stopped; err != nil {
		t.Error(err)
	}
}

// TestCapturedRequests replays what other programs really sent.
func TestCapturedRequests(t *testing.T) {
	f := newFixture(t)
	ctx, stop := context.WithCancel(t.Context())
	stopped := make(chan error)
	go func() { stopped <- f.server.Run(ctx) }()
	defer func() { stop(); <-stopped }()
	film := f.children(objectID{'l', f.videos.ID, everything}.String()).objects[0]
	u, err := url.Parse(film.original())
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"gupnp-description": "HTTP/1.1 200 ", "gupnp-browse": "HTTP/1.1 200 ", "gupnp-subscribe": "HTTP/1.1 200 ",
		"ffmpeg-play": "HTTP/1.1 206 ", "gstreamer-play": "HTTP/1.1 200 ",
	} {
		request, err := os.ReadFile(filepath.Join("testdata", "captures", name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		head := f.raw(strings.Replace(string(request), "/media/i10.mp4", u.Path, 1))
		for strings.HasPrefix(head, "HTTP/1.1 503 ") { // Run hasn't got going yet
			head = f.raw(string(request))
		}
		if !strings.HasPrefix(head, want) {
			t.Errorf("%s: got %s", name, head)
		}
	}
}

func FuzzParseCriteria(f *testing.F) {
	f.Add(`(upnp:class derivedfrom "object.item") and @refID exists false`)
	f.Add(`dc:title contains "a\\\"b" or ( upnp:album != "" )`)
	f.Add(`((((`)
	f.Fuzz(func(t *testing.T, s string) {
		if c, err := parseCriteria(s); (c == nil) == (err == nil) {
			t.Errorf("%q gave %v, %v", s, c, err)
		}
	})
}
