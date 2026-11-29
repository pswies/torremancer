package subtitles

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/sanitize"
	"github.com/pswies/torremancer/internal/version"
)

// OpenSubtitlesBaseURL is the api.opensubtitles.com REST API.
const OpenSubtitlesBaseURL = "https://api.opensubtitles.com/api/v1"

// Back-off after a 429 response without a usable Retry-After header: it
// starts at the minimum and doubles on each further 429 up to the maximum.
const (
	minBackoff = 10 * time.Second
	maxBackoff = 10 * time.Minute
	// loginRetryDelay spaces login attempts after a failure that was not a
	// rejection of the credentials; the API allows few logins per hour.
	loginRetryDelay = 10 * time.Minute
	// quotaFallback is how long downloads pause when the API reports an
	// exhausted quota without a readable reset time.
	quotaFallback = time.Hour
)

// hosts the login response may direct further requests to.
var openSubtitlesHosts = map[string]bool{"api.opensubtitles.com": true, "vip-api.opensubtitles.com": true}

var reMovieHash = regexp.MustCompile(`^[0-9a-f]{16}$`)

// OpenSubtitles searches and downloads from api.opensubtitles.com. It needs
// an API key; with a username and password it logs in for the user's own
// download quota. The key, token, username and password never appear in
// errors or log records.
type OpenSubtitles struct {
	client    *httpx.Client
	creds     config.OpenSubtitles
	opts      ProviderOptions
	userAgent string

	mu            sync.Mutex
	baseURL       string
	token         string
	loginRejected bool
	loginRetryAt  time.Time
	loggedOff     bool // the missing-key notice was logged
	quotaUntil    time.Time
	backoffUntil  time.Time
	backoffStep   time.Duration
}

// NewOpenSubtitles returns the api.opensubtitles.com provider.
func NewOpenSubtitles(client *httpx.Client, creds config.OpenSubtitles, opts ProviderOptions) *OpenSubtitles {
	opts = opts.withDefaults(OpenSubtitlesBaseURL)
	return &OpenSubtitles{
		client:    client,
		creds:     creds,
		opts:      opts,
		userAgent: "torremancer v" + version.Version,
		baseURL:   opts.BaseURL,
	}
}

// ID implements Provider.
func (*OpenSubtitles) ID() string { return config.ProviderOpenSubtitles }

// available reports whether requests may be sent now. With no API key it
// logs once that the provider is off.
func (p *OpenSubtitles) available(forDownload bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.creds.APIKey.IsSet() {
		if !p.loggedOff {
			p.loggedOff = true
			p.opts.Logger.Info("opensubtitles: no API key configured; provider skipped")
		}
		return errSkip
	}
	now := p.opts.Now()
	if now.Before(p.backoffUntil) {
		return fmt.Errorf("opensubtitles: %w until %s", ErrRateLimited, p.backoffUntil.Format(time.RFC3339))
	}
	if forDownload || !p.quotaUntil.IsZero() {
		if now.Before(p.quotaUntil) {
			return fmt.Errorf("opensubtitles: %w until %s", ErrQuotaExhausted, p.quotaUntil.Format(time.RFC3339))
		}
		p.quotaUntil = time.Time{}
	}
	return nil
}

// errSkip makes Search return no candidates and no error.
var errSkip = errors.New("skip")

// Search implements Provider.
func (p *OpenSubtitles) Search(ctx context.Context, req Request) ([]Candidate, error) {
	if err := p.available(false); err != nil {
		if errors.Is(err, errSkip) || errors.Is(err, ErrQuotaExhausted) {
			return nil, nil
		}
		return nil, err
	}
	p.ensureLogin(ctx)

	lang := LookupLanguage(req.Language)
	q := url.Values{}
	q.Set("languages", lang.OpenSubtitles)
	if hash := strings.ToLower(req.FileHash); reMovieHash.MatchString(hash) {
		q.Set("moviehash", hash)
	}
	tv := req.Season > 0 || req.Kind == release.KindEpisode || req.Kind == release.KindSeasonPack
	if imdb := imdbNumber(req.IMDbID); imdb != "" {
		if tv {
			q.Set("parent_imdb_id", imdb)
		} else {
			q.Set("imdb_id", imdb)
		}
	} else if title := strings.ToLower(strings.TrimSpace(req.Title)); title != "" {
		q.Set("query", title)
		if !tv && req.Year > 0 {
			q.Set("year", strconv.Itoa(req.Year))
		}
	} else if q.Get("moviehash") == "" {
		return nil, nil
	}
	if tv && req.Season > 0 {
		q.Set("season_number", strconv.Itoa(req.Season))
		if req.Episode > 0 {
			q.Set("episode_number", strconv.Itoa(req.Episode))
		}
	}
	// Encode sorts the parameters by key, which the API asks for to avoid a
	// redirect.
	resp, err := p.do(ctx, http.MethodGet, "/subtitles?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var body osSearchResponse
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		return nil, fmt.Errorf("opensubtitles: decoding search response: %w", err)
	}
	var out []Candidate
	for _, d := range body.Data {
		a := d.Attributes
		if len(a.Files) != 1 || a.Files[0].FileID == 0 {
			// Multi-part (CD1/CD2) subtitles do not fit one video file.
			continue
		}
		f := a.Files[0]
		c := Candidate{
			ProviderID:        p.ID(),
			Ref:               strconv.FormatInt(f.FileID, 10),
			Language:          req.Language,
			ReleaseName:       sanitize.Text(a.Release),
			HashMatch:         a.MovieHashMatch,
			HearingImpaired:   a.HearingImpaired,
			MachineTranslated: a.MachineTranslated || a.AITranslated,
			Rating:            a.Ratings,
			Downloads:         a.DownloadCount,
			Year:              a.FeatureDetails.Year,
			Season:            a.FeatureDetails.SeasonNumber,
			Episode:           a.FeatureDetails.EpisodeNumber,
		}
		if ext := extOf(f.FileName); subtitleExtensions[ext] {
			c.Format = ext
		}
		if c.ReleaseName == "" {
			c.ReleaseName = sanitize.Text(f.FileName)
		}
		out = append(out, c)
	}
	return out, nil
}

