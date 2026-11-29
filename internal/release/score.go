package release

import (
	"math"
	"slices"
	"strings"

	"github.com/pswies/torremancer/internal/config"
)

const (
	mb = 1_000_000
	gb = 1_000_000_000
)

// Smallest plausible size of a movie at each resolution. A movie release
// below its floor is suspicious: it is a fake, a trailer or a link to
// something else.
const (
	minMovieSize2160p = 1000 * mb
	minMovieSize1080p = 300 * mb
	minMovieSize720p  = 150 * mb
	minMovieSizeSD    = 80 * mb // 576p and 480p
	minMovieSizeAny   = 50 * mb // resolution not given
)

// Smallest plausible size of one TV episode at each resolution. Season
// packs are held to the same floor, as a pack holds at least one episode.
const (
	minEpisodeSize2160p = 300 * mb
	minEpisodeSize1080p = 100 * mb
	minEpisodeSize720p  = 50 * mb
	minEpisodeSizeSD    = 20 * mb // 576p and 480p
	minEpisodeSizeAny   = 10 * mb // resolution not given
)

// sizeFloor returns the smallest plausible size for a parsed release, or 0
// when the release is not a movie or TV release.
func sizeFloor(p *Parsed) int64 {
	switch p.Kind {
	case KindMovie:
		switch p.Resolution {
		case "2160p":
			return minMovieSize2160p
		case "1080p":
			return minMovieSize1080p
		case "720p":
			return minMovieSize720p
		case "576p", "480p":
			return minMovieSizeSD
		}
		return minMovieSizeAny
	case KindEpisode, KindSeasonPack:
		switch p.Resolution {
		case "2160p":
			return minEpisodeSize2160p
		case "1080p":
			return minEpisodeSize1080p
		case "720p":
			return minEpisodeSize720p
		case "576p", "480p":
			return minEpisodeSizeSD
		}
		return minEpisodeSizeAny
	}
	return 0
}

// isSuspicious reports whether a release that claims to be video is likely
// not what it claims: its size is below the floor for its resolution, or
// its name ends like an executable or an archive, or mentions a password.
// Names that make no video claim are not judged, so a software release that
// is an installer is not flagged.
func isSuspicious(p *Parsed, name string, size int64) bool {
	if p.Kind == KindOther && !p.isVideo() {
		return false
	}
	if size > 0 && size < sizeFloor(p) {
		return true
	}
	end := strings.ToLower(strings.TrimRight(strings.TrimSpace(name), ")]} "))
	for _, ext := range executableExts {
		if strings.HasSuffix(end, "."+ext) {
			return true
		}
	}
	for _, ext := range archiveExts {
		if strings.HasSuffix(end, "."+ext) || p.Container == ext {
			return true
		}
	}
	for _, w := range splitWords(name) {
		if slices.Contains(passwordWords, w) {
			return true
		}
	}
	return false
}

// isSuspiciousMusic reports whether a music release is likely not what it
// claims: its name ends like an executable or mentions a password.
func isSuspiciousMusic(name string) bool {
	end := strings.ToLower(strings.TrimRight(strings.TrimSpace(name), ")]} "))
	for _, ext := range executableExts {
		if strings.HasSuffix(end, "."+ext) {
			return true
		}
	}
	return slices.ContainsFunc(splitWords(name), func(w string) bool { return slices.Contains(passwordWords, w) })
}

// prefs are the scoring preferences for one query: the configured ones with
// the query's own resolution and codec taking precedence.
type prefs struct {
	resolutions []string
	formats     []string // music formats, most preferred first
	codec       string
	maxSize     int64 // bytes, 0 = no cap
	w           config.Weights
}

