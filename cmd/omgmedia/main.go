// Command omgmedia is a DLNA media server with a web interface.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/OMG-Software/OMGMedia/internal/api"
	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/auth"
	"github.com/OMG-Software/OMGMedia/internal/backup"
	"github.com/OMG-Software/OMGMedia/internal/config"
	"github.com/OMG-Software/OMGMedia/internal/events"
	"github.com/OMG-Software/OMGMedia/internal/httpserver"
	"github.com/OMG-Software/OMGMedia/internal/lan"
	"github.com/OMG-Software/OMGMedia/internal/library"
	"github.com/OMG-Software/OMGMedia/internal/lifecycle"
	"github.com/OMG-Software/OMGMedia/internal/manage"
	"github.com/OMG-Software/OMGMedia/internal/online"
	"github.com/OMG-Software/OMGMedia/internal/prepared"
	"github.com/OMG-Software/OMGMedia/internal/probe"
	"github.com/OMG-Software/OMGMedia/internal/store"
	"github.com/OMG-Software/OMGMedia/internal/stream"
	"github.com/OMG-Software/OMGMedia/internal/subsonic"
	"github.com/OMG-Software/OMGMedia/internal/subtitle"
	"github.com/OMG-Software/OMGMedia/internal/transcode"
	"github.com/OMG-Software/OMGMedia/internal/version"
	"github.com/OMG-Software/OMGMedia/web"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// After the first signal, restore the default so a second one kills us.
	context.AfterFunc(ctx, stop)
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

const usage = `Usage:
  omgmedia [flags]                  run the server
  omgmedia [flags] library list     show the media libraries
  omgmedia [flags] library add ...  add a library; use -help for details
  omgmedia [flags] backup FILE      keep accounts, edits and settings in a new file
  omgmedia [flags] restore FILE     put them back, where there's no data yet
  omgmedia [flags] health           check that the server is running and well

Flags:
`

// run returns the process exit code: 0 for a clean stop, 1 for a failure and
// 2 for bad flags or configuration.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("omgmedia", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		fmt.Fprint(stderr, usage)
		flags.PrintDefaults()
	}
	showVersion := flags.Bool("version", false, "print the version and exit")
	loader := config.NewLoader(flags)
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, "omgmedia", version.String())
		return 0
	}

	cfg, err := loader.Load(os.LookupEnv)
	if err != nil {
		fmt.Fprintf(stderr, "omgmedia: invalid configuration:\n%v\n", err)
		return 2
	}
	if flags.NArg() > 0 {
		return command(ctx, cfg, flags.Args(), stdout, stderr)
	}
	log := newLogger(cfg.Log, stderr)
	if err := serve(ctx, cfg, log); err != nil {
		log.Error("stopped with an error", "error", err)
		return 1
	}
	log.Info("stopped")
	return 0
}

