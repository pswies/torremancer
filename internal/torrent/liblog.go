package torrent

import (
	"context"
	"log/slog"
)

// libraryLogger returns the logger handed to anacrolix/torrent. The library
// logs every block write and every UPnP probe at debug level, which would
// drown the application's own lines, so its records pass at Info and above
// while the application logs at Debug, and at Warn and above otherwise.
func libraryLogger(app *slog.Logger) *slog.Logger {
	floor := slog.LevelWarn
	if app.Enabled(context.Background(), slog.LevelDebug) {
		floor = slog.LevelInfo
	}
	return slog.New(floorHandler{inner: app.Handler(), floor: floor}).With("component", "bittorrent")
}

// floorHandler drops records below floor before they reach inner.
type floorHandler struct {
	inner slog.Handler
	floor slog.Level
}

func (h floorHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return l >= h.floor && h.inner.Enabled(ctx, l)
}

func (h floorHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Level < h.floor {
		return nil
	}
	return h.inner.Handle(ctx, r)
}

func (h floorHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return floorHandler{inner: h.inner.WithAttrs(attrs), floor: h.floor}
}

func (h floorHandler) WithGroup(name string) slog.Handler {
	return floorHandler{inner: h.inner.WithGroup(name), floor: h.floor}
}
