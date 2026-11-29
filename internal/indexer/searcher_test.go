package indexer

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/config"
)

func simpleDef(t *testing.T, id, base, extra string) *Definition {
	t.Helper()
	return mustDef(t, `
id: `+id+`
name: `+id+`
kind: json
categories: [movies, adult]
base_urls: [`+base+`]
search: {path: /q, query: {q: "{{query}}", imdb: "{{imdb_id}}"}`+extra+`}
results:
  rows: "@this"
  fields:
    title: {from: t}
    infohash: {from: h}
    category: {from: c, default: movies}
test: {query: x, imdb_id: tt0000001}
`)
}

const twoRows = `[{"t":"Sintel","h":"08ada5a7a6183aae1e09d831df6748d566095a10"},
 {"t":"Adult thing","h":"bcw2lj5gda5k4hqj3ay56z2i2vtaswqq","c":"adult"}]`

func collect(ch <-chan Event) map[string][]Event {
	out := map[string][]Event{}
	for ev := range ch {
		out[ev.IndexerID] = append(out[ev.IndexerID], ev)
	}
	return out
}

func TestSearchStreamsOneDoneEventPerIndexer(t *testing.T) {
	fast, _ := serve(t, "application/json", twoRows)
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer broken.Close()
	never := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("disabled indexer was queried")
	}))
	defer never.Close()

	offInDef := simpleDef(t, "off", never.URL, "")
	offInDef.Enabled = false
	adultOnly := simpleDef(t, "adultsite", never.URL, "")
	adultOnly.Adult = true

	s := NewSearcher(SearcherOptions{
		Definitions: []*Definition{
			simpleDef(t, "fast", fast.URL, ""), simpleDef(t, "broken", broken.URL, ""),
			simpleDef(t, "configoff", never.URL, ""), offInDef, adultOnly,
		},
		HTTP:   testClient(),
		Search: config.Search{Timeout: config.Duration(5 * time.Second), DisabledIndexers: []string{"configoff"}},
	})
	if n := len(s.Indexers()); n != 2 {
		t.Errorf("%d active indexers, want 2", n)
	}
	events := collect(s.Search(context.Background(), Query{Text: "sintel"}))
	if len(events) != 2 {
		t.Fatalf("events from %d indexers, want 2: %v", len(events), events)
	}
	f := events["fast"]
	if len(f) != 1 || !f[0].Done || f[0].Err != nil || len(f[0].Results) != 1 || f[0].Results[0].Title != "Sintel" {
		t.Errorf("fast events = %+v (adult result should be dropped)", f)
	}
	b := events["broken"]
	if len(b) != 1 || !b[0].Done || b[0].Err == nil || !strings.Contains(b[0].Err.Error(), "500") {
		t.Errorf("broken events = %+v", b)
	}
}

func generalDef(t *testing.T, id, base string, c Content, source string) *Definition {
	t.Helper()
	d := simpleDef(t, id, base, "")
	d.Content, d.Source = c, source
	return d
}

func activeIDs(defs []*Definition) []string {
	ids := make([]string, 0, len(defs))
	for _, d := range defs {
		ids = append(ids, d.ID)
	}
	return ids
}

func TestGeneralSitesSetting(t *testing.T) {
	srv, _ := serve(t, "application/json", twoRows)
	defs := []*Definition{
		generalDef(t, "open", srv.URL, ContentOpen, SourceEmbedded),
		generalDef(t, "general", srv.URL, ContentGeneral, SourceEmbedded),
		generalDef(t, "general-off", srv.URL, ContentGeneral, SourceEmbedded),
		generalDef(t, "own", srv.URL, ContentGeneral, SourceUser),
		generalDef(t, "own-plain", srv.URL, "", SourceUser),
	}
	for _, tt := range []struct {
		value string
		want  []string
	}{
		{"", []string{"open", "own", "own-plain"}},
		{config.GeneralSitesOff, []string{"open", "own", "own-plain"}},
		{config.GeneralSitesOn, []string{"open", "general", "own", "own-plain"}},
	} {
		s := NewSearcher(SearcherOptions{
			Definitions: defs,
			HTTP:        testClient(),
			Search:      config.Search{GeneralSites: tt.value, DisabledIndexers: []string{"general-off"}},
		})
		if got := activeIDs(s.Indexers()); !slices.Equal(got, tt.want) {
			t.Errorf("general_sites %q: active %v, want %v", tt.value, got, tt.want)
		}
		events := collect(s.Search(context.Background(), Query{Text: "x"}))
		if got := slices.Sorted(maps.Keys(events)); !slices.Equal(got, slices.Sorted(slices.Values(tt.want))) {
			t.Errorf("general_sites %q: searched %v, want %v", tt.value, got, tt.want)
		}
	}
}

