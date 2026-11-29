package indexer

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/httpx"
)

var update = flag.Bool("update", false, "rewrite testdata/<id>/expected.json from the current output")

// fixtureExpect is the content of testdata/<id>/expected.json.
type fixtureExpect struct {
	// Request is the search request the definition sends for its test
	// query: method, path and query string, then the body if any.
	Request  string          `json:"request"`
	Rows     int             `json:"rows"`
	Dropped  int             `json:"dropped"`
	Skipped  int             `json:"skipped"`
	Filtered int             `json:"filtered"`
	Results  []fixtureResult `json:"results"`
	// Resolved is the first result after the detail step, for definitions
	// with a detail.html fixture.
	Resolved *fixtureResult `json:"resolved,omitempty"`
}

type fixtureResult struct {
	Title      string `json:"title"`
	InfoHash   string `json:"infohash,omitempty"`
	Magnet     string `json:"magnet,omitempty"`
	TorrentURL string `json:"torrent_url,omitempty"`
	DetailsURL string `json:"details_url,omitempty"`
	Size       int64  `json:"size"`
	Seeders    int    `json:"seeders"`
	Leechers   int    `json:"leechers"`
	Published  string `json:"published,omitempty"`
	Category   string `json:"category"`
	IMDbID     string `json:"imdb_id,omitempty"`
	Trusted    bool   `json:"trusted,omitempty"`
}

// serverPlaceholder replaces the test server's address in URLs, which
// changes on every run.
const serverPlaceholder = "http://fixture.test"

func toFixture(r *Result, server string) fixtureResult {
	fix := func(s string) string { return strings.ReplaceAll(s, server, serverPlaceholder) }
	f := fixtureResult{
		Title: r.Title, InfoHash: r.InfoHash, Magnet: r.Magnet, TorrentURL: fix(r.TorrentURL),
		DetailsURL: fix(r.DetailsURL), Size: r.Size, Seeders: r.Seeders, Leechers: r.Leechers,
		Category: string(r.Category), IMDbID: r.IMDbID, Trusted: r.Trusted,
	}
	if !r.Published.IsZero() {
		f.Published = r.Published.Format(time.RFC3339)
	}
	return f
}

// fixtureServer answers the first request with the search response and
// later ones with the details page.
type fixtureServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []string
}

func newFixtureServer(t *testing.T, response, detail string) *fixtureServer {
	t.Helper()
	fs := &fixtureServer{}
	fs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fs.mu.Lock()
		n := len(fs.requests)
		req := r.Method + " " + r.URL.RequestURI()
		if len(body) > 0 {
			req += " " + string(body)
		}
		fs.requests = append(fs.requests, req)
		fs.mu.Unlock()
		file := response
		if n > 0 && detail != "" {
			file = detail
		}
		data, err := os.ReadFile(file)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", contentTypeFor(file))
		_, _ = w.Write(data)
	}))
	t.Cleanup(fs.Close)
	return fs
}

func contentTypeFor(file string) string {
	switch filepath.Ext(file) {
	case ".json":
		return "application/json"
	case ".xml":
		return "application/xml"
	}
	return "text/html"
}

// pointAt returns a copy of def whose only mirror is the server, keeping
// the path of the first real mirror.
func pointAt(t *testing.T, def *Definition, server string) *Definition {
	t.Helper()
	cp := *def
	u, err := url.Parse(def.BaseURLs[0])
	if err != nil {
		t.Fatal(err)
	}
	cp.BaseURLs = []string{server + u.Path}
	return &cp
}

func testClient() *httpx.Client {
	return httpx.New(httpx.Options{Timeout: 5 * time.Second, RetryDelay: time.Millisecond})
}

func findFile(t *testing.T, dir, base string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, base+".*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 {
		return ""
	}
	return matches[0]
}