func serve(ctx context.Context, cfg config.Config, log *slog.Logger) (err error) {
	ffprobe, err := exec.LookPath(cfg.FFprobe)
	if err != nil {
		return fmt.Errorf("ffprobe is needed to read media; install ffmpeg or set ffprobe_path: %w", err)
	}
	ffmpeg, err := exec.LookPath(cfg.FFmpeg)
	if err != nil {
		return fmt.Errorf("ffmpeg is needed to make thumbnails and to convert media; install it or set ffmpeg_path: %w", err)
	}
	db, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()

	pictures, err := artwork.OpenCache(filepath.Join(cfg.DataDir, "artwork"), cfg.Artwork.CacheSize, ffmpeg)
	if err != nil {
		return fmt.Errorf("open the artwork cache: %w", err)
	}
	pictures.Online = artwork.Folder(filepath.Join(cfg.DataDir, "online"))
	texts, err := subtitle.OpenCache(filepath.Join(cfg.DataDir, "subtitles"), cfg.Subtitles.CacheSize, ffmpeg, log)
	if err != nil {
		return fmt.Errorf("open the cache of subtitles: %w", err)
	}
	converter, err := transcode.New(transcode.Config{
		FFmpeg: ffmpeg, FFprobe: ffprobe, Dir: filepath.Join(cfg.DataDir, "transcode"), DiskLimit: cfg.Transcode.CacheSize,
		MaxJobs: cfg.Transcode.MaxJobs, Encoder: cfg.Transcode.Encoder, Subtitles: texts, Log: log,
	})
	if err != nil {
		return fmt.Errorf("prepare to convert media: %w", err)
	}
	copies := prepared.New(prepared.Config{
		Store: db, Convert: converter, Prober: probe.Prober{Program: ffprobe}, Folder: copiesFolder(cfg),
		Limit: cfg.Prepared.Limit, Leave: cfg.Prepared.Leave, Log: log,
	})
	posters := online.New(online.Config{
		Store: db, Artwork: pictures, KeyFile: filepath.Join(cfg.DataDir, backup.TMDBKey), Quiet: converter.Quiet, Log: log,
	})
	accounts := auth.New(db)
	apps, err := openApps(ctx, cfg, db, log)
	if err != nil {
		return fmt.Errorf("open the key for app passwords: %w", err)
	}
	setup, err := accounts.NeedsSetup(ctx)
	if err != nil {
		return err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.Web.Listen)
	if err != nil {
		return fmt.Errorf("web.listen: %w", err)
	}
	defer listener.Close()
	uses := &stream.Uses{}
	devices, err := listenDLNA(ctx, cfg, db, pictures, converter, copies, texts, uses, log)
	if err != nil {
		return err
	}
	defer devices.close()

	prober := probe.Prober{Program: ffprobe}
	libraries := &library.Manager{Scanner: &library.Scanner{Store: db, Prober: prober, Log: log}, Interval: cfg.Library.RescanInterval}
	using := func(file string) []string {
		using := uses.Of(file)
		for _, name := range converter.Using(file) {
			using = append(using, "converted for "+name)
		}
		for _, name := range devices.using(file) {
			using = append(using, "played on "+name)
		}
		return using
	}
	copies.Using = using
	manager := &manage.Manager{
		Store: db, Libraries: libraries, Prober: prober, Artwork: pictures, Log: log, MaxUpload: cfg.Library.MaxUpload,
		Using: using, LetGo: copies.LetGo,
	}
	libraries.Prepare = manager.Prepare
	server := &api.Server{
		Store: db, Auth: accounts, Libraries: libraries, Artwork: pictures, Events: &events.Hub{},
		Convert: converter, Online: posters, Copies: copies, Subtitles: texts, Manage: manager, Uses: uses, UI: web.Handler(), Log: log, Hosts: cfg.Web.AllowedHosts, Stopping: ctx.Done(),
	}
	server.Apps, server.Addresses = apps, func() []string { return addresses(listener.Addr(), cfg.Web.TLSCert != "") }
	server.Music = &subsonic.Server{
		Store: db, Apps: apps, Artwork: pictures, Convert: converter, Uses: uses, Version: version.Version, Log: log,
		Scanning: func() bool {
			return slices.ContainsFunc(libraries.Status(), func(s library.Status) bool { return s.Scanning })
		},
		Progress: server.PublishProgress, Playlist: server.PublishPlaylist, Stars: server.PublishStars, Used: server.PublishApps,
	}
	libraries.Changed = func(s library.Status) {
		server.PublishScan(s)
		if !s.Scanning {
			copies.Look() // some films may be new, changed or gone
			posters.Look()
		}
	}
	manager.Changed = func() {
		server.PublishItems()
		copies.Look()
		posters.Look()
	}
	copies.Changed = server.PublishPrepared
	posters.Changed = server.PublishOnline
	devices.connect(server)

	log.Info("started", "version", version.String(), "web", listener.Addr().String(), "dlna", devices.String(), "data_dir", cfg.DataDir)
	if setup {
		log.Warn("no accounts yet; create the first one in the web interface soon, as whoever does it first is the admin")
	}
	tasks := append(devices.tasks(),
		lifecycle.Task{Name: "libraries", Run: libraries.Run},
		lifecycle.Task{Name: "uploads", Run: manager.Run},
		lifecycle.Task{Name: "converting", Run: converter.Run},
		lifecycle.Task{Name: "prepared copies", Run: copies.Run},
		lifecycle.Task{Name: "subtitles", Run: texts.Run},
		lifecycle.Task{Name: "pictures from the internet", Run: posters.Run},
		lifecycle.Task{Name: "web", Run: func(ctx context.Context) error {
			return httpserver.Run(ctx, httpserver.Config{
				Listener: httpserver.Limit(listener, 1024, 256), Handler: server.Handler(), Log: log, TLSCert: cfg.Web.TLSCert, TLSKey: cfg.Web.TLSKey,
			})
		}},
	)
	return lifecycle.Run(ctx, log, lifecycle.ShutdownTimeout, tasks...)
}

// copiesFolder returns where prepared copies are kept.
func copiesFolder(cfg config.Config) prepared.Folder {
	usual := filepath.Join(cfg.DataDir, "prepared")
	if cfg.Prepared.Dir == "" || cfg.Prepared.Dir == usual {
		return prepared.Folder{Path: usual, Own: true}
	}
	return prepared.Folder{Path: cfg.Prepared.Dir}
}

func openStore(ctx context.Context, cfg config.Config) (*store.Store, error) {
	// Private: it will hold password hashes and the URL signing key.
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	return store.Open(ctx, filepath.Join(cfg.DataDir, backup.Database))
}

// openApps opens the passwords of music apps. Their key isn't in the database,
// so that a copy of that alone lets nobody in.
func openApps(ctx context.Context, cfg config.Config, db *store.Store, log *slog.Logger) (*auth.Apps, error) {
	path := filepath.Join(cfg.DataDir, backup.AppKey)
	key, made, err := auth.LoadAppKey(path)
	if err != nil {
		return nil, err
	}
	if made {
		if has, err := db.HasAppPasswords(ctx); err != nil {
			return nil, err
		} else if has {
			log.Warn("the key for app passwords was gone, so music apps need new passwords", "file", path)
		}
	}
	return auth.NewApps(db, key)
}

// addresses returns where a listener can be reached from elsewhere on the
// network. There are none if it only listens to this machine.
func addresses(at net.Addr, tls bool) []string {
	a := at.(*net.TCPAddr).AddrPort()
	ip := a.Addr().Unmap()
	scheme := "http://" // NOSONAR: there's no HTTPS without a certificate
	if tls {
		scheme = "https://"
	}
	switch {
	case ip.IsLoopback():
		return nil
	case !ip.IsUnspecified():
		return []string{scheme + netip.AddrPortFrom(ip, a.Port()).String()}
	}
	networks, err := lan.Announceable(nil, netip.Addr{})
	if err != nil {
		return nil // it's only a hint
	}
	var all []string
	for _, n := range networks {
		all = append(all, scheme+netip.AddrPortFrom(n.Addr.Addr(), a.Port()).String())
	}
	return all
}

func newLogger(cfg config.Log, w io.Writer) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.Level}
	if cfg.Format == "json" {
		return slog.New(slog.NewJSONHandler(w, opts))
	}
	return slog.New(slog.NewTextHandler(w, opts))
}
