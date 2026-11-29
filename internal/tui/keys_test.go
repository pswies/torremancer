package tui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/torrent"
)

func isQuit(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

func TestEnterOnTitleDownloadsBestRelease(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	streamCaminandes(h)
	cmd := h.press("enter")
	if !strings.Contains(h.m.notice.text, "Adding") {
		t.Errorf("notice = %q", h.m.notice.text)
	}
	h.run(cmd)
	if len(h.engine.added) != 1 {
		t.Fatalf("added %d", len(h.engine.added))
	}
	req := h.engine.added[0]
	if req.InfoHash != hashWebDL || !strings.Contains(req.Magnet, "tr=") {
		t.Errorf("request = %+v", req)
	}
	if req.Release.Kind != release.KindMovie || req.Release.Title == "" || req.Release.Year != 2016 ||
		req.Release.Resolution != "1080p" || req.Release.Source != "web-dl" {
		t.Errorf("release info = %+v", req.Release)
	}
	if req.SwarmSeeders != 4120 || req.SwarmLeechers != 310 {
		t.Errorf("swarm = %d/%d", req.SwarmSeeders, req.SwarmLeechers)
	}
	if !strings.HasPrefix(h.m.notice.text, "Added ") {
		t.Errorf("notice = %q", h.m.notice.text)
	}
	if h.m.focus != focusResults {
		t.Error("adding a new download moved focus")
	}
	if len(h.m.downloads.items) != 1 {
		t.Error("download list not refreshed")
	}
}

func TestEnterOnTitleWithoutBestExpands(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	streamCaminandes(h)
	h.press("down") // Caminandes (2013): its only release is over max_size_gb
	g, _, _ := h.m.results.current()
	if g.Best != -1 {
		t.Fatalf("setup: Best = %d", g.Best)
	}
	if cmd := h.press("enter"); cmd != nil {
		t.Error("Enter without a best pick started a download")
	}
	if !h.m.results.expanded[g.Key] {
		t.Error("group not expanded")
	}
}

func TestEnterOnReleaseDownloadsIt(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	streamCaminandes(h)
	h.press("space", "down", "down")
	h.run(h.press("enter"))
	if len(h.engine.added) != 1 || h.engine.added[0].InfoHash != hashBluRay {
		t.Errorf("added = %+v", h.engine.added)
	}
}

func TestEpisodeQueryRestrictsSelection(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.search("show s02e05")
	h.event(indexer.Event{IndexerID: "apibay", Results: []indexer.Result{
		res("apibay", "Show.S02.1080p.WEB-DL.x265-GRP", hashWebDL, 6e9, 100, 1),
	}})
	h.flush()
	h.run(h.press("enter"))
	req := h.engine.added[0]
	if req.WantSeason != 2 || req.WantEpisode != 5 {
		t.Errorf("want = S%dE%d", req.WantSeason, req.WantEpisode)
	}
}

func TestDownloadResolvesDetailsPageFirst(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.searcher.resolved = indexer.Result{TorrentURL: "https://example.org/x.torrent"}
	h.search("sintel")
	h.event(indexer.Event{IndexerID: "kickasstorrents", Results: []indexer.Result{{
		IndexerID: "kickasstorrents", Title: "Sintel.2010.1080p.WEB-DL.x264-GRP", DetailsURL: "https://example.org/d/1",
		Size: 1e9, Seeders: 10, Leechers: 1,
	}}})
	h.flush()
	h.run(h.press("enter"))
	if len(h.engine.added) != 1 || h.engine.added[0].TorrentURL != "https://example.org/x.torrent" {
		t.Errorf("added = %+v", h.engine.added)
	}

	h.searcher.resolveE = errors.New("detail page gone")
	h.engine.added = nil
	h.engine.items = nil
	h.m.refresh()
	h.run(h.press("enter"))
	if len(h.engine.added) != 0 || !strings.Contains(h.m.lastErr, "detail page gone") {
		t.Errorf("added %v, lastErr %q", h.engine.added, h.m.lastErr)
	}
}

func TestAddFailureShowsError(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.engine.addErr = errors.New("disk full")
	streamCaminandes(h)
	h.run(h.press("enter"))
	if !h.m.notice.err || !strings.Contains(h.m.notice.text, "disk full") {
		t.Errorf("notice = %+v", h.m.notice)
	}
	if !strings.Contains(h.view(), "disk full") {
		t.Error("error not in the status bar")
	}
}

func TestDuplicateAddFocusesExisting(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.engine.items = append(sampleDownloads(), torrent.Status{ID: torrent.ID(hashWebDL), Name: "Caminandes.Llamigos", State: torrent.StateDownloading})
	h.m.refresh()
	streamCaminandes(h)
	if cmd := h.press("enter"); cmd != nil {
		t.Error("duplicate started an add")
	}
	if h.m.focus != focusDownloads || h.m.downloads.cursor != 2 {
		t.Errorf("focus %v cursor %d", h.m.focus, h.m.downloads.cursor)
	}
	if !strings.Contains(h.m.notice.text, "Already in downloads") {
		t.Errorf("notice = %q", h.m.notice.text)
	}

	// The engine reports a duplicate the list did not show by hash, e.g. a
	// release without a hash that resolves to an existing torrent.
	h2 := newHarness(t, 120, 40, nil)
	h2.engine.items = []torrent.Status{{ID: "ffffffffffffffffffffffffffffffffffffffff", Name: "existing"}}
	h2.m.refresh()
	h2.search("sintel")
	h2.event(indexer.Event{IndexerID: "x", Results: []indexer.Result{{
		IndexerID: "x", Title: "Sintel.2010.720p.WEB-DL.x264-G",
		TorrentURL: "https://e/x.torrent", Size: 1e9, Seeders: 5, Leechers: 1,
	}}})
	h2.flush()
	h2.run(h2.press("enter"))
	if h2.m.focus != focusDownloads || !strings.Contains(h2.m.notice.text, "Already in downloads") {
		t.Errorf("focus %v notice %q", h2.m.focus, h2.m.notice.text)
	}
}

func TestExpandCollapse(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	streamCaminandes(h)
	g, _, _ := h.m.results.current()
	h.press("right")
	if !h.m.results.expanded[g.Key] || len(h.m.results.rows) != 2+len(g.Releases) {
		t.Fatalf("not expanded: rows %d", len(h.m.results.rows))
	}
	h.press("down", "down", "left")
	if _, r, _ := h.m.results.current(); r != -1 || h.m.results.expanded[g.Key] {
		t.Errorf("← on a release should collapse and move to the title")
	}
	h.press("space")
	if !h.m.results.expanded[g.Key] {
		t.Error("space did not expand")
	}
	h.press("left")
	if h.m.results.expanded[g.Key] {
		t.Error("← on a title did not collapse")
	}
}

type stubInterpreter struct{ groups []release.Group }

func (s stubInterpreter) Interpret(string, config.SearchKind, []string, []indexer.Result) release.Interpretation {
	return release.Interpretation{Groups: s.groups}
}

func TestOtherGroupIsFlat(t *testing.T) {
	a := res("linuxtracker", "ubuntu-24.04-desktop-amd64.iso", hashWebDL, 6e9, 100, 1)
	b := res("linuxtracker", "ubuntu-24.04-server-amd64.iso", hashBluRay, 3e9, 50, 1)
	other := release.Group{Key: release.OtherKey, Title: release.OtherTitle, Kind: release.KindOther, Best: -1, Releases: []release.Release{
		{InfoHash: hashWebDL, Title: a.Title, Size: a.Size, Seeders: 100, Leechers: 1, Sources: []indexer.Result{a}},
		{InfoHash: hashBluRay, Title: b.Title, Size: b.Size, Seeders: 50, Leechers: 1, Sources: []indexer.Result{b}},
	}}
	h := newHarness(t, 120, 40, func(o *Options) { o.Interpreter = stubInterpreter{[]release.Group{other}} })
	h.search("ubuntu")
	h.event(indexer.Event{IndexerID: "linuxtracker", Results: []indexer.Result{a, b}})
	h.flush()
	if len(h.m.results.rows) != 3 {
		t.Fatalf("rows = %d, want header and 2 releases", len(h.m.results.rows))
	}
	if cmd := h.press("enter"); cmd != nil {
		t.Error("Enter on the Other header started a download")
	}
	h.press("right")
	if len(h.m.results.rows) != 3 {
		t.Error("Other group changed on expand")
	}
	view := h.view()
	if !strings.Contains(view, release.OtherTitle) || !strings.Contains(view, "ubuntu-24.04-server-amd64.iso") {
		t.Errorf("view lacks the flat Other group:\n%s", view)
	}
	h.press("down")
	h.run(h.press("enter"))
	if req := h.engine.added[0]; req.Release.Kind != release.KindOther || req.Release.Title != "" {
		t.Errorf("release info for Other = %+v", req.Release)
	}
}

func TestResultsNavigation(t *testing.T) {
	h := newHarness(t, 80, 14, nil)
	h.search("caminandes llamigos")
	var rs []indexer.Result
	for i := range 20 {
		rs = append(rs, res("apibay", sprintf("Caminandes.Llamigos.2016.1080p.WEB-DL.x264-G%02d", i), sprintf("%040x", i+1), 2e9, 100+i, 1))
	}
	h.event(indexer.Event{IndexerID: "apibay", Results: rs})
	h.flush()
	h.press("right")
	rsState := &h.m.results
	last := len(rsState.rows) - 1
	steps := []struct {
		key  string
		want int
	}{
		{"j", 1},
		{"down", 2},
		{"k", 1},
		{"up", 0},
		{"up", 0},
		{"pgdown", h.m.resultsHeight() - 1},
		{"pgup", 0},
		{"end", last},
		{"home", 0},
		{"G", last},
		{"g", 0},
	}
	for _, s := range steps {
		h.press(s.key)
		if rsState.cursor != s.want {
			t.Errorf("after %s cursor = %d, want %d", s.key, rsState.cursor, s.want)
		}
		if rsState.cursor < rsState.scroll || rsState.cursor >= rsState.scroll+h.m.resultsHeight() {
			t.Errorf("after %s cursor %d not visible (scroll %d)", s.key, rsState.cursor, rsState.scroll)
		}
	}
}

func TestFocusKeys(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	if h.m.focus != focusSearch {
		t.Fatal("initial focus is not the search bar")
	}
	h.press("tab")
	if h.m.focus != focusDownloads {
		t.Errorf("tab without results: focus %v", h.m.focus)
	}
	h.press("/")
	if h.m.focus != focusSearch {
		t.Error("/ did not focus search")
	}
	streamCaminandes(h)
	h.press("tab")
	if h.m.focus != focusDownloads {
		t.Error("tab from results")
	}
	h.press("tab")
	if h.m.focus != focusResults {
		t.Error("tab from downloads")
	}
	h.press("/")
	h.press("esc")
	if h.m.focus != focusResults {
		t.Error("esc in the search bar should return to the results")
	}
	h.press("esc")
	if h.m.search != nil || h.m.focus != focusDownloads {
		t.Error("esc did not close the results")
	}
	if strings.Contains(h.view(), "Results") {
		t.Error("results pane still drawn")
	}
	// Typing q in the search bar is text, not quit.
	h.press("/")
	if cmd := h.press("q"); isQuit(cmd) || h.m.input.Value() != "caminandes llamigosq" {
		t.Errorf("q in search: value %q", h.m.input.Value())
	}
}

func TestDownloadKeys(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.engine.items = sampleDownloads()
	h.m.refresh()
	h.press("tab")
	id0, id1 := h.engine.items[0].ID, h.engine.items[1].ID

	h.run(h.press("p"))
	h.engine.items[0].State = torrent.StatePaused
	h.m.refresh()
	h.run(h.press("p"))
	h.press("j")
	h.run(h.press("o"))
	want := []string{"pause " + string(id0), "resume " + string(id0)}
	if strings.Join(h.engine.calls, ";") != strings.Join(want, ";") {
		t.Errorf("calls = %q", h.engine.calls)
	}
	if len(h.opened) != 1 || h.opened[0] != "/downloads" {
		t.Errorf("opened %q, want the parent of a missing path", h.opened)
	}

	h.press("i")
	if d, ok := h.m.dialog.(*textDialog); !ok || !strings.Contains(strings.Join(d.lines, "\n"), "Big.Buck.Bunny") {
		t.Fatalf("details dialog = %#v", h.m.dialog)
	}
	h.press("esc")

	// d asks first; n keeps the download.
	h.press("d", "n")
	if h.m.dialog != nil || len(h.engine.calls) != 2 {
		t.Fatal("n should cancel the removal")
	}
	h.run(h.press("d", "y"))
	if h.engine.calls[2] != "remove "+string(id1) {
		t.Errorf("calls = %q", h.engine.calls)
	}
	if len(h.m.downloads.items) != 1 || h.m.downloads.cursor != 0 {
		t.Errorf("items %d cursor %d after removal", len(h.m.downloads.items), h.m.downloads.cursor)
	}

	// D defaults to No.
	if cmd := h.press("D", "enter"); cmd != nil || len(h.engine.calls) != 3 {
		t.Error("Enter on the delete-data confirmation removed the download")
	}
	h.press("D", "left")
	h.run(h.press("enter"))
	if h.engine.calls[3] != "remove+data "+string(id0) {
		t.Errorf("calls = %q", h.engine.calls)
	}
}

func TestDownloadsNavigationKeepsCursorOnRefresh(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.engine.items = sampleDownloads()
	h.m.refresh()
	h.press("tab", "end")
	if h.m.downloads.cursor != 1 {
		t.Fatalf("cursor %d", h.m.downloads.cursor)
	}
	h.press("home")
	if h.m.downloads.cursor != 0 {
		t.Fatalf("home: cursor %d", h.m.downloads.cursor)
	}
	h.press("pgdown")
	if h.m.downloads.cursor != 1 {
		t.Fatalf("pgdown: cursor %d", h.m.downloads.cursor)
	}
	// A new download inserted before the selected one.
	h.engine.items = append([]torrent.Status{{ID: "cccccccccccccccccccccccccccccccccccccccc", Name: "new"}}, h.engine.items...)
	h.update(tickMsg{})
	if cur, _ := h.m.downloads.current(); cur.ID != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Errorf("cursor moved to %s", cur.ID)
	}
}

