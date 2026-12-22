package mediaserver

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/device"
	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/upnp"
)

const (
	browseMetadata = "BrowseMetadata"
	browseChildren = "BrowseDirectChildren"

	// maxObjects limits one answer, even if everything was asked for. The
	// total tells a device that there's more to ask for.
	maxObjects = 5000
	// maxAnswer is how large that may become. It's more than 5000 ordinary
	// objects take.
	maxAnswer = 8 << 20

	rootID = "0" // UPnP decides this
)

var (
	errNoObject    = &upnp.Error{Code: 701, Description: "No such object"}
	errNoContainer = &upnp.Error{Code: 710, Description: "No such container"}
	errBadCriteria = &upnp.Error{Code: 708, Description: "Unsupported or invalid search criteria"}
	errBadSort     = &upnp.Error{Code: 709, Description: "Unsupported or invalid sort criteria"}
)

// objectID names something in the directory. Devices remember these, so they
// are made of database keys, which last. Never change what one means.
//
//	0          the root
//	l3         library 3
//	l3-album   every album in library 3; likewise for other kinds
//	l3-all     every item in library 3
//	c42        container 42, such as one album or folder
//	i99        item 99
//	p          every playlist
//	p7         playlist 7
//
// Something has the same ID wherever it's listed, and that goes for an item in
// a playlist too, even if it's there twice.
type objectID struct {
	what byte // 'l', 'c', 'i' or 'p'
	key  int64
	view string // of a library
}

const (
	everything  = "all" // the view with every item
	playlistsID = "p"
)

func (id objectID) String() string {
	s := string(id.what) + strconv.FormatInt(id.key, 10)
	if id.view != "" {
		s += "-" + id.view
	}
	return s
}

func parseID(s string) (objectID, bool) {
	if s == "" {
		return objectID{}, false
	}
	key, view, _ := strings.Cut(s[1:], "-")
	n, err := strconv.ParseInt(key, 10, 64)
	id := objectID{s[0], n, view}
	// Only the usual way of writing it will do.
	return id, err == nil && n > 0 && strings.ContainsRune("lcip", rune(id.what)) && (view == "" || id.what == 'l') && id.String() == s
}

// view is one way of looking through a library.
type view struct {
	name  string // a store.ContainerKind, or everything
	title string
}

// views lists the ways to look through each kind of library. The library's
// folders come after these.
var views = map[media.LibraryKind][]view{
	media.Videos: {{everything, "All videos"}, {string(store.Series), "Series"}},
	media.Music:  {{string(store.Artist), "Artists"}, {string(store.Album), "Albums"}, {everything, "All songs"}},
	media.Photos: {{string(store.Year), "By date"}, {everything, "All photos and videos"}},
}

// listing is part of the directory, ready to send.
type listing struct {
	objects []upnp.Object
	total   int
}

func (s *Server) browse(r *http.Request, in map[string]string) ([]string, error) {
	sort, err := parseSort(in["SortCriteria"])
	if err != nil {
		return nil, err
	}
	urls := s.urlsFor(r)
	return s.answer(r, in, func(ctx context.Context, p store.Page) (listing, error) {
		if in["BrowseFlag"] == browseMetadata {
			o, err := s.object(ctx, in["ObjectID"], urls)
			return listing{[]upnp.Object{o}, 1}, err
		}
		return s.children(ctx, in["ObjectID"], sort, p, urls)
	})
}

// answer runs a query, and puts what it finds in the form that Browse and
// Search return.
func (s *Server) answer(r *http.Request, in map[string]string, list func(context.Context, store.Page) (listing, error)) ([]string, error) {
	page := store.Page{Limit: maxObjects}
	// These are known to be numbers.
	page.Offset, _ = strconv.Atoi(in["StartingIndex"])
	if n, _ := strconv.Atoi(in["RequestedCount"]); n > 0 {
		page.Limit = min(n, maxObjects)
	}
	var out []string
	err := s.limited(r.Context(), from(r), func(ctx context.Context) error {
		// Reading this first means that a change in the meantime makes the
		// device look again, rather than miss it.
		update, err := s.Library.UpdateID(ctx)
		if err != nil {
			return err
		}
		l, err := list(ctx, page)
		if err != nil {
			return err
		}
		var text string
		text, l.objects = fitting(l.objects, upnp.ParseFilter(in["Filter"]))
		out = []string{text, number(len(l.objects)), number(l.total), number(update)}
		return nil
	})
	return out, err
}

// found turns the store's error into one for devices.
func found(err error, missing *upnp.Error) error {
	if errors.Is(err, store.ErrNotFound) {
		return missing
	}
	return err
}

