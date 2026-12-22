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
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/OMG-Software/OMGMedia/internal/transcode"
)

const envPrefix = "OMGMEDIA_"

// gigabyte is what people see as one, since the web interface shows these sizes.
const gigabyte = 1_000_000_000

// Config holds validated settings.
type Config struct {
	// File is where the settings were looked for, or "". It may not be there.
	File string
	// DataDir is an absolute path. It holds the database and caches.
	DataDir string
	// FFprobe is the program that reads media files: a path, or a name to
	// look up.
	FFprobe string
	// FFmpeg is the program that makes thumbnails.
	FFmpeg    string
	Library   Library
	Artwork   Artwork
	Subtitles Subtitles
	Transcode Transcode
	Prepared  Prepared
	Web       Web
	DLNA      DLNA
	Log       Log
}

// Artwork controls the thumbnail cache.
type Artwork struct {
	CacheSize int64 // bytes
}

// Subtitles controls the cache of text that was taken out of films.
type Subtitles struct {
	CacheSize int64 // bytes
}

// Transcode controls how media is converted for what can't play it as it is.
type Transcode struct {
	MaxJobs   int    // at once; 0 turns it off
	CacheSize int64  // bytes, for all jobs together
	Encoder   string // one of transcode.Encoders
}

// Prepared controls the copies of films that are made beforehand, for devices
// that can't play the originals.
type Prepared struct {
	Dir   string // the full path of where they are, or "" for the usual place in DataDir
	Limit int64  // bytes, for all of them together; with 0, none are kept
	Leave int64  // bytes that always have to be free on the drive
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

// DLNA controls what devices on the network can find.
type DLNA struct {
	Enabled bool
	Listen  string // host:port, where an empty host means every address
	// Name is what TVs list the server as. If it's empty, one is made from
	// the host name.
	Name string
	// Interfaces limits which network interfaces it's announced on. Empty
	// means every one that leads to a local network.
	Interfaces []string
}

// Library controls how libraries are kept up to date.
type Library struct {
	// RescanInterval is the time between regular scans, which catch changes
	// that the system didn't report.
	RescanInterval time.Duration
	// MaxUpload is the size of the largest file that can be uploaded, in
	// bytes.
	MaxUpload int64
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
	{"subtitles.cache_mb", "most space for subtitles taken out of films, in MB (default 128)", setSubtitleSize},
	{"transcode.max_jobs", "how many films or songs can be converted at once, or 0 for none (default 3)", setMaxJobs},
	{"transcode.cache_mb", "most space for what's being converted, in MB (default 4096)", setTranscodeSize},
	{"transcode.encoder", "what may convert pictures: auto, software, nvenc, qsv or vaapi (default auto, which uses the first hardware that works)", setEncoder},
	{"prepared.dir", "folder for prepared copies of films, outside every library (default prepared in the data directory)", setPreparedDir},
	{"prepared.max_gb", "most space for prepared copies, in GB, or 0 for none (default 100)", setPreparedSize},
	{"prepared.leave_gb", "space that prepared copies always leave free on their drive, in GB (default 10)", setPreparedLeave},
	{"web.listen", "address and port for the web interface (default :8080)", setListen(func(c *Config) *string { return &c.Web.Listen })},
	{"web.allowed_hosts", "more names the web interface can be reached by, separated by commas", setAllowedHosts},
	{"web.tls_cert", "certificate file, to use HTTPS", setString(func(c *Config) *string { return &c.Web.TLSCert })},
	{"web.tls_key", "private key file for the certificate", setString(func(c *Config) *string { return &c.Web.TLSKey })},
	{"dlna.enabled", "let devices on the network find and play shared libraries: true or false (default true)", setDLNAEnabled},
	{"dlna.listen", "address and port for devices (default :8200)", setListen(func(c *Config) *string { return &c.DLNA.Listen })},
	{"dlna.name", "name to show on devices (default OMGMedia and the host name)", setDLNAName},
	{"dlna.interfaces", "network interfaces to announce the server on, separated by commas (default all)", setDLNAInterfaces},
	{"library.rescan_interval", "time between regular library scans, such as 30m (default 1h)", setRescanInterval},
	{"library.max_upload_gb", "largest file that can be uploaded, in GB (default 100)", setMaxUpload},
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
		FFprobe:   "ffprobe",
		FFmpeg:    "ffmpeg",
		Artwork:   Artwork{CacheSize: 512 << 20},
		Subtitles: Subtitles{CacheSize: 128 << 20},
		Transcode: Transcode{MaxJobs: 3, CacheSize: 4 << 30, Encoder: transcode.Auto},
		Prepared:  Prepared{Limit: 100 * gigabyte, Leave: 10 * gigabyte},
		Web:       Web{Listen: ":8080"},
		DLNA:      DLNA{Enabled: true, Listen: ":8200"},
		Library:   Library{RescanInterval: time.Hour, MaxUpload: 100 << 30},
		Log:       Log{Level: slog.LevelInfo, Format: "text"},
	}
	file, path, err := l.readFile(env(envPrefix + "CONFIG"))
	if err != nil {
		return Config{}, err
	}
	cfg.File = path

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
	if runtime.GOOS == "windows" {
		dir, err := os.UserCacheDir() // %LocalAppData%, which is for data too
		return filepath.Join(dir, "omgmedia"), err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "omgmedia"), nil
}

