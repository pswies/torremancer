// Package httpx is the HTTP client shared by indexer, IMDb and subtitle
// requests. It enforces a per-attempt timeout, a response body cap, a
// per-host concurrency limit, one retry on transient failures, and a
// redirect policy limited to http and https. A client can also refuse
// connections to chosen IP addresses (Options.AddressCheck).
package httpx

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/pswies/torremancer/internal/version"
)

// Defaults applied by New when the corresponding Options field is zero.
const (
	DefaultTimeout      = 10 * time.Second
	DefaultMaxBody      = 5 << 20
	DefaultPerHostLimit = 2
	DefaultRetryDelay   = 500 * time.Millisecond
	// TorrentMaxBody is the body cap for .torrent file downloads.
	TorrentMaxBody = 10 << 20
	// MaxRedirects is the number of redirects followed before giving up.
	MaxRedirects = 5
)

// Errors returned wrapped by Client.Do.
var (
	// ErrBodyTooLarge means the response body exceeded the cap.
	ErrBodyTooLarge = errors.New("response body exceeds size limit")
	// ErrRedirect means a redirect broke the policy: too many hops or a
	// scheme other than http or https.
	ErrRedirect = errors.New("redirect refused")
)

// StatusError reports a response whose status code is not 2xx.
type StatusError struct {
	Method     string
	StatusCode int
	// URL is the request URL without query string, user info or fragment.
	URL string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s %s: unexpected status %d %s", e.Method, e.URL, e.StatusCode, http.StatusText(e.StatusCode))
}

// Options configures a Client. Zero fields take the package defaults.
type Options struct {
	// Timeout bounds one attempt, including reading the body.
	Timeout time.Duration
	// MaxBody is the default body cap in bytes for calls without WithMaxBody.
	MaxBody int64
	// PerHostLimit is the number of concurrent requests allowed per host.
	PerHostLimit int
	// UserAgent defaults to "torremancer/<version>".
	UserAgent string
	// Transport is the base round tripper; tests use it to reach httptest
	// servers. It defaults to a clone of http.DefaultTransport with TLS 1.2
	// as the minimum version and certificate verification on.
	Transport http.RoundTripper
	// RetryDelay is the pause before the single retry.
	RetryDelay time.Duration
	// AddressCheck, when set, vets the IP address of every connection the
	// client opens, including those of redirects; a refusal fails the
	// request with a *BlockedAddressError. It requires Transport to be nil
	// or an *http.Transport, and turns off proxies.
	AddressCheck AddressCheck
}

// Client performs HTTP requests with the package's limits. It is safe for
// concurrent use.
type Client struct {
	hc         *http.Client
	timeout    time.Duration
	maxBody    int64
	perHost    int
	userAgent  string
	retryDelay time.Duration

	mu    sync.Mutex
	hosts map[string]chan struct{}
}

// Response is a completed response with its body fully read.
type Response struct {
	StatusCode int
	Header     http.Header
	// URL is the final URL after redirects.
	URL  *url.URL
	Body []byte
}

// CallOption adjusts a single request.
type CallOption func(*callOptions)

type callOptions struct {
	maxBody int64
}

// WithMaxBody sets the body cap in bytes for one request.
func WithMaxBody(n int64) CallOption {
	return func(o *callOptions) { o.maxBody = n }
}

// New returns a Client configured by opts.
func New(opts Options) *Client {
	c := &Client{
		timeout:    opts.Timeout,
		maxBody:    opts.MaxBody,
		perHost:    opts.PerHostLimit,
		userAgent:  opts.UserAgent,
		retryDelay: opts.RetryDelay,
		hosts:      make(map[string]chan struct{}),
	}
	if c.timeout <= 0 {
		c.timeout = DefaultTimeout
	}
	if c.maxBody <= 0 {
		c.maxBody = DefaultMaxBody
	}
	if c.perHost <= 0 {
		c.perHost = DefaultPerHostLimit
	}
	if c.userAgent == "" {
		c.userAgent = "torremancer/" + version.Version
	}
	if c.retryDelay <= 0 {
		c.retryDelay = DefaultRetryDelay
	}
	transport := opts.Transport
	if transport == nil {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		transport = t
	}
	if opts.AddressCheck != nil {
		transport = guardTransport(transport, opts.AddressCheck)
	}
	c.hc = &http.Client{Transport: transport, CheckRedirect: checkRedirect}
	return c
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > MaxRedirects {
		return fmt.Errorf("%w: more than %d redirects", ErrRedirect, MaxRedirects)
	}
	if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return fmt.Errorf("%w: unsupported scheme %q", ErrRedirect, req.URL.Scheme)
	}
	return nil
}

