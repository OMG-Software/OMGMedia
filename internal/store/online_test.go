package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/media"
)

// What's decided while a question is being asked counts, and not its answer.
func TestOnlineAnswersThatNobodyWants(t *testing.T) {
	ctx := t.Context()
	s := openStore(t, filepath.Join(t.TempDir(), "test.db"))
	lib := addLibrary(t, s, "/music", media.Music)
	save(t, s, lib, song(0, "1.mp3", "One", "Someone", "Songs"))
	if all, err := s.OnlineSubjects(ctx); err != nil || len(all) != 0 {
		t.Fatalf("got %+v, %v", all, err)
	}
	if err := s.SetOnlinePictures(ctx, lib.ID, true); err != nil {
		t.Fatal(err)
	}
	all, err := s.OnlineSubjects(ctx)
	if err != nil || len(all) != 1 || all[0].Artist != "Someone" || all[0].Title != "Songs" || all[0].HasOwn {
		t.Fatalf("got %+v, %v", all, err)
	}
	ask := func() OnlineQuestion {
		t.Helper()
		if err := s.LinkOnline(ctx, []OnlineLink{{Subject: all[0], Key: "k"}}); err != nil {
			t.Fatal(err)
		}
		q, err := s.NextOnline(ctx, OnlineAlbum, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	answer := func(id int64) bool {
		t.Helper()
		wanted, err := s.AnswerOnline(ctx, id, OnlineAnswer{State: OnlineFound, Hash: "h"}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return wanted
	}

	q := ask()
	if err := s.SetOnlinePictures(ctx, lib.ID, false); err != nil {
		t.Fatal(err)
	}
	if answer(q.ID) || fileCalled(t, s, "1.mp3").Online != "" {
		t.Error("a library that was just turned off got a picture")
	}
	if err := s.LinkOnline(ctx, []OnlineLink{{Subject: all[0], Key: "k"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NextOnline(ctx, OnlineAlbum, time.Now()); err == nil {
		t.Error("something would still be asked")
	}

	if err := s.SetOnlinePictures(ctx, lib.ID, true); err != nil {
		t.Fatal(err)
	}
	again := ask()
	if again.ID == q.ID {
		t.Error("an old answer would do for a new question")
	}
	if err := s.RefuseOnline(ctx, again.ID); err != nil {
		t.Fatal(err)
	}
	if answer(again.ID) {
		t.Error("an answer that was refused is wanted")
	}
	if err := s.AskOnline(ctx, again.ID); err != nil {
		t.Fatal(err)
	}
	if !answer(again.ID) || fileCalled(t, s, "1.mp3").Online != "h" {
		t.Error("the picture isn't there")
	}
	// Devices are told that there's one, but only of the album that has it.
	save(t, s, lib, song(0, "2.mp3", "Two", "Someone", "Other Songs"))
	listed, err := s.Shared().List(ctx, Query{LibraryID: lib.ID, ItemsOnly: true, Page: Page{Limit: 10}})
	if err != nil || len(listed.Items) != 2 {
		t.Fatalf("got %+v, %v", listed, err)
	}
	for _, i := range listed.Items {
		if i.Picture != (i.Title == "One") {
			t.Errorf("%s: a picture is mentioned: %v", i.Title, i.Picture)
		}
	}
	// Going on with something else, like renaming the library, changes nothing.
	lib.Name = "Tunes"
	if err := s.UpdateLibrary(ctx, lib); err != nil {
		t.Fatal(err)
	}
	if l, err := s.Library(ctx, lib.ID); err != nil || !l.OnlinePictures {
		t.Errorf("got %+v, %v", l, err)
	}
}
