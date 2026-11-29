// Package apiclient is a client of torremancer's local HTTP API. Its
// methods have the same signatures as those of api.Server, so callers can
// use either one.
package apiclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/pswies/torremancer/internal/api"
	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/report"
	"github.com/pswies/torremancer/internal/sanitize"
)

// Time limits of one request. A search or a grab asks many sites, and
// adding by id may fetch a details page or a torrent file; the server gives
// each of those up to 27 seconds.
const (
	LongTimeout  = 30 * time.Second
	ShortTimeout = 10 * time.Second
)

// maxAnswerBytes caps the answer read from the server.
const maxAnswerBytes = 16 << 20

// Options configures a Client.
type Options struct {
	// BaseURL is the API's address, such as "http://127.0.0.1:42070".
	BaseURL  string
	Password config.Secret
	// HTTP is the client used for requests; one without redirects when nil.
	HTTP *http.Client
}

// Client calls the API of a running torremancer.
type Client struct {
	base     string
	password config.Secret
	http     *http.Client
}

// NotRunningError means nothing answered at the API's address.
type NotRunningError struct {
	URL string
	Err error
}

func (e *NotRunningError) Error() string {
	return fmt.Sprintf("Torremancer is not running at %s, or its API is off. "+
		"Start it with \"torremancer serve\", or set enabled = true in the [api] section of its config file and start torremancer.", e.URL)
}

func (e *NotRunningError) Unwrap() error { return e.Err }

// ParseBaseURL checks an API address given by a user: an http or https URL
// with a host and nothing after it but an optional "/".
func ParseBaseURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("want the API's address such as http://127.0.0.1:42070, got %q", raw)
	}
	return u.Scheme + "://" + u.Host, nil
}

// BaseURLForListen returns the address a client on this machine uses to
// reach an API that listens on listen: the address itself, or the loopback
// address when it listens on every address.
func BaseURLForListen(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("api.listen: want host:port, got %q", listen)
	}
	switch host {
	case "0.0.0.0", "":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return "http://" + net.JoinHostPort(host, port), nil
}

