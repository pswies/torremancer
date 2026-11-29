package api

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/core"
	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
)

// realEngineServer is an API server over a real engine whose client for
// caller torrent URLs is caller (nil: the engine's default), and over a
// searcher that answers every query with results.
func realEngineServer(t *testing.T, caller *httpx.Client, results ...indexer.Result) *testServer {
	t.Helper()
	dir := t.TempDir()
	eng := startEngineWith(t, dir, caller)
	svc := core.New(core.Options{
		Searcher: &fakeSearcher{answer: func(string) []indexer.Event {
			return []indexer.Event{{IndexerID: "apibay", Results: results, Done: true}}
		}},
		Interpreter: release.New(config.Default().Quality),
		Engine:      eng, Subtitles: &fakeSubs{}, Languages: func() []string { return nil },
		Logger: slog.New(slog.DiscardHandler),
	})
	ts := &testServer{t: t, logs: &syncWriter{}, host: "127.0.0.1:42070"}
	ts.srv = New(Options{
		Core: svc, Listen: ts.host, Password: testPassword, DownloadDir: filepath.Join(dir, "downloads"),
		Logger: slog.New(slog.DiscardHandler),
	})
	return ts
}

// torrentServer serves a small .torrent file on 127.0.0.1 and counts the
// requests for it. It returns the server and the torrent's info-hash.
func torrentServer(t *testing.T, hits *atomic.Int32) (*httptest.Server, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "Sintel.2010.720p")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Sintel.2010.720p.mkv"), bytes.Repeat([]byte("x"), 64<<10), 0o644); err != nil {
		t.Fatal(err)
	}
	info := metainfo.Info{PieceLength: 32 << 10}
	if err := info.BuildFromFilePath(root); err != nil {
		t.Fatal(err)
	}
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: ib}
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(buf.Bytes())
	}))
	t.Cleanup(srv.Close)
	return srv, mi.HashInfoBytes().HexString()
}

func errMessage(body map[string]any) string {
	msg, _ := obj(body["error"])["message"].(string)
	return msg
}

func TestTorrentURLOnPrivateAddressIsRefused(t *testing.T) {
	var hits atomic.Int32
	files, _ := torrentServer(t, &hits)
	ts := realEngineServer(t, nil)
	resp, body := ts.do(req{method: "POST", path: "/api/v1/downloads", body: `{"torrent_url":"` + files.URL + `/x.torrent"}`})
	expect(t, resp, body, http.StatusBadRequest, "private_address")
	want := "torrent_url leads to 127.0.0.1, an address of this computer; set api.allow_private_torrent_urls to allow it"
	if got := errMessage(body); got != want {
		t.Errorf("message = %q, want %q", got, want)
	}
	if hits.Load() != 0 {
		t.Errorf("the torrent file was requested %d times", hits.Load())
	}
}

func TestTorrentURLOnPrivateAddressWhenAllowed(t *testing.T) {
	var hits atomic.Int32
	files, hash := torrentServer(t, &hits)
	// With api.allow_private_torrent_urls on, caller URLs go through the
	// shared client, which checks no addresses.
	ts := realEngineServer(t, httpx.New(httpx.Options{}))
	resp, body := ts.do(req{method: "POST", path: "/api/v1/downloads", body: `{"torrent_url":"` + files.URL + `/x.torrent"}`})
	expect(t, resp, body, http.StatusCreated, "")
	if id := obj(body["download"])["id"]; id != hash || hits.Load() != 1 {
		t.Errorf("added %v after %d requests, want %s", body, hits.Load(), hash)
	}
}

func TestTorrentURLRedirectToPrivateAddressIsRefused(t *testing.T) {
	var hits atomic.Int32
	private, _ := torrentServer(t, &hits)
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, private.URL+"/x.torrent", http.StatusFound)
	}))
	t.Cleanup(public.Close)

	// Both servers listen on 127.0.0.1, so the check tells them apart by
	// port: the redirecting one counts as public, the other as private.
	privatePort := netip.MustParseAddrPort(private.Listener.Addr().String()).Port()
	check := func(ap netip.AddrPort) error {
		if ap.Port() == privatePort {
			return &httpx.BlockedAddressError{Addr: ap.Addr(), Reason: "an address on a private network"}
		}
		return nil
	}
	ts := realEngineServer(t, httpx.New(httpx.Options{AddressCheck: check}))
	resp, body := ts.do(req{method: "POST", path: "/api/v1/downloads", body: `{"torrent_url":"` + public.URL + `/start"}`})
	expect(t, resp, body, http.StatusBadRequest, "private_address")
	want := "a redirect from the torrent_url leads to 127.0.0.1, an address on a private network; set api.allow_private_torrent_urls to allow it"
	if got := errMessage(body); got != want {
		t.Errorf("message = %q, want %q", got, want)
	}
	if hits.Load() != 0 {
		t.Errorf("the private server got %d requests", hits.Load())
	}
}

func TestIndexerTorrentURLOnPrivateAddressIsFetched(t *testing.T) {
	var hits atomic.Int32
	files, hash := torrentServer(t, &hits)
	// An indexer such as Jackett on this computer gives a .torrent link on
	// 127.0.0.1; the engine's default client for caller URLs would refuse it.
	found := indexer.Result{
		IndexerID: "apibay", Title: "Sintel.2010.720p.WEB-DL.x264-GRP", InfoHash: hash,
		Size: 1_000_000_000, Seeders: 10, Leechers: 1, TorrentURL: files.URL + "/x.torrent",
	}
	ts := realEngineServer(t, nil, found)
	resp, body := ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"sintel"}`})
	expect(t, resp, body, http.StatusOK, "")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/downloads", body: `{"id":"` + hash + `"}`})
	expect(t, resp, body, http.StatusCreated, "")
	if id := obj(body["download"])["id"]; id != hash || hits.Load() != 1 {
		t.Errorf("added %v after %d requests, want %s", body, hits.Load(), hash)
	}
}
