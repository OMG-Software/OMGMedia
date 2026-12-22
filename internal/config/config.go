// Package config loads settings from defaults, a TOML file, the environment
// and command-line flags. Later sources win, in that order.
package config

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

const envPrefix = "OMGMEDIA_"

// Config holds validated settings.
type Config struct {
	// DataDir is an absolute path. It holds the database and caches.
	DataDir string
	// FFprobe is the program that reads media files: a path, or a name to
	// look up.
	FFprobe string
	// FFmpeg is the program that makes thumbnails.
	FFmpeg  string
	Library Library
	Artwork Artwork
	Web     Web
	Log     Log
}

// Artwork controls the thumbnail cache.
type Artwork struct {
	CacheSize int64 // bytes
}

// Web controls the web interface's listener.
type Web struct {
	Listen string // host:port, where an empty host means every address
	// AllowedHosts are names the server may be reached by, besides its IP
	// addresses and own host name.
	AllowedHosts []string
	TLSCert      string // files; both or neither are set
	TLSKey       string
}

// Library controls how libraries are kept up to date.
type Library struct {
	// RescanInterval is the time between regular scans, which catch changes
	// that the system didn't report.
	RescanInterval time.Duration
}

// Log controls log output.
type Log struct {
	Level  slog.Level
	Format string // "text" or "json"
}

// setting is one configurable value. Its environment variable and flag names
// come from its key, so every source accepts the same settings.
type setting struct {
	key   string // as written in the file, with dots for tables
	usage string
	set   func(*Config, string) error
}

func (s setting) env() string {
	return envPrefix + strings.ToUpper(strings.ReplaceAll(s.key, ".", "_"))
}

func (s setting) flag() string {
	return strings.NewReplacer(".", "-", "_", "-").Replace(s.key)
}

var settings = []setting{
	{"data_dir", "directory for the database and caches", setDataDir},
	{"ffprobe_path", "the ffprobe program (default ffprobe)", setString(func(c *Config) *string { return &c.FFprobe })},
	{"ffmpeg_path", "the ffmpeg program (default ffmpeg)", setString(func(c *Config) *string { return &c.FFmpeg })},
	{"artwork.cache_mb", "most space for cached thumbnails, in MB (default 512)", setCacheSize},
	{"web.listen", "address and port for the web interface (default :8080)", setWebListen},
	{"web.allowed_hosts", "more names the web interface can be reached by, separated by commas", setAllowedHosts},
	{"web.tls_cert", "certificate file, to use HTTPS", setString(func(c *Config) *string { return &c.Web.TLSCert })},
	{"web.tls_key", "private key file for the certificate", setString(func(c *Config) *string { return &c.Web.TLSKey })},
	{"library.rescan_interval", "time between regular library scans, such as 30m (default 1h)", setRescanInterval},
	{"log.level", "log level: debug, info, warn or error (default info)", setLogLevel},
	{"log.format", "log format: text or json (default text)", setLogFormat},
}

// Loader collects flag values and combines them with the other sources.
type Loader struct {
	path  string
	flags map[string]string // by setting key
}

// NewLoader registers the configuration flags on flags. Parse them before
// calling Load.
func NewLoader(flags *flag.FlagSet) *Loader {
	l := &Loader{flags: make(map[string]string)}
	flags.StringVar(&l.path, "config", "", "configuration `file` (default omgmedia/config.toml in the user config directory)")
	for _, s := range settings {
		flags.Func(s.flag(), s.usage, func(v string) error {
			l.flags[s.key] = v
			return nil
		})
	}
	return l
}

