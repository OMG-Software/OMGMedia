// Package httpserver runs an HTTP server as a lifecycle task.
package httpserver

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// closeAfter is how long requests get to finish at shutdown. Films don't, so
// it must be well under lifecycle.ShutdownTimeout.
const closeAfter = 3 * time.Second

// Config is what to serve, and where.
type Config struct {
	Listener net.Listener
	Handler  http.Handler
	Log      *slog.Logger
	// TLSCert and TLSKey are files. If they're empty it serves plain HTTP.
	TLSCert, TLSKey string
}

// Run serves until ctx is cancelled, then closes the listener and every
// connection.
func Run(ctx context.Context, c Config) error {
	server := &http.Server{
		Handler:           timely(c.Handler),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		// There's no WriteTimeout, as it would cut off films.

		// Mostly broken connections, which are normal.
		ErrorLog: slog.NewLogLogger(c.Log.Handler(), slog.LevelDebug),
	}
	failed := make(chan error, 1)
	go func() {
		if c.TLSCert != "" {
			failed <- server.ServeTLS(c.Listener, c.TLSCert, c.TLSKey)
		} else {
			failed <- server.Serve(c.Listener)
		}
	}()
	select {
	case err := <-failed:
		return errors.Join(err, server.Close())
	case <-ctx.Done():
	}
	wait, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeAfter)
	defer cancel()
	if err := server.Shutdown(wait); errors.Is(err, context.DeadlineExceeded) {
		return server.Close()
	} else {
		return err
	}
}
