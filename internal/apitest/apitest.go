// Package apitest builds an API server over a fake engine, searcher and
// subtitle service, for tests of the API's clients.
package apitest

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/api"
	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/core"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/report"
	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/torrent"
)

// Info-hashes the fake searcher answers with.
const (
	// HashSintel is the 1080p release of Sintel (2010), the recommended one.
	HashSintel = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	// HashNight is Night of the Living Dead (1968), the one result for "noc
	// żywych trupów".
	HashNight = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	// HashSintel720 is the 720p release of Sintel (2010).
	HashSintel720 = "dddddddddddddddddddddddddddddddddddddddd"
	// HashSintel2012 is a release of another title named Sintel.
	HashSintel2012 = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	// HashAlbum is the MP3 320 release of the album Nine Inch Nails - The
	// Slip (2008), one of the results for "the slip".
	HashAlbum = "1111111111111111111111111111111111111111"
	// HashAlbumFLAC is the FLAC release of that album.
	HashAlbumFLAC = "2222222222222222222222222222222222222222"
	// HashFilm is The Slip (2008), a film of the album's title.
	HashFilm = "3333333333333333333333333333333333333333"
	// HashDiscography is the Nine Inch Nails discography, a collection.
	HashDiscography = "4444444444444444444444444444444444444444"
)

// Searcher answers every query from fixed results.
type Searcher struct{}

// Search implements core.Searcher.
func (Searcher) Search(_ context.Context, q indexer.Query) <-chan indexer.Event {
	evs := answer(q.Text)
	ch := make(chan indexer.Event, len(evs))
	for _, ev := range evs {
		ch <- ev
	}
	close(ch)
	return ch
}

// Resolve implements core.Searcher.
func (Searcher) Resolve(_ context.Context, r indexer.Result) (indexer.Result, error) { return r, nil }

// Result is an indexer result with a magnet link that lists a tracker.
func Result(title, hash string, seeders int) indexer.Result {
	return indexer.Result{
		IndexerID: "apibay", Title: title, InfoHash: hash, Size: 1_500_000_000, Seeders: seeders, Leechers: 2,
		Magnet: indexer.MagnetFromInfoHash(hash, title) + "&tr=udp%3A%2F%2Ftracker",
	}
}

// filed returns r filed under category c, with size when it is not 0.
func filed(r indexer.Result, c indexer.Category, size int64) indexer.Result {
	r.Category = c
	if size > 0 {
		r.Size = size
	}
	return r
}

func answer(q string) []indexer.Event {
	switch {
	case strings.Contains(q, "trupów"):
		return []indexer.Event{
			{Titles: &indexer.TitleLookup{Alternatives: []indexer.AltTitle{{Title: "Night of the Living Dead", Year: 1968}}}},
			{IndexerID: "apibay", Results: []indexer.Result{Result("Night.of.the.Living.Dead.1968.1080p.WEB-DL.x265-GRP", HashNight, 60)}, Done: true},
		}
	case strings.Contains(q, "nothing"):
		return []indexer.Event{{IndexerID: "apibay", Done: true}}
	case strings.Contains(strings.ToLower(q), "the slip"), strings.Contains(strings.ToLower(q), "discography"):
		return []indexer.Event{{IndexerID: "apibay", Results: []indexer.Result{
			filed(Result("Nine Inch Nails - The Slip (2008) MP3 320kbps", HashAlbum, 40), indexer.CategoryMusic, 200_000_000),
			filed(Result("Nine Inch Nails - The Slip (2008) FLAC", HashAlbumFLAC, 30), indexer.CategoryMusic, 500_000_000),
			filed(Result("Nine Inch Nails - Discography (1989-2020) FLAC", HashDiscography, 90), indexer.CategoryMusic, 12_000_000_000),
			filed(Result("The.Slip.2008.1080p.BluRay.x264-GRP", HashFilm, 50), indexer.CategoryMovies, 0),
		}, Done: true}}
	}
	return []indexer.Event{{IndexerID: "apibay", Results: []indexer.Result{
		Result("Sintel.2010.1080p.BluRay.x264-GRP", HashSintel, 80),
		Result("Sintel.2010.720p.WEB-DL.x264-GRP", HashSintel720, 20),
		Result("Sintel.2012.1080p.WEB-DL.x264-OTHER", HashSintel2012, 30),
	}, Done: true}}
}

