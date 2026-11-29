package titles

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
)

// LookupTimeout bounds one lookup across all sources. Searches wait for it
// before they search under the titles found, so it is short.
const LookupTimeout = 2500 * time.Millisecond

// MaxAlternatives is the most other titles one lookup returns; each costs
// one more request to every indexer.
const MaxAlternatives = 3

// ErrRateLimited is the error of a source that answered "too many
// requests".
var ErrRateLimited = errors.New("rate limited by the site")

// Options configures New.
type Options struct {
	// Definitions are all loaded definitions; disabled ones are not asked.
	Definitions []*Definition
	HTTP        *httpx.Client
	// Languages are the configured subtitle languages; see Languages.
	Languages []string
	// CacheFile keeps answers across sessions; empty keeps them in memory
	// only.
	CacheFile string
	Logger    *slog.Logger
	// Timeout bounds one lookup; zero means LookupTimeout.
	Timeout time.Duration
	// Now is the clock for the cache; time.Now when nil.
	Now func() time.Time
}

// Resolver looks up the other titles of a title in every enabled title
// source at once. It is safe for concurrent use.
type Resolver struct {
	engine *indexer.Engine
	defs   []*Definition
	// fingerprint identifies the enabled definitions; it starts every
	// cache key, so an answer is never reused after a source changes.
	fingerprint string
	cache       *cache
	logger      *slog.Logger
	timeout     time.Duration
	now         func() time.Time

	mu    sync.Mutex
	langs []string
}

// New returns a Resolver over the enabled definitions in opts.
func New(opts Options) *Resolver {
	r := &Resolver{
		engine:  indexer.NewEngine(opts.HTTP),
		cache:   &cache{path: opts.CacheFile},
		logger:  opts.Logger,
		timeout: opts.Timeout,
		now:     opts.Now,
		langs:   Languages(opts.Languages),
	}
	for _, d := range opts.Definitions {
		if d.Enabled {
			r.defs = append(r.defs, d)
		}
	}
	r.fingerprint = fingerprint(r.defs)
	r.cache.prefix = r.fingerprint + "|"
	if r.logger == nil {
		r.logger = slog.New(slog.DiscardHandler)
	}
	if r.timeout <= 0 {
		r.timeout = LookupTimeout
	}
	if r.now == nil {
		r.now = time.Now
	}
	return r
}

// fingerprint returns the first 12 hex digits of a SHA-256 hash over the
// id and YAML text of each definition, in id order.
func fingerprint(defs []*Definition) string {
	sorted := slices.Clone(defs)
	slices.SortFunc(sorted, func(a, b *Definition) int { return strings.Compare(a.ID, b.ID) })
	h := sha256.New()
	for _, d := range sorted {
		_, _ = fmt.Fprintf(h, "%d:%s%d:", len(d.ID), d.ID, len(d.raw))
		_, _ = h.Write(d.raw)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// SetLanguages replaces the configured subtitle languages.
func (r *Resolver) SetLanguages(configured []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.langs = Languages(configured)
}

func (r *Resolver) languages() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.langs)
}

// Lookup returns the other titles of title, a title as typed in a search;
// year is the year the search names, or 0. A saved answer is used when
// there is one. Sources that fail are reported in the result and never
// make the lookup fail.
func (r *Resolver) Lookup(ctx context.Context, title string, year int) indexer.TitleLookup {
	return r.lookup(ctx, title, year, true)
}

// LookupLive is Lookup without reading the cache. The answer is still
// saved.
func (r *Resolver) LookupLive(ctx context.Context, title string, year int) indexer.TitleLookup {
	return r.lookup(ctx, title, year, false)
}

func (r *Resolver) lookup(ctx context.Context, title string, year int, useCache bool) indexer.TitleLookup {
	query := release.NormaliseTitle(title)
	if query == "" {
		return indexer.TitleLookup{}
	}
	langs := r.languages()
	key := fmt.Sprintf("%s|%s|%d|%s", r.fingerprint, query, year, strings.Join(langs, ","))
	if useCache {
		if l, ok := r.cache.get(key, r.now()); ok {
			return l
		}
	}

	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	type job struct {
		def  *Definition
		lang string
	}
	var jobs []job
	for _, d := range r.defs {
		if !d.PerLanguage() {
			jobs = append(jobs, job{def: d})
			continue
		}
		for _, l := range d.Languages(langs) {
			jobs = append(jobs, job{def: d, lang: l})
		}
	}
	reports := make([]indexer.TitleSourceReport, len(jobs))
	found := make([]accepted, len(jobs))
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Go(func() { reports[i], found[i] = r.ask(ctx, j.def, j.lang, title, query, year) })
	}
	wg.Wait()

	out := merge(found, true)
	out.Sources = reports
	failed := slices.ContainsFunc(reports, func(rep indexer.TitleSourceReport) bool { return rep.Err != nil })
	if len(out.Alternatives) > 0 || !failed {
		if err := r.cache.put(key, out, r.now()); err != nil {
			r.logger.Warn("title cache not saved", "err", err)
		}
	}
	return out
}