func TestEmbeddedDefinitionsAgainstFixtures(t *testing.T) {
	defs, problems := Load("")
	for _, p := range problems {
		t.Errorf("load problem: %v", p)
	}
	for _, def := range defs {
		t.Run(def.ID, func(t *testing.T) {
			dir := filepath.Join("testdata", def.ID)
			response := findFile(t, dir, "response")
			if response == "" {
				t.Fatalf("want exactly one %s/response.* fixture", dir)
			}
			detail := findFile(t, dir, "detail")
			srv := newFixtureServer(t, response, detail)
			eng := NewEngine(testClient())

			res, err := eng.Fetch(context.Background(), pointAt(t, def, srv.URL), Query{Text: def.Test.Query, IMDbID: def.Test.IMDbID})
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			got := fixtureExpect{
				Request: srv.requests[0], Rows: res.Rows, Dropped: res.Dropped, Skipped: res.Skipped,
				Filtered: res.Filtered, Results: []fixtureResult{},
			}
			for i := range res.Results {
				got.Results = append(got.Results, toFixture(&res.Results[i], srv.URL))
			}
			if detail != "" && len(res.Results) > 0 {
				first := res.Results[0]
				first.DetailsURL = srv.URL + "/details"
				resolved, err := eng.Resolve(context.Background(), def, first)
				if err != nil {
					t.Fatalf("Resolve: %v", err)
				}
				f := toFixture(&resolved, srv.URL)
				got.Resolved = &f
			}
			if len(got.Results) == 0 {
				t.Errorf("fixture yields no results")
			}
			compareFixture(t, filepath.Join(dir, "expected.json"), &got)
		})
	}
}

func compareFixture(t *testing.T, path string, got *fixtureExpect) {
	t.Helper()
	if *update {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(got); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test -run TestEmbeddedDefinitionsAgainstFixtures -update to create it)", err)
	}
	var want fixtureExpect
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&want); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if got.Request != want.Request {
		t.Errorf("request = %q, want %q", got.Request, want.Request)
	}
	if got.Rows != want.Rows || got.Dropped != want.Dropped || got.Skipped != want.Skipped || got.Filtered != want.Filtered {
		t.Errorf("rows/dropped/skipped/filtered = %d/%d/%d/%d, want %d/%d/%d/%d",
			got.Rows, got.Dropped, got.Skipped, got.Filtered, want.Rows, want.Dropped, want.Skipped, want.Filtered)
	}
	if len(got.Results) != len(want.Results) {
		t.Errorf("got %d results, want %d", len(got.Results), len(want.Results))
	}
	for i := range min(len(got.Results), len(want.Results)) {
		compareResult(t, "result "+strconv.Itoa(i), &got.Results[i], &want.Results[i])
	}
	switch {
	case (got.Resolved == nil) != (want.Resolved == nil):
		t.Errorf("resolved = %v, want %v", got.Resolved, want.Resolved)
	case got.Resolved != nil:
		compareResult(t, "resolved", got.Resolved, want.Resolved)
	}
}

func compareResult(t *testing.T, label string, got, want *fixtureResult) {
	t.Helper()
	check := func(field string, g, w any) {
		if g != w {
			t.Errorf("%s %s = %v, want %v", label, field, g, w)
		}
	}
	check("title", got.Title, want.Title)
	check("infohash", got.InfoHash, want.InfoHash)
	check("magnet", got.Magnet, want.Magnet)
	check("torrent_url", got.TorrentURL, want.TorrentURL)
	check("details_url", got.DetailsURL, want.DetailsURL)
	check("size", got.Size, want.Size)
	check("seeders", got.Seeders, want.Seeders)
	check("leechers", got.Leechers, want.Leechers)
	check("published", got.Published, want.Published)
	check("category", got.Category, want.Category)
	check("imdb_id", got.IMDbID, want.IMDbID)
	check("trusted", got.Trusted, want.Trusted)
}

// TestFixtureDirsMatchDefinitions catches a fixture left behind after its
// definition was renamed or removed.
func TestFixtureDirsMatchDefinitions(t *testing.T) {
	defs, _ := Load("")
	ids := map[string]bool{}
	for _, d := range defs {
		ids[d.ID] = true
	}
	entries, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), "_") && !ids[e.Name()] {
			t.Errorf("testdata/%s has no embedded definition", e.Name())
		}
	}
}
