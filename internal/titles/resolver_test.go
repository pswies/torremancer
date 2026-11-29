package titles

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/pswies/torremancer/internal/indexer"
)

// TestBuiltinDefinitions runs each built-in definition against a recorded
// answer for a translated title and for the control query "night of the
// living dead", which is already the common title and must give no
// alternative.
func TestBuiltinDefinitions(t *testing.T) {
	tests := []struct {
		id, file, query string
		want            []string
		verified        bool
		imdbID          string
		year            int
		kind            indexer.Category
		// request is part of the URL the definition must ask for.
		request string
	}{
		{
			id: "imdb", file: "translated", query: "noc zywych trupow", want: []string{"Night of the Living Dead"},
			imdbID: "tt0063350", year: 1968, kind: indexer.CategoryMovies, request: "v3.sg.media-imdb.com/suggestion/x/noc%20zywych%20trupow.json",
		},
		{id: "imdb", file: "control", query: "night of the living dead", want: []string{}},
		{
			id: "cinemeta-movies", file: "translated", query: "noc żywych trupów", want: []string{"Night of the Living Dead"},
			imdbID: "tt0063350", year: 1968, kind: indexer.CategoryMovies, request: "/catalog/movie/top/search=noc%20%C5%BCywych%20trup%C3%B3w.json",
		},
		{id: "cinemeta-movies", file: "control", query: "night of the living dead", want: []string{}},
		{
			id: "cinemeta-series", file: "translated", query: "El Llanero Solitario", want: []string{"The Lone Ranger"},
			imdbID: "tt0041038", year: 1949, kind: indexer.CategoryTV, request: "/catalog/series/top/search=El%20Llanero%20Solitario.json",
		},
		{id: "cinemeta-series", file: "control", query: "night of the living dead", want: []string{}},
		{
			id: "wikidata", file: "translated", query: "noc żywych trupów", want: []string{"Night of the Living Dead"}, verified: true,
			year: 1968, kind: indexer.CategoryMovies, request: "www.wikidata.org/w/api.php?",
		},
		{
			id: "wikidata", file: "novel", query: "Zaginiony świat", want: []string{"The Lost World"}, verified: true,
			year: 1925, kind: indexer.CategoryMovies,
		},
		{id: "wikidata", file: "control", query: "night of the living dead", want: []string{}},
		{
			id: "wikipedia", file: "translated", query: "Nosferatu – symfonia grozy", want: []string{"Nosferatu"},
			verified: true, request: "pl.wikipedia.org/w/api.php?",
		},
		{id: "wikipedia", file: "disambiguated", query: "Doktor Jekyll i pan Hyde", want: []string{"Strange Case of Dr Jekyll and Mr Hyde", "Dr. Jekyll and Mr. Hyde"}, verified: true},
		{id: "wikipedia", file: "control", query: "night of the living dead", want: []string{}},
		{
			id: "kitsu", file: "translated", query: "Kumo to Tulip", want: []string{"The Spider and the Tulip"}, verified: true,
			year: 1943, kind: indexer.CategoryAnime, request: "kitsu.io/api/edge/anime?",
		},
		{id: "kitsu", file: "control", query: "night of the living dead", want: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.id+"/"+tt.file, func(t *testing.T) {
			site := serveFile(t, fixture(tt.id, tt.file))
			def := builtin(t, tt.id)
			lang := ""
			if def.PerLanguage() {
				lang = "pl"
			}
			got := sourceLookup(t, site, def, lang, tt.query, 0)
			if titles := titlesOf(got); !slices.Equal(titles, tt.want) {
				t.Fatalf("alternatives = %q, want %q (sources %+v)", titles, tt.want, got.Sources)
			}
			for _, rep := range got.Sources {
				if rep.Err != nil {
					t.Errorf("source %s failed: %v", rep.ID, rep.Err)
				}
			}
			if len(tt.want) > 0 {
				a := got.Alternatives[0]
				if a.Verified != tt.verified || a.IMDbID != tt.imdbID || a.Year != tt.year || a.Kind != tt.kind {
					t.Errorf("first alternative = %+v, want verified %v, id %q, year %d, kind %q", a, tt.verified, tt.imdbID, tt.year, tt.kind)
				}
			}
			if tt.request != "" {
				reqs := site.urls()
				if len(reqs) != 1 || !strings.Contains(reqs[0].String(), tt.request) {
					t.Errorf("requests = %v, want one containing %q", reqs, tt.request)
				}
			}
		})
	}
}

