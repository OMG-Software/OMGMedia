package online

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// apiKey is what TMDB gives people who want to ask it something. There are two
// kinds, and either will do. It's a secret, so it never shows when it's printed.
type apiKey struct{ secret string }

var (
	shortKey = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)                                // "API Key"
	longKey  = regexp.MustCompile(`^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$`) // "API Read Access Token"
)

func readKey(text string) (apiKey, bool) {
	text = strings.TrimSpace(text)
	return apiKey{text}, shortKey.MatchString(text) || len(text) >= 30 && len(text) <= 2000 && longKey.MatchString(text)
}

func (apiKey) String() string       { return "(a key)" }
func (apiKey) GoString() string     { return "(a key)" }
func (apiKey) LogValue() slog.Value { return slog.StringValue("(a key)") }

// token returns what goes in the header, or "" if it's of the other kind.
func (k apiKey) token() string {
	if shortKey.MatchString(k.secret) {
		return ""
	}
	return k.secret
}

// add puts a key of the kind that goes in the address there.
func (k apiKey) add(v url.Values) {
	if k.secret != "" && k.token() == "" {
		v.Set("api_key", k.secret)
	}
}

// loadKey reads the file with the key. Without one, the key is empty.
func loadKey(file string) (apiKey, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return apiKey{}, nil
	}
	if err != nil {
		return apiKey{}, err
	}
	k, ok := readKey(string(data))
	if !ok {
		return apiKey{}, fmt.Errorf("%s doesn't hold a key from TMDB; delete it, and enter the key again in the web interface", file)
	}
	return k, nil
}

// saveKey replaces the file, so that there's always a whole key in it.
func saveKey(file string, k apiKey) error {
	return replace(file, []byte(k.secret+"\n"))
}

// replace writes a file that only we can read, under its real name only once
// it's all there.
func replace(file string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+"-*") // which nobody else can read
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
		err = os.Rename(f.Name(), file)
	}
	if err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	if runtime.GOOS == "windows" {
		return nil // where folders can't be synced
	}
	dir, err := os.Open(filepath.Dir(file))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
