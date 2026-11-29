package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/torrent"
)

func TestNetworkDownAppearsOnce(t *testing.T) {
	h := newHarness(t, 80, 24, nil)
	h.engine.items = sampleDownloads()
	h.engine.items[0].State = torrent.StateNetworkDown
	h.engine.items[0].Err = "interface nope0 not found"
	h.engine.network = torrent.NetworkStatus{Interface: "nope0", Reason: "interface nope0 not found"}
	h.update(EngineEventMsg{Event: torrent.EngineEvent{Kind: torrent.EventNetworkDown, Err: errors.New("interface nope0 not found")}})
	view := h.view()
	if n := strings.Count(view, "interface nope0 not found"); n != 1 {
		t.Errorf("reason shown %d times:\n%s", n, view)
	}
	if strings.Contains(view, "last error") || h.m.lastErr != "" {
		t.Errorf("network state became a last error: %q", h.m.lastErr)
	}
	if !strings.Contains(view, "network down: interface nope0 not found") {
		t.Errorf("status bar lacks the reason:\n%s", view)
	}
	// The row shows the short state; the reason lives in the status bar
	// and the details.
	if !strings.Contains(view, " network down ") {
		t.Errorf("row lacks the short state:\n%s", view)
	}
	h.press("tab", "i")
	if !strings.Contains(strings.Join(h.m.dialog.(*textDialog).lines, "\n"), "Reason: interface nope0 not found") {
		t.Error("details lack the reason")
	}
}

func TestStatusBarUsesTheWidth(t *testing.T) {
	h := newHarness(t, 80, 24, func(o *Options) { o.Warnings = []string{"invalid indexer definition skipped: /x/bad.yaml"} })
	long := "starting BitTorrent client on utun6: first listener failed"
	h.engine.network = torrent.NetworkStatus{Interface: "utun6", Reason: long}
	h.m.refresh()
	bar := h.m.statusBar(80)
	if !strings.Contains(bar, "network down: "+long) {
		t.Errorf("network reason truncated with room to spare: %q", bar)
	}
	// A notice shares the line; both sides keep at least half.
	h.m.setNotice("Added Sintel.2010.1080p.WEB-DL.x264-GROUP to the downloads list", false)
	bar = h.m.statusBar(80)
	if width(bar) != 80 || !strings.Contains(bar, "Added Sintel") || !strings.Contains(bar, "network down") {
		t.Errorf("bar = %q", bar)
	}
	if strings.Contains(bar, "   ") {
		t.Errorf("bar truncates while leaving space: %q", bar)
	}
}

func TestProgressMatchesBetweenRowAndDetails(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	s := sampleDownloads()[0]
	s.Size, s.Completed, s.Progress = 576_000_000, 287_999_999, 0.5
	s.Uploaded, s.Ratio = 0, 0
	h.engine.items = []torrent.Status{s}
	h.m.refresh()
	if !strings.Contains(h.view(), " 49% ") {
		t.Errorf("row:\n%s", h.view())
	}
	h.press("tab", "i")
	details := strings.Join(h.m.dialog.(*textDialog).lines, "\n")
	for _, want := range []string{"Progress: 49% of 576M", "Sent: 0 B, received 902 MB, ratio 0.00"} {
		if !strings.Contains(details, want) {
			t.Errorf("details lack %q:\n%s", want, details)
		}
	}
	for _, tt := range []struct {
		done, size int64
		want       string
	}{{0, 0, "0%"}, {999, 1000, "99%"}, {1000, 1000, "100%"}, {1, 3, "33%"}} {
		if got := percent(tt.done, tt.size); got != tt.want {
			t.Errorf("percent(%d, %d) = %q, want %q", tt.done, tt.size, got, tt.want)
		}
	}
}

