// Package titles finds the other titles a film, series or album is known
// under, such as "Night of the Living Dead" for the Polish "Noc żywych
// trupów", by asking public catalogues described by declarative
// definitions ("title sources"). docs/title-sources.md is the format
// reference.
package titles

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/pswies/torremancer/internal/indexer"
)

// Source values for Definition.Source.
const (
	SourceEmbedded = indexer.SourceEmbedded
	SourceUser     = indexer.SourceUser
)

// DefaultOrder is the order of a definition that does not set one.
const DefaultOrder = 100

// Definition describes one title source: where to send a lookup and how
// to read the catalogue's answer. Search, results and their field rules
// work as in indexer definitions.
type Definition struct {
	ID      string       `yaml:"id"`
	Name    string       `yaml:"name"`
	Kind    indexer.Kind `yaml:"kind"`
	Enabled bool         `yaml:"enabled"`
	// Order ranks sources whose alternatives are equally trusted: lower
	// first. Ties are broken by id.
	Order int `yaml:"order"`
	// BaseURLs are mirrors, tried in order until one answers.
	BaseURLs []string            `yaml:"base_urls"`
	Search   indexer.RequestSpec `yaml:"search"`
	Results  indexer.ResultsSpec `yaml:"results"`
	// SkipLanguages are languages a definition using {{lang}} is not asked
	// in.
	SkipLanguages []string `yaml:"skip_languages"`
	Test          TestSpec `yaml:"test"`

	// Source is SourceEmbedded or SourceUser.
	Source string `yaml:"-"`
	// Path is the file the definition was read from.
	Path string `yaml:"-"`

	// raw is the YAML the definition was parsed from.
	raw []byte
}

// TestSpec is used by "titles check".
type TestSpec struct {
	// Query is a title the source should know under another title.
	Query string `yaml:"query"`
	// Language is the language to ask in, for definitions using {{lang}}.
	Language string `yaml:"language"`
	// Expect is the other title the lookup must give for Query.
	Expect string `yaml:"expect"`
}

// Row field names usable in results.fields.
const (
	FieldTitle   = "title"
	FieldMatched = "matched"
	FieldYear    = "year"
	FieldKind    = "kind"
	FieldIMDbID  = "imdb_id"
	FieldRank    = "rank"
)

var schema = indexer.FieldSchema{
	Names:      []string{FieldTitle, FieldMatched, FieldYear, FieldKind, FieldIMDbID, FieldRank},
	Links:      []string{FieldIMDbID},
	Categories: []string{FieldKind},
}

// Placeholders a definition may use.
const (
	varQuery = "query"
	varLang  = "lang"
)

// langPattern is what a language code must look like before it goes into
// a host name.
var langPattern = regexp.MustCompile(`^[a-z]{2,3}$`)

// ParseDefinition decodes and validates one YAML definition. Unknown keys
// are errors. Enabled defaults to true and Order to DefaultOrder.
func ParseDefinition(data []byte) (*Definition, error) {
	def := &Definition{Enabled: true, Order: DefaultOrder, raw: slices.Clone(data)}
	if err := yaml.Load(data, def, yaml.WithKnownFields()); err != nil {
		return nil, err
	}
	if err := def.validate(); err != nil {
		if def.ID != "" {
			return nil, fmt.Errorf("title source %q: %w", def.ID, err)
		}
		return nil, err
	}
	return def, nil
}

// PerLanguage reports whether the definition uses {{lang}} and so is asked
// once per language.
func (d *Definition) PerLanguage() bool {
	return d.Search.UsesPlaceholder(varLang, d.BaseURLs)
}

// Languages returns the languages, of those given, the definition is asked
// in: none for a definition that does not use {{lang}}, which is asked
// once without a language.
func (d *Definition) Languages(langs []string) []string {
	if !d.PerLanguage() {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(langs), func(l string) bool { return slices.Contains(d.SkipLanguages, l) })
}

func (d *Definition) validate() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if !indexer.ValidID(d.ID) {
		add("id %q: want lowercase letters, digits and dashes", d.ID)
	}
	if strings.TrimSpace(d.Name) == "" {
		add("name is required")
	}
	if !d.Kind.Valid() {
		add("kind %q: want json, rss or html", d.Kind)
	}
	errs = append(errs, indexer.ValidateBaseURLs(d.BaseURLs, []string{varLang})...)
	errs = append(errs, d.Search.Validate("search", []string{varQuery, varLang})...)
	errs = append(errs, d.Results.Validate("results", d.Kind, schema)...)
	if _, ok := d.Results.Fields[FieldTitle]; !ok {
		add("results.fields.title is required")
	}
	for _, l := range d.SkipLanguages {
		if !langPattern.MatchString(l) {
			add("skip_languages: %q: want a two- or three-letter lowercase language code", l)
		}
	}
	if strings.TrimSpace(d.Test.Query) == "" {
		add("test.query is required")
	}
	if strings.TrimSpace(d.Test.Expect) == "" {
		add("test.expect is required")
	}
	switch {
	case !d.PerLanguage() && d.Test.Language != "":
		add("test.language is only used by definitions with {{lang}}")
	case !d.PerLanguage():
	case !langPattern.MatchString(d.Test.Language):
		add("test.language %q: a definition with {{lang}} needs a two- or three-letter lowercase language code", d.Test.Language)
	case slices.Contains(d.SkipLanguages, d.Test.Language):
		add("test.language %q is in skip_languages", d.Test.Language)
	}
	return errors.Join(errs...)
}

// Languages converts configured subtitle languages, such as "pl" or
// "pt-br", to the language codes title sources are asked in: the part
// before any region, lowercase, without repeats, in order. Codes that do
// not look like a language are left out.
func Languages(configured []string) []string {
	var out []string
	for _, c := range configured {
		code, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(c)), "-")
		code, _, _ = strings.Cut(code, "_")
		if langPattern.MatchString(code) && !slices.Contains(out, code) {
			out = append(out, code)
		}
	}
	return out
}
