package app

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/indexer"
)

const goodResponse = `[
 {"name":"Sintel 1080p","info_hash":"08ADA5A7A6183AAE1E09D831DF6748D566095A10","size":"100","seeders":"5"},
 {"name":"Sintel\u001b]0;pwned\u0007 720p","info_hash":"","size":"","seeders":""}
]`

func userDefinition(id, base, extra string) string {
	return `id: ` + id + `
name: Test ` + id + `
kind: json
categories: [movies]
base_urls: [` + base + `]
search: {path: /q, query: {q: "{{query}}"}}
results:
  rows: "@this"
  fields:
    title: {from: name}
    infohash: {from: info_hash}
    torrent_url: {template: "` + base + `/t/{{name}}"}
    name: {from: name}
    size: {from: size, parse: bytes}
    seeders: {from: seeders, parse: int}
test: {query: sintel}
` + extra
}

// setupIndexers writes user definitions into a fresh config directory and
// returns the run arguments prefix.
func setupIndexers(t *testing.T, defs map[string]string) {
	t.Helper()
	xdg := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", filepath.Join(xdg, "data"))
	dir := filepath.Join(xdg, "torremancer", "indexers")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range defs {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIndexersCheck(t *testing.T) {
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "sintel" {
			t.Errorf("query = %q, want the test query", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(goodResponse))
	}))
	defer good.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer bad.Close()
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	}))
	defer empty.Close()

	setupIndexers(t, map[string]string{
		"good.yaml":    userDefinition("t-good", good.URL, ""),
		"mirror.yaml":  strings.Replace(userDefinition("t-mirror", bad.URL, ""), "base_urls: ["+bad.URL+"]", "base_urls: ["+bad.URL+", "+good.URL+"]", 1),
		"bad.yaml":     userDefinition("t-bad", bad.URL, ""),
		"empty.yaml":   userDefinition("t-empty", empty.URL, ""),
		"invalid.yaml": "id: t-invalid\nbogus: 1\n",
	})

	t.Run("passing indexers", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run(context.Background(), []string{"indexers", "check", "t-good", "t-mirror"}, &stdout, &stderr)
		if code != ExitOK {
			t.Fatalf("exit code %d, stderr %q", code, stderr.String())
		}
		out := stdout.String()
		goodHost := strings.TrimPrefix(good.URL, "http://")
		for _, want := range []string{
			"INDEXER", "MIRROR", "RESULTS",
			"t-good    " + goodHost + "  2        1     1       1     1",
			"t-mirror  " + goodHost,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("stdout missing %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, "\x1b") {
			t.Errorf("stdout carries an escape sequence: %q", out)
		}
		if !strings.Contains(stderr.String(), "skipped invalid definition") || !strings.Contains(stderr.String(), "invalid.yaml") {
			t.Errorf("stderr does not report the invalid file: %q", stderr.String())
		}
	})

	t.Run("failing indexers", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run(context.Background(), []string{"indexers", "check", "t-good", "t-bad", "t-empty"}, &stdout, &stderr)
		if code != ExitError {
			t.Fatalf("exit code %d, want %d", code, ExitError)
		}
		out := stdout.String()
		for _, want := range []string{"403 Forbidden", "no results for test query \"sintel\"", "t-good"} {
			if !strings.Contains(out, want) {
				t.Errorf("stdout missing %q:\n%s", want, out)
			}
		}
		if !strings.Contains(stderr.String(), "2 of 3 indexers failed") {
			t.Errorf("stderr = %q", stderr.String())
		}
	})
}

func TestIndexersList(t *testing.T) {
	setupIndexers(t, map[string]string{
		"apibay.yaml":  userDefinition("apibay", "https://example.org", ""),
		"off.yaml":     userDefinition("t-off", "https://example.org", "enabled: false\n"),
		"invalid.yaml": "id: t-invalid\nkind: ftp\n",
	})
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), []string{"indexers", "list"}, &stdout, &stderr); code != ExitOK {
		t.Fatalf("exit code %d, stderr %q", code, stderr.String())
	}
	lines := map[string]string{}
	for _, l := range strings.Split(stdout.String(), "\n") {
		if f := strings.Fields(l); len(f) > 0 {
			lines[f[0]] = l
		}
	}
	for id, want := range map[string][]string{
		"apibay": {"Test apibay", "json", "movies", "enabled", "user"},
		"t-off":  {"disabled (definition)", "user"},
	} {
		for _, w := range want {
			if !strings.Contains(lines[id], w) {
				t.Errorf("line for %s = %q, want it to contain %q", id, lines[id], w)
			}
		}
	}
	if !strings.Contains(stdout.String(), "embedded") {
		t.Errorf("no embedded definition listed:\n%s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "invalid.yaml") {
		t.Errorf("stderr does not report the invalid file: %q", stderr.String())
	}
}

