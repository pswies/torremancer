package app

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func titleSource(id, base, matched, extra string) string {
	return `id: ` + id + `
name: Test ` + id + `
kind: json
base_urls: [` + base + `]
search: {path: /s, query: {q: "{{query}}"}}
results:
  rows: rows
  fields:
    title: {from: t}` + matched + `
test: {query: noc żywych trupów, expect: Night of the Living Dead}
` + extra
}

// setupTitleSources writes user title sources into a fresh config
// directory, with every built-in source turned off so no test reaches a
// live catalogue.
func setupTitleSources(t *testing.T, defs map[string]string) string {
	t.Helper()
	xdg := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", filepath.Join(xdg, "data"))
	dir := filepath.Join(xdg, "torremancer", "titles")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"imdb", "cinemeta-movies", "cinemeta-series", "wikidata", "wikipedia", "kitsu"} {
		defs["off-"+id+".yaml"] = titleSource(id, "https://example.org", "", "enabled: false\n")
	}
	for name, body := range defs {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := filepath.Join(xdg, "torremancer", "config.toml")
	if err := os.WriteFile(cfg, []byte("[subtitles]\nlanguages = [\"pl\", \"en\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return xdg
}

func catalogue(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") == "" {
			t.Errorf("request without a query: %s", r.URL)
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTitlesList(t *testing.T) {
	setupTitleSources(t, map[string]string{
		"mine.yaml":    strings.Replace(titleSource("mine", `"https://{{lang}}.example.org"`, "", ""), "expect: Night of the Living Dead}", "expect: Night of the Living Dead, language: pl}", 1),
		"broken.yaml":  "id: broken\nbogus: 1\n",
		"single.yaml":  titleSource("single", "https://example.org", "", ""),
		"ignored.json": "{}",
	})
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), []string{"titles", "list"}, &stdout, &stderr); code != ExitOK {
		t.Fatalf("exit code %d, stderr %q", code, stderr.String())
	}
	lines := map[string]string{}
	for _, l := range strings.Split(stdout.String(), "\n") {
		if f := strings.Fields(l); len(f) > 0 {
			lines[f[0]] = l
		}
	}
	for id, want := range map[string][]string{
		"mine":   {"Test mine", "enabled", "yes (pl, en)", "user"},
		"single": {"enabled", "no", "user"},
		"imdb":   {"disabled", "user"},
	} {
		for _, w := range want {
			if !strings.Contains(lines[id], w) {
				t.Errorf("line for %s = %q, want it to contain %q", id, lines[id], w)
			}
		}
	}
	if !strings.Contains(stderr.String(), "skipped invalid title source") || !strings.Contains(stderr.String(), "broken.yaml") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

func TestTitlesCheck(t *testing.T) {
	good := catalogue(t, `{"rows":[{"t":"Night of the Living Dead"}]}`)
	wrong := catalogue(t, `{"rows":[{"t":"Something Else"}]}`)
	setupTitleSources(t, map[string]string{
		"good.yaml":  titleSource("t-good", good.URL, "", ""),
		"wrong.yaml": titleSource("t-wrong", wrong.URL, "", ""),
	})

	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), []string{"titles", "check", "t-good"}, &stdout, &stderr); code != ExitOK {
		t.Fatalf("exit code %d, stderr %q, stdout %q", code, stderr.String(), stdout.String())
	}
	if out := stdout.String(); !strings.Contains(out, "TITLES FOUND") || !strings.Contains(out, "t-good  -         noc żywych trupów  1     Night of the Living Dead") {
		t.Errorf("stdout:\n%s", out)
	}

	stdout.Reset()
	stderr.Reset()
	if code := Run(context.Background(), []string{"titles", "check", "t-good", "t-wrong"}, &stdout, &stderr); code != ExitError {
		t.Fatalf("exit code %d, want %d", code, ExitError)
	}
	if !strings.Contains(stdout.String(), `expected "Night of the Living Dead"`) || !strings.Contains(stderr.String(), "1 of 2 title sources failed") {
		t.Errorf("stdout %q, stderr %q", stdout.String(), stderr.String())
	}

	if code := Run(context.Background(), []string{"titles", "check", "nope"}, &stdout, &stderr); code != ExitError {
		t.Errorf("unknown id: exit code %d", code)
	}
}

