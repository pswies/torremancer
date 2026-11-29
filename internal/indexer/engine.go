package indexer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/pswies/torremancer/internal/httpx"
)

// DefaultLimit is substituted for {{limit}} when Query.Limit is 0.
const DefaultLimit = 50

// Engine runs single indexer definitions. It is safe for concurrent use.
type Engine struct {
	http *httpx.Client
}

// NewEngine returns an Engine that sends its requests through client.
func NewEngine(client *httpx.Client) *Engine {
	return &Engine{http: client}
}

// FetchResult is the outcome of one indexer search.
type FetchResult struct {
	Results []Result
	// Mirror is the base URL that answered.
	Mirror string
	// Rows is the number of rows found in the response.
	Rows int
	// Dropped counts rows without a title or any way to reach the torrent.
	Dropped int
	// Skipped counts rows removed by results.skip_if.
	Skipped int
	// Filtered counts rows removed by search.client_filter or the limit.
	Filtered int
}

// Fetch searches one indexer, trying its mirrors in order until one
// answers. q.IMDbID must be set for definitions that require it.
func (e *Engine) Fetch(ctx context.Context, def *Definition, q Query) (*FetchResult, error) {
	vars := searchVars(q)
	if def.Search.Requires == RequiresIMDbID && vars["imdb_id"] == "" {
		return nil, errors.New("this indexer needs an IMDb id")
	}
	page, err := e.FetchPage(ctx, def.Kind, def.BaseURLs, &def.Search.RequestSpec, &def.Results, vars)
	if err != nil {
		return nil, err
	}
	res := &FetchResult{Mirror: page.Mirror, Rows: page.Len()}
	words := queryWords(vars["query"])
	for i := range page.rows {
		vals := page.Values(i, def.Results.Fields)
		if c := def.Results.SkipIf; c != nil && strings.EqualFold(vals[c.Field], c.Equals) {
			res.Skipped++
			continue
		}
		result, ok := makeResult(def, vals, page.URL)
		if !ok {
			res.Dropped++
			continue
		}
		if def.Search.ClientFilter && !matchesWords(result.Title, words) {
			res.Filtered++
			continue
		}
		if q.Limit > 0 && len(res.Results) >= q.Limit {
			res.Filtered++
			continue
		}
		res.Results = append(res.Results, result)
	}
	return res, nil
}

// Page is a parsed answer of one mirror: its rows, ready for field rules.
type Page struct {
	// Mirror is the base URL that answered, with placeholders filled in.
	Mirror string
	// URL is the final address of the answer, after redirects.
	URL  *url.URL
	rows []row
}

// Len returns the number of rows.
func (p *Page) Len() int { return len(p.rows) }

// Values applies the field rules to row i and returns the final value of
// every field.
func (p *Page) Values(i int, fields map[string]FieldRule) map[string]string {
	return rowValues(p.rows[i], fields)
}

// ValueLists applies the field rules to row i like Values, but keeps every
// value a rule finds: each element of a JSON array (nested arrays
// flattened) or each matching HTML or XML element. Empty values and
// repeats are left out.
func (p *Page) ValueLists(i int, fields map[string]FieldRule) map[string][]string {
	return rowValueLists(p.rows[i], fields)
}

// FetchPage sends req to each mirror in baseURLs in turn and returns the
// rows of the first answer that can be read as kind. vars fill the
// placeholders of req and of the mirrors; values used in a mirror's host
// must already be checked by the caller.
func (e *Engine) FetchPage(ctx context.Context, kind Kind, baseURLs []string, req *RequestSpec, results *ResultsSpec, vars map[string]string) (*Page, error) {
	merr := &MirrorsError{}
	for i, base := range baseURLs {
		base = substitute(base, vars, func(s string) string { return s })
		mctx, cancel := mirrorContext(ctx, len(baseURLs)-i)
		page, err := e.fetchMirror(mctx, kind, base, req, results, vars)
		cancel()
		if err == nil {
			page.Mirror = base
			return page, nil
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s: %w", hostOf(base), ctx.Err())
		}
		merr.Errs = append(merr.Errs, fmt.Sprintf("%s: %v", hostOf(base), err))
		merr.causes = append(merr.causes, err)
	}
	return nil, merr
}

// mirrorContext gives one mirror an equal share of the time left in ctx
// among the remaining mirrors, so a mirror that hangs leaves time for the
// next.
func mirrorContext(ctx context.Context, remaining int) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	if !ok || remaining <= 1 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, time.Until(deadline)/time.Duration(remaining))
}

// MirrorsError reports that every mirror of an indexer failed.
type MirrorsError struct {
	// Errs holds one message per mirror, in the order tried.
	Errs []string
	// causes are the errors behind Errs, so errors.Is and errors.As see
	// them, such as an *httpx.StatusError.
	causes []error
}

func (e *MirrorsError) Unwrap() []error { return e.causes }

func (e *MirrorsError) Error() string {
	if len(e.Errs) == 1 {
		return e.Errs[0]
	}
	return "all mirrors failed: " + strings.Join(e.Errs, "; ")
}

func hostOf(base string) string {
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		return u.Host
	}
	return base
}

