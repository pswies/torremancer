package subtitles

import (
	"testing"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/release"
)

func testMatcher(req Request, hi string) *matcher {
	return &matcher{
		req:             req,
		hearingImpaired: hi,
		providerOrder:   map[string]int{"a": 0, "b": 1},
		parse:           ParseName,
	}
}

func refs(cands []Candidate) []string {
	out := make([]string, len(cands))
	for i := range cands {
		out[i] = cands[i].Ref
	}
	return out
}

func TestRankMovie(t *testing.T) {
	req := Request{
		Kind: release.KindMovie, Title: "Sintel", Year: 2010,
		ReleaseGroup: "GRP", Source: config.SourceBluRay, Resolution: "1080p",
	}
	tests := []struct {
		name  string
		hi    string
		cands []Candidate
		want  []string
	}{
		{
			name: "hash match outranks a perfect name match",
			cands: []Candidate{
				{ProviderID: "a", Ref: "name", ReleaseName: "Sintel.2010.1080p.BluRay.x264-GRP", Rating: 10, Downloads: 100000},
				{ProviderID: "b", Ref: "hash", ReleaseName: "something else", HashMatch: true},
			},
			want: []string{"hash", "name"},
		},
		{
			name: "group, then source, then resolution",
			cands: []Candidate{
				{ProviderID: "a", Ref: "res", ReleaseName: "Sintel.2010.1080p.WEB-DL-XYZ"},
				{ProviderID: "a", Ref: "src", ReleaseName: "Sintel.2010.720p.BluRay-XYZ"},
				{ProviderID: "a", Ref: "grp", ReleaseName: "Sintel.2010.720p.WEB-DL-GRP"},
				{ProviderID: "a", Ref: "none", ReleaseName: "Sintel.2010.DVDRip-XYZ"},
			},
			want: []string{"grp", "src", "res", "none"},
		},
		{
			name: "wrong year ranks last",
			cands: []Candidate{
				{ProviderID: "a", Ref: "remake", ReleaseName: "Sintel.2024.1080p.BluRay-GRP", Rating: 10},
				{ProviderID: "a", Ref: "plain", ReleaseName: "Sintel"},
			},
			want: []string{"plain", "remake"},
		},
		{
			name: "provider year counts",
			cands: []Candidate{
				{ProviderID: "a", Ref: "remake", ReleaseName: "Sintel.1080p.BluRay-GRP", Year: 2024},
				{ProviderID: "a", Ref: "plain", ReleaseName: "Sintel", Year: 2010},
			},
			want: []string{"plain", "remake"},
		},
		{
			name: "rating and downloads break ties",
			cands: []Candidate{
				{ProviderID: "a", Ref: "low", ReleaseName: "Sintel", Rating: 2, Downloads: 10},
				{ProviderID: "a", Ref: "high", ReleaseName: "Sintel", Rating: 9, Downloads: 5000},
			},
			want: []string{"high", "low"},
		},
		{
			name: "hearing impaired avoided",
			hi:   config.HearingImpairedAvoid,
			cands: []Candidate{
				{ProviderID: "a", Ref: "hi", ReleaseName: "Sintel", HearingImpaired: true, Downloads: 1000},
				{ProviderID: "a", Ref: "plain", ReleaseName: "Sintel"},
			},
			want: []string{"plain", "hi"},
		},
		{
			name: "hearing impaired allowed: downloads decide",
			hi:   config.HearingImpairedAllow,
			cands: []Candidate{
				{ProviderID: "a", Ref: "plain", ReleaseName: "Sintel"},
				{ProviderID: "a", Ref: "hi", ReleaseName: "Sintel", HearingImpaired: true, Downloads: 1000},
			},
			want: []string{"hi", "plain"},
		},
		{
			name: "hearing impaired preferred",
			hi:   config.HearingImpairedPrefer,
			cands: []Candidate{
				{ProviderID: "a", Ref: "plain", ReleaseName: "Sintel", Downloads: 1000},
				{ProviderID: "a", Ref: "hi", ReleaseName: "Sintel", HearingImpaired: true},
			},
			want: []string{"hi", "plain"},
		},
		{
			name: "machine translation penalised",
			cands: []Candidate{
				{ProviderID: "a", Ref: "mt", ReleaseName: "Sintel.2010.1080p.BluRay-GRP", MachineTranslated: true},
				{ProviderID: "a", Ref: "human", ReleaseName: "Sintel.2010.1080p.BluRay-XYZ"},
			},
			want: []string{"human", "mt"},
		},
		{
			name: "best of several release names",
			cands: []Candidate{
				{ProviderID: "a", Ref: "multi", ReleaseName: "Sintel.2010.DVDRip-XYZ" + ReleaseNameSeparator + "Sintel.2010.1080p.BluRay-GRP"},
				{ProviderID: "a", Ref: "single", ReleaseName: "Sintel.2010.1080p.BluRay-XYZ"},
			},
			want: []string{"multi", "single"},
		},
		{
			name: "ties keep provider order then name",
			cands: []Candidate{
				{ProviderID: "b", Ref: "b1", ReleaseName: "Sintel"},
				{ProviderID: "a", Ref: "a2", ReleaseName: "Sintel B"},
				{ProviderID: "a", Ref: "a1", ReleaseName: "Sintel A"},
			},
			want: []string{"a1", "a2", "b1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hi := tt.hi
			if hi == "" {
				hi = config.HearingImpairedAvoid
			}
			got := testMatcher(req, hi).rank(tt.cands)
			if g := refs(got); !equalStrings(g, tt.want) {
				t.Errorf("order = %v, want %v", g, tt.want)
			}
		})
	}
}

