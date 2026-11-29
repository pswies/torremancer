package apiclient

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/api"
	"github.com/pswies/torremancer/internal/apitest"
	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/torrent"
)

const password = "client-Pa55"

// serve starts the real API handlers over the fakes on a loopback test
// server and returns a client of it.
func serve(t *testing.T, serverPassword, clientPassword string) (*Client, *apitest.Env) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	env := apitest.New(t, api.Options{Listen: ln.Addr().String(), Password: secret(serverPassword)})
	ts := httptest.NewUnstartedServer(env.Server.Handler())
	ts.Listener = ln
	ts.Start()
	t.Cleanup(ts.Close)
	c, err := New(Options{BaseURL: ts.URL, Password: secret(clientPassword)})
	if err != nil {
		t.Fatal(err)
	}
	return c, env
}

func apiError(t *testing.T, err error, status int, code string) *api.Error {
	t.Helper()
	var e *api.Error
	if !errors.As(err, &e) || e.Status != status || e.Code != code || e.Message == "" {
		t.Fatalf("err = %#v, want %d %s", err, status, code)
	}
	return e
}

func TestEveryOperation(t *testing.T) {
	c, env := serve(t, password, password)
	ctx := t.Context()

	st, err := c.Status(ctx)
	if err != nil || st.Version != "test" || !st.Subtitles.Configured || st.UptimeSeconds != 7500 {
		t.Fatalf("status = %+v, %v", st, err)
	}
	rep, err := c.Config(ctx)
	if err != nil || rep.Application.Version != "test" || len(rep.Settings) != len(apitest.SampleReport().Settings) ||
		rep.Runtime == nil || rep.Runtime.Network.ListenPort != 42069 || rep.Files.DownloadDirFreeBytes == nil {
		t.Fatalf("config = %+v, %v", rep, err)
	}
	sr, err := c.Search(ctx, api.SearchRequest{Query: "sintel", Limit: 1})
	if err != nil || len(sr.Groups) != 1 || sr.Groups[0].Title != "Sintel" || *sr.Groups[0].Releases[0].ID != apitest.HashSintel {
		t.Fatalf("search = %+v, %v", sr, err)
	}
	ind, err := c.Indexers(ctx)
	if err != nil || *ind.LastQuery != "sintel" || len(ind.Indexers) != 2 || ind.Indexers[0].LastSearch.Results != 3 {
		t.Fatalf("indexers = %+v, %v", ind, err)
	}
	g, err := c.Grab(ctx, api.GrabRequest{Query: "noc żywych trupów", DryRun: true})
	if err != nil || g.Decision != "would_download" || *g.Download.ID != apitest.HashNight {
		t.Fatalf("grab = %+v, %v", g, err)
	}
	d, err := c.AddDownload(ctx, api.AddRequest{ID: apitest.HashSintel})
	if err != nil || d.ID != apitest.HashSintel || d.State != "metadata" {
		t.Fatalf("add = %+v, %v", d, err)
	}
	d, err = c.AddDownload(ctx, api.AddRequest{Magnet: indexer.MagnetFromInfoHash(apitest.HashNight, "Night of the Living Dead")})
	if err != nil || d.Name != "Night of the Living Dead" {
		t.Fatalf("add magnet = %+v, %v", d, err)
	}
	list, err := c.ListDownloads(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	env.Engine.SetFiles(apitest.HashSintel, []torrent.File{{Path: "Sintel.mkv", Length: 10, Completed: 5, Selected: true}})
	d, err = c.GetDownload(ctx, apitest.HashSintel)
	if err != nil || len(d.Files) != 1 || d.Files[0].Progress != 0.5 {
		t.Fatalf("get = %+v, %v", d, err)
	}
	if d, err = c.PauseDownload(ctx, apitest.HashSintel); err != nil || d.State != "paused" {
		t.Fatalf("pause = %+v, %v", d, err)
	}
	if d, err = c.ResumeDownload(ctx, apitest.HashSintel); err != nil || d.State != "queued" {
		t.Fatalf("resume = %+v, %v", d, err)
	}
	env.Engine.SetItems(torrent.Status{ID: apitest.HashSintel, State: torrent.StateSeeding, Size: 1, Completed: 1})
	sub, err := c.FetchSubtitles(ctx, apitest.HashSintel, []string{"pl"})
	if err != nil || len(sub.Languages) != 1 || sub.Languages[0] != "pl" {
		t.Fatalf("subtitles = %+v, %v", sub, err)
	}
	if sub, err = c.FetchSubtitles(ctx, apitest.HashSintel, nil); err != nil || len(sub.Languages) != 2 {
		t.Fatalf("default subtitles = %+v, %v", sub, err)
	}
	rm, err := c.RemoveDownload(ctx, apitest.HashSintel, true)
	if err != nil || !rm.Removed || !rm.FilesDeleted || rm.ID != apitest.HashSintel {
		t.Fatalf("remove = %+v, %v", rm, err)
	}
	if got := strings.Join(env.Engine.CallLog(), ","); got != "pause "+apitest.HashSintel+",resume "+apitest.HashSintel+",remove+data "+apitest.HashSintel {
		t.Errorf("engine calls = %s", got)
	}
}

func TestErrorsAreDecoded(t *testing.T) {
	c, env := serve(t, "", "")
	ctx := t.Context()
	_, err := c.Search(ctx, api.SearchRequest{Query: " "})
	_ = apiError(t, err, http.StatusBadRequest, "bad_request")
	_, err = c.GetDownload(ctx, apitest.HashSintel)
	_ = apiError(t, err, http.StatusNotFound, "not_found")
	_, err = c.GetDownload(ctx, "../status")
	_ = apiError(t, err, http.StatusBadRequest, "bad_request")
	_, err = c.AddDownload(ctx, api.AddRequest{ID: apitest.HashNight})
	_ = apiError(t, err, http.StatusNotFound, "unknown_result")
	env.Engine.SetItems(torrent.Status{ID: apitest.HashSintel, State: torrent.StateDownloading})
	_, err = c.AddDownload(ctx, api.AddRequest{Magnet: indexer.MagnetFromInfoHash(apitest.HashSintel, "x")})
	if e := apiError(t, err, http.StatusConflict, "already_present"); e.ID != apitest.HashSintel {
		t.Errorf("already_present without the id: %+v", e)
	}
	_, err = c.FetchSubtitles(ctx, apitest.HashSintel, nil)
	_ = apiError(t, err, http.StatusConflict, "not_complete")
	env.Engine.SetClosed()
	_, err = c.AddDownload(ctx, api.AddRequest{Magnet: indexer.MagnetFromInfoHash(apitest.HashNight, "x")})
	_ = apiError(t, err, http.StatusServiceUnavailable, "engine_unavailable")
}

func TestPassword(t *testing.T) {
	c, _ := serve(t, password, "")
	_, err := c.Status(t.Context())
	_ = apiError(t, err, http.StatusUnauthorized, "unauthorized")
	c, _ = serve(t, password, "wr0ng-guess")
	_, err = c.Status(t.Context())
	e := apiError(t, err, http.StatusUnauthorized, "unauthorized")
	if strings.Contains(e.Error(), "wr0ng-guess") || strings.Contains(e.Error(), password) {
		t.Errorf("error shows a password: %v", e)
	}
	c, _ = serve(t, password, password)
	if _, err := c.Status(t.Context()); err != nil {
		t.Errorf("right password: %v", err)
	}
}

func TestNotRunning(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	c, err := New(Options{BaseURL: "http://" + addr})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.ListDownloads(t.Context())
	var nr *NotRunningError
	if !errors.As(err, &nr) || !strings.Contains(err.Error(), "Torremancer is not running at http://"+addr) ||
		!strings.Contains(err.Error(), "torremancer serve") || !strings.Contains(err.Error(), "[api]") {
		t.Errorf("err = %v", err)
	}
}

func TestForeignAnswers(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/status":
			http.Redirect(w, r, "http://example.org/", http.StatusFound)
		case "/api/v1/downloads":
			_, _ = w.Write([]byte("<html>hello</html>"))
		default:
			http.Error(w, "nope", http.StatusTeapot)
		}
	}))
	defer ts.Close()
	c, err := New(Options{BaseURL: ts.URL + "/", Password: password})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Status(t.Context())
	_ = apiError(t, err, http.StatusFound, "unexpected_answer")
	_, err = c.Indexers(t.Context())
	_ = apiError(t, err, http.StatusTeapot, "unexpected_answer")
	if _, err := c.ListDownloads(t.Context()); err == nil || !strings.Contains(err.Error(), "not one of torremancer's API") {
		t.Errorf("HTML answer: %v", err)
	}
}

