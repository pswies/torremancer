// Package logging writes the application log: slog text records in a file
// that is rotated to "<name>.1" when it reaches a size cap.
package logging

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/pswies/torremancer/internal/sanitize"
)

// DefaultMaxSize is the size at which the log file is rotated.
const DefaultMaxSize = 5 << 20

// Open creates a logger writing to path, creating its directory with mode
// 0700. debug lowers the level from Info to Debug. Closing the returned
// io.Closer closes the file.
func Open(path string, debug bool) (*slog.Logger, io.Closer, error) {
	f, err := OpenRotatingFile(path, DefaultMaxSize)
	if err != nil {
		return nil, nil, err
	}
	return New(f, debug), f, nil
}

// New returns a text logger writing to w. String attributes and messages
// pass through sanitize.Text so remote text cannot inject terminal escapes
// or fake log lines.
func New(w io.Writer, debug bool) *slog.Logger {
	level := slog.LevelInfo
	if debug {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Value.Kind() == slog.KindString {
				a.Value = slog.StringValue(sanitize.Text(a.Value.String()))
			}
			return a
		},
	}))
}

// RotatingFile is an append-only file that, before a write would take it
// past its size cap, is renamed to "<path>.1" (replacing any older one) and
// started afresh. It is safe for concurrent use.
type RotatingFile struct {
	mu      sync.Mutex
	path    string
	maxSize int64
	f       *os.File
	size    int64
}

// OpenRotatingFile opens or creates path with mode 0600 for appending.
func OpenRotatingFile(path string, maxSize int64) (*RotatingFile, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("creating log directory: %w", err)
	}
	r := &RotatingFile{path: path, maxSize: maxSize}
	if err := r.open(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *RotatingFile) open() error {
	f, err := os.OpenFile(r.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("opening log: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("opening log: %w", err)
	}
	r.f, r.size = f, info.Size()
	return nil
}

// Write appends p, rotating first if p would take the file past the cap.
// A record larger than the cap is written whole into a fresh file.
func (r *RotatingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return 0, os.ErrClosed
	}
	if r.size > 0 && r.size+int64(len(p)) > r.maxSize {
		// A failed rename leaves the current file open; keep logging to it
		// rather than losing the record.
		if err := r.rotate(); err != nil && r.f == nil {
			return 0, err
		}
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	return n, err
}

func (r *RotatingFile) rotate() error {
	if err := r.f.Close(); err != nil {
		return fmt.Errorf("rotating log: %w", err)
	}
	r.f = nil
	renameErr := os.Rename(r.path, r.path+".1")
	if err := r.open(); err != nil {
		return errors.Join(renameErr, err)
	}
	if renameErr != nil {
		return fmt.Errorf("rotating log: %w", renameErr)
	}
	return nil
}

// Close closes the file. Later writes fail with os.ErrClosed.
func (r *RotatingFile) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}
