package release

import (
	"fmt"
	"slices"
	"strings"

	"github.com/pswies/torremancer/internal/config"
)

// GrabMode is how sure DecideGrab must be before it picks a release.
type GrabMode string

// Grab modes.
const (
	// GrabStrict picks a release only when the search has one clear match.
	GrabStrict GrabMode = "strict"
	// GrabBest picks the recommended release of the best-ranked group.
	GrabBest GrabMode = "best"
)

// GrabOutcome is the kind of a GrabDecision.
type GrabOutcome string

// Grab outcomes.
const (
	GrabMatch     GrabOutcome = "match"
	GrabAmbiguous GrabOutcome = "ambiguous"
	GrabNoMatch   GrabOutcome = "no_match"
)

// CollectionReason is the reason a strict grab gives when the query asks
// for a collection or a collection is the best match.
const CollectionReason = "a discography or compilation is never downloaded automatically; choose a release from the search results"

// MinGrabSeeders is the number of seeders the release picked in strict mode
// must have.
const MinGrabSeeders = 5

// GrabDecision is the outcome of DecideGrab.
type GrabDecision struct {
	Outcome GrabOutcome
	// Reason is a plain sentence: why the release was picked, or which rule
	// failed.
	Reason string
	// Group indexes the groups given to DecideGrab and Release that group's
	// Releases. Both are -1 for GrabNoMatch and for the GrabAmbiguous
	// answer to a collection (see CollectionReason). For any other
	// GrabAmbiguous they point at the group's recommended release.
	Group, Release int
	// Recommended is set when Release is the group's recommended release
	// (see GrabPick in GrabBest mode).
	Recommended bool
}

// GrabPick returns the index of the release a grab in mode would take from
// g, or -1.
//
// A KindCollection group is never grabbed: GrabPick returns -1 for it in
// either mode.
//
// In GrabBest mode it is the recommended release: Best for a movie, TV or
// album group. The KindOther group has no Best; its recommended release is the
// highest ranked one whose name, normalised, equals the normalised query
// and that is neither a cam copy, suspicious, nor without seeders.
//
// In GrabStrict mode it is the highest ranked release that is a candidate
// in GrabBest mode's sense for its kind of group (any release of a movie
// or TV group, an exact name in the KindOther group), passes eligible (the
// rules the recommended release must pass, see RuleInterpreter.Eligible),
// has at least MinGrabSeeders seeders, an unknown count counting as too
// few, and carries no warning flag (see Flag.Warning). eligible is used in
// GrabStrict mode only.
func GrabPick(q string, g *Group, mode GrabMode, eligible func(*Release) bool) int {
	if g.Kind == KindCollection {
		return -1
	}
	exact := func(*Release) bool { return true }
	if g.Kind == KindOther {
		want := NormaliseTitle(q)
		if want == "" {
			return -1
		}
		exact = func(r *Release) bool { return NormaliseTitle(r.Title) == want }
	}
	if mode != GrabStrict {
		if g.Kind != KindOther {
			return g.Best
		}
		for i := range g.Releases {
			r := &g.Releases[i]
			if exact(r) && !r.HasFlag(FlagCam) && !r.HasFlag(FlagSuspicious) && !r.HasFlag(FlagNoSeeders) {
				return i
			}
		}
		return -1
	}
	for i := range g.Releases {
		r := &g.Releases[i]
		if exact(r) && eligible(r) && r.Seeders >= MinGrabSeeders && !slices.ContainsFunc(r.Flags, Flag.Warning) {
			return i
		}
	}
	return -1
}