// object returns one object, as part of the container it belongs to.
func (s *Server) object(ctx context.Context, id string, u urls) (upnp.Object, error) {
	switch id {
	case rootID:
		libs, err := s.Library.Libraries(ctx)
		if err != nil {
			return upnp.Object{}, err
		}
		lists, err := s.Library.Playlists(ctx)
		return folder(rootID, "-1", s.Name, len(libs)+min(len(lists), 1)), err
	case playlistsID:
		lists, err := s.Library.Playlists(ctx)
		return playlistsFolder(len(lists)), err
	}
	parsed, ok := parseID(id)
	if !ok {
		return upnp.Object{}, errNoObject
	}
	switch {
	case parsed.what == 'p':
		p, err := s.Library.Playlist(ctx, parsed.key)
		return playlistObject(p, u), found(err, errNoObject)
	case parsed.what == 'i':
		i, err := s.Library.Item(ctx, parsed.key)
		if err != nil {
			return upnp.Object{}, found(err, errNoObject)
		}
		home := objectID{'c', i.FolderID, ""}
		if i.FolderID == 0 {
			home = objectID{'l', i.LibraryID, everything}
		}
		return s.itemObject(i, home.String(), u, s.Convert.Outputs(false)), nil
	case parsed.what == 'c':
		c, err := s.Library.Container(ctx, parsed.key)
		if err != nil {
			return upnp.Object{}, found(err, errNoObject)
		}
		return containerObject(c, homeOf(c), u), nil
	}
	lib, err := s.Library.Library(ctx, parsed.key)
	if err != nil {
		return upnp.Object{}, found(err, errNoObject)
	}
	if parsed.view == "" {
		return s.libraryObject(ctx, lib)
	}
	inside, err := s.libraryViews(ctx, lib)
	if err != nil {
		return upnp.Object{}, err
	}
	if i := slices.IndexFunc(inside, func(o upnp.Object) bool { return o.ID == id }); i >= 0 {
		return inside[i], nil
	}
	// It may be empty now, but a device can still have it on screen.
	for _, v := range views[lib.Kind] {
		if v.name == parsed.view {
			return folder(id, objectID{'l', lib.ID, ""}.String(), v.title, 0), nil
		}
	}
	return upnp.Object{}, errNoObject
}

// children lists what's directly inside a container.
func (s *Server) children(ctx context.Context, id string, sort []store.Order, p store.Page, u urls) (listing, error) {
	if id == rootID {
		libs, err := s.Library.Libraries(ctx)
		if err != nil {
			return listing{}, err
		}
		var all []upnp.Object
		for _, lib := range libs {
			o, err := s.libraryObject(ctx, lib)
			if err != nil {
				return listing{}, err
			}
			all = append(all, o)
		}
		lists, err := s.Library.Playlists(ctx)
		if err != nil {
			return listing{}, err
		}
		if len(lists) > 0 {
			all = append(all, playlistsFolder(len(lists)))
		}
		return part(all, sort, p), nil
	}
	if id == playlistsID {
		lists, err := s.Library.Playlists(ctx)
		var all []upnp.Object
		for _, p := range lists {
			all = append(all, playlistObject(p, u))
		}
		return part(all, sort, p), err
	}
	parsed, ok := parseID(id)
	if !ok {
		return listing{}, errNoObject
	}
	q := store.Query{Sort: sort, Page: p}
	switch parsed.what {
	case 'i':
		if _, err := s.Library.Item(ctx, parsed.key); err != nil {
			return listing{}, found(err, errNoObject)
		}
		return listing{}, errNoContainer // it's there, but holds nothing
	case 'c':
		q.In = parsed.key
	case 'p':
		q.List = parsed.key
	case 'l':
		lib, err := s.Library.Library(ctx, parsed.key)
		if err != nil {
			return listing{}, found(err, errNoObject)
		}
		if parsed.view == "" {
			all, err := s.libraryViews(ctx, lib)
			return part(all, sort, p), err
		}
		if !slices.ContainsFunc(views[lib.Kind], func(v view) bool { return v.name == parsed.view }) {
			return listing{}, errNoObject
		}
		q.LibraryID = lib.ID
		if q.ItemsOnly = parsed.view == everything; !q.ItemsOnly {
			q.Kind = store.ContainerKind(parsed.view)
		}
	}
	l, err := s.list(ctx, q, func(string) string { return id }, u)
	return l, found(err, errNoObject)
}

func (s *Server) libraryObject(ctx context.Context, lib store.Library) (upnp.Object, error) {
	o, err := s.Library.Overview(ctx, lib.ID)
	n := len(foldersFor(lib, o))
	if o.RootFolder != 0 {
		n++
	}
	return folder(objectID{'l', lib.ID, ""}.String(), rootID, lib.Name, n), err
}

