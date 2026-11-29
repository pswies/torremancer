package release

import (
	"strings"
	"testing"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/indexer"
)

func movie(title string, year, seeders int) Group {
	return Group{
		Key: "movie|" + NormaliseTitle(title), Kind: KindMovie, Title: title, Year: year, Best: 0,
		Releases: []Release{{Title: title + " 1080p", Seeders: seeders}},
	}
}

func episode(season, ep, seeders int) Group {
	return Group{
		Kind: KindEpisode, Title: "Show", Season: season, Episode: ep, Best: 0,
		Releases: []Release{{Title: "Show", Seeders: seeders}},
	}
}

func seasonPack(title string, season, seeders int) Group {
	return Group{
		Kind: KindSeasonPack, Title: title, Season: season, Best: 0,
		Releases: []Release{{Title: title, Seeders: seeders}},
	}
}

func withoutPick(g Group) Group {
	g.Best = -1
	return g
}

func allEligible(*Release) bool { return true }

func other(releases ...Release) Group {
	return Group{Key: OtherKey, Kind: KindOther, Title: OtherTitle, Best: -1, Releases: releases}
}

func TestDecideGrab(t *testing.T) {
	tests := []struct {
		name         string
		query        string
		alternatives []string
		groups       []Group
		mode         GrabMode
		want         GrabOutcome
		group        int
		reason       string
	}{
		{"nothing found", "sintel", nil, nil, GrabStrict, GrabNoMatch, -1, "quality rules"},
		{"no group with a pick", "sintel", nil, []Group{withoutPick(movie("Sintel", 2010, 50))}, GrabBest, GrabNoMatch, -1, "quality rules"},
		{"one clear match", "sintel", nil, []Group{movie("Sintel", 2010, 50)}, GrabStrict, GrabMatch, 0, "one clear match"},
		{
			"rule 1: matched through another title", "noc żywych trupów",
			[]string{"Night of the Living Dead"},
			[]Group{movie("Night of the Living Dead", 1968, 40)},
			GrabStrict, GrabMatch, 0, "one clear match",
		},
		{
			"rule 1: title only shares words", "sintel", nil,
			[]Group{movie("Sintel The Making Of", 2010, 50)},
			GrabStrict, GrabAmbiguous, 0, "does not have the title",
		},
		{
			"rule 1: normalisation ignores case and marks", "NOC ŻYWYCH TRUPÓW", nil,
			[]Group{movie("Noc zywych trupow", 1968, 40)},
			GrabStrict, GrabMatch, 0, "",
		},
		{
			"best mode skips rule 1", "sintel", nil,
			[]Group{movie("Sintel The Making Of", 2010, 1)},
			GrabBest, GrabMatch, 0, "recommended release",
		},
		{
			"candidate is the first group with a pick", "sintel", nil,
			[]Group{withoutPick(movie("Sintel", 2010, 50)), movie("Sintel", 2012, 50)},
			GrabBest, GrabMatch, 1, "",
		},
		{
			"rule 2: wrong year", "sintel 2012", nil,
			[]Group{movie("Sintel", 2010, 50)},
			GrabStrict, GrabAmbiguous, 0, "year 2012",
		},
		{
			"rule 2: the year asked for", "sintel 2010", nil,
			[]Group{movie("Sintel", 2010, 50), movie("Sintel", 2005, 50)},
			GrabStrict, GrabMatch, 0, "",
		},
		{
			"rule 2: episode asked for", "show s01e02", nil,
			[]Group{episode(1, 2, 30), episode(1, 3, 30)},
			GrabStrict, GrabMatch, 0, "",
		},
		{
			"rule 2: another episode", "show s01e02", nil,
			[]Group{episode(1, 3, 30)},
			GrabStrict, GrabAmbiguous, 0, "season 1, episode 2",
		},
		{
			"rule 2: a season query wants the season pack", "show s02", nil,
			[]Group{seasonPack("Show", 2, 30), episode(2, 1, 90)},
			GrabStrict, GrabMatch, 0, "",
		},
		{
			"rule 2: a season query does not take an episode", "show s02", nil,
			[]Group{episode(2, 1, 90)},
			GrabStrict, GrabAmbiguous, 0, "season 2",
		},
		{
			"rule 3: same title, two years", "sintel", nil,
			[]Group{movie("Sintel", 2010, 50), movie("Sintel", 2012, 5)},
			GrabStrict, GrabAmbiguous, 0, "Sintel (2010) and Sintel (2012)",
		},
		{
			"rule 3: a rival without a pick still counts", "sintel", nil,
			[]Group{movie("Sintel", 2010, 50), withoutPick(movie("Sintel", 2012, 5))},
			GrabStrict, GrabAmbiguous, 0, "more than one title",
		},
		{
			"rule 3: a bare show title with several seasons", "show", nil,
			[]Group{seasonPack("Show", 1, 30), seasonPack("Show", 2, 30)},
			GrabStrict, GrabAmbiguous, 0, "Show season 1 and Show season 2",
		},
		{
			"rule 3: groups of other titles are no rivals", "sintel", nil,
			[]Group{movie("Sintel", 2010, 50), movie("Sintel The Making Of", 2010, 50)},
			GrabStrict, GrabMatch, 0, "",
		},
		{
			"best mode ignores rivals", "sintel", nil,
			[]Group{movie("Sintel", 2010, 50), movie("Sintel", 2012, 5)},
			GrabBest, GrabMatch, 0, "",
		},
		{
			"rule 4: unknown seeders count as too few", "sintel", nil,
			[]Group{movie("Sintel", 2010, -1)},
			GrabStrict, GrabAmbiguous, 0, "no release of the best match has at least 5 seeders",
		},
		{
			"rule 5: other results without an exact name are no match", "ubuntu desktop", nil,
			[]Group{other(Release{Title: "ubuntu-24.04-desktop-amd64.iso", Seeders: 900})},
			GrabStrict, GrabNoMatch, -1, "",
		},
		{
			"rule 5: other results with the exact name", "ubuntu 24.04 desktop amd64 iso", nil,
			[]Group{other(
				Release{Title: "ubuntu-24.04-desktop-amd64.iso (cam)", Seeders: 900},
				Release{Title: "ubuntu-24.04-desktop-amd64.iso", Seeders: 900},
			)},
			GrabStrict, GrabMatch, 0, "one clear match",
		},
		{
			"rule 5: an exact name with a warning flag is no pick", "ubuntu 24.04 desktop amd64 iso", nil,
			[]Group{other(Release{Title: "ubuntu-24.04-desktop-amd64.iso", Seeders: 900, Flags: []Flag{FlagSuspicious}})},
			GrabStrict, GrabNoMatch, -1, "",
		},
		{
			"rule 5: a movie group of the title rivals the other results", "ubuntu 24.04 desktop amd64 iso", nil,
			[]Group{withoutPick(movie("ubuntu 24.04 desktop amd64 iso", 0, 3)), other(Release{Title: "ubuntu-24.04-desktop-amd64.iso", Seeders: 900})},
			GrabStrict, GrabAmbiguous, 1, "more than one title",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DecideGrab(tt.query, config.SearchAll, tt.alternatives, tt.groups, tt.mode, allEligible)
			if got.Outcome != tt.want || got.Group != tt.group {
				t.Fatalf("decision = %+v, want %s on group %d", got, tt.want, tt.group)
			}
			if !strings.Contains(got.Reason, tt.reason) {
				t.Errorf("reason %q does not contain %q", got.Reason, tt.reason)
			}
			if tt.group >= 0 && got.Release < 0 {
				t.Errorf("release index %d", got.Release)
			}
		})
	}
}

