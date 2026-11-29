package release

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/pswies/torremancer/internal/config"
)

// Query is a search query split into the wanted title and the details the
// user typed around it.
type Query struct {
	// Title is what remains of the query once the recognised tokens are
	// removed, with the user's spelling and spacing collapsed to single
	// spaces. It may be empty.
	Title string
	Year  int // 0 = not given
	// Season and Episode are 0 when not given. Season > 0 with Episode 0
	// asks for a whole season.
	Season, Episode int
	// Quality words, normalised like the Release fields: Resolution from
	// config.KnownResolutions, Codec from config.KnownCodecs and Source from
	// config.KnownSources. Empty when not given.
	Resolution, Source, Codec string
	// Alternatives are other titles of the wanted work, such as the common
	// release title of a translated title. ParseQuery leaves them empty.
	Alternatives []string
}

// IsTV reports whether the query names a season or an episode.
func (q Query) IsTV() bool {
	return q.Season > 0 || q.Episode > 0
}

// Query year bounds. The last four-digit number in this range is the year
// unless it is the first word of the query, which keeps titles such as
// "1903" or "1999" whole.
const (
	minQueryYear = 1900
	maxQueryYear = 2099
)

var (
	reQuerySxxEyy = regexp.MustCompile(`^s(\d{1,3})e(\d{1,4})(?:-?e\d{1,4})*$`)
	reQueryNxNN   = regexp.MustCompile(`^(\d{1,2})x(\d{1,4})$`)
	reQuerySxx    = regexp.MustCompile(`^s(\d{1,3})$`)
	reQueryEyy    = regexp.MustCompile(`^e(\d{1,4})$`)
	reQueryNumber = regexp.MustCompile(`^\d{1,4}$`)
	reQueryYear   = regexp.MustCompile(`^\d{4}$`)
)

// Quality words recognised in a query. Words that are also common in titles
// ("web", "cam") are left in the title.
var (
	queryResolutions = map[string]string{
		"2160p": "2160p", "4k": "2160p", "uhd": "2160p",
		"1080p": "1080p", "1080i": "1080p",
		"720p": "720p", "576p": "576p", "480p": "480p",
	}
	queryCodecs = map[string]string{
		"x264": "x264", "h264": "x264", "h.264": "x264", "avc": "x264",
		"x265": "x265", "h265": "x265", "h.265": "x265", "hevc": "x265",
		"av1": "av1", "xvid": "xvid", "divx": "xvid",
	}
	querySources = map[string]string{
		"bluray": "bluray", "blu-ray": "bluray", "bdrip": "bluray", "brrip": "bluray",
		"remux": "remux", "web-dl": "web-dl", "webdl": "web-dl",
		"webrip": "webrip", "hdtv": "hdtv", "dvdrip": "dvdrip",
	}
)

// ParseQuery splits a search query into the wanted title, year, season,
// episode and quality words. Recognised forms: "s02e05", "s02e05e06",
// "2x05", "s02", "s02 e05", "season 2", "episode 5", a year, resolutions
// ("1080p", "4k"), codecs ("x265", "hevc") and sources ("bluray", "webrip").
// A query typed with dots or underscores instead of spaces is read as
// words.
func ParseQuery(q string) Query {
	out, _, _ := parseQueryTokens(q, false)
	return out
}

// ParseMusicQuery splits a music search query into the wanted title and
// year. Only the year is read; season, episode and quality words stay in
// the title.
func ParseMusicQuery(q string) Query {
	out, _, _ := parseQueryTokens(q, true)
	return out
}

// ParseQueryKind is ParseMusicQuery for a music search and ParseQuery for
// any other.
func ParseQueryKind(q string, kind config.SearchKind) Query {
	if kind == config.SearchMusic {
		return ParseMusicQuery(q)
	}
	return ParseQuery(q)
}

