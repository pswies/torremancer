// Package core holds the operations the terminal interface and the HTTP
// API share: searching and interpreting the results, adding downloads from
// a result or a link, controlling downloads and fetching subtitles. Both
// front ends call the same Service, so they see one engine, one download
// list and one subtitle service.
//
// Every Service method is safe for concurrent use.
package core

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/torrent"
)

// Searcher runs searches across the indexers.
type Searcher interface {
	Search(ctx context.Context, q indexer.Query) <-chan indexer.Event
	Resolve(ctx context.Context, r indexer.Result) (indexer.Result, error)
}

// Engine is the download engine as the Service uses it.
type Engine interface {
	Add(ctx context.Context, req torrent.AddRequest) (torrent.ID, error)
	Pause(id torrent.ID) error
	Resume(id torrent.ID) error
	Remove(id torrent.ID, deleteData bool) error
	Files(id torrent.ID) ([]torrent.File, error)
	SetFileSelection(id torrent.ID, indices []int) error
	Move(id torrent.ID, req torrent.MoveRequest) (int, error)
	Snapshot() []torrent.Status
	NetworkStatus() torrent.NetworkStatus
	Totals() torrent.Totals
}

// Subtitles is the subtitle service as the Service uses it.
type Subtitles interface {
	Fetch(job subtitles.Job)
	Statuses(id torrent.ID) map[string]subtitles.Status
	Candidates(ctx context.Context, id torrent.ID, lang string) ([]subtitles.Candidate, error)
	Replace(ctx context.Context, id torrent.ID, c subtitles.Candidate) error
	Forget(id torrent.ID)
}

// Interpreter groups and ranks results, and tells which releases pass the
// rules of a recommended release; release.RuleInterpreter is one.
type Interpreter interface {
	release.Interpreter
	Eligible(r *release.Release) bool
}

// IndexerInfo describes one indexer definition.
type IndexerInfo struct {
	ID, Name   string
	Categories []indexer.Category
	// Content is what the site lists: open, general, or empty for a user
	// definition that does not say.
	Content indexer.Content
	// Enabled is set when searches use the indexer.
	Enabled bool
}

// Defaults for the memory of recent search results.
const (
	DefaultResultTTL  = 30 * time.Minute
	DefaultMaxResults = 5000
)