func TestFilePicker(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.engine.items = sampleDownloads()
	h.m.refresh()
	h.press("tab")

	h.engine.filesErr = torrent.ErrNoMetadata
	h.run(h.press("f"))
	if h.m.dialog != nil || !strings.Contains(h.m.notice.text, "not known yet") {
		t.Fatalf("no metadata: dialog %v notice %q", h.m.dialog, h.m.notice.text)
	}

	h.engine.filesErr = nil
	h.engine.files = []torrent.File{
		{Index: 0, Path: "Sintel/Sintel.mkv", Length: 1e9, Completed: 5e8, Selected: true},
		{Index: 1, Path: "Sintel/Sample.mkv", Length: 1e7},
		{Index: 2, Path: "Sintel/Sintel.en.srt", Length: 5e4, Selected: true},
	}
	h.run(h.press("f"))
	if _, ok := h.m.dialog.(*filePicker); !ok {
		t.Fatalf("dialog = %#v", h.m.dialog)
	}
	view := h.view()
	for _, want := range []string{"2 of 3 files selected", "[x] Sintel/Sintel.mkv", "[ ] Sintel/Sample.mkv", "1.0G", "50%"} {
		if !strings.Contains(view, want) {
			t.Errorf("picker lacks %q", want)
		}
	}
	h.press("n")
	h.press("enter")
	if h.m.dialog == nil || !h.m.notice.err {
		t.Error("applying an empty selection should be refused")
	}
	h.press("a", "down", "space")
	h.run(h.press("enter"))
	if h.m.dialog != nil || len(h.engine.selected) != 2 || h.engine.selected[0] != 0 || h.engine.selected[1] != 2 {
		t.Errorf("selected = %v", h.engine.selected)
	}
	h.run(h.press("f"))
	h.press("esc")
	if h.m.dialog != nil {
		t.Error("esc did not close the picker")
	}
}