// Check asks one definition for its test query in its test language,
// without the cache, and returns the outcome and the titles it alone
// gives.
func (r *Resolver) Check(ctx context.Context, def *Definition) (indexer.TitleSourceReport, []indexer.AltTitle) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	p := release.ParseQuery(def.Test.Query)
	rep, acc := r.ask(ctx, def, def.Test.Language, p.Title, release.NormaliseTitle(p.Title), p.Year)
	return rep, merge([]accepted{acc}, false).Alternatives
}

// candidate is one usable row of a source's answer.
type candidate struct {
	titles  []string
	matched []string
	year    int
	kind    indexer.Category
	imdbID  string
	rank    float64
	hasRank bool
}

// accepted is what one source contributes to a lookup.
type accepted struct {
	label string
	alts  []indexer.AltTitle
	// imdbID is the id of a row whose title is the query title itself.
	imdbID string
}

// ask sends one lookup to one source and applies the acceptance rules.
// query is the normalised form of title.
func (r *Resolver) ask(ctx context.Context, def *Definition, lang, title, query string, year int) (indexer.TitleSourceReport, accepted) {
	rep := indexer.TitleSourceReport{ID: def.ID, Language: lang}
	acc := accepted{label: def.ID}
	if lang != "" {
		acc.label += " (" + lang + ")"
	}
	if def.PerLanguage() && !langPattern.MatchString(lang) {
		rep.Err = fmt.Errorf("invalid language %q", lang)
		return rep, acc
	}
	start := time.Now()
	vars := map[string]string{varQuery: strings.TrimSpace(title), varLang: lang}
	page, err := r.engine.FetchPage(ctx, def.Kind, def.BaseURLs, &def.Search, &def.Results, vars)
	rep.Elapsed = time.Since(start)
	if err != nil {
		var status *httpx.StatusError
		if errors.As(err, &status) && status.StatusCode == http.StatusTooManyRequests {
			err = ErrRateLimited
		} else if ctx.Err() != nil {
			err = fmt.Errorf("no answer within %s", r.timeout)
		}
		rep.Err = err
		r.logger.Debug("title source failed", "source", def.ID, "lang", lang, "err", err, "elapsed", rep.Elapsed)
		return rep, acc
	}
	rep.Rows = page.Len()
	cands := candidates(def, page)
	acc.alts, acc.imdbID = accept(def, cands, title, query, year)
	for i := range acc.alts {
		acc.alts[i].Sources = []string{acc.label}
	}
	rep.Accepted = len(acc.alts)
	r.logger.Debug("title source answered", "source", def.ID, "lang", lang, "rows", rep.Rows,
		"usable", len(cands), "accepted", rep.Accepted, "elapsed", rep.Elapsed)
	return rep, acc
}

var (
	yearPattern = regexp.MustCompile(`\b(1[89]\d\d|20\d\d)\b`)
	imdbPattern = regexp.MustCompile(`^tt\d{7,10}$`)
)

// candidates reads the usable rows of an answer, in rank order when the
// definition reads a rank. A row is usable when it has a title, is not
// skipped by skip_if, and, when the definition reads a kind, has one.
func candidates(def *Definition, page *indexer.Page) []candidate {
	fields := def.Results.Fields
	_, wantKind := fields[FieldKind]
	var out []candidate
	for i := range page.Len() {
		v := page.ValueLists(i, fields)
		first := func(name string) string {
			if len(v[name]) == 0 {
				return ""
			}
			return v[name][0]
		}
		if c := def.Results.SkipIf; c != nil && strings.EqualFold(first(c.Field), c.Equals) {
			continue
		}
		c := candidate{titles: v[FieldTitle], matched: v[FieldMatched], kind: indexer.Category(strings.ToLower(first(FieldKind)))}
		if len(c.titles) == 0 || wantKind && !c.kind.Valid() {
			continue
		}
		if m := yearPattern.FindString(first(FieldYear)); m != "" {
			c.year, _ = strconv.Atoi(m)
		}
		if id := strings.ToLower(first(FieldIMDbID)); imdbPattern.MatchString(id) {
			c.imdbID = id
		}
		if f, err := strconv.ParseFloat(first(FieldRank), 64); err == nil {
			c.rank, c.hasRank = f, true
		}
		out = append(out, c)
	}
	slices.SortStableFunc(out, func(a, b candidate) int {
		switch {
		case a.hasRank && b.hasRank:
			return cmp.Compare(a.rank, b.rank)
		case a.hasRank:
			return -1
		case b.hasRank:
			return 1
		}
		return 0
	})
	return out
}

