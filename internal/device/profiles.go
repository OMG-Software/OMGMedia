package device

import (
	"cmp"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

const (
	extension   = ".toml"
	maxFile     = 64 << 10
	maxProfiles = 200 // of the user's
)

//go:embed profiles/*.toml
var builtIn embed.FS

// Profiles holds every profile. Its methods may be called from any goroutine.
type Profiles struct {
	dir string
	log *slog.Logger

	mu       sync.RWMutex
	all      map[string]*Profile
	problems []Problem
}

// Problem is a file that couldn't be used.
type Problem struct {
	File  string // its name
	Error string // for people; it can have several lines
}

// LoadProfiles reads the profiles, and those that a user has put in a folder,
// which needn't be there. A file of theirs with the same name as one of ours
// takes its place. One that's broken is left out, and doesn't stop anything
// else from working.
func LoadProfiles(dir string, log *slog.Logger) *Profiles {
	p := &Profiles{dir: dir, log: log}
	p.Reload()
	return p
}

// Reload reads the user's files again.
func (p *Profiles) Reload() {
	all := ours()
	problems := []Problem{}
	own, err := userFiles(p.dir)
	if err != nil {
		problems = append(problems, Problem{filepath.Base(p.dir), "the folder can't be read"})
		p.log.Warn("can't read the folder with device profiles", "path", p.dir, "error", err)
	}
	for _, name := range own {
		text, err := readFile(filepath.Join(p.dir, name))
		if err == nil {
			var profile *Profile
			if profile, err = parse(strings.TrimSuffix(name, extension), text); err == nil {
				profile.Own = true
				all[profile.ID] = profile
				continue
			}
		}
		problems = append(problems, Problem{name, err.Error()})
		p.log.Warn("a device profile can't be used", "file", name, "error", err)
	}
	// A default of the user's may leave things out too.
	if d := all[DefaultID]; d.Own {
		d.inherit(ours()[DefaultID])
	}
	for id, profile := range all {
		if id != DefaultID {
			profile.inherit(all[DefaultID])
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.all, p.problems = all, problems
}

// ours returns the profiles that are part of the program.
func ours() map[string]*Profile {
	all := map[string]*Profile{}
	files, err := fs.Glob(builtIn, "profiles/*"+extension)
	if err != nil {
		panic(err) // the pattern is right
	}
	for _, name := range files {
		text, err := builtIn.ReadFile(name)
		if err != nil {
			panic(err) // it's part of the program
		}
		profile, err := parse(strings.TrimSuffix(path.Base(name), extension), string(text))
		if err != nil {
			panic(fmt.Sprintf("%s: %v", name, err)) // tests see to that
		}
		all[profile.ID] = profile
	}
	return all
}

func userFiles(dir string) ([]string, error) {
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), extension) && !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	return names[:min(len(names), maxProfiles)], err
}

func readFile(name string) (string, error) {
	// Opening a pipe would wait for ever.
	if stat, err := os.Stat(name); err != nil || !stat.Mode().IsRegular() {
		return "", errors.New("it can't be read")
	}
	f, err := os.Open(name)
	if err != nil {
		return "", errors.New("it can't be read")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return "", errors.New("it can't be read")
	}
	if len(data) > maxFile {
		return "", fmt.Errorf("it's larger than %d kB", maxFile>>10)
	}
	return string(data), nil
}

// Folder returns where the user's own are.
func (p *Profiles) Folder() string { return p.dir }

// Problems lists the files that couldn't be used.
func (p *Profiles) Problems() []Problem {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.problems
}

// List returns every profile by name, but with the default first.
func (p *Profiles) List() []*Profile {
	p.mu.RLock()
	defer p.mu.RUnlock()
	var all []*Profile
	for _, profile := range p.all {
		all = append(all, profile)
	}
	slices.SortFunc(all, func(a, b *Profile) int {
		if d := a.ID == DefaultID; d != (b.ID == DefaultID) {
			if d {
				return -1
			}
			return 1
		}
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
	})
	return all
}

// Get returns a profile by its ID, or nil.
func (p *Profiles) Get(id string) *Profile {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.all[id]
}

// Default returns the profile for devices that no other fits.
func (p *Profiles) Default() *Profile { return p.Get(DefaultID) }

// ForHeaders finds the profile for a device that makes requests with these
// headers, or nil.
func (p *Profiles) ForHeaders(h http.Header) *Profile {
	return p.best(func(m match) bool { return m.fitsHeaders(h) })
}

// ForDescription finds the profile for a renderer, or nil.
func (p *Profiles) ForDescription(d Description) *Profile {
	return p.best(func(m match) bool { return m.fitsDescription(d) })
}

// best returns the profile with the match that says the most about a device.
// The user's own come before ours, whatever they say.
func (p *Profiles) best(fits func(match) bool) *Profile {
	p.mu.RLock()
	defer p.mu.RUnlock()
	var best *Profile
	most := 0
	for _, profile := range p.all {
		for _, m := range profile.matches {
			if !fits(m) {
				continue
			}
			better := best == nil || (profile.Own && !best.Own) ||
				(profile.Own == best.Own && (m.weight() > most || (m.weight() == most && profile.ID < best.ID)))
			if better {
				best, most = profile, m.weight()
			}
		}
	}
	return best
}

var fallback = sync.OnceValue(func() *Profile { return ours()[DefaultID] })

// Unknown returns our own default profile, for when there's nothing to choose
// from.
func Unknown() *Profile { return fallback() }
