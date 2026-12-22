package dlna

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/fakerenderer"
	"github.com/OMG-Software/OMGMedia/internal/gena"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/renderer"
	"github.com/OMG-Software/OMGMedia/internal/renderer/renderertest"
	"github.com/OMG-Software/OMGMedia/internal/ssdp"
	"github.com/OMG-Software/OMGMedia/internal/testnet"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

const (
	ourAddress = "192.168.1.5"
	tvAddress  = "192.168.1.20"
	tvUUID     = "00112233-4455-6677-8899-aabbccddee00"
)

// home is a network with this server and a pretend TV on it.
type home struct {
	*testing.T
	network  *testnet.Network
	tv       *fakerenderer.Device
	registry renderer.Registry
	finder   *Finder
	items    int
}

// run runs a task until the test ends.
func run(t *testing.T, task func(context.Context) error) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error)
	go func() { done <- task(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

// newHome must be called in a synctest bubble.
func newHome(t *testing.T) *home {
	h := &home{T: t, network: testnet.New(t)}
	log := slog.New(slog.DiscardHandler)
	h.tv = fakerenderer.New(fakerenderer.Config{
		Name: "Living room", UUID: tvUUID, HTTP: upnp.NewHTTPClient(h.network.Dialer(tvAddress)), Log: log, MaxVolume: 40,
	})
	run(t, h.tv.Run)
	h.network.Serve(t, tvAddress+":80", h.tv.Handler())

	client := upnp.NewHTTPClient(h.network.Dialer(ourAddress))
	events := &gena.Subscriber{HTTP: client, Log: log}
	mux := http.NewServeMux()
	mux.Handle("NOTIFY "+gena.NotifyPath, events)
	mux.HandleFunc("GET /cast/", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "a film") })
	h.network.Serve(t, ourAddress+":8200", mux)
	h.finder = NewFinder(Config{
		Client: &upnp.Client{HTTP: client}, Events: events, Log: log,
		Here: func(netip.Addr) (netip.AddrPort, error) { return netip.MustParseAddrPort(ourAddress + ":8200"), nil },
	}, &h.registry)
	run(t, h.finder.Run)
	return h
}

func (h *home) announce(id, location, from string) {
	h.finder.Heard(ssdp.Announcement{Type: Type, ID: id, Location: location, From: netip.MustParseAddr(from)})
	synctest.Wait()
}

func (h *home) names() string {
	synctest.Wait()
	var all []string
	for _, i := range h.registry.List() {
		all = append(all, i.Name)
	}
	return strings.Join(all, ", ")
}

// find announces the TV and returns it.
func (h *home) find() renderer.Renderer {
	h.Helper()
	h.announce(tvUUID, "http://"+tvAddress+"/device.xml", tvAddress)
	time.Sleep(3 * time.Second) // it may be slow
	r, ok := h.registry.Get("dlna:" + tvUUID)
	if !ok {
		h.Fatal("the TV wasn't found")
	}
	return r
}

func (h *home) Item(length time.Duration) renderer.Playable {
	h.items++
	return renderer.Playable{
		ID: fmt.Sprint(h.items), URL: fmt.Sprintf("http://%s:8200/cast/token-%d/media.mp4", ourAddress, h.items),
		Kind: media.Video, Name: "a.mp4", Size: 6, Duration: length, Title: "Film",
		Info: &media.Info{Format: "mov,mp4,m4a,3gp,3g2,mj2", Duration: length, Streams: []media.Stream{{Type: media.VideoStream, Codec: "h264", Width: 640, Height: 360}}},
	}
}

func (h *home) Unplug() { h.network.Unplug(tvAddress, true) }

type contractDevice struct {
	*home
	*fakerenderer.Device
	r renderer.Renderer
}

func (d contractDevice) Renderer() renderer.Renderer { return d.r }

