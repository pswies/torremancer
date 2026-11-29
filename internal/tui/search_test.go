package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
)

func TestSearchStreamsAndDebouncesInterpretation(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.search("caminandes llamigos")
	if got := h.searcher.queries; len(got) != 1 || got[0] != "caminandes llamigos" {
		t.Fatalf("queries = %q", got)
	}
	if h.m.focus != focusResults {
		t.Errorf("focus = %v, want results after Enter", h.m.focus)
	}
	if !strings.Contains(h.view(), "Searching…") {
		t.Errorf("empty results pane should say Searching…")
	}

	h.event(indexer.Event{IndexerID: "apibay", Results: apibayResults(), Done: true})
	h.event(indexer.Event{IndexerID: "knaben", Results: knabenResults(), Done: true})
	if h.interp.calls != 0 {
		t.Fatalf("interpreter ran %d times before the debounce tick", h.interp.calls)
	}
	if !h.m.search.scheduled {
		t.Fatal("no interpretation scheduled")
	}
	h.flush()
	if h.interp.calls != 1 {
		t.Fatalf("interpreter ran %d times for one tick, want 1", h.interp.calls)
	}
	if n := len(h.m.results.groups); n != 2 {
		t.Fatalf("groups = %d, want 2", n)
	}
	// A tick with nothing new does not regroup.
	h.flush()
	if h.interp.calls != 1 {
		t.Errorf("idle tick regrouped")
	}

	h.event(indexer.Event{IndexerID: "kickasstorrents", Err: errTimeout, Done: true})
	h.event(indexer.Event{IndexerID: "eztv", Note: indexer.NoteNoIMDbID, Done: true})
	if h.m.search.dirty || h.interp.calls != 1 {
		t.Errorf("events without results must not schedule a regroup")
	}
	line := h.m.indexerLine(120)
	for _, want := range []string{"apibay ✓2", "knaben ✓3", "✗ kickasstorrents timeout", "eztv skipped: no IMDb id", "1 pending"} {
		if !strings.Contains(line, want) {
			t.Errorf("indexer line %q lacks %q", line, want)
		}
	}

	// The last indexer answers with results and the channel closes before
	// the tick: closing interprets at once.
	h.event(indexer.Event{IndexerID: "yts", Results: []indexer.Result{
		res("yts", "Caminandes Llamigos (2016) [1080p] [WEBRip] [x265]", "5555555555555555555555555555555555555555", 2_000_000_000, 100, 5),
	}, Done: true})
	h.update(searchEventMsg{gen: h.m.search.gen, ok: false})
	if !h.m.search.done || h.interp.calls != 2 {
		t.Errorf("done=%v calls=%d, want done and a final regroup", h.m.search.done, h.interp.calls)
	}
	if strings.Contains(h.m.indexerLine(120), "pending") {
		t.Errorf("finished search still shows pending indexers")
	}
}

func TestSearchChannelClosedMarksSilentIndexersFailed(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.search("caminandes")
	h.update(searchEventMsg{gen: h.m.search.gen, ok: false})
	if got := h.m.indexerLine(120); !strings.Contains(got, "✗ apibay no answer") {
		t.Errorf("indexer line = %q", got)
	}
	if !strings.Contains(h.view(), "No results.") {
		t.Errorf("finished empty search should say No results.")
	}
}

func TestNewSearchCancelsTheRunningOne(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.search("caminandes")
	oldGen := h.m.search.gen
	h.press("/")
	for range len("caminandes") {
		h.press("backspace")
	}
	h.typeText("sintel")
	h.press("enter")
	if err := h.searcher.ctxs[0].Err(); err == nil {
		t.Error("first search was not cancelled")
	}
	if h.searcher.queries[1] != "sintel" {
		t.Errorf("second query = %q", h.searcher.queries[1])
	}
	// A late event of the old search is ignored.
	h.update(searchEventMsg{gen: oldGen, ev: indexer.Event{IndexerID: "apibay", Results: apibayResults()}, ok: true})
	if len(h.m.search.results) != 0 {
		t.Error("stale event was recorded")
	}
	h.update(interpretMsg{gen: oldGen})
	if h.interp.calls != 0 {
		t.Error("stale tick regrouped")
	}
}