func TestSubtitlePicker(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.engine.items = sampleDownloads()
	h.m.refresh()
	h.press("tab")
	h.press("s")
	if h.m.dialog != nil || !strings.Contains(h.m.notice.text, "once the download completes") {
		t.Fatalf("no statuses: dialog %v notice %q", h.m.dialog, h.m.notice.text)
	}

	id := h.engine.items[1].ID
	h.subs.statuses[id] = map[string]subtitles.Status{"en": subtitles.StatusApproximate, "pl": subtitles.StatusNone}
	h.subs.candidates = []subtitles.Candidate{
		{ProviderID: "opensubtitles", ReleaseName: "Big.Buck.Bunny.2008.720p.BluRay", Language: "pl", Score: 80, HashMatch: true},
		{ProviderID: "subf2m", ReleaseName: "Big.Buck.Bunny.S01E01", Language: "pl", Score: -100000},
	}
	h.update(SubtitlesChangedMsg{ID: id})
	h.press("j", "s")
	if _, ok := h.m.dialog.(*languageDialog); !ok {
		t.Fatalf("dialog = %#v", h.m.dialog)
	}
	if v := h.view(); !strings.Contains(v, "en     ≈ matched by name") || !strings.Contains(v, "pl     ✗ none found") {
		t.Errorf("language list:\n%s", v)
	}
	cmd := h.press("down", "enter")
	if d, ok := h.m.dialog.(*candidatesDialog); !ok || !d.loading {
		t.Fatalf("dialog = %#v", h.m.dialog)
	}
	if !strings.Contains(h.view(), "Searching subtitle providers") {
		t.Error("no loading state")
	}
	h.run(cmd)
	if h.subs.langsAsked[0] != "pl" {
		t.Errorf("asked %q", h.subs.langsAsked)
	}
	view := h.view()
	if !strings.Contains(view, "opensubtitles") || !strings.Contains(view, "hash") || !strings.Contains(view, "mismatch") {
		t.Errorf("candidate list:\n%s", view)
	}
	if subtitles.Eligible(h.subs.candidates[1]) {
		t.Fatal("setup: second candidate should be ineligible")
	}
	h.run(h.press("down", "enter"))
	if len(h.subs.replaced) != 1 || h.subs.replaced[0].ProviderID != "subf2m" {
		t.Errorf("replaced = %+v", h.subs.replaced)
	}
	if !strings.Contains(h.m.notice.text, "Subtitle replaced (pl)") {
		t.Errorf("notice = %q", h.m.notice.text)
	}
}

