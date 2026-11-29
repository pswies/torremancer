package subtitles

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/sanitize"
)

// GestdownBaseURL is the Gestdown API, a front end to Addic7ed.
const GestdownBaseURL = "https://api.gestdown.info"

// Gestdown searches TV episode subtitles by show name, season and episode.
type Gestdown struct {
	client *httpx.Client
	opts   ProviderOptions

	mu    sync.Mutex
	shows map[string]string // normalised title -> show id; "" = not found
}

// NewGestdown returns the Gestdown provider.
func NewGestdown(client *httpx.Client, opts ProviderOptions) *Gestdown {
	return &Gestdown{client: client, opts: opts.withDefaults(GestdownBaseURL), shows: make(map[string]string)}
}

// ID implements Provider.
func (*Gestdown) ID() string { return config.ProviderGestdown }

// Search implements Provider. Only single episodes are served.
func (p *Gestdown) Search(ctx context.Context, req Request) ([]Candidate, error) {
	if req.Season <= 0 || req.Episode <= 0 || strings.TrimSpace(req.Title) == "" {
		return nil, nil
	}
	showID, err := p.show(ctx, req.Title)
	if err != nil || showID == "" {
		return nil, err
	}
	lang := LookupLanguage(req.Language)
	var body struct {
		MatchingSubtitles []struct {
			SubtitleID      string   `json:"subtitleId"`
			Version         string   `json:"version"`
			Completed       bool     `json:"completed"`
			HearingImpaired bool     `json:"hearingImpaired"`
			DownloadURI     string   `json:"downloadUri"`
			Language        string   `json:"language"`
			DownloadCount   int      `json:"downloadCount"`
			Qualities       []string `json:"qualities"`
			Release         *string  `json:"release"`
		} `json:"matchingSubtitles"`
	}
	var lastErr error
	for _, name := range lang.SiteNames {
		u := fmt.Sprintf("%s/subtitles/get/%s/%d/%d/%s", p.opts.BaseURL, url.PathEscape(showID), req.Season, req.Episode, url.PathEscape(name))
		resp, err := getPage(ctx, p.client, p.ID(), u, nil)
		if err != nil {
			// 404: no subtitles for this episode and language; 423: the
			// show is being refreshed, results come later.
			if isStatus(err, http.StatusNotFound, http.StatusLocked) {
				continue
			}
			lastErr = err
			continue
		}
		if err := json.Unmarshal(resp.Body, &body); err != nil {
			return nil, fmt.Errorf("%s: decoding subtitles: %w", p.ID(), err)
		}
		break
	}
	if len(body.MatchingSubtitles) == 0 {
		return nil, lastErr
	}
	var out []Candidate
	for _, s := range body.MatchingSubtitles {
		if !s.Completed || s.DownloadURI == "" {
			continue
		}
		name := s.Version
		if s.Release != nil && *s.Release != "" {
			name = *s.Release
		}
		if len(s.Qualities) > 0 {
			name += " " + strings.Join(s.Qualities, " ")
		}
		out = append(out, Candidate{
			ProviderID:      p.ID(),
			Ref:             s.DownloadURI,
			Language:        req.Language,
			ReleaseName:     sanitize.Text(req.Title + " " + episodeTag(req.Season, req.Episode) + " " + name),
			Format:          "srt",
			HearingImpaired: s.HearingImpaired,
			Downloads:       s.DownloadCount,
			Season:          req.Season,
			Episode:         req.Episode,
		})
	}
	return out, nil
}

// show returns the Gestdown id of the show titled title, preferring an
// exact name match over the first search result.
func (p *Gestdown) show(ctx context.Context, title string) (string, error) {
	key := normaliseTitle(title)
	p.mu.Lock()
	id, ok := p.shows[key]
	p.mu.Unlock()
	if ok {
		return id, nil
	}
	resp, err := getPage(ctx, p.client, p.ID(), p.opts.BaseURL+"/shows/search/"+url.PathEscape(title), nil)
	if err != nil && !isStatus(err, http.StatusNotFound) {
		return "", err
	}
	if err == nil {
		var body struct {
			Shows []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"shows"`
		}
		if err := json.Unmarshal(resp.Body, &body); err != nil {
			return "", fmt.Errorf("%s: decoding show search: %w", p.ID(), err)
		}
		for _, s := range body.Shows {
			if normaliseTitle(s.Name) == key {
				id = s.ID
				break
			}
		}
		if id == "" && len(body.Shows) > 0 {
			id = body.Shows[0].ID
		}
	}
	p.mu.Lock()
	p.shows[key] = id
	p.mu.Unlock()
	return id, nil
}

// Download implements Provider.
func (p *Gestdown) Download(ctx context.Context, c Candidate) ([]byte, string, error) {
	u, err := resolveRef(p.opts.BaseURL, c.Ref)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", p.ID(), err)
	}
	resp, err := getPage(ctx, p.client, p.ID(), u, nil, httpx.WithMaxBody(MaxArchiveSize))
	if err != nil {
		return nil, "", err
	}
	return resp.Body, attachmentName(resp.Header, resp.URL), nil
}

func episodeTag(season, episode int) string {
	return "S" + pad2(season) + "E" + pad2(episode)
}

func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// normaliseTitle lowercases a title and keeps its letters and digits as
// space-separated words, for comparing titles across sites.
func normaliseTitle(s string) string {
	return strings.Join(splitTokens(strings.ReplaceAll(s, "&", " and ")), " ")
}
