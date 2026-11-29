package core

import (
	"context"
	"errors"
	"time"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/torrent"
)

// GrabDecision is the answer of Grab.
type GrabDecision string

// Grab decisions.
const (
	GrabDownloaded     GrabDecision = "downloaded"
	GrabAlreadyPresent GrabDecision = "already_present"
	GrabWouldDownload  GrabDecision = "would_download"
	GrabAmbiguous      GrabDecision = "ambiguous"
	GrabNoMatch        GrabDecision = "no_match"
)

// MaxGrabCandidates is the number of groups a GrabResult lists.
const MaxGrabCandidates = 5

// grabAddReserve is the part of a Grab's deadline kept for resolving and
// adding the release after the search.
const grabAddReserve = 8 * time.Second

// Choice is a group with the release Grab would take from it; Release is
// nil when the group has none. Recommended is set when Release is the
// group's recommended release.
type Choice struct {
	Group       release.Group
	Release     *release.Release
	Recommended bool
}

// GrabResult is the outcome of Grab.
type GrabResult struct {
	Decision GrabDecision
	Reason   string
	// ID and Name identify the download for GrabDownloaded,
	// GrabAlreadyPresent and GrabWouldDownload. ID is empty for a release
	// whose info-hash is not known before it is added.
	ID   torrent.ID
	Name string
	// Chosen is the release decided on, also when the decision is
	// GrabAmbiguous; nil for GrabNoMatch.
	Chosen *Choice
	// Candidates are the first groups in rank order with their picks.
	Candidates  []Choice
	OtherTitles []string
	Search      SearchResult
}

// Grab searches for query with a search of kind, as SearchAll does, and
// downloads the result when the match is obvious by the rules of
// release.DecideGrab in mode. With dryRun it decides without downloading.
func (s *Service) Grab(ctx context.Context, query string, kind config.SearchKind, mode release.GrabMode, dryRun bool) (GrabResult, error) {
	if mode == "" {
		mode = release.GrabStrict
	}
	if mode != release.GrabStrict && mode != release.GrabBest {
		return GrabResult{}, invalid(`mode must be "strict" or "best"`)
	}
	searchCtx := ctx
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) > 2*grabAddReserve {
		var cancel context.CancelFunc
		searchCtx, cancel = context.WithDeadline(ctx, deadline.Add(-grabAddReserve))
		defer cancel()
	}
	sr, err := s.SearchAll(searchCtx, query, kind)
	if err != nil {
		return GrabResult{}, err
	}
	d := release.DecideGrab(sr.Query, sr.Kind, sr.OtherTitles, sr.Groups, mode, s.interp.Eligible)
	out := GrabResult{Reason: d.Reason, OtherTitles: sr.OtherTitles, Search: sr}
	for i := range sr.Groups[:min(len(sr.Groups), MaxGrabCandidates)] {
		g := &sr.Groups[i]
		c := Choice{Group: *g}
		recommended := release.GrabPick(sr.Query, g, release.GrabBest, nil)
		if r := release.GrabPick(sr.Query, g, mode, s.interp.Eligible); r >= 0 {
			rel := g.Releases[r]
			c.Release, c.Recommended = &rel, r == recommended
		}
		out.Candidates = append(out.Candidates, c)
	}
	if d.Group >= 0 {
		g := sr.Groups[d.Group]
		r := g.Releases[d.Release]
		out.Chosen = &Choice{Group: g, Release: &r, Recommended: d.Recommended}
		out.ID, out.Name = torrent.ID(r.InfoHash), r.Title
	}
	switch d.Outcome {
	case release.GrabNoMatch:
		out.Decision = GrabNoMatch
		return out, nil
	case release.GrabAmbiguous:
		out.Decision = GrabAmbiguous
		out.ID, out.Name = "", ""
		return out, nil
	case release.GrabMatch:
	}
	g, r := out.Chosen.Group, *out.Chosen.Release
	if r.InfoHash != "" && s.present()[torrent.ID(r.InfoHash)] {
		out.Decision = GrabAlreadyPresent
		return out, nil
	}
	if dryRun {
		out.Decision = GrabWouldDownload
		return out, nil
	}
	id, err := s.AddRelease(ctx, sr.Query, g, r)
	var present *AlreadyPresentError
	switch {
	case errors.As(err, &present):
		out.Decision, out.ID = GrabAlreadyPresent, present.ID
		return out, nil
	case err != nil:
		return out, err
	}
	out.Decision, out.ID = GrabDownloaded, id
	if st, ok := s.Download(id); ok {
		out.Name = st.Name
	}
	return out, nil
}