func TestSetGeneralSitesSwitchesTheNextSearch(t *testing.T) {
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-release
		_, _ = w.Write([]byte(twoRows))
	}))
	defer slow.Close()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	fast, _ := serve(t, "application/json", twoRows)
	s := NewSearcher(SearcherOptions{
		Definitions: []*Definition{
			generalDef(t, "open", slow.URL, ContentOpen, SourceEmbedded),
			generalDef(t, "general", fast.URL, ContentGeneral, SourceEmbedded),
		},
		HTTP:   testClient(),
		Search: config.Search{Timeout: config.Duration(5 * time.Second)},
	})
	running := s.Search(context.Background(), Query{Text: "x"})

	if got := activeIDs(s.SetGeneralSites(true)); !slices.Equal(got, []string{"open", "general"}) {
		t.Errorf("SetGeneralSites(true) = %v", got)
	}
	if got := activeIDs(s.Indexers()); !slices.Equal(got, []string{"open", "general"}) {
		t.Errorf("Indexers after the switch = %v", got)
	}
	next := s.Search(context.Background(), Query{Text: "x"})
	close(release)

	if got := collect(running); len(got) != 1 || got["open"] == nil {
		t.Errorf("the running search changed its indexers: %v", got)
	}
	if got := collect(next); len(got) != 2 || got["general"] == nil {
		t.Errorf("the next search = %v, want open and general", got)
	}
	if got := activeIDs(s.SetGeneralSites(false)); !slices.Equal(got, []string{"open"}) {
		t.Errorf("SetGeneralSites(false) = %v", got)
	}
}

func TestSearchShowAdult(t *testing.T) {
	srv, _ := serve(t, "application/json", twoRows)
	adultOnly := simpleDef(t, "adultsite", srv.URL, "")
	adultOnly.Adult = true
	s := NewSearcher(SearcherOptions{
		Definitions: []*Definition{simpleDef(t, "a", srv.URL, ""), adultOnly},
		HTTP:        testClient(),
		Search:      config.Search{ShowAdult: true},
	})
	events := collect(s.Search(context.Background(), Query{Text: "x"}))
	if len(events["a"][0].Results) != 2 || len(events["adultsite"][0].Results) != 2 {
		t.Errorf("events = %+v", events)
	}
}

func TestSearchTimeouts(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	fast, _ := serve(t, "application/json", twoRows)

	t.Run("per indexer", func(t *testing.T) {
		s := NewSearcher(SearcherOptions{
			Definitions:    []*Definition{simpleDef(t, "slow", slow.URL, ""), simpleDef(t, "fast", fast.URL, "")},
			HTTP:           testClient(),
			Search:         config.Search{Timeout: config.Duration(5 * time.Second)},
			IndexerTimeout: 100 * time.Millisecond,
		})
		start := time.Now()
		events := collect(s.Search(context.Background(), Query{Text: "x"}))
		if !errors.Is(events["slow"][0].Err, ErrTimeout) {
			t.Errorf("slow err = %v, want ErrTimeout", events["slow"][0].Err)
		}
		if events["fast"][0].Err != nil {
			t.Errorf("fast err = %v", events["fast"][0].Err)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("search took %v", d)
		}
	})

	t.Run("whole search", func(t *testing.T) {
		s := NewSearcher(SearcherOptions{
			Definitions: []*Definition{simpleDef(t, "slow", slow.URL, "")},
			HTTP:        testClient(),
			Search:      config.Search{Timeout: config.Duration(100 * time.Millisecond)},
		})
		events := collect(s.Search(context.Background(), Query{Text: "x"}))
		if !errors.Is(events["slow"][0].Err, ErrTimeout) {
			t.Errorf("err = %v, want ErrTimeout", events["slow"][0].Err)
		}
	})

	t.Run("caller cancels", func(t *testing.T) {
		s := NewSearcher(SearcherOptions{Definitions: []*Definition{simpleDef(t, "slow", slow.URL, "")}, HTTP: testClient()})
		ctx, cancel := context.WithCancel(context.Background())
		ch := s.Search(ctx, Query{Text: "x"})
		cancel()
		events := collect(ch)
		if !errors.Is(events["slow"][0].Err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", events["slow"][0].Err)
		}
	})
}

