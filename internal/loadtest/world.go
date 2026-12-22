//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/OMG-Software/OMGMedia/internal/fakerenderer"
	"github.com/OMG-Software/OMGMedia/internal/lan"
	"github.com/OMG-Software/OMGMedia/internal/ssdp"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

// world is everyone who uses the server.
type world struct {
	*server
	dir   string
	admin *client
	films []int64
	songs []int64
	ids   map[string]int64 // of the libraries

	mu       sync.Mutex
	counts   map[string]int
	slowest  map[string]time.Duration
	problems map[string]int
}

// client is a device or a browser, with an address of its own.
type client struct {
	w    *world
	http *http.Client
}

func (w *world) client(address string) *client {
	jar, _ := cookiejar.New(nil) // never fails
	dialer := &net.Dialer{Timeout: 10 * time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP(address)}}
	return &client{w, &http.Client{Jar: jar, Transport: &http.Transport{DialContext: dialer.DialContext, MaxIdleConnsPerHost: 4, IdleConnTimeout: 20 * time.Second}}}
}

func (c *client) close() { c.http.CloseIdleConnections() }

func (w *world) note(what string, problem error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.counts[what]++
	if problem != nil {
		if text := what + ": " + problem.Error(); len(w.problems) < 50 || w.problems[text] > 0 {
			w.problems[text]++
		}
	}
}

func (w *world) took(what string, d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.slowest[what] = max(w.slowest[what], d)
}

func (w *world) total() (n int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, c := range w.counts {
		n += c
	}
	return n
}

func (w *world) failures() (n int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, c := range w.problems {
		n += c
	}
	return n
}

func (w *world) report() {
	w.mu.Lock()
	defer w.mu.Unlock()
	var names []string
	for name := range w.counts {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		fmt.Printf("  %-32s %8d, the slowest took %s\n", name, w.counts[name], w.slowest[name].Round(time.Millisecond))
	}
	for text, n := range w.problems {
		fmt.Printf("  problem, %d times: %s\n", n, text)
	}
}

// fetch asks for something, reads up to limit bytes of it, and then hangs up. The
// answer has to have one of the statuses. Being busy is always a fair answer.
func (c *client) fetch(ctx context.Context, what, method, url string, header map[string]string, body []byte, limit int64, statuses ...int) ([]byte, int) {
	limited, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	began := time.Now()
	data, status, err := c.try(limited, method, url, header, body, limit)
	if ctx.Err() != nil {
		return nil, 0 // the round is over, or it had less time than that
	}
	if err == nil && status != http.StatusServiceUnavailable && !slices.Contains(statuses, status) {
		err = fmt.Errorf("status %d: %.200s", status, data)
	}
	if status == http.StatusServiceUnavailable {
		what += " (busy)"
	}
	c.w.note(what, err)
	c.w.took(what, time.Since(began))
	if err != nil {
		return nil, status
	}
	return data, status
}

func (c *client) try(ctx context.Context, method, url string, header map[string]string, body []byte, limit int64) ([]byte, int, error) {
	r, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	for k, v := range header {
		r.Header[k] = []string{v}
	}
	answer, err := c.http.Do(r)
	if err != nil {
		return nil, 0, plain(err)
	}
	defer answer.Body.Close()
	var out bytes.Buffer
	if limit > 4<<20 { // only to see that it arrives
		_, err = io.Copy(io.Discard, io.LimitReader(answer.Body, limit))
	} else {
		_, err = io.Copy(&out, io.LimitReader(answer.Body, limit))
	}
	return out.Bytes(), answer.StatusCode, plain(err)
}

var numbers = regexp.MustCompile(`[0-9]+`)

// plain makes errors that differ only in their numbers the same.
func plain(err error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return errors.New(numbers.ReplaceAllString(err.Error(), "#"))
}

