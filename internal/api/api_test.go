package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/core"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/torrent"
)

const (
	hashA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hashB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	hashC = "cccccccccccccccccccccccccccccccccccccccc"
	// testPassword is a value that must never appear in a log.
	testPassword = "s3cret-Pa55"
)

type fakeSearcher struct {
	answer func(q string) []indexer.Event
}

func (f *fakeSearcher) Search(_ context.Context, q indexer.Query) <-chan indexer.Event {
	var evs []indexer.Event
	if f.answer != nil {
		evs = f.answer(q.Text)
	}
	ch := make(chan indexer.Event, len(evs))
	for _, ev := range evs {
		ch <- ev
	}
	close(ch)
	return ch
}

func (f *fakeSearcher) Resolve(_ context.Context, r indexer.Result) (indexer.Result, error) {
	return r, nil
}

type fakeEngine struct {
	mu     sync.Mutex
	items  []torrent.Status
	files  map[torrent.ID][]torrent.File
	added  []torrent.AddRequest
	calls  []string
	closed bool
}

func (f *fakeEngine) Add(_ context.Context, req torrent.AddRequest) (torrent.ID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return "", torrent.ErrClosed
	}
	f.added = append(f.added, req)
	id := torrent.ID(req.InfoHash)
	if id == "" {
		id = hashC
	}
	if !slices.ContainsFunc(f.items, func(s torrent.Status) bool { return s.ID == id }) {
		f.items = append(f.items, torrent.Status{ID: id, Name: req.Name, State: torrent.StateMetadata, ETA: -1})
	}
	return id, nil
}

func (f *fakeEngine) op(name string, id torrent.ID, state torrent.State) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.items, func(s torrent.Status) bool { return s.ID == id })
	if i < 0 {
		return torrent.ErrNotFound
	}
	f.calls = append(f.calls, name+" "+string(id))
	if state != "" {
		f.items[i].State = state
	}
	return nil
}

func (f *fakeEngine) Pause(id torrent.ID) error  { return f.op("pause", id, torrent.StatePaused) }
func (f *fakeEngine) Resume(id torrent.ID) error { return f.op("resume", id, torrent.StateQueued) }

func (f *fakeEngine) Remove(id torrent.ID, deleteData bool) error {
	name := "remove"
	if deleteData {
		name = "remove+data"
	}
	if err := f.op(name, id, ""); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items = slices.DeleteFunc(f.items, func(s torrent.Status) bool { return s.ID == id })
	return nil
}

func (f *fakeEngine) Files(id torrent.ID) ([]torrent.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	files, ok := f.files[id]
	if !ok {
		return nil, torrent.ErrNoMetadata
	}
	return files, nil
}

func (f *fakeEngine) SetFileSelection(torrent.ID, []int) error { return nil }

func (f *fakeEngine) Move(id torrent.ID, req torrent.MoveRequest) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	from := slices.IndexFunc(f.items, func(s torrent.Status) bool { return s.ID == id })
	if from < 0 {
		return 0, torrent.ErrNotFound
	}
	to := req.Target(from, len(f.items))
	torrent.Reorder(f.items, from, to)
	return to + 1, nil
}

func (f *fakeEngine) Snapshot() []torrent.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.Clone(f.items)
	torrent.SetPositions(out)
	return out
}

func (f *fakeEngine) NetworkStatus() torrent.NetworkStatus { return torrent.NetworkStatus{Up: true} }

func (*fakeEngine) Totals() torrent.Totals { return torrent.Totals{Uploaded: 300, Downloaded: 1200} }

type fakeSubs struct {
	mu   sync.Mutex
	jobs []subtitles.Job
}

func (f *fakeSubs) Fetch(job subtitles.Job) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jobs = append(f.jobs, job)
}

func (f *fakeSubs) Statuses(id torrent.ID) map[string]subtitles.Status {
	if id == hashA {
		return map[string]subtitles.Status{"pl": subtitles.StatusExact}
	}
	return nil
}

func (f *fakeSubs) Candidates(context.Context, torrent.ID, string) ([]subtitles.Candidate, error) {
	return nil, nil
}
func (f *fakeSubs) Replace(context.Context, torrent.ID, subtitles.Candidate) error { return nil }
func (f *fakeSubs) Forget(torrent.ID)                                              {}

