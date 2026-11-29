package tui

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/torrent"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/tui -run %s -update)", err, t.Name())
	}
	if got != string(want) {
		t.Errorf("view differs from %s; run with -update after checking.\ngot:\n%s\nwant:\n%s", path, got, want)
	}
}

// scenes build the states captured in golden files.
var scenes = []struct {
	name  string
	build func(h *harness)
}{
	{"empty", func(*harness) {}},
	{"search", func(h *harness) {
		h.engine.items = sampleDownloads()
		h.engine.totals = torrent.Totals{Uploaded: 12_400_000_000, Downloaded: 31_000_000_000}
		h.subs.statuses[h.engine.items[1].ID] = map[string]subtitles.Status{
			"en": subtitles.StatusExact, "pl": subtitles.StatusPending,
		}
		h.m.refresh()
		streamCaminandes(h)
		h.press("right", "down")
	}},
	{"dialog", func(h *harness) {
		h.engine.items = sampleDownloads()
		h.engine.totals = torrent.Totals{Uploaded: 12_400_000_000, Downloaded: 31_000_000_000}
		h.m.refresh()
		h.press("tab", "D")
	}},
	{"generalsites", func(h *harness) {
		h.engine.items = sampleDownloads()
		h.m.refresh()
		h.m.askGeneralSites = true
		h.m.nextQuestion()
	}},
}

func TestViewGolden(t *testing.T) {
	for _, sc := range scenes {
		for _, sz := range [][2]int{{120, 40}, {80, 24}, {60, 20}} {
			name := fmt.Sprintf("%s_%dx%d", sc.name, sz[0], sz[1])
			t.Run(name, func(t *testing.T) {
				h := newHarness(t, sz[0], sz[1], nil)
				sc.build(h)
				got := h.view()
				if strings.Contains(got, "\x1b") {
					t.Fatalf("colourless view contains an escape sequence: %q", got)
				}
				assertSize(t, got, sz[0], sz[1])
				golden(t, name, got)
			})
		}
	}
}

// hostile carries escape sequences that would set the window title, clear
// the screen, move the cursor and ring the bell if printed raw.
const hostile = "Evil\x1b]0;pwned\x07\x1b[2J\x1b[10;10H\x9b31m\x07\r\nTitle.2024.1080p.WEB-DL.x265-GRP"

func TestHostileTextNeverReachesTheOutput(t *testing.T) {
	for _, noColor := range []bool{true, false} {
		h := newHarness(t, 120, 40, func(o *Options) {
			o.NoColor = noColor
			o.Warnings = []string{"bad " + hostile}
		})
		h.engine.items = []torrent.Status{{
			ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: hostile, State: torrent.StateError, Err: hostile,
			Path: "/d/" + hostile, Release: torrent.ReleaseInfo{Title: hostile, ReleaseGroup: hostile},
		}}
		h.subs.statuses["aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"] = map[string]subtitles.Status{hostile: subtitles.StatusNone}
		h.m.refresh()
		h.search("evil")
		h.event(indexer.Event{IndexerID: hostile, Results: []indexer.Result{
			res(hostile, hostile, hashWebDL, 2e9, 10, 1),
		}})
		h.event(indexer.Event{IndexerID: "x" + hostile, Err: fmt.Errorf("failed: %s", hostile), Done: true})
		h.flush()
		h.update(EngineEventMsg{Event: torrent.EngineEvent{
			Kind: torrent.EventError, ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			Err: fmt.Errorf("%s", hostile),
		}})
		views := []string{h.view()}
		h.press("right", "i")
		views = append(views, h.view())
		h.press("esc", "tab", "i")
		views = append(views, h.view())
		h.press("esc", "?")
		views = append(views, h.view())
		for i, v := range views {
			for _, bad := range []string{"\x1b]", "\x1b[2J", "\x1b[10;10H", "\x9b", "\x07", "\r", "pwned"} {
				if strings.Contains(v, bad) {
					t.Errorf("noColor=%v view %d contains %q", noColor, i, bad)
				}
			}
			if noColor && strings.Contains(v, "\x1b") {
				t.Errorf("view %d contains an escape without colours", i)
			}
		}
	}
}

func TestFormatting(t *testing.T) {
	sizes := map[int64]string{-1: "?", 0: "0B", 512: "512B", 1_500: "1.5K", 2_100_000_000: "2.1G", 18_000_000_000: "18G", 9_990_000: "9.9M"}
	for n, want := range sizes {
		if got := humanSize(n); got != want {
			t.Errorf("humanSize(%d) = %q, want %q", n, got, want)
		}
	}
	amounts := map[int64]string{
		0: "0 B", 999: "999 B", 1_000: "1.00 KB", 412_000_000: "412 MB", 387_906_000: "388 MB",
		12_400_000_000: "12.4 GB", 31_000_000_000: "31.0 GB", 9_996_000: "10.0 MB", 99_960_000: "100 MB", 999_600_000: "1.00 GB",
	}
	for n, want := range amounts {
		if got := humanBytes(n); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", n, got, want)
		}
	}
	etas := map[int64]string{-1: "∞", 48: "0:48", 3600 + 61: "1:01:01", 500 * 3600: ">99h"}
	for s, want := range etas {
		d := torrentSeconds(s)
		if got := formatETA(d); got != want {
			t.Errorf("formatETA(%v) = %q, want %q", d, got, want)
		}
	}
	if got := progressBar(0.82, 10); got != "████████░░" {
		t.Errorf("progressBar = %q", got)
	}
	if got := pad("日本語のタイトル", 7); width(got) != 7 {
		t.Errorf("pad of wide text is %d cells: %q", width(got), got)
	}
}

func torrentSeconds(s int64) time.Duration {
	if s < 0 {
		return -1
	}
	return time.Duration(s) * time.Second
}