func TestContract(t *testing.T) {
	for name, b := range map[string]fakerenderer.Behaviour{
		"perfect":           {},
		"no events":         {NoEvents: true},
		"slow":              {Delay: 300 * time.Millisecond, StartDelay: 3 * time.Second, NotReady: 2 * time.Second},
		"has to be stopped": {Locked: true},
		"silent volume":     {MutedZero: true},
		"no position":       {NoPosition: true},
	} {
		t.Run(name, func(t *testing.T) {
			renderertest.Run(t, func(t *testing.T) renderertest.Device {
				h := newHome(t)
				h.tv.Behave(b)
				return contractDevice{h, h.tv, h.find()}
			})
		})
	}
}

func TestDevicesComeAndGo(t *testing.T) {
	const location = "http://" + tvAddress + "/device.xml"
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t)
		expect := func(what, want string) {
			t.Helper()
			if got := h.names(); got != want {
				t.Errorf("%s: the list is %q, want %q", what, got, want)
			}
		}
		goodbye := func(from string) {
			h.finder.Heard(ssdp.Announcement{Type: Type, ID: tvUUID, Gone: true, From: netip.MustParseAddr(from)})
		}
		h.announce(tvUUID, location, "192.168.1.66")
		expect("a description on another machine", "")
		h.announce("another", location, tvAddress)
		expect("a UUID that the device doesn't have", "")
		h.announce(tvUUID, location, tvAddress)
		expect("too soon to look again", "")
		time.Sleep(againAfter)
		h.announce(tvUUID, location, tvAddress)
		expect("announced", "Living room")
		first, _ := h.registry.Get("dlna:" + tvUUID)
		if i := first.Info(); i.Model != "Pretend TV" || i.Addr != netip.MustParseAddr(tvAddress) || i.Kind != renderer.DLNA {
			t.Errorf("info is %+v", i)
		}

		goodbye("192.168.1.66")
		expect("a goodbye from someone else", "Living room")
		goodbye(tvAddress)
		expect("goodbye", "")
		h.announce(tvUUID, location, tvAddress)
		expect("back at once", "Living room")

		// It never announces itself again, but it's still there.
		time.Sleep(time.Hour)
		expect("an hour later", "Living room")
		h.Unplug()
		time.Sleep(unheardFor + 2*checkInterval + 2*checkTimeout)
		expect("unplugged", "")
		h.network.Unplug(tvAddress, false)
		h.announce(tvUUID, location, tvAddress)
		expect("plugged in", "Living room")
	})
}

func TestDeviceMoves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t)
		before := h.find()
		// Another machine says that it's the same device. As the real one is
		// still there, nothing changes.
		h.network.Serve(t, "192.168.1.66:80", h.tv.Handler())
		time.Sleep(againAfter)
		h.announce(tvUUID, "http://192.168.1.66/device.xml", "192.168.1.66")
		if now, _ := h.registry.Get(before.Info().ID); now != before {
			t.Error("an impostor replaced a device")
		}
		// The device gets a new address.
		h.Unplug()
		time.Sleep(againAfter)
		h.announce(tvUUID, "http://192.168.1.66/device.xml", "192.168.1.66")
		time.Sleep(checkTimeout)
		if now, ok := h.registry.Get(before.Info().ID); !ok || now.Info().Addr != netip.MustParseAddr("192.168.1.66") {
			t.Error("a device that has moved wasn't found")
		}
	})
}

func TestTooManyDevices(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t)
		var asked atomic.Int32
		h.network.Serve(t, "192.168.1.66:80", http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			asked.Add(1)
			_, _ = io.Copy(io.Discard, r.Body)
			<-r.Context().Done() // it keeps us waiting
		}))
		for i := range 1000 {
			h.finder.Heard(ssdp.Announcement{Type: Type, ID: fmt.Sprint(i), Location: "http://192.168.1.66/", From: netip.MustParseAddr("192.168.1.66")})
		}
		synctest.Wait()
		if n := asked.Load(); n != maxChecks {
			t.Errorf("asked %d at once", n)
		}
		time.Sleep(forgetAfter + 2*checkInterval) // and then they're forgotten
		h.announce(tvUUID, "http://"+tvAddress+"/device.xml", tvAddress)
		if got := h.names(); got != "Living room" {
			t.Errorf("then found %q", got)
		}
	})
}