// api calls the web interface's API.
func (c *client) api(ctx context.Context, method, path string, in, out any, statuses ...int) bool {
	var body []byte
	header := map[string]string{}
	if in != nil {
		body, _ = json.Marshal(in)
		header["Content-Type"] = "application/json"
	}
	what, _, _ := strings.Cut(numbers.ReplaceAllString(path, "#"), "?")
	if what = playerName.ReplaceAllString(what, "*"); strings.HasPrefix(path, "/cast/sessions/") {
		what = "/cast/sessions/*/commands"
	}
	data, status := c.fetch(ctx, method+" "+what, method, c.w.web+"/api/v1"+path, header, body, 4<<20, append(statuses, 200, 201, 202, 204)...)
	return status >= 200 && status < 300 && (out == nil || json.Unmarshal(data, out) == nil)
}

var playerName = regexp.MustCompile(`player-[a-z]+`)

type object map[string]any

func (w *world) prepare(ctx context.Context, songs int) error {
	w.admin = w.client("127.0.0.1")
	account := object{"name": "load", "password": "only for this test"}
	if !w.admin.api(ctx, "POST", "/setup", account, nil) {
		return errors.New("can't make an account")
	}
	w.ids = map[string]int64{}
	for _, l := range []struct{ folder, kind string }{{"films", "videos"}, {"music", "music"}, {"changing", "music"}} {
		var added struct{ ID int64 }
		if !w.admin.api(ctx, "POST", "/libraries", object{"kind": l.kind, "root": filepath.Join(w.dir, l.folder), "dlna_visible": true}, &added) {
			return errors.New("can't add a library")
		}
		w.ids[l.folder] = added.ID
	}
	fmt.Println("waiting for the first scan")
	began := time.Now()
	for {
		var list struct {
			Libraries []struct {
				ID    int64
				Items int
			}
		}
		w.admin.api(ctx, "GET", "/libraries", nil, &list)
		have := map[int64]int{}
		for _, l := range list.Libraries {
			have[l.ID] = l.Items
		}
		if have[w.ids["music"]] == songs && have[w.ids["films"]] == len(films) {
			break
		}
		select {
		case <-time.After(time.Second):
		case <-w.done:
			return errGone
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	fmt.Printf("scanned in %s\n", time.Since(began).Round(time.Second))
	var page struct{ Items []struct{ ID int64 } }
	w.admin.api(ctx, "GET", fmt.Sprintf("/libraries/%d/items?limit=200", w.ids["films"]), nil, &page)
	for _, i := range page.Items {
		w.films = append(w.films, i.ID)
	}
	page.Items = nil
	w.admin.api(ctx, "GET", fmt.Sprintf("/libraries/%d/items?limit=200", w.ids["music"]), nil, &page)
	for _, i := range page.Items {
		w.songs = append(w.songs, i.ID)
	}
	if len(w.films) != len(films) || len(w.songs) < 100 {
		return errors.New("the lists aren't complete")
	}
	return nil
}

// everyone uses the server until ctx ends.
func (w *world) everyone(ctx context.Context, tvs, browsers int) {
	var wg sync.WaitGroup
	defer wg.Wait()
	loop := func(address string, wait time.Duration, act func(*client)) {
		wg.Go(func() {
			c := w.client(address)
			defer c.close()
			for ctx.Err() == nil {
				act(c)
				select {
				case <-time.After(time.Duration(rand.Int64N(int64(wait) + 1))):
				case <-ctx.Done():
				}
			}
		})
	}
	for i := range tvs {
		loop(fmt.Sprintf("127.0.1.%d", i+1), 400*time.Millisecond, func(c *client) { w.television(ctx, c, i) })
	}
	for i := range browsers {
		wg.Go(func() { w.browser(ctx, fmt.Sprintf("127.0.2.%d", i+1), i) })
	}
	wg.Go(func() { w.casting(ctx) })
	loop("127.0.0.1", 20*time.Second, func(c *client) { w.changing(ctx) })
	loop("127.0.0.1", 45*time.Second, func(c *client) {
		// The films' copies are made again and again.
		film := w.films[rand.IntN(len(w.films))]
		if rand.IntN(3) == 0 {
			w.admin.api(ctx, "DELETE", fmt.Sprintf("/items/%d/prepared", film), nil, nil, 404, 409)
		} else {
			w.admin.api(ctx, "POST", fmt.Sprintf("/items/%d/prepared", film), nil, nil, 409)
		}
		w.admin.api(ctx, "POST", fmt.Sprintf("/libraries/%d/scan", w.ids[[]string{"music", "films"}[rand.IntN(2)]]), nil, nil)
	})
}

const soap = `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>` +
	`<u:%[1]s xmlns:u="urn:schemas-upnp-org:service:ContentDirectory:1">%[2]s</u:%[1]s></s:Body></s:Envelope>`

var (
	containerID = regexp.MustCompile(`<container id="([^"]+)"`)
	address     = regexp.MustCompile(`<res [^>]*>([^<]+)</res>`)
	picture     = regexp.MustCompile(`<upnp:albumArtURI[^>]*>([^<]+)<`)
)

func (w *world) directory(ctx context.Context, c *client, action, arguments string) string {
	data, _ := c.fetch(ctx, "SOAP "+action, "POST", w.dlna+"/ContentDirectory/control", map[string]string{
		"Content-Type": `text/xml; charset="utf-8"`, "SOAPACTION": `"urn:schemas-upnp-org:service:ContentDirectory:1#` + action + `"`,
	}, fmt.Appendf(nil, soap, action, arguments), 4<<20, 200)
	return html.UnescapeString(string(data))
}

// television goes from the top to something, and plays it.
func (w *world) television(ctx context.Context, c *client, number int) {
	if number%10 == 0 {
		// One of each ten only watches old films, which have to be converted.
		film := w.films[rand.IntN(len(w.films))]
		read := []int64{64 << 10, 2 << 20, 64 << 20}[rand.IntN(3)]
		header := map[string]string{}
		if rand.IntN(2) == 0 {
			header["TimeSeekRange.dlna.org"] = fmt.Sprintf("npt=%d-", rand.IntN(50))
		}
		c.fetch(ctx, "GET /converted", "GET", fmt.Sprintf("%s/converted/i%d.ts", w.dlna, film), header, nil, read, 200, 206, 404)
		return
	}
	if rand.IntN(4) == 0 {
		w.directory(ctx, c, "Search", fmt.Sprintf(`<ContainerID>0</ContainerID><SearchCriteria>upnp:class derivedfrom "object.item.audioItem" and dc:title contains "%d"</SearchCriteria>`+
			`<Filter>*</Filter><StartingIndex>%d</StartingIndex><RequestedCount>50</RequestedCount><SortCriteria>+dc:title</SortCriteria>`, rand.IntN(1000), rand.IntN(100)))
		return
	}
	id := "0"
	for range 6 {
		found := w.directory(ctx, c, "Browse", `<ObjectID>`+html.EscapeString(id)+`</ObjectID><BrowseFlag>BrowseDirectChildren</BrowseFlag><Filter>*</Filter><StartingIndex>`+
			fmt.Sprint(rand.IntN(3)*rand.IntN(20))+`</StartingIndex><RequestedCount>60</RequestedCount><SortCriteria></SortCriteria>`)
		inside := containerID.FindAllStringSubmatch(found, -1)
		if len(inside) > 0 {
			id = inside[rand.IntN(len(inside))][1]
			continue
		}
		if art := picture.FindAllStringSubmatch(found, 3); len(art) > 0 {
			c.fetch(ctx, "GET /art", "GET", html.UnescapeString(art[rand.IntN(len(art))][1]), nil, nil, 4<<20, 200, 404)
		}
		files := address.FindAllStringSubmatch(found, -1)
		if len(files) == 0 {
			return
		}
		file := html.UnescapeString(files[rand.IntN(len(files))][1])
		if strings.Contains(file, "/converted/") {
			return // there are others for that
		}
		c.fetch(ctx, "HEAD of a file", "HEAD", file, nil, nil, 0, 200, 404)
		for range 3 {
			from := rand.IntN(20_000)
			c.fetch(ctx, "GET part of a file", "GET", file, map[string]string{"Range": fmt.Sprintf("bytes=%d-", from)}, nil, []int64{100, 5000, 8 << 20}[rand.IntN(3)], 206, 404, 416)
		}
		return
	}
}

// browser logs in, looks around, plays something and logs out.
func (w *world) browser(ctx context.Context, address string, number int) {
	player := "player-" + string(rune('a'+number%26))
	for ctx.Err() == nil {
		c := w.client(address)
		if !c.api(ctx, "POST", "/login", object{"name": "load", "password": "only for this test"}, nil, 429) {
			select {
			case <-time.After(5 * time.Second):
			case <-ctx.Done():
			}
			continue
		}
		listening, stop := context.WithCancel(ctx)
		var wg sync.WaitGroup
		wg.Go(func() { // the page's live events
			r, _ := http.NewRequestWithContext(listening, "GET", w.web+"/api/v1/events", nil)
			answer, err := c.http.Do(r)
			if err == nil {
				_, _ = io.Copy(io.Discard, answer.Body)
				answer.Body.Close()
			} else if listening.Err() == nil {
				w.note("GET /events", plain(err))
			}
		})
		for range 20 + rand.IntN(20) {
			if ctx.Err() != nil {
				break
			}
			w.look(ctx, c, player)
			select {
			case <-time.After(time.Duration(rand.IntN(1000)) * time.Millisecond):
			case <-ctx.Done():
			}
		}
		// What it still had converted ends with it. The round may be over by now.
		last := context.WithoutCancel(ctx)
		c.api(last, "DELETE", "/players/"+player, nil, nil, 404)
		stop()
		wg.Wait()
		c.api(last, "POST", "/logout", nil, nil)
		c.close()
	}
}

func (w *world) look(ctx context.Context, c *client, player string) {
	song, film := w.songs[rand.IntN(len(w.songs))], w.films[rand.IntN(len(w.films))]
	switch rand.IntN(8) {
	case 0:
		c.api(ctx, "GET", fmt.Sprintf("/search?q=song+%d", rand.IntN(2000)), nil, nil)
	case 1:
		c.api(ctx, "GET", fmt.Sprintf("/libraries/%d/items?offset=%d&limit=100", w.ids["music"], rand.IntN(5000)), nil, nil)
	case 2:
		c.api(ctx, "GET", fmt.Sprintf("/libraries/%d/containers?kind=%s", w.ids["music"], []string{"artist", "album", "folder"}[rand.IntN(3)]), nil, nil)
	case 3:
		c.fetch(ctx, "GET /items/#/artwork", "GET", fmt.Sprintf("%s/api/v1/items/%d/artwork", w.web, []int64{song, film}[rand.IntN(2)]), nil, nil, 4<<20, 200, 404)
	case 4:
		c.fetch(ctx, "GET /items/#/stream", "GET", fmt.Sprintf("%s/api/v1/items/%d/stream", w.web, film), map[string]string{"Range": fmt.Sprintf("bytes=%d-", rand.IntN(100_000))}, nil, int64(rand.IntN(16<<20)), 206, 416)
	case 5:
		c.api(ctx, "PUT", fmt.Sprintf("/items/%d/progress", song), object{"position": rand.IntN(2)}, nil)
	default:
		var plan struct{ Method, URL string }
		if !c.api(ctx, "POST", fmt.Sprintf("/items/%d/playback", film), object{"player": player, "position": rand.IntN(50), "quality": []string{"", "480p"}[rand.IntN(2)]}, &plan) || plan.URL == "" {
			return
		}
		list, _ := c.fetch(ctx, "GET what to play", "GET", w.web+plan.URL, map[string]string{"Range": "bytes=0-"}, nil, 1<<20, 200, 206, 404, 410)
		base := w.web + plan.URL[:strings.LastIndex(plan.URL, "/")+1]
		if plan.Method == "direct" || !bytes.HasPrefix(list, []byte("#EXTM3U")) {
			return
		}
		for line := range strings.SplitSeq(string(list), "\n") {
			if line != "" && !strings.HasPrefix(line, "#") && ctx.Err() == nil {
				c.fetch(ctx, "GET a segment", "GET", base+line, nil, nil, 64<<20, 200, 404, 410)
			}
		}
	}
}

// changing adds, renames and deletes songs in a library that's watched.
func (w *world) changing(ctx context.Context) {
	folder := filepath.Join(w.dir, "changing")
	data, err := os.ReadFile(filepath.Join(w.dir, "sound.mp3"))
	entries, err2 := os.ReadDir(folder)
	if err = errors.Join(err, err2); err != nil {
		w.note("changing files", err)
		return
	}
	for range 5 {
		// The server never forgets a song by itself, so they're always the same.
		n := rand.IntN(400)
		err = errors.Join(err, writeSong(filepath.Join(folder, fmt.Sprintf("New %06d.mp3", n)), 1_000_000+n, data))
	}
	rand.Shuffle(len(entries), func(i, j int) { entries[i], entries[j] = entries[j], entries[i] })
	for i, e := range entries {
		name := filepath.Join(folder, e.Name())
		switch {
		case len(entries)-i > 200 || i%4 == 0:
			err = errors.Join(err, os.Remove(name))
		case i%4 == 1:
			err = errors.Join(err, os.Rename(name, filepath.Join(folder, fmt.Sprintf("Moved %06d.mp3", rand.IntN(400)))))
		}
	}
	w.note("changing files", err)
}

// casting plays one thing after another on a pretend TV, which comes and goes.
func (w *world) casting(ctx context.Context) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		w.note("casting", err)
		return
	}
	log := slog.New(slog.DiscardHandler)
	id := uuid.NewV4().String()
	tv := fakerenderer.New(fakerenderer.Config{Name: "Pretend TV", UUID: id, HTTP: upnp.NewHTTPClient(nil), Log: log})
	finder := &ssdp.Server{
		UUID: id, Types: tv.Types(), Product: upnp.Product, Log: log,
		Location: func(netip.Addr) string { return "http://" + listener.Addr().String() + upnp.DescriptionPath },
		Networks: func() ([]lan.Network, error) { return lan.Announceable(nil, netip.MustParseAddr("127.0.0.1")) },
	}
	web := &http.Server{Handler: tv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	// It goes only once nothing more is asked of it.
	here, gone := context.WithCancel(context.WithoutCancel(ctx))
	var wg sync.WaitGroup
	defer wg.Wait()
	defer web.Close()
	defer gone()
	wg.Go(func() { _ = web.Serve(listener) })
	wg.Go(func() { _ = tv.Run(here) })
	wg.Go(func() { _ = finder.Run(here) })
	pause := func(d time.Duration) {
		select {
		case <-time.After(d):
		case <-ctx.Done():
		}
	}
	for ctx.Err() == nil {
		var list struct {
			Renderers []struct{ ID string }
		}
		w.admin.api(ctx, "GET", "/renderers", nil, &list)
		at := slices.IndexFunc(list.Renderers, func(r struct{ ID string }) bool { return strings.HasSuffix(r.ID, id) })
		if at < 0 {
			pause(2 * time.Second)
			continue
		}
		var cast struct{ ID string }
		if w.admin.api(ctx, "POST", "/cast/sessions", object{"renderer_id": list.Renderers[at].ID, "item_id": w.films[rand.IntN(len(w.films))], "position": rand.IntN(30)}, &cast, 409, 502) {
			for _, command := range []object{{"command": "pause"}, {"command": "play"}, {"command": "seek", "position": rand.IntN(50)}, {"command": "volume", "volume": rand.IntN(100)}} {
				pause(time.Duration(1+rand.IntN(4)) * time.Second)
				w.admin.api(ctx, "POST", "/cast/sessions/"+cast.ID+"/commands", command, nil, 404, 409, 502)
			}
		}
		last := context.WithoutCancel(ctx)
		if cast.ID != "" {
			w.admin.api(last, "POST", "/cast/sessions/"+cast.ID+"/commands", object{"command": "stop"}, nil, 404, 409, 502)
		}
		pause(time.Second)
	}
}

// rest waits until nothing more is being done, and then measures.
func (w *world) rest(ctx context.Context) (sample, error) {
	w.admin.close()
	// Conversions that nobody asks about any more are kept for three minutes.
	enough := time.Now().Add(6 * time.Minute)
	still := 0
	for {
		select {
		case <-time.After(10 * time.Second):
		case <-ctx.Done():
			return w.measure()
		}
		m, err := w.measure()
		if err != nil {
			return m, err
		}
		if still++; m.children > 0 {
			still = 0
		}
		// A scan or two may follow the last changes.
		if (still >= 6 && time.Until(enough) < 150*time.Second) || time.Now().After(enough) {
			return m, nil
		}
	}
}
