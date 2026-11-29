package indexer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validUserDef = `
id: apibay
name: My Bay
kind: json
categories: [movies]
base_urls: [https://bay.example/]
search: {path: /q}
results: {rows: "@this", fields: {title: {from: n}, infohash: {from: h}}}
test: {query: sintel}
`

func TestEmbeddedDefinitionsAreValid(t *testing.T) {
	defs, problems := Load("")
	for _, p := range problems {
		t.Errorf("embedded definition: %v", p)
	}
	if len(defs) == 0 {
		t.Fatal("no embedded definitions")
	}
	for _, d := range defs {
		if d.Source != SourceEmbedded || d.Path != d.ID+".yaml" {
			t.Errorf("%s: source %q path %q; want embedded from %s.yaml", d.ID, d.Source, d.Path, d.ID)
		}
		if !d.Enabled {
			t.Errorf("%s: embedded definitions should be enabled", d.ID)
		}
	}
}

func TestEmbeddedContentClassification(t *testing.T) {
	want := map[string]Content{
		"academictorrents": ContentOpen, "fosstorrents": ContentOpen, "internet-archive": ContentOpen, "linuxtracker": ContentOpen,
		"apibay": ContentGeneral, "bitsearch": ContentGeneral, "eztv": ContentGeneral, "kickasstorrents": ContentGeneral,
		"knaben": ContentGeneral, "limetorrents": ContentGeneral, "nyaa": ContentGeneral, "rutor": ContentGeneral,
		"subsplease": ContentGeneral, "tokyotosho": ContentGeneral, "torrentdownloads": ContentGeneral,
		"torrentgalaxy": ContentGeneral, "torrents-csv": ContentGeneral, "yts": ContentGeneral,
	}
	defs, _ := Load("")
	if len(defs) != len(want) {
		t.Errorf("%d embedded definitions, want %d", len(defs), len(want))
	}
	general := 0
	for _, d := range defs {
		c, ok := want[d.ID]
		if !ok {
			t.Errorf("%s: not classified in this test", d.ID)
			continue
		}
		if d.Content != c {
			t.Errorf("%s: content %q, want %q", d.ID, d.Content, c)
		}
		if d.NeedsGeneralSites() != (c == ContentGeneral) {
			t.Errorf("%s: NeedsGeneralSites = %v", d.ID, d.NeedsGeneralSites())
		}
		if d.NeedsGeneralSites() {
			general++
		}
	}
	if general != 14 {
		t.Errorf("%d general sites, want 14", general)
	}
}

func TestParseContent(t *testing.T) {
	for _, tt := range []struct {
		extra string
		want  Content
	}{
		{"", ""},
		{"content: open\n", ContentOpen},
		{"content: general\n", ContentGeneral},
	} {
		d, err := ParseDefinition([]byte(validUserDef + tt.extra))
		if err != nil {
			t.Errorf("%q: %v", tt.extra, err)
			continue
		}
		if d.Content != tt.want {
			t.Errorf("%q: content %q, want %q", tt.extra, d.Content, tt.want)
		}
	}
}

func TestUserDefinitionsNeverNeedGeneralSites(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"apibay.yaml": validUserDef + "content: general\n",
		"plain.yaml":  strings.Replace(validUserDef, "id: apibay", "id: plain", 1),
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	defs, problems := Load(dir)
	if len(problems) != 0 {
		t.Fatalf("problems = %v", problems)
	}
	for _, d := range defs {
		if d.Source == SourceUser && d.NeedsGeneralSites() {
			t.Errorf("%s: a user definition needs the general sites", d.ID)
		}
		if d.ID == "apibay" && (d.Source != SourceUser || d.Content != ContentGeneral) {
			t.Errorf("apibay = source %q content %q", d.Source, d.Content)
		}
	}
}

func TestLoadUserDirectory(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"apibay.yaml":   validUserDef,
		"extra.yml":     strings.Replace(validUserDef, "id: apibay", "id: extra", 1),
		"dup.yaml":      strings.Replace(validUserDef, "id: apibay", "id: extra", 1),
		"notes.txt":     "ignored",
		"broken.yaml":   "id: [",
		"unknown.yaml":  validUserDef + "colour: blue\n",
		"ftp.yaml":      strings.Replace(validUserDef, "https://bay.example/", "ftp://bay.example", 1),
		"notitle.yaml":  strings.Replace(validUserDef, "title: {from: n}, ", "", 1),
		"disabled.yaml": strings.Replace(validUserDef, "id: apibay", "id: off", 1) + "enabled: false\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	defs, problems := Load(dir)

	byID := map[string]*Definition{}
	for _, d := range defs {
		byID[d.ID] = d
	}
	if d := byID["apibay"]; d == nil || d.Name != "My Bay" || d.Source != SourceUser || d.BaseURLs[0] != "https://bay.example" {
		t.Errorf("apibay not overridden by the user file: %+v", d)
	}
	if d := byID["extra"]; d == nil || !strings.HasSuffix(d.Path, "dup.yaml") && !strings.HasSuffix(d.Path, "extra.yml") {
		t.Errorf("extra = %+v", d)
	}
	if d := byID["off"]; d == nil || d.Enabled {
		t.Errorf("off = %+v, want loaded and disabled", d)
	}
	if byID["nyaa"] == nil && len(defs) < 3 {
		t.Errorf("embedded definitions missing: %d loaded", len(defs))
	}

	wantProblems := map[string]string{
		"broken.yaml":  "",
		"unknown.yaml": "colour",
		"ftp.yaml":     "only http and https",
		"notitle.yaml": "results.fields.title is required",
		"extra.yml":    "already defined",
	}
	if len(problems) != len(wantProblems) {
		t.Errorf("got %d problems, want %d: %v", len(problems), len(wantProblems), problems)
	}
	for _, p := range problems {
		name := filepath.Base(p.Path)
		want, ok := wantProblems[name]
		if !ok {
			t.Errorf("unexpected problem %v", p)
			continue
		}
		if !strings.Contains(p.Error(), want) {
			t.Errorf("problem %v, want it to mention %q", p, want)
		}
	}
}

