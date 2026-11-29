package indexer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

// Kind is the response format an indexer definition parses.
type Kind string

// Definition kinds.
const (
	KindJSON Kind = "json"
	KindRSS  Kind = "rss"
	KindHTML Kind = "html"
)

// Content says what a site lists.
type Content string

// Content values.
const (
	// ContentOpen is a site that lists only openly licensed works.
	ContentOpen Content = "open"
	// ContentGeneral is a general torrent site, which also lists
	// copyrighted material.
	ContentGeneral Content = "general"
)

// Valid reports whether c is empty or one of the content values.
func (c Content) Valid() bool {
	return c == "" || c == ContentOpen || c == ContentGeneral
}

// Source values for Definition.Source.
const (
	SourceEmbedded = "embedded"
	SourceUser     = "user"
)

// Definition describes one indexer: where to send a search, and how to turn
// the response into results. docs/indexers.md is the format reference.
type Definition struct {
	ID         string     `yaml:"id"`
	Name       string     `yaml:"name"`
	Kind       Kind       `yaml:"kind"`
	Categories []Category `yaml:"categories"`
	// Content is ContentOpen for a site that lists only openly licensed
	// works and ContentGeneral for a general torrent site. Every embedded
	// definition sets it; for a user definition it is optional and only
	// shown.
	Content Content `yaml:"content"`
	// Adult marks an indexer whose whole content is adult-only.
	Adult   bool `yaml:"adult"`
	Enabled bool `yaml:"enabled"`
	// BaseURLs are mirrors, tried in order until one answers.
	BaseURLs []string    `yaml:"base_urls"`
	Search   SearchSpec  `yaml:"search"`
	Results  ResultsSpec `yaml:"results"`
	// Detail, when set, is fetched from a result's details URL only when the
	// user picks that result.
	Detail *DetailSpec `yaml:"detail"`
	Test   TestSpec    `yaml:"test"`

	// Source is SourceEmbedded or SourceUser.
	Source string `yaml:"-"`
	// Path is the file the definition was read from.
	Path string `yaml:"-"`
}

// NeedsGeneralSites reports whether d is searched only while
// search.general_sites is on: a definition of a general torrent site that
// does not come from the user. A user definition is the user's own choice
// and never needs it.
func (d *Definition) NeedsGeneralSites() bool {
	return d.Content == ContentGeneral && d.Source != SourceUser
}

// RequestSpec is a request sent to each mirror in turn. Its strings may
// carry {{name}} placeholders.
type RequestSpec struct {
	// Method is GET or POST; empty means GET.
	Method string `yaml:"method"`
	// Path is appended to the base URL. It may carry a query string.
	Path string `yaml:"path"`
	// Query holds query-string parameters added to Path.
	Query map[string]string `yaml:"query"`
	// Body is a JSON request body, sent with POST.
	Body string `yaml:"body"`
}

// SearchSpec is the search request of an indexer.
type SearchSpec struct {
	RequestSpec `yaml:",inline"`
	// Requires is "imdb_id" for indexers that can only search by IMDb id.
	Requires string `yaml:"requires"`
	// ClientFilter keeps only rows whose title contains every query word,
	// for feeds that cannot search.
	ClientFilter bool `yaml:"client_filter"`
}

// RequiresIMDbID is the only accepted value of SearchSpec.Requires.
const RequiresIMDbID = "imdb_id"

// ResultsSpec locates result rows and their fields in a response.
type ResultsSpec struct {
	// Rows is a gjson path (json), a CSS selector (html), or the row element
	// name (rss, default "item").
	Rows string `yaml:"rows"`
	// Expand is a gjson path inside each row to an array; every element
	// becomes its own row, and "parent.<path>" reads the outer row.
	Expand string     `yaml:"expand"`
	SkipIf *Condition `yaml:"skip_if"`
	// Fields maps a result field, or a helper field used by a template, to
	// its rule.
	Fields map[string]FieldRule `yaml:"fields"`
}

// Condition matches a row by the final value of one of its fields,
// compared without regard to case.
type Condition struct {
	Field  string `yaml:"field"`
	Equals string `yaml:"equals"`
}