// Made-up devices must not keep a real one out until they're forgotten.
func TestMadeUpDevicesMakeWay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t)
		for i := range 2 * maxDevices {
			from := fmt.Sprintf("192.168.1.%d", 100+i%20)
			h.announce(fmt.Sprint(i), "http://"+from+"/", from) // there's nothing there
		}
		time.Sleep(10 * checkTimeout)
		h.announce(tvUUID, "http://"+tvAddress+"/device.xml", tvAddress)
		if got := h.names(); got != "Living room" {
			t.Errorf("found %q", got)
		}
	})
}

func TestLoading(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t)
		r := h.find()
		item := h.Item(time.Hour)
		item.Title, item.Picture = `Tom & "Jerry" <1940> 🎬`, "http://192.168.1.5:8200/cast/token-1/art.jpg"
		if err := r.Load(t.Context(), item); err != nil {
			t.Fatal(err)
		}
		const want = `<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" xmlns:dc="http://purl.org/dc/elements/1.1/" ` +
			`xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns:dlna="urn:schemas-dlna-org:metadata-1-0/">` +
			`<item id="1" parentID="0" restricted="1"><dc:title>Tom &amp; "Jerry" &lt;1940&gt; 🎬</dc:title>` +
			`<upnp:albumArtURI dlna:profileID="JPEG_SM">http://192.168.1.5:8200/cast/token-1/art.jpg</upnp:albumArtURI>` +
			`<upnp:class>object.item.videoItem</upnp:class>` +
			`<res protocolInfo="http-get:*:video/mp4:DLNA.ORG_OP=01;DLNA.ORG_CI=0;DLNA.ORG_FLAGS=01700000000000000000000000000000" ` +
			`size="6" duration="1:00:00.000" resolution="640x360">http://192.168.1.5:8200/cast/token-1/media.mp4</res></item></DIDL-Lite>`
		if s := h.tv.Status(); s.URI != item.URL || s.Metadata != want {
			t.Errorf("the TV was given %s\nand     %s\nwant    %s", s.URI, s.Metadata, want)
		}

		// Every device looks for subtitles somewhere else.
		item = h.Item(time.Hour)
		item.Subtitles = "http://192.168.1.5:8200/cast/token-2/subtitles.srt"
		if err := r.Load(t.Context(), item); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			` xmlns:sec="http://www.sec.co.kr/dlna" xmlns:pv="http://www.pv.com/pvns/">`,
			` pv:subtitleFileType="SRT" pv:subtitleFileUri="` + item.Subtitles + `">` + item.URL + `</res>` +
				`<res protocolInfo="http-get:*:text/srt:*">` + item.Subtitles + `</res>` +
				`<sec:CaptionInfoEx sec:type="srt">` + item.Subtitles + `</sec:CaptionInfoEx></item>`,
		} {
			if got := h.tv.Status().Metadata; !strings.Contains(got, want) {
				t.Errorf("%s\nisn't in %s", want, got)
			}
		}
	})
}

