package titles

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
)

// fakeSites answers every request without a network, as respond says, and
// records the requested URLs. Hosts keep their real names, so tests see
// what a definition would ask for.
type fakeSites struct {
	mu       sync.Mutex
	requests []*url.URL
	respond  func(u *url.URL) (status int, body string)
}

func (f *fakeSites) RoundTrip(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req.URL)
	f.mu.Unlock()
	status, body := f.respond(req.URL)
	return &http.Response{
		StatusCode:    status,
		Header:        http.Header{"Content-Type": []string{"application/json"}},
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}, nil
}

func (f *fakeSites) urls() []*url.URL {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*url.URL(nil), f.requests...)
}

// serveFile answers every request with one file.
func serveFile(t *testing.T, path string) *fakeSites {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return &fakeSites{respond: func(*url.URL) (int, string) { return http.StatusOK, string(data) }}
}

// serveBody answers every request with body.
func serveBody(body string) *fakeSites {
	return &fakeSites{respond: func(*url.URL) (int, string) { return http.StatusOK, body }}
}

func testClient(rt http.RoundTripper) *httpx.Client {
	return httpx.New(httpx.Options{Transport: rt, RetryDelay: time.Millisecond, Timeout: 2 * time.Second})
}

// builtin returns the embedded definition with this id.
func builtin(t *testing.T, id string) *Definition {
	t.Helper()
	defs, problems := Load("")
	if len(problems) > 0 {
		t.Fatalf("embedded definitions: %v", problems)
	}
	for _, d := range defs {
		if d.ID == id {
			return d
		}
	}
	t.Fatalf("no embedded definition %q", id)
	return nil
}

func mustDef(t *testing.T, yaml string) *Definition {
	t.Helper()
	d, err := ParseDefinition([]byte(yaml))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// testDef is a JSON source reading rows from "rows". extra adds fields.
func testDef(t *testing.T, id string, order int, extraFields string) *Definition {
	t.Helper()
	return mustDef(t, `
id: `+id+`
name: `+id+`
kind: json
order: `+strconv.Itoa(order)+`
base_urls: [https://`+id+`.example]
search: {path: /s, query: {q: "{{query}}"}}
results:
  rows: rows
  fields:
    title: {from: t}
    year: {from: y}
    imdb_id: {from: id}`+extraFields+`
test: {query: x, expect: y}
`)
}

func newResolver(t *testing.T, rt http.RoundTripper, langs []string, defs ...*Definition) *Resolver {
	t.Helper()
	return New(Options{Definitions: defs, HTTP: testClient(rt), Languages: langs})
}

func titlesOf(l indexer.TitleLookup) []string {
	out := []string{}
	for _, a := range l.Alternatives {
		out = append(out, a.Title)
	}
	return out
}

func fixture(id, name string) string {
	return filepath.Join("testdata", id, name+".json")
}

// sourceLookup asks one source alone in lang, with its own acceptance
// rules but without those that weigh several sources against each other.
func sourceLookup(t *testing.T, site *fakeSites, def *Definition, lang, title string, year int) indexer.TitleLookup {
	t.Helper()
	r := newResolver(t, site, nil)
	rep, acc := r.ask(context.Background(), def, lang, title, release.NormaliseTitle(title), year)
	out := merge([]accepted{acc}, false)
	out.Sources = []indexer.TitleSourceReport{rep}
	return out
}

func lookup(r *Resolver, title string, year int) indexer.TitleLookup {
	return r.Lookup(context.Background(), title, year)
}
