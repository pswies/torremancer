package subtitles

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func openTestRoot(t *testing.T) (string, *os.Root) {
	t.Helper()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return dir, root
}

func TestSubtitleTarget(t *testing.T) {
	tests := []struct{ video, lang, ext, want string }{
		{"Movie.2010.1080p.mkv", "en", "srt", "Movie.2010.1080p.en.srt"},
		{"Season 1/Show.S01E01.mkv", "pt-br", "ass", "Season 1/Show.S01E01.pt-br.ass"},
		{"noext", "pl", "srt", "noext.pl.srt"},
	}
	for _, tt := range tests {
		if got := subtitleTarget(tt.video, tt.lang, tt.ext); got != tt.want {
			t.Errorf("subtitleTarget(%q) = %q, want %q", tt.video, got, tt.want)
		}
	}
}

func TestWriteSubtitleNoOverwrite(t *testing.T) {
	dir, root := openTestRoot(t)
	if err := writeSubtitle(root, "movie.en.srt", []byte("first"), false); err != nil {
		t.Fatal(err)
	}
	if err := writeSubtitle(root, "movie.en.srt", []byte("second"), false); !errors.Is(err, ErrExists) {
		t.Fatalf("second write: err = %v, want ErrExists", err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "movie.en.srt"))
	if string(got) != "first" {
		t.Fatalf("content = %q, want the original", got)
	}
	if err := writeSubtitle(root, "movie.en.srt", []byte("third"), true); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(filepath.Join(dir, "movie.en.srt"))
	if string(got) != "third" {
		t.Fatalf("content = %q after overwrite", got)
	}
	fi, err := os.Stat(filepath.Join(dir, "movie.en.srt"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Errorf("mode = %v, want 0644", fi.Mode().Perm())
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("temporary files left behind: %v", entries)
	}
}

func TestWriteSubtitleStaysInRoot(t *testing.T) {
	dir, root := openTestRoot(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "escape")); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"../x.srt", "/tmp/x.srt", "escape/x.srt", "a/../../x.srt"} {
		if err := writeSubtitle(root, rel, []byte("x"), false); err == nil {
			t.Errorf("%q: write outside the job directory succeeded", rel)
		}
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("files written outside: %v", entries)
	}
}

func TestExistingSubtitle(t *testing.T) {
	dir, root := openTestRoot(t)
	if got := existingSubtitle(root, "movie.mkv", "en"); got != "" {
		t.Fatalf("got %q in an empty directory", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "movie.en.ass"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := existingSubtitle(root, "movie.mkv", "en"); got != "movie.en.ass" {
		t.Fatalf("got %q", got)
	}
	if got := existingSubtitle(root, "movie.mkv", "pl"); got != "" {
		t.Fatalf("pl: got %q", got)
	}
}
