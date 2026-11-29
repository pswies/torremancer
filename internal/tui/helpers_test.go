package tui

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/torrent"
)

var testNow = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

type fakeSearcher struct {
	mu       sync.Mutex
	queries  []string
	kinds    []config.SearchKind
	ch       chan indexer.Event
	ctxs     []context.Context
	resolved indexer.Result
	resolveE error
}

func (f *fakeSearcher) Search(ctx context.Context, q indexer.Query) <-chan indexer.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, q.Text)
	f.kinds = append(f.kinds, q.Kind)
	f.ctxs = append(f.ctxs, ctx)
	f.ch = make(chan indexer.Event, 32)
	return f.ch
}

func (f *fakeSearcher) Resolve(_ context.Context, r indexer.Result) (indexer.Result, error) {
	if f.resolveE != nil {
		return r, f.resolveE
	}
	out := f.resolved
	out.IndexerID = r.IndexerID
	return out, nil
}

// countingInterpreter wraps the rule-based interpreter and counts calls.
type countingInterpreter struct {
	in    release.Interpreter
	calls int
}

func (c *countingInterpreter) Interpret(q string, kind config.SearchKind, alternatives []string, results []indexer.Result) release.Interpretation {
	c.calls++
	return c.in.Interpret(q, kind, alternatives, results)
}

type fakeEngine struct {
	mu      sync.Mutex
	items   []torrent.Status
	network torrent.NetworkStatus
	totals  torrent.Totals
	added   []torrent.AddRequest
	addErr  error
	calls   []string
	// fileReads lists the downloads whose file list was read; reads are
	// not in calls, which records changes.
	fileReads []torrent.ID
	files     []torrent.File
	filesErr  error
	selected  []int
	moveErr   error
}

func (f *fakeEngine) record(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakeEngine) Add(_ context.Context, req torrent.AddRequest) (torrent.ID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.addErr != nil {
		return "", f.addErr
	}
	f.added = append(f.added, req)
	id := torrent.ID(req.InfoHash)
	if id == "" {
		id = "ffffffffffffffffffffffffffffffffffffffff"
	}
	if !slices.ContainsFunc(f.items, func(s torrent.Status) bool { return s.ID == id }) {
		f.items = append(f.items, torrent.Status{
			ID: id, Name: req.Name, State: torrent.StateMetadata, Release: req.Release,
			SwarmSeeders: req.SwarmSeeders, SwarmLeechers: req.SwarmLeechers, ETA: -1,
		})
	}
	return id, nil
}

func (f *fakeEngine) Pause(id torrent.ID) error  { f.record("pause " + string(id)); return nil }
func (f *fakeEngine) Resume(id torrent.ID) error { f.record("resume " + string(id)); return nil }

func (f *fakeEngine) Remove(id torrent.ID, deleteData bool) error {
	if deleteData {
		f.record("remove+data " + string(id))
	} else {
		f.record("remove " + string(id))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items = slices.DeleteFunc(f.items, func(s torrent.Status) bool { return s.ID == id })
	return nil
}

func (f *fakeEngine) Files(id torrent.ID) ([]torrent.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fileReads = append(f.fileReads, id)
	return f.files, f.filesErr
}

func (f *fakeEngine) SetFileSelection(id torrent.ID, idx []int) error {
	f.record("select " + string(id))
	f.selected = idx
	return nil
}

func (f *fakeEngine) Move(id torrent.ID, req torrent.MoveRequest) (int, error) {
	f.record("move " + string(id) + " " + moveText(req))
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.moveErr != nil {
		return 0, f.moveErr
	}
	from := slices.IndexFunc(f.items, func(s torrent.Status) bool { return s.ID == id })
	if from < 0 {
		return 0, torrent.ErrNotFound
	}
	to := req.Target(from, len(f.items))
	torrent.Reorder(f.items, from, to)
	return to + 1, nil
}

func moveText(req torrent.MoveRequest) string {
	if req.To != "" {
		return string(req.To)
	}
	return strconv.Itoa(req.Position)
}

func (f *fakeEngine) Snapshot() []torrent.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.Clone(f.items)
	torrent.SetPositions(out)
	return out
}

func (f *fakeEngine) NetworkStatus() torrent.NetworkStatus { return f.network }
func (f *fakeEngine) Totals() torrent.Totals               { return f.totals }

type fakeSubs struct {
	statuses   map[torrent.ID]map[string]subtitles.Status
	candidates []subtitles.Candidate
	replaced   []subtitles.Candidate
	langsAsked []string
}