func result(title, hash string, seeders int) indexer.Result {
	return indexer.Result{
		IndexerID: "apibay", Title: title, InfoHash: hash, Size: 1_500_000_000, Seeders: seeders, Leechers: 2,
		Magnet: indexer.MagnetFromInfoHash(hash, title) + "&tr=udp%3A%2F%2Ftracker",
	}
}

func answer(q string) []indexer.Event {
	if strings.Contains(q, "trupów") {
		return []indexer.Event{
			{Titles: &indexer.TitleLookup{Alternatives: []indexer.AltTitle{{Title: "Night of the Living Dead", Year: 1968}}}},
			{IndexerID: "apibay", Results: []indexer.Result{result("Night.of.the.Living.Dead.1968.1080p.WEB-DL.x265-GRP", hashB, 60)}, Done: true},
		}
	}
	if lower := strings.ToLower(q); strings.Contains(lower, "the slip") || strings.Contains(lower, "discography") {
		album := result("Nine Inch Nails - The Slip (2008) MP3 320kbps", "1111111111111111111111111111111111111111", 40)
		album.Category, album.Size = indexer.CategoryMusic, 200_000_000
		discography := result("Nine Inch Nails - Discography (1989-2020) FLAC", "2222222222222222222222222222222222222222", 90)
		discography.Category = indexer.CategoryMusic
		film := result("The.Slip.2008.1080p.BluRay.x264-GRP", "3333333333333333333333333333333333333333", 50)
		film.Category = indexer.CategoryMovies
		return []indexer.Event{{IndexerID: "apibay", Results: []indexer.Result{album, discography, film}, Done: true}}
	}
	if q == "weak seeds" {
		return []indexer.Event{{IndexerID: "apibay", Results: []indexer.Result{
			result("Weak.Seeds.2010.1080p.BluRay.x265-GRP", "ffffffffffffffffffffffffffffffffffffffff", 1),
			result("Weak.Seeds.2010.720p.WEB-DL.x264-GRP", hashC, 40),
		}, Done: true}}
	}
	return []indexer.Event{{IndexerID: "apibay", Results: []indexer.Result{
		result("Sintel.2010.1080p.BluRay.x264-GRP", hashA, 80),
		result("Sintel.2010.720p.WEB-DL.x264-GRP", "dddddddddddddddddddddddddddddddddddddddd", 20),
		result("Sintel.2012.1080p.WEB-DL.x264-OTHER", "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", 30),
	}, Done: true}}
}

type testServer struct {
	t      *testing.T
	srv    *Server
	engine *fakeEngine
	subs   *fakeSubs
	host   string
	logs   *syncWriter
	now    time.Time
	mu     sync.Mutex
}

func newTestServer(t *testing.T, password config.Secret) *testServer {
	t.Helper()
	ts := &testServer{
		t:      t,
		engine: &fakeEngine{files: map[torrent.ID][]torrent.File{}},
		subs:   &fakeSubs{},
		logs:   &syncWriter{},
		now:    time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC),
	}
	logger := slog.New(slog.NewTextHandler(ts.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	svc := core.New(core.Options{
		Searcher:    &fakeSearcher{answer: answer},
		Interpreter: release.New(config.Default().Quality),
		Engine:      ts.engine,
		Subtitles:   ts.subs,
		Indexers:    []core.IndexerInfo{{ID: "apibay", Name: "The Pirate Bay", Categories: []indexer.Category{indexer.CategoryMovies}, Content: indexer.ContentGeneral, Enabled: true}, {ID: "rutor", Name: "RuTor", Content: indexer.ContentGeneral}},
		Languages:   func() []string { return []string{"en", "pl"} },
		Logger:      logger,
	})
	ts.srv = New(Options{
		Core: svc, Listen: "127.0.0.1:42070", Password: password, DownloadDir: t.TempDir(),
		Version: "test", Logger: logger, Now: ts.clock,
	})
	ts.host = "127.0.0.1:42070"
	return ts
}

// syncWriter collects log lines from concurrent loggers; every access takes
// its lock.
type syncWriter struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncWriter) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func (ts *testServer) clock() time.Time {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.now
}

func (ts *testServer) advance(d time.Duration) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.now = ts.now.Add(d)
}

type req struct {
	method, path, body string
	header             map[string]string
}

