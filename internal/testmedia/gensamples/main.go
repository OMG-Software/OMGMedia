// Command gensamples writes the test media files to a directory.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"github.com/OMG-Software/OMGMedia/internal/testmedia"
)

func main() {
	out := flag.String("out", "testdata/media", "`directory` to write to")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := generate(ctx, *out); err != nil {
		fmt.Fprintln(os.Stderr, "gensamples:", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d samples to %s\n", len(testmedia.Samples), *out)
}

func generate(ctx context.Context, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return testmedia.Generate(ctx, dir)
}
