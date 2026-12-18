package core

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/torrent"
)

const (
	hashA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hashB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	hashC = "cccccccccccccccccccccccccccccccccccccccc"
)

// fakeSearcher answers every search with the events of answer.
type fakeSearcher struct {
	mu       sync.Mutex
	answer   func(q string) []indexer.Event
	queries  []string
	resolved indexer.Result
	resolveE error
}

func (f *fakeSearcher) Search(_ context.Context, q indexer.Query) <-chan indexer.Event {
	f.mu.Lock()
	f.queries = append(f.queries, q.Text)
	answer := f.answer
	f.mu.Unlock()
	var evs []indexer.Event
	if answer != nil {
		evs = answer(q.Text)
	}
	ch := make(chan indexer.Event, len(evs))
	for _, ev := range evs {
		ch <- ev
	}
	close(ch)
	return ch
}

func (f *fakeSearcher) Resolve(_ context.Context, r indexer.Result) (indexer.Result, error) {
	if f.resolveE != nil {
		return r, f.resolveE
	}
	out := f.resolved
	out.IndexerID = r.IndexerID
	return out, nil
}

type fakeEngine struct {
	mu      sync.Mutex
	items   []torrent.Status
	files   map[torrent.ID][]torrent.File
	added   []torrent.AddRequest
	removed []string
	addErr  error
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
		id = hashC
	}
	if !slices.ContainsFunc(f.items, func(s torrent.Status) bool { return s.ID == id }) {
		f.items = append(f.items, torrent.Status{ID: id, Name: req.Name, State: torrent.StateMetadata, Release: req.Release})
	}
	return id, nil
}

func (f *fakeEngine) get(id torrent.ID) (*torrent.Status, error) {
	i := slices.IndexFunc(f.items, func(s torrent.Status) bool { return s.ID == id })
	if i < 0 {
		return nil, torrent.ErrNotFound
	}
	return &f.items[i], nil
}

func (f *fakeEngine) Pause(id torrent.ID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, err := f.get(id)
	if err == nil {
		s.State = torrent.StatePaused
	}
	return err
}

func (f *fakeEngine) Resume(id torrent.ID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, err := f.get(id)
	if err == nil {
		s.State = torrent.StateQueued
	}
	return err
}

func (f *fakeEngine) Remove(id torrent.ID, deleteData bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.get(id); err != nil {
		return err
	}
	f.items = slices.DeleteFunc(f.items, func(s torrent.Status) bool { return s.ID == id })
	what := "remove " + string(id)
	if deleteData {
		what += " with data"
	}
	f.removed = append(f.removed, what)
	return nil
}

func (f *fakeEngine) Files(id torrent.ID) ([]torrent.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	files, ok := f.files[id]
	if !ok {
		return nil, torrent.ErrNoMetadata
	}
	return files, nil
}

func (f *fakeEngine) SetFileSelection(torrent.ID, []int) error { return nil }

func (f *fakeEngine) Move(id torrent.ID, req torrent.MoveRequest) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	from := slices.IndexFunc(f.items, func(s torrent.Status) bool { return s.ID == id })
	if from < 0 {
		return 0, torrent.ErrNotFound
	}
	to := req.Target(from, len(f.items))
	torrent.Reorder(f.items, from, to)
	return to + 1, nil
}

func (f *fakeEngine) Snapshot() []torrent.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.items)
}

func (f *fakeEngine) NetworkStatus() torrent.NetworkStatus { return torrent.NetworkStatus{Up: true} }
func (*fakeEngine) Totals() torrent.Totals                 { return torrent.Totals{} }

type fakeSubs struct {
	mu      sync.Mutex
	jobs    []subtitles.Job
	forgot  []torrent.ID
	pending map[torrent.ID]map[string]subtitles.Status
}

func (f *fakeSubs) Fetch(job subtitles.Job) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jobs = append(f.jobs, job)
}

func (f *fakeSubs) Statuses(id torrent.ID) map[string]subtitles.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pending[id]
}

func (f *fakeSubs) Candidates(context.Context, torrent.ID, string) ([]subtitles.Candidate, error) {
	return nil, nil
}
func (f *fakeSubs) Replace(context.Context, torrent.ID, subtitles.Candidate) error { return nil }

func (f *fakeSubs) Forget(id torrent.ID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forgot = append(f.forgot, id)
}

type fixture struct {
	svc      *Service
	searcher *fakeSearcher
	engine   *fakeEngine
	subs     *fakeSubs
	changes  []Change
	now      time.Time
	mu       sync.Mutex
}