// do sends a request with the Host header of the listen address, a JSON
// content type when there is a body, and the test password unless the
// header map says otherwise.
func (ts *testServer) do(r req) (*httptest.ResponseRecorder, map[string]any) {
	ts.t.Helper()
	var body io.Reader
	if r.body != "" {
		body = strings.NewReader(r.body)
	}
	hr := httptest.NewRequestWithContext(ts.t.Context(), r.method, "http://"+ts.host+r.path, body)
	hr.Host = ts.host
	hr.RemoteAddr = "127.0.0.1:50000"
	if r.body != "" {
		hr.Header.Set("Content-Type", "application/json")
	}
	hr.Header.Set("Authorization", "Bearer "+testPassword)
	for k, v := range r.header {
		if v == "" {
			hr.Header.Del(k)
		} else {
			hr.Header.Set(k, v)
		}
	}
	if k := r.header["Host"]; k != "" {
		hr.Host = k
	}
	if a := r.header["RemoteAddr"]; a != "" {
		hr.RemoteAddr = a
		hr.Header.Del("RemoteAddr")
	}
	w := httptest.NewRecorder()
	ts.srv.Handler().ServeHTTP(w, hr)
	data := w.Body.Bytes()
	var out map[string]any
	if len(data) > 0 {
		if err := json.Unmarshal(data, &out); err != nil {
			ts.t.Fatalf("%s %s: answer is not JSON: %q", r.method, r.path, data)
		}
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		ts.t.Errorf("%s %s: Content-Type %q", r.method, r.path, ct)
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		ts.t.Errorf("%s %s: CORS header sent", r.method, r.path)
	}
	return w, out
}

func errCode(body map[string]any) string {
	e, _ := body["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

func expect(t *testing.T, resp *httptest.ResponseRecorder, body map[string]any, status int, code string) {
	t.Helper()
	if resp.Code != status || errCode(body) != code {
		t.Errorf("status %d code %q, want %d %q; body %v", resp.Code, errCode(body), status, code, body)
	}
	if code != "" {
		e, _ := body["error"].(map[string]any)
		if msg, _ := e["message"].(string); msg == "" {
			t.Errorf("error without a message: %v", body)
		}
	}
}

func TestHealthNeedsNoPassword(t *testing.T) {
	ts := newTestServer(t, testPassword)
	resp, body := ts.do(req{method: "GET", path: "/api/v1/health", header: map[string]string{"Authorization": ""}})
	if resp.Code != http.StatusOK || body["ok"] != true || len(body) != 1 {
		t.Errorf("health = %d %v", resp.Code, body)
	}
	resp, body = ts.do(req{method: "GET", path: "/api/v1/status", header: map[string]string{"Authorization": ""}})
	expect(t, resp, body, http.StatusUnauthorized, "unauthorized")
}

func TestHostHeaderIsChecked(t *testing.T) {
	ts := newTestServer(t, "")
	for host, ok := range map[string]bool{
		"127.0.0.1:42070":    true,
		"localhost:42070":    true,
		"LOCALHOST:42070":    true,
		"[::1]:42070":        true,
		"evil.example":       false,
		"evil.example:42070": false,
		"127.0.0.1:80":       false,
		"127.0.0.1":          false,
		"192.168.1.5:42070":  false,
		"127.0.0.2:42070":    false,
		"":                   false,
	} {
		hr := httptest.NewRequestWithContext(t.Context(), "GET", "/api/v1/health", nil)
		hr.Host = host
		w := httptest.NewRecorder()
		ts.srv.Handler().ServeHTTP(w, hr)
		if got := w.Code == http.StatusOK; got != ok {
			t.Errorf("Host %q: status %d", host, w.Code)
		}
		if !ok && !strings.Contains(w.Body.String(), "forbidden_host") {
			t.Errorf("Host %q: body %s", host, w.Body)
		}
	}
}

func TestHostOnAWildcardListen(t *testing.T) {
	s := New(Options{Core: newTestServer(t, "").srv.core, Listen: "0.0.0.0:42070", Password: testPassword})
	for host, ok := range map[string]bool{
		"192.168.1.5:42070": true, "127.0.0.1:42070": true, "[fe80::1]:42070": true,
		"nas.local:42070": false, "192.168.1.5:9": false,
	} {
		if got := s.hostAllowed(host); got != ok {
			t.Errorf("hostAllowed(%q) = %v", host, got)
		}
	}
	lan := New(Options{Core: s.core, Listen: "192.168.1.5:42070", Password: testPassword})
	if !lan.hostAllowed("192.168.1.5:42070") || lan.hostAllowed("192.168.1.6:42070") {
		t.Error("host check of a LAN listen address")
	}
}

func TestPreflightAndOriginAreRefused(t *testing.T) {
	ts := newTestServer(t, "")
	resp, body := ts.do(req{method: "OPTIONS", path: "/api/v1/downloads", header: map[string]string{
		"Origin": "https://evil.example", "Access-Control-Request-Method": "POST",
	}})
	expect(t, resp, body, http.StatusForbidden, "preflight_refused")

	for _, origin := range []string{"https://evil.example", "http://evil.example", "null", "http://localhost:42070", "https://127.0.0.1:42070"} {
		resp, body = ts.do(req{method: "GET", path: "/api/v1/downloads", header: map[string]string{"Origin": origin}})
		expect(t, resp, body, http.StatusForbidden, "forbidden_origin")
	}
	resp, body = ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"sintel"}`, header: map[string]string{"Origin": "http://evil.example"}})
	expect(t, resp, body, http.StatusForbidden, "forbidden_origin")

	resp, body = ts.do(req{method: "GET", path: "/api/v1/downloads", header: map[string]string{"Origin": "http://127.0.0.1:42070"}})
	expect(t, resp, body, http.StatusOK, "")
}

func TestContentTypeIsChecked(t *testing.T) {
	ts := newTestServer(t, "")
	ts.engine.items = []torrent.Status{{ID: hashA, State: torrent.StateDownloading}}
	resp, body := ts.do(req{method: "POST", path: "/api/v1/search", body: "query=sintel", header: map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	}})
	expect(t, resp, body, http.StatusUnsupportedMediaType, "unsupported_media_type")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"sintel"}`, header: map[string]string{"Content-Type": ""}})
	expect(t, resp, body, http.StatusUnsupportedMediaType, "unsupported_media_type")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"sintel"}`, header: map[string]string{"Content-Type": "text/plain"}})
	expect(t, resp, body, http.StatusUnsupportedMediaType, "unsupported_media_type")
	resp, body = ts.do(req{method: "DELETE", path: "/api/v1/downloads/" + hashA, body: `{"delete_files":true}`, header: map[string]string{"Content-Type": "multipart/form-data; boundary=x"}})
	expect(t, resp, body, http.StatusUnsupportedMediaType, "unsupported_media_type")
	// A body-less POST carries no type; a form type is refused even then.
	resp, body = ts.do(req{method: "POST", path: "/api/v1/downloads/" + hashA + "/pause"})
	expect(t, resp, body, http.StatusOK, "")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/downloads/" + hashA + "/resume", header: map[string]string{"Content-Type": "application/x-www-form-urlencoded"}})
	expect(t, resp, body, http.StatusUnsupportedMediaType, "unsupported_media_type")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"sintel"}`, header: map[string]string{"Content-Type": "application/json; charset=utf-8"}})
	expect(t, resp, body, http.StatusOK, "")
}

