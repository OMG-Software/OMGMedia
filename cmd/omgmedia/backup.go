package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/OMG-Software/OMGMedia/internal/backup"
	"github.com/OMG-Software/OMGMedia/internal/config"
)

func makeBackup(ctx context.Context, cfg config.Config, file string, stdout io.Writer) error {
	if err := backup.Write(ctx, cfg.DataDir, cfg.File, file); err != nil {
		return fmt.Errorf("make a backup: %w", err)
	}
	stat, err := os.Stat(file)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Backed up %s to %s (%d kB).\nIt lets whoever has it use the app passwords in it, so keep it as safe as the server. Your media isn't in it.\n", cfg.DataDir, file, (stat.Size()+999)/1000)
	return nil
}

func restoreBackup(ctx context.Context, cfg config.Config, file string, stdout io.Writer) error {
	settings, from, err := backup.Restore(ctx, file, cfg.DataDir)
	if err != nil {
		return fmt.Errorf("restore a backup: %w", err)
	}
	fmt.Fprintf(stdout, "Restored the data of omgmedia %.50q to %s. Everyone has to log in again.\n", from, cfg.DataDir)
	if len(settings) > 0 {
		fmt.Fprintf(stdout, "The settings weren't put back, as there may be others now. To see them: tar -xzOf %s config.toml\n", file)
	}
	return nil
}
