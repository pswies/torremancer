package release

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/autobrr/rls"

	"github.com/pswies/torremancer/internal/config"
)

// Parsed is what a release name, a video file name or a subtitle release
// name says about its content.
type Parsed struct {
	// Kind is KindMovie, KindEpisode or KindSeasonPack when the name parses
	// as one; KindOther otherwise. ParseName does not set KindAlbum or
	// KindCollection: whether a release is music depends on the indexers'
	// categories too, which Interpret reads.
	Kind Kind
	// Title is the title as written in the name, separators read as spaces.
	Title string
	Year  int // 0 = unknown
	// Season and Episode follow Group: Episode 0 with Season > 0 is a whole
	// season. Anime-style names without a season have Season 0.
	Season, Episode int
	// LastEpisode is the last episode of a multi-episode release
	// ("S02E05E06" gives 5 and 6); it equals Episode otherwise.
	LastEpisode int
	// Month and Day, with Year, are the air date of a dated episode
	// ("Show.2024.05.12"); Season and Episode are 0 then.
	Month, Day int

	// Resolution is one of config.KnownResolutions, another "<n>p" value
	// as written, or empty. Source is one of config.KnownSources other than
	// "unknown", or empty. Codec is one of config.KnownCodecs, another codec
	// in lowercase, or empty.
	Resolution, Source, Codec string
	HDR, Audio                string // as written, space separated ("DV HDR10", "DDP 5.1 Atmos")
	Group                     string // release group, empty when not given
	Container                 string // file extension such as "mkv", empty when not given

	Proper, Repack, ThreeD, Dubbed bool
	// Cam is set for cam-class sources: cam, telesync, telecine and
	// screener copies.
	Cam bool

	// Artist and Album are the name read as a music release: the artist is
	// empty when the name has no separator between the two. Format is one
	// of config.KnownMusicFormats, or empty when the name gives none.
	Artist, Album, Format string
	// Collection is set when the name, read as music, is a discography or
	// a compilation.
	Collection bool

	// musicYear is the year of the name read as a music release, 0 when
	// unknown.
	musicYear int
	// audioMark is set when the name carries an audio mark; see musicName.
	audioMark bool

	// tvLike is set when the name gives a season or an episode, even one
	// that does not make it an episode or a season pack.
	tvLike bool
	// otherContent is set when the name reads as music, a book, software,
	// a game or other content that is not video.
	otherContent bool
}

// multiEpisodeMax is the most episodes a release may carry and still count
// as an episode release; one with more is a partial pack and parses as
// KindOther.
const multiEpisodeMax = 3

// rls source values, lowercased, mapped onto config.KnownSources.
var sourceNames = map[string]string{
	"bluray": config.SourceBluRay, "uhd.bluray": config.SourceBluRay, "bluray3d": config.SourceBluRay,
	"bdrip": config.SourceBluRay, "uhd.bdrip": config.SourceBluRay, "blurayrip": config.SourceBluRay,
	"brdrip": config.SourceBluRay, "hddvd": config.SourceBluRay, "hddvdrip": config.SourceBluRay,

	"web-dl": config.SourceWebDL, "uhd.web-dl": config.SourceWebDL, "web-hd": config.SourceWebDL,
	"webuhd": config.SourceWebDL, "web": config.SourceWebDL, "uhd.web": config.SourceWebDL,
	"vod": config.SourceWebDL,

	"webrip": config.SourceWebRip, "uhd.webrip": config.SourceWebRip, "webhdrip": config.SourceWebRip,
	"hdrip": config.SourceWebRip, "vodrip": config.SourceWebRip,

	"hdtv": config.SourceHDTV, "ahdtv": config.SourceHDTV, "uhdtv": config.SourceHDTV,
	"pdtv": config.SourceHDTV, "sdtv": config.SourceHDTV, "3dtv": config.SourceHDTV,
	"dsrip": config.SourceHDTV, "ds": config.SourceHDTV, "dtv": config.SourceHDTV,
	"dtvrip": config.SourceHDTV, "dvbrip": config.SourceHDTV, "satrip": config.SourceHDTV,
	"tvrip": config.SourceHDTV, "dth": config.SourceHDTV, "dthrip": config.SourceHDTV,

	"dvdrip": config.SourceDVDRip, "dvd": config.SourceDVDRip,

	"dvdscr": config.SourceScreener, "dvdscrrip": config.SourceScreener,
	"bdscr": config.SourceScreener, "webscr": config.SourceScreener,
	"tc": config.SourceTelecine, "hdtc": config.SourceTelecine,
	"ts": config.SourceTelesync, "hdts": config.SourceTelesync, "pdvd": config.SourceTelesync,
	"cam": config.SourceCam, "camrip": config.SourceCam, "hdcam": config.SourceCam,
}

