package indexer

import (
	"context"
	"net/url"
	"strings"
	"testing"
)

func TestRepairMojibake(t *testing.T) {
	tests := []struct{ name, in, want string }{
		// Real titles from limetorrents (Cyrillic) and apibay (box drawing).
		{
			"cyrillic", "Ð¡Ð¸Ð½Ñ‚ÐµÐ»   Sintel (2010) DMRip 1080p",
			"Синтел   Sintel (2010) DMRip 1080p",
		},
		{"box drawing", "Sintel â”€ Trailer 1 (1080p).ogv", "Sintel ─ Trailer 1 (1080p).ogv"},
		// "Ð" followed by C1 0x9D: the byte Windows-1252 leaves undefined.
		{"undefined byte as C1", "Ð\u009d", "Н"},
		{"accented French", "Fantômas", "Fantômas"},
		{"umlaut", "Über", "Über"},
		{"tilde", "Señor", "Señor"},
		{"cyrillic proper", "Синтел", "Синтел"},
		{"cjk", "シンテル 2010", "シンテル 2010"},
		{"diaeresis and acute", "naïve café", "naïve café"},
		{"lone capital A tilde", "Ã bientôt", "Ã bientôt"},
		{"ascii", "Sintel 2010", "Sintel 2010"},
		// Only the first word is double-encoded; the proper Cyrillic word
		// does not map to Windows-1252, so the whole string is kept.
		{"partly double-encoded", "Ð¡Ð¸ Синтел", "Ð¡Ð¸ Синтел"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := repairMojibake(tt.in); got != tt.want {
				t.Errorf("repairMojibake(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestFetchRepairsTitlesButNotLinks(t *testing.T) {
	const garbled = "Sintel â”€ Trailer"
	srv, _ := serve(t, "application/json", `[{"n":"`+garbled+`","u":"/t/`+garbled+`","p":"`+garbled+`"}]`)
	def := mustDef(t, `
id: moji
name: Moji
kind: json
categories: [movies]
base_urls: [`+srv.URL+`]
search: {path: /q}
results:
  rows: "@this"
  fields:
    title: {from: n}
    torrent_url: {template: "{{part}}"}
    part: {from: u}
    details_url: {from: p}
test: {query: x}
`)
	res := fetch(t, def, Query{Text: "x"})
	r := res.Results[0]
	if r.Title != "Sintel ─ Trailer" {
		t.Errorf("title = %q, want it repaired", r.Title)
	}
	if want := absoluteURL(mustURL(t, srv.URL), "/t/"+garbled); r.TorrentURL != want {
		t.Errorf("torrent_url = %q, want the bytes as sent: %q", r.TorrentURL, want)
	}
	if want := absoluteURL(mustURL(t, srv.URL), garbled); r.DetailsURL != want {
		t.Errorf("details_url = %q, want the bytes as sent: %q", r.DetailsURL, want)
	}
}

func feedDef(t *testing.T, bases ...string) *Definition {
	t.Helper()
	return mustDef(t, `
id: feed
name: Feed
kind: rss
categories: [anime]
base_urls: [`+strings.Join(bases, ", ")+`]
search: {path: /rss}
results: {fields: {title: {from: title}, infohash: {from: hash}}}
test: {query: x}
`)
}

func TestFetchEmptyFeed(t *testing.T) {
	tests := []struct {
		name, body string
		wantErr    bool
	}{
		{"bare closing tags", "</channel></rss>", false},
		{"empty channel", "<rss><channel></channel></rss>", false},
		{"atom without entries", `<?xml version="1.0"?><FEED xmlns="http://www.w3.org/2005/Atom"></FEED>`, false},
		{"rdf without items", `<rdf:RDF xmlns:rdf="x"><channel/></rdf:RDF>`, false},
		{"row name only in text", "<rss><channel><title>no items: <itemize></title></channel></rss>", false},
		{"empty body", "", true},
		{"whitespace body", " \n\t", true},
		{"html page", "<!DOCTYPE html><html><body><h1>Just a moment...</h1><div class=\"channels\"></div></body></html>", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, _ := serve(t, "application/rss+xml", tt.body)
			res, err := NewEngine(testClient()).Fetch(context.Background(), feedDef(t, srv.URL), Query{Text: "x"})
			switch {
			case tt.wantErr && (err == nil || !strings.Contains(err.Error(), "not a feed")):
				t.Errorf("Fetch = %+v, %v; want a not-a-feed error", res, err)
			case !tt.wantErr && (err != nil || len(res.Results) != 0 || res.Rows != 0):
				t.Errorf("Fetch = %+v, %v; want zero rows and no error", res, err)
			}
		})
	}
}

func TestFetchHTMLPageFallsThroughToNextMirror(t *testing.T) {
	page, _ := serve(t, "text/html", "<html><body>Checking your browser</body></html>")
	feed, _ := serve(t, "application/rss+xml",
		"<rss><channel><item><title>Sintel</title><hash>08ada5a7a6183aae1e09d831df6748d566095a10</hash></item></channel></rss>")
	res, err := NewEngine(testClient()).Fetch(context.Background(), feedDef(t, page.URL, feed.URL), Query{Text: "x"})
	if err != nil || res.Mirror != feed.URL || len(res.Results) != 1 {
		t.Errorf("Fetch = %+v, %v; want one result from the second mirror", res, err)
	}
}

func TestFetchMalformedFeedWithRowsFails(t *testing.T) {
	srv, _ := serve(t, "application/rss+xml", "</channel><item><title>a</item>")
	if _, err := NewEngine(testClient()).Fetch(context.Background(), feedDef(t, srv.URL), Query{Text: "x"}); err == nil {
		t.Error("want an error for a malformed feed that has rows")
	}
}

func TestLooksLikeFeed(t *testing.T) {
	for body, want := range map[string]bool{
		"</channel></rss>":           true,
		"<RSS version='2.0'>":        true,
		"<feed>":                     true,
		"</rdf:RDF>":                 true,
		"<channels>":                 false,
		"<html><body></body></html>": false,
		"":                           false,
	} {
		if got := looksLikeFeed([]byte(body)); got != want {
			t.Errorf("looksLikeFeed(%q) = %v, want %v", body, got, want)
		}
	}
}

func TestHasElement(t *testing.T) {
	for body, want := range map[string]bool{
		"<item>":           true,
		"<item attr='1'>":  true,
		"<item/>":          true,
		"<item\n>":         true,
		"<items>":          false,
		"<itemize><item >": true,
		"</item>":          false,
		"<ite":             false,
		"<item":            false,
	} {
		if got := hasElement([]byte(body), "item"); got != want {
			t.Errorf("hasElement(%q) = %v, want %v", body, got, want)
		}
	}
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