func TestSubtitlePickerSkipsLanguageChoiceForOneLanguage(t *testing.T) {
	h := newHarness(t, 120, 40, func(o *Options) { o.Languages = []string{"en"} })
	h.engine.items = sampleDownloads()[:1]
	h.subs.statuses[h.engine.items[0].ID] = map[string]subtitles.Status{"en": subtitles.StatusNone}
	h.m.refresh()
	h.press("tab")
	cmd := h.press("s")
	if _, ok := h.m.dialog.(*candidatesDialog); !ok {
		t.Fatalf("dialog = %#v", h.m.dialog)
	}
	h.run(cmd)
	if h.subs.langsAsked[0] != "en" {
		t.Errorf("asked %q", h.subs.langsAsked)
	}
	if !strings.Contains(h.view(), "No subtitles found.") {
		t.Error("empty candidate list")
	}
	h.press("esc")
	if h.m.dialog != nil {
		t.Error("esc did not close")
	}
}

func TestReleaseDetails(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	streamCaminandes(h)
	h.press("i")
	if d, ok := h.m.dialog.(*textDialog); !ok || !strings.Contains(strings.Join(d.lines, "\n"), "Best pick: Caminandes.Llamigos.2016.1080p") {
		t.Fatalf("group details = %#v", h.m.dialog)
	}
	h.press("esc", "right", "down", "i")
	text := strings.Join(h.m.dialog.(*textDialog).lines, "\n")
	for _, want := range []string{"Resolution: 1080p", "Source: WEB-DL", "Codec: x265", "Sources (2):", "• apibay", "• knaben", hashWebDL} {
		if !strings.Contains(text, want) {
			t.Errorf("release details lack %q:\n%s", want, text)
		}
	}
	h.press("i")
	if h.m.dialog != nil {
		t.Error("i did not close the details")
	}
}