func TestBodyRules(t *testing.T) {
	ts := newTestServer(t, "")
	resp, body := ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"sintel","folder":"/etc"}`})
	expect(t, resp, body, http.StatusBadRequest, "invalid_json")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"sintel"} {"query":"x"}`})
	expect(t, resp, body, http.StatusBadRequest, "invalid_json")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/search", body: `[1,2]`})
	expect(t, resp, body, http.StatusBadRequest, "invalid_json")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"` + strings.Repeat("x", MaxBodyBytes) + `"}`})
	expect(t, resp, body, http.StatusRequestEntityTooLarge, "body_too_large")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/search", body: ` `})
	expect(t, resp, body, http.StatusBadRequest, "bad_request")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"   "}`})
	expect(t, resp, body, http.StatusBadRequest, "bad_request")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"` + strings.Repeat("x", 201) + `"}`})
	expect(t, resp, body, http.StatusBadRequest, "bad_request")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"sintel","limit":101}`})
	expect(t, resp, body, http.StatusBadRequest, "bad_request")
	resp, body = ts.do(req{method: "GET", path: "/api/v1/nothing"})
	expect(t, resp, body, http.StatusNotFound, "not_found")
	resp, body = ts.do(req{method: "PUT", path: "/api/v1/downloads"})
	expect(t, resp, body, http.StatusNotFound, "not_found")
}