// DecideGrab decides which release, if any, a search for q should download
// without asking. groups are Interpret's groups for q, kind and
// alternatives, in rank order. eligible tells whether a release passes the rules of the
// recommended release; see GrabPick.
//
// The candidate group is the first one with a recommended release (see
// GrabPick in GrabBest mode); without one the outcome is GrabNoMatch.
// GrabBest takes its recommended release. GrabStrict first answers
// GrabAmbiguous with CollectionReason when the query asks for a collection
// or the best-ranked group is a collection. Otherwise it takes a release
// of the candidate group only when all of these hold, and answers
// GrabAmbiguous naming the first rule that failed:
//
//  1. The group's title equals the query's title or one of the
//     alternatives after NormaliseTitle. An album's title passes when the
//     query's title equals its artist and album or its album alone. The
//     KindOther group passes only through releases whose name equals the
//     query.
//  2. The group has the year, season and episode the query names. A query
//     naming a season but no episode wants that season's season pack.
//  3. No other movie, TV or album group passes rules 1 and 2. A film and
//     an album of the same title are told apart by the search kind.
//  4. A release of the group passes GrabPick in GrabStrict mode: enough
//     seeders, no warning flag and the rules of the recommended release.
//     It is the recommended release when that one passes, otherwise the
//     highest ranked one that does.
func DecideGrab(q string, kind config.SearchKind, alternatives []string, groups []Group, mode GrabMode, eligible func(*Release) bool) GrabDecision {
	query := ParseQueryKind(q, kind)
	if mode != GrabBest && (wantsCollection(titleWords(query.Title)) || len(groups) > 0 && groups[0].Kind == KindCollection) {
		return GrabDecision{Outcome: GrabAmbiguous, Reason: CollectionReason, Group: -1, Release: -1}
	}
	gi, ri := -1, -1
	for i := range groups {
		if r := GrabPick(q, &groups[i], GrabBest, nil); r >= 0 {
			gi, ri = i, r
			break
		}
	}
	if gi < 0 {
		return GrabDecision{Outcome: GrabNoMatch, Reason: "no release passes the quality rules", Group: -1, Release: -1}
	}
	decide := func(outcome GrabOutcome, reason string) GrabDecision {
		return GrabDecision{Outcome: outcome, Reason: reason, Group: gi, Release: ri, Recommended: true}
	}
	if mode == GrabBest {
		return decide(GrabMatch, "the recommended release of the best match")
	}

	titles := map[string]bool{}
	for _, t := range append([]string{query.Title}, alternatives...) {
		if n := NormaliseTitle(t); n != "" {
			titles[n] = true
		}
	}
	want := NormaliseTitle(query.Title)
	titleMatches := func(o *Group) bool {
		if o.Kind == KindAlbum {
			return albumMatches(o, want)
		}
		return titles[NormaliseTitle(o.Title)]
	}
	g := &groups[gi]
	if g.Kind != KindOther && !titleMatches(g) {
		return decide(GrabAmbiguous, fmt.Sprintf("the best match, %q, does not have the title searched for", g.Title))
	}
	if !agrees(g, query) {
		return decide(GrabAmbiguous, fmt.Sprintf("the best match, %s, does not have the %s the query names", describeGroup(g), queryDetails(query)))
	}
	var rivals []string
	mixed, albums := false, g.Kind == KindAlbum
	for i := range groups {
		o := &groups[i]
		if i == gi || o.Kind == KindOther || o.Kind == KindCollection || !titleMatches(o) || !agrees(o, query) {
			continue
		}
		rivals = append(rivals, describeGroup(o))
		mixed = mixed || o.Kind.IsMusic() != g.Kind.IsMusic()
		albums = albums && o.Kind == KindAlbum
	}
	if len(rivals) > 0 {
		hint := "name the year, season or episode to choose"
		switch {
		case mixed:
			hint = "repeat with kind set to video or music to choose"
		case albums:
			hint = "name the artist or the year to choose"
		}
		return decide(GrabAmbiguous, fmt.Sprintf("more than one title matches: %s and %s; %s",
			describeGroup(g), strings.Join(rivals, ", "), hint))
	}
	pick := GrabPick(q, g, GrabStrict, eligible)
	if pick < 0 {
		return decide(GrabAmbiguous, fmt.Sprintf("no release of the best match has at least %d seeders without a warning flag", MinGrabSeeders))
	}
	if pick == ri {
		return decide(GrabMatch, "one clear match")
	}
	return GrabDecision{
		Outcome: GrabMatch, Group: gi, Release: pick,
		Reason: fmt.Sprintf("one clear match; the recommended release %s, so the next best with enough seeders was chosen",
			whyNotStrict(&g.Releases[ri])),
	}
}

// albumMatches reports whether want, a normalised query title, equals the
// artist and album of album group g, or its album alone.
func albumMatches(g *Group, want string) bool {
	if want == "" {
		return false
	}
	words := groupWords(g.Key)
	for _, candidate := range comparedWords(g, words) {
		if strings.Join(candidate, " ") == want {
			return true
		}
	}
	return false
}

// whyNotStrict says, as the end of a sentence about a release, why
// GrabStrict passed it over.
func whyNotStrict(r *Release) string {
	switch {
	case r.Seeders < 0:
		return "has an unknown number of seeders"
	case r.Seeders == 1:
		return "has 1 seeder"
	case r.Seeders < MinGrabSeeders:
		return fmt.Sprintf("has %d seeders", r.Seeders)
	}
	if i := slices.IndexFunc(r.Flags, Flag.Warning); i >= 0 {
		return fmt.Sprintf("is flagged %s", r.Flags[i])
	}
	return "does not pass the quality rules"
}

// agrees reports whether g has the year, season and episode q names.
func agrees(g *Group, q Query) bool {
	if q.Year > 0 && g.Year != q.Year {
		return false
	}
	switch {
	case q.Episode > 0:
		return g.Kind == KindEpisode && g.Episode == q.Episode && (q.Season == 0 || g.Season == q.Season)
	case q.Season > 0:
		return g.Kind == KindSeasonPack && g.Season == q.Season
	}
	return true
}

// describeGroup names a group for a reason sentence.
func describeGroup(g *Group) string {
	switch g.Kind {
	case KindEpisode:
		return fmt.Sprintf("%s S%02dE%02d", g.Title, g.Season, g.Episode)
	case KindSeasonPack:
		return fmt.Sprintf("%s season %d", g.Title, g.Season)
	case KindMovie:
		if g.Year > 0 {
			return fmt.Sprintf("%s (%d)", g.Title, g.Year)
		}
		return g.Title + " (year unknown)"
	case KindAlbum:
		if g.Year > 0 {
			return fmt.Sprintf("the album %s (%d)", g.Title, g.Year)
		}
		return "the album " + g.Title
	case KindCollection:
		return "the collection " + g.Title
	case KindOther:
	}
	return g.Title
}

// queryDetails lists what the query names besides the title.
func queryDetails(q Query) string {
	var parts []string
	if q.Year > 0 {
		parts = append(parts, fmt.Sprintf("year %d", q.Year))
	}
	if q.Season > 0 {
		parts = append(parts, fmt.Sprintf("season %d", q.Season))
	}
	if q.Episode > 0 {
		parts = append(parts, fmt.Sprintf("episode %d", q.Episode))
	}
	return strings.Join(parts, ", ")
}
