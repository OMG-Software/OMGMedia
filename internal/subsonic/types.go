package subsonic

import (
	"cmp"
	"fmt"
	"path"
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// The names and the shapes of these are those of the API. What's marked with
// omitempty may be left out.

type extension struct {
	Name     string `xml:"name,attr" json:"name"`
	Versions []int  `xml:"versions" json:"versions"`
}

type license struct {
	Valid bool `xml:"valid,attr" json:"valid"`
}

type tokenInfo struct {
	Username string `xml:"username,attr" json:"username"`
}

type user struct {
	Username            string  `xml:"username,attr" json:"username"`
	ScrobblingEnabled   bool    `xml:"scrobblingEnabled,attr" json:"scrobblingEnabled"`
	AdminRole           bool    `xml:"adminRole,attr" json:"adminRole"`
	SettingsRole        bool    `xml:"settingsRole,attr" json:"settingsRole"`
	DownloadRole        bool    `xml:"downloadRole,attr" json:"downloadRole"`
	UploadRole          bool    `xml:"uploadRole,attr" json:"uploadRole"`
	PlaylistRole        bool    `xml:"playlistRole,attr" json:"playlistRole"`
	CoverArtRole        bool    `xml:"coverArtRole,attr" json:"coverArtRole"`
	CommentRole         bool    `xml:"commentRole,attr" json:"commentRole"`
	PodcastRole         bool    `xml:"podcastRole,attr" json:"podcastRole"`
	StreamRole          bool    `xml:"streamRole,attr" json:"streamRole"`
	JukeboxRole         bool    `xml:"jukeboxRole,attr" json:"jukeboxRole"`
	ShareRole           bool    `xml:"shareRole,attr" json:"shareRole"`
	VideoConversionRole bool    `xml:"videoConversionRole,attr" json:"videoConversionRole"`
	Folder              []int64 `xml:"folder" json:"folder"`
}

type musicFolders struct {
	Folders []musicFolder `xml:"musicFolder" json:"musicFolder"`
}

type musicFolder struct {
	ID   int64  `xml:"id,attr" json:"id"`
	Name string `xml:"name,attr" json:"name"`
}

type indexes struct {
	IgnoredArticles string  `xml:"ignoredArticles,attr" json:"ignoredArticles"`
	LastModified    int64   `xml:"lastModified,attr" json:"lastModified"` // Unix milliseconds
	Index           []index `xml:"index" json:"index"`
	Child           []child `xml:"child" json:"child,omitempty"`
}

type artists struct {
	IgnoredArticles string  `xml:"ignoredArticles,attr" json:"ignoredArticles"`
	Index           []index `xml:"index" json:"index"`
}

type index struct {
	Name    string   `xml:"name,attr" json:"name"`
	Artists []artist `xml:"artist" json:"artist"`
}

type directory struct {
	ID     string  `xml:"id,attr" json:"id"`
	Parent string  `xml:"parent,attr,omitempty" json:"parent,omitempty"`
	Name   string  `xml:"name,attr" json:"name"`
	Child  []child `xml:"child" json:"child"`
}

type genres struct {
	Genre []genre `xml:"genre" json:"genre"`
}

type genre struct {
	SongCount  int    `xml:"songCount,attr" json:"songCount"`
	AlbumCount int    `xml:"albumCount,attr" json:"albumCount"`
	Value      string `xml:",chardata" json:"value"`
}

type named struct {
	Name string `xml:"name,attr" json:"name"`
}

type artistRef struct {
	ID   string `xml:"id,attr" json:"id"`
	Name string `xml:"name,attr" json:"name"`
}

type artist struct {
	ID         string  `xml:"id,attr" json:"id"`
	Name       string  `xml:"name,attr" json:"name"`
	CoverArt   string  `xml:"coverArt,attr,omitempty" json:"coverArt,omitempty"`
	AlbumCount *int    `xml:"albumCount,attr" json:"albumCount,omitempty"` // not for a folder
	Starred    string  `xml:"starred,attr,omitempty" json:"starred,omitempty"`
	Album      []album `xml:"album" json:"album,omitempty"`
}

type album struct {
	ID            string      `xml:"id,attr" json:"id"`
	Name          string      `xml:"name,attr" json:"name"`
	Artist        string      `xml:"artist,attr,omitempty" json:"artist,omitempty"`
	ArtistID      string      `xml:"artistId,attr,omitempty" json:"artistId,omitempty"`
	CoverArt      string      `xml:"coverArt,attr,omitempty" json:"coverArt,omitempty"`
	SongCount     int         `xml:"songCount,attr" json:"songCount"`
	Duration      int         `xml:"duration,attr" json:"duration"` // seconds
	PlayCount     int         `xml:"playCount,attr,omitempty" json:"playCount,omitempty"`
	Created       string      `xml:"created,attr" json:"created"`
	Starred       string      `xml:"starred,attr,omitempty" json:"starred,omitempty"`
	Year          int         `xml:"year,attr,omitempty" json:"year,omitempty"`
	Genre         string      `xml:"genre,attr,omitempty" json:"genre,omitempty"`
	Played        string      `xml:"played,attr,omitempty" json:"played,omitempty"`
	DisplayArtist string      `xml:"displayArtist,attr" json:"displayArtist"`
	Genres        []named     `xml:"genres" json:"genres"`
	Artists       []artistRef `xml:"artists" json:"artists"`
	Song          []child     `xml:"song" json:"song,omitempty"`
}

// child is a song, or something with songs in it.
type child struct {
	ID                 string      `xml:"id,attr" json:"id"`
	Parent             string      `xml:"parent,attr,omitempty" json:"parent,omitempty"`
	IsDir              bool        `xml:"isDir,attr" json:"isDir"`
	Title              string      `xml:"title,attr" json:"title"`
	Album              string      `xml:"album,attr,omitempty" json:"album,omitempty"`
	Artist             string      `xml:"artist,attr,omitempty" json:"artist,omitempty"`
	Track              int         `xml:"track,attr,omitempty" json:"track,omitempty"`
	Year               int         `xml:"year,attr,omitempty" json:"year,omitempty"`
	Genre              string      `xml:"genre,attr,omitempty" json:"genre,omitempty"`
	CoverArt           string      `xml:"coverArt,attr,omitempty" json:"coverArt,omitempty"`
	Size               int64       `xml:"size,attr,omitempty" json:"size,omitempty"`
	ContentType        string      `xml:"contentType,attr,omitempty" json:"contentType,omitempty"`
	Suffix             string      `xml:"suffix,attr,omitempty" json:"suffix,omitempty"`
	Duration           int         `xml:"duration,attr,omitempty" json:"duration,omitempty"` // seconds
	BitRate            int64       `xml:"bitRate,attr,omitempty" json:"bitRate,omitempty"`   // kbit/s
	BitDepth           int         `xml:"bitDepth,attr,omitempty" json:"bitDepth,omitempty"`
	SamplingRate       int         `xml:"samplingRate,attr,omitempty" json:"samplingRate,omitempty"`
	ChannelCount       int         `xml:"channelCount,attr,omitempty" json:"channelCount,omitempty"`
	Path               string      `xml:"path,attr,omitempty" json:"path,omitempty"`
	PlayCount          int         `xml:"playCount,attr,omitempty" json:"playCount,omitempty"`
	Played             string      `xml:"played,attr,omitempty" json:"played,omitempty"`
	DiscNumber         int         `xml:"discNumber,attr,omitempty" json:"discNumber,omitempty"`
	Created            string      `xml:"created,attr,omitempty" json:"created,omitempty"`
	Starred            string      `xml:"starred,attr,omitempty" json:"starred,omitempty"`
	AlbumID            string      `xml:"albumId,attr,omitempty" json:"albumId,omitempty"`
	ArtistID           string      `xml:"artistId,attr,omitempty" json:"artistId,omitempty"`
	Type               string      `xml:"type,attr,omitempty" json:"type,omitempty"`
	MediaType          string      `xml:"mediaType,attr,omitempty" json:"mediaType,omitempty"`
	IsVideo            bool        `xml:"isVideo,attr" json:"isVideo"`
	SortName           string      `xml:"sortName,attr" json:"sortName"`
	DisplayArtist      string      `xml:"displayArtist,attr" json:"displayArtist"`
	DisplayAlbumArtist string      `xml:"displayAlbumArtist,attr" json:"displayAlbumArtist"`
	Genres             []named     `xml:"genres" json:"genres"`
	Artists            []artistRef `xml:"artists" json:"artists"`
	AlbumArtists       []artistRef `xml:"albumArtists" json:"albumArtists"`

	// Of something that's playing now.
	Username   string `xml:"username,attr,omitempty" json:"username,omitempty"`
	MinutesAgo *int   `xml:"minutesAgo,attr" json:"minutesAgo,omitempty"`
	PlayerID   int    `xml:"playerId,attr,omitempty" json:"playerId,omitempty"`
	PlayerName string `xml:"playerName,attr,omitempty" json:"playerName,omitempty"`
}

type albumList struct {
	Album []child `xml:"album" json:"album"`
}

type albumList2 struct {
	Album []album `xml:"album" json:"album"`
}

type songs struct {
	Song []child `xml:"song" json:"song"`
}

type nowPlayingList struct {
	Entry []child `xml:"entry" json:"entry"`
}

// found is for searches and stars. The first form has albums as folders.
type found struct {
	Artist []artist `xml:"artist" json:"artist"`
	Album  []child  `xml:"album" json:"album"`
	Song   []child  `xml:"song" json:"song"`
}

type found2 struct {
	Artist []artist `xml:"artist" json:"artist"`
	Album  []album  `xml:"album" json:"album"`
	Song   []child  `xml:"song" json:"song"`
}

type playlists struct {
	Playlist []playlist `xml:"playlist" json:"playlist"`
}

type playlist struct {
	ID        string  `xml:"id,attr" json:"id"`
	Name      string  `xml:"name,attr" json:"name"`
	Owner     string  `xml:"owner,attr" json:"owner"`
	Public    bool    `xml:"public,attr" json:"public"`
	ReadOnly  bool    `xml:"readonly,attr" json:"readonly"`
	SongCount int     `xml:"songCount,attr" json:"songCount"`
	Duration  int     `xml:"duration,attr" json:"duration"` // seconds
	Created   string  `xml:"created,attr" json:"created"`
	Changed   string  `xml:"changed,attr" json:"changed"`
	CoverArt  string  `xml:"coverArt,attr,omitempty" json:"coverArt,omitempty"`
	Entry     []child `xml:"entry" json:"entry,omitempty"`
}

type playQueue struct {
	Current      string  `xml:"current,attr,omitempty" json:"current,omitempty"`
	CurrentIndex *int    `xml:"currentIndex,attr" json:"currentIndex,omitempty"`
	Position     int64   `xml:"position,attr" json:"position"` // milliseconds
	Username     string  `xml:"username,attr" json:"username"`
	Changed      string  `xml:"changed,attr" json:"changed"`
	ChangedBy    string  `xml:"changedBy,attr" json:"changedBy"`
	Entry        []child `xml:"entry" json:"entry"`
}

type scanStatus struct {
	Scanning bool `xml:"scanning,attr" json:"scanning"`
	Count    int  `xml:"count,attr" json:"count"`
}

// each converts every element of a list. It never returns nil, which would be
// null in JSON.
func each[A, B any](list []A, f func(A) B) []B {
	out := make([]B, len(list))
	for i, a := range list {
		out[i] = f(a)
	}
	return out
}

func genreNames(all []string) []named { return each(all, func(g string) named { return named{g} }) }

func first(all []string) string {
	if len(all) == 0 {
		return ""
	}
	return all[0]
}

// noAlbum is what an artist's songs that aren't in an album are shown in.
const noAlbum = "Songs without an album"

func toSong(s store.Song) child {
	names := media.Genres(s.Info.Tags["genre"])
	extension := path.Ext(s.Path)
	c := child{
		ID: song(s.ID).String(), Parent: container(s.FolderID).String(), Title: s.Title, SortName: s.SortTitle,
		Album: s.Album, Artist: cmp.Or(s.Artist, s.AlbumArtist), AlbumID: container(s.AlbumID).String(), ArtistID: container(s.ArtistID).String(),
		Track: s.Track, DiscNumber: s.Disc, Year: s.Year, Genre: first(names), Genres: genreNames(names),
		CoverArt: song(s.ID).String(), Size: s.Size, ContentType: media.MIMEType(s.Path), Suffix: strings.ToLower(strings.TrimPrefix(extension, ".")),
		Duration: int(s.Duration.Seconds()), BitRate: s.Info.BitRate / 1000, PlayCount: s.Plays, Played: at(s.Played),
		Created: at(s.Added), Starred: at(s.Starred), Type: "music", MediaType: "song",
		Artists: []artistRef{}, AlbumArtists: []artistRef{},
	}
	c.DisplayArtist, c.DisplayAlbumArtist = c.Artist, s.AlbumArtist
	if s.ArtistID != 0 {
		if s.AlbumID == 0 {
			c.AlbumID = objectID{'s', s.ArtistID}.String()
		}
		c.AlbumArtists = []artistRef{{c.ArtistID, s.AlbumArtist}}
		if strings.EqualFold(c.Artist, s.AlbumArtist) {
			c.Artists = c.AlbumArtists // others needn't have an ID
		}
	}
	if a, ok := s.Info.Main(media.AudioStream); ok {
		c.BitDepth, c.SamplingRate, c.ChannelCount = a.BitDepth, a.SampleRate, a.Channels
		if a.BitRate > 0 {
			c.BitRate = a.BitRate / 1000
		}
	}
	// Apps name the files that they keep after this. It's not the real path,
	// which is only for admins.
	name := s.Title
	if s.Track > 0 {
		name = fmt.Sprintf("%02d - %s", s.Track, name)
	}
	c.Path = path.Join(folderName(cmp.Or(s.AlbumArtist, s.Artist, "Unknown artist")), folderName(cmp.Or(s.Album, noAlbum)), folderName(name+strings.ToLower(extension)))
	return c
}

// folderName makes a title into one part of a path.
func folderName(title string) string {
	title = strings.Trim(strings.NewReplacer("/", "_", "\\", "_").Replace(title), " .")
	return cmp.Or(title, "_")
}

func toAlbum(a store.MusicAlbum) album {
	out := album{
		ID: container(a.ID).String(), Name: a.Title, Artist: a.ParentTitle, ArtistID: container(a.ParentID).String(), CoverArt: container(a.ID).String(),
		SongCount: a.Songs, Duration: int(a.Duration.Seconds()), PlayCount: a.Plays, Created: at(a.Added), Starred: at(a.Starred), Year: a.Year,
		Genre: first(a.Genres), Played: at(a.Played), DisplayArtist: a.ParentTitle, Genres: genreNames(a.Genres), Artists: []artistRef{},
	}
	if a.ParentID != 0 {
		out.Artists = []artistRef{{out.ArtistID, a.ParentTitle}}
	}
	return out
}

// toFolder is an album for the part of the API that only knows folders.
func toFolder(a store.MusicAlbum) child {
	b := toAlbum(a)
	return child{
		ID: b.ID, Parent: b.ArtistID, IsDir: true, Title: b.Name, Album: b.Name, Artist: b.Artist, Year: b.Year, Genre: b.Genre, CoverArt: b.CoverArt,
		Duration: b.Duration, PlayCount: b.PlayCount, Played: b.Played, Created: b.Created, Starred: b.Starred, AlbumID: b.ID, ArtistID: b.ArtistID,
		MediaType: "album", DisplayArtist: b.DisplayArtist, DisplayAlbumArtist: b.DisplayArtist, Genres: b.Genres, Artists: b.Artists, AlbumArtists: b.Artists,
	}
}

func toArtist(a store.MusicArtist) artist {
	count := a.Albums
	if a.Loose {
		count++
	}
	return artist{ID: container(a.ID).String(), Name: a.Title, CoverArt: container(a.ID).String(), AlbumCount: &count, Starred: at(a.Starred)}
}

func toContainer(c store.Container) child {
	return child{
		ID: container(c.ID).String(), Parent: container(c.ParentID).String(), IsDir: true, Title: c.Title, CoverArt: container(c.ID).String(),
		Genres: []named{}, Artists: []artistRef{}, AlbumArtists: []artistRef{},
	}
}
