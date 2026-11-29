package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/sanitize"
)

// Outcome is how one indexer fared in a search.
type Outcome string

// Indexer outcomes.
const (
	OutcomePending Outcome = "pending"
	OutcomeOK      Outcome = "ok"
	OutcomeFailed  Outcome = "failed"
	OutcomeSkipped Outcome = "skipped"
)

// NoAnswer is the reason given for an indexer that sent nothing before
// its search ended.
const NoAnswer = "no answer"

// IndexerOutcome is one indexer's part in a search.
type IndexerOutcome struct {
	ID      string
	Outcome Outcome
	Results int
	// Reason is the sanitised error or note of a failed or skipped indexer.
	Reason string
}

// DoneOutcome classifies an indexer's Done event: failed with a short
// error, skipped with its note, or ok.
func DoneOutcome(ev indexer.Event) (Outcome, string) {
	switch {
	case ev.Err != nil:
		return OutcomeFailed, ErrorText(ev.Err)
	case ev.Note != "":
		return OutcomeSkipped, sanitize.Text(ev.Note)
	}
	return OutcomeOK, ""
}

// ErrorText is the short, sanitised description of an indexer error:
// "timeout" for a timeout, the last mirror's error when every mirror
// failed.
func ErrorText(err error) string {
	if errors.Is(err, indexer.ErrTimeout) || errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	msg := sanitize.Text(err.Error())
	var me *indexer.MirrorsError
	if errors.As(err, &me) && len(me.Errs) > 0 {
		msg = sanitize.Text(me.Errs[len(me.Errs)-1])
	}
	return msg
}

// AlternativeTitles returns the other titles of a title lookup, sanitised.
func AlternativeTitles(l *indexer.TitleLookup) []string {
	if l == nil {
		return nil
	}
	out := make([]string, 0, len(l.Alternatives))
	for _, a := range l.Alternatives {
		out = append(out, sanitize.Text(a.Title))
	}
	return out
}

// searchRecord is one search as the Service remembers it. Its fields are
// guarded by Service.mu.
type searchRecord struct {
	query        string
	kind         config.SearchKind
	started      time.Time
	results      []indexer.Result
	alternatives []string
	outcomes     map[string]*IndexerOutcome
	order        []string
}

// Search starts a search and streams its events, as indexer.Searcher does,
// while the Service records the results and each indexer's outcome. A
// query without a kind gets DefaultKind. The recorded results can be added
// by id for ResultTTL. Events that arrive after ctx ends are recorded but
// not delivered.
func (s *Service) Search(ctx context.Context, q indexer.Query) <-chan indexer.Event {
	_, events := s.startSearch(ctx, q)
	return events
}

func (s *Service) startSearch(ctx context.Context, q indexer.Query) (*searchRecord, <-chan indexer.Event) {
	if q.Kind == "" {
		q.Kind = s.kind
	}
	rec := &searchRecord{query: q.Text, kind: q.Kind, started: s.now(), outcomes: map[string]*IndexerOutcome{}}
	s.indexersMu.RLock()
	defer s.indexersMu.RUnlock()
	for i := range s.indexers {
		if s.indexers[i].Enabled {
			id := s.indexers[i].ID
			rec.outcomes[id] = &IndexerOutcome{ID: id, Outcome: OutcomePending}
			rec.order = append(rec.order, id)
		}
	}
	s.mu.Lock()
	s.prune()
	s.searches = append(s.searches, rec)
	s.last = rec
	s.mu.Unlock()

	in := s.searcher.Search(ctx, q)
	out := make(chan indexer.Event)
	go func() {
		defer close(out)
		defer s.finish(rec)
		for ev := range in {
			s.record(rec, ev)
			select {
			case out <- ev:
			case <-ctx.Done():
			}
		}
	}()
	return rec, out
}

// Resolve fills in the link fields of a result from its details page.
func (s *Service) Resolve(ctx context.Context, r indexer.Result) (indexer.Result, error) {
	return s.searcher.Resolve(ctx, r)
}

func (s *Service) record(rec *searchRecord, ev indexer.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ev.Titles != nil {
		rec.alternatives = AlternativeTitles(ev.Titles)
		return
	}
	o := rec.outcomes[ev.IndexerID]
	if o == nil {
		o = &IndexerOutcome{ID: ev.IndexerID, Outcome: OutcomePending}
		rec.outcomes[ev.IndexerID] = o
		rec.order = append(rec.order, ev.IndexerID)
	}
	o.Results += len(ev.Results)
	if ev.Done {
		o.Outcome, o.Reason = DoneOutcome(ev)
	}
	if len(ev.Results) == 0 || !slices.Contains(s.searches, rec) {
		return
	}
	rec.results = append(rec.results, ev.Results...)
	// The oldest searches make room first; a single search keeps its
	// first MaxResults results.
	for s.storedResults() > s.maxRes && s.searches[0] != rec {
		s.searches = s.searches[1:]
	}
	if len(rec.results) > s.maxRes {
		rec.results = rec.results[:s.maxRes]
	}
}

