package subtitles

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/sanitize"
)

// OpenSubtitlesLegacyBaseURL is the opensubtitles.org REST API.
const OpenSubtitlesLegacyBaseURL = "https://rest.opensubtitles.org"

// legacyUserAgent is the X-User-Agent value the opensubtitles.org REST API
// accepts from unregistered clients.
const legacyUserAgent = "TemporaryUserAgent"

// OpenSubtitlesLegacy searches the key-less opensubtitles.org REST API by
// file hash and size, and by IMDb id or title.
type OpenSubtitlesLegacy struct {
	client *httpx.Client
	opts   ProviderOptions
}

// NewOpenSubtitlesLegacy returns the opensubtitles.org provider.
func NewOpenSubtitlesLegacy(client *httpx.Client, opts ProviderOptions) *OpenSubtitlesLegacy {
	return &OpenSubtitlesLegacy{client: client, opts: opts.withDefaults(OpenSubtitlesLegacyBaseURL)}
}

// ID implements Provider.
func (*OpenSubtitlesLegacy) ID() string { return config.ProviderOpenSubtitlesLegacy }

// Search implements Provider. It sends one query by file hash and size and
// one by IMDb id (or title when the id is unknown), and merges the results.
func (p *OpenSubtitlesLegacy) Search(ctx context.Context, req Request) ([]Candidate, error) {
	lang := LookupLanguage(req.Language).Legacy
	var queries []map[string]string
	if reMovieHash.MatchString(strings.ToLower(req.FileHash)) && req.FileSize > 0 {
		queries = append(queries, map[string]string{
			"moviehash":     strings.ToLower(req.FileHash),
			"moviebytesize": strconv.FormatInt(req.FileSize, 10),
			"sublanguageid": lang,
		})
	}
	q := map[string]string{"sublanguageid": lang}
	if imdb := imdbNumber(req.IMDbID); imdb != "" {
		q["imdbid"] = imdb
	} else if title := strings.ToLower(strings.TrimSpace(req.Title)); title != "" {
		q["query"] = title
	}
	if q["imdbid"] != "" || q["query"] != "" {
		if req.Season > 0 {
			q["season"] = strconv.Itoa(req.Season)
		}
		if req.Episode > 0 {
			q["episode"] = strconv.Itoa(req.Episode)
		}
		queries = append(queries, q)
	}

	seen := make(map[string]bool)
	var out []Candidate
	var firstErr error
	for _, q := range queries {
		cands, err := p.search(ctx, q, req)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for i := range cands {
			if seen[cands[i].Ref] {
				continue
			}
			seen[cands[i].Ref] = true
			out = append(out, cands[i])
		}
	}
	if len(out) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

// legacySearchPath builds "/search/key-value/..." with the segments sorted
// by key, the order the API expects.
func legacySearchPath(q map[string]string) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("/search")
	for _, k := range keys {
		b.WriteString("/" + k + "-" + url.PathEscape(q[k]))
	}
	return b.String()
}

func (p *OpenSubtitlesLegacy) search(ctx context.Context, q map[string]string, req Request) ([]Candidate, error) {
	header := http.Header{"X-User-Agent": []string{legacyUserAgent}}
	resp, err := getPage(ctx, p.client, p.ID(), p.opts.BaseURL+legacySearchPath(q), header)
	if err != nil {
		return nil, err
	}
	var rows []legacyRow
	if err := json.Unmarshal(resp.Body, &rows); err != nil {
		return nil, fmt.Errorf("%s: unexpected search response", p.ID())
	}
	want := LookupLanguage(req.Language).Legacy
	var out []Candidate
	for i := range rows {
		r := &rows[i]
		if r.SubDownloadLink == "" || (r.SubLanguageID != "" && r.SubLanguageID != want) || atoi(r.SubSumCD) > 1 {
			continue
		}
		name := r.MovieReleaseName
		if strings.TrimSpace(name) == "" {
			name = strings.TrimSuffix(r.SubFileName, path.Ext(r.SubFileName))
		}
		rating, _ := strconv.ParseFloat(r.SubRating, 64)
		c := Candidate{
			ProviderID:        p.ID(),
			Ref:               r.SubDownloadLink,
			Language:          req.Language,
			ReleaseName:       sanitize.Text(name),
			HashMatch:         r.MatchedBy == "moviehash",
			HearingImpaired:   r.SubHearingImpaired == "1",
			MachineTranslated: r.SubAutoTranslation == "1",
			Rating:            rating,
			Downloads:         atoi(r.SubDownloadsCnt),
			Year:              atoi(r.MovieYear),
			Season:            atoi(r.SeriesSeason),
			Episode:           atoi(r.SeriesEpisode),
		}
		if f := strings.ToLower(r.SubFormat); subtitleExtensions[f] {
			c.Format = f
		}
		out = append(out, c)
	}
	return out, nil
}

// Download implements Provider. The file is gzip compressed.
func (p *OpenSubtitlesLegacy) Download(ctx context.Context, c Candidate) ([]byte, string, error) {
	u, err := url.Parse(c.Ref)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, "", fmt.Errorf("%s: invalid download link", p.ID())
	}
	resp, err := getPage(ctx, p.client, p.ID(), c.Ref, http.Header{"X-User-Agent": []string{legacyUserAgent}}, httpx.WithMaxBody(MaxArchiveSize))
	if err != nil {
		return nil, "", err
	}
	return resp.Body, attachmentName(resp.Header, resp.URL), nil
}

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

type legacyRow struct {
	MatchedBy          string `json:"MatchedBy"`
	SubFileName        string `json:"SubFileName"`
	SubFormat          string `json:"SubFormat"`
	SubLanguageID      string `json:"SubLanguageID"`
	SubHearingImpaired string `json:"SubHearingImpaired"`
	SubAutoTranslation string `json:"SubAutoTranslation"`
	SubRating          string `json:"SubRating"`
	SubDownloadsCnt    string `json:"SubDownloadsCnt"`
	SubSumCD           string `json:"SubSumCD"`
	SubDownloadLink    string `json:"SubDownloadLink"`
	MovieReleaseName   string `json:"MovieReleaseName"`
	MovieYear          string `json:"MovieYear"`
	SeriesSeason       string `json:"SeriesSeason"`
	SeriesEpisode      string `json:"SeriesEpisode"`
}
