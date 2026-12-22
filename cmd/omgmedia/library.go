package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/OMG-Software/OMGMedia/internal/config"
	"github.com/OMG-Software/OMGMedia/internal/library"
	"github.com/OMG-Software/OMGMedia/internal/media"
)

// errUsage means the command line was wrong, and that has been explained.
var errUsage = errors.New("usage")

// command runs a subcommand and returns the exit code.
func command(ctx context.Context, cfg config.Config, args []string, stdout, stderr io.Writer) int {
	name := args[0]
	if name == "library" {
		name = strings.Join(args[:min(2, len(args))], " ")
	}
	var err error
	switch name {
	case "library add":
		err = libraryAdd(ctx, cfg, args[2:], stdout, stderr)
	case "library list":
		err = libraryList(ctx, cfg, stdout)
	case "backup", "restore":
		if len(args) != 2 || strings.HasPrefix(args[1], "-") {
			fmt.Fprintf(stderr, "Usage: omgmedia [flags] %s FILE\n", name)
			return 2
		}
		if name == "backup" {
			err = makeBackup(ctx, cfg, args[1], stdout)
		} else {
			err = restoreBackup(ctx, cfg, args[1], stdout)
		}
	case "health":
		err = checkHealth(ctx, cfg)
	default:
		fmt.Fprintf(stderr, "omgmedia: unknown command %q\n%s", name, usage[:strings.Index(usage, "\nFlags")])
		return 2
	}
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage):
		return 2
	}
	fmt.Fprintf(stderr, "omgmedia: %v\n", err)
	return 1
}

func libraryAdd(ctx context.Context, cfg config.Config, args []string, stdout, stderr io.Writer) (err error) {
	flags := flag.NewFlagSet("omgmedia library add", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		fmt.Fprintln(stderr, "Usage: omgmedia library add -kind KIND -dlna yes|no [-name NAME] FOLDER")
		flags.PrintDefaults()
	}
	name := flags.String("name", "", "name to show (default the folder's name)")
	kind := flags.String("kind", "", "videos, music or photos (which includes home videos)")
	dlna := flags.String("dlna", "", "yes lets every device on the network browse and play it, without a login; no hides it from them")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return errUsage
	}
	wrong := func(message string) error {
		fmt.Fprintf(stderr, "omgmedia library add: %s\n", message)
		flags.Usage()
		return errUsage
	}
	// Sharing has no default, because it can't be protected by a password.
	if *dlna != "yes" && *dlna != "no" {
		return wrong("-dlna must be yes or no")
	}
	if flags.NArg() != 1 {
		return wrong("give one folder, after the flags")
	}

	root, err := filepath.Abs(flags.Arg(0))
	if err != nil {
		return err
	}
	lib, err := library.New(*name, media.LibraryKind(*kind), root, *dlna == "yes")
	if err != nil {
		return wrong(err.Error())
	}
	if copies := copiesFolder(cfg); copies.Inside(lib.Root) {
		return fmt.Errorf("prepared copies are kept in %s, which can't be in a library: choose another folder, or set prepared.dir to one elsewhere", copies.Path)
	}
	db, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if lib, err = db.AddLibrary(ctx, lib); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Added library %d, %q. It will be scanned when the server next starts.\n", lib.ID, lib.Name)
	return nil
}

func libraryList(ctx context.Context, cfg config.Config, stdout io.Writer) (err error) {
	db, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	libs, err := db.Libraries(ctx)
	if err != nil {
		return err
	}
	if len(libs) == 0 {
		fmt.Fprintln(stdout, "No libraries yet.")
		return nil
	}
	w := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tNAME\tKIND\tDLNA\tITEMS\tMISSING\tUNREADABLE\tFOLDER")
	for _, l := range libs {
		c, err := db.Counts(ctx, l.ID)
		if err != nil {
			return err
		}
		dlna := "no"
		if l.DLNAVisible {
			dlna = "yes"
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%d\t%d\t%d\t%s\n", l.ID, l.Name, l.Kind, dlna, c.Items, c.Missing, c.Unreadable, l.Root)
	}
	return w.Flush()
}
