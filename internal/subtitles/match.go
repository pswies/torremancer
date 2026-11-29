package subtitles

import (
	"cmp"
	"math"
	"slices"
	"strings"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/release"
)

// ReleaseNameSeparator joins the release names of a candidate made for
// several releases; the matcher scores each and keeps the best.
const ReleaseNameSeparator = " | "

// Score components. A file-hash match outranks any sum of the others.
const (
	scoreHashMatch       = 10000
	scoreGroup           = 40
	scoreSource          = 20
	scoreResolution      = 10
	scoreEdition         = 10
	penaltyEditionDiffer = 5
	scoreHearingImpaired = 15
	penaltyMachine       = 50
	maxRatingScore       = 5
	maxDownloadsScore    = 6
	// penaltyMismatch marks a candidate whose year, season or episode
	// contradicts the video. It stays listed for the picker but is never
	// chosen automatically.
	penaltyMismatch = 100000
)

// Eligible reports whether the matcher considers c usable for automatic
// selection: its year, season and episode do not contradict the video.
func Eligible(c Candidate) bool { return c.Score > -penaltyMismatch/2 }

// matcher scores candidates against one video.
type matcher struct {
	req             Request
	edition         string
	hearingImpaired string // config.HearingImpaired* value
	providerOrder   map[string]int
	parse           NameParser
}

// rank scores every candidate and returns them best first. Ties are broken
// by provider order, download count, release name and reference, so the
// order is deterministic.
func (m *matcher) rank(cands []Candidate) []Candidate {
	out := make([]Candidate, len(cands))
	copy(out, cands)
	for i := range out {
		out[i].Score = m.score(&out[i])
	}
	slices.SortStableFunc(out, func(a, b Candidate) int {
		if a.Score != b.Score {
			return cmp.Compare(b.Score, a.Score)
		}
		if oa, ob := m.order(a.ProviderID), m.order(b.ProviderID); oa != ob {
			return cmp.Compare(oa, ob)
		}
		if a.Downloads != b.Downloads {
			return cmp.Compare(b.Downloads, a.Downloads)
		}
		if a.ReleaseName != b.ReleaseName {
			return cmp.Compare(a.ReleaseName, b.ReleaseName)
		}
		return cmp.Compare(a.Ref, b.Ref)
	})
	return out
}

func (m *matcher) order(id string) int {
	if o, ok := m.providerOrder[id]; ok {
		return o
	}
	return len(m.providerOrder)
}

func (m *matcher) score(c *Candidate) float64 {
	var s float64
	if c.HashMatch {
		s += scoreHashMatch
	}
	best, anyFits := math.Inf(-1), false
	for _, name := range strings.Split(c.ReleaseName, ReleaseNameSeparator) {
		p := m.parse(strings.TrimSpace(name))
		fits := c.HashMatch || m.fits(c, p)
		attr := m.attributeScore(name, p)
		switch {
		case fits && !anyFits:
			best, anyFits = attr, true
		case fits == anyFits && attr > best:
			best = attr
		}
	}
	s += best
	if !anyFits {
		s -= penaltyMismatch
	}
	s += min(max(c.Rating, 0), 10) / 10 * maxRatingScore
	s += min(math.Log10(float64(max(c.Downloads, 0))+1), maxDownloadsScore)
	if c.HearingImpaired {
		switch m.hearingImpaired {
		case config.HearingImpairedAvoid:
			s -= scoreHearingImpaired
		case config.HearingImpairedPrefer:
			s += scoreHearingImpaired
		}
	}
	if c.MachineTranslated {
		s -= penaltyMachine
	}
	return s
}

// fits reports whether the candidate's year, season and episode agree with
// the video wherever both sides know them. The provider's own figures take
// precedence over those parsed from the release name. Years are compared for
// movies only: TV providers report the show's or the episode's year
// inconsistently.
func (m *matcher) fits(c *Candidate, p ParsedName) bool {
	year, season, episode := firstNonZero(c.Year, p.Year), firstNonZero(c.Season, p.Season), firstNonZero(c.Episode, p.Episode)
	r := m.req
	if r.Season == 0 && r.Episode == 0 {
		if r.Year > 0 && year > 0 && year != r.Year {
			return false
		}
		if r.Kind == release.KindMovie && episode > 0 {
			return false
		}
		return true
	}
	if r.Season > 0 && season > 0 && season != r.Season {
		return false
	}
	if r.Episode > 0 && episode > 0 && episode != r.Episode {
		return false
	}
	return true
}

func (m *matcher) attributeScore(name string, p ParsedName) float64 {
	var s float64
	if g := m.req.ReleaseGroup; g != "" {
		if strings.EqualFold(p.ReleaseGroup, g) || slices.Contains(splitTokens(name), strings.ToLower(g)) {
			s += scoreGroup
		}
	}
	if m.req.Source != "" && m.req.Source != config.SourceUnknown && p.Source == m.req.Source {
		s += scoreSource
	}
	if m.req.Resolution != "" && p.Resolution == m.req.Resolution {
		s += scoreResolution
	}
	if m.edition != "" && p.Edition != "" {
		if m.edition == p.Edition {
			s += scoreEdition
		} else {
			s -= penaltyEditionDiffer
		}
	}
	return s
}

func firstNonZero(a, b int) int {
	if a != 0 {
		return a
	}
	return b
}
