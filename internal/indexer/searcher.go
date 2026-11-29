package indexer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/httpx"
)

// Defaults for SearcherOptions.
const (
	DefaultIndexerTimeout = 10 * time.Second
	DefaultSearchTimeout  = 15 * time.Second
)

// ErrTimeout is the Err of a Done event for an indexer that ran out of
// time.
var ErrTimeout = errors.New("timed out")

// NoteNoIMDbID is the Note of a Done event for an indexer skipped because
// the query's IMDb id could not be found.
const NoteNoIMDbID = "skipped: no IMDb id"

// Notes of Done events for indexers a search of another kind leaves out.
const (
	NoteNoVideo = "skipped: lists no films or TV"
	NoteNoMusic = "skipped: lists no music"
)

// SearcherOptions configures NewSearcher.
type SearcherOptions struct {
	// Definitions are all loaded definitions; disabled ones are skipped.
	Definitions []*Definition
	HTTP        *httpx.Client
	// Search supplies the overall timeout, show_adult, the disabled ids and
	// whether the general torrent sites are on.
	Search config.Search
	// ParseQuery splits a query into the title and year to look up on IMDb,
	// and whether it names a TV episode or season. Nil uses the whole query
	// as the title.
	ParseQuery func(query string) (title string, year int, isTV bool)
	// LookupIMDb finds the IMDb id ("tt…") of a title, or "" when nothing
	// matches. isTV false means the kind is unknown. Nil disables indexers
	// that require an IMDb id unless the query carries one.
	LookupIMDb func(ctx context.Context, title string, year int, isTV bool) (string, error)
	// LookupTitles finds other titles of the query's work. It must return
	// within its own short deadline. Nil turns the search under other
	// titles off.
	LookupTitles func(ctx context.Context, title string, year int) TitleLookup
	// ReplaceTitle returns the query text with its title replaced by
	// another title. It is required with LookupTitles.
	ReplaceTitle func(query, title string) string
	Logger       *slog.Logger
	// IndexerTimeout bounds each indexer; zero means DefaultIndexerTimeout.
	IndexerTimeout time.Duration
}

// MultiSearcher is the Searcher over indexer definitions.
type MultiSearcher struct {
	engine *Engine
	defs   map[string]*Definition
	// all are the definitions as given, in order.
	all      []*Definition
	disabled []string
	// mu guards active, which SetGeneralSites replaces; a search takes it
	// once at its start.
	mu           sync.RWMutex
	active       []*Definition
	timeout      time.Duration
	perIndexer   time.Duration
	showAdult    bool
	parseQuery   func(string) (string, int, bool)
	lookupIMDb   func(context.Context, string, int, bool) (string, error)
	lookupTitles func(context.Context, string, int) TitleLookup
	replaceTitle func(string, string) string
	logger       *slog.Logger
}

var _ Searcher = (*MultiSearcher)(nil)

// NewSearcher returns a Searcher over the enabled definitions in opts.
func NewSearcher(opts SearcherOptions) *MultiSearcher {
	s := &MultiSearcher{
		engine:     NewEngine(opts.HTTP),
		defs:       map[string]*Definition{},
		timeout:    opts.Search.Timeout.Std(),
		perIndexer: opts.IndexerTimeout,
		showAdult:  opts.Search.ShowAdult,
		parseQuery: opts.ParseQuery,
		lookupIMDb: opts.LookupIMDb,
		logger:     opts.Logger,
	}
	if opts.LookupTitles != nil && opts.ReplaceTitle != nil {
		s.lookupTitles, s.replaceTitle = opts.LookupTitles, opts.ReplaceTitle
	}
	if s.timeout <= 0 {
		s.timeout = DefaultSearchTimeout
	}
	if s.perIndexer <= 0 {
		s.perIndexer = DefaultIndexerTimeout
	}
	if s.logger == nil {
		s.logger = slog.New(slog.DiscardHandler)
	}
	if s.parseQuery == nil {
		s.parseQuery = func(q string) (string, int, bool) { return q, 0, false }
	}
	s.all = slices.Clone(opts.Definitions)
	s.disabled = slices.Clone(opts.Search.DisabledIndexers)
	for _, d := range opts.Definitions {
		s.defs[d.ID] = d
	}
	s.active = s.activeSet(opts.Search.GeneralSitesEnabled())
	return s
}

