package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/torrent"
)

// paneText is the details pane's text for s, 50 cells wide.
func paneText(t *testing.T, s torrent.Status, statuses map[string]subtitles.Status, files []torrent.File) string {
	t.Helper()
	h := newHarness(t, 120, 40, nil)
	h.m.home = "/home/user"
	if statuses != nil {
		h.m.downloads.subs[s.ID] = statuses
	}
	lines := h.m.describeDownload(s, files, files != nil, 50)
	for i, l := range lines {
		if w := width(l); w > 50 {
			t.Errorf("line %d is %d cells wide: %q", i, w, l)
		}
	}
	return strings.Join(lines, "\n")
}

// oneLine joins the wrapped lines of a pane text, so a phrase is found
// whatever the width.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func wantPhrases(t *testing.T, what, text string, phrases ...string) {
	t.Helper()
	flat := oneLine(text)
	for _, p := range phrases {
		if !strings.Contains(flat, p) {
			t.Errorf("%s lacks %q:\n%s", what, p, text)
		}
	}
}

func avoidPhrases(t *testing.T, what, text string, phrases ...string) {
	t.Helper()
	flat := oneLine(text)
	for _, p := range phrases {
		if strings.Contains(flat, p) {
			t.Errorf("%s has %q:\n%s", what, p, text)
		}
	}
}

func TestDetailsStates(t *testing.T) {
	base := sampleDownloads()[0]
	tests := []struct {
		name   string
		mod    func(s *torrent.Status)
		want   []string
		absent []string
	}{
		{"downloading", func(*torrent.Status) {}, []string{
			"Sintel (2010) 1080p", "State downloading, 82%", "Size 902 MB of 1.10 GB",
			"Speed receiving 4.2 MB/s · sending 310 kB/s", "Time left less than a minute",
			"Peers 12 seeders and 3 leechers connected 410 seeders and 38 leechers in the swarm",
			"Sent 120 MB, ratio 0.11 of goal 1.0", "ratio = sent ÷ size of the selected files",
			"Folder /downloads/Sintel.2010.1080p.mkv",
		}, []string{"Seeding", "Added"}},
		{"long time left", func(s *torrent.Status) { s.ETA = 2*time.Hour + 5*time.Minute }, []string{"Time left about 2 h 5 min"}, nil},
		{"minutes left", func(s *torrent.Status) { s.ETA = 12 * time.Minute }, []string{"Time left about 12 min"}, nil},
		{"stalled", func(s *torrent.Status) { s.ETA = -1 }, []string{"Time left not known (stalled)"}, nil},
		{
			"queued", func(s *torrent.Status) {
				s.State, s.QueuePosition, s.DownloadRate, s.UploadRate = torrent.StateQueued, 2, 0, 0
			},
			[]string{"State queued, number 2 in line", "Speed idle"},
			[]string{"Time left"},
		},
		{
			"paused", func(s *torrent.Status) { s.State, s.Completed = torrent.StatePaused, 473_000_000 },
			[]string{"State paused at 43%"},
			[]string{"Time left"},
		},
		{
			"waiting for the file list", func(s *torrent.Status) {
				s.State, s.Size, s.Completed, s.SwarmSeeders, s.SwarmLeechers = torrent.StateMetadata, 0, 0, -1, -1
				s.ConnectedSeeders, s.ConnectedLeechers = 1, 0
			},
			[]string{"State waiting for the file list from peers", "Size not known yet", "Peers 1 seeder and 0 leechers connected"},
			[]string{"in the swarm"},
		},
		{"one swarm figure", func(s *torrent.Status) { s.SwarmLeechers = -1 }, []string{"410 seeders in the swarm"}, []string{"leechers in the swarm"}},
		{"failed", func(s *torrent.Status) { s.State, s.Err = torrent.StateError, "disk full" }, []string{"State failed: disk full"}, nil},
		{"no ratio goal", func(s *torrent.Status) { s.Seeding.RatioGoal = 0 }, []string{"Sent 120 MB, ratio 0.11"}, []string{"of goal"}},
		{"added", func(s *torrent.Status) { s.AddedAt = time.Date(2026, 3, 1, 9, 30, 0, 0, time.Local) }, []string{"Added 2026-03-01 09:30"}, nil},
		{"under home", func(s *torrent.Status) { s.Path = "/home/user/Downloads/torremancer/Sintel" }, []string{"Folder ~/Downloads/torremancer/Sintel"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := base
			tt.mod(&s)
			text := paneText(t, s, nil, nil)
			wantPhrases(t, tt.name, text, tt.want...)
			avoidPhrases(t, tt.name, text, tt.absent...)
		})
	}
}