func TestLoadMissingUserDir(t *testing.T) {
	_, problems := Load(filepath.Join(t.TempDir(), "absent"))
	if len(problems) != 0 {
		t.Errorf("problems = %v", problems)
	}
}

func TestValidation(t *testing.T) {
	tests := []struct {
		name, from, to, want string
	}{
		{"bad id", "id: apibay", "id: Bad_ID", "id \"Bad_ID\""},
		{"no name", "name: My Bay", "name: ''", "name is required"},
		{"bad kind", "kind: json", "kind: xml", "kind \"xml\""},
		{"bad category", "categories: [movies]", "categories: [films]", "unknown category \"films\""},
		{"bad content", "categories: [movies]", "categories: [movies]\ncontent: free", "content \"free\": want open or general"},
		{"no base url", "base_urls: [https://bay.example/]", "base_urls: []", "base_urls: at least one"},
		{"javascript url", "https://bay.example/", "javascript:alert(1)", "only http and https"},
		{"url with query", "https://bay.example/", "https://bay.example/?a=1", "scheme, host and optional path"},
		{"bad method", "search: {path: /q}", "search: {path: /q, method: PUT}", "want GET or POST"},
		{"relative path", "search: {path: /q}", "search: {path: q}", "must start with /"},
		{"unknown placeholder", "search: {path: /q}", "search: {path: '/q/{{title}}'}", "unknown placeholder {{title}}"},
		{"unbalanced", "search: {path: /q}", "search: {path: '/q/{{query'}", "unbalanced"},
		{"body without post", "search: {path: /q}", `search: {path: /q, body: '{}'}`, "needs method POST"},
		{"invalid body", "search: {path: /q}", `search: {path: /q, method: POST, body: '{"q": {{query}}}'}`, "not valid JSON"},
		{"bad requires", "search: {path: /q}", "search: {path: /q, requires: tvdb}", "want imdb_id"},
		{"requires without test id", "search: {path: /q}", "search: {path: /q, requires: imdb_id}", "test.imdb_id is required"},
		{"no rows", `rows: "@this", `, "", "results.rows is required"},
		{"no link", "infohash: {from: h}", "size: {from: h}", "needs infohash, magnet or torrent_url"},
		{"unknown field", "infohash: {from: h}", "infohash: {from: h}, seedrs: {from: s}", "seedrs: unknown field"},
		{"bad parse", "infohash: {from: h}", "infohash: {from: h}, size: {from: s, parse: kilos}", "parse \"kilos\""},
		{"parse on wrong field", "infohash: {from: h}", "infohash: {from: h, parse: int}", "parse is only supported"},
		{"empty layout", "infohash: {from: h}", "infohash: {from: h}, published: {from: d, parse: 'layout:'}", "layout is empty"},
		{"bad regex", "infohash: {from: h}", "infohash: {from: h, regex: '('}", "regex"},
		{"from and template", "infohash: {from: h}", "infohash: {from: h, template: x}", "not both"},
		{"empty rule", "infohash: {from: h}", "infohash: {}", "needs from, template or default"},
		{"attr on json", "infohash: {from: h}", "infohash: {from: h, attr: href}", "attr is not supported"},
		{"parent without expand", "infohash: {from: h}", "infohash: {from: parent.h}", "needs results.expand"},
		{"template unknown field", "infohash: {from: h}", "infohash: {template: '{{hash}}'}", "unknown field \"hash\""},
		{"bad map category", "infohash: {from: h}", "infohash: {from: h}, category: {from: c, map: {a: films}}", "unknown category \"films\""},
		{"bad glob", "infohash: {from: h}", "infohash: {from: h}, category: {from: c, map: {'*a': tv}}", "only allowed at the end"},
		{"skip_if unknown field", `rows: "@this", `, `rows: "@this", skip_if: {field: seeders, equals: "0"}, `, "skip_if.field \"seeders\""},
		{"no test query", "test: {query: sintel}", "test: {query: ''}", "test.query is required"},
		{"expand on html", "kind: json", "kind: html", "expand is only supported"},
		{"detail without fields", "test:", "detail: {fields: {size: {from: x}}}\ntest:", "detail.fields needs"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := validUserDef
			if tt.name == "expand on html" {
				src = strings.Replace(src, `rows: "@this", `, `rows: "tr", expand: x, `, 1)
			}
			if !strings.Contains(src, tt.from) {
				t.Fatalf("test setup: %q not in definition", tt.from)
			}
			_, err := ParseDefinition([]byte(strings.Replace(src, tt.from, tt.to, 1)))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestValidationAcceptsDetailWithoutLinks(t *testing.T) {
	src := strings.Replace(validUserDef, "infohash: {from: h}", "details_url: {from: u}", 1) +
		"detail: {fields: {magnet: {from: a, attr: href}}}\n"
	src = strings.Replace(src, "kind: json", "kind: html", 1)
	d, err := ParseDefinition([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if d.Detail.Kind != KindHTML || d.Search.Method != "GET" {
		t.Errorf("defaults not applied: detail kind %q, method %q", d.Detail.Kind, d.Search.Method)
	}
	src = strings.Replace(src, "details_url: {from: u}", "size: {from: u}", 1)
	if _, err := ParseDefinition([]byte(src)); err == nil || !strings.Contains(err.Error(), "details_url is required") {
		t.Errorf("error = %v, want details_url required", err)
	}
}
