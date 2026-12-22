package library

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/subtitle"
)

// entry is a media file found on disk.
type entry struct {
	path    string // relative to the library, with / separators
	size    int64
	modTime int64 // Unix nanoseconds
	sidecar string
	// subtitles are the files with those for a film. They have no IDs.
	subtitles []media.Subtitle
}

// listing is everything found in a library.
type listing struct {
	files []entry
	// unread holds files and directories that couldn't be read. What's there
	// is unknown, which isn't the same as gone.
	unread []string
}

func (l *listing) mayContain(file string) bool {
	for _, dir := range l.unread {
		if file == dir || strings.HasPrefix(file, dir+"/") {
			return true
		}
	}
	return false
}

// Ignored reports names that are never media: hidden files, which include
// the temporary files of rsync and browsers, and folders NAS systems create.
// Our own folder, with the trash, is also hidden.
func Ignored(name string) bool {
	switch name {
	case "@eaDir", "#recycle", "$RECYCLE.BIN", "System Volume Information", "lost+found":
		return true
	}
	return strings.HasPrefix(name, ".")
}

// walk lists the library at root. It calls enter with the full path of each
// directory before reading it, so a watch added there misses nothing.
//
// Symbolic links are ignored. They could lead outside the library, or round
// in circles. It fails only if root itself can't be read.
func walk(ctx context.Context, root string, kind media.LibraryKind, enter func(dir string)) (*listing, error) {
	l := &listing{}
	texts := map[string][]media.Subtitle{} // what could be subtitles, by folder
	var visit func(dir string) error
	visit = func(dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		full := filepath.Join(root, filepath.FromSlash(dir))
		enter(full)
		entries, err := os.ReadDir(full)
		if err != nil {
			return err
		}

		first := len(l.files)
		pictures := map[string]string{} // names by stem
		indexes := map[string]bool{}    // of DVD subtitles, by stem
		var folders []string            // that hold subtitles
		for _, e := range entries {
			name := e.Name()
			if Ignored(name) {
				continue
			}
			file := path.Join(dir, name)
			if e.IsDir() {
				err := visit(file)
				switch {
				case ctx.Err() != nil:
					return ctx.Err()
				case err != nil && !errors.Is(err, fs.ErrNotExist): // else deleted meanwhile
					l.unread = append(l.unread, file)
				case subtitle.IsFolder(name):
					folders = append(folders, file)
				}
				continue
			}
			if !e.Type().IsRegular() {
				continue
			}
			if strings.EqualFold(path.Ext(name), ".idx") {
				indexes[stem(name)] = true
			}
			k := media.KindOf(name)
			if k == media.Photo {
				if s := stem(name); pictures[s] == "" {
					pictures[s] = name
				}
			}
			text := kind.Accepts(media.Video) && subtitle.IsFile(name)
			if !kind.Accepts(k) && !text {
				continue
			}
			info, err := e.Info()
			if text {
				if err == nil {
					texts[dir] = append(texts[dir], media.Subtitle{Path: file, Size: info.Size(), ModTime: info.ModTime().UnixNano()})
				}
				continue
			}
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					l.unread = append(l.unread, file)
				}
				continue
			}
			l.files = append(l.files, entry{path: file, size: info.Size(), modTime: info.ModTime().UnixNano()})
		}
		if kind != media.Photos {
			// Subdirectories added files too, so check whose these are.
			for i := first; i < len(l.files); i++ {
				if f := &l.files[i]; path.Dir(f.path) == path.Clean(dir) {
					if name := findSidecar(path.Base(f.path), kind, pictures); name != "" {
						f.sidecar = path.Join(dir, name)
					}
				}
			}
		}
		// With an index beside it, a .sub file holds pictures and not text.
		texts[dir] = slices.DeleteFunc(texts[dir], func(s media.Subtitle) bool {
			return strings.EqualFold(path.Ext(s.Path), ".sub") && indexes[stem(path.Base(s.Path))]
		})
		if kind.Accepts(media.Video) {
			var films []*entry
			for i := first; i < len(l.files); i++ {
				if f := &l.files[i]; path.Dir(f.path) == path.Clean(dir) && media.KindOf(f.path) == media.Video {
					films = append(films, f)
				}
			}
			assign(films, dir, folders, texts)
		}
		return nil
	}
	return l, visit("")
}

// maxSubtitles is the most that a film can have.
const maxSubtitles = 100

// assign gives the films in dir their subtitles, from beside them and from
// folders for those. texts holds what was found, by folder.
func assign(films []*entry, dir string, folders []string, texts map[string][]media.Subtitle) {
	found := map[string]media.Subtitle{} // by path
	collect := func(in, relativeTo string) (names []string) {
		for _, s := range texts[in] {
			found[s.Path] = s
			names = append(names, strings.TrimPrefix(strings.TrimPrefix(s.Path, relativeTo), "/"))
		}
		return names
	}
	complete := func(list []media.Subtitle, in string) (all []media.Subtitle) {
		for _, s := range list {
			s.Path = path.Join(in, s.Path)
			s.Size, s.ModTime = found[s.Path].Size, found[s.Path].ModTime
			all = append(all, s)
		}
		return all
	}
	files := subtitle.Files{Beside: collect(dir, dir)}
	for _, film := range films {
		film.subtitles, _ = files.For(path.Base(film.path), false)
		film.subtitles = complete(film.subtitles, dir)
	}
	for _, folder := range folders {
		files := subtitle.Files{Folder: collect(folder, folder)}
		for _, film := range films {
			// One more folder may be named after the film.
			stem := strings.TrimSuffix(path.Base(film.path), path.Ext(film.path))
			for in := range texts {
				if path.Dir(in) == folder && strings.EqualFold(path.Base(in), stem) {
					files.Folder = append(files.Folder, collect(in, folder)...)
				}
			}
			_, inside := files.For(path.Base(film.path), len(films) == 1)
			film.subtitles = append(film.subtitles, complete(inside, folder)...)
		}
	}
	for _, film := range films {
		film.subtitles = film.subtitles[:min(len(film.subtitles), maxSubtitles)]
	}
}

// findSidecar picks the artwork for a file from the pictures beside it. One
// named after the file beats one for the whole folder.
func findSidecar(file string, kind media.LibraryKind, pictures map[string]string) string {
	base := stem(file)
	wanted := []string{base + "-poster", base, base + "-thumb"}
	if kind == media.Music {
		wanted = append(wanted, "cover", "folder", "front", "album")
	} else {
		wanted = append(wanted, "poster", "folder", "cover")
	}
	for _, w := range wanted {
		if p := pictures[w]; p != "" {
			return p
		}
	}
	return ""
}

// stem returns a file name in lower case without its extension.
func stem(name string) string {
	return strings.ToLower(strings.TrimSuffix(name, path.Ext(name)))
}