// Get fetches rawURL. See Do for the error contract.
func (c *Client) Get(ctx context.Context, rawURL string, opts ...CallOption) (*Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return nil, err
	}
	return c.Do(req, opts...)
}

// Do sends req and reads the whole body, capped. Only http and https URLs
// are accepted. The request is retried once after a network error or a 5xx
// response when it has no body or can replay it (GetBody set).
//
// A non-2xx final status returns both the Response and a *StatusError, so
// callers can inspect error bodies and headers such as Retry-After. A body
// over the cap returns an error wrapping ErrBodyTooLarge and no Response.
func (c *Client) Do(req *http.Request, opts ...CallOption) (*Response, error) {
	o := callOptions{maxBody: c.maxBody}
	for _, opt := range opts {
		opt(&o)
	}
	if o.maxBody <= 0 {
		o.maxBody = c.maxBody
	}
	if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return nil, fmt.Errorf("unsupported URL scheme %q", req.URL.Scheme)
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", c.userAgent)
	}

	release, err := c.acquire(req.Context(), req.URL.Host)
	if err != nil {
		return nil, err
	}
	defer release()

	resp, err := c.attempt(req, o.maxBody)
	if !retryable(resp, err) || !replayable(req) {
		return finish(req, resp, err)
	}
	select {
	case <-req.Context().Done():
		return finish(req, resp, err)
	case <-time.After(c.retryDelay):
	}
	retry := req.Clone(req.Context())
	if req.GetBody != nil {
		body, gerr := req.GetBody()
		if gerr != nil {
			return finish(req, resp, err)
		}
		retry.Body = body
	}
	resp, err = c.attempt(retry, o.maxBody)
	return finish(req, resp, err)
}

func finish(req *http.Request, resp *Response, err error) (*Response, error) {
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp, &StatusError{Method: req.Method, StatusCode: resp.StatusCode, URL: redact(req.URL)}
	}
	return resp, nil
}

// redact drops the query string, user info and fragment, which may carry API
// keys or search terms.
func redact(u *url.URL) string {
	cp := *u
	cp.RawQuery = ""
	cp.User = nil
	cp.Fragment = ""
	return cp.String()
}

// RedactURL is raw without query string, user info and fragment, as error
// messages of the Client show it. An address that does not parse gives
// "[unparsable URL]".
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "[unparsable URL]"
	}
	return redact(u)
}

func (c *Client) attempt(req *http.Request, maxBody int64) (*Response, error) {
	ctx, cancel := context.WithTimeout(req.Context(), c.timeout)
	defer cancel()
	hc := *c.hc
	redirected := false
	hc.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		redirected = true
		return checkRedirect(next, via)
	}
	resp, err := hc.Do(req.WithContext(ctx))
	if err != nil {
		var blocked *BlockedAddressError
		if redirected && errors.As(err, &blocked) {
			blocked.Redirect = true
		}
		var uerr *url.Error
		if errors.As(err, &uerr) {
			if u, perr := url.Parse(uerr.URL); perr == nil {
				uerr.URL = redact(u)
			}
		}
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.ContentLength > maxBody {
		return nil, fmt.Errorf("%s: %w (%d > %d bytes)", redact(req.URL), ErrBodyTooLarge, resp.ContentLength, maxBody)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("%s: reading body: %w", redact(req.URL), err)
	}
	if int64(len(body)) > maxBody {
		return nil, fmt.Errorf("%s: %w (over %d bytes)", redact(req.URL), ErrBodyTooLarge, maxBody)
	}
	return &Response{StatusCode: resp.StatusCode, Header: resp.Header, URL: resp.Request.URL, Body: body}, nil
}

// retryable reports transient failures: network errors, including a timed
// out attempt, and 5xx responses. Policy and certificate failures would only
// repeat.
func retryable(resp *Response, err error) bool {
	if err != nil {
		var certErr *tls.CertificateVerificationError
		var blocked *BlockedAddressError
		return !errors.Is(err, ErrBodyTooLarge) && !errors.Is(err, ErrRedirect) && !errors.As(err, &certErr) && !errors.As(err, &blocked)
	}
	return resp.StatusCode >= 500
}

func replayable(req *http.Request) bool {
	return req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
}

// acquire takes one of the host's concurrency slots and returns its release.
func (c *Client) acquire(ctx context.Context, host string) (func(), error) {
	c.mu.Lock()
	sem, ok := c.hosts[host]
	if !ok {
		sem = make(chan struct{}, c.perHost)
		c.hosts[host] = sem
	}
	c.mu.Unlock()
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
