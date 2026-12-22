package subsonic

import (
	"cmp"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/store"
)

// methods has everything that needs a login.
var methods map[string]method

func init() { // as they refer to each other through Name
	methods = map[string]method{
		"ping": (*Server).ping, "getLicense": (*Server).license, "tokenInfo": (*Server).tokenInfo, "getUser": (*Server).user,

		"getMusicFolders": (*Server).musicFolders, "getIndexes": (*Server).indexes, "getMusicDirectory": (*Server).folder,
		"getGenres": (*Server).genres, "getArtists": (*Server).artists, "getArtist": (*Server).artist, "getAlbum": (*Server).album, "getSong": (*Server).song,
		"getAlbumList": (*Server).albumList, "getAlbumList2": (*Server).albumList2, "getRandomSongs": (*Server).randomSongs, "getSongsByGenre": (*Server).songsByGenre,
		"search2": (*Server).search2, "search3": (*Server).search3, "getScanStatus": (*Server).scanStatus,

		"stream": (*Server).stream, "download": (*Server).download, "getCoverArt": (*Server).coverArt,

		"getPlaylists": (*Server).playlists, "getPlaylist": (*Server).playlist, "createPlaylist": (*Server).createPlaylist,
		"updatePlaylist": (*Server).updatePlaylist, "deletePlaylist": (*Server).deletePlaylist,

		"star": (*Server).star, "unstar": (*Server).unstar, "getStarred": (*Server).starred, "getStarred2": (*Server).starred2,
		"scrobble": (*Server).scrobble, "getNowPlaying": (*Server).nowPlaying,
		"savePlayQueue": (*Server).saveQueue, "getPlayQueue": (*Server).queue,
		"savePlayQueueByIndex": (*Server).saveQueueByIndex, "getPlayQueueByIndex": (*Server).queueByIndex,

		"getArtistInfo": empty(response{ArtistInfo: &nothing{}}), "getArtistInfo2": empty(response{ArtistInfo2: &nothing{}}),
		"getAlbumInfo": empty(response{AlbumInfo: &nothing{}}), "getAlbumInfo2": empty(response{AlbumInfo: &nothing{}}),
		"getSimilarSongs": empty(response{SimilarSongs: &nothing{}}), "getSimilarSongs2": empty(response{SimilarSongs2: &nothing{}}),
		"getTopSongs": empty(response{TopSongs: &nothing{}}), "getVideos": empty(response{Videos: &nothing{}}), "getLyrics": empty(response{Lyrics: &nothing{}}),
		"getBookmarks": empty(response{Bookmarks: &nothing{}}), "getPodcasts": empty(response{Podcasts: &nothing{}}),
		"getNewestPodcasts": empty(response{NewestPodcasts: &nothing{}}), "getInternetRadioStations": empty(response{InternetRadioStations: &nothing{}}),
		"getShares": empty(response{Shares: &nothing{}}),
	}
}

func empty(a response) method {
	return func(*Server, http.ResponseWriter, *request) (*response, error) {
		b := a // as every answer is filled in
		return &b, nil
	}
}

func (s *Server) tokenInfo(_ http.ResponseWriter, r *request) (*response, error) {
	return &response{TokenInfo: &tokenInfo{r.User.Name}}, nil
}

func (s *Server) user(_ http.ResponseWriter, r *request) (*response, error) {
	if name := r.params.Get("username"); name != "" && name != r.User.Name {
		return nil, problem(codeForbidden, "An app can only ask about its own user.")
	}
	libraries, err := s.musicLibraries(r)
	return &response{User: &user{
		Username: r.User.Name, ScrobblingEnabled: true, DownloadRole: true, PlaylistRole: true, StreamRole: true, // and nobody is an admin here
		Folder: each(libraries, func(l store.Library) int64 { return l.ID }),
	}}, err
}

func toPlaylist(p store.Playlist, total store.SongTotal, r *request) playlist {
	return playlist{
		ID: objectID{'p', p.ID}.String(), Name: p.Name, Owner: p.Owner, Public: p.Shared, ReadOnly: p.OwnerID != r.User.ID,
		SongCount: total.Songs, Duration: int(total.Duration.Seconds()), Created: at(p.Created), Changed: at(p.Changed), CoverArt: objectID{'p', p.ID}.String(),
	}
}

