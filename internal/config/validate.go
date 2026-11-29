package config

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var languagePattern = regexp.MustCompile(`^[a-z]{2}(-[a-z]{2})?$`)

// Validate checks every value and reports all problems at once, each
// prefixed with its key.
func (c *Config) Validate() error {
	var errs []error
	add := func(key, format string, args ...any) {
		errs = append(errs, fmt.Errorf("%s: %s", key, fmt.Sprintf(format, args...)))
	}

	switch {
	case c.DownloadDir == "":
		add("download_dir", "must not be empty")
	case !filepath.IsAbs(c.DownloadDir):
		add("download_dir", "must be an absolute path or start with ~/, got %q", c.DownloadDir)
	}

	if t := c.Search.Timeout.Std(); t <= 0 || t > 5*time.Minute {
		add("search.timeout", "must be between 1s and 5m, got %s", t)
	}
	for _, id := range c.Search.DisabledIndexers {
		if strings.TrimSpace(id) == "" {
			add("search.disabled_indexers", "contains an empty id")
		}
	}
	if !slices.Contains(KnownSearchKinds, c.Search.Kind) {
		add("search.kind", "unknown kind %q, want one of %s", c.Search.Kind, joinKinds(KnownSearchKinds))
	}
	switch c.Search.GeneralSites {
	case "", GeneralSitesOn, GeneralSitesOff:
	default:
		add("search.general_sites", "unknown value %q, want %q, %q or empty (not decided yet, which counts as off)",
			c.Search.GeneralSites, GeneralSitesOn, GeneralSitesOff)
	}

	q := c.Quality
	if len(q.Resolutions) == 0 {
		add("quality.resolutions", "must list at least one resolution")
	}
	checkSet(add, "quality.resolutions", q.Resolutions, KnownResolutions)
	checkSet(add, "quality.music.formats", q.Music.Formats, KnownMusicFormats)
	if q.PreferCodec != "" && !slices.Contains(KnownCodecs, q.PreferCodec) {
		add("quality.prefer_codec", "unknown codec %q, want one of %s or empty", q.PreferCodec, strings.Join(KnownCodecs, ", "))
	}
	if q.MaxSizeGB < 0 {
		add("quality.max_size_gb", "must not be negative, got %g", q.MaxSizeGB)
	}
	c.validateWeights(add)

	t := c.Torrent
	if t.MaxActive < 1 || t.MaxActive > 50 {
		add("torrent.max_active", "must be between 1 and 50, got %d", t.MaxActive)
	}
	if t.SeedRatio < 0 {
		add("torrent.seed_ratio", "must not be negative, got %g", t.SeedRatio)
	}
	if t.SeedTime < 0 {
		add("torrent.seed_time", "must not be negative, got %s", t.SeedTime)
	}
	if t.ListenPort < 0 || t.ListenPort > 65535 {
		add("torrent.listen_port", "must be between 0 and 65535, got %d", t.ListenPort)
	}
	if t.DownloadLimitKbps < 0 {
		add("torrent.download_limit_kbps", "must not be negative, got %d", t.DownloadLimitKbps)
	}
	if t.UploadLimitKbps < 0 {
		add("torrent.upload_limit_kbps", "must not be negative, got %d", t.UploadLimitKbps)
	}
	if strings.TrimSpace(t.BindInterface) != t.BindInterface {
		add("torrent.bind_interface", "must not have surrounding spaces, got %q", t.BindInterface)
	}

	s := c.Subtitles
	if len(s.Languages) > 0 {
		for _, err := range languageProblems(s.Languages) {
			add("subtitles.languages", "%s", err)
		}
	}
	switch s.HearingImpaired {
	case HearingImpairedAvoid, HearingImpairedAllow, HearingImpairedPrefer:
	default:
		add("subtitles.hearing_impaired", "must be avoid, allow or prefer, got %q", s.HearingImpaired)
	}
	checkSet(add, "subtitles.providers", s.Providers, KnownProviders)

	if err := ValidateListen(c.API.Listen); err != nil {
		add("api.listen", "%s", err)
	}
	for _, h := range c.API.AllowedHosts {
		if err := ValidateHostName(h); err != nil {
			add("api.allowed_hosts", "%s", err)
		}
	}
	checkDuplicates(add, "api.allowed_hosts", c.API.AllowedHosts)

	return errors.Join(errs...)
}

