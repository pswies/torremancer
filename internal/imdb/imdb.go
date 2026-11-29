// Package imdb finds the IMDb id of a movie or TV series from its title and
// year.
package imdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"

	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/release"
)

// Default endpoints.
const (
	DefaultSuggestionURL = "https://v3.sg.media-imdb.com/suggestion"
	DefaultCinemetaURL   = "https://v3-cinemeta.strem.io"
)

// Resolver looks titles up on the IMDb suggestion endpoint, falling back to
// Cinemeta, and caches every answer, including "not found", for its
// lifetime. It is safe for concurrent use.
type Resolver struct {
	http          *httpx.Client
	suggestionURL string
	cinemetaURL   string

	mu    sync.Mutex
	cache map[cacheKey]string
}

type cacheKey struct {
	title string
	year  int
	kind  release.Kind
}

// New returns a Resolver using the public endpoints.
func New(client *httpx.Client) *Resolver {
	return NewWithEndpoints(client, DefaultSuggestionURL, DefaultCinemetaURL)
}

// NewWithEndpoints returns a Resolver using the given base URLs, without a
// trailing slash.
func NewWithEndpoints(client *httpx.Client, suggestionURL, cinemetaURL string) *Resolver {
	return &Resolver{
		http:          client,
		suggestionURL: strings.TrimRight(suggestionURL, "/"),
		cinemetaURL:   strings.TrimRight(cinemetaURL, "/"),
		cache:         map[cacheKey]string{},
	}
}

// candidate is one entry from either endpoint.
type candidate struct {
	id    string
	title string
	year  int
	kind  string // IMDb title type, e.g. "movie", "tvSeries"
}

// Resolve returns the IMDb id ("tt…") of the title, or "" with a nil error
// when nothing matches. year 0 means unknown; otherwise an entry's year may
// differ by one. kind KindMovie accepts movies, shorts and videos; KindEpisode
// and KindSeasonPack accept TV series; KindOther accepts either. An error
// means no endpoint answered; it is not cached.
func (r *Resolver) Resolve(ctx context.Context, title string, year int, kind release.Kind) (string, error) {
	want := normalise(title)
	if want == "" {
		return "", nil
	}
	if kind == release.KindSeasonPack {
		kind = release.KindEpisode
	}
	key := cacheKey{want, year, kind}
	r.mu.Lock()
	id, ok := r.cache[key]
	r.mu.Unlock()
	if ok {
		return id, nil
	}

	var errs []error
	answered := false
	cands, err := r.suggestions(ctx, want)
	if err != nil {
		errs = append(errs, fmt.Errorf("imdb suggestions: %w", err))
	} else {
		answered = true
	}
	id = pick(cands, want, year, kind)
	if id == "" {
		for _, catalog := range cinemetaCatalogs(kind) {
			cands, err := r.cinemeta(ctx, catalog, want)
			if err != nil {
				errs = append(errs, fmt.Errorf("cinemeta: %w", err))
				continue
			}
			answered = true
			if id = pick(cands, want, year, kind); id != "" {
				break
			}
		}
	}
	if id == "" && !answered {
		return "", errors.Join(errs...)
	}
	r.mu.Lock()
	r.cache[key] = id
	r.mu.Unlock()
	return id, nil
}

func (r *Resolver) suggestions(ctx context.Context, query string) ([]candidate, error) {
	first, _ := firstRune(query)
	u := r.suggestionURL + "/" + url.PathEscape(first) + "/" + url.PathEscape(query) + ".json"
	resp, err := r.http.Get(ctx, u)
	if err != nil {
		return nil, err
	}
	var body struct {
		D []struct {
			ID  string `json:"id"`
			L   string `json:"l"`
			Y   int    `json:"y"`
			QID string `json:"qid"`
		} `json:"d"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		return nil, fmt.Errorf("decoding response: %w", err)
	}
	out := make([]candidate, 0, len(body.D))
	for _, d := range body.D {
		out = append(out, candidate{id: d.ID, title: d.L, year: d.Y, kind: d.QID})
	}
	return out, nil
}

func firstRune(s string) (string, bool) {
	for _, r := range s {
		return string(r), true
	}
	return "", false
}

func cinemetaCatalogs(kind release.Kind) []string {
	switch kind {
	case release.KindMovie:
		return []string{"movie"}
	case release.KindEpisode:
		return []string{"series"}
	}
	return []string{"movie", "series"}
}

var yearPattern = regexp.MustCompile(`\d{4}`)

func (r *Resolver) cinemeta(ctx context.Context, catalog, query string) ([]candidate, error) {
	u := r.cinemetaURL + "/catalog/" + catalog + "/top/search=" + url.PathEscape(query) + ".json"
	resp, err := r.http.Get(ctx, u)
	if err != nil {
		return nil, err
	}
	var body struct {
		Metas []struct {
			ID          string `json:"id"`
			IMDbID      string `json:"imdb_id"`
			Name        string `json:"name"`
			ReleaseInfo string `json:"releaseInfo"`
		} `json:"metas"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		return nil, fmt.Errorf("decoding response: %w", err)
	}
	kind := "movie"
	if catalog == "series" {
		kind = "tvSeries"
	}
	out := make([]candidate, 0, len(body.Metas))
	for _, m := range body.Metas {
		id := m.IMDbID
		if id == "" {
			id = m.ID
		}
		year, _ := strconv.Atoi(yearPattern.FindString(m.ReleaseInfo))
		out = append(out, candidate{id: id, title: m.Name, year: year, kind: kind})
	}
	return out, nil
}

var idPattern = regexp.MustCompile(`^tt\d{7,10}$`)

// pick returns the id of the first candidate, in the endpoint's ranking,
// whose normalised title equals title and whose year and kind fit.
func pick(cands []candidate, title string, year int, kind release.Kind) string {
	for _, c := range cands {
		if !idPattern.MatchString(c.id) || !kindFits(c.kind, kind) || normalise(c.title) != title {
			continue
		}
		if year > 0 && c.year > 0 && (c.year < year-1 || c.year > year+1) {
			continue
		}
		return c.id
	}
	return ""
}

func kindFits(imdbKind string, want release.Kind) bool {
	movie := imdbKind == "movie" || imdbKind == "short" || imdbKind == "tvMovie" ||
		imdbKind == "video" || imdbKind == "tvSpecial" || imdbKind == "tvShort"
	series := imdbKind == "tvSeries" || imdbKind == "tvMiniSeries"
	switch want {
	case release.KindMovie:
		return movie
	case release.KindEpisode, release.KindSeasonPack:
		return series
	}
	return movie || series
}

var stripMarks = transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)

// normalise lowercases s, removes diacritics, spells "&" as "and" and
// reduces everything other than letters and digits to single spaces.
func normalise(s string) string {
	if t, _, err := transform.String(stripMarks, s); err == nil {
		s = t
	}
	s = strings.ReplaceAll(strings.ToLower(s), "&", " and ")
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), " ")
}