func (s *Server) playlists(_ http.ResponseWriter, r *request) (*response, error) {
	if name := r.params.Get("username"); name != "" && name != r.User.Name {
		return nil, problem(codeForbidden, "An app can only ask for its own user's playlists.")
	}
	all, err := s.Store.Playlists(r.Context(), r.User.ID)
	if err != nil {
		return nil, err
	}
	totals, err := s.Store.PlaylistTotals(r.Context())
	return &response{Playlists: &playlists{each(all, func(p store.Playlist) playlist { return toPlaylist(p, totals[p.ID], r) })}}, err
}

func (s *Server) playlist(_ http.ResponseWriter, r *request) (*response, error) {
	id, err := r.id("id", 'p')
	if err != nil {
		return nil, err
	}
	return s.sendPlaylist(r, id.key)
}

func (s *Server) sendPlaylist(r *request, id int64) (*response, error) {
	p, err := s.Store.Playlist(r.Context(), r.User.ID, id)
	if err != nil {
		return nil, err
	}
	songs, err := s.Store.PlaylistSongs(r.Context(), r.User.ID, id)
	total := store.SongTotal{Songs: len(songs)}
	for _, song := range songs {
		total.Duration += song.Duration
	}
	out := toPlaylist(p, total, r)
	out.Entry = each(songs, toSong)
	return &response{Playlist: &out}, err
}

// ownPlaylist finds a playlist that the user can change.
func (s *Server) ownPlaylist(r *request, name string) (store.Playlist, error) {
	id, err := r.id(name, 'p')
	if err != nil {
		return store.Playlist{}, err
	}
	p, err := s.Store.Playlist(r.Context(), r.User.ID, id.key)
	if err == nil && p.OwnerID != r.User.ID {
		err = errForbidden
	}
	return p, err
}

func playlistName(r *request, param string) (string, error) {
	name, ok := store.PlaylistName(r.params.Get(param))
	if !ok {
		return "", missing(param)
	}
	return name, nil
}

func (s *Server) publish(p store.Playlist, everyone bool) {
	if s.Playlist != nil {
		s.Playlist(p, everyone)
	}
}

// createPlaylist makes a playlist, or replaces the songs in one.
func (s *Server) createPlaylist(_ http.ResponseWriter, r *request) (*response, error) {
	songs, err := ids(r.params, "songId", 'i')
	if err != nil {
		return nil, err
	}
	if r.params.Get("playlistId") != "" {
		p, err := s.ownPlaylist(r, "playlistId")
		if err != nil {
			return nil, err
		}
		edit := store.PlaylistEdit{Add: songs, Replace: true}
		if r.params.Has("name") {
			name, err := playlistName(r, "name")
			if err != nil {
				return nil, err
			}
			edit.Name = &name
		}
		if err := s.Store.EditPlaylist(r.Context(), r.User.ID, p.ID, edit); err != nil {
			return nil, err
		}
		s.publish(p, p.Shared)
		return s.sendPlaylist(r, p.ID)
	}
	name, err := playlistName(r, "name")
	if err != nil {
		return nil, err
	}
	id, err := s.Store.MakePlaylist(r.Context(), r.User.ID, name, songs)
	if err != nil {
		return nil, err
	}
	s.publish(store.Playlist{ID: id, OwnerID: r.User.ID}, false)
	return s.sendPlaylist(r, id)
}

func (s *Server) updatePlaylist(_ http.ResponseWriter, r *request) (*response, error) {
	p, err := s.ownPlaylist(r, "playlistId")
	if err != nil {
		return nil, err
	}
	var edit store.PlaylistEdit
	if r.params.Has("name") {
		name, err := playlistName(r, "name")
		if err != nil {
			return nil, err
		}
		edit.Name = &name
	}
	everyone := p.Shared
	if r.params.Get("public") != "" {
		public, err := r.yes("public", false)
		if err != nil {
			return nil, err
		}
		edit.Shared = &public
		everyone = everyone || public
	}
	if edit.Add, err = ids(r.params, "songIdToAdd", 'i'); err != nil {
		return nil, err
	}
	for _, text := range r.params["songIndexToRemove"] {
		n, err := strconv.Atoi(text)
		if err != nil || n < 0 {
			return nil, missing("songIndexToRemove")
		}
		edit.Remove = append(edit.Remove, n)
	}
	if err := s.Store.EditPlaylist(r.Context(), r.User.ID, p.ID, edit); err != nil {
		return nil, err
	}
	s.publish(p, everyone)
	return &response{}, nil
}

