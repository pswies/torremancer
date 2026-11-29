package indexer

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/httpx"
)

// mustDef parses a definition and fails the test when it is invalid.
func mustDef(t *testing.T, yaml string) *Definition {
	t.Helper()
	d, err := ParseDefinition([]byte(yaml))
	if err != nil {
		t.Fatalf("ParseDefinition: %v", err)
	}
	return d
}

// serve starts a server that answers every request with body and records
// the requests.
type recorder struct {
	mu   sync.Mutex
	reqs []string
}

func (r *recorder) add(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, s)
}

func (r *recorder) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.reqs...)
}

func serve(t *testing.T, contentType, body string) (*httptest.Server, *recorder) {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		line := r.Method + " " + r.URL.RequestURI()
		if len(b) > 0 {
			line += " " + string(b)
		}
		rec.add(line)
		w.Header().Set("Content-Type", contentType)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

func fetch(t *testing.T, def *Definition, q Query) *FetchResult {
	t.Helper()
	res, err := NewEngine(testClient()).Fetch(context.Background(), def, q)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	return res
}

const jsonFeed = `{"data":[
 {"name":"Sintel 2010 1080p","hash":"08ADA5A7A6183AAE1E09D831DF6748D566095A10","size":"1.5 GB","seeds":"1,204","peers":"3","date":"Thu, 28 Jan 2010 20:53:23 +0000","cat":"205","status":"VIP","imdb":"1727587"},
 {"name":"Sintel\u001b[2J\u001b]0;title\u0007 720p","magnet":"magnet:?xt=urn:btih:BCW2LJ5GDA5K4HQJ3AY56Z2I2VTASWQQ&dn=s","size":"x","seeds":"n/a","cat":"501","status":"member"},
 {"name":"","hash":"08ADA5A7A6183AAE1E09D831DF6748D566095A10"},
 {"name":"No hash at all"},
 {"name":"Placeholder","hash":"0000000000000000000000000000000000000000"}
]}`

func jsonDef(base string) string {
	return `
id: test
name: Test
kind: json
categories: [movies, tv, adult]
base_urls: [` + base + `]
search:
  path: /api/{{query}}/search?term={{query}}
  query: {q: "{{query}}", n: "{{limit}}"}
results:
  rows: data
  skip_if: {field: infohash, equals: "0000000000000000000000000000000000000000"}
  fields:
    title: {from: name}
    infohash: {from: hash}
    magnet: {from: magnet}
    size: {from: size, parse: human_size}
    seeders: {from: seeds, parse: int}
    leechers: {from: peers, parse: int}
    published: {from: date, parse: rfc1123}
    category: {from: cat, map: {"205": tv, "2*": movies, "5*": adult}, default: other}
    trusted: {from: status, in: [vip, trusted]}
    imdb_id: {from: imdb}
test: {query: sintel}
`
}

func TestFetchJSON(t *testing.T) {
	srv, rec := serve(t, "application/json", jsonFeed)
	res := fetch(t, mustDef(t, jsonDef(srv.URL)), Query{Text: "big buck/bunny & co"})

	wantReq := "GET /api/big%20buck%2Fbunny%20&%20co/search?term=big+buck%2Fbunny+%26+co&n=50&q=big+buck%2Fbunny+%26+co"
	if got := rec.all()[0]; got != wantReq {
		t.Errorf("request = %q\nwant      %q", got, wantReq)
	}
	if res.Rows != 5 || res.Dropped != 2 || res.Skipped != 1 || len(res.Results) != 2 {
		t.Fatalf("rows/dropped/skipped/results = %d/%d/%d/%d, want 5/2/1/2", res.Rows, res.Dropped, res.Skipped, len(res.Results))
	}
	const hash = "08ada5a7a6183aae1e09d831df6748d566095a10"
	first := res.Results[0]
	want := Result{
		IndexerID: "test", Title: "Sintel 2010 1080p", InfoHash: hash,
		Magnet: "magnet:?xt=urn:btih:" + hash + "&dn=Sintel+2010+1080p", Size: 1610612736,
		Seeders: 1204, Leechers: 3, Published: time.Date(2010, 1, 28, 20, 53, 23, 0, time.UTC),
		Category: CategoryTV, IMDbID: "tt1727587", Trusted: true,
	}
	if first != want {
		t.Errorf("first result\n got %+v\nwant %+v", first, want)
	}
	second := res.Results[1]
	if second.Title != "Sintel 720p" {
		t.Errorf("title not sanitised: %q", second.Title)
	}
	if second.InfoHash != hash || second.Seeders != -1 || second.Leechers != -1 || second.Size != 0 ||
		second.Category != CategoryAdult || second.Trusted {
		t.Errorf("second result = %+v", second)
	}
}

func TestFetchPostBody(t *testing.T) {
	srv, rec := serve(t, "application/json", `{"hits":[]}`)
	def := mustDef(t, `
id: post
name: Post
kind: json
categories: [other]
base_urls: [`+srv.URL+`]
search:
  method: post
  path: /api/v1
  body: '{"query": "{{query}}", "size": {{limit}}, "imdb": "{{imdb_id}}", "num": "{{imdb_num}}"}'
results:
  rows: hits
  fields: {title: {from: t}, infohash: {from: h}}
test: {query: x}
`)
	fetch(t, def, Query{Text: `say "hi" \ <b>`, Limit: 5, IMDbID: "tt0063350"})
	want := `POST /api/v1 {"query": "say \"hi\" \\ <b>", "size": 5, "imdb": "tt0063350", "num": "0063350"}`
	if got := rec.all()[0]; got != want {
		t.Errorf("request = %q\nwant      %q", got, want)
	}
}

func TestFetchExpandAndTemplate(t *testing.T) {
	srv, _ := serve(t, "application/json", `{"movies":[
	 {"title":"Sintel","year":2010,"imdb":"tt1727587","slug":"sintel","torrents":[
	  {"quality":"720p","hash":"08ADA5A7A6183AAE1E09D831DF6748D566095A10","size_bytes":100},
	  {"quality":"1080p","url":"/torrent/2","size_bytes":200}]},
	 {"title":"Empty","torrents":[]}]}`)
	def := mustDef(t, `
id: exp
name: Expand
kind: json
categories: [movies]
base_urls: [`+srv.URL+`/api]
search: {path: /list, query: {q: "{{query}}"}}
results:
  rows: movies
  expand: torrents
  fields:
    title: {template: "{{name}} ({{year}}) [{{quality}}]"}
    name: {from: parent.title}
    year: {from: parent.year}
    quality: {from: quality}
    infohash: {from: hash}
    torrent_url: {from: url}
    details_url: {template: "/movies/{{slug}}"}
    slug: {from: parent.slug}
    size: {from: size_bytes, parse: bytes}
    imdb_id: {from: parent.imdb}
test: {query: x}
`)
	res := fetch(t, def, Query{Text: "sintel"})
	if len(res.Results) != 2 {
		t.Fatalf("got %d results, want 2", len(res.Results))
	}
	a, b := res.Results[0], res.Results[1]
	if a.Title != "Sintel (2010) [720p]" || a.IMDbID != "tt1727587" || a.Size != 100 || a.DetailsURL != srv.URL+"/movies/sintel" {
		t.Errorf("first = %+v", a)
	}
	if b.Title != "Sintel (2010) [1080p]" || b.TorrentURL != srv.URL+"/torrent/2" || b.InfoHash != "" || b.Magnet != "" {
		t.Errorf("second = %+v", b)
	}
	if a.Category != CategoryMovies {
		t.Errorf("single-category default = %q, want movies", a.Category)
	}
}

const rssFeed = `<?xml version="1.0" encoding="UTF-8"?>
<rss xmlns:nyaa="https://nyaa.si/xmlns/nyaa" version="2.0"><channel>
<item><title>Sintel [1080p]</title><link>https://example.org/1.torrent</link>
 <nyaa:infoHash>08ada5a7a6183aae1e09d831df6748d566095a10</nyaa:infoHash><nyaa:seeders>12</nyaa:seeders>
 <nyaa:size>1.2 GiB</nyaa:size><pubDate>Thu, 28 Jan 2010 20:53:23 -0000</pubDate>
 <enclosure url="https://example.org/e.torrent" length="10"/>
 <description><![CDATA[Size: 700 MB | <a href="x">x</a>]]></description></item>
<item><title>Big Buck Bunny</title><enclosure url="/bbb.torrent"/><description>Size: 300 MB</description></item>
<item><title>Something else</title><enclosure url="/else.torrent"/></item>
</channel></rss>`

func TestFetchRSSWithClientFilter(t *testing.T) {
	srv, _ := serve(t, "application/rss+xml", rssFeed)
	def := mustDef(t, `
id: rss
name: RSS
kind: rss
categories: [anime]
base_urls: [`+srv.URL+`]
search: {path: /feed.xml, client_filter: true}
results:
  fields:
    title: {from: title}
    infohash: {from: "nyaa:infoHash"}
    torrent_url: {from: enclosure, attr: url}
    seeders: {from: "nyaa:seeders", parse: int}
    size: {from: description, regex: 'Size: ([0-9.]+ [KMG]B)', parse: human_size}
    published: {from: pubDate, parse: rfc1123}
test: {query: x}
`)
	res := fetch(t, def, Query{Text: "SINTEL"})
	if len(res.Results) != 1 || res.Filtered != 2 {
		t.Fatalf("results %d filtered %d, want 1 and 2", len(res.Results), res.Filtered)
	}
	r := res.Results[0]
	if r.InfoHash != "08ada5a7a6183aae1e09d831df6748d566095a10" || r.Seeders != 12 || r.Size != 734003200 ||
		r.TorrentURL != "https://example.org/e.torrent" || r.Category != CategoryAnime || r.Published.IsZero() {
		t.Errorf("result = %+v", r)
	}
	res = fetch(t, def, Query{Text: "bunny big"})
	if len(res.Results) != 1 || res.Results[0].TorrentURL != srv.URL+"/bbb.torrent" {
		t.Errorf("bunny results = %+v", res.Results)
	}
}

func TestFetchRSSLatin1(t *testing.T) {
	feed := "<?xml version='1.0' encoding='iso-8859-1'?><rss><channel><item><title>Fant\xf4mas</title>" +
		"<info_hash>08ada5a7a6183aae1e09d831df6748d566095a10</info_hash></item></channel></rss>"
	srv, _ := serve(t, "text/xml", feed)
	def := mustDef(t, `
id: latin
name: Latin
kind: rss
categories: [movies]
base_urls: [`+srv.URL+`]
search: {path: /rss}
results: {fields: {title: {from: title}, infohash: {from: info_hash}}}
test: {query: x}
`)
	res := fetch(t, def, Query{Text: "x"})
	if len(res.Results) != 1 || res.Results[0].Title != "Fantômas" {
		t.Errorf("results = %+v", res.Results)
	}
}

const htmlPage = `<html><body><table class="list">
<tr><th>Name</th></tr>
<tr class="row"><td><a class="name" href="/torrent/1/sintel">Sintel
   2010</a></td><td class="size">1.4&nbsp;GB</td><td class="s">10</td>
 <td><a href="magnet:?xt=urn:btih:08ada5a7a6183aae1e09d831df6748d566095a10">m</a></td></tr>
<tr class="row"><td><a class="name" href="/torrent/2/bunny">Bunny</a></td><td class="size">2 MB</td><td class="s">-</td></tr>
</table></body></html>`

func htmlDef(base string) string {
	return `
id: page
name: Page
kind: html
categories: [movies]
base_urls: [` + base + `]
search: {path: "/search/{{query}}/1/"}
results:
  rows: table.list tr.row
  fields:
    title: {from: a.name}
    details_url: {from: a.name, attr: href}
    magnet: {from: "a[href^='magnet:']", attr: href}
    size: {from: td.size, parse: human_size}
    seeders: {from: td.s, parse: int}
detail:
  fields:
    magnet: {from: "a.dl[href^='magnet:']", attr: href}
    imdb_id: {from: "a[href*='imdb.com/title/']", attr: href, regex: '(tt\d+)'}
test: {query: x}
`
}

func TestFetchHTMLAndResolve(t *testing.T) {
	var mu sync.Mutex
	detailHits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/torrent/") {
			mu.Lock()
			detailHits++
			mu.Unlock()
			_, _ = io.WriteString(w, `<a class="dl" href="magnet:?xt=urn:btih:BCW2LJ5GDA5K4HQJ3AY56Z2I2VTASWQQ">dl</a>
				<a href="https://www.imdb.com/title/tt1254207/">imdb</a>`)
			return
		}
		if r.URL.EscapedPath() != "/search/big%20buck%20bunny/1/" {
			t.Errorf("path = %q", r.URL.EscapedPath())
		}
		_, _ = io.WriteString(w, htmlPage)
	}))
	defer srv.Close()
	def := mustDef(t, htmlDef(srv.URL))
	eng := NewEngine(testClient())
	res, err := eng.Fetch(context.Background(), def, Query{Text: "big buck bunny"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Results) != 2 {
		t.Fatalf("got %d results", len(res.Results))
	}
	a, b := res.Results[0], res.Results[1]
	if a.Title != "Sintel 2010" || a.Size != 1503238554 || a.Seeders != 10 ||
		a.InfoHash != "08ada5a7a6183aae1e09d831df6748d566095a10" || a.DetailsURL != srv.URL+"/torrent/1/sintel" {
		t.Errorf("first = %+v", a)
	}
	if b.Magnet != "" || b.InfoHash != "" || b.Seeders != -1 {
		t.Errorf("second = %+v", b)
	}

	same, err := eng.Resolve(context.Background(), def, a)
	if err != nil || same != a {
		t.Errorf("Resolve of a complete result = %+v, %v", same, err)
	}
	got, err := eng.Resolve(context.Background(), def, b)
	if err != nil {
		t.Fatal(err)
	}
	if got.InfoHash != "08ada5a7a6183aae1e09d831df6748d566095a10" || got.IMDbID != "tt1254207" || got.Title != "Bunny" {
		t.Errorf("resolved = %+v", got)
	}
	if detailHits != 1 {
		t.Errorf("detail page fetched %d times, want 1", detailHits)
	}
}