func newFixture(t *testing.T, mod func(*Options)) *fixture {
	t.Helper()
	f := &fixture{
		searcher: &fakeSearcher{},
		engine:   &fakeEngine{files: map[torrent.ID][]torrent.File{}},
		subs:     &fakeSubs{},
		now:      time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC),
	}
	opts := Options{
		Searcher:    f.searcher,
		Interpreter: release.New(config.Default().Quality),
		Engine:      f.engine,
		Subtitles:   f.subs,
		Indexers: []IndexerInfo{
			{ID: "apibay", Name: "The Pirate Bay", Enabled: true},
			{ID: "yts", Name: "YTS", Enabled: true},
			{ID: "rutor", Name: "RuTor"},
		},
		Languages: func() []string { return []string{"en", "pl"} },
		OnChange: func(c Change) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.changes = append(f.changes, c)
		},
		Now: func() time.Time {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.now
		},
	}
	if mod != nil {
		mod(&opts)
	}
	f.svc = New(opts)
	return f
}

func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

func (f *fixture) changeKinds() []ChangeKind {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ChangeKind
	for _, c := range f.changes {
		out = append(out, c.Kind)
	}
	return out
}

func result(title, hash string, seeders int) indexer.Result {
	return indexer.Result{
		IndexerID: "apibay", Title: title, InfoHash: hash, Size: 1_500_000_000, Seeders: seeders, Leechers: 1,
		Magnet: indexer.MagnetFromInfoHash(hash, title) + "&tr=udp%3A%2F%2Ftracker",
	}
}

// sintelAnswer is a search where apibay finds two releases of Sintel, yts
// fails and the title lookup gives one other title.
func sintelAnswer(string) []indexer.Event {
	return []indexer.Event{
		{Titles: &indexer.TitleLookup{Alternatives: []indexer.AltTitle{{Title: "Sintel\x1b[31m"}}}},
		{IndexerID: "apibay", Results: []indexer.Result{
			result("Sintel.2010.1080p.BluRay.x264-GRP", hashA, 80),
			result("Sintel.2010.720p.WEB-DL.x264-GRP", hashB, 20),
		}, Done: true},
		{IndexerID: "yts", Done: true, Err: indexer.ErrTimeout},
	}
}

func TestPickSource(t *testing.T) {
	plain := indexer.MagnetFromInfoHash(hashA, "x")
	tests := []struct {
		name       string
		sources    []indexer.Result
		wantMagnet string
		wantURL    string
		ok         bool
	}{
		{"magnet with trackers first", []indexer.Result{
			{Magnet: plain, TorrentURL: "https://a/x.torrent"},
			{Magnet: plain + "&tr=udp%3A%2F%2Ft"},
		}, plain + "&tr=udp%3A%2F%2Ft", "", true},
		{"torrent URL over a bare magnet", []indexer.Result{
			{Magnet: plain}, {TorrentURL: "https://a/x.torrent"},
		}, "", "https://a/x.torrent", true},
		{"bare magnet", []indexer.Result{{Magnet: plain}}, plain, "", true},
		{"info-hash only", []indexer.Result{{InfoHash: hashA, Title: "x"}}, plain, "", true},
		{"nothing", []indexer.Result{{DetailsURL: "https://a/d"}}, "", "", false},
	}
	for _, tt := range tests {
		var req torrent.AddRequest
		ok := PickSource(&req, tt.sources)
		if ok != tt.ok || req.Magnet != tt.wantMagnet || req.TorrentURL != tt.wantURL {
			t.Errorf("%s: got %v %q %q", tt.name, ok, req.Magnet, req.TorrentURL)
		}
	}
}

func TestNewAddRequest(t *testing.T) {
	g := release.Group{Kind: release.KindSeasonPack, Title: "Show", Season: 2}
	r := release.Release{
		InfoHash: hashA, Title: "Show.S02.1080p.WEB-DL-GRP", Seeders: 9, Leechers: 3,
		ReleaseGroup: "GRP", Source: "web-dl", Resolution: "1080p",
		Sources: []indexer.Result{{}, {IMDbID: "tt0000001"}},
	}
	req := NewAddRequest("show s02e05", g, r)
	want := torrent.ReleaseInfo{Kind: release.KindSeasonPack, Title: "Show", Season: 2, ReleaseGroup: "GRP", Source: "web-dl", Resolution: "1080p", IMDbID: "tt0000001"}
	if req.Release != want || req.WantSeason != 2 || req.WantEpisode != 5 || req.SwarmSeeders != 9 || req.SwarmLeechers != 3 || req.InfoHash != hashA {
		t.Errorf("request = %+v", req)
	}
	other := NewAddRequest("x", release.Group{Kind: release.KindOther, Title: release.OtherTitle}, r)
	if other.Release.Title != "" {
		t.Errorf("other group gave title %q", other.Release.Title)
	}
}