func TestTitlesLookup(t *testing.T) {
	ranked := catalogue(t, `{"rows":[{"t":"Night of the Living Dead"}]}`)
	matching := catalogue(t, `{"rows":[{"t":"Night of the Living Dead","m":"Noc żywych trupów"}]}`)
	xdg := setupTitleSources(t, map[string]string{
		"ranked.yaml":   titleSource("t-ranked", ranked.URL, "", ""),
		"matching.yaml": titleSource("t-matching", matching.URL, "\n    matched: {from: m}", ""),
	})
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), []string{"titles", "lookup", "noc", "żywych", "trupów", "1968", "1080p"}, &stdout, &stderr); code != ExitOK {
		t.Fatalf("exit code %d, stderr %q", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"Title looked up: noc żywych trupów (year 1968)",
		"Languages (from subtitles.languages): pl, en",
		"Night of the Living Dead", "matched", "t-matching, t-ranked",
		"SOURCE", "t-ranked", "t-matching",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout missing %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(filepath.Join(xdg, "data", "torremancer", "titles-cache.json")); err != nil {
		t.Errorf("lookup answer not saved: %v", err)
	}

	stdout.Reset()
	if code := Run(context.Background(), []string{"titles", "lookup", "ubuntu"}, &stdout, &stderr); code != ExitOK {
		t.Fatalf("exit code %d", code)
	}
	// Only one source gives an unverified title, which is not enough.
	if !strings.Contains(stdout.String(), "No other title found") {
		t.Errorf("a title of one unverified source was used:\n%s", stdout.String())
	}

	if code := Run(context.Background(), []string{"titles", "lookup"}, &stdout, &stderr); code != ExitUsage {
		t.Errorf("lookup without query: exit code %d", code)
	}
}

func TestTitlesCheckSkipsDisabledUnlessNamed(t *testing.T) {
	good := catalogue(t, `{"rows":[{"t":"Night of the Living Dead"}]}`)
	var offHits atomic.Int32
	off := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		offHits.Add(1)
		_, _ = w.Write([]byte(`{"rows":[{"t":"Night of the Living Dead"}]}`))
	}))
	t.Cleanup(off.Close)
	setupTitleSources(t, map[string]string{
		"good.yaml": titleSource("t-good", good.URL, "", ""),
		"off.yaml":  titleSource("t-off", off.URL, "", "enabled: false\n"),
	})
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), []string{"titles", "check"}, &stdout, &stderr); code != ExitOK {
		t.Fatalf("exit code %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
	if offHits.Load() != 0 || strings.Contains(stdout.String(), "t-off") || strings.Contains(stdout.String(), "imdb") {
		t.Errorf("a disabled source was checked:\n%s", stdout.String())
	}
	stdout.Reset()
	if code := Run(context.Background(), []string{"titles", "check", "t-off"}, &stdout, &stderr); code != ExitOK || offHits.Load() != 1 {
		t.Errorf("named disabled source: exit code %d, hits %d\n%s", code, offHits.Load(), stdout.String())
	}
}

func TestEmbeddedKitsuIsOff(t *testing.T) {
	setupTitleSources(t, map[string]string{})
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "torremancer", "titles")
	if err := os.Remove(filepath.Join(dir, "off-kitsu.yaml")); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), []string{"titles", "list"}, &stdout, &stderr); code != ExitOK {
		t.Fatalf("exit code %d", code)
	}
	for _, l := range strings.Split(stdout.String(), "\n") {
		if strings.HasPrefix(l, "kitsu ") && (!strings.Contains(l, "disabled") || !strings.Contains(l, "embedded")) {
			t.Errorf("kitsu line = %q, want disabled and embedded", l)
		}
	}
}
