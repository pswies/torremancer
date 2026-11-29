package subtitles

import (
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/pswies/torremancer/internal/config"
)

// ParsedName holds the release attributes read from a video file name or a
// subtitle's release name. Empty strings and zeros mean unknown.
type ParsedName struct {
	// Title is the title the name gives, its words separated by spaces;
	// empty when the parser does not read titles, as ParseName does not.
	Title        string
	ReleaseGroup string
	Source       string // normalised, as in config.KnownSources
	Resolution   string // as in config.KnownResolutions
	Edition      string // lowercase: "extended", "directors cut", ...
	Year         int
	Season       int
	Episode      int
}

// NameParser parses a release or file name. ParseName is the built-in
// implementation; the application may supply a fuller parser.
type NameParser func(name string) ParsedName

var (
	reSeasonEpisode = regexp.MustCompile(`(?i)\bs(\d{1,2})[ ._-]?e(\d{1,3})`)
	reCrossEpisode  = regexp.MustCompile(`(?i)\b(\d{1,2})x(\d{2,3})\b`)
	reSeasonOnly    = regexp.MustCompile(`(?i)\b(?:s|season[ ._-]?)(\d{1,2})\b`)
	reYear          = regexp.MustCompile(`\b(19[2-9]\d|20\d\d)\b`)
	reResolution    = regexp.MustCompile(`(?i)\b(2160|1080|720|576|480)[pi]\b|\b(4k|uhd)\b`)
	reGroup         = regexp.MustCompile(`-([A-Za-z0-9]+)(?:\[[^\]]*\])?$`)
)

var sourcePatterns = []struct {
	re     *regexp.Regexp
	source string
}{
	{regexp.MustCompile(`(?i)\bremux\b`), config.SourceRemux},
	{regexp.MustCompile(`(?i)\b(blu-?ray|bdrip|brrip|bdremux|bd25|bd50|bluray)\b`), config.SourceBluRay},
	{regexp.MustCompile(`(?i)\bweb[ ._-]?dl\b|\bwebdl\b`), config.SourceWebDL},
	{regexp.MustCompile(`(?i)\bweb[ ._-]?rip\b`), config.SourceWebRip},
	{regexp.MustCompile(`(?i)\bweb\b`), config.SourceWebDL},
	{regexp.MustCompile(`(?i)\b(hdtv|pdtv|sdtv)\b`), config.SourceHDTV},
	{regexp.MustCompile(`(?i)\b(dvdrip|dvd|dvd5|dvd9)\b`), config.SourceDVDRip},
	{regexp.MustCompile(`(?i)\b(dvdscr|screener|scr)\b`), config.SourceScreener},
	{regexp.MustCompile(`(?i)\b(telecine|tc|hdtc)\b`), config.SourceTelecine},
	{regexp.MustCompile(`(?i)\b(telesync|ts|hdts)\b`), config.SourceTelesync},
	{regexp.MustCompile(`(?i)\b(cam|camrip|hdcam)\b`), config.SourceCam},
}

var editionPatterns = []struct {
	re      *regexp.Regexp
	edition string
}{
	{regexp.MustCompile(`(?i)\bextended\b`), "extended"},
	{regexp.MustCompile(`(?i)\bdirector'?s[ ._-]?cut\b|\bdc\b`), "directors cut"},
	{regexp.MustCompile(`(?i)\bunrated\b`), "unrated"},
	{regexp.MustCompile(`(?i)\btheatrical\b`), "theatrical"},
	{regexp.MustCompile(`(?i)\bremastered\b`), "remastered"},
	{regexp.MustCompile(`(?i)\bimax\b`), "imax"},
	{regexp.MustCompile(`(?i)\buncut\b`), "uncut"},
}

// mediaExtensions are stripped before parsing a file name so the group
// pattern sees the end of the release name.
var mediaExtensions = map[string]bool{
	".mkv": true, ".mp4": true, ".avi": true, ".m4v": true, ".webm": true, ".mov": true, ".ts": true,
	".srt": true, ".ass": true, ".ssa": true, ".sub": true, ".vtt": true, ".zip": true, ".gz": true,
}

// ParseName is the built-in NameParser. It recognises the common scene
// naming conventions: SxxEyy and NxNN episodes, a year, resolution, source,
// edition, and a release group after the last hyphen.
func ParseName(name string) ParsedName {
	name = strings.TrimSpace(name)
	if ext := strings.ToLower(path.Ext(name)); mediaExtensions[ext] {
		name = strings.TrimSuffix(name, name[len(name)-len(ext):])
	}
	// Underscores count as word separators for the \b anchors below.
	spaced := strings.ReplaceAll(name, "_", " ")
	var p ParsedName
	if m := reSeasonEpisode.FindStringSubmatch(spaced); m != nil {
		p.Season, _ = strconv.Atoi(m[1])
		p.Episode, _ = strconv.Atoi(m[2])
	} else if m := reCrossEpisode.FindStringSubmatch(spaced); m != nil {
		p.Season, _ = strconv.Atoi(m[1])
		p.Episode, _ = strconv.Atoi(m[2])
	} else if m := reSeasonOnly.FindStringSubmatch(spaced); m != nil {
		p.Season, _ = strconv.Atoi(m[1])
	}
	if ms := reYear.FindAllStringSubmatchIndex(spaced, -1); ms != nil {
		// The last year-like number is the year; an earlier one may be part
		// of the title ("1999 Night Harbor 2019").
		m := ms[len(ms)-1]
		if m[0] > 0 || len(ms) == 1 {
			p.Year, _ = strconv.Atoi(spaced[m[2]:m[3]])
		}
	}
	if m := reResolution.FindStringSubmatch(spaced); m != nil {
		if m[1] != "" {
			p.Resolution = m[1] + "p"
		} else {
			p.Resolution = "2160p"
		}
	}
	for _, sp := range sourcePatterns {
		if sp.re.MatchString(spaced) {
			p.Source = sp.source
			break
		}
	}
	for _, ep := range editionPatterns {
		if ep.re.MatchString(spaced) {
			p.Edition = ep.edition
			break
		}
	}
	if m := reGroup.FindStringSubmatch(strings.TrimSpace(name)); m != nil {
		g := m[1]
		if !isNumeric(g) && !isKnownTag(g) {
			p.ReleaseGroup = g
		}
	}
	return p
}

func isNumeric(s string) bool {
	_, err := strconv.Atoi(s)
	return err == nil
}

// isKnownTag reports tokens that end names after a hyphen without being a
// release group ("WEB-DL", "x264-720p").
func isKnownTag(s string) bool {
	switch strings.ToLower(s) {
	case "dl", "rip", "720p", "1080p", "2160p", "480p", "hd", "sd", "ray":
		return true
	}
	return false
}