// Load returns the combined configuration. Its error lists every bad value,
// with the key and the source of each. An empty environment variable counts
// as unset.
func (l *Loader) Load(lookupEnv func(string) (string, bool)) (Config, error) {
	env := func(name string) string {
		v, _ := lookupEnv(name)
		return v
	}

	cfg := Config{
		FFprobe: "ffprobe",
		FFmpeg:  "ffmpeg",
		Artwork: Artwork{CacheSize: 512 << 20},
		Web:     Web{Listen: ":8080"},
		Library: Library{RescanInterval: time.Hour},
		Log:     Log{Level: slog.LevelInfo, Format: "text"},
	}
	file, path, err := l.readFile(env(envPrefix + "CONFIG"))
	if err != nil {
		return Config{}, err
	}

	var errs []error
	for _, s := range settings {
		apply := func(value, source string) {
			if err := s.set(&cfg, value); err != nil {
				errs = append(errs, fmt.Errorf("%s (from %s): %w", s.key, source, err))
			}
		}
		if v, ok := file[s.key]; ok {
			apply(v, path)
			delete(file, s.key)
		}
		if v := env(s.env()); v != "" {
			apply(v, s.env())
		}
		if v, ok := l.flags[s.key]; ok {
			apply(v, "-"+s.flag())
		}
	}
	for key := range file {
		errs = append(errs, fmt.Errorf("%s (from %s): unknown setting", key, path))
	}
	if len(errs) > 0 {
		slices.SortFunc(errs, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
		return Config{}, errors.Join(errs...)
	}

	if (cfg.Web.TLSCert == "") != (cfg.Web.TLSKey == "") {
		return Config{}, errors.New("web.tls_cert and web.tls_key: set both or neither")
	}
	if cfg.DataDir == "" {
		if cfg.DataDir, err = defaultDataDir(env); err != nil {
			return Config{}, fmt.Errorf("data_dir: no default available, set it explicitly: %w", err)
		}
	}
	return cfg, nil
}

// readFile returns the file's values by dotted key. Only the default file may
// be missing; one the user named must exist.
func (l *Loader) readFile(envPath string) (values map[string]string, path string, err error) {
	path = l.path
	if path == "" {
		path = envPath
	}
	named := path != ""
	if !named {
		dir, err := os.UserConfigDir()
		if err != nil {
			return nil, "", nil // no home directory, so no default file
		}
		path = filepath.Join(dir, "omgmedia", "config.toml")
	}

	var raw map[string]any
	if _, err := toml.DecodeFile(path, &raw); err != nil {
		if !named && errors.Is(err, fs.ErrNotExist) {
			return nil, path, nil
		}
		// Parse errors don't include the path; file errors do.
		if _, ok := errors.AsType[toml.ParseError](err); ok {
			return nil, path, fmt.Errorf("config file %s: %w", path, err)
		}
		return nil, path, fmt.Errorf("config file: %w", err)
	}

	values = make(map[string]string)
	if err := flatten(values, "", raw); err != nil {
		return nil, path, fmt.Errorf("config file %s: %w", path, err)
	}
	return values, path, nil
}

func flatten(dst map[string]string, prefix string, src map[string]any) error {
	for k, v := range src {
		key := prefix + k
		switch v := v.(type) {
		case map[string]any:
			if err := flatten(dst, key+".", v); err != nil {
				return err
			}
		case string, int64, float64, bool:
			dst[key] = fmt.Sprint(v)
		case []any:
			var items []string
			for _, item := range v {
				s, ok := item.(string)
				if !ok || strings.Contains(s, ",") {
					return fmt.Errorf("%s: a list may only hold text without commas", key)
				}
				items = append(items, s)
			}
			dst[key] = strings.Join(items, ",")
		default:
			return fmt.Errorf("%s: unsupported value type", key)
		}
	}
	return nil
}

func defaultDataDir(env func(string) string) (string, error) {
	// The XDG spec says to ignore relative paths.
	if dir := env("XDG_DATA_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "omgmedia"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "omgmedia"), nil
}

func setDataDir(c *Config, v string) error {
	if v == "" {
		return errors.New("must not be empty")
	}
	if strings.HasPrefix(v, "~") {
		return fmt.Errorf("%q: ~ is not expanded, use the full path", v)
	}
	abs, err := filepath.Abs(v)
	if err != nil {
		return err
	}
	c.DataDir = abs
	return nil
}

// setString returns a setter for text that may be anything but empty.
func setString(field func(*Config) *string) func(*Config, string) error {
	return func(c *Config, v string) error {
		if v == "" {
			return errors.New("must not be empty")
		}
		*field(c) = v
		return nil
	}
}

func setCacheSize(c *Config, v string) error {
	mb, err := strconv.Atoi(v)
	if err != nil || mb < 10 || mb > 1<<20 {
		return fmt.Errorf("must be a whole number from 10 to %d, not %q", 1<<20, v)
	}
	c.Artwork.CacheSize = int64(mb) << 20
	return nil
}

func setWebListen(c *Config, v string) error {
	_, port, err := net.SplitHostPort(v)
	if err == nil {
		_, err = strconv.ParseUint(port, 10, 16)
	}
	if err != nil {
		return fmt.Errorf("must be like :8080 or 192.168.1.5:8080, not %q", v)
	}
	c.Web.Listen = v
	return nil
}

func setAllowedHosts(c *Config, v string) error {
	c.Web.AllowedHosts = nil
	for host := range strings.SplitSeq(v, ",") {
		host = strings.ToLower(strings.TrimSpace(host))
		if host == "" || strings.ContainsAny(host, "/:*@ ") {
			return fmt.Errorf("%q isn't a plain host name", host)
		}
		c.Web.AllowedHosts = append(c.Web.AllowedHosts, host)
	}
	return nil
}

func setRescanInterval(c *Config, v string) error {
	d, err := time.ParseDuration(v)
	if err != nil {
		return fmt.Errorf("must be a time such as 30m or 12h, not %q", v)
	}
	if d < time.Minute {
		return fmt.Errorf("must be at least 1m, not %s", v)
	}
	c.Library.RescanInterval = d
	return nil
}

func setLogLevel(c *Config, v string) error {
	levels := map[string]slog.Level{
		"debug": slog.LevelDebug,
		"info":  slog.LevelInfo,
		"warn":  slog.LevelWarn,
		"error": slog.LevelError,
	}
	level, ok := levels[v]
	if !ok {
		return fmt.Errorf("must be debug, info, warn or error, not %q", v)
	}
	c.Log.Level = level
	return nil
}

func setLogFormat(c *Config, v string) error {
	if v != "text" && v != "json" {
		return fmt.Errorf("must be text or json, not %q", v)
	}
	c.Log.Format = v
	return nil
}