func TestAddReleaseResolvesDetailsPages(t *testing.T) {
	f := newFixture(t, nil)
	f.searcher.resolved = indexer.Result{TorrentURL: "https://example.org/x.torrent"}
	r := release.Release{Title: "Sintel", Sources: []indexer.Result{{IndexerID: "kat", DetailsURL: "https://example.org/d"}}}
	if _, err := AddRelease(t.Context(), f.searcher, f.engine, nil, "sintel", release.Group{}, r); err != nil {
		t.Fatal(err)
	}
	if f.engine.added[0].TorrentURL != "https://example.org/x.torrent" || f.engine.added[0].CallerURL {
		t.Errorf("added %+v", f.engine.added[0])
	}
	f.searcher.resolveE = errors.New("detail page gone")
	if _, err := AddRelease(t.Context(), f.searcher, f.engine, nil, "sintel", release.Group{}, r); err == nil || !strings.Contains(err.Error(), "detail page gone") {
		t.Errorf("err = %v", err)
	}
	if _, err := AddRelease(t.Context(), f.searcher, f.engine, nil, "sintel", release.Group{}, release.Release{}); err == nil {
		t.Error("a release without any link was added")
	}
}

func TestSearchRecordsResultsAndOutcomes(t *testing.T) {
	f := newFixture(t, nil)
	f.searcher.answer = sintelAnswer
	sr, err := f.svc.SearchAll(t.Context(), "  sintel 2010 ", "")
	if err != nil {
		t.Fatal(err)
	}
	if sr.Query != "sintel 2010" || len(sr.Groups) != 1 || sr.Groups[0].Title != "Sintel" {
		t.Fatalf("result = %+v", sr)
	}
	if !slices.Equal(sr.OtherTitles, []string{"Sintel[31m"}) && !slices.Equal(sr.OtherTitles, []string{"Sintel"}) {
		t.Errorf("other titles not sanitised: %q", sr.OtherTitles)
	}
	want := []IndexerOutcome{
		{ID: "apibay", Outcome: OutcomeOK, Results: 2},
		{ID: "yts", Outcome: OutcomeFailed, Reason: "timeout"},
	}
	if !slices.Equal(sr.Indexers, want) {
		t.Errorf("indexers = %+v", sr.Indexers)
	}
	q, outcomes, ok := f.svc.LastSearch()
	if !ok || q != "sintel 2010" || !slices.Equal(outcomes, want) {
		t.Errorf("last search = %q %+v %v", q, outcomes, ok)
	}

	if _, err := f.svc.SearchAll(t.Context(), " ", ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty query: %v", err)
	}
}