func TestBuiltinTestQueriesExpectTheirTitle(t *testing.T) {
	defs, _ := Load("")
	files := map[string]string{
		"imdb": "translated", "cinemeta-movies": "translated", "cinemeta-series": "translated",
		"wikidata": "translated", "wikipedia": "translated", "kitsu": "translated",
	}
	for _, d := range defs {
		file, ok := files[d.ID]
		if !ok {
			t.Errorf("no fixture for built-in definition %s", d.ID)
			continue
		}
		r := newResolver(t, serveFile(t, fixture(d.ID, file)), nil)
		rep, alts := r.Check(context.Background(), d)
		if rep.Err != nil || !slices.ContainsFunc(alts, func(a indexer.AltTitle) bool { return a.Title == d.Test.Expect }) {
			t.Errorf("%s: check of %q gave %+v, %v; want %q", d.ID, d.Test.Query, alts, rep.Err, d.Test.Expect)
		}
	}
}

func TestQueryTitleItselfGivesItsIMDbIDButNoAlternative(t *testing.T) {
	site := serveFile(t, fixture("imdb", "control"))
	got := sourceLookup(t, site, builtin(t, "imdb"), "", "Night of the Living Dead", 0)
	if len(got.Alternatives) != 0 || got.IMDbID != "tt0063350" {
		t.Errorf("got %+v, want no alternative and id tt0063350", got)
	}
}

func TestComparisonIgnoresCaseDiacriticsAndPunctuation(t *testing.T) {
	def := testDef(t, "src", 10, "\n    matched: {from: m}")
	site := serveBody(`{"rows":[{"t":"Lodz Story","m":"ŁÓDŹ:  opowieść!"}]}`)
	got := lookup(newResolver(t, site, nil, def), "lodz opowiesc", 0)
	if titles := titlesOf(got); !slices.Equal(titles, []string{"Lodz Story"}) || !got.Alternatives[0].Verified {
		t.Errorf("alternatives = %+v, want verified Lodz Story", got.Alternatives)
	}
}

func TestVerifiedCandidateFromAnyRow(t *testing.T) {
	def := testDef(t, "src", 10, "\n    matched: {from: m}")
	site := serveBody(`{"rows":[
		{"t":"Something Else","m":"inne coś"},
		{"t":"The Real One","m":["foo","Prawdziwy"]}]}`)
	got := lookup(newResolver(t, site, nil, def), "prawdziwy", 0)
	if titles := titlesOf(got); !slices.Equal(titles, []string{"The Real One"}) {
		t.Errorf("alternatives = %q, want [The Real One]", titles)
	}
}

func TestSourceWithMatchedFieldNeedsAMatch(t *testing.T) {
	def := testDef(t, "src", 10, "\n    matched: {from: m}")
	site := serveBody(`{"rows":[{"t":"Ranked First","m":"not the query"},{"t":"No Labels"}]}`)
	if got := lookup(newResolver(t, site, nil, def), "prawdziwy", 0); len(got.Alternatives) != 0 {
		t.Errorf("alternatives = %+v, want none", got.Alternatives)
	}
}