// New returns a client of the API at opts.BaseURL.
func New(opts Options) (*Client, error) {
	base, err := ParseBaseURL(opts.BaseURL)
	if err != nil {
		return nil, err
	}
	hc := opts.HTTP
	if hc == nil {
		hc = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return &Client{base: base, password: opts.Password, http: hc}, nil
}

// BaseURL returns the API's address.
func (c *Client) BaseURL() string { return c.base }

// do sends one request and decodes a success answer into out. An answer of
// the API that is not a success becomes an *api.Error.
func (c *Client) do(ctx context.Context, timeout time.Duration, method, path string, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var rd io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if c.password.IsSet() {
		req.Header.Set("Authorization", "Bearer "+c.password.Reveal())
	}
	resp, err := c.http.Do(req)
	if err != nil {
		var opErr *net.OpError
		if errors.As(err, &opErr) && opErr.Op == "dial" {
			return &NotRunningError{URL: c.base, Err: err}
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("torremancer at %s did not answer within %s", c.base, timeout)
		}
		return fmt.Errorf("the request to torremancer at %s failed: %w", c.base, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswerBytes))
	if err != nil {
		return fmt.Errorf("reading the answer of torremancer at %s: %w", c.base, err)
	}
	if resp.StatusCode >= 300 {
		return c.decodeError(resp.StatusCode, data)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("the answer at %s is not one of torremancer's API: %w", c.base, err)
	}
	return nil
}

func (c *Client) decodeError(status int, data []byte) error {
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			ID      string `json:"id"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &body); err != nil || body.Error.Code == "" {
		return &api.Error{
			Status: status, Code: "unexpected_answer",
			Message: fmt.Sprintf("%s answered with HTTP status %d, which does not look like torremancer's API", c.base, status),
		}
	}
	return &api.Error{
		Status: status, Code: body.Error.Code,
		Message: sanitize.Text(body.Error.Message), ID: sanitize.Text(body.Error.ID),
	}
}

func downloadPath(id string) string { return "/api/v1/downloads/" + url.PathEscape(id) }

// Status implements the method of api.Server.
func (c *Client) Status(ctx context.Context) (api.Status, error) {
	var out api.Status
	err := c.do(ctx, ShortTimeout, http.MethodGet, "/api/v1/status", nil, &out)
	return out, err
}

// Config implements the method of api.Server.
func (c *Client) Config(ctx context.Context) (report.Report, error) {
	var out report.Report
	err := c.do(ctx, ShortTimeout, http.MethodGet, "/api/v1/config", nil, &out)
	return out, err
}

// Indexers implements the method of api.Server.
func (c *Client) Indexers(ctx context.Context) (api.IndexerList, error) {
	var out api.IndexerList
	err := c.do(ctx, ShortTimeout, http.MethodGet, "/api/v1/indexers", nil, &out)
	return out, err
}

// Search implements the method of api.Server.
func (c *Client) Search(ctx context.Context, req api.SearchRequest) (api.SearchResult, error) {
	var out api.SearchResult
	err := c.do(ctx, LongTimeout, http.MethodPost, "/api/v1/search", req, &out)
	return out, err
}

// Grab implements the method of api.Server.
func (c *Client) Grab(ctx context.Context, req api.GrabRequest) (api.GrabResult, error) {
	var out api.GrabResult
	err := c.do(ctx, LongTimeout, http.MethodPost, "/api/v1/grab", req, &out)
	return out, err
}

// ListDownloads implements the method of api.Server.
func (c *Client) ListDownloads(ctx context.Context) ([]api.Download, error) {
	var out struct {
		Downloads []api.Download `json:"downloads"`
	}
	err := c.do(ctx, ShortTimeout, http.MethodGet, "/api/v1/downloads", nil, &out)
	return out.Downloads, err
}

type downloadAnswer struct {
	Download api.Download `json:"download"`
}

// AddDownload implements the method of api.Server.
func (c *Client) AddDownload(ctx context.Context, req api.AddRequest) (api.Download, error) {
	var out downloadAnswer
	err := c.do(ctx, LongTimeout, http.MethodPost, "/api/v1/downloads", req, &out)
	return out.Download, err
}

// GetDownload implements the method of api.Server.
func (c *Client) GetDownload(ctx context.Context, id string) (api.Download, error) {
	var out downloadAnswer
	err := c.do(ctx, ShortTimeout, http.MethodGet, downloadPath(id), nil, &out)
	return out.Download, err
}

// PauseDownload implements the method of api.Server.
func (c *Client) PauseDownload(ctx context.Context, id string) (api.Download, error) {
	var out downloadAnswer
	err := c.do(ctx, ShortTimeout, http.MethodPost, downloadPath(id)+"/pause", nil, &out)
	return out.Download, err
}

// ResumeDownload implements the method of api.Server.
func (c *Client) ResumeDownload(ctx context.Context, id string) (api.Download, error) {
	var out downloadAnswer
	err := c.do(ctx, ShortTimeout, http.MethodPost, downloadPath(id)+"/resume", nil, &out)
	return out.Download, err
}

// RemoveDownload implements the method of api.Server.
func (c *Client) RemoveDownload(ctx context.Context, id string, deleteFiles bool) (api.Removed, error) {
	var out api.Removed
	body := map[string]bool{"delete_files": deleteFiles}
	err := c.do(ctx, ShortTimeout, http.MethodDelete, downloadPath(id), body, &out)
	return out, err
}

// FetchSubtitles implements the method of api.Server.
func (c *Client) FetchSubtitles(ctx context.Context, id string, langs []string) (api.SubtitlesStarted, error) {
	var out api.SubtitlesStarted
	var body any
	if len(langs) > 0 {
		body = map[string][]string{"languages": langs}
	}
	err := c.do(ctx, ShortTimeout, http.MethodPost, downloadPath(id)+"/subtitles", body, &out)
	return out, err
}

// MoveDownload implements the method of api.Server.
func (c *Client) MoveDownload(ctx context.Context, id string, req api.MoveRequest) (api.Moved, error) {
	var out api.Moved
	err := c.do(ctx, ShortTimeout, http.MethodPost, downloadPath(id)+"/move", req, &out)
	return out, err
}