func TestDecideGrabPicksTheExactOtherRelease(t *testing.T) {
	g := other(
		Release{Title: "ubuntu-24.04-server.iso", Seeders: 100},
		Release{Title: "ubuntu-24.04-desktop-amd64.iso", Seeders: 50},
	)
	got := DecideGrab("ubuntu-24.04-desktop-amd64.iso", config.SearchAll, nil, []Group{g}, GrabStrict, allEligible)
	if got.Outcome != GrabMatch || got.Release != 1 {
		t.Errorf("decision = %+v", got)
	}
}

func TestDecideGrabWithInterpret(t *testing.T) {
	best := row("Sintel.2010.1080p.BluRay.x264-GRP", 1.2, 80)
	results := []indexer.Result{best, row("Sintel.2010.720p.WEB-DL.x264-GRP", 0.7, 20), row("Sintel.2010.Making.Of.1080p", 0.3, 9)}
	in := defaultInterpreter()
	groups := in.Interpret("sintel 2010", config.SearchAll, nil, results).Groups
	got := DecideGrab("sintel 2010", config.SearchAll, nil, groups, GrabStrict, in.Eligible)
	if got.Outcome != GrabMatch {
		t.Fatalf("decision = %+v", got)
	}
	if r := groups[got.Group].Releases[got.Release]; r.InfoHash != best.InfoHash {
		t.Errorf("picked %s", r.Title)
	}
}