func TestGroupSummaryJoinsOnlyKnownParts(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	g := release.Group{
		Key: "k", Title: "Blender Sintel trailer", Kind: release.KindMovie, Best: 0,
		Releases: []release.Release{{Title: "x", Size: 83_000_000, Seeders: 1, Leechers: 0}},
	}
	row := h.m.groupRow(g, 116)
	if !strings.Contains(row, "★ 83M S:1") || strings.Contains(row, "★  ") {
		t.Errorf("row = %q", row)
	}
}

func TestSubtitlePickerMarksTheCursor(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.engine.items = sampleDownloads()
	id := h.engine.items[1].ID
	h.subs.statuses[id] = map[string]subtitles.Status{"en": subtitles.StatusExact, "pl": subtitles.StatusNone}
	h.subs.candidates = []subtitles.Candidate{
		{ProviderID: "opensubtitles", ReleaseName: "first", Language: "pl", Score: 80},
		{ProviderID: "gestdown", ReleaseName: "second", Language: "pl", Score: 70},
	}
	h.m.refresh()
	h.press("tab", "j", "s", "down")
	if v := h.view(); !strings.Contains(v, "› pl     ✗ none found") || !strings.Contains(v, "  en     ✓ exact match") {
		t.Errorf("language list:\n%s", v)
	}
	h.run(h.press("enter"))
	h.press("down")
	v := h.view()
	if !strings.Contains(v, "› ") || !strings.Contains(v, "second") {
		t.Fatalf("candidate list:\n%s", v)
	}
	for _, l := range strings.Split(v, "\n") {
		if strings.Contains(l, "second") && !strings.Contains(l, "› ") {
			t.Errorf("cursor row lacks the marker: %q", l)
		}
		if strings.Contains(l, "first") && strings.Contains(l, "› ") {
			t.Errorf("non-cursor row has the marker: %q", l)
		}
	}
}

func TestSubtitleReplaceFailureShowsError(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.engine.items = sampleDownloads()
	id := h.engine.items[0].ID
	h.m.refresh()
	h.update(actionMsg{kind: actReplace, id: id, name: "Sintel", lang: "pl", err: errors.New("quota exhausted")})
	if !h.m.notice.err || !strings.Contains(h.m.notice.text, "quota exhausted") {
		t.Errorf("notice = %+v", h.m.notice)
	}
}

func TestSkippedAndFailedSortBeforeSuccesses(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.search("caminandes")
	h.event(indexer.Event{IndexerID: "apibay", Results: apibayResults(), Done: true})
	h.event(indexer.Event{IndexerID: "kickasstorrents", Err: errors.New("dial tcp: lookup kickasstorrents.to: no such host, a very long reason"), Done: true})
	line := h.m.indexerLine(120)
	if !strings.HasPrefix(line, " ✗ kickasstorrents dial tcp: lookup kickas… · apibay ✓2 · 3 pending") {
		t.Errorf("line = %q", line)
	}
}

func TestSeedingFiguresMatchBetweenRowAndDetails(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.engine.items = sampleDownloads()[1:]
	h.m.refresh()
	view := h.view()
	for _, want := range []string{"seed ▓▓▓░░  71%", "↑ 284 MB · ratio 0.71 / 1.00"} {
		if !strings.Contains(view, want) {
			t.Errorf("row lacks %q:\n%s", want, view)
		}
	}
	h.press("tab", "i")
	details := strings.Join(h.m.dialog.(*textDialog).lines, "\n")
	for _, want := range []string{
		"Sent: 284 MB, received 400 MB, ratio 0.71 (sent ÷ size of the selected files)",
		"Seeding goal: ratio 1.00, time limit 48h00m; seeded for 1h30m",
		"Ends first by: the ratio, 116 MB still to send (71% of the way)",
	} {
		if !strings.Contains(details, want) {
			t.Errorf("details lack %q:\n%s", want, details)
		}
	}
}