// FieldRule extracts one value. The steps run in this order: from (with
// attr) or template, regex, in, map, default, parse.
type FieldRule struct {
	From     string            `yaml:"from"`
	Attr     string            `yaml:"attr"`
	Regex    string            `yaml:"regex"`
	Template string            `yaml:"template"`
	Parse    string            `yaml:"parse"`
	Map      map[string]string `yaml:"map"`
	In       []string          `yaml:"in"`
	Default  string            `yaml:"default"`

	re *regexp.Regexp
	// repair enables repairMojibake; it is off for links, hashes and ids
	// and for helper fields that feed them.
	repair bool
}

// DetailSpec reads missing fields from a result's details page.
type DetailSpec struct {
	// Kind of the details page; empty means html.
	Kind   Kind                 `yaml:"kind"`
	Fields map[string]FieldRule `yaml:"fields"`
}

// TestSpec is used by "indexers check".
type TestSpec struct {
	Query string `yaml:"query"`
	// IMDbID is required for indexers with search.requires: imdb_id.
	IMDbID string `yaml:"imdb_id"`
}

// Result field names usable in results.fields and detail.fields.
const (
	FieldTitle      = "title"
	FieldInfoHash   = "infohash"
	FieldMagnet     = "magnet"
	FieldTorrentURL = "torrent_url"
	FieldDetailsURL = "details_url"
	FieldSize       = "size"
	FieldSeeders    = "seeders"
	FieldLeechers   = "leechers"
	FieldPublished  = "published"
	FieldCategory   = "category"
	FieldIMDbID     = "imdb_id"
	FieldTrusted    = "trusted"
)

// linkFields hold links, hashes and ids, whose bytes must never be altered.
var linkFields = []string{FieldInfoHash, FieldMagnet, FieldTorrentURL, FieldDetailsURL, FieldIMDbID}

var resultFields = []string{
	FieldTitle, FieldInfoHash, FieldMagnet, FieldTorrentURL, FieldDetailsURL, FieldSize,
	FieldSeeders, FieldLeechers, FieldPublished, FieldCategory, FieldIMDbID, FieldTrusted,
}

// Parse rule names. ParseLayout is a prefix followed by a Go time layout.
const (
	ParseInt       = "int"
	ParseBytes     = "bytes"
	ParseHumanSize = "human_size"
	ParseUnix      = "unix"
	ParseRFC1123   = "rfc1123"
	ParseRFC3339   = "rfc3339"
	ParseLayout    = "layout:"
)

// parsesFor lists the parse rules each typed field accepts.
var parsesFor = map[string][]string{
	FieldSize:      {ParseInt, ParseBytes, ParseHumanSize},
	FieldSeeders:   {ParseInt},
	FieldLeechers:  {ParseInt},
	FieldPublished: {ParseUnix, ParseRFC1123, ParseRFC3339, ParseLayout},
}

var (
	idPattern       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	templateRef     = regexp.MustCompile(`\{\{([^{}]*)\}\}`)
	searchVariables = []string{"query", "imdb_id", "imdb_num", "limit"}
)

// ParseDefinition decodes and validates one YAML definition. Unknown keys
// are errors. Enabled defaults to true.
func ParseDefinition(data []byte) (*Definition, error) {
	def := &Definition{Enabled: true}
	if err := yaml.Load(data, def, yaml.WithKnownFields()); err != nil {
		return nil, err
	}
	if err := def.validate(); err != nil {
		if def.ID != "" {
			return nil, fmt.Errorf("indexer %q: %w", def.ID, err)
		}
		return nil, err
	}
	return def, nil
}