// activeSet returns the definitions a search runs, in the order given,
// with the general torrent sites included when generalSites is set.
func (s *MultiSearcher) activeSet(generalSites bool) []*Definition {
	var out []*Definition
	for _, d := range s.all {
		if d.Enabled && !slices.Contains(s.disabled, d.ID) && (s.showAdult || !d.Adult) &&
			(generalSites || !d.NeedsGeneralSites()) {
			out = append(out, d)
		}
	}
	return out
}

// Indexers returns the definitions a search runs, sorted as given.
func (s *MultiSearcher) Indexers() []*Definition {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.active)
}

// SetGeneralSites turns the general torrent sites on or off for the
// searches that start afterwards and returns the definitions those
// searches run. A search already running keeps the set it started with.
func (s *MultiSearcher) SetGeneralSites(on bool) []*Definition {
	next := s.activeSet(on)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active = next
	return slices.Clone(next)
}

// Search runs every active indexer that fits the query's kind in parallel;
// each one left out sends one Done event noting why. Each that runs sends
// at most one event with results only, then exactly one event with Done
// set. A music search looks up neither other titles nor an IMDb id, and
// does not parse the query. While
// the indexers run, other titles of the query are looked up; the outcome
// is sent as one event with Titles set, and each indexer that does not
// need an IMDb id searches once more under each other title before it is
// done. The channel is buffered for every event, so a caller that stops
// reading leaks nothing.
func (s *MultiSearcher) Search(ctx context.Context, q Query) <-chan Event {
	s.mu.RLock()
	active := s.active
	s.mu.RUnlock()
	ch := make(chan Event, 2*len(active)+1)
	searchCtx, cancel := context.WithTimeout(ctx, s.timeout)
	run, note := selectFor(active, q.Kind)
	for _, def := range active {
		if !slices.Contains(run, def) {
			ch <- Event{IndexerID: def.ID, Done: true, Note: note}
		}
	}
	titles, imdb := noTitleLookup(), noIMDbLookup(q)
	isTV := false
	if q.Kind != config.SearchMusic {
		var title string
		var year int
		title, year, isTV = s.parseQuery(q.Text)
		titles = s.startTitleLookup(searchCtx, title, year, run, ch)
		imdb = s.startIMDbLookup(searchCtx, q, run, titles)
	}

	var wg sync.WaitGroup
	for _, def := range run {
		wg.Go(func() { s.runOne(searchCtx, def, q, imdb, titles, isTV, ch) })
	}
	go func() {
		wg.Wait()
		<-titles.done
		cancel()
		close(ch)
	}()
	return ch
}

// selectFor returns the definitions among active a search of kind asks,
// in order, and the note reported for the ones it leaves out. A definition
// listing CategoryOther lists every kind of content and is asked for every
// kind.
func selectFor(active []*Definition, kind config.SearchKind) (run []*Definition, note string) {
	var fits func(*Definition) bool
	switch kind {
	case config.SearchVideo:
		note = NoteNoVideo
		fits = func(d *Definition) bool {
			return slices.ContainsFunc(d.Categories, func(c Category) bool {
				return c == CategoryMovies || c == CategoryTV || c == CategoryAnime || c == CategoryOther
			})
		}
	case config.SearchMusic:
		note = NoteNoMusic
		fits = func(d *Definition) bool {
			return slices.Contains(d.Categories, CategoryMusic) || slices.Contains(d.Categories, CategoryOther)
		}
	default:
		return active, ""
	}
	for _, d := range active {
		if fits(d) {
			run = append(run, d)
		}
	}
	return run, note
}

// noTitleLookup returns a finished other-titles lookup that found nothing.
func noTitleLookup() *titleLookup {
	l := &titleLookup{done: make(chan struct{})}
	close(l.done)
	return l
}

// noIMDbLookup returns a finished IMDb lookup holding only the id the
// query carries.
func noIMDbLookup(q Query) *imdbLookup {
	l := &imdbLookup{done: make(chan struct{}), id: normaliseIMDbID(q.IMDbID)}
	close(l.done)
	return l
}

