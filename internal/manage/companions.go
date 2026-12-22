package manage

import (
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/OMG-Software/OMGMedia/internal/media"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/subtitle"
)

// companion reports whether a file is of a kind that goes with a media file of
// the same name: subtitles, a picture, lyrics, or what other programs know
// about it.
func (p *place) companion(name string) bool {
	kind := media.KindOf(name)
	if p.lib.Kind.Accepts(kind) {
		return false // it's media itself
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".idx", ".nfo", ".lrc":
		return true
	}
	return kind == media.Photo || subtitle.IsFile(name)
}

// stem returns a file's name without its extension.
func stem(name string) string { return strings.TrimSuffix(path.Base(name), path.Ext(name)) }

// rest returns what a name has after a media file's stem, ignoring case. It
// fails if the name is for something else: "Film 2.srt" isn't for "Film".
func rest(name, stem string) (string, bool) {
	if len(name) < len(stem) || !strings.EqualFold(name[:len(stem)], stem) {
		return "", false
	}
	after := name[len(stem):]
	return after, after == "" || strings.ContainsRune("._-[(", rune(after[0]))
}

// companions returns the files that go wherever a media file does, because
// they're named after it or are known to be its subtitles. Those that belong to
// another file as well stay where they are, as does a picture for the whole
// folder.
func (p *place) companions(f store.File) ([]string, error) {
	home, mine := path.Dir(f.Path), stem(f.Path)
	entries, err := p.list(home)
	if err != nil {
		return nil, err
	}
	var others []string // the stems of other media in the folder
	for _, e := range entries {
		if e.Type().IsRegular() && e.Name() != path.Base(f.Path) && p.lib.Kind.Accepts(media.KindOf(e.Name())) {
			others = append(others, stem(e.Name()))
		}
	}
	// A name goes with the longest stem that it starts with.
	belongs := func(name string) bool {
		if _, ok := rest(name, mine); !ok {
			return false
		}
		return !slices.ContainsFunc(others, func(other string) bool {
			_, ok := rest(name, other)
			return ok && len(other) >= len(mine)
		})
	}
	var all []string
	add := func(folder string, entries []fs.DirEntry, wanted func(name string) bool) {
		for _, e := range entries {
			if e.Type().IsRegular() && p.companion(e.Name()) && wanted(e.Name()) {
				all = append(all, path.Join(folder, e.Name()))
			}
		}
	}
	add(home, entries, belongs)
	for _, e := range entries {
		if !e.IsDir() || !subtitle.IsFolder(e.Name()) || !p.lib.Kind.Accepts(media.Video) {
			continue
		}
		folder := path.Join(home, e.Name())
		inside, err := p.list(folder)
		if err != nil {
			return nil, err
		}
		add(folder, inside, belongs)
		for _, sub := range inside {
			if sub.IsDir() && strings.EqualFold(sub.Name(), mine) && belongs(sub.Name()) {
				own, err := p.list(path.Join(folder, sub.Name()))
				if err != nil {
					return nil, err
				}
				add(path.Join(folder, sub.Name()), own, func(string) bool { return true })
			}
		}
	}
	for _, s := range f.Subtitles {
		if !slices.Contains(all, s.Path) && !slices.ContainsFunc(others, func(other string) bool { return strings.EqualFold(other, mine) }) {
			all = append(all, s.Path)
		}
	}
	slices.Sort(all)
	return all, nil
}

// follow returns where a companion goes when its media file goes from one path
// to another.
func follow(companion, from, to string) string {
	relative := companion
	if home := path.Dir(from); home != "." {
		relative = strings.TrimPrefix(companion, home+"/")
	}
	parts := strings.Split(relative, "/")
	named := false
	for i, part := range parts {
		// The folder that subtitles are in isn't named after the film, even if
		// a film is called "Subs".
		if len(parts) > 1 && i == 0 {
			continue
		}
		if after, ok := rest(part, stem(from)); ok {
			named = true
			if stem(from) != stem(to) { // else keep how it's written
				parts[i] = stem(to) + after
			}
		}
	}
	if !named && len(parts) == 2 && path.Dir(from) != path.Dir(to) {
		// Subtitles such as "Subs/2_English.srt" are only known to be for this
		// film because it's alone in its folder. It may not be where it goes.
		parts = []string{parts[0], stem(to), parts[1]}
	}
	return path.Join(path.Dir(to), path.Join(parts...))
}

// moves returns every file that has to move for a media file to go somewhere,
// with that one last. Files that are gone already are left out.
func (m *Manager) moves(p *place, f store.File, to string, shared map[string]bool, companions []string) ([]store.Move, error) {
	var all []store.Move
	for _, c := range companions {
		target := follow(c, f.Path, to)
		if shared[c] || target == c {
			continue
		}
		stat, err := p.root.Lstat(c)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !stat.Mode().IsRegular() {
			continue
		}
		if len(path.Base(target)) > maxName {
			return nil, refuse(Invalid, "That name is too long for the files that go with it, such as “%s”.", printable(path.Base(c)))
		}
		all = append(all, store.Move{From: c, To: target})
	}
	return append(all, store.Move{From: f.Path, To: to}), nil
}
