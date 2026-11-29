package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
)

func (f *fakeSearcher) searchedKinds() []config.SearchKind {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.kinds)
}

func searchBarLine(h *harness) string {
	return strings.SplitN(h.view(), "\n", 2)[0]
}

func TestCtrlTCyclesTheKindFromTheSearchBox(t *testing.T) {
	h := newHarness(t, 100, 30, nil)
	h.typeText("blind")
	if !strings.HasSuffix(strings.TrimRight(searchBarLine(h), " "), "[all]") {
		t.Fatalf("search bar = %q", searchBarLine(h))
	}
	for _, want := range []string{"[films & tv]", "[music]", "[all]"} {
		h.press("ctrl+t")
		if line := searchBarLine(h); !strings.Contains(line, want) {
			t.Errorf("search bar = %q, want %s", line, want)
		}
	}
	if h.m.focus != focusSearch || h.m.input.Value() != "blind" {
		t.Errorf("focus %v, input %q: Ctrl+T must not leave or type into the search box", h.m.focus, h.m.input.Value())
	}
	if n := len(h.searcher.searchedKinds()); n != 0 {
		t.Errorf("%d searches started without results shown", n)
	}
	h.press("enter")
	if got := h.searcher.searchedKinds(); !slices.Equal(got, []config.SearchKind{config.SearchAll}) {
		t.Errorf("kinds searched = %v", got)
	}
}

func TestCtrlTRepeatsTheSearchFromTheResults(t *testing.T) {
	h := newHarness(t, 100, 30, nil)
	h.search("the slip")
	if h.m.focus != focusResults {
		t.Fatalf("focus = %v", h.m.focus)
	}
	h.press("ctrl+t")
	h.press("ctrl+t")
	if h.m.focus != focusResults {
		t.Errorf("focus = %v after Ctrl+T, want the results", h.m.focus)
	}
	want := []config.SearchKind{config.SearchAll, config.SearchVideo, config.SearchMusic}
	if got := h.searcher.searchedKinds(); !slices.Equal(got, want) {
		t.Errorf("kinds searched = %v, want %v", got, want)
	}
	h.searcher.mu.Lock()
	queries := slices.Clone(h.searcher.queries)
	h.searcher.mu.Unlock()
	if !slices.Equal(queries, []string{"the slip", "the slip", "the slip"}) {
		t.Errorf("queries = %q", queries)
	}
	if h.m.search.kind != config.SearchMusic || !strings.Contains(searchBarLine(h), "[music]") {
		t.Errorf("search kind %q, bar %q", h.m.search.kind, searchBarLine(h))
	}

	// From the downloads pane the repeat runs too, and the focus stays.
	h.press("tab")
	h.press("ctrl+t")
	if h.m.focus != focusDownloads || h.m.search.kind != config.SearchAll {
		t.Errorf("focus %v, kind %q", h.m.focus, h.m.search.kind)
	}
}

func TestKindStartsFromOptions(t *testing.T) {
	h := newHarness(t, 100, 30, func(o *Options) { o.Kind = config.SearchMusic })
	if !strings.Contains(searchBarLine(h), "[music]") {
		t.Errorf("search bar = %q", searchBarLine(h))
	}
	h.search("x")
	if got := h.searcher.searchedKinds(); !slices.Equal(got, []config.SearchKind{config.SearchMusic}) {
		t.Errorf("kinds searched = %v", got)
	}
	if bad := newHarness(t, 100, 30, func(o *Options) { o.Kind = "films" }); bad.m.kind != config.SearchAll {
		t.Errorf("unknown start kind gave %q", bad.m.kind)
	}
}

func musicResult(title, hash string, size int64, seeders int) indexer.Result {
	r := res("apibay", title, hash, size, seeders, 1)
	r.Category = indexer.CategoryMusic
	return r
}

func TestAlbumAndCollectionRows(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.search("nine inch nails")
	h.event(indexer.Event{IndexerID: "apibay", Done: true, Results: []indexer.Result{
		musicResult("Nine Inch Nails - The Slip [2CD] (2008) [mp3@320]", hashWebDL, 200e6, 40),
		musicResult("Nine Inch Nails - The Slip (2008) FLAC", hashBluRay, 600e6, 10),
		musicResult("Nine Inch Nails - Discography (1989-2020) FLAC", hashTS, 12e9, 30),
	}})
	h.flush()
	if got := h.interp.calls; got == 0 {
		t.Fatal("no interpretation")
	}
	view := h.view()
	for _, want := range []string{
		"Nine Inch Nails - The Slip (2008) · album",
		"Nine Inch Nails: discography · collection",
		"★ mp3-320 200M S:40",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
	h.press("right")
	view = h.view()
	if !strings.Contains(view, "  mp3-320") || !strings.Contains(view, "  flac") {
		t.Errorf("release rows lack the format:\n%s", view)
	}
	if strings.Contains(view, "BluRay") {
		t.Errorf("album rows show a video source:\n%s", view)
	}

	h.press("i")
	text := strings.Join(h.m.dialog.(*textDialog).lines, "\n")
	if !strings.Contains(text, "Kind: album") || !strings.Contains(text, "Artist: Nine Inch Nails") {
		t.Errorf("group details:\n%s", text)
	}
	h.press("esc", "down", "i")
	text = strings.Join(h.m.dialog.(*textDialog).lines, "\n")
	for _, want := range []string{"Artist: Nine Inch Nails", "Album: The Slip", "Year: 2008", "Format: mp3-320"} {
		if !strings.Contains(text, want) {
			t.Errorf("release details lack %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Resolution:") {
		t.Errorf("music release details show video fields:\n%s", text)
	}
}

func TestGroupLabelOfMusic(t *testing.T) {
	for _, tt := range []struct {
		g    release.Group
		want string
	}{
		{release.Group{Kind: release.KindAlbum, Year: 2010}, "(2010) · album"},
		{release.Group{Kind: release.KindAlbum}, "· album"},
		{release.Group{Kind: release.KindCollection, Year: 1988}, "· collection"},
	} {
		if got := groupLabel(tt.g); got != tt.want {
			t.Errorf("groupLabel(%+v) = %q, want %q", tt.g, got, tt.want)
		}
	}
}

func TestHelpDocumentsKindAndAlbums(t *testing.T) {
	text := strings.Join(newHelpDialog(newHarness(t, 120, 40, nil).m).lines, "\n")
	for _, want := range []string{"Ctrl+T search kind: all → films & tv → music", "Music: album · collection"} {
		if !strings.Contains(text, want) {
			t.Errorf("help lacks %q", want)
		}
	}
}
