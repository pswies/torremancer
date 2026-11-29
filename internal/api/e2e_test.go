package api

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/core"
	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/store"
	"github.com/pswies/torremancer/internal/torrent"
)

// startEngine starts a real engine on loopback without trackers or DHT.
func startEngine(t *testing.T, dir string) *torrent.Manager {
	t.Helper()
	return startEngineWith(t, dir, nil)
}

// startEngineWith is startEngine with caller as the engine's client for
// torrent URLs given by callers; nil keeps the engine's default.
func startEngineWith(t *testing.T, dir string, caller *httpx.Client) *torrent.Manager {
	t.Helper()
	data := filepath.Join(dir, "data")
	paths := config.Paths{
		DataDir: data, StateFile: filepath.Join(data, "state.json"),
		TorrentsDir: filepath.Join(data, "torrents"), PieceCompletionDir: data,
	}
	st, err := store.Open(paths.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	m, err := torrent.New(torrent.Options{
		Config:          config.Torrent{MaxActive: 3, SeedRatio: 1000},
		DownloadDir:     filepath.Join(dir, "downloads"),
		Paths:           paths,
		HTTP:            httpx.New(httpx.Options{}),
		CallerHTTP:      caller,
		Logger:          slog.New(slog.DiscardHandler),
		Store:           st,
		NoPeerDiscovery: true,
		TestNetwork:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m
}

func waitState(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestEndToEnd downloads a torrent from a second engine on loopback,
// driven only through the HTTP API.
func TestEndToEnd(t *testing.T) {
	// The seeding engine holds a small film.
	seedDir := t.TempDir()
	root := filepath.Join(seedDir, "downloads", "Sintel.2010.720p")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	video := make([]byte, 300<<10)
	_, _ = rand.Read(video)
	if err := os.WriteFile(filepath.Join(root, "Sintel.2010.720p.mkv"), video, 0o644); err != nil {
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
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(buf.Bytes()) }))
	defer files.Close()
	seed := startEngine(t, seedDir)
	sid, err := seed.Add(t.Context(), torrent.AddRequest{TorrentURL: files.URL + "/x.torrent", SwarmSeeders: -1, SwarmLeechers: -1})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, "the seeder to verify its data", func() bool {
		snap := seed.Snapshot()
		return len(snap) == 1 && snap[0].State == torrent.StateSeeding
	})
	var peer string
	for _, a := range seed.ListenAddrs() {
		if host, _, err := net.SplitHostPort(a); err == nil && net.ParseIP(host) != nil {
			peer = a
		}
	}
	if peer == "" {
		t.Fatal("seeder has no listen address")
	}

	// The engine under test, behind the API with a password.
	dlDir := t.TempDir()
	eng := startEngine(t, dlDir)
	subs := &fakeSubs{}
	svc := core.New(core.Options{
		Searcher: &fakeSearcher{}, Interpreter: release.New(config.Default().Quality),
		Engine: eng, Subtitles: subs, Languages: func() []string { return []string{"en"} },
	})
	go func() {
		for ev := range eng.Events() {
			svc.EngineEvent(ev)
		}
	}()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	srv := New(Options{Core: svc, Listen: ln.Addr().String(), Password: testPassword, DownloadDir: dlDir})
	srv.Serve(ln)
	defer func() { _ = srv.Shutdown() }()
	base := "http://" + srv.Addr() + "/api/v1"

	call := func(method, path, body string, want int) map[string]any {
		t.Helper()
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		hr, err := http.NewRequestWithContext(t.Context(), method, base+path, rd)
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			hr.Header.Set("Content-Type", "application/json")
		}
		hr.Header.Set("Authorization", "Bearer "+testPassword)
		resp, err := http.DefaultClient.Do(hr)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != want {
			t.Fatalf("%s %s: %d %v, want %d", method, path, resp.StatusCode, out, want)
		}
		return out
	}

	magnet := "magnet:?xt=urn:btih:" + string(sid) + "&dn=Sintel.2010.720p"
	added := call("POST", "/downloads", `{"magnet":"`+magnet+`"}`, http.StatusCreated)
	id := obj(added["download"])["id"].(string)
	if id != string(sid) {
		t.Fatalf("id %s, want %s", id, sid)
	}
	call("POST", "/downloads", `{"magnet":"`+magnet+`"}`, http.StatusConflict)
	if err := eng.AddPeer(torrent.ID(id), peer); err != nil {
		t.Fatal(err)
	}
	waitState(t, "the download to complete", func() bool {
		d := obj(call("GET", "/downloads/"+id, "", http.StatusOK)["download"])
		return d["state"] == "seeding" && d["progress"] == 1.0
	})
	d := obj(call("GET", "/downloads/"+id, "", http.StatusOK)["download"])
	got := list(d["files"])
	if len(got) != 1 || obj(got[0])["path"] != "Sintel.2010.720p.mkv" || obj(got[0])["progress"] != 1.0 {
		t.Errorf("files = %v", got)
	}
	data, err := os.ReadFile(filepath.Join(d["path"].(string), "Sintel.2010.720p.mkv"))
	if err != nil || !bytes.Equal(data, video) {
		t.Fatalf("downloaded file differs: %v", err)
	}
	waitState(t, "subtitles to be fetched on completion", func() bool {
		subs.mu.Lock()
		defer subs.mu.Unlock()
		return len(subs.jobs) == 1
	})

	if st := obj(call("POST", "/downloads/"+id+"/pause", "", http.StatusOK)["download"])["state"]; st != "paused" {
		t.Errorf("after pause: %v", st)
	}
	call("POST", "/downloads/"+id+"/resume", "", http.StatusOK)
	waitState(t, "seeding again", func() bool {
		return obj(call("GET", "/downloads/"+id, "", http.StatusOK)["download"])["state"] == "seeding"
	})
	call("POST", "/downloads/"+id+"/subtitles", `{"languages":["pl"]}`, http.StatusAccepted)

	status := call("GET", "/status", "", http.StatusOK)
	if obj(status["downloads"])["total"] != 1.0 {
		t.Errorf("status = %v", status)
	}
	call("DELETE", "/downloads/"+id, `{"delete_files":true}`, http.StatusOK)
	if _, err := os.Stat(d["path"].(string)); !os.IsNotExist(err) {
		t.Errorf("data left behind: %v", err)
	}
	if n := len(list(call("GET", "/downloads", "", http.StatusOK)["downloads"])); n != 0 {
		t.Errorf("%d downloads after removal", n)
	}
}
