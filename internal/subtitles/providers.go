package subtitles

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/sanitize"
)

// MaxArchiveSize caps a downloaded subtitle or subtitle archive.
const MaxArchiveSize = 10 << 20

// Errors a provider's Download may return.
var (
	// ErrQuotaExhausted means the provider's download quota is used up
	// until its reset time.
	ErrQuotaExhausted = errors.New("download quota exhausted")
	// ErrRateLimited means the provider asked for a pause (HTTP 429).
	ErrRateLimited = errors.New("rate limited")
)

// ProviderOptions are shared by the provider constructors. Zero fields take
// defaults.
type ProviderOptions struct {
	// BaseURL replaces the provider's public address; tests point it at a
	// local server.
	BaseURL string
	Logger  *slog.Logger
	// Now is the clock used for quota and back-off decisions.
	Now func() time.Time
}

func (o ProviderOptions) withDefaults(baseURL string) ProviderOptions {
	if o.BaseURL == "" {
		o.BaseURL = baseURL
	}
	o.BaseURL = strings.TrimRight(o.BaseURL, "/")
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return o
}

// NewProviders builds the providers listed in cfg.Providers, in that order,
// at their public addresses. Unknown ids are skipped.
func NewProviders(cfg config.Subtitles, client *httpx.Client, logger *slog.Logger) []Provider {
	opts := ProviderOptions{Logger: logger}
	var out []Provider
	for _, id := range cfg.Providers {
		switch id {
		case config.ProviderOpenSubtitles:
			out = append(out, NewOpenSubtitles(client, cfg.OpenSubtitles, opts))
		case config.ProviderOpenSubtitlesLegacy:
			out = append(out, NewOpenSubtitlesLegacy(client, opts))
		case config.ProviderGestdown:
			out = append(out, NewGestdown(client, opts))
		case config.ProviderYIFY:
			out = append(out, NewYIFY(client, opts))
		case config.ProviderSubf2m:
			out = append(out, NewSubf2m(client, opts))
		}
	}
	return out
}

// ProviderState is a configured subtitle provider and whether it is asked.
type ProviderState struct {
	ID   string
	Name string
	// Available is false when the provider is always skipped with this
	// configuration.
	Available bool
	// Availability says so in a few words.
	Availability string
}

var providerNames = map[string]string{
	config.ProviderOpenSubtitles:       "OpenSubtitles.com",
	config.ProviderOpenSubtitlesLegacy: "OpenSubtitles.org",
	config.ProviderGestdown:            "Gestdown",
	config.ProviderYIFY:                "YIFY Subtitles",
	config.ProviderSubf2m:              "Subf2m",
}

// ProviderStates lists the providers of cfg.Providers in search order with
// whether each one can be asked. Only OpenSubtitles.com needs anything: an
// API key, and a username and password for the account's daily limit.
func ProviderStates(cfg config.Subtitles) []ProviderState {
	out := make([]ProviderState, 0, len(cfg.Providers))
	for _, id := range cfg.Providers {
		st := ProviderState{ID: id, Name: providerNames[id], Available: true, Availability: "available"}
		if st.Name == "" {
			st.Name = id
		}
		if id == config.ProviderOpenSubtitles {
			creds := cfg.OpenSubtitles
			switch {
			case !creds.APIKey.IsSet():
				st.Available, st.Availability = false, "skipped: no API key"
			case !creds.Username.IsSet() || !creds.Password.IsSet():
				st.Availability = "available without logging in, so with the smaller daily download limit"
			default:
				st.Availability = "available, logging in for the account's daily download limit"
			}
		}
		out = append(out, st)
	}
	return out
}

// imdbNumber returns the numeric part of an IMDb id without leading zeros
// ("tt0903747" -> "903747"), or "" when id is not an IMDb id.
func imdbNumber(id string) string {
	id = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(id)), "tt")
	if id == "" {
		return ""
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return ""
		}
	}
	id = strings.TrimLeft(id, "0")
	if id == "" {
		return ""
	}
	return id
}

// resolveRef resolves a link scraped from a page of base and accepts it
// only when it stays on base's host, so a hostile page cannot point
// downloads elsewhere.
func resolveRef(base, ref string) (string, error) {
	b, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	u, err := b.Parse(strings.TrimSpace(ref))
	if err != nil {
		return "", fmt.Errorf("invalid link: %w", err)
	}
	if u.Host != b.Host || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("link leaves %s", b.Host)
	}
	return u.String(), nil
}

// attachmentName returns the file name of a Content-Disposition header, or
// the last path element of u.
func attachmentName(h http.Header, u *url.URL) string {
	if _, params, err := mime.ParseMediaType(h.Get("Content-Disposition")); err == nil && params["filename"] != "" {
		return sanitize.Text(path.Base(strings.ReplaceAll(params["filename"], `\`, "/")))
	}
	if u != nil {
		return sanitize.Text(path.Base(u.Path))
	}
	return ""
}

// isStatus reports whether err is an HTTP status error with one of codes.
func isStatus(err error, codes ...int) bool {
	var se *httpx.StatusError
	if !errors.As(err, &se) {
		return false
	}
	for _, c := range codes {
		if se.StatusCode == c {
			return true
		}
	}
	return false
}

// getPage fetches a page on behalf of a provider, wrapping errors with the
// provider id.
func getPage(ctx context.Context, client *httpx.Client, id, rawURL string, header http.Header, opts ...httpx.CallOption) (*httpx.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", id, err)
	}
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	resp, err := client.Do(req, opts...)
	if err != nil {
		return resp, fmt.Errorf("%s: %w", id, err)
	}
	return resp, nil
}