// Options configures a Service.
type Options struct {
	Searcher    Searcher
	Interpreter Interpreter
	Engine      Engine
	Subtitles   Subtitles
	// Indexers lists every indexer definition, enabled or not.
	Indexers []IndexerInfo
	// Languages returns the configured subtitle languages; it is called
	// for each use, as they may change while the program runs.
	Languages func() []string
	// Kind is the search kind of a search that names none; empty means
	// config.SearchAll.
	Kind config.SearchKind
	// OnChange is called after the Service adds, pauses, resumes or
	// removes a download, or starts a subtitle fetch. It runs on the
	// caller's goroutine and must not block.
	OnChange func(Change)
	Logger   *slog.Logger
	// ResultTTL and MaxResults bound the memory of recent search results;
	// zero means DefaultResultTTL and DefaultMaxResults.
	ResultTTL  time.Duration
	MaxResults int
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

// ChangeKind names what a Change did.
type ChangeKind string

// Change kinds.
const (
	ChangeAdded     ChangeKind = "added"
	ChangePaused    ChangeKind = "paused"
	ChangeResumed   ChangeKind = "resumed"
	ChangeRemoved   ChangeKind = "removed"
	ChangeSubtitles ChangeKind = "subtitles requested"
)

// Change reports one change to the download list made through the
// Service.
type Change struct {
	Kind ChangeKind
	ID   torrent.ID
	// Name is the download's sanitised name, when known.
	Name string
}

// Service is the shared core. Create it with New.
type Service struct {
	searcher  Searcher
	interp    Interpreter
	engine    Engine
	subs      Subtitles
	languages func() []string
	kind      config.SearchKind
	onChange  func(Change)
	log       *slog.Logger
	ttl       time.Duration
	maxRes    int
	now       func() time.Time

	// indexersMu guards indexers. Starting a search holds it for reading
	// while it starts the searcher, so SwitchIndexers changes the list and
	// the searcher together for every search.
	indexersMu sync.RWMutex
	indexers   []IndexerInfo

	mu sync.Mutex
	// searches are the remembered searches, oldest first.
	searches []*searchRecord
	// last is the most recently started search, kept for the indexer
	// report even after its results expire.
	last *searchRecord
}

// New returns a Service over the given parts.
func New(opts Options) *Service {
	s := &Service{
		searcher:  opts.Searcher,
		interp:    opts.Interpreter,
		engine:    opts.Engine,
		subs:      opts.Subtitles,
		indexers:  slices.Clone(opts.Indexers),
		languages: opts.Languages,
		kind:      opts.Kind,
		onChange:  opts.OnChange,
		log:       opts.Logger,
		ttl:       opts.ResultTTL,
		maxRes:    opts.MaxResults,
		now:       opts.Now,
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.ttl <= 0 {
		s.ttl = DefaultResultTTL
	}
	if s.maxRes <= 0 {
		s.maxRes = DefaultMaxResults
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.languages == nil {
		s.languages = func() []string { return nil }
	}
	if s.kind == "" {
		s.kind = config.SearchAll
	}
	return s
}

// DefaultKind returns the search kind used when a search names none.
func (s *Service) DefaultKind() config.SearchKind { return s.kind }

// Languages returns the configured subtitle languages.
func (s *Service) Languages() []string { return slices.Clone(s.languages()) }

func (s *Service) changed(kind ChangeKind, id torrent.ID) {
	if s.onChange == nil {
		return
	}
	name := ""
	if st, ok := s.Download(id); ok {
		name = st.Name
	}
	s.onChange(Change{Kind: kind, ID: id, Name: name})
}

// Add queues a download, as torrent.Engine.Add does.
func (s *Service) Add(ctx context.Context, req torrent.AddRequest) (torrent.ID, error) {
	id, err := s.engine.Add(ctx, req)
	if err == nil {
		s.changed(ChangeAdded, id)
	}
	return id, err
}

// Pause pauses a download.
func (s *Service) Pause(id torrent.ID) error {
	if err := s.engine.Pause(id); err != nil {
		return err
	}
	s.changed(ChangePaused, id)
	return nil
}

// Resume resumes a paused or failed download.
func (s *Service) Resume(id torrent.ID) error {
	if err := s.engine.Resume(id); err != nil {
		return err
	}
	s.changed(ChangeResumed, id)
	return nil
}

// Remove drops a download from the list, and its subtitle state with it.
// With deleteData its files are deleted too, with the subtitle files saved
// next to its videos.
func (s *Service) Remove(id torrent.ID, deleteData bool) error {
	name := ""
	if st, ok := s.Download(id); ok {
		name = st.Name
	}
	if err := s.engine.Remove(id, deleteData); err != nil {
		return err
	}
	s.subs.Forget(id)
	if s.onChange != nil {
		s.onChange(Change{Kind: ChangeRemoved, ID: id, Name: name})
	}
	return nil
}

// Files lists a download's files.
func (s *Service) Files(id torrent.ID) ([]torrent.File, error) { return s.engine.Files(id) }

// SetFileSelection selects exactly the given files of a download.
func (s *Service) SetFileSelection(id torrent.ID, indices []int) error {
	return s.engine.SetFileSelection(id, indices)
}

// Move changes a download's place in the list and returns its new 1-based
// position. The engine reports the move with torrent.EventMoved.
func (s *Service) Move(id torrent.ID, req torrent.MoveRequest) (int, error) {
	if err := req.Validate(); err != nil {
		return 0, invalid(err.Error())
	}
	return s.engine.Move(id, req)
}

// Snapshot returns the status of every download in list order.
func (s *Service) Snapshot() []torrent.Status { return s.engine.Snapshot() }

// NetworkStatus describes the interface binding.
func (s *Service) NetworkStatus() torrent.NetworkStatus { return s.engine.NetworkStatus() }

// Totals returns the bytes sent and received across all downloads ever
// listed.
func (s *Service) Totals() torrent.Totals { return s.engine.Totals() }

// Download returns the status of one download.
func (s *Service) Download(id torrent.ID) (torrent.Status, bool) {
	snap := s.engine.Snapshot()
	i := slices.IndexFunc(snap, func(st torrent.Status) bool { return st.ID == id })
	if i < 0 {
		return torrent.Status{}, false
	}
	return snap[i], true
}

// Statuses returns the subtitle status per language of a download.
func (s *Service) Statuses(id torrent.ID) map[string]subtitles.Status { return s.subs.Statuses(id) }

// Candidates lists the subtitle candidates for one language of a download.
func (s *Service) Candidates(ctx context.Context, id torrent.ID, lang string) ([]subtitles.Candidate, error) {
	return s.subs.Candidates(ctx, id, lang)
}

// Replace saves candidate c as the subtitle of its video and language.
func (s *Service) Replace(ctx context.Context, id torrent.ID, c subtitles.Candidate) error {
	return s.subs.Replace(ctx, id, c)
}