func TestPassword(t *testing.T) {
	ts := newTestServer(t, testPassword)
	resp, body := ts.do(req{method: "GET", path: "/api/v1/status"})
	expect(t, resp, body, http.StatusOK, "")
	resp, body = ts.do(req{method: "GET", path: "/api/v1/status", header: map[string]string{"Authorization": "bearer " + testPassword}})
	expect(t, resp, body, http.StatusOK, "")

	basic := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	basic.SetBasicAuth("anyone", testPassword)
	resp, body = ts.do(req{method: "GET", path: "/api/v1/status", header: map[string]string{"Authorization": basic.Header.Get("Authorization")}})
	expect(t, resp, body, http.StatusOK, "")
	basic.SetBasicAuth(testPassword, "wrong")
	resp, body = ts.do(req{method: "GET", path: "/api/v1/status", header: map[string]string{"Authorization": basic.Header.Get("Authorization")}})
	expect(t, resp, body, http.StatusUnauthorized, "unauthorized")

	resp, body = ts.do(req{method: "GET", path: "/api/v1/status", header: map[string]string{"Authorization": "Bearer " + testPassword + "x"}})
	expect(t, resp, body, http.StatusUnauthorized, "unauthorized")
	if resp.Header().Get("WWW-Authenticate") == "" {
		t.Error("401 without WWW-Authenticate")
	}
	resp, body = ts.do(req{method: "GET", path: "/api/v1/status", header: map[string]string{"Authorization": ""}})
	expect(t, resp, body, http.StatusUnauthorized, "unauthorized")
}

func TestWrongPasswordsAreLimited(t *testing.T) {
	ts := newTestServer(t, testPassword)
	wrong := map[string]string{"Authorization": "Bearer nope"}
	// Two failures earlier fall out of the one-minute window.
	for range 2 {
		ts.do(req{method: "GET", path: "/api/v1/status", header: wrong})
	}
	ts.advance(61 * time.Second)
	for i := range 4 {
		resp, body := ts.do(req{method: "GET", path: "/api/v1/status", header: wrong})
		expect(t, resp, body, http.StatusUnauthorized, "unauthorized")
		if t.Failed() {
			t.Fatalf("attempt %d", i)
		}
	}
	resp, _ := ts.do(req{method: "GET", path: "/api/v1/status"})
	if resp.Code != http.StatusOK {
		t.Fatalf("right password after four failures: %d", resp.Code)
	}
	resp, body := ts.do(req{method: "GET", path: "/api/v1/status", header: wrong})
	expect(t, resp, body, http.StatusUnauthorized, "unauthorized")

	resp, body = ts.do(req{method: "GET", path: "/api/v1/status"})
	expect(t, resp, body, http.StatusTooManyRequests, "too_many_attempts")
	if resp.Header().Get("Retry-After") != "60" {
		t.Errorf("Retry-After = %q", resp.Header().Get("Retry-After"))
	}
	// Another client is not affected; health stays open.
	resp, body = ts.do(req{method: "GET", path: "/api/v1/status", header: map[string]string{"RemoteAddr": "127.0.0.2:4000"}})
	expect(t, resp, body, http.StatusOK, "")
	resp, body = ts.do(req{method: "GET", path: "/api/v1/health", header: wrong})
	expect(t, resp, body, http.StatusOK, "")

	ts.advance(61 * time.Second)
	resp, body = ts.do(req{method: "GET", path: "/api/v1/status"})
	expect(t, resp, body, http.StatusOK, "")
}