// camWords are name words that mark a cam-class source. They are read only
// when the parser finds no source, because it misses spellings such as
// "HDCAMRip" and "HQCAM".
var camWords = map[string]string{
	"cam": config.SourceCam, "camrip": config.SourceCam, "hdcam": config.SourceCam,
	"hqcam": config.SourceCam, "hdcamrip": config.SourceCam, "hqcamrip": config.SourceCam,
	"camhd": config.SourceCam,

	"ts": config.SourceTelesync, "telesync": config.SourceTelesync, "hdts": config.SourceTelesync,
	"tsrip": config.SourceTelesync, "pdvd": config.SourceTelesync, "predvd": config.SourceTelesync,
	"predvdrip": config.SourceTelesync,

	"tc": config.SourceTelecine, "telecine": config.SourceTelecine, "hdtc": config.SourceTelecine,

	"scr": config.SourceScreener, "screener": config.SourceScreener, "dvdscr": config.SourceScreener,
	"bdscr": config.SourceScreener, "webscr": config.SourceScreener,
}

// rls codec values, lowercased, mapped onto config.KnownCodecs.
var codecNames = map[string]string{
	"x264": "x264", "h.264": "x264", "avc": "x264", "x264.hq": "x264",
	"x265": "x265", "h.265": "x265", "hevc": "x265",
	"av1":  "av1",
	"xvid": "xvid", "divx": "xvid", "divx.sbc": "xvid",
}

// rls resolution values, lowercased, mapped onto config.KnownResolutions.
var resolutionNames = map[string]string{
	"2160p": "2160p", "dci4k": "2160p",
	"1080p": "1080p", "1080i": "1080p",
	"720p": "720p",
	"576p": "576p", "576i": "576p",
	"480p": "480p", "480i": "480p",
}

var reResolution = regexp.MustCompile(`^\d{3,4}p$`)

// Name endings that mark a release as dangerous or not what it claims.
var (
	executableExts = []string{"exe", "scr", "msi", "bat", "cmd", "lnk", "vbs", "pif", "jar", "apk"}
	archiveExts    = []string{"rar", "zip", "7z"}
	passwordWords  = []string{"password", "passworded", "passwd"}
)

// ParseName parses a torrent release name, a video file name or a subtitle
// release name. It is pure and safe for concurrent use.
func ParseName(name string) Parsed {
	r := rls.ParseString(name)
	cleaned, frameRes, placed := cutFrameTokens(name, r.Resolution != "")
	if cleaned != name {
		r = rls.ParseString(cleaned)
	}
	var p Parsed
	p.Title = strings.TrimSpace(r.Title)
	p.Year = r.Year
	p.Group = r.Group
	p.Container = strings.ToLower(r.Ext)
	p.Resolution = mapResolution(r)
	if placed || p.Resolution == "" {
		p.Resolution = frameRes
	}
	p.Source = mapSource(r)
	p.Codec = mapCodec(r.Codec)
	p.HDR = strings.Join(slices.DeleteFunc(slices.Clone(r.HDR), func(s string) bool { return strings.EqualFold(s, "SDR") }), " ")
	p.Audio = strings.TrimSpace(strings.Join(r.Audio, " ") + " " + r.Channels)
	p.Proper = r.IsProper()
	p.Repack = r.IsRepack()
	p.ThreeD = isThreeD(r)

	words := nameWords(name, p.Title)
	if p.Source == "" {
		for _, w := range words {
			if s, ok := camWords[w]; ok {
				p.Source = s
				break
			}
		}
	}
	p.Cam = isCamSource(p.Source)
	p.Dubbed = slices.ContainsFunc(r.Language, func(s string) bool { return strings.EqualFold(s, "DUBBED") }) ||
		slices.Contains(words, "dubbed") || slices.Contains(words, "dub")
	if isNameJunk(p.Group) {
		p.Group = ""
	}
	classify(&p, r)
	m := parseMusic(name, r)
	p.Artist, p.Album, p.Format, p.Collection = m.artist, m.album, m.format, m.collection
	p.musicYear, p.audioMark = m.year, m.audio
	return p
}