// Engine is an in-memory download engine.
type Engine struct {
	mu sync.Mutex
	// Items are the downloads, in list order.
	Items []torrent.Status
	// FileLists are the file lists of downloads whose metadata is known.
	FileLists map[torrent.ID][]torrent.File
	// Calls records pause, resume, remove and move calls.
	Calls []string
	// Closed makes Add fail as a stopped engine does.
	Closed bool
	// AddErr, when set, is the error Add fails with.
	AddErr error
	// AllTime is what Totals returns.
	AllTime torrent.Totals
}

// SetTotals sets what Totals returns.
func (f *Engine) SetTotals(t torrent.Totals) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.AllTime = t
}

// Add implements core.Engine.
func (f *Engine) Add(_ context.Context, req torrent.AddRequest) (torrent.ID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Closed {
		return "", torrent.ErrClosed
	}
	if f.AddErr != nil {
		return "", f.AddErr
	}
	id := torrent.ID(req.InfoHash)
	if !slices.ContainsFunc(f.Items, func(s torrent.Status) bool { return s.ID == id }) {
		f.Items = append(f.Items, torrent.Status{ID: id, Name: req.Name, State: torrent.StateMetadata, ETA: -1})
	}
	return id, nil
}

func (f *Engine) op(name string, id torrent.ID, state torrent.State, remove bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.Items, func(s torrent.Status) bool { return s.ID == id })
	if i < 0 {
		return torrent.ErrNotFound
	}
	f.Calls = append(f.Calls, name+" "+string(id))
	switch {
	case remove:
		f.Items = slices.Delete(f.Items, i, i+1)
	case state != "":
		f.Items[i].State = state
	}
	return nil
}

// Pause implements core.Engine.
func (f *Engine) Pause(id torrent.ID) error { return f.op("pause", id, torrent.StatePaused, false) }

// Resume implements core.Engine.
func (f *Engine) Resume(id torrent.ID) error { return f.op("resume", id, torrent.StateQueued, false) }

// Remove implements core.Engine.
func (f *Engine) Remove(id torrent.ID, deleteData bool) error {
	name := "remove"
	if deleteData {
		name = "remove+data"
	}
	return f.op(name, id, "", true)
}

// Files implements core.Engine.
func (f *Engine) Files(id torrent.ID) ([]torrent.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	files, ok := f.FileLists[id]
	if !ok {
		return nil, torrent.ErrNoMetadata
	}
	return files, nil
}

// SetFileSelection implements core.Engine.
func (*Engine) SetFileSelection(torrent.ID, []int) error { return nil }

// Move implements core.Engine.
func (f *Engine) Move(id torrent.ID, req torrent.MoveRequest) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	from := slices.IndexFunc(f.Items, func(s torrent.Status) bool { return s.ID == id })
	if from < 0 {
		return 0, torrent.ErrNotFound
	}
	to := req.Target(from, len(f.Items))
	torrent.Reorder(f.Items, from, to)
	f.Calls = append(f.Calls, "move "+string(id))
	return to + 1, nil
}

// Snapshot implements core.Engine.
func (f *Engine) Snapshot() []torrent.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.Clone(f.Items)
	torrent.SetPositions(out)
	return out
}

// NetworkStatus implements core.Engine.
func (*Engine) NetworkStatus() torrent.NetworkStatus { return torrent.NetworkStatus{Up: true} }

// Totals implements core.Engine.
func (f *Engine) Totals() torrent.Totals {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.AllTime
}

// SetFiles sets the file list of a download.
func (f *Engine) SetFiles(id torrent.ID, files []torrent.File) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.FileLists[id] = files
}

// SetClosed makes the engine refuse new downloads, as a stopped one does.
func (f *Engine) SetClosed() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Closed = true
}

// SetItems replaces the downloads.
func (f *Engine) SetItems(items ...torrent.Status) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Items = items
}

// CallLog returns the recorded calls.
func (f *Engine) CallLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.Calls)
}

// Subs is a subtitle service that records fetches.
type Subs struct {
	mu   sync.Mutex
	jobs []subtitles.Job
}

// Fetch implements core.Subtitles.
func (f *Subs) Fetch(job subtitles.Job) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jobs = append(f.jobs, job)
}