// Download implements Provider. Each call uses one download of the quota.
func (p *OpenSubtitles) Download(ctx context.Context, c Candidate) ([]byte, string, error) {
	if err := p.available(true); err != nil {
		if errors.Is(err, errSkip) {
			return nil, "", errors.New("opensubtitles: no API key configured")
		}
		return nil, "", err
	}
	fileID, err := strconv.ParseInt(c.Ref, 10, 64)
	if err != nil {
		return nil, "", fmt.Errorf("opensubtitles: invalid file id %q", c.Ref)
	}
	p.ensureLogin(ctx)
	payload, _ := json.Marshal(map[string]int64{"file_id": fileID})
	resp, err := p.do(ctx, http.MethodPost, "/download", payload)
	if err != nil {
		if resp != nil && p.noteQuota(resp.Body, true) {
			return nil, "", fmt.Errorf("opensubtitles: %w", ErrQuotaExhausted)
		}
		return nil, "", err
	}
	var body osDownloadResponse
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		return nil, "", fmt.Errorf("opensubtitles: decoding download response: %w", err)
	}
	p.noteQuota(resp.Body, false)
	if body.Link == "" {
		return nil, "", errors.New("opensubtitles: download response has no link")
	}
	file, err := getPage(ctx, p.client, p.ID(), body.Link, nil, httpx.WithMaxBody(MaxArchiveSize))
	if err != nil {
		return nil, "", err
	}
	name := sanitize.Text(path.Base(body.FileName))
	if name == "" || name == "." {
		name = attachmentName(file.Header, file.URL)
	}
	return file.Body, name, nil
}

// noteQuota reads remaining and reset_time_utc from a download response
// and, when the quota is used up, pauses downloads until the reset time. It
// reports whether the quota is exhausted. failed marks an error response,
// whose body names an exhausted quota only through its message.
func (p *OpenSubtitles) noteQuota(body []byte, failed bool) bool {
	var q struct {
		Remaining    *int   `json:"remaining"`
		ResetTimeUTC string `json:"reset_time_utc"`
		Message      string `json:"message"`
	}
	if json.Unmarshal(body, &q) != nil {
		return false
	}
	exhausted := q.Remaining != nil && *q.Remaining <= 0
	if failed && !exhausted {
		msg := strings.ToLower(q.Message)
		exhausted = strings.Contains(msg, "quota") || strings.Contains(msg, "allowed")
	}
	if !exhausted {
		return false
	}
	now := p.opts.Now()
	until := now.Add(quotaFallback)
	if t, err := time.Parse(time.RFC3339, q.ResetTimeUTC); err == nil && t.After(now) {
		until = t
	}
	p.mu.Lock()
	p.quotaUntil = until
	p.mu.Unlock()
	p.opts.Logger.Info("opensubtitles: download quota used up", "reset", until.Format(time.RFC3339))
	return true
}