// classify sets Kind and the season, episode and date fields.
func classify(p *Parsed, r rls.Release) {
	if NormaliseTitle(p.Title) == "" {
		return
	}
	eps := r.SeriesEpisodes()
	p.tvLike = len(eps) > 0 || r.HasSeason() || r.HasEpisode()
	switch r.Type {
	case rls.Unknown, rls.Movie, rls.Episode, rls.Series:
	default:
		p.otherContent = true
	}
	switch {
	case len(eps) > 0:
		season := eps[0][0]
		for _, e := range eps {
			if e[0] != season {
				return
			}
		}
		first, last := eps[0][1], eps[len(eps)-1][1]
		if len(eps) > multiEpisodeMax || (season > 0 && first == 0) {
			return
		}
		p.Kind, p.Season, p.Episode, p.LastEpisode = KindEpisode, season, first, last
	case r.HasSeason() || r.HasEpisode():
		seasons := r.Seasons()
		if r.HasEpisode() || len(seasons) != 1 || seasons[0] == 0 {
			return
		}
		p.Kind, p.Season = KindSeasonPack, seasons[0]
	case r.Type == rls.Episode && r.Year > 0 && r.Month > 0 && r.Day > 0:
		p.Kind, p.Month, p.Day = KindEpisode, r.Month, r.Day
	case r.Type == rls.Movie, r.Type == rls.Unknown && p.isVideo(),
		// The parser takes a name with an audio codec and no other tag
		// for music ("Sintel.x264.aac").
		r.Type == rls.Music && (p.Resolution != "" || slices.Contains(config.KnownCodecs, p.Codec)):
		p.Kind = KindMovie
	}
}

// isVideo reports whether the name carries a video attribute.
func (p *Parsed) isVideo() bool {
	return p.Resolution != "" || p.Source != "" || p.Codec != ""
}

func mapResolution(r rls.Release) string {
	res := strings.ToLower(r.Resolution)
	if v, ok := resolutionNames[res]; ok {
		return v
	}
	if reResolution.MatchString(res) {
		return res
	}
	if strings.HasPrefix(strings.ToLower(r.Source), "uhd") || strings.EqualFold(r.Source, "WebUHD") {
		return "2160p"
	}
	return ""
}

func mapSource(r rls.Release) string {
	if r.IsRemux() {
		return config.SourceRemux
	}
	return sourceNames[strings.ToLower(r.Source)]
}

func mapCodec(codecs []string) string {
	for _, c := range codecs {
		if v, ok := codecNames[strings.ToLower(c)]; ok {
			return v
		}
	}
	if len(codecs) > 0 {
		return strings.ToLower(codecs[0])
	}
	return ""
}

func isThreeD(r rls.Release) bool {
	if strings.Contains(strings.ToLower(r.Source), "3d") {
		return true
	}
	for _, o := range r.Other {
		o = strings.ToLower(o)
		if o == "3d" || strings.Contains(o, "sbs") || strings.HasSuffix(o, "-ou") || o == "ou" {
			return true
		}
	}
	return false
}

func isCamSource(s string) bool {
	switch s {
	case config.SourceCam, config.SourceTelesync, config.SourceTelecine, config.SourceScreener:
		return true
	}
	return false
}

// isNameJunk reports whether a parsed release group is really a file
// extension or a password hint taken from the end of the name.
func isNameJunk(group string) bool {
	g := strings.ToLower(group)
	return slices.Contains(executableExts, g) || slices.Contains(archiveExts, g) ||
		slices.ContainsFunc(passwordWords, func(w string) bool { return strings.Contains(g, w) })
}

// nameWords returns the lowercase alphanumeric words of name that are not
// words of its title, so a title word such as "Cam" is not read as a tag.
func nameWords(name, title string) []string {
	inTitle := map[string]bool{}
	for _, w := range splitWords(title) {
		inTitle[w] = true
	}
	var out []string
	for _, w := range splitWords(name) {
		if !inTitle[w] {
			out = append(out, w)
		}
	}
	return out
}

// splitWords splits s into lowercase runs of letters and digits.
func splitWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}