func (f *fakeSubs) Statuses(id torrent.ID) map[string]subtitles.Status { return f.statuses[id] }

func (f *fakeSubs) Candidates(_ context.Context, _ torrent.ID, lang string) ([]subtitles.Candidate, error) {
	f.langsAsked = append(f.langsAsked, lang)
	return f.candidates, nil
}

func (f *fakeSubs) Replace(_ context.Context, _ torrent.ID, c subtitles.Candidate) error {
	f.replaced = append(f.replaced, c)
	return nil
}

type harness struct {
	t        *testing.T
	m        *Model
	searcher *fakeSearcher
	engine   *fakeEngine
	subs     *fakeSubs
	interp   *countingInterpreter
	opened   []string
	saved    [][]string
	// savedGeneral lists the search.general_sites values saved.
	savedGeneral []string
}

func newHarness(t *testing.T, w, h int, mod func(*Options)) *harness {
	t.Helper()
	hs := &harness{
		t:        t,
		searcher: &fakeSearcher{},
		engine:   &fakeEngine{},
		subs:     &fakeSubs{statuses: map[torrent.ID]map[string]subtitles.Status{}},
		interp:   &countingInterpreter{in: release.New(config.Default().Quality)},
	}
	opts := Options{
		Searcher:    hs.searcher,
		Interpreter: hs.interp,
		Engine:      hs.engine,
		Subtitles:   hs.subs,
		IndexerIDs:  []string{"apibay", "knaben", "yts", "kickasstorrents", "eztv"},
		Languages:   []string{"en", "pl"},
		ConfigPath:  "/home/user/.config/torremancer/config.toml",
		SaveLanguages: func(l []string) error {
			hs.saved = append(hs.saved, l)
			return nil
		},
		GeneralSites: 14,
		SaveGeneralSites: func(v string) ([]string, error) {
			hs.savedGeneral = append(hs.savedGeneral, v)
			if v == config.GeneralSitesOn {
				return []string{"linuxtracker", "apibay", "yts"}, nil
			}
			return []string{"linuxtracker"}, nil
		},
		OpenPath: func(p string) error { hs.opened = append(hs.opened, p); return nil },
		NoColor:  true,
		Now:      func() time.Time { return testNow },
	}
	if mod != nil {
		mod(&opts)
	}
	hs.m = New(opts)
	hs.update(tea.WindowSizeMsg{Width: w, Height: h})
	return hs
}

func (h *harness) update(msg tea.Msg) tea.Cmd {
	_, cmd := h.m.Update(msg)
	return cmd
}

// press sends key presses and returns the command of the last one.
func (h *harness) press(keys ...string) tea.Cmd {
	var cmd tea.Cmd
	for _, k := range keys {
		cmd = h.update(keyMsg(k))
	}
	return cmd
}

// run executes a command that is known not to wait on a timer and feeds
// its message back into the model.
func (h *harness) run(cmd tea.Cmd) {
	h.t.Helper()
	if cmd == nil {
		h.t.Fatal("expected a command")
	}
	h.update(cmd())
}