func TestSilentIndexerHasNoAnswer(t *testing.T) {
	f := newFixture(t, nil)
	f.searcher.answer = func(string) []indexer.Event {
		return []indexer.Event{{IndexerID: "apibay", Done: true, Note: "skipped: no IMDb id"}}
	}
	sr, err := f.svc.SearchAll(t.Context(), "x", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []IndexerOutcome{
		{ID: "apibay", Outcome: OutcomeSkipped, Reason: "skipped: no IMDb id"},
		{ID: "yts", Outcome: OutcomeFailed, Reason: NoAnswer},
	}
	if !slices.Equal(sr.Indexers, want) {
		t.Errorf("indexers = %+v", sr.Indexers)
	}
}

func TestAddByIDUsesRecentResults(t *testing.T) {
	f := newFixture(t, nil)
	f.searcher.answer = sintelAnswer
	if _, err := f.svc.SearchAll(t.Context(), "sintel 2010", ""); err != nil {
		t.Fatal(err)
	}
	id, err := f.svc.AddByID(t.Context(), strings.ToUpper(hashB))
	if err != nil || id != hashB {
		t.Fatalf("AddByID = %q, %v", id, err)
	}
	req := f.engine.added[0]
	if req.Release.Title != "Sintel" || req.Release.Year != 2010 || req.Name != "Sintel.2010.720p.WEB-DL.x264-GRP" {
		t.Errorf("request = %+v", req)
	}
	var present *AlreadyPresentError
	if _, err := f.svc.AddByID(t.Context(), hashB); !errors.As(err, &present) || present.ID != hashB {
		t.Errorf("second add: %v", err)
	}
	if _, err := f.svc.AddByID(t.Context(), hashC); !errors.Is(err, ErrUnknownResult) {
		t.Errorf("unknown id: %v", err)
	}
	for _, bad := range []string{"", "abc", strings.Repeat("g", 40), hashA + "0", "../../../../etc/passwd/aaaaaaaaaaaaaaaaaa"} {
		if _, err := f.svc.AddByID(t.Context(), bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("AddByID(%q) = %v", bad, err)
		}
	}
	if got := f.changeKinds(); !slices.Equal(got, []ChangeKind{ChangeAdded}) {
		t.Errorf("changes = %v", got)
	}

	f.advance(DefaultResultTTL + time.Second)
	if _, err := f.svc.AddByID(t.Context(), hashA); !errors.Is(err, ErrUnknownResult) {
		t.Errorf("expired result: %v", err)
	}
}

func TestResultMemoryIsCapped(t *testing.T) {
	f := newFixture(t, func(o *Options) { o.MaxResults = 3 })
	f.searcher.answer = func(q string) []indexer.Event {
		var rs []indexer.Result
		for i := range 2 {
			h := strings.Repeat(string(rune('a'+len(q)+i)), 40)
			rs = append(rs, result("Sintel.2010.1080p."+q+string(rune('0'+i)), h, 10))
		}
		return []indexer.Event{{IndexerID: "apibay", Results: rs, Done: true}}
	}
	for _, q := range []string{"s", "si"} {
		if _, err := f.svc.SearchAll(t.Context(), q, ""); err != nil {
			t.Fatal(err)
		}
	}
	f.svc.mu.Lock()
	n, searches := f.svc.storedResults(), len(f.svc.searches)
	f.svc.mu.Unlock()
	if n > 3 || searches != 1 {
		t.Errorf("%d results in %d searches remembered, want at most 3 in 1", n, searches)
	}
}

func TestStreamedSearchIsRecorded(t *testing.T) {
	f := newFixture(t, nil)
	f.searcher.answer = sintelAnswer
	var got int
	for ev := range f.svc.Search(t.Context(), indexer.Query{Text: "sintel"}) {
		got += len(ev.Results)
	}
	if got != 2 {
		t.Errorf("%d results streamed", got)
	}
	if _, err := f.svc.AddByID(t.Context(), hashA); err != nil {
		t.Errorf("result of a streamed search: %v", err)
	}
}

func TestAbandonedSearchDoesNotBlock(t *testing.T) {
	f := newFixture(t, nil)
	f.searcher.answer = sintelAnswer
	ctx, cancel := context.WithCancel(t.Context())
	events := f.svc.Search(ctx, indexer.Query{Text: "sintel"})
	cancel()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-events:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("events not closed after cancel")
		}
	}
}

func TestAddLink(t *testing.T) {
	f := newFixture(t, nil)
	magnet := indexer.MagnetFromInfoHash(hashA, "Sintel.2010.1080p.BluRay\x07")
	id, err := f.svc.AddLink(t.Context(), magnet, "")
	if err != nil || id != hashA {
		t.Fatalf("AddLink = %q, %v", id, err)
	}
	req := f.engine.added[0]
	if req.Name != "Sintel.2010.1080p.BluRay" || req.Release.Title != "Sintel" || req.Release.Year != 2010 {
		t.Errorf("request = %+v", req)
	}
	var present *AlreadyPresentError
	if _, err := f.svc.AddLink(t.Context(), magnet, ""); !errors.As(err, &present) {
		t.Errorf("duplicate magnet: %v", err)
	}
	if len(f.engine.added) != 1 {
		t.Error("duplicate magnet reached the engine")
	}

	if _, err := f.svc.AddLink(t.Context(), "", "https://example.org/x.torrent"); err != nil {
		t.Fatal(err)
	}
	if f.engine.added[1].TorrentURL != "https://example.org/x.torrent" || !f.engine.added[1].CallerURL {
		t.Errorf("request = %+v", f.engine.added[1])
	}
	if _, err := f.svc.AddLink(t.Context(), "", "https://example.org/x.torrent"); !errors.As(err, &present) || present.ID != hashC {
		t.Errorf("torrent URL already listed: %v", err)
	}

	for _, tt := range []struct{ magnet, url string }{
		{"", ""},
		{magnet, "https://example.org/x.torrent"},
		{"magnet:?dn=no-hash", ""},
		{"http://example.org/?xt=urn:btih:" + hashA, ""},
		{magnet + "&dn=" + strings.Repeat("x", MaxMagnetLength), ""},
		{"", "file:///etc/passwd"},
		{"", "ftp://example.org/x.torrent"},
		{"", "https:///x.torrent"},
		{"", "https://example.org/" + strings.Repeat("x", MaxTorrentURLLength)},
	} {
		if _, err := f.svc.AddLink(t.Context(), tt.magnet, tt.url); !errors.Is(err, ErrInvalid) {
			t.Errorf("AddLink(%.40q, %.40q) = %v", tt.magnet, tt.url, err)
		}
	}
}

