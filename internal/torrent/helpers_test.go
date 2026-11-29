package torrent

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/store"
)

// waitTimeout bounds every wait for library activity.
const waitTimeout = 30 * time.Second

// fakeClock only moves when told to; its tickers never fire, so tests run
// the engine's periodic work explicitly.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func (c *fakeClock) NewTicker(time.Duration) Ticker { return fakeTicker{} }

type fakeTicker struct{}

func (fakeTicker) C() <-chan time.Time { return nil }
func (fakeTicker) Stop()               {}

// env is one engine's directories and dependencies, reusable across
// restarts.
type env struct {
	t        *testing.T
	dir      string
	paths    config.Paths
	download string
	clock    *fakeClock
	cfg      config.Torrent
	lookup   InterfaceLookup
	logger   *slog.Logger
	m        *Manager
	events   *eventLog
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	return &env{
		t:   t,
		dir: dir,
		paths: config.Paths{
			DataDir:            data,
			StateFile:          filepath.Join(data, "state.json"),
			TorrentsDir:        filepath.Join(data, "torrents"),
			PieceCompletionDir: data,
		},
		download: filepath.Join(dir, "downloads"),
		clock:    newFakeClock(),
		cfg:      config.Torrent{MaxActive: 3, SeedRatio: 1, SeedTime: 0},
	}
}