func TestUnverifiedSourceCountsOnlyItsFirstRow(t *testing.T) {
	def := testDef(t, "src", 10, "")
	site := serveBody(`{"rows":[{"t":"First"},{"t":"Second"}]}`)
	if got := titlesOf(sourceLookup(t, site, def, "", "pierwszy", 0)); !slices.Equal(got, []string{"First"}) {
		t.Errorf("alternatives = %q, want [First]", got)
	}
	// A first row of the wrong year does not let the second one count.
	site = serveBody(`{"rows":[{"t":"First","y":1990},{"t":"Second","y":1968}]}`)
	if got := sourceLookup(t, site, def, "", "pierwszy", 2025); len(got.Alternatives) != 0 {
		t.Errorf("alternatives = %+v, want none", got.Alternatives)
	}
}

func TestUnverifiedTitleSharingAQueryWordIsRejected(t *testing.T) {
	def := testDef(t, "src", 10, "")
	for _, tt := range []struct{ query, first string }{
		{"nine inch nails", "Nine Inch Nails: The Slip"},
		{"ubuntu 24.04", "Ubuntu 14.04: Everyday Usage"},
		{"linux mint", "Mint Condition"},
	} {
		site := serveBody(`{"rows":[{"t":"` + tt.first + `"},{"t":"Something"}]}`)
		if got := sourceLookup(t, site, def, "", tt.query, 0); len(got.Alternatives) != 0 {
			t.Errorf("%q: alternatives = %+v, want none", tt.query, got.Alternatives)
		}
	}
	// Stop words alone do not count.
	site := serveBody(`{"rows":[{"t":"The Slip"}]}`)
	if got := titlesOf(sourceLookup(t, site, def, "", "the nine inch nails", 0)); !slices.Equal(got, []string{"The Slip"}) {
		t.Errorf("alternatives = %q, want [The Slip]", got)
	}
}

func TestYearMustBeWithinOne(t *testing.T) {
	def := testDef(t, "src", 10, "\n    matched: {from: m}")
	site := serveBody(`{"rows":[
		{"t":"Too Old","m":"tytuł","y":2020},
		{"t":"Close Enough","m":"tytuł","y":2024},
		{"t":"Year Unknown","m":"tytuł"}]}`)
	r := newResolver(t, site, nil, def)
	if got := titlesOf(lookup(r, "tytuł", 2025)); !slices.Equal(got, []string{"Close Enough", "Year Unknown"}) {
		t.Errorf("with year: %q", got)
	}
	if got := titlesOf(lookup(r, "tytuł", 0)); !slices.Equal(got, []string{"Too Old", "Close Enough", "Year Unknown"}) {
		t.Errorf("without year: %q", got)
	}
}

func TestRowsWithoutTitleOrKindAreDropped(t *testing.T) {
	def := testDef(t, "src", 10, "\n    kind: {from: k, map: {movie: movies}}")
	site := serveBody(`{"rows":[{"k":"movie"},{"t":"A Person"},{"t":"The Film","k":"movie"}]}`)
	if got := titlesOf(sourceLookup(t, site, def, "", "kino", 0)); !slices.Equal(got, []string{"The Film"}) {
		t.Errorf("alternatives = %q, want [The Film]", got)
	}
}

func TestRankOrdersRows(t *testing.T) {
	def := testDef(t, "src", 10, "\n    rank: {from: r}")
	site := serveBody(`{"rows":[{"t":"Third","r":3},{"t":"First","r":1},{"t":"Second","r":2}]}`)
	if got := titlesOf(sourceLookup(t, site, def, "", "pierwszy", 0)); !slices.Equal(got, []string{"First"}) {
		t.Errorf("alternatives = %q, want [First]", got)
	}
}

func TestSeveralTitlesPerRow(t *testing.T) {
	def := testDef(t, "src", 10, "\n    matched: {from: \"[t,m]\"}")
	def.Results.Fields[FieldTitle] = indexer.FieldRule{From: "t"}
	site := serveBody(`{"rows":[{"t":["English","Romaji"],"m":"Kanji"}]}`)
	if got := titlesOf(lookup(newResolver(t, site, nil, def), "romaji", 0)); !slices.Equal(got, []string{"English"}) {
		t.Errorf("alternatives = %q, want [English]", got)
	}
}