func TestControlAndRemove(t *testing.T) {
	f := newFixture(t, nil)
	f.engine.items = []torrent.Status{{ID: hashA, Name: "Sintel", State: torrent.StateDownloading}}
	if err := f.svc.Pause(hashA); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Resume(hashA); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Pause(hashB); !errors.Is(err, torrent.ErrNotFound) {
		t.Errorf("pause unknown: %v", err)
	}
	if err := f.svc.Remove(hashA, true); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.engine.removed, []string{"remove " + hashA + " with data"}) || !slices.Equal(f.subs.forgot, []torrent.ID{hashA}) {
		t.Errorf("removed %q, forgot %q", f.engine.removed, f.subs.forgot)
	}
	if got := f.changeKinds(); !slices.Equal(got, []ChangeKind{ChangePaused, ChangeResumed, ChangeRemoved}) {
		t.Errorf("changes = %v", got)
	}
	if f.changes[2].Name != "Sintel" {
		t.Errorf("removal change = %+v", f.changes[2])
	}
}

func TestFetchSubtitles(t *testing.T) {
	f := newFixture(t, nil)
	files := []torrent.File{{Index: 0, Path: "Sintel.mkv", Length: 10, Selected: true}}
	f.engine.items = []torrent.Status{
		{ID: hashA, State: torrent.StateSeeding, Path: "/dl/Sintel", Size: 10, Completed: 10},
		{ID: hashB, State: torrent.StateDownloading, Size: 10, Completed: 5},
		{ID: hashC, State: torrent.StatePaused, Path: "/dl/c", Size: 10, Completed: 10},
	}
	f.engine.files[hashA] = files
	f.engine.files[hashC] = files

	langs, err := f.svc.FetchSubtitles(hashA, nil)
	if err != nil || !slices.Equal(langs, []string{"en", "pl"}) {
		t.Fatalf("FetchSubtitles = %q, %v", langs, err)
	}
	if job := f.subs.jobs[0]; job.Root != "/dl/Sintel" || len(job.Languages) != 2 || len(job.Files) != 1 {
		t.Errorf("job = %+v", job)
	}
	if langs, err := f.svc.FetchSubtitles(hashC, []string{" PL "}); err != nil || !slices.Equal(langs, []string{"pl"}) {
		t.Errorf("paused but complete: %q, %v", langs, err)
	}
	if _, err := f.svc.FetchSubtitles(hashB, nil); !errors.Is(err, ErrNotComplete) {
		t.Errorf("incomplete: %v", err)
	}
	if _, err := f.svc.FetchSubtitles("dddddddddddddddddddddddddddddddddddddddd", nil); !errors.Is(err, torrent.ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
	for _, bad := range [][]string{{"english"}, {"pl", "pl"}, {""}} {
		if _, err := f.svc.FetchSubtitles(hashA, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("languages %q: %v", bad, err)
		}
	}

	f.engine.items = append(f.engine.items, torrent.Status{ID: "dddddddddddddddddddddddddddddddddddddddd", State: torrent.StateSeeding, Path: "/dl/album", Size: 10, Completed: 10})
	f.engine.files["dddddddddddddddddddddddddddddddddddddddd"] = []torrent.File{
		{Index: 0, Path: "01 - Discipline.flac", Length: 8, Selected: true},
		{Index: 1, Path: "cover.jpg", Length: 2, Selected: true},
	}
	jobs := len(f.subs.jobs)
	if _, err := f.svc.FetchSubtitles("dddddddddddddddddddddddddddddddddddddddd", nil); !errors.Is(err, ErrNoVideo) {
		t.Errorf("audio only: %v", err)
	}
	if len(f.subs.jobs) != jobs {
		t.Error("an audio-only download got a subtitle job")
	}
	f.engine.items = f.engine.items[:3]

	none := newFixture(t, func(o *Options) { o.Languages = nil })
	none.engine.items = f.engine.items
	none.engine.files = f.engine.files
	if _, err := none.svc.FetchSubtitles(hashA, nil); !errors.Is(err, ErrNoLanguages) {
		t.Errorf("no languages: %v", err)
	}
}

func TestEngineEventFetchesOnCompletion(t *testing.T) {
	f := newFixture(t, nil)
	f.engine.items = []torrent.Status{{ID: hashA, Path: "/dl/a", Release: torrent.ReleaseInfo{Kind: release.KindEpisode, Title: "Show", Season: 1, Episode: 1}}, {ID: hashB}}
	f.engine.files[hashA] = []torrent.File{{Path: "a.mkv"}}
	f.svc.EngineEvent(torrent.EngineEvent{Kind: torrent.EventMetadataReady, ID: hashA})
	f.svc.EngineEvent(torrent.EngineEvent{Kind: torrent.EventCompleted, ID: hashA})
	f.svc.EngineEvent(torrent.EngineEvent{Kind: torrent.EventCompleted, ID: hashB})
	if len(f.subs.jobs) != 1 {
		t.Fatalf("jobs = %+v", f.subs.jobs)
	}
	want := subtitles.Job{ID: hashA, Root: "/dl/a", Files: f.engine.files[hashA], Release: f.engine.items[0].Release}
	if !reflect.DeepEqual(f.subs.jobs[0], want) {
		t.Errorf("job = %+v\nwant %+v", f.subs.jobs[0], want)
	}
}

func TestGrab(t *testing.T) {
	f := newFixture(t, nil)
	f.searcher.answer = sintelAnswer

	dry, err := f.svc.Grab(t.Context(), "sintel 2010", "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if dry.Decision != GrabWouldDownload || dry.ID != hashA || dry.Chosen == nil || dry.Chosen.Group.Year != 2010 || len(f.engine.added) != 0 {
		t.Fatalf("dry run = %+v", dry)
	}
	if len(dry.Candidates) != 1 || dry.Candidates[0].Release == nil || dry.Candidates[0].Release.InfoHash != hashA {
		t.Errorf("candidates = %+v", dry.Candidates)
	}

	got, err := f.svc.Grab(t.Context(), "sintel 2010", "", release.GrabStrict, false)
	if err != nil || got.Decision != GrabDownloaded || got.ID != hashA || len(f.engine.added) != 1 {
		t.Fatalf("grab = %+v, %v", got, err)
	}
	again, err := f.svc.Grab(t.Context(), "sintel 2010", "", release.GrabStrict, false)
	if err != nil || again.Decision != GrabAlreadyPresent || again.ID != hashA || len(f.engine.added) != 1 {
		t.Errorf("second grab = %+v, %v", again, err)
	}

	amb, err := f.svc.Grab(t.Context(), "sintel 2012", "", release.GrabStrict, false)
	if err != nil || amb.Decision != GrabAmbiguous || amb.ID != "" || !strings.Contains(amb.Reason, "year 2012") {
		t.Errorf("ambiguous = %+v, %v", amb, err)
	}

	f.searcher.answer = func(string) []indexer.Event { return nil }
	none, err := f.svc.Grab(t.Context(), "nothing", "", release.GrabBest, false)
	if err != nil || none.Decision != GrabNoMatch || none.Chosen != nil {
		t.Errorf("no match = %+v, %v", none, err)
	}
	if _, err := f.svc.Grab(t.Context(), "sintel", "", "loose", false); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad mode: %v", err)
	}
}