func TestFetchMirrorFallback(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer down.Close()
	challenge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "<html>Just a moment...</html>")
	}))
	defer challenge.Close()
	good, _ := serve(t, "application/json", jsonFeed)

	def := mustDef(t, strings.Replace(jsonDef(down.URL), "base_urls: ["+down.URL+"]",
		"base_urls: ["+down.URL+", "+challenge.URL+", "+good.URL+"]", 1))
	res := fetch(t, def, Query{Text: "x"})
	if res.Mirror != good.URL || len(res.Results) != 2 {
		t.Errorf("mirror %q, %d results", res.Mirror, len(res.Results))
	}

	def.BaseURLs = def.BaseURLs[:2]
	_, err := NewEngine(testClient()).Fetch(context.Background(), def, Query{Text: "x"})
	var me *MirrorsError
	if !errors.As(err, &me) || len(me.Errs) != 2 || !strings.Contains(err.Error(), "502") ||
		!strings.Contains(err.Error(), "not valid JSON") {
		t.Errorf("error = %v", err)
	}
}

func TestFetchOversizedBody(t *testing.T) {
	srv, _ := serve(t, "application/json", `{"data":[`+strings.Repeat(`{"name":"x"},`, 1000)+`{}]}`)
	client := httpx.New(httpx.Options{MaxBody: 1024, RetryDelay: time.Millisecond})
	_, err := NewEngine(client).Fetch(context.Background(), mustDef(t, jsonDef(srv.URL)), Query{Text: "x"})
	if !errors.Is(err, httpx.ErrBodyTooLarge) && (err == nil || !strings.Contains(err.Error(), "size limit")) {
		t.Errorf("error = %v, want body too large", err)
	}
}