func (h *harness) typeText(s string) {
	for _, r := range s {
		h.update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func (h *harness) view() string { return h.m.View().Content }

func keyMsg(k string) tea.KeyPressMsg {
	switch k {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "shift+up":
		return tea.KeyPressMsg{Code: tea.KeyUp, Mod: tea.ModShift}
	case "shift+down":
		return tea.KeyPressMsg{Code: tea.KeyDown, Mod: tea.ModShift}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "pgup":
		return tea.KeyPressMsg{Code: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyPressMsg{Code: tea.KeyPgDown}
	case "home":
		return tea.KeyPressMsg{Code: tea.KeyHome}
	case "end":
		return tea.KeyPressMsg{Code: tea.KeyEnd}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	case "ctrl+t":
		return tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl}
	}
	r := []rune(k)
	if len(r) != 1 {
		panic("unknown key " + k)
	}
	return tea.KeyPressMsg{Code: r[0], Text: k}
}

// event feeds one indexer event of the current search into the model and
// returns nothing: the follow-up commands wait on channels and timers.
func (h *harness) event(ev indexer.Event) {
	h.update(searchEventMsg{gen: h.m.search.gen, ev: ev, ok: true})
}

// flush delivers the pending interpretation tick.
func (h *harness) flush() {
	h.update(interpretMsg{gen: h.m.search.gen})
}

func (h *harness) search(q string) {
	if h.m.focus != focusSearch {
		h.press("/")
	}
	h.typeText(q)
	h.press("enter")
}

// Result fixtures for the query "caminandes llamigos".
var (
	hashWebDL  = "1111111111111111111111111111111111111111"
	hashBluRay = "2222222222222222222222222222222222222222"
	hashTS     = "3333333333333333333333333333333333333333"
	hashOld    = "4444444444444444444444444444444444444444"
)

func res(idx, title, hash string, size int64, s, l int) indexer.Result {
	return indexer.Result{
		IndexerID: idx, Title: title, InfoHash: hash,
		Magnet: indexer.MagnetFromInfoHash(hash, title) + "&tr=udp%3A%2F%2Ftracker.example%3A1337",
		Size:   size, Seeders: s, Leechers: l, Category: indexer.CategoryMovies,
	}
}

func apibayResults() []indexer.Result {
	return []indexer.Result{
		res("apibay", "Caminandes.Llamigos.2016.1080p.WEB-DL.DDP5.1.x265-GRP", hashWebDL, 2_100_000_000, 4120, 310),
		res("apibay", "Caminandes.Llamigos.2016.720p.TS.x264-CAMGRP", hashTS, 1_100_000_000, 640, 41), // gitleaks:allow (a release name, not a key)
	}
}

func knabenResults() []indexer.Result {
	return []indexer.Result{
		res("knaben", "Caminandes.Llamigos.2016.1080p.WEB-DL.DDP5.1.x265-GRP", hashWebDL, 2_100_000_000, 4000, 300),
		res("knaben", "Caminandes.Llamigos.2016.2160p.BluRay.HDR.x265-UHD", hashBluRay, 18_000_000_000, 980, 122),
		res("knaben", "Caminandes.2013.1080p.BluRay.x264-OLD", hashOld, 9_000_000_000, 700, 20),
	}
}

var errTimeout = indexer.ErrTimeout

var errBoom = errors.New("boom")

// streamCaminandes runs a search with three answered indexers, one failure and
// one pending.
func streamCaminandes(h *harness) {
	h.search("caminandes llamigos")
	h.event(indexer.Event{IndexerID: "apibay", Results: apibayResults(), Done: true})
	h.event(indexer.Event{IndexerID: "knaben", Results: knabenResults(), Done: true})
	h.event(indexer.Event{IndexerID: "kickasstorrents", Err: errTimeout, Done: true})
	h.event(indexer.Event{IndexerID: "eztv", Note: indexer.NoteNoIMDbID, Done: true})
	h.flush()
}

func sampleDownloads() []torrent.Status {
	return []torrent.Status{
		{
			ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "Sintel.2010.1080p.mkv", State: torrent.StateDownloading,
			Release: torrent.ReleaseInfo{Kind: release.KindMovie, Title: "Sintel", Year: 2010, Resolution: "1080p"},
			Path:    "/downloads/Sintel.2010.1080p.mkv", Size: 1_100_000_000, Completed: 902_000_000, Progress: 0.82,
			DownloadRate: 4_200_000, UploadRate: 310_000, ETA: 48 * time.Second,
			ConnectedSeeders: 12, ConnectedPeers: 15, ConnectedLeechers: 3, SwarmSeeders: 410, SwarmLeechers: 38,
			Uploaded: 120_000_000, Downloaded: 902_000_000, Ratio: 0.109,
			Seeding: torrent.Seeding{
				RatioGoal: 1, TimeLimit: 48 * time.Hour, Progress: 0.109, EndsBy: torrent.SeedByRatio,
				BytesLeft: 980_000_000, TimeLeft: 48 * time.Hour,
			},
		},
		{
			ID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Name: "Big.Buck.Bunny.2008.720p", State: torrent.StateSeeding,
			Release: torrent.ReleaseInfo{Kind: release.KindMovie, Title: "Big Buck Bunny", Year: 2008, Resolution: "720p"},
			Path:    "/downloads/Big.Buck.Bunny.2008.720p", Size: 400_000_000, Completed: 400_000_000, Progress: 1,
			UploadRate: 120_000, ETA: 0, ConnectedSeeders: 0, ConnectedPeers: 4, ConnectedLeechers: 4, SwarmSeeders: -1, SwarmLeechers: -1,
			Uploaded: 284_000_000, Downloaded: 400_000_000, Ratio: 0.71, Complete: true, SeedingTime: 90 * time.Minute,
			Seeding: torrent.Seeding{
				RatioGoal: 1, TimeLimit: 48 * time.Hour, Progress: 0.71, EndsBy: torrent.SeedByRatio,
				BytesLeft: 116_000_000, TimeLeft: 46*time.Hour + 30*time.Minute,
			},
		},
	}
}