func TestCheckIndexersTimeout(t *testing.T) {
	done := make(chan struct{})
	defer close(done)
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-done:
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	def, err := indexer.ParseDefinition([]byte(userDefinition("t-slow", slow.URL, "")))
	if err != nil {
		t.Fatal(err)
	}
	client := httpx.New(httpx.Options{RetryDelay: time.Millisecond})
	res := checkIndexers(context.Background(), indexer.NewEngine(client), []*indexer.Definition{def}, 50*time.Millisecond)
	if len(res) != 1 || res[0].Err == nil || !strings.Contains(res[0].Err.Error(), "timed out after 50ms") {
		t.Errorf("results = %+v", res)
	}
}

func TestSelectIndexersSkipsDisabledUnlessNamed(t *testing.T) {
	on, err := indexer.ParseDefinition([]byte(userDefinition("t-on", "https://example.org", "")))
	if err != nil {
		t.Fatal(err)
	}
	off, err := indexer.ParseDefinition([]byte(userDefinition("t-off", "https://example.org", "enabled: false\n")))
	if err != nil {
		t.Fatal(err)
	}
	defs := []*indexer.Definition{on, off}
	if got, _ := selectIndexers(defs, nil, false); len(got) != 1 || got[0] != on {
		t.Errorf("without ids: %v", got)
	}
	if got, _ := selectIndexers(defs, []string{"t-off"}, false); len(got) != 1 || got[0] != off {
		t.Errorf("named: %v", got)
	}
}

func TestSelectIndexersLeavesOutGeneralSitesWhileOff(t *testing.T) {
	general := &indexer.Definition{ID: "general", Enabled: true, Content: indexer.ContentGeneral, Source: indexer.SourceEmbedded}
	open := &indexer.Definition{ID: "open", Enabled: true, Content: indexer.ContentOpen, Source: indexer.SourceEmbedded}
	user := &indexer.Definition{ID: "user", Enabled: true, Content: indexer.ContentGeneral, Source: indexer.SourceUser}
	defs := []*indexer.Definition{general, open, user}
	if got, _ := selectIndexers(defs, nil, false); len(got) != 2 || got[0] != open || got[1] != user {
		t.Errorf("off: %v", got)
	}
	if got, _ := selectIndexers(defs, nil, true); len(got) != 3 {
		t.Errorf("on: %v", got)
	}
	if got, _ := selectIndexers(defs, []string{"general"}, false); len(got) != 1 || got[0] != general {
		t.Errorf("named while off: %v", got)
	}
}

func TestIndexersListGeneralSites(t *testing.T) {
	for _, tt := range []struct {
		name, config, yts string
	}{
		{"not decided", "", "off (general sites)"},
		{"off", "[search]\ngeneral_sites = \"off\"\n", "off (general sites)"},
		{"on", "[search]\ngeneral_sites = \"on\"\n", "enabled"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setupIndexers(t, map[string]string{
				"own.yaml": userDefinition("t-own", "https://example.org", "content: general\n"),
			})
			if tt.config != "" {
				path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "torremancer", "config.toml")
				if err := os.WriteFile(path, []byte(tt.config), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var stdout, stderr bytes.Buffer
			if code := Run(context.Background(), []string{"indexers", "list"}, &stdout, &stderr); code != ExitOK {
				t.Fatalf("exit code %d, stderr %q", code, stderr.String())
			}
			lines := map[string][]string{}
			var header []string
			for _, l := range strings.Split(stdout.String(), "\n") {
				// Columns are separated by at least two spaces.
				var cols []string
				for _, c := range strings.Split(l, "  ") {
					if c = strings.TrimSpace(c); c != "" {
						cols = append(cols, c)
					}
				}
				if len(cols) == 0 {
					continue
				}
				if cols[0] == "ID" {
					header = cols
				}
				lines[cols[0]] = cols
			}
			want := []string{"ID", "NAME", "KIND", "CATEGORIES", "CONTENT", "STATUS", "SOURCE"}
			if strings.Join(header, "|") != strings.Join(want, "|") {
				t.Fatalf("header = %q", header)
			}
			for id, row := range map[string][]string{
				"yts":          {"general", tt.yts, "embedded"},
				"linuxtracker": {"open", "enabled", "embedded"},
				"t-own":        {"general", "enabled", "user"},
			} {
				got := lines[id]
				if len(got) != len(want) || strings.Join(got[4:], "|") != strings.Join(row, "|") {
					t.Errorf("row for %s = %q, want it to end in %q", id, got, row)
				}
			}
		})
	}
}