// finish marks the indexers that never answered as failed.
func (s *Service) finish(rec *searchRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range rec.outcomes {
		if o.Outcome == OutcomePending {
			o.Outcome, o.Reason = OutcomeFailed, NoAnswer
		}
	}
}

// storedResults counts the remembered results. It is called with mu held.
func (s *Service) storedResults() int {
	n := 0
	for _, r := range s.searches {
		n += len(r.results)
	}
	return n
}

// prune forgets searches older than ResultTTL. It is called with mu held.
func (s *Service) prune() {
	cutoff := s.now().Add(-s.ttl)
	s.searches = slices.DeleteFunc(s.searches, func(r *searchRecord) bool { return r.started.Before(cutoff) })
}

// outcomeList returns each indexer's outcome in a recorded search, in the
// order the indexers were listed or answered. It is called with mu held.
func (rec *searchRecord) outcomeList() []IndexerOutcome {
	out := make([]IndexerOutcome, 0, len(rec.order))
	for _, id := range rec.order {
		out = append(out, *rec.outcomes[id])
	}
	return out
}

// SearchResult is a finished search, interpreted.
type SearchResult struct {
	Query string
	// Kind is the search kind used.
	Kind config.SearchKind
	// OtherTitles are the other titles the search also used.
	OtherTitles []string
	Groups      []release.Group
	Indexers    []IndexerOutcome
}

// SearchAll runs a whole search of the given kind, waits until every
// indexer answered or ctx ended, and interprets the results. An empty kind
// means DefaultKind.
func (s *Service) SearchAll(ctx context.Context, text string, kind config.SearchKind) (SearchResult, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return SearchResult{}, invalid("the query is empty")
	}
	if kind == "" {
		kind = s.kind
	}
	if !slices.Contains(config.KnownSearchKinds, kind) {
		return SearchResult{}, invalid(fmt.Sprintf("unknown kind %q", kind))
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	rec, events := s.startSearch(ctx, indexer.Query{Text: text, Kind: kind})
	for range events {
	}
	s.mu.Lock()
	results := slices.Clone(rec.results)
	alts := slices.Clone(rec.alternatives)
	outcomes := rec.outcomeList()
	s.mu.Unlock()
	if err := ctx.Err(); err != nil && len(results) == 0 {
		return SearchResult{}, err
	}
	in := s.interp.Interpret(text, kind, alts, results)
	return SearchResult{Query: text, Kind: kind, OtherTitles: alts, Groups: in.Groups, Indexers: outcomes}, nil
}

// LastSearch returns the query and indexer outcomes of the most recent
// search, from either front end; ok is false before the first search.
func (s *Service) LastSearch() (query string, outcomes []IndexerOutcome, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last == nil {
		return "", nil, false
	}
	return s.last.query, s.last.outcomeList(), true
}

// Indexers lists every indexer definition.
func (s *Service) Indexers() []IndexerInfo {
	s.indexersMu.RLock()
	defer s.indexersMu.RUnlock()
	return slices.Clone(s.indexers)
}

// SwitchIndexers runs apply, which changes the indexers the searcher
// runs, and replaces the list of indexer definitions with the one apply
// returns. No search starts in between, so each search's pending indexers
// match the ones its searcher runs. A search already running is not
// affected.
func (s *Service) SwitchIndexers(apply func() []IndexerInfo) {
	s.indexersMu.Lock()
	defer s.indexersMu.Unlock()
	s.indexers = slices.Clone(apply())
}

// recentRelease finds the remembered release with info-hash id, newest
// search first, with the group it belongs to and the query that found it.
func (s *Service) recentRelease(id string) (query string, g release.Group, r release.Release, ok bool) {
	s.mu.Lock()
	s.prune()
	type snapshot struct {
		query   string
		kind    config.SearchKind
		alts    []string
		results []indexer.Result
	}
	var recs []snapshot
	for i := len(s.searches) - 1; i >= 0; i-- {
		rec := s.searches[i]
		recs = append(recs, snapshot{rec.query, rec.kind, slices.Clone(rec.alternatives), slices.Clone(rec.results)})
	}
	s.mu.Unlock()
	for _, rec := range recs {
		in := s.interp.Interpret(rec.query, rec.kind, rec.alts, rec.results)
		for i := range in.Groups {
			grp := &in.Groups[i]
			for j := range grp.Releases {
				if grp.Releases[j].InfoHash == id {
					return rec.query, *grp, grp.Releases[j], true
				}
			}
		}
	}
	return "", release.Group{}, release.Release{}, false
}
