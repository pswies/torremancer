package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/torrent"
)

// offline keeps the engine started by Run off the network for one test.
func offline(t *testing.T) {
	t.Helper()
	adjustEngine = func(o *torrent.Options) {
		o.NoPeerDiscovery = true
		o.TestNetwork = true
	}
	t.Cleanup(func() { adjustEngine = nil })
}

// isolate points the config and data folders at a new temp directory.
func isolate(t *testing.T) (configFile, dataDir string) {
	t.Helper()
	xdg := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", filepath.Join(xdg, "data"))
	clearSecretEnv(t)
	return filepath.Join(xdg, "torremancer", "config.toml"), filepath.Join(xdg, "data", "torremancer")
}

// clearSecretEnv empties every environment variable that sets a secret,
// under its current and its former name.
func clearSecretEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{config.EnvAPIPassword, config.EnvOpenSubtitlesAPIKey, config.EnvOpenSubtitlesUsername, config.EnvOpenSubtitlesPassword} {
		t.Setenv(name, "")
		t.Setenv(config.FormerEnvName(name), "")
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

// lockedBuffer is a bytes.Buffer safe to read while Run writes to it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func get(t *testing.T, url, password string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "GET", url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	if password != "" {
		req.Header.Set("Authorization", "Bearer "+password)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestServeFirstRun(t *testing.T) {
	offline(t)
	configFile, dataDir := isolate(t)
	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stdout, stderr := &lockedBuffer{}, &lockedBuffer{}
	done := make(chan int, 1)
	go func() { done <- Run(ctx, []string{"serve", "--listen", addr}, stdout, stderr) }()

	deadline := time.Now().Add(20 * time.Second)
	for {
		if code, _ := get(t, "http://"+addr+"/api/v1/health", ""); code == http.StatusOK {
			break
		}
		select {
		case code := <-done:
			t.Fatalf("serve exited with %d: %s", code, stderr.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("API did not come up; stdout %q stderr %q", stdout.String(), stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	code, body := get(t, "http://"+addr+"/api/v1/status", "")
	if code != http.StatusOK || !strings.Contains(body, `"configured":false`) {
		t.Errorf("status = %d %s", code, body)
	}
	data, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"languages = []", "general_sites = ''", "[api]\nenabled = false\nlisten = '127.0.0.1:42070'\npassword = ''"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("config file lacks %q:\n%s", want, data)
		}
	}
	// The data folder is locked while serve runs.
	if _, err := lockDataDir(dataDir); err == nil {
		t.Error("data folder not locked")
	}

	cancel()
	select {
	case code := <-done:
		if code != ExitOK {
			t.Errorf("exit code %d, stderr %q", code, stderr.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatal("serve did not stop")
	}
	out := stdout.String()
	for _, want := range []string{
		"wrote the default config file " + configFile,
		"no subtitle languages are set, so subtitles are skipped until subtitles.languages is filled in",
		"API listening on http://" + addr + "/api/v1",
		"stopping", "stopped",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if code, _ := get(t, "http://"+addr+"/api/v1/health", ""); code != 0 {
		t.Errorf("API still answers after serve stopped: %d", code)
	}
	if n := strings.Count(stderr.String(), generalSitesHint(configFile)); n != 1 {
		t.Errorf("stderr carries the general sites hint %d times:\n%s", n, stderr.String())
	}
	held, err := lockDataDir(dataDir)
	if err != nil {
		t.Errorf("lock not released: %v", err)
	} else {
		_ = held.release()
	}

	// A second run finds the file and starts again with the password from
	// the environment.
	t.Setenv(config.EnvAPIPassword, "pw")
	ctx2, cancel2 := context.WithCancel(context.Background())
	stdout2 := &lockedBuffer{}
	go func() { done <- Run(ctx2, []string{"serve", "--listen", addr}, stdout2, stderr) }()
	deadline = time.Now().Add(20 * time.Second)
	for {
		if code, _ := get(t, "http://"+addr+"/api/v1/health", ""); code == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("second run did not come up: %s", stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if code, _ := get(t, "http://"+addr+"/api/v1/status", ""); code != http.StatusUnauthorized {
		t.Errorf("status without the password: %d", code)
	}
	if code, _ := get(t, "http://"+addr+"/api/v1/status", "pw"); code != http.StatusOK {
		t.Errorf("status with the password: %d", code)
	}
	cancel2()
	if code := <-done; code != ExitOK {
		t.Errorf("second run exit code %d", code)
	}
	if strings.Contains(stdout2.String(), "wrote the default config file") {
		t.Error("second run wrote the config file again")
	}
}

// serveUntilUp runs serve on addr until the API answers, returns the body
// of GET /api/v1/indexers, then stops serve.
func serveUntilUp(t *testing.T, addr string, stdout, stderr io.Writer) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- Run(ctx, []string{"serve", "--listen", addr}, stdout, stderr) }()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if code, _ := get(t, "http://"+addr+"/api/v1/health", ""); code == http.StatusOK {
			break
		}
		select {
		case code := <-done:
			t.Fatalf("serve exited with %d", code)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("API did not come up")
		}
		time.Sleep(20 * time.Millisecond)
	}
	_, body := get(t, "http://"+addr+"/api/v1/indexers", "")
	cancel()
	if code := <-done; code != ExitOK {
		t.Errorf("exit code %d", code)
	}
	return body
}

func TestServeGeneralSites(t *testing.T) {
	for _, tt := range []struct {
		name, value string
		hint, on    bool
	}{
		{"not decided", "", true, false},
		{"off", "off", false, false},
		{"on", "on", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			offline(t)
			configFile, dataDir := isolate(t)
			if err := os.MkdirAll(filepath.Dir(configFile), 0o700); err != nil {
				t.Fatal(err)
			}
			file := fmt.Sprintf("[search]\ngeneral_sites = %q\n[subtitles]\nlanguages = [\"en\"]\n", tt.value)
			if err := os.WriteFile(configFile, []byte(file), 0o600); err != nil {
				t.Fatal(err)
			}
			stdout, stderr := &lockedBuffer{}, &lockedBuffer{}
			body := serveUntilUp(t, freeAddr(t), stdout, stderr)

			hint := generalSitesHint(configFile)
			if want := "General torrent sites are off. To search them too, set search.general_sites = \"on\" in " + configFile +
				"; you are responsible for what you download."; hint != want {
				t.Errorf("hint = %q", hint)
			}
			want := 0
			if tt.hint {
				want = 1
			}
			if n := strings.Count(stderr.String(), hint); n != want {
				t.Errorf("stderr carries the hint %d times, want %d:\n%s", n, want, stderr.String())
			}
			if strings.Contains(stdout.String(), "General torrent sites") {
				t.Errorf("stdout carries the hint:\n%s", stdout.String())
			}
			logData, err := os.ReadFile(filepath.Join(dataDir, "torremancer.log"))
			if err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(string(logData), "General torrent sites are off"); n != want {
				t.Errorf("log carries the hint %d times, want %d", n, want)
			}

			var list struct {
				Indexers []struct {
					ID      string `json:"id"`
					Content string `json:"content"`
					Enabled bool   `json:"enabled"`
				} `json:"indexers"`
			}
			if err := json.Unmarshal([]byte(body), &list); err != nil {
				t.Fatalf("indexers: %v: %s", err, body)
			}
			seen := 0
			for _, ix := range list.Indexers {
				switch ix.ID {
				case "yts", "apibay":
					seen++
					if ix.Content != "general" || ix.Enabled != tt.on {
						t.Errorf("%s: content %q, enabled %v", ix.ID, ix.Content, ix.Enabled)
					}
				case "linuxtracker":
					seen++
					if ix.Content != "open" || !ix.Enabled {
						t.Errorf("%s: content %q, enabled %v", ix.ID, ix.Content, ix.Enabled)
					}
				}
			}
			if seen != 3 {
				t.Errorf("indexers = %s", body)
			}
			data, err := os.ReadFile(configFile)
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != file {
				t.Errorf("serve changed the config file:\n%s", data)
			}
		})
	}
}

func TestServeRefusals(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		code   int
		stderr string
	}{
		{"bad listen flag", []string{"serve", "--listen", "example.org:1"}, ExitUsage, "--listen: the host must be an IP address"},
		{"listen without a value", []string{"serve", "--listen"}, ExitUsage, "flag needs an argument"},
		{"extra argument", []string{"serve", "now"}, ExitUsage, "serve takes no arguments"},
		{"public address without a password", []string{"serve", "--listen", "0.0.0.0:42999"}, ExitError, "set api.password"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			offline(t)
			configFile, _ := isolate(t)
			var stdout, stderr bytes.Buffer
			if code := Run(context.Background(), tt.args, &stdout, &stderr); code != tt.code {
				t.Errorf("exit code %d, want %d; stderr %q", code, tt.code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tt.stderr) {
				t.Errorf("stderr = %q, want %q", stderr.String(), tt.stderr)
			}
			if _, err := os.Stat(configFile); err == nil {
				t.Error("a refused serve wrote the config file")
			}
		})
	}
}

func TestServeSecondInstanceIsRefused(t *testing.T) {
	offline(t)
	_, dataDir := isolate(t)
	held, err := lockDataDir(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.release() }()
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), []string{"serve", "--listen", freeAddr(t)}, &stdout, &stderr); code != ExitError {
		t.Fatalf("exit code %d", code)
	}
	if !strings.Contains(stderr.String(), "another torremancer is using the data directory") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

func TestServeBusyPort(t *testing.T) {
	offline(t)
	_, dataDir := isolate(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	defer ln.Close()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"serve", "--listen", ln.Addr().String()}, &stdout, &stderr)
	if code != ExitError || !strings.Contains(stderr.String(), "is already in use") {
		t.Fatalf("exit code %d, stderr %q", code, stderr.String())
	}
	held, err := lockDataDir(dataDir)
	if err != nil {
		t.Fatalf("lock kept after a failed start: %v", err)
	}
	_ = held.release()
}

func TestTUIAPIStartFailureIsReported(t *testing.T) {
	offline(t)
	isolate(t)
	env, closeEnv, err := setup("", false, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer closeEnv()
	rt, err := startRuntime(t.Context(), env, nil)
	if err != nil {
		t.Fatal(err)
	}
	rt.startPump(func(torrent.EngineEvent) {})
	defer func() { _ = rt.close() }()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	defer ln.Close()
	srv, st := startTUIAPI(rt, ln.Addr().String())
	if srv != nil || !strings.Contains(st.Err, "already in use") || st.Addr != ln.Addr().String() {
		t.Errorf("busy port: %v %+v", srv, st)
	}
	srv, st = startTUIAPI(rt, "0.0.0.0:42999")
	if srv != nil || !strings.Contains(st.Err, "api.password") {
		t.Errorf("public address: %v %+v", srv, st)
	}
	addr := freeAddr(t)
	srv, st = startTUIAPI(rt, addr)
	if srv == nil || st.Err != "" || st.Addr != addr {
		t.Fatalf("free port: %+v", st)
	}
	if code, _ := get(t, fmt.Sprintf("http://%s/api/v1/downloads", addr), ""); code != http.StatusOK {
		t.Errorf("downloads: %d", code)
	}
	if err := srv.Shutdown(); err != nil {
		t.Error(err)
	}
}