func TestSeedingDetailsByLimit(t *testing.T) {
	s := sampleDownloads()[1]
	s.Seeding = torrent.Seeding{
		RatioGoal: 2, TimeLimit: 2 * time.Hour, Progress: 0.75, EndsBy: torrent.SeedByTime,
		BytesLeft: 516_000_000, TimeLeft: 30 * time.Minute,
	}
	if got := strings.Join(seedingLines(s), "\n"); !strings.Contains(got, "Ends first by: the time limit, 30m left (75% of the way)") {
		t.Errorf("time limit first:\n%s", got)
	}
	s.Seeding = torrent.Seeding{Progress: 1, Reached: true}
	if got := strings.Join(seedingLines(s), "\n"); !strings.Contains(got, "Seeding: off") || strings.Contains(got, "goal") {
		t.Errorf("seeding off:\n%s", got)
	}
	if got := sentText(s); got != "↑ 284 MB · ratio 0.71" {
		t.Errorf("row with seeding off = %q", got)
	}
	s.Seeding = torrent.Seeding{RatioGoal: 1, Progress: 0.3, EndsBy: torrent.SeedByRatio, BytesLeft: 1}
	if got := strings.Join(seedingLines(s), "\n"); !strings.Contains(got, "ratio 1.00, no time limit") {
		t.Errorf("no time limit:\n%s", got)
	}
	s.State = torrent.StateDone
	if bar, pct, _ := barText(styles{}, s); strings.Contains(bar, "seed") || pct != "100%" {
		t.Errorf("done download shows %q %q", bar, pct)
	}
	s.Seeding = torrent.Seeding{RatioGoal: 1, TimeLimit: time.Minute, Progress: 1, EndsBy: torrent.SeedByTime, Reached: true}
	if got := strings.Join(seedingLines(s), "\n"); !strings.Contains(got, "Seeding ended: the time limit was reached") {
		t.Errorf("done by time:\n%s", got)
	}
}

func TestSentHidesBeforeThePeerCounts(t *testing.T) {
	h := newHarness(t, 80, 24, nil)
	h.engine.items = sampleDownloads()
	h.m.refresh()
	view := h.view()
	if strings.Contains(view, "ratio 0.71") || !strings.Contains(view, "S:0(?) L:4(?)") {
		t.Errorf("at 80 columns the sent amount should be hidden first:\n%s", view)
	}
}

func TestStatusBarTotals(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.engine.totals = torrent.Totals{Uploaded: 12_400_000_000, Downloaded: 31_000_000_000}
	h.m.refresh()
	if bar := h.m.statusBar(120); !strings.HasSuffix(strings.TrimRight(bar, " "), "↑ 12.4 GB ↓ 31.0 GB ratio 0.40") {
		t.Errorf("bar = %q", bar)
	}
	h.m.setNotice("Added Sintel.2010.1080p.WEB-DL.x264-GROUP to the downloads list, with a long notice that fills the line", false)
	bar := h.m.statusBar(120)
	if strings.Contains(bar, "ratio") || !strings.Contains(bar, "Added Sintel") {
		t.Errorf("totals should give way to the notice: %q", bar)
	}
	h.engine.totals = torrent.Totals{}
	h.m.refresh()
	if bar := h.m.statusBar(120); strings.Contains(bar, "ratio") {
		t.Errorf("totals shown before any transfer: %q", bar)
	}
}

func TestNoticesShowAtStart(t *testing.T) {
	h := newHarness(t, 120, 24, func(o *Options) {
		o.Notices = []string{"Moved settings from ~/.config/a to ~/.config/b", "Moved data from ~/.local/share/a to ~/.local/share/b"}
	})
	bar := h.m.statusBar(120)
	if !strings.Contains(bar, "Moved settings from ~/.config/a to ~/.config/b; Moved data from") {
		t.Errorf("bar = %q", bar)
	}
	h.m.now = func() time.Time { return testNow.Add(noticeDuration + time.Second) }
	if bar := h.m.statusBar(120); strings.Contains(bar, "Moved") {
		t.Errorf("notice still shown after it expired: %q", bar)
	}
}