func TestNoPasswordInLogs(t *testing.T) {
	ts := newTestServer(t, testPassword)
	ts.do(req{method: "GET", path: "/api/v1/status"})
	ts.do(req{method: "GET", path: "/api/v1/status", header: map[string]string{"Authorization": "Bearer " + testPassword + "-wrong"}})
	ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"sintel"}`})
	logs := ts.logs.String()
	if !strings.Contains(logs, "api: request") {
		t.Fatalf("requests not logged:\n%s", logs)
	}
	for _, leak := range []string{testPassword, "Authorization", "Bearer"} {
		if strings.Contains(logs, leak) {
			t.Errorf("log contains %q:\n%s", leak, logs)
		}
	}
}

func TestCheckListen(t *testing.T) {
	if err := CheckListen("0.0.0.0:42070", ""); err == nil || !strings.Contains(err.Error(), "api.password") {
		t.Errorf("wildcard without password: %v", err)
	}
	if err := CheckListen("192.168.1.5:42070", ""); err == nil || !strings.Contains(err.Error(), config.EnvAPIPassword) {
		t.Errorf("LAN without password: %v", err)
	}
	for _, ok := range []struct {
		addr string
		pw   config.Secret
	}{{"127.0.0.1:42070", ""}, {"localhost:42070", ""}, {"[::1]:42070", ""}, {"0.0.0.0:42070", "pw"}} {
		if err := CheckListen(ok.addr, ok.pw); err != nil {
			t.Errorf("CheckListen(%q) = %v", ok.addr, err)
		}
	}
	if _, err := Start(Options{Listen: "0.0.0.0:1"}); err == nil {
		t.Error("started on every address without a password")
	}
}

func TestStartReportsABusyPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	defer ln.Close()
	_, err = Start(Options{Core: newTestServer(t, "").srv.core, Listen: ln.Addr().String()})
	if err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Errorf("err = %v", err)
	}
}

func TestServerLifecycle(t *testing.T) {
	ts := newTestServer(t, "")
	if _, err := Start(Options{Core: ts.srv.core, Listen: "127.0.0.1:0"}); err == nil {
		t.Fatal("port 0 accepted")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	srv := New(Options{Core: ts.srv.core, Listen: "127.0.0.1:1"})
	srv.Serve(ln)
	hs := srv.http
	if hs.ReadHeaderTimeout != 5*time.Second || hs.ReadTimeout != 15*time.Second || hs.WriteTimeout != 30*time.Second || hs.IdleTimeout != 60*time.Second {
		t.Errorf("timeouts = %v %v %v %v", hs.ReadHeaderTimeout, hs.ReadTimeout, hs.WriteTimeout, hs.IdleTimeout)
	}
	hreq, _ := http.NewRequestWithContext(t.Context(), "GET", "http://"+srv.Addr()+"/api/v1/health", http.NoBody)
	resp, err := http.DefaultClient.Do(hreq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("health over the network: %d", resp.StatusCode)
	}
	if err := srv.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if srv.Err() != nil {
		t.Errorf("Err after Shutdown = %v", srv.Err())
	}
	if resp, err := http.DefaultClient.Do(hreq); err == nil {
		_ = resp.Body.Close()
		t.Error("server still answers after Shutdown")
	}
}

// TestShutdownClosesConnectionsWithoutARequest opens a connection that
// sends nothing, as an HTTP client may when it dials ahead, and checks
// that Shutdown neither waits for it nor fails.
func TestShutdownClosesConnectionsWithoutARequest(t *testing.T) {
	ts := newTestServer(t, "")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	srv := New(Options{Core: ts.srv.core, Listen: "127.0.0.1:1"})
	srv.Serve(ln)
	conn, err := net.Dial("tcp", srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// The server sees the connection only once it has accepted it.
	deadline := time.Now().Add(2 * time.Second)
	for {
		srv.freshMu.Lock()
		n := len(srv.fresh)
		srv.freshMu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("connections without a request = %d, want 1", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	start := time.Now()
	if err := srv.Shutdown(); err != nil {
		t.Fatalf("Shutdown = %v", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("Shutdown took %v", took)
	}
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Error("the connection is still open after Shutdown")
	}
}

// TestReadyRunsBeforeTheFirstRequestIsServed sends a request from inside
// Ready and checks that it is answered only once Ready has returned.
func TestReadyRunsBeforeTheFirstRequestIsServed(t *testing.T) {
	ts := newTestServer(t, "")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	answered := make(chan int, 1)
	var readyAddr string
	srv, err := Start(Options{Core: ts.srv.core, Listen: addr, Ready: func(a string) {
		readyAddr = a
		go func() {
			hreq, _ := http.NewRequestWithContext(t.Context(), "GET", "http://"+a+"/api/v1/health", http.NoBody)
			resp, err := http.DefaultClient.Do(hreq)
			if err != nil {
				answered <- -1
				return
			}
			_ = resp.Body.Close()
			answered <- resp.StatusCode
		}()
		select {
		case code := <-answered:
			t.Errorf("a request was answered (%d) before Ready returned", code)
		case <-time.After(300 * time.Millisecond):
		}
	}})
	if err != nil {
		t.Skip(err)
	}
	defer func() { _ = srv.Shutdown() }()
	if readyAddr != srv.Addr() {
		t.Errorf("Ready got %q, the server listens on %q", readyAddr, srv.Addr())
	}
	select {
	case code := <-answered:
		if code != http.StatusOK {
			t.Errorf("request after Ready = %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the request was never answered")
	}
}