func TestFetchRequiresIMDbID(t *testing.T) {
	srv, rec := serve(t, "application/json", `{"torrents":[{"t":"Pioneer One S01E01","h":"08ada5a7a6183aae1e09d831df6748d566095a10"}]}`)
	def := mustDef(t, `
id: tv
name: TV
kind: json
categories: [tv]
base_urls: [`+srv.URL+`]
search: {path: /api, query: {imdb_id: "{{imdb_num}}"}, requires: imdb_id}
results: {rows: torrents, fields: {title: {from: t}, infohash: {from: h}}}
test: {query: pioneer one, imdb_id: tt1748166}
`)
	if _, err := NewEngine(testClient()).Fetch(context.Background(), def, Query{Text: "x"}); err == nil {
		t.Error("want an error without an IMDb id")
	}
	fetch(t, def, Query{Text: "x", IMDbID: "tt1748166"})
	if got := rec.all(); len(got) != 1 || got[0] != "GET /api?imdb_id=1748166" {
		t.Errorf("requests = %q", got)
	}
}

func TestFetchLimit(t *testing.T) {
	srv, _ := serve(t, "application/json", jsonFeed)
	res := fetch(t, mustDef(t, jsonDef(srv.URL)), Query{Text: "x", Limit: 1})
	if len(res.Results) != 1 || res.Filtered != 1 {
		t.Errorf("results %d filtered %d", len(res.Results), res.Filtered)
	}
}

func TestFetchHungMirrorLeavesTimeForNext(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	hung := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer hung.Close()
	good, _ := serve(t, "application/json", jsonFeed)
	def := mustDef(t, strings.Replace(jsonDef(hung.URL), "base_urls: ["+hung.URL+"]",
		"base_urls: ["+hung.URL+", "+good.URL+"]", 1))
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	res, err := NewEngine(testClient()).Fetch(ctx, def, Query{Text: "x"})
	if err != nil || res.Mirror != good.URL {
		t.Fatalf("Fetch = %+v, %v; want the second mirror to answer", res, err)
	}
}