func TestCancelledContext(t *testing.T) {
	c, _ := serve(t, "", "")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Status(ctx); err == nil {
		t.Error("a cancelled request succeeded")
	}
}

func TestAddresses(t *testing.T) {
	for raw, want := range map[string]string{
		"http://127.0.0.1:42070": "http://127.0.0.1:42070", "http://127.0.0.1:42070/": "http://127.0.0.1:42070",
		"https://nas.lan:8443": "https://nas.lan:8443",
	} {
		if got, err := ParseBaseURL(raw); err != nil || got != want {
			t.Errorf("ParseBaseURL(%q) = %q, %v", raw, got, err)
		}
	}
	if got, err := ParseBaseURL(" http://x:1 "); err != nil || got != "http://x:1" {
		t.Errorf("surrounding spaces: %q, %v", got, err)
	}
	for _, raw := range []string{"", "127.0.0.1:42070", "ftp://x:1", "http://", "http://x:1/api/v1", "http://u:p@x:1", "http://x:1/?a=b"} {
		if _, err := ParseBaseURL(raw); err == nil {
			t.Errorf("ParseBaseURL(%q) accepted", raw)
		}
	}
	for listen, want := range map[string]string{
		"127.0.0.1:42070": "http://127.0.0.1:42070", "0.0.0.0:1": "http://127.0.0.1:1",
		"[::]:2": "http://[::1]:2", "[::1]:3": "http://[::1]:3", "localhost:4": "http://localhost:4",
	} {
		if got, err := BaseURLForListen(listen); err != nil || got != want {
			t.Errorf("BaseURLForListen(%q) = %q, %v", listen, got, err)
		}
	}
	if _, err := BaseURLForListen("nope"); err == nil {
		t.Error("bad listen accepted")
	}
}