// titleLookup is the outcome of the other-titles lookup, available once
// done is closed.
type titleLookup struct {
	done   chan struct{}
	result TitleLookup
}

// wait returns the lookup outcome, or false when ctx ends first.
func (l *titleLookup) wait(ctx context.Context) (TitleLookup, bool) {
	select {
	case <-l.done:
		return l.result, true
	case <-ctx.Done():
		return TitleLookup{}, false
	}
}

// finished returns the outcome without waiting, or false while the lookup
// runs.
func (l *titleLookup) finished() (TitleLookup, bool) {
	select {
	case <-l.done:
		return l.result, true
	default:
		return TitleLookup{}, false
	}
}

func (s *MultiSearcher) startTitleLookup(ctx context.Context, title string, year int, run []*Definition, ch chan<- Event) *titleLookup {
	l := &titleLookup{done: make(chan struct{})}
	if s.lookupTitles == nil || strings.TrimSpace(title) == "" || len(run) == 0 {
		close(l.done)
		return l
	}
	go func() {
		l.result = s.lookupTitles(ctx, title, year)
		// The event goes out before done is closed, so it precedes every
		// result found under another title.
		ch <- Event{Titles: &l.result}
		close(l.done)
	}()
	return l
}

// imdbLookup is the IMDb id of the query, available once done is closed.
type imdbLookup struct {
	done chan struct{}
	id   string
	err  error
}

// startIMDbLookup resolves the query's IMDb id for the indexers that need
// one. When the query's own title gives none, as for a translated title,
// the id comes from the other-titles lookup: the id a source gave for the
// query title or for an alternative, or else the id of the first
// alternative's title.
func (s *MultiSearcher) startIMDbLookup(ctx context.Context, q Query, run []*Definition, titles *titleLookup) *imdbLookup {
	l := &imdbLookup{done: make(chan struct{}), id: normaliseIMDbID(q.IMDbID)}
	needed := slices.ContainsFunc(run, func(d *Definition) bool { return d.Search.Requires == RequiresIMDbID })
	if l.id != "" || !needed || s.lookupIMDb == nil {
		close(l.done)
		return l
	}
	go func() {
		defer close(l.done)
		title, year, isTV := s.parseQuery(q.Text)
		id, err := s.lookupIMDb(ctx, title, year, isTV)
		l.id, l.err = normaliseIMDbID(id), err
		if err != nil {
			s.logger.Warn("IMDb lookup failed", "title", title, "err", err)
		}
		if l.id != "" {
			return
		}
		found, ok := titles.wait(ctx)
		if !ok {
			return
		}
		if l.id = normaliseIMDbID(found.IMDbID); l.id != "" {
			return
		}
		alts := slices.DeleteFunc(slices.Clone(found.Alternatives), func(a AltTitle) bool { return !kindFits(a.Kind, isTV) })
		for _, a := range alts {
			if l.id = normaliseIMDbID(a.IMDbID); l.id != "" {
				return
			}
		}
		if len(alts) > 0 {
			id, err := s.lookupIMDb(ctx, alts[0].Title, year, isTV)
			l.id = normaliseIMDbID(id)
			if err != nil {
				s.logger.Warn("IMDb lookup failed", "title", alts[0].Title, "err", err)
			}
		}
	}()
	return l
}

// kindFits reports whether a title of kind k can be the work a query asks
// for: a query naming a season or an episode wants a series.
func kindFits(k Category, isTV bool) bool {
	return !isTV || k == "" || k == CategoryTV || k == CategoryAnime
}