func TestDetailsSeeding(t *testing.T) {
	seeding := sampleDownloads()[1]
	tests := []struct {
		name string
		mod  func(s *torrent.Status)
		want string
	}{
		{
			"ratio goal and time limit", func(*torrent.Status) {},
			"Seeding stops at ratio 1.0 or after 48 h, whichever comes first; 46 h 30 min of seeding time left",
		},
		{"ratio goal only", func(s *torrent.Status) { s.Seeding.RatioGoal, s.Seeding.TimeLimit = 1.5, 0 }, "Seeding stops at ratio 1.5"},
		{"seeding turned off", func(s *torrent.Status) {
			s.State, s.Seeding = torrent.StateDone, torrent.Seeding{Progress: 1}
		}, "Seeding off, the download is finished once complete"},
		{"goal reached", func(s *torrent.Status) { s.State, s.Seeding.EndsBy = torrent.StateDone, torrent.SeedByRatio }, "Seeding stopped: goal reached"},
		{"time limit reached", func(s *torrent.Status) { s.State, s.Seeding.EndsBy = torrent.StateDone, torrent.SeedByTime }, "Seeding stopped: time limit reached"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := seeding
			tt.mod(&s)
			text := paneText(t, s, nil, nil)
			wantPhrases(t, tt.name, text, tt.want, "Size 400 MB")
			avoidPhrases(t, tt.name, text, "Time left", "400 MB of")
		})
	}
	wantPhrases(t, "seeding state", paneText(t, seeding, nil, nil), "State seeding", "Peers 0 seeders and 4 leechers connected")
	done := seeding
	done.State = torrent.StateDone
	wantPhrases(t, "done state", paneText(t, done, nil, nil), "State finished")
	avoidPhrases(t, "downloading", paneText(t, sampleDownloads()[0], nil, nil), "Seeding")
}

func TestDetailsSubtitles(t *testing.T) {
	s := sampleDownloads()[1]
	video := []torrent.File{{Path: "Big.Buck.Bunny.mkv", Selected: true}}
	for st, want := range map[subtitles.Status]string{
		subtitles.StatusExact:       "✓ English: found, exact match",
		subtitles.StatusApproximate: "≈ English: found, matched by release name",
		subtitles.StatusEmbedded:    "▣ English: already in the video file",
		subtitles.StatusNone:        "✗ English: none found",
		subtitles.StatusPending:     "… English: searching…",
	} {
		text := paneText(t, s, map[string]subtitles.Status{"en": st, "pl": subtitles.StatusExact}, video)
		wantPhrases(t, string(st), text, "Subtitles "+want, "✓ Polish: found, exact match")
	}
	wantPhrases(t, "complete without statuses", paneText(t, s, nil, video), "English: not searched", "Polish: not searched")
	wantPhrases(t, "incomplete", paneText(t, sampleDownloads()[0], nil, nil), "English: will be searched when the download completes")

	audio := []torrent.File{{Path: "01 - Sacred Worlds.flac", Selected: true}, {Path: "cover.jpg", Selected: true}}
	text := paneText(t, s, nil, audio)
	wantPhrases(t, "audio only", text, "Subtitles not applicable, no video file")
	avoidPhrases(t, "audio only", text, "English")
}