func TestHelpOverlay(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.press("tab", "?")
	if !strings.Contains(h.view(), "▣ embedded in the video") {
		t.Error("help lacks the glyph legend")
	}
	h.press("down", "down", "pgdown")
	h.press("esc")
	if h.m.dialog != nil {
		t.Error("esc did not close help")
	}
}

func TestQuit(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.press("tab")
	if !isQuit(h.press("q")) {
		t.Error("q without active downloads should quit")
	}

	h.engine.items = sampleDownloads()
	h.m.refresh()
	if cmd := h.press("q"); cmd != nil {
		t.Error("q with active downloads quit without asking")
	}
	if !strings.Contains(h.view(), "2 downloads are active") {
		t.Error("no confirmation text")
	}
	h.press("n")
	if h.m.dialog != nil {
		t.Error("n did not cancel")
	}
	if !isQuit(h.press("q", "y")) {
		t.Error("y did not quit")
	}
	h.press("ctrl+c")
	if !isQuit(h.press("ctrl+c")) {
		t.Error("ctrl+c twice did not quit")
	}
	// Ctrl+C from the search bar also asks.
	h.press("/")
	if cmd := h.press("ctrl+c"); cmd != nil || h.m.dialog == nil {
		t.Error("ctrl+c in the search bar did not ask")
	}
	if !isQuit(h.press("enter")) {
		t.Error("Enter on the quit dialog defaults to yes")
	}
}