// sitesByHost answers each host with its own body.
func sitesByHost(bodies map[string]string) *fakeSites {
	return &fakeSites{respond: func(u *url.URL) (int, string) {
		if b, ok := bodies[u.Hostname()]; ok {
			return http.StatusOK, b
		}
		return http.StatusNotFound, ""
	}}
}

func TestMergeAcrossSources(t *testing.T) {
	first := testDef(t, "first", 10, "\n    kind: {from: k, map: {movie: movies}, default: other}")
	second := testDef(t, "second", 20, "\n    matched: {from: m}")
	site := sitesByHost(map[string]string{
		"first.example":  `{"rows":[{"t":"night of the living dead","id":"tt0063350","k":"movie"}]}`,
		"second.example": `{"rows":[{"t":"Night of the Living Dead!","m":"noc żywych trupów","y":1968},{"t":"Other Verified","m":"noc żywych trupów"}]}`,
	})
	got := lookup(newResolver(t, site, nil, second, first), "noc żywych trupów", 0)
	if len(got.Alternatives) != 1 {
		t.Fatalf("alternatives = %+v, want 1: the title of one source drops beside the title of two", got.Alternatives)
	}
	a := got.Alternatives[0]
	if a.Title != "Night of the Living Dead!" || !a.Verified || a.IMDbID != "tt0063350" || a.Year != 1968 ||
		a.Kind != indexer.CategoryMovies || !slices.Equal(a.Sources, []string{"second", "first"}) {
		t.Errorf("merged alternative = %+v", a)
	}
}

func TestVerifiedComeFirstAndUnverifiedAreDroppedBesideThem(t *testing.T) {
	unverified := testDef(t, "ranked", 10, "")
	verified := testDef(t, "matching", 20, "\n    matched: {from: m}")
	site := sitesByHost(map[string]string{
		"ranked.example":   `{"rows":[{"t":"Night Harbor"}]}`,
		"matching.example": `{"rows":[{"t":"The Lost World","m":"Zaginiony świat"}]}`,
	})
	got := lookup(newResolver(t, site, nil, unverified, verified), "Zaginiony świat", 0)
	if titles := titlesOf(got); !slices.Equal(titles, []string{"The Lost World"}) {
		t.Errorf("alternatives = %q", titles)
	}
}

func TestUnverifiedTitleNeedsTwoSources(t *testing.T) {
	one := testDef(t, "one", 10, "")
	two := testDef(t, "two", 20, "")
	site := sitesByHost(map[string]string{
		"one.example": `{"rows":[{"t":"Night of the Living Dead"}]}`,
		"two.example": `{"rows":[{"t":"night of the living dead"}]}`,
	})
	got := lookup(newResolver(t, site, nil, one, two), "noc żywych trupów", 0)
	if titles := titlesOf(got); !slices.Equal(titles, []string{"Night of the Living Dead"}) || got.Alternatives[0].Verified {
		t.Errorf("alternatives = %+v", got.Alternatives)
	}
	site = sitesByHost(map[string]string{
		"one.example": `{"rows":[{"t":"Night of the Living Dead"}]}`,
		"two.example": `{"rows":[{"t":"Something Else"}]}`,
	})
	if got := lookup(newResolver(t, site, nil, one, two), "noc żywych trupów", 0); len(got.Alternatives) != 0 {
		t.Errorf("alternatives without agreement = %+v", got.Alternatives)
	}
}

func TestOneSourceInSeveralLanguagesCountsOnce(t *testing.T) {
	if n := sourceCount(indexer.AltTitle{Sources: []string{"wikipedia (pl)", "wikipedia (de)"}}); n != 1 {
		t.Errorf("sourceCount = %d", n)
	}
}

func TestAtMostThreeAlternatives(t *testing.T) {
	def := testDef(t, "src", 10, "\n    matched: {from: m}")
	site := serveBody(`{"rows":[{"t":"Ab","m":"q"},{"t":"Bc","m":"q"},{"t":"Cd","m":"q"},{"t":"De","m":"q"}]}`)
	if got := titlesOf(lookup(newResolver(t, site, nil, def), "q", 0)); !slices.Equal(got, []string{"Ab", "Bc", "Cd"}) {
		t.Errorf("alternatives = %q", got)
	}
}

