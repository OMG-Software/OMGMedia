package subsonic

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/playback"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/stream"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
)

const (
	// mostConversions is how many an app may have at once. Most fetch the next
	// song before the last has ended.
	mostConversions = 2
	slotWait        = 10 * time.Second
)

// anything is what an app can play, as it doesn't say. One that can't play
// something asks for another format.
var anything = playback.Capabilities{Containers: []playback.ContainerSupport{{Name: playback.Any, Audio: []string{playback.Any}}}}

// formats are our names for what apps call them, where they differ.
var formats = map[string]string{"m4a": media.MP4, "oga": media.Ogg, "opus": media.Ogg}

// preferences puts what an app asks for in our words.
func (s *Server) preferences(r *request) (playback.Preferences, time.Duration, error) {
	format := strings.ToLower(r.params.Get("format"))
	if format == "raw" {
		return playback.Preferences{}, 0, nil // the file as it is
	}
	rate, err := r.count("maxBitRate", 0)
	if err != nil {
		return playback.Preferences{}, 0, err
	}
	start, err := r.position("timeOffset", time.Second)
	if err != nil {
		return playback.Preferences{}, 0, err
	}
	p := playback.Preferences{SoundBitRate: int64(rate) * 1000, InMiddle: start > 0}
	for _, o := range s.Convert.Outputs(false) {
		if o == media.MP3 || o == media.ADTS {
			p.Outputs = append(p.Outputs, o)
		}
	}
	// It ends up in a message, so only pass on what looks like a format.
	if len(format) <= 8 && strings.Trim(format, "abcdefghijklmnopqrstuvwxyz0123456789") == "" {
		p.Format = format
		if ours, ok := formats[format]; ok {
			p.Format = ours
		}
	}
	for _, o := range p.Outputs {
		if o == p.Format {
			p.Outputs = []string{o} // and not the other, even if it's better
			break
		}
	}
	return p, start, nil
}

// stream sends a song to play. That doesn't mean that anyone hears it, as apps
// fetch songs early and keep copies.
func (s *Server) stream(w http.ResponseWriter, r *request) (*response, error) {
	id, err := r.id("id", 'i')
	if err != nil {
		return nil, err
	}
	song, err := s.Store.Song(r.Context(), r.User.ID, id.key)
	if err != nil {
		return nil, err
	}
	lib, err := s.Store.Library(r.Context(), song.LibraryID)
	if err != nil {
		return nil, err
	}
	want, start, err := s.preferences(r)
	if err != nil {
		return nil, err
	}
	if start > 0 && start >= song.Duration {
		return nil, problem(codeGeneric, "That's after the end of the song.")
	}
	plan := playback.Decide(playback.Media{Kind: song.Kind, Container: media.Container(song.Path, song.Info), Info: song.Info}, anything, want)
	switch plan.Method {
	case playback.Direct:
		return nil, s.original(w, r, lib, song, "played by ")
	case playback.None:
		return nil, problem(codeGeneric, "This can't be played.")
	}

	h := w.Header()
	h.Set("Content-Type", media.MIMEType("song"+media.Extension(plan.Container)))
	h.Set("Accept-Ranges", "none")
	h.Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK) // and nothing is converted
		return nil, nil
	}
	slot, leave, err := s.slot(r)
	if err != nil {
		return nil, err
	}
	defer leave()
	owner := transcode.Owner{ID: "app:" + strconv.FormatInt(r.PasswordID, 10) + ":" + strconv.Itoa(slot), Name: r.User.Name, Jobs: 1, Guest: true}
	defer s.Convert.Release(owner.ID)
	job, err := s.Convert.Open(r.Context(), transcode.Request{
		Owner:  owner,
		Source: transcode.Source{ItemID: song.ID, Title: song.Title, Root: lib.Root, Path: song.Path, Info: song.Info},
		Plan:   plan, Start: start,
	})
	if err != nil {
		return nil, err
	}
	return nil, job.Send(w, r.Request, http.StatusOK)
}

// slot waits until an app may convert one more song. A player that seeks asks
// for the new place before it lets go of the old one.
func (s *Server) slot(r *request) (n int, leave func(), err error) {
	s.mu.Lock()
	free := s.slots[r.PasswordID]
	if free == nil {
		free = make(chan int, mostConversions)
		for i := range mostConversions {
			free <- i
		}
		if s.slots == nil {
			s.slots = map[int64]chan int{}
		}
		s.slots[r.PasswordID] = free
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), slotWait)
	defer cancel()
	select {
	case n := <-free:
		return n, func() { free <- n }, nil
	case <-ctx.Done():
		return 0, nil, errors.Join(transcode.ErrBusy, ctx.Err())
	}
}

// original sends a song's file. use says what for, to admins who want to change
// the file.
func (s *Server) original(w http.ResponseWriter, r *request, lib store.Library, song store.Song, use string) error {
	if r.Method == http.MethodGet && s.Uses != nil {
		defer s.Uses.Begin(filepath.Join(lib.Root, filepath.FromSlash(song.Path)), use+r.User.Name)()
	}
	w.Header().Set("Cache-Control", "private, no-cache")
	return stream.File(w, r.Request, lib.Root, song.Path)
}

func (s *Server) download(w http.ResponseWriter, r *request) (*response, error) {
	id, err := r.id("id", 'i')
	if err != nil {
		return nil, err
	}
	song, err := s.Store.Song(r.Context(), r.User.ID, id.key)
	if err != nil {
		return nil, err
	}
	lib, err := s.Store.Library(r.Context(), song.LibraryID)
	if err != nil {
		return nil, err
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(toSong(song).Path)}))
	if err := s.original(w, r, lib, song, "downloaded by "); err != nil {
		w.Header().Del("Content-Disposition")
		return nil, err
	}
	return nil, nil
}

// coverArt sends the picture of anything that has an ID.
func (s *Server) coverArt(w http.ResponseWriter, r *request) (*response, error) {
	id, err := r.id("id", 'i', 'c', 's', 'p')
	if err != nil {
		return nil, err
	}
	wanted, err := r.count("size", artwork.Small.Height)
	if err != nil {
		return nil, err
	}
	size := artwork.Medium
	for _, smaller := range []artwork.Size{artwork.Small, artwork.Thumbnail} {
		if wanted <= smaller.Height {
			size = smaller
		}
	}
	var items []int64
	switch id.what {
	case 'i':
		items = []int64{id.key}
	case 'p':
		if _, err := s.Store.Playlist(r.Context(), r.User.ID, id.key); err != nil {
			return nil, err
		}
		items, err = s.Store.PlaylistRepresentatives(r.Context(), id.key)
	default:
		if _, err := s.musicContainer(r, id.key); err != nil {
			return nil, err
		}
		items, err = s.Store.Representatives(r.Context(), id.key)
	}
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		song, err := s.Store.Song(r.Context(), r.User.ID, item)
		if errors.Is(err, store.ErrNotFound) {
			continue // a playlist can have films in it
		}
		if err != nil {
			return nil, err
		}
		if err := s.picture(w, r, song, size); !errors.Is(err, artwork.ErrNone) {
			return nil, err
		}
	}
	return nil, artwork.ErrNone
}

func (s *Server) picture(w http.ResponseWriter, r *request, song store.Song, size artwork.Size) error {
	lib, err := s.Store.Library(r.Context(), song.LibraryID)
	if err != nil {
		return err
	}
	f, info, err := s.Store.ItemFile(r.Context(), song.ID)
	if err != nil {
		return err
	}
	return stream.Artwork(w, r.Request, s.Artwork, s.Store.Picture, lib.Root, f, info, size)
}