func TestFirstRun(t *testing.T) {
	h := newHarness(t, 100, 30, func(o *Options) { o.FirstRun = true; o.Languages = []string{"en"} })
	view := h.view()
	for _, want := range []string{"Welcome to Torremancer", "/home/user/.config/torremancer/config.toml", "OpenSubtitles.com", "> en"} {
		if !strings.Contains(view, want) {
			t.Errorf("first-run dialog lacks %q", want)
		}
	}
	// Keys go to the dialog, not the search bar.
	h.typeText(", english")
	h.press("enter")
	if d := h.m.dialog.(*firstRunDialog); !strings.Contains(d.err, `"english"`) {
		t.Errorf("err = %q", d.err)
	}
	if !strings.Contains(h.view(), "invalid language") {
		t.Error("validation error not shown")
	}
	if h.m.input.Value() != "" {
		t.Error("typing reached the search bar")
	}
	for range len("english") {
		h.press("backspace")
	}
	h.typeText("PL")
	h.run(h.press("enter"))
	if len(h.saved) != 1 || strings.Join(h.saved[0], ",") != "en,pl" {
		t.Errorf("saved %q", h.saved)
	}
	if h.m.dialog != nil || strings.Join(h.m.languages, ",") != "en,pl" {
		t.Errorf("dialog %v languages %q", h.m.dialog, h.m.languages)
	}
}

func TestCtrlCQuitsFromAnyDialog(t *testing.T) {
	h := newHarness(t, 100, 30, func(o *Options) { o.FirstRun = true })
	if !isQuit(h.press("ctrl+c")) {
		t.Error("ctrl+c in the first-run dialog did not quit")
	}
	h = newHarness(t, 100, 30, nil)
	h.engine.items = sampleDownloads()
	h.m.refresh()
	h.press("tab", "i")
	if cmd := h.press("ctrl+c"); cmd != nil {
		t.Error("ctrl+c with active downloads quit without asking")
	}
	if d, ok := h.m.dialog.(*confirmDialog); !ok || !d.quit {
		t.Errorf("dialog = %#v, want the quit confirmation", h.m.dialog)
	}
}

func TestFirstRunSaveFailureKeepsDialog(t *testing.T) {
	h := newHarness(t, 100, 30, func(o *Options) {
		o.FirstRun = true
		o.SaveLanguages = func([]string) error { return errors.New("read-only file system") }
	})
	h.run(h.press("enter"))
	d, ok := h.m.dialog.(*firstRunDialog)
	if !ok || !strings.Contains(d.err, "read-only") || d.saving {
		t.Fatalf("dialog = %#v", h.m.dialog)
	}
	h.press("esc")
	if h.m.dialog != nil || !strings.Contains(h.m.notice.text, "not written") {
		t.Errorf("esc: dialog %v notice %q", h.m.dialog, h.m.notice.text)
	}
}