func secret(s string) config.Secret { return config.Secret(s) }

func TestMoveDownload(t *testing.T) {
	c, env := serve(t, "", "")
	ctx := t.Context()
	env.Engine.SetItems(
		torrent.Status{ID: apitest.HashSintel, State: torrent.StateDownloading},
		torrent.Status{ID: apitest.HashNight, State: torrent.StateQueued},
		torrent.Status{ID: apitest.HashSintel720, State: torrent.StateQueued},
	)
	m, err := c.MoveDownload(ctx, apitest.HashSintel720, api.MoveRequest{To: "top"})
	if err != nil || m.ID != apitest.HashSintel720 || m.Position != 1 || m.QueuePosition != 1 {
		t.Fatalf("move = %+v, %v", m, err)
	}
	pos := 2
	if m, err = c.MoveDownload(ctx, apitest.HashSintel, api.MoveRequest{Position: &pos}); err != nil || m.Position != 2 || m.QueuePosition != 0 {
		t.Fatalf("move to 2 = %+v, %v", m, err)
	}
	list, err := c.ListDownloads(ctx)
	if err != nil || len(list) != 3 || list[0].ID != apitest.HashSintel720 || list[1].ID != apitest.HashSintel ||
		list[2].Position != 3 || list[2].QueuePosition != 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	_, err = c.MoveDownload(ctx, apitest.HashSintel, api.MoveRequest{To: "sideways"})
	_ = apiError(t, err, http.StatusBadRequest, "bad_request")
	_, err = c.MoveDownload(ctx, apitest.HashSintel2012, api.MoveRequest{To: "up"})
	_ = apiError(t, err, http.StatusNotFound, "not_found")
}