func TestSearchIMDbRequirement(t *testing.T) {
	srv, rec := serve(t, "application/json", twoRows)
	defs := func() []*Definition {
		return []*Definition{simpleDef(t, "byimdb", srv.URL, ", requires: imdb_id"), simpleDef(t, "plain", srv.URL, "")}
	}
	var lookups atomic.Int32
	lookup := func(_ context.Context, title string, year int, isTV bool) (string, error) {
		lookups.Add(1)
		switch {
		case title == "pioneer one" && year == 2010 && isTV:
			return "tt1748166", nil
		case title == "offline":
			return "", errors.New("lookup failed")
		}
		return "", nil
	}
	parse := func(q string) (string, int, bool) {
		title, _, _ := strings.Cut(q, " s01")
		return strings.TrimSuffix(title, " 2010"), 2010, strings.Contains(q, "s01")
	}

	t.Run("resolved", func(t *testing.T) {
		s := NewSearcher(SearcherOptions{Definitions: defs(), HTTP: testClient(), ParseQuery: parse, LookupIMDb: lookup})
		events := collect(s.Search(context.Background(), Query{Text: "pioneer one 2010 s01"}))
		if ev := events["byimdb"][0]; ev.Err != nil || ev.Note != "" || len(ev.Results) != 1 {
			t.Errorf("byimdb = %+v", ev)
		}
		found := false
		for _, r := range rec.all() {
			found = found || strings.Contains(r, "imdb=tt1748166")
		}
		if !found {
			t.Errorf("requests %q do not carry the resolved id", rec.all())
		}
	})

	t.Run("unresolved", func(t *testing.T) {
		s := NewSearcher(SearcherOptions{Definitions: defs(), HTTP: testClient(), ParseQuery: parse, LookupIMDb: lookup})
		events := collect(s.Search(context.Background(), Query{Text: "nothing known"}))
		ev := events["byimdb"][0]
		if !ev.Done || ev.Err != nil || ev.Note != NoteNoIMDbID || len(ev.Results) != 0 {
			t.Errorf("byimdb = %+v, want a skipped Done event", ev)
		}
		if len(events["plain"][0].Results) != 1 {
			t.Errorf("plain indexer affected: %+v", events["plain"])
		}
	})

	t.Run("lookup error", func(t *testing.T) {
		s := NewSearcher(SearcherOptions{Definitions: defs(), HTTP: testClient(), ParseQuery: parse, LookupIMDb: lookup})
		events := collect(s.Search(context.Background(), Query{Text: "offline"}))
		if ev := events["byimdb"][0]; ev.Note != NoteNoIMDbID || ev.Err != nil {
			t.Errorf("byimdb = %+v", ev)
		}
	})

	t.Run("given in query", func(t *testing.T) {
		before := lookups.Load()
		s := NewSearcher(SearcherOptions{Definitions: defs(), HTTP: testClient(), ParseQuery: parse, LookupIMDb: lookup})
		events := collect(s.Search(context.Background(), Query{Text: "anything", IMDbID: "903747"}))
		if ev := events["byimdb"][0]; ev.Err != nil || ev.Note != "" {
			t.Errorf("byimdb = %+v", ev)
		}
		if lookups.Load() != before {
			t.Error("lookup ran although the query carried an id")
		}
	})

	t.Run("no lookup configured", func(t *testing.T) {
		s := NewSearcher(SearcherOptions{Definitions: defs(), HTTP: testClient()})
		events := collect(s.Search(context.Background(), Query{Text: "x"}))
		if ev := events["byimdb"][0]; ev.Note != NoteNoIMDbID {
			t.Errorf("byimdb = %+v", ev)
		}
	})
}

func TestSearcherResolve(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `<a class="dl" href="magnet:?xt=urn:btih:08ada5a7a6183aae1e09d831df6748d566095a10">m</a>`)
	}))
	defer srv.Close()
	s := NewSearcher(SearcherOptions{Definitions: []*Definition{mustDef(t, htmlDef(srv.URL))}, HTTP: testClient()})
	got, err := s.Resolve(context.Background(), Result{IndexerID: "page", Title: "x", DetailsURL: srv.URL + "/torrent/9"})
	if err != nil || got.InfoHash != "08ada5a7a6183aae1e09d831df6748d566095a10" {
		t.Errorf("Resolve = %+v, %v", got, err)
	}
	if _, err := s.Resolve(context.Background(), Result{IndexerID: "nope"}); err == nil {
		t.Error("want an error for an unknown indexer")
	}
	if _, err := s.Resolve(context.Background(), Result{IndexerID: "page", Title: "x"}); err == nil {
		t.Error("want an error for a result without a details page")
	}
}

