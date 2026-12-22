package mediaserver

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// Devices get posters and album covers from the internet like any others, and
// only those of what's shared with them.
func TestOnlinePicturesReachDevices(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	f.server.Artwork.Online = artwork.Folder(t.TempDir())
	hash, err := f.server.Artwork.Online.Save(testPicture(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range []store.Library{f.videos, f.music} {
		if err := f.db.SetOnlinePictures(ctx, l.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	art := func(address string) (int, string) {
		resp, body := f.do("GET", address, "")
		return resp.StatusCode, body
	}
	film := f.search("0", `dc:title contains "Film &"`).objects[0]
	_, frame := art(film.Art[0])
	update, err := f.db.Shared().UpdateID(ctx)
	if err != nil {
		t.Fatal(err)
	}

	subjects, err := f.db.OnlineSubjects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var series store.OnlineSubject
	var filmID int64
	for _, o := range subjects {
		if o.HasOwn {
			continue
		}
		if err := f.db.LinkOnline(ctx, []store.OnlineLink{{Subject: o, Key: o.Title}}); err != nil {
			t.Fatal(err)
		}
		q, err := f.db.OnlineQuestionOf(ctx, o.ItemID, o.ContainerID)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := f.db.AnswerOnline(ctx, q.ID, store.OnlineAnswer{State: store.OnlineFound, Hash: hash}, time.Now()); !ok || err != nil {
			t.Fatal(ok, err)
		}
		switch {
		case o.Kind == store.OnlineSeries:
			series = o
		case strings.HasPrefix(o.Title, "Film &"):
			filmID = o.ItemID
		}
	}
	if now, err := f.db.Shared().UpdateID(ctx); err != nil || now == update {
		t.Errorf("devices aren't told to look again: %d, %v", now, err)
	}

	_, poster := art(film.Art[0])
	if poster == frame || !strings.HasPrefix(poster, "\xff\xd8") {
		t.Error("the film doesn't have its poster")
	}
	container := strings.Replace(film.Art[0], film.ID, objectID{'c', series.ContainerID, ""}.String(), 1)
	if container == film.Art[0] {
		t.Fatalf("no ID in %s", film.Art[0])
	}
	if _, body := art(container); body != poster {
		t.Error("the series doesn't have the poster")
	}
	episode := f.search("0", `dc:title contains "Pilot"`).objects[0]
	if _, body := art(episode.Art[0]); body == poster {
		t.Error("an episode has the poster")
	}

	_, smaller := art("/art/" + small + "/" + film.ID + ".jpg")
	f.share(f.videos, false)
	for _, address := range []string{film.Art[0], container} {
		if code, _ := art(address); code != 404 {
			t.Errorf("a library that isn't shared gave %d", code)
		}
	}
	if hash, err := f.db.Shared().Poster(ctx, series.ContainerID, []int64{1}); hash != "" || err == nil {
		t.Errorf("got %q, %v", hash, err)
	}

	// A TV that the film is sent to gets it too, whether or not it's shared.
	file, info, err := f.db.ItemFile(ctx, filmID)
	if err != nil {
		t.Fatal(err)
	}
	f.http.Close()
	f.http = httptest.NewServer(New(Config{
		Library: f.db.Shared(), Artwork: f.server.Artwork, UUID: testUUID, Name: "x", Log: slog.New(slog.DiscardHandler),
		Cast: func(context.Context, string) (Cast, error) {
			return Cast{ID: "1", Library: f.videos, File: file, Info: info}, nil
		},
	}).Handler())
	t.Cleanup(f.http.Close)
	if code, body := art("/cast/TOKEN/" + CastPicture); code != 200 || body != smaller {
		t.Errorf("got %d", code)
	}
}