func TestSeedingFiguresAndTotals(t *testing.T) {
	c, env := serve(t, password, password)
	ctx := t.Context()
	env.Engine.SetItems(torrent.Status{
		ID: apitest.HashSintel, State: torrent.StateSeeding, Size: 1000, Completed: 1000,
		Uploaded: 710, Downloaded: 1100, Ratio: 0.71, Complete: true, SeedingTime: 90 * time.Second,
		Seeding: torrent.Seeding{RatioGoal: 1, Progress: 0.71, EndsBy: torrent.SeedByRatio},
	})
	env.Engine.SetTotals(torrent.Totals{Uploaded: 4, Downloaded: 16})
	list, err := c.ListDownloads(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	d := list[0]
	want := api.Seeding{RatioGoal: 1, Seconds: 90, Progress: 0.71, EndsBy: "ratio"}
	if d.Uploaded != 710 || d.Downloaded != 1100 || d.Ratio != 0.71 || d.Seeding == nil || *d.Seeding != want {
		t.Fatalf("download = %+v, seeding %+v", d, d.Seeding)
	}
	st, err := c.Status(ctx)
	if err != nil || st.Totals != (api.Totals{Uploaded: 4, Downloaded: 16, Ratio: 0.25}) {
		t.Fatalf("status totals = %+v, %v", st.Totals, err)
	}
}

func TestSearchAndGrabKind(t *testing.T) {
	c, _ := serve(t, password, password)
	ctx := t.Context()
	sr, err := c.Search(ctx, api.SearchRequest{Query: "nine inch nails the slip", Kind: "music"})
	if err != nil || sr.Kind != "music" || len(sr.Groups) != 2 {
		t.Fatalf("search = %+v, %v", sr, err)
	}
	album, collection := sr.Groups[0], sr.Groups[1]
	if album.Kind != "album" || album.Artist != "Nine Inch Nails" || album.Year != 2008 || album.Releases[0].Format != "mp3-320" ||
		*album.Releases[0].ID != apitest.HashAlbum {
		t.Errorf("album = %+v", album)
	}
	if collection.Kind != "collection" || collection.Title != "Nine Inch Nails: discography" {
		t.Errorf("collection = %+v", collection)
	}
	if sr, err = c.Search(ctx, api.SearchRequest{Query: "sintel"}); err != nil || sr.Kind != "all" {
		t.Errorf("default kind = %q, %v", sr.Kind, err)
	}
	g, err := c.Grab(ctx, api.GrabRequest{Query: "the slip", Kind: "music", DryRun: true})
	if err != nil || g.Kind != "music" || g.Decision != "would_download" || *g.Download.ID != apitest.HashAlbum ||
		g.Chosen.Group.Kind != "album" || g.Chosen.Format != "mp3-320" {
		t.Fatalf("grab = %+v, %v", g, err)
	}
	if g, err = c.Grab(ctx, api.GrabRequest{Query: "the slip", DryRun: true}); err != nil || g.Kind != "all" || g.Decision != "ambiguous" {
		t.Errorf("grab in all = %+v, %v", g, err)
	}
	_, err = c.Search(ctx, api.SearchRequest{Query: "x", Kind: "films"})
	_ = apiError(t, err, http.StatusBadRequest, "bad_request")
}