// ensureLogin obtains a user token when a username and password are set.
// A failed login is logged and the provider continues with the API key
// alone.
func (p *OpenSubtitles) ensureLogin(ctx context.Context) {
	p.mu.Lock()
	if p.token != "" || p.loginRejected || !p.creds.Username.IsSet() || !p.creds.Password.IsSet() ||
		p.opts.Now().Before(p.loginRetryAt) {
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()

	payload, _ := json.Marshal(map[string]string{
		"username": p.creds.Username.Reveal(),
		"password": p.creds.Password.Reveal(),
	})
	resp, err := p.do(ctx, http.MethodPost, "/login", payload)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		if isStatus(err, http.StatusUnauthorized, http.StatusForbidden) {
			p.loginRejected = true
			p.opts.Logger.Warn("opensubtitles: login rejected; check the username and password; continuing without login")
			return
		}
		p.loginRetryAt = p.opts.Now().Add(loginRetryDelay)
		p.opts.Logger.Warn("opensubtitles: login failed; continuing without login", "err", err)
		return
	}
	var body struct {
		Token   string `json:"token"`
		BaseURL string `json:"base_url"`
	}
	if json.Unmarshal(resp.Body, &body) != nil || body.Token == "" {
		p.loginRetryAt = p.opts.Now().Add(loginRetryDelay)
		p.opts.Logger.Warn("opensubtitles: login response has no token; continuing without login")
		return
	}
	p.token = body.Token
	if host := strings.ToLower(body.BaseURL); openSubtitlesHosts[host] && p.baseURL == OpenSubtitlesBaseURL {
		p.baseURL = "https://" + host + "/api/v1"
	}
	p.opts.Logger.Info("opensubtitles: logged in")
}

// do sends one API request. A 429 response starts a back-off; a 401 with a
// token drops the token so the next call logs in again.
func (p *OpenSubtitles) do(ctx context.Context, method, endpoint string, body []byte) (*httpx.Response, error) {
	p.mu.Lock()
	base, token := p.baseURL, p.token
	p.mu.Unlock()
	req, err := http.NewRequestWithContext(ctx, method, base+endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("opensubtitles: building request: %w", err)
	}
	if body == nil {
		req.Body, req.GetBody, req.ContentLength = http.NoBody, nil, 0
	} else {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", p.userAgent)
	req.Header.Set("Api-Key", p.creds.APIKey.Reveal())
	if token != "" && endpoint != "/login" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		switch {
		case isStatus(err, http.StatusTooManyRequests):
			until := p.startBackoff(resp)
			return resp, fmt.Errorf("opensubtitles: %w until %s", ErrRateLimited, until.Format(time.RFC3339))
		case isStatus(err, http.StatusUnauthorized) && token != "":
			p.mu.Lock()
			if p.token == token {
				p.token = ""
			}
			p.mu.Unlock()
		}
		return resp, p.scrub(fmt.Errorf("opensubtitles: %w", err))
	}
	p.mu.Lock()
	p.backoffStep = 0
	p.mu.Unlock()
	return resp, nil
}

// startBackoff pauses requests as the 429 response's Retry-After header
// asks, or for a doubling interval when it gives no usable value.
func (p *OpenSubtitles) startBackoff(resp *httpx.Response) time.Time {
	now := p.opts.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	var wait time.Duration
	if resp != nil {
		wait = retryAfter(resp.Header.Get("Retry-After"), now)
	}
	if wait <= 0 {
		if p.backoffStep == 0 {
			p.backoffStep = minBackoff
		} else {
			p.backoffStep = min(p.backoffStep*2, maxBackoff)
		}
		wait = p.backoffStep
	}
	wait = min(wait, maxBackoff)
	p.backoffUntil = now.Add(wait)
	p.opts.Logger.Info("opensubtitles: rate limited", "until", p.backoffUntil.Format(time.RFC3339))
	return p.backoffUntil
}

// retryAfter parses a Retry-After value: delay seconds or an HTTP date.
func retryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		return t.Sub(now)
	}
	return 0
}

// scrub removes any credential from err's text. Errors from this provider
// are not built from credentials, so this is a last line of defence; a
// scrubbed error keeps its type chain only when nothing had to be removed.
func (p *OpenSubtitles) scrub(err error) error {
	msg := err.Error()
	clean := msg
	p.mu.Lock()
	token := p.token
	p.mu.Unlock()
	for _, s := range []string{p.creds.APIKey.Reveal(), p.creds.Username.Reveal(), p.creds.Password.Reveal(), token} {
		if len(s) >= 3 {
			clean = strings.ReplaceAll(clean, s, "[redacted]")
		}
	}
	if clean == msg {
		return err
	}
	return errors.New(clean)
}

type osSearchResponse struct {
	Data []struct {
		Attributes struct {
			Language          string  `json:"language"`
			DownloadCount     int     `json:"download_count"`
			HearingImpaired   bool    `json:"hearing_impaired"`
			Ratings           float64 `json:"ratings"`
			AITranslated      bool    `json:"ai_translated"`
			MachineTranslated bool    `json:"machine_translated"`
			MovieHashMatch    bool    `json:"moviehash_match"`
			Release           string  `json:"release"`
			FeatureDetails    struct {
				Year          int `json:"year"`
				SeasonNumber  int `json:"season_number"`
				EpisodeNumber int `json:"episode_number"`
			} `json:"feature_details"`
			Files []struct {
				FileID   int64  `json:"file_id"`
				FileName string `json:"file_name"`
			} `json:"files"`
		} `json:"attributes"`
	} `json:"data"`
}

type osDownloadResponse struct {
	Link     string `json:"link"`
	FileName string `json:"file_name"`
}