func TestRankEpisode(t *testing.T) {
	req := Request{Kind: release.KindEpisode, Title: "Show", Season: 2, Episode: 5, ReleaseGroup: "NTb"}
	cands := []Candidate{
		{ProviderID: "a", Ref: "wrong-episode", ReleaseName: "Show.S02E06.720p-NTb", Rating: 10},
		{ProviderID: "a", Ref: "wrong-season", ReleaseName: "Show.S01E05-NTb"},
		{ProviderID: "a", Ref: "provider-episode", ReleaseName: "Show NTb", Season: 2, Episode: 5},
		{ProviderID: "a", Ref: "right", ReleaseName: "Show.S02E05.WEB-DL-XYZ"},
		{ProviderID: "a", Ref: "provider-says-other", ReleaseName: "Show.S02E05-NTb", Episode: 7},
		{ProviderID: "a", Ref: "hash", ReleaseName: "Show.S02E09", HashMatch: true},
	}
	got := testMatcher(req, config.HearingImpairedAvoid).rank(cands)
	order := refs(got)
	want := []string{"hash", "provider-episode", "right"}
	if !equalStrings(order[:3], want) {
		t.Fatalf("order = %v, want prefix %v", order, want)
	}
	for _, c := range got {
		eligible := c.Ref == "hash" || c.Ref == "provider-episode" || c.Ref == "right"
		if Eligible(c) != eligible {
			t.Errorf("%s: Eligible = %v, want %v (score %v)", c.Ref, Eligible(c), eligible, c.Score)
		}
	}
}

func TestRankMovieRejectsEpisodes(t *testing.T) {
	req := Request{Kind: release.KindMovie, Title: "Sintel"}
	got := testMatcher(req, config.HearingImpairedAllow).rank([]Candidate{
		{ProviderID: "a", Ref: "episode", ReleaseName: "Sintel.S01E01"},
	})
	if Eligible(got[0]) {
		t.Error("an episode subtitle must not be chosen for a movie")
	}
}

func TestRankEditions(t *testing.T) {
	m := testMatcher(Request{Kind: release.KindMovie, Year: 2004}, config.HearingImpairedAllow)
	m.edition = "extended"
	got := m.rank([]Candidate{
		{ProviderID: "a", Ref: "theatrical", ReleaseName: "Movie.2004.Theatrical"},
		{ProviderID: "a", Ref: "plain", ReleaseName: "Movie.2004"},
		{ProviderID: "a", Ref: "extended", ReleaseName: "Movie.2004.Extended"},
	})
	if g := refs(got); !equalStrings(g, []string{"extended", "plain", "theatrical"}) {
		t.Errorf("order = %v", g)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