func testLogger() *slog.Logger {
	if os.Getenv("TORRENT_TEST_LOG") != "" {
		return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return slog.New(slog.DiscardHandler)
}

func (e *env) log() *slog.Logger {
	if e.logger != nil {
		return e.logger
	}
	return testLogger()
}

// start opens the store and starts an engine; it is closed at test end.
func (e *env) start() {
	e.t.Helper()
	st, err := store.Open(e.paths.StateFile)
	if err != nil {
		e.t.Fatal(err)
	}
	m, err := New(Options{
		Config:          e.cfg,
		DownloadDir:     e.download,
		Paths:           e.paths,
		HTTP:            httpx.New(httpx.Options{}),
		Logger:          e.log(),
		Store:           st,
		Clock:           e.clock,
		Interfaces:      e.lookup,
		NoPeerDiscovery: true,
		TestNetwork:     true,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	e.m = m
	e.events = newEventLog(m)
	e.t.Cleanup(func() { _ = m.Close() })
}

func (e *env) stop() {
	e.t.Helper()
	if err := e.m.Close(); err != nil {
		e.t.Fatal(err)
	}
}

// tick runs one sampling pass after advancing the fake clock by d.
func (e *env) tick(d time.Duration) {
	e.t.Helper()
	e.clock.Advance(d)
	if err := e.m.call(func() error { e.m.tick(); return nil }); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) checkNetwork() {
	e.t.Helper()
	if err := e.m.call(func() error { e.m.checkNetwork(); return nil }); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) status(id ID) Status {
	e.t.Helper()
	snap := e.m.Snapshot()
	for i := range snap {
		if snap[i].ID == id {
			return snap[i]
		}
	}
	e.t.Fatalf("no status for %s", id)
	return Status{}
}

// loadedTorrents counts torrents inside the library client.
func (e *env) loadedTorrents() int {
	n := 0
	_ = e.m.call(func() error {
		if e.m.sess != nil {
			n = len(e.m.sess.cl.Torrents())
		}
		return nil
	})
	return n
}

// eventLog records every event of a manager.
type eventLog struct {
	mu     sync.Mutex
	events []EngineEvent
	change chan struct{}
}

func newEventLog(m *Manager) *eventLog {
	l := &eventLog{change: make(chan struct{})}
	go func() {
		for ev := range m.Events() {
			l.mu.Lock()
			l.events = append(l.events, ev)
			close(l.change)
			l.change = make(chan struct{})
			l.mu.Unlock()
		}
	}()
	return l
}

func (l *eventLog) count(kind EventKind, id ID) (int, chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, ev := range l.events {
		if ev.Kind == kind && ev.ID == id {
			n++
		}
	}
	return n, l.change
}

// wait blocks until at least n events of kind for id were seen.
func (e *env) waitEvent(kind EventKind, id ID, n int) {
	e.t.Helper()
	deadline := time.After(waitTimeout)
	for {
		got, change := e.events.count(kind, id)
		if got >= n {
			return
		}
		select {
		case <-change:
		case <-deadline:
			e.t.Fatalf("timed out waiting for %v event %d for %q; status %+v", kind, n, id, e.m.Snapshot())
		}
	}
}

func (e *env) seen(kind EventKind, id ID) int {
	n, _ := e.events.count(kind, id)
	return n
}

// content is a generated torrent payload.
type content struct {
	name  string
	files []contentFile
}

type contentFile struct {
	path string // slash-separated, relative to the torrent root
	size int
}

// build writes the payload under dir and returns its metainfo and data.
func (c content) build(t *testing.T, dir string) (*metainfo.MetaInfo, map[string][]byte) {
	t.Helper()
	root := filepath.Join(dir, c.name)
	data := make(map[string][]byte)
	for _, f := range c.files {
		b := make([]byte, f.size)
		_, _ = rand.Read(b)
		p := filepath.Join(root, filepath.FromSlash(f.path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		data[f.path] = b
	}
	info := metainfo.Info{PieceLength: 32 << 10}
	if err := info.BuildFromFilePath(root); err != nil {
		t.Fatal(err)
	}
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	return &metainfo.MetaInfo{InfoBytes: ib}, data
}

func serveMetainfo(t *testing.T, mi *metainfo.MetaInfo) *httptest.Server {
	t.Helper()
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(buf.Bytes())
	}))
	t.Cleanup(srv.Close)
	return srv
}

func magnetOf(mi *metainfo.MetaInfo) string {
	return fmt.Sprintf("magnet:?xt=urn:btih:%s", mi.HashInfoBytes().HexString())
}

// seeder starts an engine that holds c's data and seeds it.
func seeder(t *testing.T, c content) (*env, *metainfo.MetaInfo, map[string][]byte, ID) {
	t.Helper()
	s := newEnv(t)
	s.cfg.SeedRatio = 1000
	mi, data := c.build(t, s.download)
	srv := serveMetainfo(t, mi)
	s.start()
	id, err := s.m.Add(t.Context(), AddRequest{TorrentURL: srv.URL + "/x.torrent", SwarmSeeders: -1, SwarmLeechers: -1})
	if err != nil {
		t.Fatal(err)
	}
	s.waitEvent(EventCompleted, id, 1)
	return s, mi, data, id
}

// peerAddr is the seeder's peer address.
func peerAddr(t *testing.T, e *env) string {
	t.Helper()
	for _, a := range e.m.ListenAddrs() {
		if host, _, err := net.SplitHostPort(a); err == nil && net.ParseIP(host) != nil {
			return a
		}
	}
	t.Fatal("seeder has no listen address")
	return ""
}

func readFile(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// goroutinesSettle waits until the goroutine count drops to at most n.
func goroutinesSettle(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for runtime.NumGoroutine() > n {
		if time.Now().After(deadline) {
			buf := make([]byte, 1<<20)
			buf = buf[:runtime.Stack(buf, true)]
			t.Fatalf("goroutines: %d > %d\n%s", runtime.NumGoroutine(), n, buf)
		}
		runtime.Gosched()
		time.Sleep(10 * time.Millisecond)
	}
}

// loopbackName returns the loopback interface name ("lo0" on macOS, "lo" on
// Linux).
func loopbackName(t *testing.T) string {
	t.Helper()
	ifs, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, ifi := range ifs {
		if ifi.Flags&net.FlagLoopback != 0 && ifi.Flags&net.FlagUp != 0 {
			return ifi.Name
		}
	}
	t.Skip("no loopback interface")
	return ""
}

// stableGoroutines waits until the goroutine count stops changing and
// returns it.
func stableGoroutines() int {
	n, same := runtime.NumGoroutine(), 0
	for deadline := time.Now().Add(5 * time.Second); same < 5 && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
		if c := runtime.NumGoroutine(); c == n {
			same++
		} else {
			n, same = c, 0
		}
	}
	return n
}

// captureHandler records every record it is asked to handle.
type captureHandler struct {
	level   slog.Level
	mu      sync.Mutex
	records []slog.Record
}

func (h *captureHandler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.level }

func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	h.records = append(h.records, r)
	h.mu.Unlock()
	return nil
}

func (h *captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureHandler) WithGroup(string) slog.Handler      { return h }

func (h *captureHandler) count(msg string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for i := range h.records {
		if h.records[i].Message == msg {
			n++
		}
	}
	return n
}

// waitFor polls cond, running a sampling pass between checks, until it
// holds. Used where the library offers no notification.
func (e *env) waitFor(what string, cond func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for !cond() {
		if time.Now().After(deadline) {
			e.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
		e.tick(0)
	}
}