// TestProfiles checks what a profile changes for a renderer, from the next
// thing that it's told.
func TestProfiles(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"dot.toml":    "name = 'Dot'\n[subtitles]\ntitle_dot = true\nshown = 'yes'\n[mime_types]\n'video/mp4' = 'video/x-mp4'\n",
		"sound.toml":  "name = 'Sound'\nassumed_sound = ['dts']\nhdr = []\n",
		"narrow.toml": "name = 'Narrow'\n[[plays]]\ncontainer = 'mp4'\nvideo = ['mpeg4']\naudio = ['aac']\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	all := device.LoadProfiles(dir, slog.New(slog.DiscardHandler))
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t)
		profile := device.DefaultID
		var asked renderer.Info
		h.finder.Profile = func(i renderer.Info) *device.Profile { asked = i; return all.Get(profile) }
		h.tv.SetFormats("")
		r := h.find()
		load := func() string {
			t.Helper()
			item := h.Item(time.Hour)
			item.Subtitles = "http://192.168.1.5:8200/cast/token-2/subtitles.srt"
			if err := r.Load(t.Context(), item); err != nil {
				t.Fatal(err)
			}
			return h.tv.Status().Metadata
		}
		plays := func(video, audio string) bool {
			t.Helper()
			caps, err := r.Capabilities(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			info := &media.Info{Streams: []media.Stream{{Type: media.VideoStream, Codec: video, HDR: map[string]string{"hevc": media.HDR10}[video]}, {Index: 1, Type: media.AudioStream, Codec: audio}}}
			return playback.Decide(playback.Media{Kind: media.Video, Container: media.MP4, Info: info}, caps, playback.Preferences{}).Method == playback.Direct
		}
		if got := load(); !strings.Contains(got, "<dc:title>Film</dc:title>") || !strings.Contains(got, "http-get:*:video/mp4:") {
			t.Errorf("by default: %s", got)
		}
		if asked.ID != "dlna:"+tvUUID {
			t.Errorf("asked about %+v", asked)
		}
		if !plays("hevc", "aac") || plays("h264", "dts") {
			t.Error("by default it plays something else")
		}
		profile = "dot"
		if got := load(); !strings.Contains(got, "<dc:title>Film.</dc:title>") || !strings.Contains(got, "http-get:*:video/x-mp4:") {
			t.Errorf("with a dot and another type: %s", got)
		}
		if caps, err := r.Capabilities(t.Context()); err != nil || caps.Subtitles != playback.TextShown {
			t.Errorf("it shows subtitles: %q, %v", caps.Subtitles, err)
		}
		profile = "sound"
		if plays("hevc", "aac") || !plays("h264", "dts") || plays("h264", "aac") {
			t.Error("the profile makes no difference to the sound")
		}
		profile = "narrow"
		if plays("h264", "aac") || !plays("mpeg4", "aac") {
			t.Error("the profile makes no difference to the picture")
		}
	})
}

func TestAwkwardDevices(t *testing.T) {
	for name, tt := range map[string]struct {
		behaviour fakerenderer.Behaviour
		do        func(h *home, r renderer.Renderer)
	}{
		"refuses to load": {fakerenderer.Behaviour{Refuse: map[string]int{"SetAVTransportURI": 716}}, func(h *home, r renderer.Renderer) {
			if err := r.Load(h.Context(), h.Item(time.Hour)); !renderer.Refused(err) || !strings.Contains(err.Error(), "Refused") {
				h.Errorf("got %v", err)
			}
		}},
		"never ready": {fakerenderer.Behaviour{NotReady: time.Hour}, func(h *home, r renderer.Renderer) {
			start := time.Now()
			err := r.Load(h.Context(), h.Item(time.Hour))
			if err == nil {
				err = r.Play(h.Context())
			}
			if took := time.Since(start); !renderer.Refused(err) || took < playPatience || took > 2*playPatience {
				h.Errorf("got %v after %s", err, took)
			}
		}},
		"silent": {fakerenderer.Behaviour{Silent: true}, func(h *home, r renderer.Renderer) {
			start := time.Now()
			err := r.Load(h.Context(), h.Item(time.Hour))
			if took := time.Since(start); err == nil || renderer.Refused(err) || took > commandTimeout+time.Second {
				h.Errorf("got %v after %s", err, took)
			}
			if _, err := r.Capabilities(h.Context()); err == nil {
				h.Error("a silent device has capabilities")
			}
		}},
		"no volume": {fakerenderer.Behaviour{Refuse: map[string]int{"GetVolume": 401}}, func(h *home, r renderer.Renderer) {
			states, _ := r.Watch(h.Context())
			if s := <-states; s.Volume != -1 {
				h.Errorf("volume is %d", s.Volume)
			}
		}},
		"won't say what it can play": {fakerenderer.Behaviour{Refuse: map[string]int{"GetProtocolInfo": 501}}, func(h *home, r renderer.Renderer) {
			if caps, err := r.Capabilities(h.Context()); err != nil || caps.Photos[0] != playback.Any {
				h.Errorf("got %+v, %v", caps, err)
			}
		}},
		"won't say what it's playing": {fakerenderer.Behaviour{NoAddress: true}, func(h *home, r renderer.Renderer) {
			states, _ := r.Watch(h.Context())
			_ = r.Load(h.Context(), h.Item(time.Hour))
			_ = r.Play(h.Context())
			for range 20 {
				if s := <-states; s.Foreign {
					h.Fatal("taken for another app")
				}
			}
		}},
		"steps in volume": {fakerenderer.Behaviour{}, func(h *home, r renderer.Renderer) {
			states, _ := r.Watch(h.Context())
			for _, percent := range []int{33, 34, 1} { // of 40
				if err := r.SetVolume(h.Context(), percent); err != nil {
					h.Error(err)
				}
				time.Sleep(2 * time.Second)
				if s := <-states; s.Volume != percent {
					h.Errorf("set %d%%, but it moved to %d%%", percent, s.Volume)
				}
			}
			h.tv.PressVolume(30)
			time.Sleep(2 * time.Second)
			if s := <-states; s.Volume != 75 {
				h.Errorf("the remote control set %d%%", s.Volume)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHome(t)
				r := h.find()
				h.tv.Behave(tt.behaviour)
				tt.do(h, r)
			})
		})
	}
}

