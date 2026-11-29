package tui

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/core"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
)

// searchState is one running or finished search.
type searchState struct {
	gen     int
	query   string
	kind    config.SearchKind
	cancel  context.CancelFunc
	events  <-chan indexer.Event
	results []indexer.Result
	// indexers holds the outcome per indexer id; order lists ids as shown.
	indexers map[string]*indexerState
	order    []string
	// titles is the outcome of the lookup of other titles; nil until it
	// arrives.
	titles *indexer.TitleLookup
	done   bool
	// dirty is set when results arrived since the last interpretation;
	// scheduled when an interpretMsg is on its way.
	dirty     bool
	scheduled bool
}

type indexerOutcome int

const (
	indexerPending indexerOutcome = iota
	indexerOK
	indexerFailed
	indexerSkipped
)

type indexerState struct {
	outcome indexerOutcome
	count   int
	reason  string
}

type searchEventMsg struct {
	gen int
	ev  indexer.Event
	ok  bool
}

type interpretMsg struct{ gen int }

// startSearch cancels any running search and starts a new one for text.
func (m *Model) startSearch(text string) tea.Cmd {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	m.cancelSearch()
	m.nextSearch++
	ctx, cancel := context.WithCancel(context.Background())
	s := &searchState{
		gen:      m.nextSearch,
		query:    text,
		kind:     m.kind,
		cancel:   cancel,
		indexers: make(map[string]*indexerState, len(m.indexerIDs)),
	}
	for _, id := range m.indexerIDs {
		s.indexers[id] = &indexerState{}
		s.order = append(s.order, id)
	}
	s.events = m.opts.Searcher.Search(ctx, indexer.Query{Text: text, Kind: s.kind})
	m.search = s
	m.lastSearch = s
	m.results = resultsState{expanded: make(map[string]bool)}
	m.setFocus(focusResults)
	return waitEvent(s.gen, s.events)
}

// cycleKind moves to the next search kind and, while results are shown,
// repeats their search with it. The focus stays where it is.
func (m *Model) cycleKind() tea.Cmd {
	m.kind = m.kind.Next()
	m.setNotice("Search kind: "+kindLabel(m.kind), false)
	if m.search == nil {
		return nil
	}
	f := m.focus
	cmd := m.startSearch(m.search.query)
	m.setFocus(f)
	return cmd
}

// kindLabel names a search kind as the search bar shows it.
func kindLabel(k config.SearchKind) string {
	switch k {
	case config.SearchVideo:
		return "films & tv"
	case config.SearchMusic:
		return "music"
	case config.SearchAll:
	}
	return "all"
}

func (m *Model) cancelSearch() {
	if m.search != nil && m.search.cancel != nil {
		m.search.cancel()
	}
}

// closeResults ends the search and hides the results pane.
func (m *Model) closeResults() {
	if m.search == nil {
		return
	}
	m.cancelSearch()
	m.search = nil
	m.results = resultsState{expanded: make(map[string]bool)}
	if m.focus == focusResults {
		m.setFocus(focusDownloads)
	}
}

func waitEvent(gen int, ch <-chan indexer.Event) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		return searchEventMsg{gen: gen, ev: ev, ok: ok}
	}
}

// searchEvent records one indexer event. Interpretation is deferred to an
// interpretMsg so a burst of events costs one regrouping.
func (m *Model) searchEvent(msg searchEventMsg) tea.Cmd {
	s := m.search
	if s == nil || msg.gen != s.gen {
		return nil
	}
	if !msg.ok {
		s.done = true
		for _, st := range s.indexers {
			if st.outcome == indexerPending {
				st.outcome = indexerFailed
				st.reason = core.NoAnswer
			}
		}
		if s.dirty {
			m.interpret()
		}
		return nil
	}
	ev := msg.ev
	if ev.Titles != nil {
		s.titles = ev.Titles
		cmds := []tea.Cmd{waitEvent(s.gen, s.events)}
		if len(ev.Titles.Alternatives) > 0 {
			s.dirty = true
			cmds = append(cmds, m.scheduleInterpret())
		}
		return tea.Batch(cmds...)
	}
	st := s.indexers[ev.IndexerID]
	if st == nil {
		st = &indexerState{}
		s.indexers[ev.IndexerID] = st
		s.order = append(s.order, ev.IndexerID)
	}
	st.count += len(ev.Results)
	if len(ev.Results) > 0 {
		s.results = append(s.results, ev.Results...)
		s.dirty = true
	}
	if ev.Done {
		var outcome core.Outcome
		outcome, st.reason = core.DoneOutcome(ev)
		switch outcome {
		case core.OutcomeFailed:
			st.outcome = indexerFailed
		case core.OutcomeSkipped:
			st.outcome = indexerSkipped
		case core.OutcomeOK, core.OutcomePending:
			st.outcome = indexerOK
		}
	}
	cmds := []tea.Cmd{waitEvent(s.gen, s.events)}
	if s.dirty {
		cmds = append(cmds, m.scheduleInterpret())
	}
	return tea.Batch(cmds...)
}

// scheduleInterpret returns the command that regroups the results shortly,
// unless one is already on its way.
func (m *Model) scheduleInterpret() tea.Cmd {
	s := m.search
	if s.scheduled {
		return nil
	}
	s.scheduled = true
	gen := s.gen
	return tea.Tick(interpretDelay, func(time.Time) tea.Msg { return interpretMsg{gen: gen} })
}

// alternativeTitles returns the other titles of the query found so far,
// cleaned for display.
func (s *searchState) alternativeTitles() []string {
	return core.AlternativeTitles(s.titles)
}

func (m *Model) interpretTick(msg interpretMsg) {
	s := m.search
	if s == nil || msg.gen != s.gen {
		return
	}
	s.scheduled = false
	if s.dirty {
		m.interpret()
	}
}

// interpret regroups every result so far, keeping the cursor on the same
// group and release.
func (m *Model) interpret() {
	s := m.search
	s.dirty = false
	in := m.opts.Interpreter.Interpret(s.query, s.kind, s.alternativeTitles(), s.results)
	m.results.setGroups(in.Groups, m.resultsHeight())
}

// pendingCount returns the number of indexers that have not answered.
func (s *searchState) pendingCount() int {
	n := 0
	for _, st := range s.indexers {
		if st.outcome == indexerPending {
			n++
		}
	}
	return n
}

// groupLabel describes a group's identity for display: year, SxxEyy or
// season, and the kind of a music group.
func groupLabel(g release.Group) string {
	switch g.Kind {
	case release.KindEpisode:
		if g.Season > 0 {
			return sprintf("S%02dE%02d", g.Season, g.Episode)
		}
		return sprintf("E%02d", g.Episode)
	case release.KindSeasonPack:
		return sprintf("Season %d", g.Season)
	case release.KindMovie:
		if g.Year > 0 {
			return sprintf("(%d)", g.Year)
		}
	case release.KindAlbum:
		if g.Year > 0 {
			return sprintf("(%d) · album", g.Year)
		}
		return "· album"
	case release.KindCollection:
		return "· collection"
	case release.KindOther:
	}
	return ""
}
