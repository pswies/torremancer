package titles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const validDef = `
id: mine
name: Mine
kind: json
base_urls: ["https://{{lang}}.example.org"]
search: {path: /s, query: {q: "{{query}}"}}
results:
  rows: rows
  fields:
    title: {from: t}
test: {query: x, language: pl, expect: y}
`

func TestParseDefinitionErrors(t *testing.T) {
	tests := []struct{ name, yaml, want string }{
		{"unknown key", strings.Replace(validDef, "name: Mine", "name: Mine\ncolour: red", 1), "colour"},
		{"unknown field", strings.Replace(validDef, "title: {from: t}", "title: {from: t}\n    titel: {from: x}", 1), "unknown field"},
		{"no title", strings.Replace(validDef, "title: {from: t}", "year: {from: t}", 1), "results.fields.title is required"},
		{"bad kind map", strings.Replace(validDef, "title: {from: t}", "title: {from: t}\n    kind: {from: k, map: {a: films}}", 1), "unknown category"},
		{"parse", strings.Replace(validDef, "title: {from: t}", "title: {from: t, parse: int}", 1), "parse is not supported"},
		{"unknown placeholder", strings.Replace(validDef, "{{query}}", "{{imdb_id}}", 1), "unknown placeholder"},
		{"placeholder in host", strings.Replace(validDef, "{{lang}}.example", "{{query}}.example", 1), "unknown placeholder"},
		{"no test language", strings.Replace(validDef, "language: pl, ", "", 1), "test.language"},
		{"test language skipped", strings.Replace(validDef, "test:", "skip_languages: [pl]\ntest:", 1), "is in skip_languages"},
		{"bad skip language", strings.Replace(validDef, "test:", "skip_languages: [EN]\ntest:", 1), "skip_languages"},
		{"no expect", strings.Replace(validDef, ", expect: y", "", 1), "test.expect is required"},
		{"language without lang", strings.Replace(validDef, "{{lang}}.example", "www.example", 1), "only used by definitions with {{lang}}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseDefinition([]byte(tt.yaml))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to mention %q", err, tt.want)
			}
		})
	}
	d, err := ParseDefinition([]byte(validDef))
	if err != nil {
		t.Fatal(err)
	}
	if !d.Enabled || d.Order != DefaultOrder || !d.PerLanguage() {
		t.Errorf("defaults: %+v", d)
	}
}

func TestLoadUserDefinitions(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("imdb.yaml", strings.NewReplacer("id: mine", "id: imdb", "name: Mine", "name: My IMDb").Replace(validDef))
	write("off.yml", strings.NewReplacer("id: mine", "id: kitsu", "name: Mine", "name: Kitsu\nenabled: false").Replace(validDef))
	write("broken.yaml", "id: broken\nname: [")
	write("notes.txt", "ignored")

	defs, problems := Load(dir)
	if len(problems) != 1 || !strings.Contains(problems[0].Path, "broken.yaml") {
		t.Errorf("problems = %v, want one for broken.yaml", problems)
	}
	byID := map[string]*Definition{}
	for _, d := range defs {
		byID[d.ID] = d
	}
	if d := byID["imdb"]; d == nil || d.Source != SourceUser || d.Name != "My IMDb" {
		t.Errorf("imdb = %+v, want the user's", d)
	}
	if d := byID["kitsu"]; d == nil || d.Enabled {
		t.Errorf("kitsu = %+v, want it loaded and disabled", d)
	}
	if d := byID["wikipedia"]; d == nil || d.Source != SourceEmbedded {
		t.Errorf("wikipedia = %+v, want the embedded one", d)
	}
}

func TestEmbeddedOrder(t *testing.T) {
	defs, problems := Load("")
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	var ids []string
	for _, d := range defs {
		ids = append(ids, d.ID)
	}
	if got := strings.Join(ids, " "); got != "imdb cinemeta-movies cinemeta-series wikidata wikipedia kitsu" {
		t.Errorf("order = %s", got)
	}
}

func TestCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "titles-cache.json")
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	newR := func(site *fakeSites) *Resolver {
		return New(Options{
			Definitions: []*Definition{testDef(t, "src", 10, "\n    matched: {from: m}")}, HTTP: testClient(site),
			CacheFile: path, Now: clock,
		})
	}
	found := serveBody(`{"rows":[{"t":"Night of the Living Dead","m":"Noc żywych trupów"}]}`)
	if got := lookup(newR(found), "noc żywych trupów", 0); got.Cached || len(got.Alternatives) != 1 {
		t.Fatalf("first lookup = %+v", got)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("cache file: %v, %v", info, err)
	}

	// A new session reads the file; the spelling without diacritics is
	// the same title.
	site := serveBody(`{"rows":[]}`)
	got := lookup(newR(site), "Noc zywych trupow", 0)
	if !got.Cached || len(got.Alternatives) != 1 || got.Alternatives[0].Title != "Night of the Living Dead" || len(site.urls()) != 0 {
		t.Errorf("cached lookup = %+v, requests %v", got, site.urls())
	}
	// A different year is a different question.
	if got := lookup(newR(site), "noc żywych trupów", 1968); got.Cached {
		t.Errorf("lookup with a year used the year-less answer")
	}
	// LookupLive skips the cache.
	if got := newR(site).LookupLive(t.Context(), "noc żywych trupów", 0); got.Cached {
		t.Errorf("LookupLive used the cache")
	}

	// LookupLive saved an empty answer; it holds for a day.
	now = now.Add(23 * time.Hour)
	if got := lookup(newR(found), "noc żywych trupów", 0); !got.Cached || len(got.Alternatives) != 0 {
		t.Errorf("empty answer after 23h = %+v", got)
	}
	now = now.Add(2 * time.Hour)
	if got := lookup(newR(found), "noc żywych trupów", 0); got.Cached || len(got.Alternatives) != 1 {
		t.Errorf("empty answer after 25h = %+v, want a fresh lookup", got)
	}
	// A found answer holds for 30 days.
	now = now.Add(29 * 24 * time.Hour)
	if got := lookup(newR(site), "noc żywych trupów", 0); !got.Cached {
		t.Errorf("found answer after 29 days not cached")
	}
	now = now.Add(2 * 24 * time.Hour)
	if got := lookup(newR(site), "noc żywych trupów", 0); got.Cached {
		t.Errorf("found answer after 31 days still cached")
	}
}

func TestCacheCorruptFileIsReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "titles-cache.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := New(Options{Definitions: []*Definition{testDef(t, "src", 10, "\n    matched: {from: m}")}, HTTP: testClient(serveBody(`{"rows":[{"t":"Other","m":"q"}]}`)), CacheFile: path})
	if got := lookup(r, "q", 0); got.Cached || len(got.Alternatives) != 1 {
		t.Fatalf("lookup = %+v", got)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), `"Other"`) {
		t.Errorf("cache file = %s, %v", data, err)
	}
}

func TestEmptyAnswerWithFailureIsNotCached(t *testing.T) {
	path := filepath.Join(t.TempDir(), "titles-cache.json")
	r := New(Options{Definitions: []*Definition{testDef(t, "src", 10, "")}, HTTP: testClient(serveBody("down")), CacheFile: path})
	lookup(r, "q", 0)
	if _, err := os.Stat(path); err == nil {
		t.Errorf("a failed lookup was saved")
	}
}

func TestCacheIsTiedToTheDefinitions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "titles-cache.json")
	source := func(name string) *Definition {
		return mustDef(t, strings.Replace(`
id: src
name: NAME
kind: json
base_urls: [https://src.example]
search: {path: /s, query: {q: "{{query}}"}}
results:
  rows: rows
  fields:
    title: {from: t}
    matched: {from: m}
test: {query: x, expect: y}
`, "NAME", name, 1))
	}
	site := serveBody(`{"rows":[{"t":"Night of the Living Dead","m":"Noc żywych trupów"}]}`)
	newR := func(defs ...*Definition) *Resolver {
		return New(Options{Definitions: defs, HTTP: testClient(site), CacheFile: path})
	}
	lookup(newR(source("First")), "noc żywych trupów", 0)
	if got := lookup(newR(source("First")), "noc żywych trupów", 0); !got.Cached {
		t.Fatal("same definitions: answer not cached")
	}
	edited := newR(source("Edited"))
	if got := lookup(edited, "noc żywych trupów", 0); got.Cached {
		t.Error("an answer cached before a definition changed was used")
	}
	// Saving under the new definitions dropped the old entry.
	if got := lookup(newR(source("First")), "noc żywych trupów", 0); got.Cached {
		t.Error("the entry of the old definitions survived a save")
	}

	disabled := source("First")
	disabled.Enabled = false
	other := mustDef(t, strings.Replace(validDef, "id: mine", "id: other", 1))
	if newR(source("First"), other).fingerprint == newR(source("First")).fingerprint ||
		newR(disabled, other).fingerprint == newR(source("First"), other).fingerprint {
		t.Error("adding or disabling a source did not change the fingerprint")
	}
}
