package indexer

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/config"
)

// querySite answers /q?q=<text> with a row named after the text, fails
// for texts listed in failing, and records every query.
type querySite struct {
	*httptest.Server
	mu      sync.Mutex
	queries []string
	imdbIDs []string
}

func newQuerySite(t *testing.T, failing ...string) *querySite {
	t.Helper()
	s := &querySite{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		s.mu.Lock()
		s.queries = append(s.queries, q)
		s.imdbIDs = append(s.imdbIDs, r.URL.Query().Get("imdb"))
		s.mu.Unlock()
		if slices.Contains(failing, q) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `[{"t":%q,"h":"%040x"},{"t":"shared","h":"%040x"}]`, q, len(q), 7)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *querySite) seen() ([]string, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(slices.Values(s.queries)), slices.Clone(s.imdbIDs)
}

func replaceTitleForTest(query, title string) string {
	_, rest, _ := strings.Cut(query, "|")
	return title + "|" + rest
}

func parseForTest(q string) (string, int, bool) {
	title, rest, _ := strings.Cut(q, "|")
	return title, 0, strings.Contains(rest, "s01")
}

func titleSearcher(defs []*Definition, lookup func(context.Context, string, int) TitleLookup, imdb func(context.Context, string, int, bool) (string, error)) *MultiSearcher {
	return NewSearcher(SearcherOptions{
		Definitions:  defs,
		HTTP:         testClient(),
		Search:       config.Search{Timeout: config.Duration(5 * time.Second)},
		ParseQuery:   parseForTest,
		LookupIMDb:   imdb,
		LookupTitles: lookup,
		ReplaceTitle: replaceTitleForTest,
	})
}

func fixedTitles(delay time.Duration, l TitleLookup) func(context.Context, string, int) TitleLookup {
	return func(ctx context.Context, _ string, _ int) TitleLookup {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
		}
		return l
	}
}

func doneEvents(evs []Event) int {
	n := 0
	for _, ev := range evs {
		if ev.Done {
			n++
		}
	}
	return n
}

func resultTitles(evs []Event) []string {
	var out []string
	for _, ev := range evs {
		for i := range ev.Results {
			out = append(out, ev.Results[i].Title)
		}
	}
	slices.Sort(out)
	return out
}

func TestSearchUnderAlternativeTitles(t *testing.T) {
	for _, delay := range []time.Duration{0, 200 * time.Millisecond} {
		t.Run(fmt.Sprint("lookup delay ", delay), func(t *testing.T) {
			site := newQuerySite(t)
			alts := TitleLookup{Alternatives: []AltTitle{{Title: "Night of the Living Dead"}, {Title: "Other"}}}
			s := titleSearcher([]*Definition{simpleDef(t, "plain", site.URL, "")}, fixedTitles(delay, alts), nil)
			events := collect(s.Search(context.Background(), Query{Text: "noc żywych trupów|1968"}))

			if got := events[""]; len(got) != 1 || got[0].Titles == nil || len(got[0].Titles.Alternatives) != 2 {
				t.Errorf("titles events = %+v", got)
			}
			evs := events["plain"]
			if doneEvents(evs) != 1 || !evs[len(evs)-1].Done || evs[len(evs)-1].Err != nil {
				t.Errorf("plain events = %+v, want one Done event, last", evs)
			}
			queries, _ := site.seen()
			want := []string{"Night of the Living Dead|1968", "Other|1968", "noc żywych trupów|1968"}
			if !slices.Equal(queries, want) {
				t.Errorf("queries = %q, want %q", queries, want)
			}
			if got := resultTitles(evs); !slices.Equal(got, []string{"Night of the Living Dead|1968", "Other|1968", "noc żywych trupów|1968", "shared"}) {
				t.Errorf("results = %q, want each row once", got)
			}
		})
	}
}

func TestSearchWithoutAlternativesSendsOneEvent(t *testing.T) {
	site := newQuerySite(t)
	s := titleSearcher([]*Definition{simpleDef(t, "plain", site.URL, "")}, fixedTitles(0, TitleLookup{}), nil)
	events := collect(s.Search(context.Background(), Query{Text: "ubuntu|"}))
	if evs := events["plain"]; len(evs) != 1 || !evs[0].Done || len(evs[0].Results) != 2 {
		t.Errorf("plain events = %+v", evs)
	}
	if queries, _ := site.seen(); len(queries) != 1 {
		t.Errorf("queries = %q", queries)
	}
}