// Jobs returns the fetches so far.
func (f *Subs) Jobs() []subtitles.Job {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.jobs)
}

// Statuses implements core.Subtitles.
func (*Subs) Statuses(torrent.ID) map[string]subtitles.Status { return nil }

// Candidates implements core.Subtitles.
func (*Subs) Candidates(context.Context, torrent.ID, string) ([]subtitles.Candidate, error) {
	return nil, nil
}

// Replace implements core.Subtitles.
func (*Subs) Replace(context.Context, torrent.ID, subtitles.Candidate) error { return nil }

// Forget implements core.Subtitles.
func (*Subs) Forget(torrent.ID) {}

// SampleReport is the settings report the server gives when
// Options.Report is not set: the defaults, with fixed paths and build
// information.
func SampleReport() report.Report {
	cfg := config.Default()
	cfg.DownloadDir = "/home/user/Downloads/torremancer"
	free := uint64(44_222_881_792)
	up := int64(2*3600 + 5*60)
	return report.Report{
		Application: report.Application{
			Version: "test", Commit: "abc1234", Built: "2026-03-01T12:00:00Z",
			Go: "go1.26.0", OS: "linux", Arch: "amd64", UptimeSeconds: &up,
		},
		Files: report.Files{
			ConfigFile: "/home/user/.config/torremancer/config.toml", ConfigFileExists: true,
			DataDir: "/home/user/.local/share/torremancer", LogFile: "/home/user/.local/share/torremancer/torremancer.log",
			StateFile: "/home/user/.local/share/torremancer/state.json", IndexersDir: "/home/user/.config/torremancer/indexers",
			TitlesDir: "/home/user/.config/torremancer/titles", DownloadDir: cfg.DownloadDir, DownloadDirFreeBytes: &free,
		},
		Settings: config.Describe(cfg),
		Runtime: &report.Runtime{
			API: report.API{
				On: true, Address: "http://127.0.0.1:42070/api/v1", PasswordRequired: false,
				MCPAddress: "http://127.0.0.1:42070/mcp",
			},
			Network: report.Network{Up: true, ListenPort: 42069},
			Subtitles: report.Subtitles{
				On: true, Languages: []string{"pl", "en"},
				Providers: []report.Provider{
					{ID: "opensubtitles", Name: "OpenSubtitles.com", Availability: "skipped: no API key"},
					{ID: "gestdown", Name: "Gestdown", Available: true, Availability: "available"},
				},
			},
			Search:    report.Search{EnginesEnabled: 1, EnginesTotal: 2, TitleSourcesEnabled: 3, TitleSourcesTotal: 4, LoadProblems: []string{}},
			Downloads: report.Downloads{Total: 0, ByState: map[string]int{}, MaxActive: 3},
		},
	}
}

// Env is a server with its fakes.
type Env struct {
	Server *api.Server
	Engine *Engine
	Subs   *Subs
}

// New returns a server listening nowhere, whose Handler serves requests.
// opts.Core, DownloadDir, Version and Now are filled in; Listen defaults to
// 127.0.0.1:42070.
func New(t testing.TB, opts api.Options) *Env {
	t.Helper()
	env := &Env{Engine: &Engine{FileLists: map[torrent.ID][]torrent.File{}}, Subs: &Subs{}}
	opts.Core = core.New(core.Options{
		Searcher:    Searcher{},
		Interpreter: release.New(config.Default().Quality),
		Engine:      env.Engine,
		Subtitles:   env.Subs,
		Indexers: []core.IndexerInfo{
			{ID: "apibay", Name: "The Pirate Bay", Categories: []indexer.Category{indexer.CategoryMovies}, Content: indexer.ContentGeneral, Enabled: true},
			{ID: "rutor", Name: "RuTor", Content: indexer.ContentGeneral},
		},
		Languages: func() []string { return []string{"pl", "en"} },
	})
	if opts.Listen == "" {
		opts.Listen = "127.0.0.1:42070"
	}
	opts.DownloadDir = t.TempDir()
	opts.Version = "test"
	if opts.Report == nil {
		opts.Report = SampleReport
	}
	start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	calls := 0
	var mu sync.Mutex
	opts.Now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if calls == 1 {
			return start
		}
		return start.Add(2*time.Hour + 5*time.Minute)
	}
	env.Server = api.New(opts)
	return env
}