func TestGrabAddFailure(t *testing.T) {
	f := newFixture(t, nil)
	f.searcher.answer = sintelAnswer
	f.engine.addErr = torrent.ErrClosed
	if _, err := f.svc.Grab(t.Context(), "sintel 2010", "", release.GrabStrict, false); !errors.Is(err, torrent.ErrClosed) {
		t.Errorf("err = %v", err)
	}
}

func TestConcurrentUse(t *testing.T) {
	f := newFixture(t, nil)
	f.searcher.answer = sintelAnswer
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			switch i % 4 {
			case 0:
				_, _ = f.svc.SearchAll(t.Context(), "sintel 2010", "")
			case 1:
				for range f.svc.Search(t.Context(), indexer.Query{Text: "sintel"}) {
				}
			case 2:
				_, _ = f.svc.AddByID(t.Context(), hashA)
				_ = f.svc.Pause(hashA)
			default:
				_, _, _ = f.svc.LastSearch()
				_ = f.svc.Snapshot()
				_, _ = f.svc.Grab(t.Context(), "sintel 2010", "", release.GrabStrict, true)
			}
		})
	}
	wg.Wait()
}

func TestStrictGrabPassesOverAnUnderSeededRecommendedRelease(t *testing.T) {
	f := newFixture(t, nil)
	f.searcher.answer = func(string) []indexer.Event {
		return []indexer.Event{{IndexerID: "apibay", Results: []indexer.Result{
			result("Sintel.2010.1080p.BluRay.x265-GRP", hashA, 1),
			result("Sintel.2010.720p.WEB-DL.x264-GRP", hashB, 57),
		}, Done: true}}
	}
	got, err := f.svc.Grab(t.Context(), "sintel 2010", "", release.GrabStrict, true)
	if err != nil {
		t.Fatal(err)
	}
	if got.Decision != GrabWouldDownload || got.ID != hashB || got.Chosen.Recommended ||
		!strings.Contains(got.Reason, "the recommended release has 1 seeder, so the next best with enough seeders was chosen") {
		t.Fatalf("grab = %+v", got)
	}
	if c := got.Candidates[0]; c.Release == nil || c.Release.InfoHash != hashB || c.Recommended {
		t.Errorf("candidate = %+v", c)
	}
	best, err := f.svc.Grab(t.Context(), "sintel 2010", "", release.GrabBest, true)
	if err != nil || best.ID != hashA || !best.Chosen.Recommended {
		t.Errorf("best mode = %+v, %v", best, err)
	}
}