func (d *Definition) validate() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if !idPattern.MatchString(d.ID) {
		add("id %q: want lowercase letters, digits and dashes", d.ID)
	}
	if strings.TrimSpace(d.Name) == "" {
		add("name is required")
	}
	if !d.Kind.Valid() {
		add("kind %q: want json, rss or html", d.Kind)
	}
	if !d.Content.Valid() {
		add("content %q: want open or general", d.Content)
	}
	if len(d.Categories) == 0 {
		add("categories: at least one is required")
	}
	for _, c := range d.Categories {
		if !c.Valid() {
			add("categories: unknown category %q", c)
		}
	}
	errs = append(errs, ValidateBaseURLs(d.BaseURLs, []string{})...)
	errs = append(errs, d.Search.validate()...)
	errs = append(errs, d.validateResults()...)
	if strings.TrimSpace(d.Test.Query) == "" {
		add("test.query is required")
	}
	if d.Search.Requires == RequiresIMDbID && normaliseIMDbID(d.Test.IMDbID) == "" {
		add("test.imdb_id is required when search.requires is imdb_id")
	}
	return errors.Join(errs...)
}

// Valid reports whether k is one of the definition kinds.
func (k Kind) Valid() bool {
	return k == KindJSON || k == KindRSS || k == KindHTML
}

// ValidID reports whether id is a valid definition id: lowercase
// letters, digits and dashes, starting with a letter or digit.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// ValidateBaseURLs checks a list of mirrors and removes their trailing
// slashes in place. Only the placeholders in vars may appear, and only
// where a sample value still gives a valid URL, such as a host name part.
func ValidateBaseURLs(urls, vars []string) []error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if len(urls) == 0 {
		add("base_urls: at least one is required")
	}
	for i, raw := range urls {
		if err := checkPlaceholders(raw, vars); err != nil {
			add("base_urls: %q: %v", raw, err)
			continue
		}
		u, err := url.Parse(substitute(raw, sampleVars(vars), func(s string) string { return s }))
		switch {
		case err != nil:
			add("base_urls: %q: %v", raw, err)
		case u.Scheme != "http" && u.Scheme != "https":
			add("base_urls: %q: only http and https are allowed", raw)
		case u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "":
			add("base_urls: %q: want scheme, host and optional path only", raw)
		default:
			urls[i] = strings.TrimRight(raw, "/")
		}
	}
	return errs
}

func (s *SearchSpec) validate() []error {
	errs := s.Validate("search", searchVariables)
	if s.Requires != "" && s.Requires != RequiresIMDbID {
		errs = append(errs, fmt.Errorf("search.requires %q: want imdb_id", s.Requires))
	}
	return errs
}

// Validate checks the request and sets an empty method to GET. where
// names the request in messages; vars are the placeholders it may use.
func (s *RequestSpec) Validate(where string, vars []string) []error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	s.Method = strings.ToUpper(s.Method)
	switch s.Method {
	case "":
		s.Method = "GET"
	case "GET", "POST":
	default:
		add("%s.method %q: want GET or POST", where, s.Method)
	}
	if !strings.HasPrefix(s.Path, "/") {
		add("%s.path %q: must start with /", where, s.Path)
	}
	if strings.Contains(s.Path, "#") {
		add("%s.path %q: must not contain a fragment", where, s.Path)
	}
	if err := checkPlaceholders(s.Path, vars); err != nil {
		add("%s.path: %v", where, err)
	}
	for k, v := range s.Query {
		if err := checkPlaceholders(v, vars); err != nil {
			add("%s.query.%s: %v", where, k, err)
		}
	}
	if s.Body != "" {
		if s.Method != "POST" {
			add("%s.body needs method POST", where)
		}
		if err := checkPlaceholders(s.Body, vars); err != nil {
			add("%s.body: %v", where, err)
		} else if body := substitute(s.Body, sampleVars(vars), escapeJSON); !json.Valid([]byte(body)) {
			add("%s.body is not valid JSON", where)
		}
	}
	return errs
}

// UsesPlaceholder reports whether the request or one of the mirrors
// refers to {{name}}.
func (s *RequestSpec) UsesPlaceholder(name string, baseURLs []string) bool {
	texts := append([]string{s.Path, s.Body}, baseURLs...)
	for _, v := range s.Query {
		texts = append(texts, v)
	}
	for _, t := range texts {
		for _, m := range templateRef.FindAllStringSubmatch(t, -1) {
			if m[1] == name {
				return true
			}
		}
	}
	return false
}