func TestFailingSourceIsReportedNotFatal(t *testing.T) {
	good := testDef(t, "good", 10, "")
	bad := testDef(t, "bad", 20, "")
	limited := testDef(t, "limited", 30, "")
	site := &fakeSites{respond: func(u *url.URL) (int, string) {
		switch u.Hostname() {
		case "good.example":
			return http.StatusOK, `{"rows":[{"t":"Night of the Living Dead"}]}`
		case "limited.example":
			return http.StatusTooManyRequests, ""
		}
		return http.StatusOK, "not json"
	}}
	got := lookup(newResolver(t, site, nil, good, bad, limited), "noc żywych trupów", 0)
	errs := map[string]error{}
	for _, rep := range got.Sources {
		errs[rep.ID] = rep.Err
	}
	if errs["good"] != nil || errs["bad"] == nil || !errors.Is(errs["limited"], ErrRateLimited) {
		t.Errorf("source errors = %v", errs)
	}
}

func TestDisabledSourceIsNotAsked(t *testing.T) {
	def := testDef(t, "src", 10, "")
	def.Enabled = false
	site := serveBody(`{"rows":[{"t":"X"}]}`)
	lookup(newResolver(t, site, nil, def), "q", 0)
	if n := len(site.urls()); n != 0 {
		t.Errorf("%d requests to a disabled source", n)
	}
}

func TestLangPlaceholderRunsOncePerLanguage(t *testing.T) {
	site := serveFile(t, fixture("wikipedia", "control"))
	r := newResolver(t, site, []string{"pl", "pt-BR", "en", "pt", "x1"}, builtin(t, "wikipedia"))
	got := lookup(r, "night of the living dead", 0)
	var hosts []string
	for _, u := range site.urls() {
		hosts = append(hosts, u.Host)
	}
	slices.Sort(hosts)
	if !slices.Equal(hosts, []string{"pl.wikipedia.org", "pt.wikipedia.org"}) {
		t.Errorf("hosts = %v, want pl and pt (en is skipped)", hosts)
	}
	if len(got.Sources) != 2 || got.Sources[0].Language != "pl" || got.Sources[1].Language != "pt" {
		t.Errorf("reports = %+v", got.Sources)
	}

	site = serveFile(t, fixture("wikipedia", "control"))
	lookup(newResolver(t, site, []string{"en"}, builtin(t, "wikipedia")), "night of the living dead", 0)
	if n := len(site.urls()); n != 0 {
		t.Errorf("%d requests with no language left", n)
	}
}

func TestLanguages(t *testing.T) {
	got := Languages([]string{"PL", "pt-br", "pt_PT", "en", "pl", "x1", "", "fil"})
	if want := []string{"pl", "pt", "en", "fil"}; !slices.Equal(got, want) {
		t.Errorf("Languages = %q, want %q", got, want)
	}
}

func TestInvalidLanguageNeverReachesTheHost(t *testing.T) {
	site := serveBody(`{}`)
	r := newResolver(t, site, nil)
	rep, _ := r.ask(context.Background(), builtin(t, "wikipedia"), "evil.example/x", "q", "q", 0)
	if rep.Err == nil || len(site.urls()) != 0 {
		t.Errorf("err = %v, requests = %v", rep.Err, site.urls())
	}
}

func TestSetLanguages(t *testing.T) {
	site := serveFile(t, fixture("wikipedia", "control"))
	r := newResolver(t, site, []string{"en"}, builtin(t, "wikipedia"))
	r.SetLanguages([]string{"de"})
	lookup(r, "night of the living dead", 0)
	if u := site.urls(); len(u) != 1 || u[0].Host != "de.wikipedia.org" {
		t.Errorf("requests = %v", u)
	}
}