// categorisedDef is simpleDef listing the given categories.
func categorisedDef(t *testing.T, id, base, cats string) *Definition {
	t.Helper()
	d := simpleDef(t, id, base, "")
	d.Categories = nil
	for c := range strings.SplitSeq(cats, ",") {
		d.Categories = append(d.Categories, Category(c))
	}
	return d
}

func TestSearchKindSelectsIndexers(t *testing.T) {
	srv, _ := serve(t, "application/json", twoRows)
	defs := func() []*Definition {
		return []*Definition{
			categorisedDef(t, "films", srv.URL, "movies"),
			categorisedDef(t, "series", srv.URL, "tv"),
			categorisedDef(t, "anime", srv.URL, "anime,other"),
			categorisedDef(t, "music", srv.URL, "music"),
			categorisedDef(t, "general", srv.URL, "movies,music,books"),
			categorisedDef(t, "books", srv.URL, "books,software"),
			categorisedDef(t, "everything", srv.URL, "other"),
		}
	}
	tests := []struct {
		kind    config.SearchKind
		ran     []string
		skipped string
	}{
		{config.SearchAll, []string{"anime", "books", "everything", "films", "general", "music", "series"}, ""},
		{"", []string{"anime", "books", "everything", "films", "general", "music", "series"}, ""},
		{config.SearchVideo, []string{"anime", "everything", "films", "general", "series"}, NoteNoVideo},
		{config.SearchMusic, []string{"anime", "everything", "general", "music"}, NoteNoMusic},
	}
	for _, tt := range tests {
		t.Run(string(tt.kind), func(t *testing.T) {
			s := NewSearcher(SearcherOptions{
				Definitions: defs(), HTTP: testClient(),
				Search: config.Search{Timeout: config.Duration(5 * time.Second)},
			})
			events := collect(s.Search(context.Background(), Query{Text: "sintel", Kind: tt.kind}))
			if len(events) != 7 {
				t.Fatalf("events from %d indexers, want all 7: %v", len(events), events)
			}
			var ran []string
			for id, evs := range events {
				last := evs[len(evs)-1]
				if !last.Done {
					t.Errorf("%s: no Done event", id)
					continue
				}
				switch last.Note {
				case "":
					ran = append(ran, id)
				case tt.skipped:
					if len(evs) != 1 || len(last.Results) != 0 {
						t.Errorf("%s: skipped with events %+v", id, evs)
					}
				default:
					t.Errorf("%s: note %q", id, last.Note)
				}
			}
			slices.Sort(ran)
			if !slices.Equal(ran, tt.ran) {
				t.Errorf("ran %v, want %v", ran, tt.ran)
			}
		})
	}
}

func TestMusicSearchLooksNothingUp(t *testing.T) {
	site := newQuerySite(t)
	musicDef := categorisedDef(t, "music", site.URL, "music")
	imdbDef := categorisedDef(t, "imdbmusic", site.URL, "music")
	imdbDef.Search.Requires = RequiresIMDbID
	var parsed, titles, imdb atomic.Int32
	s := NewSearcher(SearcherOptions{
		Definitions: []*Definition{musicDef, imdbDef},
		HTTP:        testClient(),
		Search:      config.Search{Timeout: config.Duration(5 * time.Second)},
		ParseQuery: func(q string) (string, int, bool) {
			parsed.Add(1)
			return q, 0, true
		},
		LookupIMDb: func(context.Context, string, int, bool) (string, error) {
			imdb.Add(1)
			return "tt0000001", nil
		},
		LookupTitles: func(context.Context, string, int) TitleLookup {
			titles.Add(1)
			return TitleLookup{Alternatives: []AltTitle{{Title: "Other"}}}
		},
		ReplaceTitle: replaceTitleForTest,
	})
	var sawTitles bool
	events := map[string][]Event{}
	for ev := range s.Search(context.Background(), Query{Text: "Album S01E02", Kind: config.SearchMusic}) {
		if ev.Titles != nil {
			sawTitles = true
			continue
		}
		events[ev.IndexerID] = append(events[ev.IndexerID], ev)
	}
	if parsed.Load() != 0 || titles.Load() != 0 || imdb.Load() != 0 || sawTitles {
		t.Errorf("music search parsed the query %d times, looked up titles %d and IMDb %d times, titles event %v",
			parsed.Load(), titles.Load(), imdb.Load(), sawTitles)
	}
	if queries, _ := site.seen(); !slices.Equal(queries, []string{"Album S01E02"}) {
		t.Errorf("site saw %v, want the query once as typed", queries)
	}
	if evs := events["imdbmusic"]; len(evs) != 1 || evs[0].Note != NoteNoIMDbID {
		t.Errorf("IMDb indexer events = %+v", evs)
	}
}