// FieldSchema describes the fields the rows of a definition have.
type FieldSchema struct {
	// Names are the known field names. Any other field is a helper field
	// and must be used by a template.
	Names []string
	// Links are fields holding links, hashes or ids, whose text is never
	// repaired.
	Links []string
	// Parses lists the parse rules each field that takes parse accepts.
	Parses map[string][]string
	// Categories are fields whose values must be category names.
	Categories []string
}

// resultSchema is the schema of indexer result rows.
var resultSchema = FieldSchema{
	Names:      resultFields,
	Links:      linkFields,
	Parses:     parsesFor,
	Categories: []string{FieldCategory},
}

// Validate checks the rows, expand and skip_if keys and every field rule,
// and prepares the rules for use. where names the section in messages.
func (r *ResultsSpec) Validate(where string, kind Kind, schema FieldSchema) []error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if r.Rows == "" && kind != KindRSS {
		add("%s.rows is required", where)
	}
	if r.Expand != "" && kind != KindJSON {
		add("%s.expand is only supported for kind json", where)
	}
	if len(r.Fields) == 0 {
		add("%s.fields is required", where)
	}
	errs = append(errs, validateFields(where+".fields", kind, r.Fields, r.Expand != "", schema)...)
	if c := r.SkipIf; c != nil {
		if _, ok := r.Fields[c.Field]; !ok {
			add("%s.skip_if.field %q is not in %s.fields", where, c.Field, where)
		}
	}
	return errs
}

func (d *Definition) validateResults() []error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	r := &d.Results
	errs = append(errs, r.Validate("results", d.Kind, resultSchema)...)
	if _, ok := r.Fields[FieldTitle]; !ok {
		add("results.fields.title is required")
	}
	if !hasAny(r.Fields, FieldInfoHash, FieldMagnet, FieldTorrentURL) {
		if d.Detail == nil {
			add("results.fields needs infohash, magnet or torrent_url, or a detail step")
		} else if !hasAny(r.Fields, FieldDetailsURL) {
			add("results.fields.details_url is required by the detail step")
		}
	}
	if d.Detail != nil {
		dt := d.Detail
		if dt.Kind == "" {
			dt.Kind = KindHTML
		}
		if !dt.Kind.Valid() {
			add("detail.kind %q: want json, rss or html", dt.Kind)
		}
		errs = append(errs, validateFields("detail.fields", dt.Kind, dt.Fields, false, resultSchema)...)
		if !hasAny(dt.Fields, FieldInfoHash, FieldMagnet, FieldTorrentURL) {
			add("detail.fields needs infohash, magnet or torrent_url")
		}
	}
	return errs
}

func hasAny(fields map[string]FieldRule, names ...string) bool {
	for _, n := range names {
		if _, ok := fields[n]; ok {
			return true
		}
	}
	return false
}

func validateFields(where string, kind Kind, fields map[string]FieldRule, expand bool, schema FieldSchema) []error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	// Helper fields are allowed only when a template uses them, so a
	// misspelt field is reported instead of silently ignored.
	referenced := map[string]bool{}
	feedsLink := map[string]bool{}
	for name := range fields {
		for _, m := range templateRef.FindAllStringSubmatch(fields[name].Template, -1) {
			referenced[m[1]] = true
			if slices.Contains(schema.Links, name) {
				feedsLink[m[1]] = true
			}
		}
	}
	for _, name := range sortedKeys(fields) {
		rule := fields[name]
		at := where + "." + name
		if !slices.Contains(schema.Names, name) && !referenced[name] {
			add("%s: unknown field (a helper field must be used by a template)", at)
		}
		if rule.From != "" && rule.Template != "" {
			add("%s: use from or template, not both", at)
		}
		if rule.From == "" && rule.Template == "" && rule.Default == "" {
			add("%s: needs from, template or default", at)
		}
		if rule.Attr != "" && kind == KindJSON {
			add("%s: attr is not supported for kind json", at)
		}
		if strings.HasPrefix(rule.From, "parent.") && !expand {
			add("%s: parent.<path> needs results.expand", at)
		}
		if rule.Template != "" {
			if err := checkPlaceholders(rule.Template, nil); err != nil {
				add("%s: %v", at, err)
			}
			for _, m := range templateRef.FindAllStringSubmatch(rule.Template, -1) {
				ref, ok := fields[m[1]]
				switch {
				case !ok:
					add("%s: template refers to unknown field %q", at, m[1])
				case ref.Template != "":
					add("%s: template refers to %q, which is itself a template", at, m[1])
				}
			}
		}
		if rule.Regex != "" {
			re, err := regexp.Compile(rule.Regex)
			if err != nil {
				add("%s: regex: %v", at, err)
			} else {
				rule.re = re
			}
		}
		if rule.Parse != "" {
			errs = append(errs, validateParse(at, name, rule.Parse, schema.Parses)...)
		}
		if slices.Contains(schema.Categories, name) {
			for k, v := range rule.Map {
				if !Category(v).Valid() {
					add("%s: map %q: unknown category %q", at, k, v)
				}
			}
			if rule.Default != "" && !Category(rule.Default).Valid() {
				add("%s: default: unknown category %q", at, rule.Default)
			}
		}
		for k := range rule.Map {
			if i := strings.Index(k, "*"); i >= 0 && i != len(k)-1 {
				add("%s: map key %q: * is only allowed at the end", at, k)
			}
		}
		rule.repair = !slices.Contains(schema.Links, name) && !feedsLink[name]
		fields[name] = rule
	}
	return errs
}