func TestEngineEventsAndStatusBar(t *testing.T) {
	h := newHarness(t, 120, 40, func(o *Options) {
		o.Warnings = []string{"invalid indexer definition skipped: /x/bad.yaml: unknown key", "second"}
	})
	h.engine.items = sampleDownloads()
	h.update(EngineEventMsg{Event: torrent.EngineEvent{Kind: torrent.EventError, ID: h.engine.items[0].ID, Err: errors.New("tracker said no")}})
	view := h.view()
	if !strings.Contains(view, "Sintel.2010.1080p.mkv: tracker said no") {
		t.Errorf("error notice missing:\n%s", view)
	}
	if !strings.Contains(view, "invalid indexer definition") || !strings.Contains(view, "(+1 more") {
		t.Errorf("warning missing")
	}
	h.press("tab", "?")
	if help := strings.Join(h.m.dialog.(*textDialog).lines, "\n"); !strings.Contains(help, "/x/bad.yaml: unknown key") ||
		!strings.Contains(help, "⚠ second") {
		t.Errorf("help lacks the warnings:\n%s", help)
	}
	h.press("esc")
	// After the notice expires the last error stays visible.
	h.m.notice.until = testNow.Add(-1)
	if !strings.Contains(h.view(), "last error: Sintel.2010.1080p.mkv: tracker said no") {
		t.Error("last error not kept")
	}

	h.update(EngineEventMsg{Event: torrent.EngineEvent{Kind: torrent.EventCompleted, ID: h.engine.items[0].ID}})
	if !strings.Contains(h.view(), "Finished: Sintel.2010.1080p.mkv") {
		t.Error("completion notice missing")
	}

	h.engine.network = torrent.NetworkStatus{Interface: "wg0", Up: false, Reason: "interface wg0 not found"}
	h.update(EngineEventMsg{Event: torrent.EngineEvent{Kind: torrent.EventNetworkDown, Err: errors.New("interface wg0 not found")}})
	if !strings.Contains(h.view(), "network down: interface wg0 not found") {
		t.Error("network down missing")
	}
	h.engine.network = torrent.NetworkStatus{Interface: "wg0", Up: true, Degraded: true, Reason: "addresses only"}
	h.update(tickMsg{})
	if !strings.Contains(h.view(), "bound to wg0 (degraded: addresses only)") {
		t.Error("degraded binding missing")
	}
	h.engine.network = torrent.NetworkStatus{Interface: "wg0", Up: true}
	h.update(EngineEventMsg{Event: torrent.EngineEvent{Kind: torrent.EventNetworkUp}})
	if !strings.Contains(h.view(), "bound to wg0") || strings.Contains(h.view(), "degraded") {
		t.Error("bound state missing")
	}
}

func TestDownloadRowShowsStatus(t *testing.T) {
	h := newHarness(t, 120, 40, nil)
	h.engine.items = sampleDownloads()
	h.subs.statuses[h.engine.items[1].ID] = map[string]subtitles.Status{
		"en": subtitles.StatusExact, "pl": subtitles.StatusApproximate, "de": subtitles.StatusEmbedded,
	}
	h.m.refresh()
	view := h.view()
	for _, want := range []string{
		"Sintel (2010) 1080p", "████████░░  82%", "1.1G", "↓4.2M", "↑310K", "S:12(410) L:3(38)",
		"ETA 0:48", "downloading", "subs en ✓ pl ≈ de ▣", "S:0(?) L:4(?)", "seeding",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("downloads lack %q:\n%s", want, view)
		}
	}
	// A stalled download shows ∞; a finished one no ETA.
	h.engine.items[0].ETA = -1
	h.m.refresh()
	if !strings.Contains(h.view(), "ETA ∞") {
		t.Error("stalled ETA")
	}
}

func TestTooSmallAndResize(t *testing.T) {
	for _, sz := range [][2]int{{59, 30}, {100, 11}} {
		h := newHarness(t, sz[0], sz[1], nil)
		if v := h.view(); !strings.Contains(stripANSI(v), "enlarge") {
			t.Errorf("%dx%d: no size notice:\n%s", sz[0], sz[1], v)
		}
		if h.m.View().Cursor != nil {
			t.Errorf("%dx%d: cursor shown on the notice", sz[0], sz[1])
		}
	}
	h := newHarness(t, 59, 30, nil)
	h.update(tea.WindowSizeMsg{Width: 90, Height: 30})
	assertSize(t, h.view(), 90, 30)
	h.update(tea.WindowSizeMsg{Width: 140, Height: 50})
	assertSize(t, h.view(), 140, 50)
}

func assertSize(t *testing.T, view string, w, hgt int) {
	t.Helper()
	lines := strings.Split(view, "\n")
	if len(lines) != hgt {
		t.Errorf("view has %d lines, want %d", len(lines), hgt)
	}
	for i, l := range lines {
		if width(l) != w {
			t.Errorf("line %d is %d cells wide, want %d: %q", i, width(l), w, l)
		}
	}
}