func newPrefs(q config.Quality, query Query) prefs {
	p := prefs{codec: q.PreferCodec, w: q.Weights, formats: q.Music.Formats}
	if query.Resolution != "" {
		p.resolutions = append(p.resolutions, query.Resolution)
	}
	for _, r := range q.Resolutions {
		if !slices.Contains(p.resolutions, r) {
			p.resolutions = append(p.resolutions, r)
		}
	}
	if query.Codec != "" {
		p.codec = query.Codec
	}
	if q.MaxSizeGB > 0 {
		p.maxSize = int64(q.MaxSizeGB * gb)
	}
	return p
}

// score applies config.Weights as its documentation describes. Seeders
// unknown (-1) earn nothing and are not penalised; the size window applies
// to movies and single episodes only, as a season pack's size depends on
// its number of episodes.
func (pr *prefs) score(r *Release, p *Parsed) float64 {
	if p.Kind.IsMusic() {
		return pr.musicScore(r)
	}
	w := &pr.w
	var s float64
	if i := slices.Index(pr.resolutions, r.Resolution); i >= 0 && r.Resolution != "" {
		n := float64(len(pr.resolutions))
		s += w.Resolution * (n - float64(i)) / n
	}
	source := r.Source
	if source == "" {
		source = config.SourceUnknown
	}
	s += w.Sources[source]
	if pr.codec != "" && r.Codec == pr.codec {
		s += w.Codec
	}
	if r.Seeders > 0 {
		s += w.Seeders * math.Log10(1+float64(r.Seeders))
	}
	if win, ok := w.SizeWindows[r.Resolution]; ok && r.Size > 0 && p.Kind != KindSeasonPack {
		gbSize := float64(r.Size) / gb
		if gbSize >= win.MinGB && gbSize <= win.MaxGB {
			s += w.Size
		}
	}
	if r.HasFlag(FlagTrusted) {
		s += w.Trusted
	}
	if r.Seeders == 0 {
		s -= w.Penalties.NoSeeders
	}
	if p.ThreeD {
		s -= w.Penalties.ThreeD
	}
	if p.Dubbed {
		s -= w.Penalties.Dubbed
	}
	if r.HasFlag(FlagSuspicious) {
		s -= w.Penalties.Suspicious
	}
	return s
}

// musicScore scores a music release: Weights.Resolution scaled by the
// place of its format among the preferred formats, as score does for a
// resolution, plus the seeders and trusted bonuses, minus the no-seeders
// and suspicious penalties. The video-only weights do not apply.
func (pr *prefs) musicScore(r *Release) float64 {
	w := &pr.w
	var s float64
	if i := slices.Index(pr.formats, r.Format); i >= 0 && r.Format != "" {
		n := float64(len(pr.formats))
		s += w.Resolution * (n - float64(i)) / n
	}
	if r.Seeders > 0 {
		s += w.Seeders * math.Log10(1+float64(r.Seeders))
	}
	if r.HasFlag(FlagTrusted) {
		s += w.Trusted
	}
	if r.Seeders == 0 {
		s -= w.Penalties.NoSeeders
	}
	if r.HasFlag(FlagSuspicious) {
		s -= w.Penalties.Suspicious
	}
	return s
}

// HasFlag reports whether the release carries flag f.
func (r Release) HasFlag(f Flag) bool {
	return slices.Contains(r.Flags, f)
}

// eligible reports whether a release may be the automatic pick: it is not
// suspicious, has seeders (unknown counts as having them, a known 0 does
// not) and its size is within the cap (unknown size counts as within).
func (pr *prefs) eligible(r *Release) bool {
	return !r.HasFlag(FlagSuspicious) && r.Seeders != 0 && (pr.maxSize <= 0 || r.Size <= pr.maxSize)
}

// bestIndex returns the index of the automatic pick among releases ranked
// best first, or -1. The first eligible release that is not cam-class
// wins; a cam-class one is picked only when no other release is eligible.
func (pr *prefs) bestIndex(releases []Release) int {
	camPick := -1
	for i := range releases {
		r := &releases[i]
		if !pr.eligible(r) {
			continue
		}
		if !r.HasFlag(FlagCam) {
			return i
		}
		if camPick < 0 {
			camPick = i
		}
	}
	return camPick
}