func validateParse(at, field, parse string, parses map[string][]string) []error {
	allowed, typed := parses[field]
	if !typed {
		if len(parses) == 0 {
			return []error{fmt.Errorf("%s: parse is not supported here", at)}
		}
		return []error{fmt.Errorf("%s: parse is only supported for %s", at, strings.Join(sortedKeys(parses), ", "))}
	}
	rule := parse
	if strings.HasPrefix(parse, ParseLayout) {
		rule = ParseLayout
		if len(parse) == len(ParseLayout) {
			return []error{fmt.Errorf("%s: parse %q: layout is empty", at, parse)}
		}
	}
	if !slices.Contains(allowed, rule) {
		return []error{fmt.Errorf("%s: parse %q: want one of %s", at, parse, strings.Join(allowed, ", "))}
	}
	return nil
}

// checkPlaceholders reports malformed or unknown {{name}} references. A nil
// allowed list accepts any name; an empty one accepts none.
func checkPlaceholders(s string, allowed []string) error {
	for _, m := range templateRef.FindAllStringSubmatch(s, -1) {
		if allowed == nil || slices.Contains(allowed, m[1]) {
			continue
		}
		if len(allowed) == 0 {
			return fmt.Errorf("placeholder {{%s}} is not allowed here", m[1])
		}
		return fmt.Errorf("unknown placeholder {{%s}}; want one of {{%s}}", m[1], strings.Join(allowed, "}}, {{"))
	}
	rest := templateRef.ReplaceAllString(s, "")
	if strings.Contains(rest, "{{") || strings.Contains(rest, "}}") {
		return errors.New("unbalanced {{ or }}")
	}
	return nil
}

// sampleVars gives every name a value that exercises escaping, or a
// number or a language code where the placeholder stands for one.
func sampleVars(names []string) map[string]string {
	out := map[string]string{"query": `a "b" \c`, "imdb_id": "tt0000001", "imdb_num": "0000001", "limit": "1", "lang": "en"}
	for _, n := range names {
		if _, ok := out[n]; !ok {
			out[n] = "x"
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// escapeJSON escapes s for use inside a JSON string literal.
func escapeJSON(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	out := strings.TrimSpace(buf.String())
	return out[1 : len(out)-1]
}

// substitute replaces each {{name}} in s with escape(vars[name]).
func substitute(s string, vars map[string]string, escape func(string) string) string {
	return templateRef.ReplaceAllStringFunc(s, func(m string) string {
		return escape(vars[m[2:len(m)-2]])
	})
}

// timeLayoutsRFC1123 are the date forms RSS feeds use in practice.
var timeLayoutsRFC1123 = []string{
	time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST",
	"2 Jan 2006 15:04:05 -0700", "Mon, 02 Jan 2006 15:04 -0700",
}
