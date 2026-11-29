package indexer

import (
	"encoding/base32"
	"encoding/hex"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// NormaliseInfoHash returns a v1 info-hash as 40 lowercase hex digits. It
// accepts 40 hex digits or 32 base32 characters in either case, and returns
// "" for anything else.
func NormaliseInfoHash(s string) string {
	s = strings.TrimSpace(s)
	switch len(s) {
	case 40:
		b, err := hex.DecodeString(s)
		if err != nil {
			return ""
		}
		return hex.EncodeToString(b)
	case 32:
		b, err := base32.StdEncoding.DecodeString(strings.ToUpper(s))
		if err != nil || len(b) != 20 {
			return ""
		}
		return hex.EncodeToString(b)
	}
	return ""
}

// InfoHashFromMagnet returns the normalised v1 info-hash of a magnet link,
// or "" when it has none.
func InfoHashFromMagnet(magnet string) string {
	u, err := url.Parse(magnet)
	if err != nil || !strings.EqualFold(u.Scheme, "magnet") {
		return ""
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return ""
	}
	for _, xt := range q["xt"] {
		if len(xt) > 9 && strings.EqualFold(xt[:9], "urn:btih:") {
			if h := NormaliseInfoHash(xt[9:]); h != "" {
				return h
			}
		}
	}
	return ""
}

// MagnetFromInfoHash builds a magnet link carrying the hash and display
// name and no trackers.
func MagnetFromInfoHash(hash, name string) string {
	m := "magnet:?xt=urn:btih:" + hash
	if name != "" {
		m += "&dn=" + url.QueryEscape(name)
	}
	return m
}

var imdbPattern = regexp.MustCompile(`^(?:tt)?(\d{1,10})$`)

// normaliseIMDbID returns "tt" followed by at least seven digits, or "".
func normaliseIMDbID(s string) string {
	m := imdbPattern.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s)))
	if m == nil {
		return ""
	}
	n, err := strconv.ParseUint(m[1], 10, 64)
	if err != nil || n == 0 {
		return ""
	}
	return "tt" + leftPad(m[1], 7)
}

func leftPad(s string, n int) string {
	if len(s) >= n {
		return s
	}
	return strings.Repeat("0", n-len(s)) + s
}

func parseInt(s string) (int64, bool) {
	s = strings.NewReplacer(",", "", " ", "", "_", "").Replace(strings.TrimSpace(s))
	if s == "" {
		return 0, false
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n, true
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f > math.MaxInt64 || f < math.MinInt64 {
		return 0, false
	}
	return int64(f), true
}

var humanSizePattern = regexp.MustCompile(`(?i)^\s*(\d[0-9.,]*)\s*([kmgtp]?)(i?)(b|bytes?)?\s*$`)

// parseHumanSize reads sizes such as "1.4 GB", "700MiB" or "1,234 KB". The
// decimal and binary unit spellings both mean powers of 1024, which is
// what torrent sites print.
func parseHumanSize(s string) (int64, bool) {
	s = strings.ReplaceAll(s, " ", " ")
	m := humanSizePattern.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	num := m[1]
	if strings.Contains(num, ",") {
		if strings.Contains(num, ".") {
			num = strings.ReplaceAll(num, ",", "")
		} else if i := strings.LastIndex(num, ","); len(num)-i-1 == 3 {
			num = strings.ReplaceAll(num, ",", "")
		} else {
			num = strings.ReplaceAll(num, ",", ".")
		}
	}
	f, err := strconv.ParseFloat(num, 64)
	if err != nil {
		return 0, false
	}
	exp := 0
	if m[2] != "" {
		exp = strings.Index("kmgtp", strings.ToLower(m[2])) + 1
	}
	f *= math.Pow(1024, float64(exp))
	if f > math.MaxInt64 {
		return 0, false
	}
	return int64(math.Round(f)), true
}

func parseTime(s, rule string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	switch {
	case rule == ParseUnix:
		n, ok := parseInt(s)
		if !ok || n <= 0 {
			return time.Time{}, false
		}
		if n > 1e12 {
			return time.UnixMilli(n).UTC(), true
		}
		return time.Unix(n, 0).UTC(), true
	case rule == ParseRFC1123:
		return parseLayouts(s, timeLayoutsRFC1123)
	case rule == ParseRFC3339:
		return parseLayouts(s, []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05"})
	case strings.HasPrefix(rule, ParseLayout):
		return parseLayouts(s, []string{rule[len(ParseLayout):]})
	}
	for _, r := range []string{ParseRFC3339, ParseRFC1123, ParseUnix} {
		if t, ok := parseTime(s, r); ok {
			return t, true
		}
	}
	return time.Time{}, false
}

func parseLayouts(s string, layouts []string) (time.Time, bool) {
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

func parseSize(s, rule string) (int64, bool) {
	switch rule {
	case ParseInt, ParseBytes:
		return parseInt(s)
	case ParseHumanSize:
		return parseHumanSize(s)
	}
	if n, ok := parseInt(s); ok {
		return n, true
	}
	return parseHumanSize(s)
}

func parseBool(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "y", "on":
		return true
	}
	return false
}

// absoluteURL resolves ref against base and returns it only when the
// result is an http or https URL.
func absoluteURL(base *url.URL, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	if u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return ""
	}
	// Sites print links with raw spaces in the query string, which an
	// HTTP request cannot carry.
	u.RawQuery = strings.ReplaceAll(u.RawQuery, " ", "%20")
	return u.String()
}