func TestEmptyQueryDoesNotSearch(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.typeText("   ")
	if cmd := h.press("enter"); cmd != nil || len(h.searcher.queries) != 0 {
		t.Error("blank query started a search")
	}
}

func TestWaitEventReadsTheChannel(t *testing.T) {
	ch := make(chan indexer.Event, 1)
	ch <- indexer.Event{IndexerID: "x", Done: true}
	msg := waitEvent(7, ch)().(searchEventMsg)
	if !msg.ok || msg.gen != 7 || msg.ev.IndexerID != "x" {
		t.Errorf("msg = %+v", msg)
	}
	close(ch)
	if msg := waitEvent(7, ch)().(searchEventMsg); msg.ok {
		t.Error("closed channel reported ok")
	}
}

func TestCursorStaysOnGroupDuringRegrouping(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.search("caminandes")
	h.event(indexer.Event{IndexerID: "knaben", Results: knabenResults()})
	h.flush()
	// Move to "Caminandes (2013)".
	target := ""
	for i, p := range h.m.results.rows {
		if g := h.m.results.groups[p.g]; p.r < 0 && g.Year == 2013 {
			h.m.results.cursor = i
			target = g.Key
		}
	}
	if target == "" {
		t.Fatal("no 2013 group")
	}
	// More results arrive that rank above it.
	h.event(indexer.Event{IndexerID: "apibay", Results: apibayResults()})
	h.event(indexer.Event{IndexerID: "yts", Results: []indexer.Result{
		res("yts", "Sprite.Fright.2021.1080p.WEB-DL.x265-NEW", "6666666666666666666666666666666666666666", 2e9, 9000, 10),
	}})
	h.flush()
	g, r, ok := h.m.results.current()
	if !ok || g.Key != target || r != -1 {
		t.Errorf("cursor on %q/%d, want group %q", g.Key, r, target)
	}
	if h.m.focus != focusResults {
		t.Error("regrouping moved focus")
	}
}

func TestCursorStaysOnReleaseInExpandedGroup(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	streamCaminandes(h)
	h.press("right", "down", "down") // second release of the first group
	g, r, _ := h.m.results.current()
	want := g.Releases[r].InfoHash

	// A new release of the same title with more seeders ranks first.
	h.event(indexer.Event{IndexerID: "yts", Results: []indexer.Result{
		res("yts", "Caminandes.Llamigos.2016.1080p.BluRay.x265-TOP", "7777777777777777777777777777777777777777", 3e9, 99999, 10),
	}})
	h.flush()
	g, r, ok := h.m.results.current()
	if !ok || r < 0 || g.Releases[r].InfoHash != want {
		t.Fatalf("cursor left release %s", want)
	}
}

func TestCursorKeepsScreenRowWhenListScrolls(t *testing.T) {
	h := newHarness(t, 80, 14, nil)
	h.search("caminandes llamigos")
	var rs []indexer.Result
	for i := range 20 {
		hash := fmt.Sprintf("%040x", i+1)
		rs = append(rs, res("apibay", fmt.Sprintf("Caminandes.Llamigos.2016.1080p.WEB-DL.x264-G%02d", i), hash, 2e9, 100+i, 1))
	}
	h.event(indexer.Event{IndexerID: "apibay", Results: rs})
	h.flush()
	h.press("right")
	for range 10 {
		h.press("down")
	}
	g, r, _ := h.m.results.current()
	want := g.Releases[r].InfoHash
	before := h.m.results.cursor - h.m.results.scroll
	if h.m.results.scroll == 0 {
		t.Fatal("setup: list does not scroll")
	}
	h.event(indexer.Event{IndexerID: "knaben", Results: []indexer.Result{
		res("knaben", "Caminandes.Llamigos.2016.1080p.WEB-DL.x265-TOP", "7777777777777777777777777777777777777777", 2e9, 99999, 10),
	}})
	h.flush()
	g, r, _ = h.m.results.current()
	if r < 0 || g.Releases[r].InfoHash != want {
		t.Fatalf("cursor left release %s", want)
	}
	if after := h.m.results.cursor - h.m.results.scroll; after != before {
		t.Errorf("cursor moved on screen from row %d to %d", before, after)
	}
}