// parseQueryTokens is ParseQuery, or ParseMusicQuery with yearOnly, that
// also returns the query's tokens and the indices of those that form the
// title, in order.
func parseQueryTokens(q string, yearOnly bool) (out Query, tokens []string, titleAt []int) {
	s := strings.TrimSpace(q)
	if !strings.ContainsAny(s, " \t") {
		s = strings.NewReplacer(".", " ", "_", " ").Replace(s)
	}
	tokens = strings.Fields(s)

	var title []string
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if yearOnly {
			title = append(title, tok)
			titleAt = append(titleAt, i)
			continue
		}
		word := strings.ToLower(strings.Trim(tok, "()[]{},;:"))
		next := func() (int, bool) {
			if i+1 >= len(tokens) || !reQueryNumber.MatchString(tokens[i+1]) {
				return 0, false
			}
			n, _ := strconv.Atoi(tokens[i+1])
			return n, true
		}
		if m := reQuerySxxEyy.FindStringSubmatch(word); m != nil {
			out.Season, out.Episode = atoi(m[1]), atoi(m[2])
			continue
		}
		if m := reQueryNxNN.FindStringSubmatch(word); m != nil {
			out.Season, out.Episode = atoi(m[1]), atoi(m[2])
			continue
		}
		if m := reQuerySxx.FindStringSubmatch(word); m != nil {
			out.Season = atoi(m[1])
			continue
		}
		if m := reQueryEyy.FindStringSubmatch(word); m != nil && out.Season > 0 {
			out.Episode = atoi(m[1])
			continue
		}
		switch word {
		case "season":
			if n, ok := next(); ok {
				out.Season = n
				i++
				continue
			}
		case "episode", "ep":
			if n, ok := next(); ok {
				out.Episode = n
				i++
				continue
			}
		}
		if v, ok := queryResolutions[word]; ok {
			out.Resolution = v
			continue
		}
		if v, ok := queryCodecs[word]; ok {
			out.Codec = v
			continue
		}
		if v, ok := querySources[word]; ok {
			out.Source = v
			continue
		}
		title = append(title, tok)
		titleAt = append(titleAt, i)
	}
	// The last year-like word after the first one is the year.
	for i := len(title) - 1; i > 0; i-- {
		word := strings.Trim(title[i], "()[]{},;:")
		if !reQueryYear.MatchString(word) {
			continue
		}
		if y := atoi(word); y >= minQueryYear && y <= maxQueryYear {
			out.Year = y
			title = append(title[:i], title[i+1:]...)
			titleAt = append(titleAt[:i], titleAt[i+1:]...)
			break
		}
	}
	out.Title = strings.Join(title, " ")
	return out, tokens, titleAt
}

// ReplaceTitle returns the query q with its title replaced by title and
// everything else kept in place: the year, season and episode, and the
// quality words. "Samotny jeździec s01e01 1080p" with "The Lone Ranger" gives
// "The Lone Ranger s01e01 1080p". A query without a title gets title in
// front.
func ReplaceTitle(q, title string) string {
	title = strings.Join(strings.Fields(title), " ")
	_, tokens, titleAt := parseQueryTokens(q, false)
	if len(titleAt) == 0 {
		return strings.Join(append([]string{title}, tokens...), " ")
	}
	out := make([]string, 0, len(tokens)-len(titleAt)+1)
	for i, tok := range tokens {
		switch {
		case i == titleAt[0]:
			out = append(out, title)
		case slices.Contains(titleAt, i):
		default:
			out = append(out, tok)
		}
	}
	return strings.Join(out, " ")
}

// QueryTitle returns the wanted title and year of a search query and whether
// it names a season or an episode. It is ParseQuery in the shape the indexer
// Searcher uses to resolve an IMDb id.
func QueryTitle(q string) (title string, year int, isTV bool) {
	p := ParseQuery(q)
	return p.Title, p.Year, p.IsTV()
}

// atoi converts a string the caller's pattern has already matched as digits.
func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}