// ranked builds a movie group of releases ranked as given, the first
// recommended.
func ranked(rs ...Release) []Group {
	g := movie("Sintel", 2010, 0)
	g.Releases = rs
	return []Group{g}
}

func TestStrictPicksTheBestReleaseWithEnoughSeeders(t *testing.T) {
	withinCap := func(r *Release) bool { return r.Size <= 8*gib }
	tests := []struct {
		name     string
		groups   []Group
		eligible func(*Release) bool
		want     GrabOutcome
		release  int
		best     bool
		reason   string
	}{
		{"the recommended release qualifies", ranked(
			Release{Title: "a", Seeders: 9}, Release{Title: "b", Seeders: 90},
		), allEligible, GrabMatch, 0, true, "one clear match"},
		{"the recommended release has too few seeders", ranked(
			Release{Title: "a", Seeders: 1}, Release{Title: "b", Seeders: 57},
		), allEligible, GrabMatch, 1, false, "one clear match; the recommended release has 1 seeder, so the next best with enough seeders was chosen"},
		{"a flagged release is passed over", ranked(
			Release{Title: "a", Seeders: 2}, Release{Title: "b", Seeders: 80, Flags: []Flag{FlagDubbed}}, Release{Title: "c", Seeders: 6},
		), allEligible, GrabMatch, 2, false, "has 2 seeders"},
		{"a release failing the quality rules is passed over", ranked(
			Release{Title: "a", Seeders: 3}, Release{Title: "b", Seeders: 80, Size: 20 * gib}, Release{Title: "c", Seeders: 6, Size: gib},
		), withinCap, GrabMatch, 2, false, "has 3 seeders"},
		{"a recommended release with a warning is passed over", ranked(
			Release{Title: "a", Seeders: 50, Flags: []Flag{Flag3D}}, Release{Title: "b", Seeders: 6},
		), allEligible, GrabMatch, 1, false, "is flagged 3d"},
		{"no release qualifies", ranked(
			Release{Title: "a", Seeders: 4}, Release{Title: "b", Seeders: -1}, Release{Title: "c", Seeders: 70, Flags: []Flag{FlagCam}},
		), allEligible, GrabAmbiguous, 0, true, "no release of the best match has at least 5 seeders"},
		{"an unknown count is not enough", ranked(
			Release{Title: "a", Seeders: -1}, Release{Title: "b", Seeders: -1},
		), allEligible, GrabAmbiguous, 0, true, "at least 5 seeders"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DecideGrab("sintel", config.SearchAll, nil, tt.groups, GrabStrict, tt.eligible)
			if got.Outcome != tt.want || got.Release != tt.release || got.Recommended != tt.best || !strings.Contains(got.Reason, tt.reason) {
				t.Errorf("decision = %+v, want %s release %d recommended %v reason %q", got, tt.want, tt.release, tt.best, tt.reason)
			}
			best := DecideGrab("sintel", config.SearchAll, nil, tt.groups, GrabBest, tt.eligible)
			if best.Outcome != GrabMatch || best.Release != 0 || !best.Recommended {
				t.Errorf("best mode = %+v, want the recommended release", best)
			}
		})
	}
}

func TestEligibleIsTheRecommendedReleaseRule(t *testing.T) {
	in := defaultInterpreter()
	for _, tt := range []struct {
		r    Release
		want bool
	}{
		{Release{Seeders: 3, Size: gib}, true},
		{Release{Seeders: -1}, true},
		{Release{Seeders: 0}, false},
		{Release{Seeders: 9, Flags: []Flag{FlagSuspicious}}, false},
		{Release{Seeders: 9, Size: 9 * gib}, false},
	} {
		if got := in.Eligible(&tt.r); got != tt.want {
			t.Errorf("Eligible(%+v) = %v", tt.r, got)
		}
	}
}