func (s *MultiSearcher) runOne(ctx context.Context, def *Definition, q Query, imdb *imdbLookup, titles *titleLookup, isTV bool, ch chan<- Event) {
	ctx, cancel := context.WithTimeout(ctx, s.perIndexer)
	defer cancel()

	if def.Search.Requires == RequiresIMDbID {
		ev := Event{IndexerID: def.ID, Done: true}
		select {
		case <-imdb.done:
		case <-ctx.Done():
			ev.Err = ctxErr(ctx)
			ch <- ev
			return
		}
		if imdb.id == "" {
			ev.Note = NoteNoIMDbID
			ch <- ev
			return
		}
		q.IMDbID = imdb.id
		ev.Results, ev.Err = s.fetch(ctx, def, q)
		ch <- ev
		return
	}

	results, err := s.fetch(ctx, def, q)
	original := results
	found, ok := titles.finished()
	if !ok {
		if len(results) > 0 {
			ch <- Event{IndexerID: def.ID, Results: results}
			results = nil
		}
		found, ok = titles.wait(ctx)
	}
	var alts []AltTitle
	if ok {
		alts = slices.DeleteFunc(slices.Clone(found.Alternatives), func(a AltTitle) bool { return !kindFits(a.Kind, isTV) })
	}
	extra, answered := s.fetchAlternatives(ctx, def, q, alts, original)
	if err != nil && answered {
		s.logger.Debug("indexer answered under another title", "indexer", def.ID)
		err = nil
	}
	ch <- Event{IndexerID: def.ID, Done: true, Results: append(results, extra...), Err: err}
}

// fetchAlternatives searches def once under each alternative title, in
// parallel, and returns the results not among seen or in an earlier answer.
// answered reports whether any of these searches worked.
func (s *MultiSearcher) fetchAlternatives(ctx context.Context, def *Definition, q Query, alts []AltTitle, seen []Result) (results []Result, answered bool) {
	if len(alts) == 0 {
		return nil, false
	}
	type outcome struct {
		results []Result
		err     error
	}
	outs := make([]outcome, len(alts))
	var wg sync.WaitGroup
	for i, a := range alts {
		wg.Go(func() {
			aq := q
			aq.Text = s.replaceTitle(q.Text, a.Title)
			outs[i].results, outs[i].err = s.fetch(ctx, def, aq)
		})
	}
	wg.Wait()
	known := map[string]bool{}
	for i := range seen {
		known[resultKey(&seen[i])] = true
	}
	for _, o := range outs {
		if o.err != nil {
			continue
		}
		answered = true
		for i := range o.results {
			if k := resultKey(&o.results[i]); !known[k] {
				known[k] = true
				results = append(results, o.results[i])
			}
		}
	}
	return results, answered
}

// resultKey identifies a result across the answers of one indexer.
func resultKey(r *Result) string {
	switch {
	case r.InfoHash != "":
		return "hash:" + r.InfoHash
	case r.TorrentURL != "":
		return "url:" + r.TorrentURL
	case r.DetailsURL != "":
		return "url:" + r.DetailsURL
	}
	return "title:" + r.Title
}

// fetch runs one search of def and drops adult results unless they are
// wanted.
func (s *MultiSearcher) fetch(ctx context.Context, def *Definition, q Query) ([]Result, error) {
	start := time.Now()
	res, err := s.engine.Fetch(ctx, def, q)
	if err != nil {
		if ctx.Err() != nil {
			err = ctxErr(ctx)
		}
		s.logger.Info("indexer failed", "indexer", def.ID, "err", err, "elapsed", time.Since(start))
		return nil, err
	}
	var out []Result
	adult := 0
	for i := range res.Results {
		if res.Results[i].Category == CategoryAdult && !s.showAdult {
			adult++
			continue
		}
		out = append(out, res.Results[i])
	}
	s.logger.Debug("indexer done", "indexer", def.ID, "mirror", res.Mirror, "results", len(out),
		"dropped", res.Dropped, "skipped", res.Skipped, "filtered", res.Filtered, "adult", adult,
		"elapsed", time.Since(start))
	return out, nil
}

// ctxErr turns a deadline into ErrTimeout and keeps cancellation as is.
func ctxErr(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ErrTimeout
	}
	return ctx.Err()
}

// Resolve fetches the details page of r through its indexer's detail step.
func (s *MultiSearcher) Resolve(ctx context.Context, r Result) (Result, error) {
	def, ok := s.defs[r.IndexerID]
	if !ok {
		return r, fmt.Errorf("unknown indexer %q", r.IndexerID)
	}
	ctx, cancel := context.WithTimeout(ctx, s.perIndexer)
	defer cancel()
	return s.engine.Resolve(ctx, def, r)
}
