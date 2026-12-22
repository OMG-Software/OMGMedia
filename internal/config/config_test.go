package config

import (
	"flag"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// load runs the loader with no access to the real user's configuration.
func load(t *testing.T, args []string, env map[string]string) (Config, error) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("AppData", filepath.Join(home, "config")) // on Windows
	t.Setenv("LocalAppData", filepath.Join(home, "local"))

	flags := flag.NewFlagSet("test", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	l := NewLoader(flags)
	if err := flags.Parse(args); err != nil {
		t.Fatal(err)
	}
	return l.Load(func(name string) (string, bool) {
		v, ok := env[name]
		return v, ok
	})
}

// rooted makes a path like /file absolute, which takes a drive on Windows.
func rooted(t *testing.T, path string) string {
	t.Helper()
	path, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDefaults(t *testing.T) {
	cfg, err := load(t, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(os.Getenv("HOME"), ".local", "share", "omgmedia")
	if runtime.GOOS == "windows" {
		dataDir = filepath.Join(os.Getenv("LocalAppData"), "omgmedia")
	}
	config, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		File:      filepath.Join(config, "omgmedia", "config.toml"),
		DataDir:   dataDir,
		FFprobe:   "ffprobe",
		FFmpeg:    "ffmpeg",
		Artwork:   Artwork{CacheSize: 512 << 20},
		Subtitles: Subtitles{CacheSize: 128 << 20},
		Transcode: Transcode{MaxJobs: 3, CacheSize: 4 << 30, Encoder: "auto"},
		Prepared:  Prepared{Limit: 100 * gigabyte, Leave: 10 * gigabyte},
		Web:       Web{Listen: ":8080"},
		DLNA:      DLNA{Enabled: true, Listen: ":8200"},
		Library:   Library{RescanInterval: time.Hour, MaxUpload: 100 << 30},
		Log:       Log{Level: slog.LevelInfo, Format: "text"},
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("got %+v, want %+v", cfg, want)
	}
}

func TestDataDirFollowsXDG(t *testing.T) {
	cfg, err := load(t, nil, map[string]string{"XDG_DATA_HOME": rooted(t, "/xdg")})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(rooted(t, "/xdg"), "omgmedia"); cfg.DataDir != want {
		t.Errorf("got %q, want %q", cfg.DataDir, want)
	}
}

func TestPrecedence(t *testing.T) {
	path := writeFile(t, "data_dir = '/file'\n[log]\nlevel = 'debug'\nformat = 'json'\n")
	args := []string{"-config", path}
	env := map[string]string{}

	check := func(step, wantDir string, wantLevel slog.Level) {
		t.Helper()
		cfg, err := load(t, args, env)
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if cfg.DataDir != rooted(t, wantDir) || cfg.Log.Level != wantLevel || cfg.Log.Format != "json" {
			t.Errorf("%s: got %+v", step, cfg)
		}
	}

	check("file", "/file", slog.LevelDebug)

	env["OMGMEDIA_DATA_DIR"] = "/env"
	env["OMGMEDIA_LOG_LEVEL"] = "warn"
	env["OMGMEDIA_LOG_FORMAT"] = "" // empty counts as unset
	check("environment beats file", "/env", slog.LevelWarn)

	args = append(args, "-data-dir", "/flag", "-log-level", "error")
	check("flag beats environment", "/flag", slog.LevelError)
}

func TestConfigPathFromEnvironment(t *testing.T) {
	path := writeFile(t, "data_dir = '/from-env-path'\n")
	cfg, err := load(t, nil, map[string]string{"OMGMEDIA_CONFIG": path})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DataDir != rooted(t, "/from-env-path") {
		t.Errorf("got %q", cfg.DataDir)
	}
}

func TestRelativeDataDirBecomesAbsolute(t *testing.T) {
	cfg, err := load(t, []string{"-data-dir", ".dev"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(cfg.DataDir) || filepath.Base(cfg.DataDir) != ".dev" {
		t.Errorf("got %q", cfg.DataDir)
	}
}

func TestPrepared(t *testing.T) {
	cfg, err := load(t, []string{"-prepared-dir", "copies", "-prepared-max-gb", "0", "-prepared-leave-gb", "3"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p := cfg.Prepared; !filepath.IsAbs(p.Dir) || filepath.Base(p.Dir) != "copies" || p.Limit != 0 || p.Leave != 3*gigabyte {
		t.Errorf("got %+v", p)
	}
	for _, args := range [][]string{{"-prepared-dir", ""}, {"-prepared-dir", "~/copies"}, {"-prepared-max-gb", "-1"}, {"-prepared-leave-gb", "some"}} {
		if _, err := load(t, args, nil); err == nil {
			t.Errorf("%q is accepted", args)
		}
	}
}

func TestErrorsNameTheKeyAndSource(t *testing.T) {
	tests := []struct {
		name string
		file string
		args []string
		env  map[string]string
		want []string
	}{
		{name: "bad file value", file: "log.level = 'loud'", want: []string{"log.level", "config.toml", `"loud"`}},
		{name: "wrong type in file", file: "log.format = 5", want: []string{"log.format", "config.toml", `"5"`}},
		{name: "list of numbers", file: "web.allowed_hosts = [1]", want: []string{"web.allowed_hosts", "config.toml"}},
		{name: "not a host", file: "web.allowed_hosts = ['http://media.example']", want: []string{"web.allowed_hosts", "http://media.example"}},
		{name: "no port", args: []string{"-web-listen", "localhost"}, want: []string{"web.listen", "localhost"}},
		{name: "no DLNA port", args: []string{"-dlna-listen", "192.168.1.5"}, want: []string{"dlna.listen", "192.168.1.5"}},
		{name: "not yes or no", file: "dlna.enabled = 1", want: []string{"dlna.enabled", "true or false"}},
		{name: "long name", args: []string{"-dlna-name", strings.Repeat("x", 64)}, want: []string{"dlna.name", "63"}},
		{name: "empty interface", args: []string{"-dlna-interfaces", "eth0,"}, want: []string{"dlna.interfaces"}},
		{name: "half of TLS", file: "web.tls_cert = 'x.pem'", want: []string{"web.tls_cert", "web.tls_key"}},
		{name: "no room for subtitles", args: []string{"-subtitles-cache-mb", "0"}, want: []string{"subtitles.cache_mb"}},
		{name: "tiny cache", args: []string{"-artwork-cache-mb", "0"}, want: []string{"artwork.cache_mb"}},
		{name: "unknown key", file: "[log]\nlevle = 'info'", want: []string{"log.levle", "unknown setting"}},
		{name: "invalid TOML", file: "data_dir = ", want: []string{"config.toml", "line 1"}},
		{name: "bad environment", env: map[string]string{"OMGMEDIA_LOG_FORMAT": "xml"}, want: []string{"log.format", "OMGMEDIA_LOG_FORMAT"}},
		{name: "bad flag", args: []string{"-log-level", "INFO"}, want: []string{"log.level", "-log-level"}},
		{name: "empty flag", args: []string{"-data-dir", ""}, want: []string{"data_dir", "-data-dir"}},
		{name: "not a duration", file: "library.rescan_interval = 60", want: []string{"library.rescan_interval", `"60"`}},
		{name: "too short", args: []string{"-library-rescan-interval", "1s"}, want: []string{"library.rescan_interval", "1m"}},
		{name: "no uploads", args: []string{"-library-max-upload-gb", "0"}, want: []string{"library.max_upload_gb", "from 1"}},
		{name: "tilde", args: []string{"-data-dir", "~/media"}, want: []string{"data_dir", "full path"}},
		{name: "every error reported", args: []string{"-log-level", "x", "-log-format", "y"}, want: []string{"log.level", "log.format"}},
		{
			// A typo in the file shouldn't hide until the override goes away.
			name: "bad value that is overridden", file: "log.level = 'loud'",
			args: []string{"-log-level", "info"}, want: []string{"log.level", "config.toml"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := tt.args
			if tt.file != "" {
				args = append([]string{"-config", writeFile(t, tt.file)}, args...)
			}
			_, err := load(t, args, tt.env)
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q doesn't mention %q", err, want)
				}
			}
		})
	}
}

func TestAllowedHosts(t *testing.T) {
	want := []string{"media.example", "tv.lan"}
	for _, args := range [][]string{
		{"-config", writeFile(t, "web.allowed_hosts = ['Media.Example', 'tv.lan']")},
		{"-web-allowed-hosts", "media.example, tv.lan"},
	} {
		cfg, err := load(t, args, nil)
		if err != nil || !reflect.DeepEqual(cfg.Web.AllowedHosts, want) {
			t.Errorf("%v: got %v, %v", args, cfg.Web.AllowedHosts, err)
		}
	}
}

func TestDLNA(t *testing.T) {
	want := DLNA{Listen: "10.0.0.2:8200", Name: "Living room 📺", Interfaces: []string{"eth0", "wlan0"}}
	cfg, err := load(t, []string{"-config", writeFile(t, `[dlna]
enabled = false
listen = "10.0.0.2:8200"
name = " Living room 📺 "
interfaces = ["eth0", "wlan0"]
`)}, nil)
	if err != nil || !reflect.DeepEqual(cfg.DLNA, want) {
		t.Errorf("got %+v, %v", cfg.DLNA, err)
	}
}

func TestNamedFileMustExist(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope.toml")
	if _, err := load(t, []string{"-config", missing}, nil); err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("got %v, want an error naming %s", err, missing)
	}
}