func TestDetailsSizeAndNames(t *testing.T) {
	s := sampleDownloads()[0]
	files := []torrent.File{{Path: "a.mkv", Selected: true}, {Path: "b.mkv"}, {Path: "c.nfo"}}
	wantPhrases(t, "selection", paneText(t, s, nil, files), "Size 902 MB of 1.10 GB (1 of 3 files selected)")
	avoidPhrases(t, "all selected", paneText(t, s, nil, files[:1]), "files selected")

	s.Release.Title = "A Very Long Title That Goes On And On Across Several Lines Of The Details Pane Until It Is Cut"
	text := paneText(t, s, nil, nil)
	lines := strings.Split(text, "\n")
	if !strings.HasPrefix(lines[2], " State") {
		t.Errorf("the name takes more than two lines:\n%s", text)
	}
	if !strings.HasSuffix(strings.TrimRight(lines[1], " "), "…") {
		t.Errorf("a cut name does not end with an ellipsis: %q", lines[1])
	}

	s = sampleDownloads()[0]
	s.Path = "/home/user/Downloads/torremancer/a/very/deep/folder/structure/that/does/not/fit/Sintel.2010.1080p.mkv"
	text = paneText(t, s, nil, nil)
	folder := ""
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, " Folder") {
			folder = strings.TrimSpace(strings.TrimPrefix(l, " Folder"))
		}
	}
	if !strings.HasPrefix(folder, "~/Downloads") || !strings.HasSuffix(folder, ".1080p.mkv") || !strings.Contains(folder, "…") {
		t.Errorf("folder = %q, want the middle cut", folder)
	}
}