func TestIndexerLineCompactsWhenTooLong(t *testing.T) {
	var ids []string
	for i := range 18 {
		ids = append(ids, fmt.Sprintf("indexer%02d", i))
	}
	h := newHarness(t, 80, 24, func(o *Options) { o.IndexerIDs = ids })
	h.search("caminandes")
	// indexer00..13 answer with i%4 results: four of them with none.
	for i := range 14 {
		var rs []indexer.Result
		for j := range i % 4 {
			rs = append(rs, res(ids[i], "Caminandes.2013.1080p.WEB-DL.x265-G", fmt.Sprintf("%040x", i*10+j+1), 2e9, 5, 1))
		}
		h.event(indexer.Event{IndexerID: ids[i], Results: rs, Done: true})
	}
	h.event(indexer.Event{IndexerID: ids[14], Err: errTimeout, Done: true})
	h.event(indexer.Event{IndexerID: ids[15], Err: errBoom, Done: true})
	line := h.m.indexerLine(80)
	if got := strings.TrimRight(line, " "); got != " ✗ indexer14 timeout · ✗ indexer15 boom · +10 ✓ · 4 empty · 2 pending" {
		t.Errorf("80-column line %q", got)
	}
	line = h.m.indexerLine(100)
	// Failures come first, then successes with the most results (ties by
	// name), then a count of what was folded; empty answers are only
	// counted.
	want := " ✗ indexer14 timeout · ✗ indexer15 boom · indexer03 ✓3 · indexer07 ✓3 · +8 ✓ · 4 empty · 2 pending"
	if strings.TrimRight(line, " ") != want {
		t.Errorf("compact line\n got %q\nwant %q", line, want)
	}
	if strings.Contains(line, "✓0") {
		t.Errorf("empty answer shown: %q", line)
	}
	wide := h.m.indexerLine(300)
	if !strings.Contains(wide, "indexer11 ✓3 · indexer02 ✓2") || !strings.Contains(wide, "indexer13 ✓1 · 4 empty · 2 pending") {
		t.Errorf("wide line %q", wide)
	}
	h.press("esc", "?")
	if help := strings.Join(h.m.dialog.(*textDialog).lines, "\n"); !strings.Contains(help, "indexer00          ✓ 0 results") {
		t.Errorf("help lacks the empty answer:\n%s", help)
	}
	if width(line) != 100 {
		t.Errorf("line width %d", width(line))
	}
}

func TestGroupLabel(t *testing.T) {
	tests := []struct {
		g    release.Group
		want string
	}{
		{release.Group{Kind: release.KindMovie, Year: 2024}, "(2024)"},
		{release.Group{Kind: release.KindMovie}, ""},
		{release.Group{Kind: release.KindEpisode, Season: 2, Episode: 5}, "S02E05"},
		{release.Group{Kind: release.KindSeasonPack, Season: 3}, "Season 3"},
		{release.Group{Kind: release.KindOther}, ""},
	}
	for _, tt := range tests {
		if got := groupLabel(tt.g); got != tt.want {
			t.Errorf("groupLabel(%+v) = %q, want %q", tt.g, got, tt.want)
		}
	}
}