// TestRygel replays the answers of Rygel's renderer, which has version 2 of
// everything and a list of over a hundred formats.
func TestRygel(t *testing.T) {
	read := func(name string) []byte {
		data, err := os.ReadFile("testdata/rygel/" + name + ".xml")
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	synctest.Test(t, func(t *testing.T) {
		h := newHome(t)
		h.network.Serve(t, "192.168.1.30:80", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, action, ok := strings.Cut(r.Header.Get("SOAPACTION"), "#")
			action = strings.Trim(action, `"`)
			switch {
			case r.URL.Path == "/device.xml":
				_, _ = w.Write(read("device"))
			case ok && (action == "Play" || strings.HasPrefix(action, "GetT") || strings.HasPrefix(action, "GetP")):
				if !strings.Contains(r.Header.Get("SOAPACTION"), ":2#") {
					t.Errorf("asked for %s", r.Header.Get("SOAPACTION"))
				}
				if action == "Play" {
					w.WriteHeader(http.StatusInternalServerError)
				}
				_, _ = w.Write(read(action))
			default:
				http.NotFound(w, r)
			}
		}))
		h.announce(tvUUID, "http://192.168.1.30/device.xml", "192.168.1.30")
		r, ok := h.registry.Get("dlna:" + tvUUID)
		if !ok || r.Info().Name != "Rygel" || r.Info().Model != "Rygel Developers Rygel" {
			t.Fatalf("found %v", h.registry.List())
		}
		caps, err := r.Capabilities(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var mp4 []string
		for _, c := range caps.Containers {
			if c.Name == media.MP4 {
				mp4 = c.Video
			}
		}
		if strings.Join(mp4, " ") != "* h264" || len(caps.Containers) != 12 || strings.Join(caps.Photos, " ") != "jpeg png" {
			t.Errorf("capabilities are %+v", caps)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		states, err := r.Watch(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if s := <-states; s.Status != renderer.Stopped || s.Foreign {
			t.Errorf("state is %+v", s)
		}
		if err := r.Play(t.Context()); !renderer.Refused(err) || !strings.Contains(err.Error(), "Transition not available") {
			t.Errorf("playing nothing gave %v", err)
		}
	})
}

func TestCapabilities(t *testing.T) {
	h264 := &media.Info{Format: "mov,mp4,m4a,3gp,3g2,mj2", Streams: []media.Stream{{Type: media.VideoStream, Codec: "h264"}, {Type: media.AudioStream, Codec: "aac"}}}
	hevc := &media.Info{Format: "matroska,webm", Streams: []media.Stream{{Type: media.VideoStream, Codec: "hevc", HDR: media.HDR10}, {Type: media.AudioStream, Codec: "dts"}}}
	mpeg := &media.Info{Format: "mpegts", Streams: []media.Stream{{Type: media.VideoStream, Codec: "mpeg2video"}}}
	quiet := &media.Info{Format: "matroska,webm", Streams: []media.Stream{{Type: media.VideoStream, Codec: "hevc", HDR: media.HDR10}, {Type: media.AudioStream, Codec: "ac3"}}}
	flac := &media.Info{Format: "flac", Streams: []media.Stream{{Type: media.AudioStream, Codec: "flac"}}}
	song := &media.Info{Format: "mov,mp4,m4a,3gp,3g2,mj2", Streams: []media.Stream{{Type: media.AudioStream, Codec: "aac"}}}
	jpeg := &media.Info{Format: "jpeg_pipe"}
	// What a TV does with sound that it doesn't know can't be seen from here, so
	// dts.mkv isn't on any of these lists.
	files := []struct {
		name string
		info *media.Info
	}{{"h264.mp4", h264}, {"hevc.mkv", quiet}, {"dts.mkv", hevc}, {"mpeg.ts", mpeg}, {"a.flac", flac}, {"a.m4a", song}, {"a.jpg", jpeg}}
	const get = "http-get:*:"
	for name, tt := range map[string]struct{ list, plays string }{
		"nothing said":     {"", "h264.mp4 hevc.mkv mpeg.ts a.flac a.m4a a.jpg"},
		"only rubbish":     {",,x:y,http-get", "h264.mp4 hevc.mkv mpeg.ts a.flac a.m4a a.jpg"},
		"everything":       {get + "*:*", "h264.mp4 hevc.mkv mpeg.ts a.flac a.m4a a.jpg"},
		"a TV":             {get + "video/mp4:*," + get + "video/x-mkv:*," + get + "image/jpeg:DLNA.ORG_PN=JPEG_LRG", "h264.mp4 hevc.mkv a.m4a a.jpg"},
		"a speaker":        {get + "audio/x-flac:*," + get + "audio/mp4:DLNA.ORG_PN=AAC_ISO", "a.flac a.m4a"},
		"all sound":        {get + "audio/*:*", "a.flac a.m4a"},
		"profiles":         {get + "video/mp4:DLNA.ORG_PN=HEVC_MP4_X," + get + "video/mpeg:DLNA.ORG_PN=MPEG_TS_SD_EU", "mpeg.ts a.m4a"},
		"profile unknown":  {get + "video/mp4:DLNA.ORG_PN=SOMETHING_NEW", "h264.mp4 a.m4a"},
		"rubbish and some": {"::::,http-get:*:video/mp4," + get + "video/:x," + get + ":*", "h264.mp4 a.m4a"},
		"other protocols":  {"rtsp-rtp-udp:*:audio/flac:*," + get + "image/png:*", ""},
	} {
		caps := capabilities(upnp.ParseFormats(tt.list), device.Unknown().AssumedSound)
		var plays []string
		for _, f := range files {
			d := playback.Decide(playback.Media{Kind: media.KindOf(f.name), Container: media.Container(f.name, f.info), Info: f.info}, caps, playback.Preferences{})
			if d.Method == playback.Direct {
				plays = append(plays, f.name)
			} else if len(d.Reasons) == 0 {
				t.Errorf("%s: no reason not to play %s", name, f.name)
			}
		}
		if got := strings.Join(plays, " "); got != tt.plays {
			t.Errorf("%s: plays %q, want %q", name, got, tt.plays)
		}
		if caps.Subtitles != playback.TextMaybe {
			t.Errorf("%s: it says nothing about subtitles, so why %q?", name, caps.Subtitles)
		}
	}
	for _, list := range []string{get + "video/mp4:*," + get + "text/srt:*", get + "application/x-subrip:*"} {
		if caps := capabilities(upnp.ParseFormats(list), nil); caps.Subtitles != playback.TextShown {
			t.Errorf("%s: %q", list, caps.Subtitles)
		}
	}
}