// foldersFor returns a folder for each way to look through a library, leaving
// out any that would be empty.
func foldersFor(lib store.Library, o store.Overview) []upnp.Object {
	var all []upnp.Object
	for _, v := range views[lib.Kind] {
		n := o.Items
		if v.name != everything {
			n = o.Containers[store.ContainerKind(v.name)]
		}
		if n > 0 {
			all = append(all, folder(objectID{'l', lib.ID, v.name}.String(), objectID{'l', lib.ID, ""}.String(), v.title, n))
		}
	}
	return all
}

// libraryViews returns everything directly inside a library.
func (s *Server) libraryViews(ctx context.Context, lib store.Library) ([]upnp.Object, error) {
	o, err := s.Library.Overview(ctx, lib.ID)
	if err != nil {
		return nil, err
	}
	all := foldersFor(lib, o)
	if o.RootFolder != 0 {
		c, err := s.Library.Container(ctx, o.RootFolder)
		if errors.Is(err, store.ErrNotFound) {
			return all, nil // it has just gone
		}
		if err != nil {
			return nil, err
		}
		all = append(all, containerObject(c, homeOf(c), urls{profile: device.Unknown()}))
	}
	return all, nil
}

// list runs a query. parent gives the ID of the container that an object is
// listed in, from the ID of the one it belongs to.
func (s *Server) list(ctx context.Context, q store.Query, parent func(home string) string, u urls) (listing, error) {
	found, err := s.Library.List(ctx, q)
	if err != nil {
		return listing{}, err
	}
	l := listing{total: found.Total}
	outputs := s.Convert.Outputs(false)
	for _, c := range found.Containers {
		l.objects = append(l.objects, containerObject(c, parent(homeOf(c)), u))
	}
	for _, i := range found.Items {
		l.objects = append(l.objects, s.itemObject(i, parent(objectID{'c', i.FolderID, ""}.String()), u, outputs))
	}
	return l, nil
}

// part returns a page of a list that is short enough to make whole.
func part(all []upnp.Object, sort []store.Order, p store.Page) listing {
	// Only the title differs between these.
	if i := slices.IndexFunc(sort, func(o store.Order) bool { return o.By == store.ByTitle }); i >= 0 {
		slices.SortStableFunc(all, func(a, b upnp.Object) int {
			n := cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
			if sort[i].Desc {
				return -n
			}
			return n
		})
	}
	from := min(p.Offset, len(all))
	return listing{all[from:min(from+p.Limit, len(all))], len(all)}
}

func folder(id, parent, title string, children int) upnp.Object {
	return upnp.Object{ID: id, ParentID: parent, Title: title, Class: upnp.StorageFolder, Container: true, Children: children}
}

// playlistsFolder holds the playlists that users share. It's only listed if
// there are any.
func playlistsFolder(children int) upnp.Object {
	return folder(playlistsID, rootID, "Playlists", children)
}

func playlistObject(p store.SharedPlaylist, u urls) upnp.Object {
	id := objectID{'p', p.ID, ""}.String()
	return upnp.Object{
		ID: id, ParentID: playlistsID, Title: p.Name, Class: "object.container.playlistContainer", Container: true, Children: p.Items, Art: u.art(id),
	}
}

// homeOf returns the ID of the container that another belongs to.
func homeOf(c store.SharedContainer) string {
	switch {
	case c.ParentID != 0:
		return objectID{'c', c.ParentID, ""}.String()
	case c.Kind == store.Folder:
		return objectID{'l', c.LibraryID, ""}.String()
	}
	return objectID{'l', c.LibraryID, string(c.Kind)}.String()
}

// classes gives the UPnP class of each kind of item and container. Those with
// no class of their own are folders, which every device understands.
var classes = map[string]string{
	string(media.Video): upnp.Class(media.Video),
	string(media.Audio): upnp.Class(media.Audio),
	string(media.Photo): upnp.Class(media.Photo),

	string(store.Folder): upnp.StorageFolder,
	string(store.Artist): "object.container.person.musicArtist",
	string(store.Album):  "object.container.album.musicAlbum",
	string(store.Series): upnp.StorageFolder,
	string(store.Season): upnp.StorageFolder,
	string(store.Year):   upnp.StorageFolder,
	string(store.Month):  "object.container.album.photoAlbum",
}

func containerObject(c store.SharedContainer, parent string, u urls) upnp.Object {
	id := objectID{'c', c.ID, ""}.String()
	o := upnp.Object{ID: id, ParentID: parent, Title: c.Title, Class: classes[string(c.Kind)], Container: true, Children: c.Children}
	if c.Kind == store.Album {
		o.Artist = c.ParentTitle
	}
	if c.Kind != store.Folder {
		o.Art = u.art(id)
	}
	return o
}

// fitting writes as many objects as an answer has room for, and at least one.
// It returns those too.
func fitting(all []upnp.Object, f upnp.Filter) (string, []upnp.Object) {
	for {
		text := upnp.DIDL(all, f)
		if len(text) <= maxAnswer || len(all) < 2 {
			return text, all
		}
		all = all[:len(all)/2]
	}
}
