package logging

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pswies/torremancer/internal/config"
)

func TestRotatingFile(t *testing.T) {
	tests := []struct {
		name        string
		existing    int
		writes      []int
		wantCurrent int
		wantRotated int // -1 = no rotated file
	}{
		{"below cap", 0, []int{40, 40}, 80, -1},
		{"exactly at cap", 0, []int{50, 50}, 100, -1},
		{"rotates before exceeding", 0, []int{60, 50}, 50, 60},
		{"rotates twice keeps one old file", 0, []int{60, 60, 30}, 90, 60},
		{"existing content counts", 90, []int{20}, 20, 90},
		{"oversized record into empty file", 0, []int{250}, 250, -1},
		{"oversized record after content", 0, []int{10, 250}, 250, 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "logs", "torremancer.log")
			if tt.existing > 0 {
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, bytes.Repeat([]byte("e"), tt.existing), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			f, err := OpenRotatingFile(path, 100)
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range tt.writes {
				if _, err := f.Write(bytes.Repeat([]byte("x"), n)); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			assertSize(t, path, tt.wantCurrent)
			assertSize(t, path+".1", tt.wantRotated)
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if perm := info.Mode().Perm(); perm != 0o600 {
				t.Errorf("log mode = %o, want 600", perm)
			}
		})
	}
}

func assertSize(t *testing.T, path string, want int) {
	t.Helper()
	info, err := os.Stat(path)
	if want < 0 {
		if !os.IsNotExist(err) {
			t.Errorf("%s exists, want none", filepath.Base(path))
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != int64(want) {
		t.Errorf("%s size = %d, want %d", filepath.Base(path), info.Size(), want)
	}
}

func TestWriteAfterClose(t *testing.T) {
	f, err := OpenRotatingFile(filepath.Join(t.TempDir(), "a.log"), 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("x")); err == nil {
		t.Error("write after close succeeded")
	}
}

func TestLevels(t *testing.T) {
	tests := []struct {
		debug     bool
		wantDebug bool
	}{
		{false, false},
		{true, true},
	}
	for _, tt := range tests {
		var buf bytes.Buffer
		log := New(&buf, tt.debug)
		log.Debug("debug line")
		log.Info("info line")
		if got := strings.Contains(buf.String(), "debug line"); got != tt.wantDebug {
			t.Errorf("debug=%v: debug record logged = %v", tt.debug, got)
		}
		if !strings.Contains(buf.String(), "info line") {
			t.Errorf("debug=%v: info record missing", tt.debug)
		}
	}
}

func TestLoggerRedactsAndSanitises(t *testing.T) {
	var buf bytes.Buffer
	log := New(&buf, true)
	log.Info("added \x1b]0;pwned\x07torrent",
		"title", "Evil\x1b[2J\nlevel=ERROR msg=forged",
		"api_key", config.Secret("sk-secret"),
	)
	out := buf.String()
	for _, bad := range []string{"\x1b", "pwned", "sk-secret"} {
		if strings.Contains(out, bad) {
			t.Errorf("log contains %q: %q", bad, out)
		}
	}
	if strings.Count(out, "\n") != 1 {
		t.Errorf("record spans several lines: %q", out)
	}
	if !strings.Contains(out, "[redacted]") {
		t.Errorf("secret not shown as [redacted]: %q", out)
	}
}

func TestOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "torremancer.log")
	log, closer, err := Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	log.Info("hello", slog.Int("n", 1))
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "msg=hello n=1") {
		t.Errorf("log = %q", data)
	}
	info, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Errorf("log dir mode = %o, want 700", perm)
	}
}