func TestMove(t *testing.T) {
	f := newFixture(t, nil)
	f.engine.items = []torrent.Status{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	if pos, err := f.svc.Move("c", torrent.MoveRequest{To: torrent.MoveTop}); err != nil || pos != 1 {
		t.Fatalf("move = %d, %v", pos, err)
	}
	if got := f.svc.Snapshot(); got[0].ID != "c" || got[1].ID != "a" {
		t.Errorf("order = %v", got)
	}
	for _, bad := range []torrent.MoveRequest{{}, {To: "left"}, {Position: -1}, {To: torrent.MoveUp, Position: 2}} {
		if _, err := f.svc.Move("a", bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v, want ErrInvalid", bad, err)
		}
	}
	if _, err := f.svc.Move("z", torrent.MoveRequest{To: torrent.MoveUp}); !errors.Is(err, torrent.ErrNotFound) {
		t.Errorf("unknown id: %v", err)
	}
	if len(f.changes) != 0 {
		t.Errorf("a move reported changes %v; the engine's EventMoved reports it", f.changes)
	}
}

// kindAnswer is a search that finds a film and an album of the same
// title.
func kindAnswer(string) []indexer.Event {
	film := result("The.Slip.2008.1080p.BluRay.x264-GRP", hashA, 80)
	film.Category = indexer.CategoryMovies
	album := result("Nine Inch Nails - The Slip (2008) MP3 320", hashB, 40)
	album.Category = indexer.CategoryMusic
	return []indexer.Event{{IndexerID: "apibay", Results: []indexer.Result{film, album}, Done: true}}
}

func TestSearchKind(t *testing.T) {
	var kinds []config.SearchKind
	var mu sync.Mutex
	record := func(o *Options) {
		o.Searcher = searcherFunc(func(q indexer.Query) []indexer.Event {
			mu.Lock()
			kinds = append(kinds, q.Kind)
			mu.Unlock()
			return kindAnswer(q.Text)
		})
	}
	f := newFixture(t, record)
	if k := f.svc.DefaultKind(); k != config.SearchAll {
		t.Errorf("default kind = %q", k)
	}
	sr, err := f.svc.SearchAll(t.Context(), "the slip", "")
	if err != nil {
		t.Fatal(err)
	}
	if sr.Kind != config.SearchAll || len(sr.Groups) != 2 {
		t.Errorf("all: kind %q, groups %d", sr.Kind, len(sr.Groups))
	}
	sr, err = f.svc.SearchAll(t.Context(), "the slip", config.SearchMusic)
	if err != nil {
		t.Fatal(err)
	}
	if sr.Kind != config.SearchMusic || len(sr.Groups) != 1 || sr.Groups[0].Kind != release.KindAlbum {
		t.Errorf("music: kind %q, groups %+v", sr.Kind, sr.Groups)
	}
	if _, err := f.svc.SearchAll(t.Context(), "x", "films"); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown kind: %v", err)
	}

	// The album is found again by id under the kind of its search.
	if _, err := f.svc.AddByID(t.Context(), hashB); err != nil {
		t.Fatal(err)
	}
	if req := f.engine.added[0]; req.Release.Kind != release.KindAlbum || req.Release.Title != "Nine Inch Nails - The Slip" {
		t.Errorf("added release = %+v", req.Release)
	}

	amb, err := f.svc.Grab(t.Context(), "the slip", "", release.GrabStrict, true)
	if err != nil || amb.Decision != GrabAmbiguous || !strings.Contains(amb.Reason, "kind") {
		t.Errorf("grab in all = %+v, %v", amb, err)
	}
	music, err := f.svc.Grab(t.Context(), "the slip", config.SearchMusic, release.GrabStrict, true)
	if err != nil || music.Decision != GrabAlreadyPresent || music.Search.Kind != config.SearchMusic {
		t.Errorf("grab in music = %+v, %v", music, err)
	}

	videoDefault := newFixture(t, func(o *Options) { record(o); o.Kind = config.SearchVideo })
	sr, err = videoDefault.svc.SearchAll(t.Context(), "the slip", "")
	if err != nil || sr.Kind != config.SearchVideo || len(sr.Groups) != 1 || sr.Groups[0].Kind != release.KindMovie {
		t.Errorf("default video: %+v, %v", sr, err)
	}
	for range videoDefault.svc.Search(t.Context(), indexer.Query{Text: "x"}) {
	}
	mu.Lock()
	defer mu.Unlock()
	want := []config.SearchKind{config.SearchAll, config.SearchMusic, config.SearchAll, config.SearchMusic, config.SearchVideo, config.SearchVideo}
	if !slices.Equal(kinds, want) {
		t.Errorf("kinds asked = %v, want %v", kinds, want)
	}
}