func TestIndexerLineUsesTheWidthAndHelpListsAll(t *testing.T) {
	var ids []string
	for i := range 18 {
		ids = append(ids, fmt.Sprintf("site%02d", i))
	}
	h := newHarness(t, 120, 40, func(o *Options) { o.IndexerIDs = ids })
	h.search("caminandes")
	for i := range 17 {
		h.event(indexer.Event{IndexerID: ids[i], Results: apibayResults()[:1], Done: true})
	}
	h.event(indexer.Event{IndexerID: ids[17], Note: indexer.NoteNoIMDbID, Done: true})
	line := h.m.indexerLine(120)
	if !strings.HasPrefix(line, " site17 skipped: no IMDb id · site00 ✓1 · site01 ✓1") {
		t.Errorf("line = %q", line)
	}
	shown := strings.Count(line, "✓1")
	if shown < 5 || !strings.Contains(line, fmt.Sprintf("+%d ✓", 17-shown)) {
		t.Errorf("line shows %d successes: %q", shown, line)
	}
	if width(strings.TrimRight(line, " ")) < 100 {
		t.Errorf("line leaves the width unused: %q", line)
	}
	h.press("esc", "?")
	help := strings.Join(h.m.dialog.(*textDialog).lines, "\n")
	for _, id := range ids[:17] {
		if !strings.Contains(help, id+"             ✓ 1 result") {
			t.Errorf("help lacks %s:\n%s", id, help)
		}
	}
	if !strings.Contains(help, "site17             skipped: no IMDb id") {
		t.Errorf("help lacks the skipped indexer:\n%s", help)
	}
}

func nightOfTheLivingDeadLookup() *indexer.TitleLookup {
	return &indexer.TitleLookup{
		Alternatives: []indexer.AltTitle{{Title: "Night of the Living Dead\x1b[31m", Verified: true, Sources: []string{"wikidata (pl)", "imdb"}}},
		Sources: []indexer.TitleSourceReport{
			{ID: "imdb", Rows: 1, Accepted: 1},
			{ID: "wikidata", Language: "pl", Rows: 1, Accepted: 1},
			{ID: "wikipedia", Language: "pl", Err: errTimeout},
		},
	}
}

func TestAlternativeTitlesShowAndRegroup(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.search("noc żywych trupów")
	h.event(indexer.Event{IndexerID: "apibay", Results: []indexer.Result{
		res("apibay", "Night.of.the.Living.Dead.1968.1080p.WEB-DL.x264-GRP", "1111111111111111111111111111111111111111", 2_000_000_000, 100, 5),
	}})
	h.flush()
	if n := len(h.m.results.groups); n != 0 {
		t.Fatalf("groups before the lookup = %d, want none", n)
	}
	h.event(indexer.Event{Titles: nightOfTheLivingDeadLookup()})
	if _, ok := h.m.search.indexers[""]; ok {
		t.Error("the titles event was counted as an indexer")
	}
	h.flush()
	if len(h.m.results.groups) != 1 || h.m.results.groups[0].Title != "Night of the Living Dead" {
		t.Fatalf("groups = %+v, want the Night of the Living Dead group", h.m.results.groups)
	}
	line := h.m.indexerLine(120)
	if !strings.HasPrefix(line, " also as: Night of the Living Dead · ") || strings.Contains(line, "\x1b[31m") {
		t.Errorf("indexer line = %q", line)
	}
	if narrow := h.m.indexerLine(60); width(narrow) != 60 || !strings.Contains(narrow, "also as:") {
		t.Errorf("narrow line = %q (width %d)", narrow, width(narrow))
	}

	h.press("esc", "?")
	help := strings.Join(h.m.dialog.(*textDialog).lines, "\n")
	for _, want := range []string{
		"Other titles of the last search",
		"Night of the Living Dead · matched by wikidata (pl), imdb",
		"imdb               ✓ 1 rows, 1 titles kept",
		"wikidata (pl)      ✓ 1 rows, 1 titles kept",
		"wikipedia (pl)     ✗ timeout",
		"Indexers in the last search",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("help lacks %q:\n%s", want, help)
		}
	}
}

func TestNoAlternativesLeaveTheLineAlone(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.search("ubuntu")
	h.event(indexer.Event{Titles: &indexer.TitleLookup{}})
	if line := h.m.indexerLine(120); strings.Contains(line, "also as") {
		t.Errorf("line = %q", line)
	}
	if h.m.search.dirty {
		t.Error("an empty lookup scheduled a regroup")
	}
}
