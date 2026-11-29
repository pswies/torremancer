package indexer

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/pswies/torremancer/internal/httpx"
)

func TestFetchPageValueLists(t *testing.T) {
	cases := []struct {
		kind   Kind
		ctype  string
		body   string
		rows   string
		fields map[string]FieldRule
		want   map[string][]string
	}{
		{
			KindJSON, "application/json", `{"r":[{"a":"One","b":["Two",["Three","One"],null,4]}]}`, "r",
			map[string]FieldRule{"x": {From: "[a,b]", Regex: `^(\w+)`}, "y": {From: "missing", Default: "d"}},
			map[string][]string{"x": {"One", "Two", "Three", "4"}, "y": {"d"}},
		},
		{
			KindHTML, "text/html", `<ul><li><b>One</b><b> Two </b><b></b></li></ul>`, "li",
			map[string]FieldRule{"x": {From: "b"}},
			map[string][]string{"x": {"One", "Two"}},
		},
		{
			KindRSS, "application/rss+xml", `<rss><channel><item><t>One</t><g><t>Two</t></g></item></channel></rss>`, "",
			map[string]FieldRule{"x": {From: "t"}},
			map[string][]string{"x": {"One", "Two"}},
		},
	}
	for _, c := range cases {
		srv, _ := serve(t, c.ctype, c.body)
		res := &ResultsSpec{Rows: c.rows, Fields: c.fields}
		schema := FieldSchema{Names: []string{"x", "y"}}
		if errs := res.Validate("results", c.kind, schema); len(errs) > 0 {
			t.Fatal(errs)
		}
		req := &RequestSpec{Method: "GET", Path: "/{{query}}"}
		page, err := NewEngine(testClient()).FetchPage(context.Background(), c.kind, []string{srv.URL}, req, res, map[string]string{"query": "q"})
		if err != nil || page.Len() != 1 {
			t.Fatalf("%s: page %+v, %v", c.kind, page, err)
		}
		if got := page.ValueLists(0, res.Fields); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: ValueLists = %q, want %q", c.kind, got, c.want)
		}
	}
}

func TestBaseURLPlaceholders(t *testing.T) {
	urls := []string{"https://{{lang}}.example.org/"}
	if errs := ValidateBaseURLs(urls, []string{"lang"}); len(errs) > 0 || urls[0] != "https://{{lang}}.example.org" {
		t.Errorf("errs %v, urls %q", errs, urls)
	}
	if errs := ValidateBaseURLs([]string{"https://{{lang}}.example.org"}, []string{}); len(errs) != 1 ||
		!strings.Contains(errs[0].Error(), "not allowed") {
		t.Errorf("indexer base URL with a placeholder: %v", errs)
	}
	spec := RequestSpec{Path: "/w", Query: map[string]string{"l": "{{lang}}"}}
	if !spec.UsesPlaceholder("lang", nil) || spec.UsesPlaceholder("query", nil) || !(&RequestSpec{Path: "/"}).UsesPlaceholder("lang", urls) {
		t.Error("UsesPlaceholder")
	}
}

func TestFetchPageFillsTheMirrorHost(t *testing.T) {
	srv, rec := serve(t, "application/json", `[]`)
	base := strings.Replace(srv.URL, "127.0.0.1", "{{host}}", 1)
	req := &RequestSpec{Method: "GET", Path: "/s"}
	page, err := NewEngine(testClient()).FetchPage(context.Background(), KindJSON, []string{base}, req, &ResultsSpec{Rows: "@this"},
		map[string]string{"host": "127.0.0.1"})
	if err != nil || page.Mirror != srv.URL || len(rec.all()) != 1 {
		t.Errorf("page %+v, err %v, requests %q", page, err, rec.all())
	}
}

func TestJSONRequestAcceptsJSONAPIServers(t *testing.T) {
	var accept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accept = r.Header.Get("Accept")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	req := &RequestSpec{Method: "GET", Path: "/s"}
	if _, err := NewEngine(testClient()).FetchPage(context.Background(), KindJSON, []string{srv.URL}, req, &ResultsSpec{Rows: "@this"}, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(accept, "application/json") || !strings.Contains(accept, "*/*") {
		t.Errorf("Accept = %q, want JSON with a wildcard fallback", accept)
	}
}

func TestMirrorsErrorKeepsTheCauses(t *testing.T) {
	limited := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer limited.Close()
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer broken.Close()
	req := &RequestSpec{Method: "GET", Path: "/s"}
	_, err := NewEngine(testClient()).FetchPage(context.Background(), KindJSON, []string{broken.URL, limited.URL}, req, &ResultsSpec{Rows: "@this"}, nil)
	var me *MirrorsError
	var status *httpx.StatusError
	if !errors.As(err, &me) || len(me.Errs) != 2 || !errors.As(err, &status) || status.StatusCode != http.StatusTooManyRequests {
		t.Errorf("err = %v, want a MirrorsError that unwraps to the 429 status", err)
	}
}