func (s *Server) deletePlaylist(_ http.ResponseWriter, r *request) (*response, error) {
	p, err := s.ownPlaylist(r, "id")
	if err != nil {
		return nil, err
	}
	if err := s.Store.DeletePlaylist(r.Context(), p.ID); err != nil {
		return nil, err
	}
	s.publish(p, p.Shared)
	return &response{}, nil
}

func (s *Server) star(_ http.ResponseWriter, r *request) (*response, error) {
	return s.setStars(r, true)
}
func (s *Server) unstar(_ http.ResponseWriter, r *request) (*response, error) {
	return s.setStars(r, false)
}

// mostAtOnce is how many things can be given a star, or be played, in one
// request, as each has to be looked up.
const mostAtOnce = 1000

var errTooMany = problem(codeGeneric, "That's too many at once.")

func (s *Server) setStars(r *request, on bool) (*response, error) {
	var items, containers []int64
	all := slices.Concat(r.params["id"], r.params["albumId"], r.params["artistId"])
	if len(all) > mostAtOnce {
		return nil, errTooMany
	}
	for _, text := range all {
		id, ok := parseID(text)
		switch {
		case ok && id.what == 'i':
			if _, err := s.Store.Song(r.Context(), r.User.ID, id.key); err != nil && on {
				return nil, err
			}
			items = append(items, id.key)
		case ok && id.what == 'c':
			if _, err := s.musicContainer(r, id.key); err != nil && on {
				return nil, err
			}
			containers = append(containers, id.key)
		default:
			return nil, store.ErrNotFound
		}
	}
	if len(items)+len(containers) == 0 {
		return nil, missing("id")
	}
	if err := s.Store.SetStars(r.Context(), r.User.ID, items, containers, on); err != nil {
		return nil, err
	}
	call(s.Stars, r.User.ID)
	return &response{}, nil
}

// nowPlaying is what an app says that it's playing.
type nowPlaying struct {
	userID int64
	name   string // of the user
	client string
	item   int64
	since  time.Time
	until  time.Time
}

const (
	mostPlaying = 100
	// longestUse is how long an app can keep a file from being changed by
	// saying that it plays it.
	longestUse = 15 * time.Minute
)

// scrobble says that songs were played, or that one is being played now. Only
// this counts, and not that a song was sent.
func (s *Server) scrobble(_ http.ResponseWriter, r *request) (*response, error) {
	songs, err := ids(r.params, "id", 'i')
	if err != nil {
		return nil, err
	}
	if len(songs) == 0 {
		return nil, missing("id")
	}
	if len(songs) > mostAtOnce {
		return nil, errTooMany
	}
	submission, err := r.yes("submission", true)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	for i, id := range songs {
		song, err := s.Store.Song(r.Context(), r.User.ID, id)
		if errors.Is(err, store.ErrNotFound) && len(songs) > 1 {
			continue // an app that was offline sends many, and one may have gone since
		}
		if err != nil {
			return nil, err
		}
		if !submission {
			if err := s.playingNow(r, song, now); err != nil {
				return nil, err
			}
			continue
		}
		when := now
		if times := r.params["time"]; i < len(times) {
			ms, err := strconv.ParseInt(times[i], 10, 64)
			if err != nil || ms < 0 {
				return nil, missing("time")
			}
			if t := time.UnixMilli(ms); t.Before(now) {
				when = t
			}
		}
		if err := s.played(r, song, when); err != nil {
			return nil, err
		}
	}
	return &response{}, nil
}

func (s *Server) played(r *request, song store.Song, when time.Time) error {
	ctx, who := r.Context(), r.User.ID
	if err := s.Store.AddPlay(ctx, who, song.ID, when); err != nil {
		return err
	}
	all, err := s.Store.Progress(ctx, who, []int64{song.ID})
	if err != nil {
		return err
	}
	if s.Progress != nil {
		s.Progress(who, song.ID, all[song.ID])
	}
	return nil
}

