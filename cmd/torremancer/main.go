// Command torremancer searches torrent indexers, downloads releases and
// fetches matching subtitles from a terminal UI.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/pswies/torremancer/internal/app"
)

func main() {
	// SIGHUP arrives when the terminal closes; like SIGINT and SIGTERM it
	// cancels ctx, which shuts the app down cleanly and saves its state.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	code := app.Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