func TestSearchAlternativeFailures(t *testing.T) {
	alts := TitleLookup{Alternatives: []AltTitle{{Title: "Night of the Living Dead"}}}

	t.Run("extra fetch fails", func(t *testing.T) {
		site := newQuerySite(t, "Night of the Living Dead|")
		s := titleSearcher([]*Definition{simpleDef(t, "plain", site.URL, "")}, fixedTitles(0, alts), nil)
		evs := collect(s.Search(context.Background(), Query{Text: "noc|"}))["plain"]
		if last := evs[len(evs)-1]; doneEvents(evs) != 1 || last.Err != nil || len(resultTitles(evs)) != 2 {
			t.Errorf("events = %+v, want success with the original results", evs)
		}
	})

	t.Run("original fails, extra works", func(t *testing.T) {
		site := newQuerySite(t, "noc|")
		s := titleSearcher([]*Definition{simpleDef(t, "plain", site.URL, "")}, fixedTitles(0, alts), nil)
		evs := collect(s.Search(context.Background(), Query{Text: "noc|"}))["plain"]
		if last := evs[len(evs)-1]; doneEvents(evs) != 1 || last.Err != nil ||
			!slices.Equal(resultTitles(evs), []string{"Night of the Living Dead|", "shared"}) {
			t.Errorf("events = %+v, want an answered indexer", evs)
		}
	})

	t.Run("both fail", func(t *testing.T) {
		site := newQuerySite(t, "noc|", "Night of the Living Dead|")
		s := titleSearcher([]*Definition{simpleDef(t, "plain", site.URL, "")}, fixedTitles(0, alts), nil)
		evs := collect(s.Search(context.Background(), Query{Text: "noc|"}))["plain"]
		if last := evs[len(evs)-1]; doneEvents(evs) != 1 || last.Err == nil {
			t.Errorf("events = %+v, want a failed indexer", evs)
		}
	})
}

func TestSearchAlternativeKindMustFitTV(t *testing.T) {
	site := newQuerySite(t)
	alts := TitleLookup{Alternatives: []AltTitle{{Title: "A Film", Kind: CategoryMovies}, {Title: "The Lone Ranger", Kind: CategoryTV}}}
	s := titleSearcher([]*Definition{simpleDef(t, "plain", site.URL, "")}, fixedTitles(0, alts), nil)
	collect(s.Search(context.Background(), Query{Text: "samotny jeździec|s01e01"}))
	if queries, _ := site.seen(); !slices.Equal(queries, []string{"The Lone Ranger|s01e01", "samotny jeździec|s01e01"}) {
		t.Errorf("queries = %q", queries)
	}
}

func TestSearchIMDbIDFromAlternatives(t *testing.T) {
	noID := func(context.Context, string, int, bool) (string, error) { return "", nil }
	byTitle := func(_ context.Context, title string, _ int, _ bool) (string, error) {
		if title == "Night of the Living Dead" {
			return "tt0063350", nil
		}
		return "", nil
	}
	tests := []struct {
		name   string
		lookup TitleLookup
		imdb   func(context.Context, string, int, bool) (string, error)
		want   string
	}{
		{"id of the alternative", TitleLookup{Alternatives: []AltTitle{{Title: "Night of the Living Dead", IMDbID: "tt0063350"}}}, noID, "tt0063350"},
		{"id of the query title", TitleLookup{IMDbID: "tt0000042"}, noID, "tt0000042"},
		{"resolved from the alternative's title", TitleLookup{Alternatives: []AltTitle{{Title: "Night of the Living Dead"}}}, byTitle, "tt0063350"},
		{"nothing", TitleLookup{}, noID, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			site := newQuerySite(t)
			s := titleSearcher([]*Definition{simpleDef(t, "byimdb", site.URL, ", requires: imdb_id")}, fixedTitles(0, tt.lookup), tt.imdb)
			evs := collect(s.Search(context.Background(), Query{Text: "noc żywych trupów|"}))["byimdb"]
			if len(evs) != 1 || !evs[0].Done {
				t.Fatalf("events = %+v", evs)
			}
			queries, ids := site.seen()
			switch {
			case tt.want == "" && evs[0].Note != NoteNoIMDbID:
				t.Errorf("event = %+v, want skipped", evs[0])
			case tt.want != "" && (len(ids) != 1 || ids[0] != tt.want):
				t.Errorf("searched with ids %q (queries %q), want one search with %s", ids, queries, tt.want)
			}
		})
	}
}