func (s *Server) playingNow(r *request, song store.Song, now time.Time) error {
	lib, err := s.Store.Library(r.Context(), song.LibraryID)
	if err != nil {
		return err
	}
	if s.Uses != nil {
		s.Uses.Playing(filepath.Join(lib.Root, filepath.FromSlash(song.Path)), "played by "+r.User.Name, min(song.Duration, longestUse))
	}
	n := nowPlaying{r.User.ID, r.User.Name, r.client, song.ID, now, now.Add(cmp.Or(song.Duration, longestUse))}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.playing = slices.DeleteFunc(s.playing, func(o nowPlaying) bool {
		return !now.Before(o.until) || (o.userID == n.userID && o.client == n.client)
	})
	if len(s.playing) >= mostPlaying {
		s.playing = s.playing[1:]
	}
	s.playing = append(s.playing, n)
	return nil
}

// forgetPlaying is for a user who's gone. Call it with mu held.
func (s *Server) forgetPlaying(userID int64) {
	s.playing = slices.DeleteFunc(s.playing, func(o nowPlaying) bool { return o.userID == userID })
}

// nowPlaying lists what everyone plays in apps. Users see what each other cast
// too.
func (s *Server) nowPlaying(_ http.ResponseWriter, r *request) (*response, error) {
	s.mu.Lock()
	playing := slices.Clone(s.playing)
	s.mu.Unlock()
	out := &nowPlayingList{Entry: []child{}}
	now := time.Now()
	for i, n := range playing {
		if !now.Before(n.until) {
			continue
		}
		song, err := s.Store.Song(r.Context(), r.User.ID, n.item)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		c, ago := toSong(song), int(now.Sub(n.since).Minutes())
		c.Username, c.MinutesAgo, c.PlayerID, c.PlayerName = n.name, &ago, i+1, n.client
		out.Entry = append(out.Entry, c)
	}
	return &response{NowPlaying: out}, nil
}

func (s *Server) savedQueue(r *request) (*playQueue, store.PlayQueue, error) {
	q, err := s.Store.PlayQueue(r.Context(), r.User.ID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && len(q.Songs) == 0) {
		return nil, q, nil // an answer without one
	}
	return &playQueue{
		Position: q.Position.Milliseconds(), Username: r.User.Name, Changed: at(q.Changed), ChangedBy: q.By, Entry: each(q.Songs, toSong),
	}, q, err
}

func (s *Server) queue(_ http.ResponseWriter, r *request) (*response, error) {
	out, q, err := s.savedQueue(r)
	if out != nil && err == nil {
		out.Current = out.Entry[q.Current].ID
	}
	return &response{PlayQueue: out}, err
}

func (s *Server) queueByIndex(_ http.ResponseWriter, r *request) (*response, error) {
	out, q, err := s.savedQueue(r)
	if out != nil && err == nil {
		out.CurrentIndex = &q.Current
	}
	return &response{PlayQueueByIndex: out}, err
}

func (s *Server) saveQueue(_ http.ResponseWriter, r *request) (*response, error) {
	return s.save(r, func(songs []int64) (int, error) {
		id, ok := parseID(r.params.Get("current"))
		i := slices.Index(songs, id.key)
		if !ok || id.what != 'i' || i < 0 {
			return 0, missing("current")
		}
		return i, nil
	})
}

func (s *Server) saveQueueByIndex(_ http.ResponseWriter, r *request) (*response, error) {
	return s.save(r, func(songs []int64) (int, error) {
		i, err := r.count("currentIndex", len(songs))
		if err == nil && i >= len(songs) {
			err = missing("currentIndex")
		}
		return i, err
	})
}

// save keeps what a user is playing. current finds the place in the songs that
// it's at.
func (s *Server) save(r *request, current func([]int64) (int, error)) (*response, error) {
	songs, err := ids(r.params, "id", 'i')
	if err != nil {
		return nil, err
	}
	at := 0
	if len(songs) > 0 {
		if at, err = current(songs); err != nil {
			return nil, err
		}
	}
	position, err := r.position("position", time.Millisecond)
	if err != nil {
		return nil, err
	}
	return &response{}, s.Store.SavePlayQueue(r.Context(), r.User.ID, songs, at, position, r.client)
}