func TestDetailsHelpers(t *testing.T) {
	for in, want := range map[float64]string{0: "0 B/s", 999: "999 B/s", 30_000: "30 kB/s", 1_250_000: "1.2 MB/s", 12_500_000: "12 MB/s"} {
		if got := rateWords(in); got != want {
			t.Errorf("rateWords(%v) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[time.Duration]string{
		12 * time.Minute: "12 min", 48 * time.Hour: "48 h", 3*time.Hour + 5*time.Minute: "3 h 5 min",
	} {
		if got := durationWords(in); got != want {
			t.Errorf("durationWords(%v) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[float64]string{1: "1.0", 1.5: "1.5", 2.25: "2.25"} {
		if got := ratioGoal(in); got != want {
			t.Errorf("ratioGoal(%v) = %q, want %q", in, got, want)
		}
	}
	if got := homeShort("/home/user", "/home/user"); got != "~" {
		t.Errorf("home itself = %q", got)
	}
	if got := homeShort("/home/username/x", "/home/user"); got != "/home/username/x" {
		t.Errorf("a sibling of home = %q", got)
	}
	if got := middleTruncate("abcdefghij", 5); got != "ab…ij" {
		t.Errorf("middleTruncate = %q", got)
	}
}

// boxWidth returns the width of the box whose top border starts with
// "┌ "+title; -1 when there is none.
func boxWidth(view, title string) int {
	for _, l := range strings.Split(view, "\n") {
		if j := strings.Index(l, "┌ "+title+" "); j >= 0 {
			rest := l[j:]
			end := strings.Index(rest, "┐")
			return width(rest[:end+len("┐")])
		}
	}
	return -1
}

func TestDetailsPaneLayout(t *testing.T) {
	for _, tt := range []struct {
		w, h, pane int
	}{{80, 24, -1}, {99, 30, -1}, {100, 30, 44}, {119, 30, 44}, {120, 40, 52}} {
		t.Run(fmt.Sprintf("%dx%d", tt.w, tt.h), func(t *testing.T) {
			h := newHarness(t, tt.w, tt.h, nil)
			h.engine.items = sampleDownloads()
			h.m.refresh()
			streamCaminandes(h)
			h.press("tab")
			if h.m.focus != focusDownloads {
				t.Fatalf("focus = %v", h.m.focus)
			}
			view := h.view()
			assertSize(t, view, tt.w, tt.h)
			got := boxWidth(view, "Details")
			if got != tt.pane {
				t.Errorf("details pane width = %d, want %d\n%s", got, tt.pane, view)
			}
			if tt.pane < 0 {
				return
			}
			if lw := boxWidth(view, "Downloads"); lw != tt.w-tt.pane {
				t.Errorf("list width = %d, want %d", lw, tt.w-tt.pane)
			}
			if !strings.Contains(view, "› Sintel (2010)") || !strings.Contains(view, "Big Buck Bunny") {
				t.Errorf("the list lost its rows:\n%s", view)
			}

			body := h.m.bodyHeight()
			need := len(h.m.detailsLines(tt.pane-2)) + 2
			if got, want := h.m.layout().downloads, min(need, body/2); got != want {
				t.Errorf("downloads height = %d, want %d (details %d, body %d)", got, want, need, body)
			}
			h.press("tab")
			if h.m.focus != focusResults {
				t.Fatalf("focus = %v", h.m.focus)
			}
			view = h.view()
			if w := boxWidth(view, "Details"); w != -1 {
				t.Errorf("the pane stays when the results have focus:\n%s", view)
			}
			if got, want := h.m.layout().downloads, max(body/3, 4); got != min(want, 2*2+2) {
				t.Errorf("downloads height without the pane = %d", got)
			}
		})
	}
}

func TestDetailsPaneCutsFromTheBottom(t *testing.T) {
	h := newHarness(t, 100, 20, nil)
	h.engine.items = sampleDownloads()
	h.engine.items[0].AddedAt = time.Date(2026, 3, 1, 9, 30, 0, 0, time.Local)
	h.m.refresh()
	streamCaminandes(h)
	h.press("tab")
	view := h.view()
	assertSize(t, view, 100, 20)
	wantPhrases(t, "short pane", view, "Sintel (2010) 1080p", "State", "downloading, 82%")
	if strings.Contains(view, "Added") || strings.Contains(view, "Folder") {
		t.Errorf("the last lines should be cut:\n%s", view)
	}
	if got, want := h.m.layout().downloads, h.m.bodyHeight()/2; got != want {
		t.Errorf("downloads height = %d, want half the body, %d", got, want)
	}
}

func TestDetailsPaneNeedsADownload(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.press("tab")
	if h.m.focus != focusDownloads {
		t.Fatalf("focus = %v", h.m.focus)
	}
	if w := boxWidth(h.view(), "Details"); w != -1 {
		t.Errorf("a pane without a download:\n%s", h.view())
	}
}

func TestDetailsPaneReadsTheFileList(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.engine.items = sampleDownloads()
	h.engine.files = []torrent.File{{Path: "01.flac", Selected: true}}
	h.m.refresh()
	if len(h.engine.fileReads) != 0 {
		t.Errorf("file list read while the pane is hidden: %v", h.engine.fileReads)
	}
	h.press("tab")
	h.press("j")
	h.engine.mu.Lock()
	reads := append([]torrent.ID(nil), h.engine.fileReads...)
	h.engine.mu.Unlock()
	if len(reads) < 2 || reads[0] != h.engine.items[0].ID || reads[len(reads)-1] != h.engine.items[1].ID {
		t.Errorf("file reads = %v", reads)
	}
	if !strings.Contains(oneLine(h.view()), "not applicable, no video file") {
		t.Errorf("the pane does not use the file list:\n%s", h.view())
	}
}

func TestDetailsPaneGolden(t *testing.T) {
	for _, sz := range [][2]int{{100, 30}, {120, 40}} {
		name := fmt.Sprintf("details_%dx%d", sz[0], sz[1])
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, sz[0], sz[1], nil)
			h.engine.items = sampleDownloads()
			h.engine.totals = torrent.Totals{Uploaded: 12_400_000_000, Downloaded: 31_000_000_000}
			h.subs.statuses[h.engine.items[1].ID] = map[string]subtitles.Status{
				"en": subtitles.StatusExact, "pl": subtitles.StatusEmbedded,
			}
			h.engine.files = []torrent.File{{Path: "Big.Buck.Bunny.mkv", Selected: true}}
			h.m.refresh()
			streamCaminandes(h)
			h.press("tab", "j")
			got := h.view()
			if strings.Contains(got, "\x1b") {
				t.Fatalf("colourless view contains an escape sequence: %q", got)
			}
			assertSize(t, got, sz[0], sz[1])
			golden(t, name, got)
		})
	}
}

func TestDialogFrame(t *testing.T) {
	h := newHarness(t, 120, 40, func(o *Options) { o.NoColor = false })
	h.engine.items = sampleDownloads()
	h.m.refresh()
	h.press("tab", "D")
	view := h.view()
	st := h.m.styles
	if !strings.Contains(view, st.dialogBorder.Render("╭")) || !strings.Contains(view, st.dialogBorder.Render("│")) || !strings.Contains(view, "╯") {
		t.Errorf("the dialog border does not use the dialog style with rounded corners")
	}
	if !strings.Contains(view, st.border.Render("┌")) || strings.Contains(view, st.border.Render("╭")) {
		t.Errorf("a pane border does not use the pane style with square corners")
	}
	if st.dialogBorder.Render("│") == st.border.Render("│") {
		t.Errorf("dialog and pane borders look the same")
	}

	plain := newHarness(t, 120, 40, nil)
	plain.engine.items = sampleDownloads()
	plain.m.refresh()
	plain.press("tab", "D")
	view = plain.view()
	if strings.Contains(view, "\x1b") {
		t.Errorf("NO_COLOR view has escape sequences")
	}
	for _, corner := range []string{"╭", "╮", "╰", "╯", "┌", "┘"} {
		if !strings.Contains(view, corner) {
			t.Errorf("NO_COLOR view lacks %q:\n%s", corner, view)
		}
	}
}

func TestWrapValueKeepsNumbersWithUnits(t *testing.T) {
	tests := []struct {
		text string
		w    int
		want []string
	}{
		{"receiving 4.2 MB/s · sending 120 kB/s", 31, []string{"receiving 4.2 MB/s · sending", "120 kB/s"}},
		{"902 MB of 1.10 GB (1 of 3 files selected)", 13, []string{"902 MB of", "1.10 GB (1 of", "3 files", "selected)"}},
		{"stops at ratio 1.0 or after 48 h, whichever", 30, []string{"stops at ratio 1.0 or after", "48 h, whichever"}},
		{"46 h 30 min of time left", 6, []string{"46 h", "30 min", "of", "time", "left"}},
		{"sent 0 B so far", 6, []string{"sent", "0 B so", "far"}},
	}
	for _, tt := range tests {
		got := wrapValue(tt.text, tt.w)
		for i := range got {
			got[i] = strings.TrimRight(got[i], " ")
		}
		if strings.Join(got, "|") != strings.Join(tt.want, "|") {
			t.Errorf("wrapValue(%q, %d) = %q, want %q", tt.text, tt.w, got, tt.want)
		}
	}
}

func TestDetailsOrder(t *testing.T) {
	s := sampleDownloads()[0]
	s.AddedAt = time.Date(2026, 3, 1, 9, 30, 0, 0, time.Local)
	text := paneText(t, s, map[string]subtitles.Status{"en": subtitles.StatusExact}, nil)
	last := -1
	for _, label := range []string{" State", " Size", " Speed", " Subtitles", " Time left", " Peers", " Sent", " Folder", " Added"} {
		i := strings.Index(text, "\n"+label)
		if i <= last {
			t.Errorf("%q is at %d, after the previous label at %d:\n%s", label, i, last, text)
		}
		last = i
	}
	seeding := paneText(t, sampleDownloads()[1], nil, nil)
	if strings.Index(seeding, "\n Sent") > strings.Index(seeding, "\n Seeding") || strings.Index(seeding, "\n Seeding") > strings.Index(seeding, "\n Folder") {
		t.Errorf("Seeding is not between Sent and Folder:\n%s", seeding)
	}
}