func searchVars(q Query) map[string]string {
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultLimit
	}
	id := normaliseIMDbID(q.IMDbID)
	return map[string]string{
		"query":    strings.TrimSpace(q.Text),
		"imdb_id":  id,
		"imdb_num": strings.TrimPrefix(id, "tt"),
		"limit":    strconv.Itoa(limit),
	}
}

// searchRequest builds the request for one mirror. Placeholders are
// escaped for where they appear: path segment, query string or JSON string.
func searchRequest(ctx context.Context, kind Kind, s *RequestSpec, base string, vars map[string]string) (*http.Request, error) {
	path, rawQuery, _ := strings.Cut(s.Path, "?")
	target := base + substitute(path, vars, url.PathEscape)
	parts := []string{}
	if rawQuery != "" {
		parts = append(parts, substitute(rawQuery, vars, url.QueryEscape))
	}
	if len(s.Query) > 0 {
		values := url.Values{}
		for k, v := range s.Query {
			values.Set(k, substitute(v, vars, func(s string) string { return s }))
		}
		parts = append(parts, values.Encode())
	}
	if len(parts) > 0 {
		target += "?" + strings.Join(parts, "&")
	}
	if _, err := url.Parse(target); err != nil {
		return nil, err
	}
	var req *http.Request
	var err error
	if s.Body != "" {
		body := substitute(s.Body, vars, escapeJSON)
		req, err = http.NewRequestWithContext(ctx, s.Method, target, bytes.NewReader([]byte(body)))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
		}
	} else {
		req, err = http.NewRequestWithContext(ctx, s.Method, target, http.NoBody)
	}
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", acceptHeader(kind))
	return req, nil
}

func acceptHeader(k Kind) string {
	switch k {
	case KindJSON:
		// JSON:API servers, such as Kitsu, refuse a request that accepts only
		// plain JSON.
		return "application/json, */*;q=0.5"
	case KindRSS:
		return "application/rss+xml, application/xml;q=0.9, text/xml;q=0.8, */*;q=0.5"
	}
	return "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8"
}

func (e *Engine) fetchMirror(ctx context.Context, kind Kind, base string, spec *RequestSpec, results *ResultsSpec, vars map[string]string) (*Page, error) {
	req, err := searchRequest(ctx, kind, spec, base, vars)
	if err != nil {
		return nil, err
	}
	resp, err := e.http.Do(req)
	if err != nil {
		return nil, err
	}
	if kind == KindRSS && !hasElement(resp.Body, rssRowName(results)) {
		// Feeds answer an empty search with anything from an empty channel
		// to a bare "</channel></rss>". Anything else, such as an HTML error
		// or challenge page, is a failure so the next mirror is tried.
		if !looksLikeFeed(resp.Body) {
			return nil, errors.New("response is not a feed")
		}
		return &Page{URL: resp.URL}, nil
	}
	doc, err := parseDocument(kind, resp.Body, resp.Header.Get("Content-Type"))
	if err != nil {
		return nil, err
	}
	rows, err := doc.rows(results)
	if err != nil {
		return nil, err
	}
	return &Page{URL: resp.URL, rows: rows}, nil
}

// queryWords splits text into lowercase words of letters and digits.
func queryWords(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !isWordRune(r)
	})
}

func isWordRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r > 0x7f
}

// matchesWords reports whether every word occurs in title.
func matchesWords(title string, words []string) bool {
	norm := " " + strings.Join(queryWords(title), " ") + " "
	for _, w := range words {
		if !strings.Contains(norm, w) {
			return false
		}
	}
	return true
}

// Resolve fills the fields r lacks from its details page, using def's
// detail step. A result that already has a magnet link, info-hash or
// torrent URL is returned without a request.
func (e *Engine) Resolve(ctx context.Context, def *Definition, r Result) (Result, error) {
	finishLinks(&r)
	if r.Magnet != "" || r.InfoHash != "" || r.TorrentURL != "" {
		return r, nil
	}
	if def.Detail == nil {
		return r, fmt.Errorf("%s: result has no magnet, info-hash or torrent link", def.ID)
	}
	if r.DetailsURL == "" {
		return r, fmt.Errorf("%s: result has no details page", def.ID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.DetailsURL, http.NoBody)
	if err != nil {
		return r, err
	}
	req.Header.Set("Accept", acceptHeader(def.Detail.Kind))
	resp, err := e.http.Do(req)
	if err != nil {
		return r, fmt.Errorf("%s: fetching details: %w", def.ID, err)
	}
	doc, err := parseDocument(def.Detail.Kind, resp.Body, resp.Header.Get("Content-Type"))
	if err != nil {
		return r, fmt.Errorf("%s: details page: %w", def.ID, err)
	}
	fill(&r, def.Detail.Fields, rowValues(doc.root(), def.Detail.Fields), resp.URL)
	finishLinks(&r)
	if r.Magnet == "" && r.InfoHash == "" && r.TorrentURL == "" {
		return r, fmt.Errorf("%s: details page has no magnet, info-hash or torrent link", def.ID)
	}
	return r, nil
}