func setDataDir(c *Config, v string) (err error) {
	c.DataDir, err = folder(v)
	return err
}

// folder returns the full path of a folder.
func folder(v string) (string, error) {
	if v == "" {
		return "", errors.New("must not be empty")
	}
	if strings.HasPrefix(v, "~") {
		return "", fmt.Errorf("%q: ~ is not expanded, use the full path", v)
	}
	return filepath.Abs(v)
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

// whole reads a whole number.
func whole(v string, least, most int) (int, error) {
	n, err := strconv.Atoi(v)
	if err != nil || n < least || n > most {
		return 0, fmt.Errorf("must be a whole number from %d to %d, not %q", least, most, v)
	}
	return n, nil
}

func setCacheSize(c *Config, v string) error {
	mb, err := whole(v, 10, 1<<20)
	c.Artwork.CacheSize = int64(mb) << 20
	return err
}

func setSubtitleSize(c *Config, v string) error {
	mb, err := whole(v, 10, 1<<20)
	c.Subtitles.CacheSize = int64(mb) << 20
	return err
}

func setMaxJobs(c *Config, v string) (err error) {
	c.Transcode.MaxJobs, err = whole(v, 0, 100)
	return err
}

func setTranscodeSize(c *Config, v string) error {
	mb, err := whole(v, 100, 1<<24)
	c.Transcode.CacheSize = int64(mb) << 20
	return err
}

func setPreparedDir(c *Config, v string) (err error) {
	c.Prepared.Dir, err = folder(v)
	return err
}

func setPreparedSize(c *Config, v string) error {
	gb, err := whole(v, 0, 1<<20)
	c.Prepared.Limit = int64(gb) * gigabyte
	return err
}

func setPreparedLeave(c *Config, v string) error {
	gb, err := whole(v, 0, 1<<20)
	c.Prepared.Leave = int64(gb) * gigabyte
	return err
}

func setEncoder(c *Config, v string) error {
	if !slices.Contains(transcode.Encoders, v) {
		return fmt.Errorf("must be one of %s, not %q", strings.Join(transcode.Encoders, ", "), v)
	}
	c.Transcode.Encoder = v
	return nil
}

func setListen(field func(*Config) *string) func(*Config, string) error {
	return func(c *Config, v string) error {
		_, port, err := net.SplitHostPort(v)
		if err == nil {
			_, err = strconv.ParseUint(port, 10, 16)
		}
		if err != nil {
			return fmt.Errorf("must be like :8080 or 192.168.1.5:8080, not %q", v)
		}
		*field(c) = v
		return nil
	}
}

func setDLNAEnabled(c *Config, v string) error {
	if v != "true" && v != "false" {
		return fmt.Errorf("must be true or false, not %q", v)
	}
	c.DLNA.Enabled = v == "true"
	return nil
}

func setDLNAName(c *Config, v string) error {
	v = strings.TrimSpace(v)
	// Devices cut off or refuse longer names.
	if n := utf8.RuneCountInString(v); n == 0 || n > 63 || !utf8.ValidString(v) || strings.ContainsFunc(v, unicode.IsControl) {
		return errors.New("must be from 1 to 63 characters of plain text")
	}
	c.DLNA.Name = v
	return nil
}

func setDLNAInterfaces(c *Config, v string) error {
	c.DLNA.Interfaces = nil
	for name := range strings.SplitSeq(v, ",") {
		if name = strings.TrimSpace(name); name == "" {
			return errors.New("must be names such as eth0, separated by commas")
		}
		c.DLNA.Interfaces = append(c.DLNA.Interfaces, name)
	}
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

func setMaxUpload(c *Config, v string) error {
	gb, err := whole(v, 1, 1<<20)
	c.Library.MaxUpload = int64(gb) << 30
	return err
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