// accept applies the acceptance rules to one source's candidates. A title
// equal to the query title is never an alternative, though its IMDb id is
// returned. When the source reports which titles it matched, a candidate
// counts only when one of them is the query title. Otherwise only the
// first candidate counts, and only when its title shares no significant
// word with the query: a catalogue that ranks by similar words puts such
// a title first without it being a translation. With a year in the query,
// a candidate's known year must be within one of it.
func accept(def *Definition, cands []candidate, title, query string, year int) (alts []indexer.AltTitle, imdbID string) {
	_, reportsMatch := def.Results.Fields[FieldMatched]
	for i, c := range cands {
		if !reportsMatch && i > 0 {
			break
		}
		if year > 0 && c.year > 0 && (c.year < year-1 || c.year > year+1) {
			continue
		}
		verified := slices.ContainsFunc(c.matched, func(m string) bool { return release.NormaliseTitle(m) == query })
		if reportsMatch && !verified {
			continue
		}
		for _, t := range c.titles {
			norm := release.NormaliseTitle(t)
			switch {
			case norm == "":
			case norm == query:
				if imdbID == "" {
					imdbID = c.imdbID
				}
			case !verified && release.SharesWord(t, title):
			default:
				alts = append(alts, indexer.AltTitle{Title: t, Year: c.year, Kind: c.kind, IMDbID: c.imdbID, Verified: verified})
			}
		}
	}
	return alts, imdbID
}

// merge combines the titles of every source, given in definition order,
// by normalised title. With agreement set it keeps the most reliable ones:
//
//   - When any title is verified, only verified titles are kept.
//   - Otherwise a title must come from at least two sources.
//   - When a kept title comes from several sources, titles that come from
//     only one are dropped as other works that share the query's title.
//
// The rest are ordered by the first source that gave them, and at most
// MaxAlternatives are kept.
func merge(found []accepted, agreement bool) indexer.TitleLookup {
	var out indexer.TitleLookup
	type entry struct {
		alt   indexer.AltTitle
		first int
	}
	var entries []*entry
	byTitle := map[string]*entry{}
	for i, acc := range found {
		if out.IMDbID == "" {
			out.IMDbID = acc.imdbID
		}
		for _, a := range acc.alts {
			key := release.NormaliseTitle(a.Title)
			e, ok := byTitle[key]
			if !ok {
				e = &entry{alt: a, first: i}
				e.alt.Sources = nil
				byTitle[key] = e
				entries = append(entries, e)
			}
			e.alt.Verified = e.alt.Verified || a.Verified
			e.alt.Year = cmp.Or(e.alt.Year, a.Year)
			e.alt.Kind = cmp.Or(e.alt.Kind, a.Kind)
			e.alt.IMDbID = cmp.Or(e.alt.IMDbID, a.IMDbID)
			for _, s := range a.Sources {
				if !slices.Contains(e.alt.Sources, s) {
					e.alt.Sources = append(e.alt.Sources, s)
				}
			}
		}
	}
	slices.SortStableFunc(entries, func(a, b *entry) int { return cmp.Compare(a.first, b.first) })
	switch {
	case !agreement:
	case slices.ContainsFunc(entries, func(e *entry) bool { return e.alt.Verified }):
		entries = slices.DeleteFunc(entries, func(e *entry) bool { return !e.alt.Verified })
	default:
		entries = slices.DeleteFunc(entries, func(e *entry) bool { return sourceCount(e.alt) < 2 })
	}
	if agreement && slices.ContainsFunc(entries, func(e *entry) bool { return sourceCount(e.alt) > 1 }) {
		entries = slices.DeleteFunc(entries, func(e *entry) bool { return sourceCount(e.alt) < 2 })
	}
	for _, e := range entries[:min(len(entries), MaxAlternatives)] {
		out.Alternatives = append(out.Alternatives, e.alt)
	}
	return out
}

// sourceCount is the number of distinct sources that gave a title; one
// source asked in several languages counts once.
func sourceCount(a indexer.AltTitle) int {
	ids := map[string]bool{}
	for _, s := range a.Sources {
		id, _, _ := strings.Cut(s, " (")
		ids[id] = true
	}
	return len(ids)
}