// searcherFunc is a Searcher answering every query with fixed events.
type searcherFunc func(q indexer.Query) []indexer.Event

func (f searcherFunc) Search(_ context.Context, q indexer.Query) <-chan indexer.Event {
	evs := f(q)
	ch := make(chan indexer.Event, len(evs))
	for _, ev := range evs {
		ch <- ev
	}
	close(ch)
	return ch
}

func (searcherFunc) Resolve(_ context.Context, r indexer.Result) (indexer.Result, error) {
	return r, nil
}

func TestSwitchIndexers(t *testing.T) {
	f := newFixture(t, nil)
	f.searcher.answer = func(string) []indexer.Event {
		return []indexer.Event{{IndexerID: "apibay", Done: true}, {IndexerID: "yts", Done: true}}
	}
	running := f.svc.Search(context.Background(), indexer.Query{Text: "before"})

	applied := false
	f.svc.SwitchIndexers(func() []IndexerInfo {
		applied = true
		return []IndexerInfo{
			{ID: "apibay", Name: "The Pirate Bay", Content: indexer.ContentGeneral, Enabled: true},
			{ID: "yts", Name: "YTS", Content: indexer.ContentGeneral},
			{ID: "rutor", Name: "RuTor", Content: indexer.ContentGeneral, Enabled: true},
		}
	})
	if !applied {
		t.Fatal("apply was not run")
	}
	for range running {
	}
	if _, outcomes, _ := f.svc.LastSearch(); len(outcomes) != 2 || outcomes[0].ID != "apibay" || outcomes[1].ID != "yts" {
		t.Errorf("the running search's indexers changed: %+v", outcomes)
	}
	got := f.svc.Indexers()
	if len(got) != 3 || got[1].Enabled || !got[2].Enabled || got[2].Content != indexer.ContentGeneral {
		t.Errorf("Indexers after the switch = %+v", got)
	}
	f.searcher.answer = func(string) []indexer.Event { return nil }
	for range f.svc.Search(context.Background(), indexer.Query{Text: "after"}) {
	}
	_, outcomes, _ := f.svc.LastSearch()
	ids := make([]string, 0, len(outcomes))
	for _, o := range outcomes {
		ids = append(ids, o.ID)
	}
	if strings.Join(ids, ",") != "apibay,rutor" {
		t.Errorf("the next search waits for %v, want apibay and rutor", ids)
	}
}
