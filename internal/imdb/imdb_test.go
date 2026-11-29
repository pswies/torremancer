package imdb

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/release"
)

// fakeEndpoints serves saved responses keyed by request path and counts
// requests.
type fakeEndpoints struct {
	t      *testing.T
	files  map[string]string // path -> testdata file; missing paths answer 404
	status int               // when set, every request answers this status

	mu   sync.Mutex
	hits map[string]int
}

func (f *fakeEndpoints) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.hits[r.URL.EscapedPath()]++
	f.mu.Unlock()
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	file, ok := f.files[r.URL.EscapedPath()]
	if !ok {
		http.NotFound(w, r)
		return
	}
	data, err := os.ReadFile("testdata/" + file)
	if err != nil {
		f.t.Error(err)
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func (f *fakeEndpoints) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits[path]
}

func newResolver(t *testing.T, f *fakeEndpoints) *Resolver {
	t.Helper()
	f.t = t
	f.hits = map[string]int{}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	client := httpx.New(httpx.Options{Timeout: 5 * time.Second, RetryDelay: time.Millisecond})
	return NewWithEndpoints(client, srv.URL+"/sg", srv.URL+"/cm")
}

var savedResponses = map[string]string{
	"/sg/p/pioneer%20one.json":                             "suggestion_pioneer_one.json",
	"/sg/s/sintel.json":                                    "suggestion_sintel.json",
	"/cm/catalog/series/top/search=pioneer%20one.json":     "cinemeta_series_pioneer_one.json",
	"/cm/catalog/movie/top/search=big%20buck%20bunny.json": "cinemeta_movie_big_buck_bunny.json",
}

func TestResolve(t *testing.T) {
	tests := []struct {
		name  string
		title string
		year  int
		kind  release.Kind
		want  string
	}{
		{"series by title", "Pioneer One", 0, release.KindEpisode, "tt1748166"},
		{"season pack counts as series", "pioneer one", 2010, release.KindSeasonPack, "tt1748166"},
		{"unknown kind takes either", "Pioneer.One", 0, release.KindOther, "tt1748166"},
		{"year within one", "Pioneer One", 2011, release.KindEpisode, "tt1748166"},
		{"short counts as movie", "Sintel", 2010, release.KindMovie, "tt1727587"},
		{"diacritics and case ignored", "SÍNTEL", 0, release.KindMovie, "tt1727587"},
		{"no match", "Big Buck Bunny", 2008, release.KindMovie, ""},
		{"empty title", "  ", 0, release.KindMovie, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newResolver(t, &fakeEndpoints{files: savedResponses})
			got, err := r.Resolve(context.Background(), tt.title, tt.year, tt.kind)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if got != tt.want {
				t.Errorf("Resolve(%q, %d, %v) = %q, want %q", tt.title, tt.year, tt.kind, got, tt.want)
			}
		})
	}
}

func TestResolveRejectsWrongYearAndKind(t *testing.T) {
	r := newResolver(t, &fakeEndpoints{files: savedResponses})
	for _, c := range []struct {
		year int
		kind release.Kind
	}{
		{2013, release.KindEpisode}, // off by more than one year
		{0, release.KindMovie},      // a series, not a movie
	} {
		got, err := r.Resolve(context.Background(), "Pioneer One", c.year, c.kind)
		if err != nil || got != "" {
			t.Errorf("Resolve(year %d, %v) = %q, %v; want no match", c.year, c.kind, got, err)
		}
	}
}

func TestResolveFallsBackToCinemeta(t *testing.T) {
	files := map[string]string{
		"/cm/catalog/series/top/search=pioneer%20one.json": "cinemeta_series_pioneer_one.json",
	}
	f := &fakeEndpoints{files: files}
	r := newResolver(t, f)
	got, err := r.Resolve(context.Background(), "Pioneer One", 2010, release.KindEpisode)
	if err != nil || got != "tt1748166" {
		t.Fatalf("Resolve = %q, %v; want tt1748166 from Cinemeta", got, err)
	}
	if f.count("/sg/p/pioneer%20one.json") != 1 {
		t.Errorf("suggestion endpoint not tried first")
	}
}

func TestResolveCachesAnswersIncludingMisses(t *testing.T) {
	f := &fakeEndpoints{files: savedResponses}
	r := newResolver(t, f)
	ctx := context.Background()
	for range 3 {
		if got, _ := r.Resolve(ctx, "Sintel", 2010, release.KindMovie); got != "tt1727587" {
			t.Fatalf("got %q", got)
		}
		if got, _ := r.Resolve(ctx, "Big Buck Bunny", 2008, release.KindMovie); got != "" {
			t.Fatalf("got %q", got)
		}
	}
	if n := f.count("/sg/s/sintel.json"); n != 1 {
		t.Errorf("sintel suggestions fetched %d times, want 1", n)
	}
	if n := f.count("/cm/catalog/movie/top/search=big%20buck%20bunny.json"); n != 1 {
		t.Errorf("negative answer fetched %d times, want 1", n)
	}
}

func TestResolveReportsErrorsWithoutCaching(t *testing.T) {
	f := &fakeEndpoints{status: http.StatusServiceUnavailable}
	r := newResolver(t, f)
	if _, err := r.Resolve(context.Background(), "Sintel", 0, release.KindMovie); err == nil {
		t.Fatal("want an error when both endpoints fail")
	}
	f.status = 0
	f.files = savedResponses
	got, err := r.Resolve(context.Background(), "Sintel", 0, release.KindMovie)
	if err != nil || got != "tt1727587" {
		t.Errorf("after recovery Resolve = %q, %v; want tt1727587", got, err)
	}
}

func TestNormalise(t *testing.T) {
	for in, want := range map[string]string{
		"Fantômas":                   "fantomas",
		"Dr. Jekyll & Mr. Hyde":      "dr jekyll and mr hyde",
		"  Caminandes: Llama-Drama ": "caminandes llama drama",
		"Pioneer.One":                "pioneer one",
	} {
		if got := normalise(in); got != want {
			t.Errorf("normalise(%q) = %q, want %q", in, got, want)
		}
	}
}