// ValidateListen checks an API listen address: host:port, the host a
// literal IP address or "localhost", the port between 1 and 65535.
func ValidateListen(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("want host:port such as %q, got %q", DefaultAPIListen, addr)
	}
	if host != "localhost" {
		if _, err := netip.ParseAddr(host); err != nil || strings.Contains(host, "%") {
			return fmt.Errorf("the host must be an IP address or localhost, got %q", host)
		}
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("the port must be between 1 and 65535, got %q", port)
	}
	return nil
}

var hostLabelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ValidateHostName checks an entry of api.allowed_hosts: a bare host name
// such as "host.docker.internal", in lowercase, without scheme, port, path
// or wildcard.
func ValidateHostName(name string) error {
	bad := func() error {
		return fmt.Errorf("want a bare host name such as \"host.docker.internal\", without scheme, port, path or wildcard; got %q", name)
	}
	if name == "" || len(name) > 253 {
		return bad()
	}
	for label := range strings.SplitSeq(name, ".") {
		if !hostLabelPattern.MatchString(label) {
			return bad()
		}
	}
	return nil
}

// IsLoopbackListen reports whether a valid listen address accepts
// connections from this machine only.
func IsLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

func (c *Config) validateWeights(add func(key, format string, args ...any)) {
	w := c.Quality.Weights
	nonNegative := []struct {
		key string
		v   float64
	}{
		{"quality.weights.resolution", w.Resolution},
		{"quality.weights.codec", w.Codec},
		{"quality.weights.seeders", w.Seeders},
		{"quality.weights.size", w.Size},
		{"quality.weights.trusted", w.Trusted},
		{"quality.weights.penalties.no_seeders", w.Penalties.NoSeeders},
		{"quality.weights.penalties.three_d", w.Penalties.ThreeD},
		{"quality.weights.penalties.dubbed", w.Penalties.Dubbed},
		{"quality.weights.penalties.suspicious", w.Penalties.Suspicious},
	}
	for _, f := range nonNegative {
		if f.v < 0 {
			add(f.key, "must not be negative, got %g", f.v)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(w.Sources)) {
		if !slices.Contains(KnownSources, k) {
			add("quality.weights.sources."+k, "unknown source, want one of %s", strings.Join(KnownSources, ", "))
		}
	}
	for _, k := range slices.Sorted(maps.Keys(w.SizeWindows)) {
		key := "quality.weights.size_windows." + k
		if !slices.Contains(KnownResolutions, k) {
			add(key, "unknown resolution, want one of %s", strings.Join(KnownResolutions, ", "))
			continue
		}
		win := w.SizeWindows[k]
		if win.MinGB < 0 || win.MaxGB <= 0 || win.MinGB > win.MaxGB {
			add(key, "want 0 <= min_gb <= max_gb and max_gb > 0, got min_gb %g, max_gb %g", win.MinGB, win.MaxGB)
		}
	}
}

func joinKinds(kinds []SearchKind) string {
	names := make([]string, len(kinds))
	for i, k := range kinds {
		names[i] = string(k)
	}
	return strings.Join(names, ", ")
}

func checkSet(add func(key, format string, args ...any), key string, values, known []string) {
	for _, v := range values {
		if !slices.Contains(known, v) {
			add(key, "unknown value %q, want one of %s", v, strings.Join(known, ", "))
		}
	}
	checkDuplicates(add, key, values)
}

func checkDuplicates(add func(key, format string, args ...any), key string, values []string) {
	seen := make(map[string]bool, len(values))
	for _, v := range values {
		if seen[v] {
			add(key, "%q is listed twice", v)
		}
		seen[v] = true
	}
}

// ValidateLanguages checks a list of subtitle languages a user chose: at
// least one entry, each a lowercase ISO 639-1 code optionally
// followed by a region ("pt-br"), none listed twice.
func ValidateLanguages(langs []string) error {
	var errs []error
	for _, msg := range languageProblems(langs) {
		errs = append(errs, errors.New(msg))
	}
	return errors.Join(errs...)
}

func languageProblems(langs []string) []string {
	var out []string
	if len(langs) == 0 {
		out = append(out, "must list at least one language")
	}
	for _, lang := range langs {
		if !languagePattern.MatchString(lang) {
			out = append(out, fmt.Sprintf("invalid language %q, want a two-letter ISO 639-1 code such as \"en\" or \"pt-br\"", lang))
		}
	}
	checkDuplicates(func(_, format string, args ...any) {
		out = append(out, fmt.Sprintf(format, args...))
	}, "", langs)
	return out
}
