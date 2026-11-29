package release

import (
	"crypto/sha1" //nolint:gosec // info-hashes are SHA-1 by definition
	"encoding/base32"
	"encoding/hex"
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/indexer"
)

const gib = 1_000_000_000

// row builds an indexer result whose info-hash derives from its name, so
// different names never collide.
func row(name string, size float64, seeders int) indexer.Result {
	return indexer.Result{
		IndexerID: "test",
		Title:     name,
		InfoHash:  hashOf(name),
		Size:      int64(size * gib),
		Seeders:   seeders,
		Leechers:  -1,
		Category:  indexer.CategoryOther,
	}
}

func hashOf(s string) string {
	sum := sha1.Sum([]byte(s)) //nolint:gosec // test identity, not security
	return hex.EncodeToString(sum[:])
}

func defaultInterpreter() *RuleInterpreter {
	return New(config.Default().Quality)
}

func findGroup(t *testing.T, in Interpretation, key string) Group {
	t.Helper()
	for _, g := range in.Groups {
		if g.Key == key {
			return g
		}
	}
	t.Fatalf("no group %q in %v", key, groupKeys(in))
	return Group{}
}

func groupKeys(in Interpretation) []string {
	keys := make([]string, len(in.Groups))
	for i, g := range in.Groups {
		keys[i] = g.Key
	}
	return keys
}

func releaseTitles(g Group) []string {
	titles := make([]string, len(g.Releases))
	for i := range g.Releases {
		titles[i] = g.Releases[i].Title
	}
	return titles
}

func bestTitle(g Group) string {
	if g.Best < 0 {
		return ""
	}
	return g.Releases[g.Best].Title
}

func TestDedupe(t *testing.T) {
	const hexHash = "c9e15763f722f23e98a29decdfae341b98d53056"
	raw, _ := hex.DecodeString(hexHash)
	b32 := base32.StdEncoding.EncodeToString(raw)
	name := "Sintel.2010.1080p.BluRay.x264-OFT"

	rows := []indexer.Result{
		{IndexerID: "a", Title: name, InfoHash: hexHash, Size: 1_200_000_000, Seeders: 40, Leechers: -1},
		{IndexerID: "b", Title: "Sintel 2010 1080p", InfoHash: strings.ToUpper(hexHash), Size: 1_190_000_000, Seeders: -1, Leechers: 7},
		{IndexerID: "c", Title: name, InfoHash: b32, Seeders: 55, Leechers: 3, Trusted: true},
		{IndexerID: "d", Title: name, Magnet: "magnet:?xt=urn:btih:" + b32 + "&dn=Sintel", Seeders: 12, Leechers: 2},
		{IndexerID: "e", Title: name, TorrentURL: "https://e.example/sintel.torrent", Seeders: 3, Leechers: -1},
		{IndexerID: "f", Title: name, TorrentURL: "https://e.example/sintel.torrent", Seeders: -1, Leechers: -1},
		{IndexerID: "g", Title: name, DetailsURL: "https://g.example/t/1", Seeders: -1, Leechers: -1},
	}
	in := defaultInterpreter().Interpret("sintel", config.SearchAll, nil, rows)
	g := findGroup(t, in, "movie|sintel|2010")
	if len(g.Releases) != 3 {
		t.Fatalf("got %d releases, want 3 (hash, torrent URL, details URL): %v", len(g.Releases), releaseTitles(g))
	}
	var hashed, byURL, byDetails *Release
	for i := range g.Releases {
		r := &g.Releases[i]
		switch {
		case r.InfoHash != "":
			hashed = r
		case len(r.Sources) == 2:
			byURL = r
		default:
			byDetails = r
		}
	}
	if hashed == nil || byURL == nil || byDetails == nil {
		t.Fatalf("unexpected merge: %+v", g.Releases)
	}
	if hashed.InfoHash != hexHash {
		t.Errorf("InfoHash = %q, want %q", hashed.InfoHash, hexHash)
	}
	if got := len(hashed.Sources); got != 4 {
		t.Errorf("hashed release has %d sources, want 4", got)
	}
	if ids := []string{hashed.Sources[0].IndexerID, hashed.Sources[3].IndexerID}; ids[0] != "a" || ids[1] != "d" {
		t.Errorf("sources not sorted by indexer: %v", ids)
	}
	if hashed.Seeders != 55 || hashed.Leechers != 7 || hashed.Size != 1_200_000_000 {
		t.Errorf("merged counts = S%d L%d size %d, want S55 L7 size 1200000000", hashed.Seeders, hashed.Leechers, hashed.Size)
	}
	if !hashed.HasFlag(FlagTrusted) {
		t.Error("merged release lost the trusted flag of one source")
	}
	if hashed.Title != name {
		t.Errorf("Title = %q, want the longest name %q", hashed.Title, name)
	}
	if byURL.Seeders != 3 || byURL.Leechers != -1 {
		t.Errorf("unknown counts must not win: S%d L%d", byURL.Seeders, byURL.Leechers)
	}
	if byDetails.Seeders != -1 || byDetails.HasFlag(FlagNoSeeders) {
		t.Errorf("all-unknown seeders = %d flags %v, want -1 without no-seeders", byDetails.Seeders, byDetails.Flags)
	}
}

func TestGroupingMoviesAndRemakes(t *testing.T) {
	rows := []indexer.Result{
		row("The.Lighthouse.Keeper.1999.1080p.BluRay.x264-AMIABLE", 8, 50),
		row("The.Lighthouse.Keeper.1999.720p.BluRay.x264-SiNNERS", 4, 30),
		row("The.Lighthouse.Keeper.2023.1080p.WEB-DL.DDP5.1.H.264-CMRG", 5, 900),
		row("The Lighthouse Keeper 2023 720p WEBRip x264", 1.2, 300),
		row("The.Lighthouse.Keeper.1080p.BluRay.x264-GRP", 7, 20),
	}
	in := defaultInterpreter().Interpret("the lighthouse keeper", config.SearchAll, nil, rows)
	want := []string{"movie|the lighthouse keeper|2023", "movie|the lighthouse keeper|1999", "movie|the lighthouse keeper|0"}
	if got := groupKeys(in); !slices.Equal(got, want) {
		t.Fatalf("groups = %v, want %v (no year holds two thirds: the year-less release stays apart)", got, want)
	}
	for _, g := range in.Groups {
		if g.Kind != KindMovie || g.Title != "The Lighthouse Keeper" {
			t.Errorf("group %q: kind %v title %q", g.Key, g.Kind, g.Title)
		}
	}
	if g := findGroup(t, in, "movie|the lighthouse keeper|1999"); g.Year != 1999 {
		t.Errorf("Year = %d, want 1999", g.Year)
	}

	tests := []struct {
		name string
		rows []indexer.Result
		want []string
	}{
		{
			name: "one year",
			rows: rows[2:],
			want: []string{"movie|the lighthouse keeper|2023"},
		},
		{
			name: "two thirds",
			rows: rows[1:],
			want: []string{"movie|the lighthouse keeper|2023", "movie|the lighthouse keeper|1999"},
		},
		{
			name: "three quarters",
			rows: append(slices.Clone(rows[1:]), row("The.Lighthouse.Keeper.2023.2160p.WEB-DL.x265-GRP", 15, 10)),
			want: []string{"movie|the lighthouse keeper|2023", "movie|the lighthouse keeper|1999"},
		},
		{
			name: "half",
			rows: append(slices.Clone(rows),
				row("The.Lighthouse.Keeper.1999.DVDRip.XviD-GRP", 0.7, 3),
				row("The.Lighthouse.Keeper.2023.2160p.WEB-DL.x265-GRP", 15, 10)),
			want: []string{"movie|the lighthouse keeper|2023", "movie|the lighthouse keeper|1999", "movie|the lighthouse keeper|0"},
		},
	}
	for _, tt := range tests {
		in := defaultInterpreter().Interpret("the lighthouse keeper", config.SearchAll, nil, tt.rows)
		if got := groupKeys(in); !slices.Equal(got, tt.want) {
			t.Errorf("%s: groups = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestGroupingTitleNormalisation(t *testing.T) {
	rows := []indexer.Result{
		row("Häxan.1922.1080p.BluRay.x264-CiNEFiLE", 6, 10),
		row("Haxan 1922 720p BluRay x264", 2, 10),
		row("HAXAN.1922.1080P.WEB.H264-GRP", 4, 10),
		row("haxan 1922 480p", 0.7, 10),
		row("Mr. & Mrs. Fox 2005 720p BluRay x264", 2, 10),
		row("Mr and Mrs Fox 2005 1080p WEB-DL", 4, 10),
		row("Gulliver's Travels 1939 1080p BluRay", 6, 10),
		row("Gullivers Travels 1939 720p WEB", 2, 10),
	}
	in := defaultInterpreter().Interpret("", config.SearchAll, nil, rows)
	for key, want := range map[string]struct {
		title string
		n     int
	}{
		"movie|haxan|1922":             {"Häxan", 4},
		"movie|mr and mrs fox|2005":    {"Mr and Mrs Fox", 2},
		"movie|gullivers travels|1939": {"Gulliver's Travels", 2},
	} {
		g := findGroup(t, in, key)
		if len(g.Releases) != want.n {
			t.Errorf("%s: %d releases, want %d", key, len(g.Releases), want.n)
		}
		if g.Title != want.title {
			t.Errorf("%s: Title = %q, want %q", key, g.Title, want.title)
		}
	}
}

func TestDisplayTitle(t *testing.T) {
	tests := []struct {
		in   []string
		want string
	}{
		{[]string{"night harbor", "NIGHT HARBOR", "Night Harbor"}, "Night Harbor"},
		{[]string{"Night Harbour", "Night Harbor", "Night Harbor"}, "Night Harbor"},
		{[]string{"night harbor", "night harbor", "Night harbor"}, "Night harbor"},
		{[]string{"1903", "1903"}, "1903"},
		{[]string{"C0SM0S", "c0sm0s", "c0sm0s"}, "c0sm0s"},
	}
	for _, tt := range tests {
		if got := displayTitle(tt.in); got != tt.want {
			t.Errorf("displayTitle(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestGroupingTV(t *testing.T) {
	rows := []indexer.Result{
		row("The.Quiet.Valley.S02E05.1080p.WEB.h264-GOSSIP", 2.5, 400),
		row("The.Quiet.Valley.S02E05.720p.HDTV.x264-SYNCOPY", 0.9, 100),
		row("The Quiet Valley 2x05 HDTV x264", 0.4, 10),
		row("The.Quiet.Valley.S02E05E06.720p.HDTV.x264-SYNCOPY", 1.8, 30),
		row("The.Quiet.Valley.S02E06.1080p.WEB.h264-GOSSIP", 2.5, 300),
		row("The.Quiet.Valley.S02.1080p.WEB-DL.x265-GRP", 20, 80),
		row("The.Quiet.Valley.Season.2.Complete.720p.WEBRip.x264", 9, 40),
		row("The.Quiet.Valley.S01.1080p.WEB-DL.x265-GRP", 18, 60),
		row("The.Quiet.Valley.S01-S03.1080p.BluRay.x264-GRP", 90, 20),
		row("The.Quiet.Valley.2019.S02E04.1080p.WEB.h264-GRP", 2.4, 200),
		row("The.Late.Hour.2024.05.12.Guest.720p.WEB.h264-JEBAITED", 1.1, 50),
		row("Quiet.Valley.Cookbook.EPUB", 0, 5),
		row("Totally.Unrelated.S02E05.1080p.WEB.h264-GRP", 2, 999),
	}
	in := defaultInterpreter().Interpret("the quiet valley s02e05", config.SearchAll, nil, rows)
	want := []string{
		"episode|the quiet valley|2|5",
		"season|the quiet valley|2",
		"episode|the quiet valley|2|6",
		"episode|the quiet valley|2|4",
		"season|the quiet valley|1",
		OtherKey,
	}
	if got := groupKeys(in); !slices.Equal(got, want) {
		t.Fatalf("groups =\n%v\nwant\n%v", got, want)
	}
	ep := in.Groups[0]
	if ep.Kind != KindEpisode || ep.Season != 2 || ep.Episode != 5 || len(ep.Releases) != 4 {
		t.Errorf("episode group = %v S%dE%d with %d releases", ep.Kind, ep.Season, ep.Episode, len(ep.Releases))
	}
	pack := in.Groups[1]
	if pack.Kind != KindSeasonPack || pack.Season != 2 || pack.Episode != 0 || len(pack.Releases) != 2 {
		t.Errorf("pack group = %v S%dE%d with %d releases", pack.Kind, pack.Season, pack.Episode, len(pack.Releases))
	}
	if g := findGroup(t, in, "episode|the quiet valley|2|4"); g.Year != 2019 {
		t.Errorf("TV group year = %d, want 2019 from its release", g.Year)
	}
	other := in.Groups[len(in.Groups)-1]
	if other.Title != OtherTitle || other.Kind != KindOther || other.Best != -1 {
		t.Errorf("other group = %q %v best %d", other.Title, other.Kind, other.Best)
	}
	if got, want := releaseTitles(other), []string{"The.Quiet.Valley.S01-S03.1080p.BluRay.x264-GRP", "Quiet.Valley.Cookbook.EPUB"}; !slices.Equal(got, want) {
		t.Errorf("other releases = %v, want %v", got, want)
	}

	in = defaultInterpreter().Interpret("the late hour", config.SearchAll, nil, rows)
	g := findGroup(t, in, "episode|the late hour|2024-05-12")
	if g.Title != "The Late Hour 2024-05-12" || g.Kind != KindEpisode {
		t.Errorf("dated episode group = %q %v", g.Title, g.Kind)
	}
}

func TestGroupingAnime(t *testing.T) {
	rows := []indexer.Result{
		row("[SubsPlease] Frontier Mage - 12 (1080p) [ABCDEF12].mkv", 1.4, 900),
		row("[SubsPlease] Frontier Mage - 12 (720p) [12345678].mkv", 0.7, 400),
		row("[Erai-raws] Frontier Mage - 12 [1080p][Multiple Subtitle].mkv", 1.4, 200),
		row("[Judas] Frontier Mage (Season 1) [1080p][HEVC x265 10bit][Batch]", 9, 80),
		row("[SubsPlease] Frontier Mage - 01-12 (1080p) [Batch]", 16, 300),
	}
	in := defaultInterpreter().Interpret("frontier mage", config.SearchAll, nil, rows)
	want := []string{"episode|frontier mage|0|12", "season|frontier mage|1", OtherKey}
	if got := groupKeys(in); !slices.Equal(got, want) {
		t.Fatalf("groups = %v, want %v", got, want)
	}
	if n := len(in.Groups[0].Releases); n != 3 {
		t.Errorf("episode 12 has %d releases, want 3", n)
	}
}

func TestGroupFiltering(t *testing.T) {
	calendar := row("Night Harbor 2024 Calendar PDF", 0.01, 3)
	calendar.Category = indexer.CategoryBooks
	rows := []indexer.Result{
		row("Night.Harbor.2024.1080p.WEB-DL.DDP5.1.H.264-FLUX", 5, 100),
		row("Night.Harbor.1987.720p.BluRay.x264-SiNNERS", 3, 900),
		row("Harbor.Lights.2015.1080p.BluRay.x264-GRP", 6, 5000),
		row("The.Night.Shift.2010.720p.BluRay.x264-GRP", 3, 10000),
		row("The.Metropolis.Reborn.2030.1080p.WEB.h264-GRP", 4, 10),
		row("Ubuntu 24.04 LTS Desktop amd64 ISO", 5, 900),
		row("Night Harbor Original Soundtrack 2024 MP3 320kbps", 0.1, 7),
		calendar,
	}
	in := defaultInterpreter().Interpret("the night harbor", config.SearchAll, nil, rows)
	want := []string{
		"movie|night harbor|1987",
		"movie|night harbor|2024",
		"movie|the night shift|2010",
		"album|night harbor original soundtrack",
		"movie|harbor lights|2015",
		OtherKey,
	}
	if got := groupKeys(in); !slices.Equal(got, want) {
		t.Fatalf("groups =\n%v\nwant\n%v", got, want)
	}
	if got := releaseTitles(in.Groups[5]); !slices.Equal(got, []string{calendar.Title}) {
		t.Errorf("other releases = %v", got)
	}

	// A query year that matches puts that group first among equal titles.
	in = defaultInterpreter().Interpret("night harbor 2024", config.SearchAll, nil, rows)
	if in.Groups[0].Key != "movie|night harbor|2024" {
		t.Errorf("first group = %q, want the 2024 film", in.Groups[0].Key)
	}

	// A lone year-like number is a title: only names with that word match.
	in = defaultInterpreter().Interpret("2024", config.SearchAll, nil, rows)
	if got := groupKeys(in); !slices.Equal(got, []string{OtherKey}) || len(in.Groups[0].Releases) != 1 {
		t.Errorf(`"2024" is a title: groups = %v`, got)
	}

	// An empty wanted title drops nothing.
	in = defaultInterpreter().Interpret("s01e01 1080p", config.SearchAll, nil, rows)
	n := 0
	for _, g := range in.Groups {
		n += len(g.Releases)
	}
	if n != len(rows) {
		t.Errorf("empty wanted title kept %d of %d releases", n, len(rows))
	}

	// Stop words alone match when the title has nothing else.
	in = defaultInterpreter().Interpret("the", config.SearchAll, nil, rows)
	if got := groupKeys(in); !slices.Equal(got, []string{"movie|the night shift|2010", "movie|the metropolis reborn|2030"}) {
		t.Errorf(`query "the": groups = %v`, got)
	}
}

func TestCategories(t *testing.T) {
	soundtrack := row("Night.Harbor.2024.1080p.WEB.h264-GRP", 0.2, 10)
	soundtrack.Category = indexer.CategoryMusic
	mislabelled := row("Night.Harbor.2024.WEB-DLRip", 1.5, 10)
	mislabelled.Category = indexer.CategoryMovies
	in := defaultInterpreter().Interpret("night harbor", config.SearchAll, nil, []indexer.Result{soundtrack, mislabelled})
	if got := releaseTitles(findGroup(t, in, "movie|night harbor|2024")); !slices.Equal(got, []string{mislabelled.Title}) {
		t.Errorf("movie releases = %v", got)
	}
	if got := releaseTitles(findGroup(t, in, "album|night harbor")); !slices.Equal(got, []string{soundtrack.Title}) {
		t.Errorf("album releases = %v", got)
	}
	if len(in.Groups) != 2 {
		t.Errorf("groups = %v, want the film and the album", groupKeys(in))
	}
}

func TestScoreFormula(t *testing.T) {
	q := config.Default().Quality
	w := q.Weights
	r := row("Night.Harbor.2024.720p.WEB-DL.x265-GRP", 2, 99)
	r.Trusted = true
	in := New(q).Interpret("night harbor", config.SearchAll, nil, []indexer.Result{r})
	got := in.Groups[0].Releases[0].Score
	// 720p is the 2nd of 3 preferred resolutions.
	want := w.Resolution*2/3 + w.Sources[config.SourceWebDL] + w.Codec + w.Seeders*math.Log10(100) + w.Size + w.Trusted
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("score = %v, want %v", got, want)
	}

	r = row("Night.Harbor.2024.3D.GERMAN.DUBBED.1080p.BluRay.x264.exe", 0, 0)
	in = New(q).Interpret("night harbor", config.SearchAll, nil, []indexer.Result{r})
	rel := in.Groups[0].Releases[0]
	got = rel.Score
	want = w.Resolution + w.Sources[config.SourceBluRay] -
		w.Penalties.NoSeeders - w.Penalties.ThreeD - w.Penalties.Dubbed - w.Penalties.Suspicious
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("penalised score = %v, want %v", got, want)
	}
	wantFlags := []Flag{FlagSuspicious, FlagNoSeeders, Flag3D, FlagDubbed}
	if !slices.Equal(rel.Flags, wantFlags) {
		t.Errorf("flags = %v, want %v", rel.Flags, wantFlags)
	}

	// Unlisted resolution, unknown source and unknown seeders add nothing.
	r = row("Night Harbor 2024 1440p", 3, -1)
	in = New(q).Interpret("night harbor", config.SearchAll, nil, []indexer.Result{r})
	if s := in.Groups[0].Releases[0].Score; s != 0 {
		t.Errorf("score = %v, want 0", s)
	}
}

// preferenceRows is one film in the qualities a popular title is found in.
var preferenceRows = []indexer.Result{
	row("Night.Harbor.2024.1080p.WEB-DL.DDP5.1.H.264-FLUX", 6.5, 800),
	row("Night.Harbor.2024.1080p.WEB-DL.DDP5.1.H.265-FLUX", 3.2, 700),
	row("Night.Harbor.2024.2160p.WEB-DL.DDP5.1.HDR.H.265-FLUX", 18, 400),
	row("Night.Harbor.2024.720p.WEB-DL.x264-GRP", 1.4, 900),
	row("Night.Harbor.2024.1080p.BluRay.REMUX.AVC.DTS-HD.MA.5.1-FGT", 32, 120),
	row("Night.Harbor.2024.HDCAM.x264-SUNSCREEN", 1.1, 5000),
	row("Night.Harbor.2024.1080p.BluRay.x264-GRP.exe", 1.5, 3000),
}

func TestBestPickPreferences(t *testing.T) {
	tests := []struct {
		name   string
		query  string
		modify func(*config.Quality)
		best   string
		first  string
	}{
		{
			name:  "defaults prefer 1080p x265",
			query: "night harbor",
			best:  "Night.Harbor.2024.1080p.WEB-DL.DDP5.1.H.265-FLUX",
		},
		{
			name:   "prefer 2160p",
			query:  "night harbor",
			modify: func(q *config.Quality) { q.Resolutions = []string{"2160p", "1080p", "720p"}; q.MaxSizeGB = 0 },
			best:   "Night.Harbor.2024.2160p.WEB-DL.DDP5.1.HDR.H.265-FLUX",
		},
		{
			name:   "2160p preferred but over the size cap",
			query:  "night harbor",
			modify: func(q *config.Quality) { q.Resolutions = []string{"2160p", "1080p", "720p"} },
			first:  "Night.Harbor.2024.2160p.WEB-DL.DDP5.1.HDR.H.265-FLUX",
			best:   "Night.Harbor.2024.1080p.WEB-DL.DDP5.1.H.265-FLUX",
		},
		{
			name:   "prefer x264",
			query:  "night harbor",
			modify: func(q *config.Quality) { q.PreferCodec = "x264" },
			best:   "Night.Harbor.2024.1080p.WEB-DL.DDP5.1.H.264-FLUX",
		},
		{
			name:   "small size cap",
			query:  "night harbor",
			modify: func(q *config.Quality) { q.MaxSizeGB = 2 },
			best:   "Night.Harbor.2024.720p.WEB-DL.x264-GRP",
		},
		{
			name:  "query resolution overrides the order",
			query: "night harbor 720p",
			best:  "Night.Harbor.2024.720p.WEB-DL.x264-GRP",
		},
		{
			name:   "query codec overrides the preferred codec",
			query:  "night harbor x264",
			modify: func(q *config.Quality) { q.PreferCodec = "x265" },
			best:   "Night.Harbor.2024.1080p.WEB-DL.DDP5.1.H.264-FLUX",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := config.Default().Quality
			if tt.modify != nil {
				tt.modify(&q)
			}
			in := New(q).Interpret(tt.query, config.SearchAll, nil, preferenceRows)
			if len(in.Groups) != 1 {
				t.Fatalf("groups = %v", groupKeys(in))
			}
			g := in.Groups[0]
			if got := bestTitle(g); got != tt.best {
				t.Errorf("best = %q, want %q\nranking: %v", got, tt.best, releaseTitles(g))
			}
			if tt.first != "" && g.Releases[0].Title != tt.first {
				t.Errorf("first = %q, want %q", g.Releases[0].Title, tt.first)
			}
			for _, r := range g.Releases[len(g.Releases)-2:] {
				if !r.HasFlag(FlagSuspicious) && !r.HasFlag(FlagCam) {
					t.Errorf("%q ranks among the last two, want the cam and the suspicious release", r.Title)
				}
			}
		})
	}
}

func TestBestPickRules(t *testing.T) {
	tests := []struct {
		name string
		rows []indexer.Result
		best string
	}{
		{
			name: "cam is picked only without an alternative",
			rows: []indexer.Result{
				row("Night.Harbor.2024.HDCAM.x264-SUNSCREEN", 1.1, 5000),
				row("Night Harbor 2024 HDTS 720p x264-COLLECTiVE", 1.3, 900),
			},
			best: "Night Harbor 2024 HDTS 720p x264-COLLECTiVE",
		},
		{
			name: "a cam never beats a low-seeded clean release",
			rows: []indexer.Result{
				row("Night.Harbor.2024.HDCAM.x264-SUNSCREEN", 1.1, 5000),
				row("Night.Harbor.2024.480p.HDTV.x264", 0.5, 1),
			},
			best: "Night.Harbor.2024.480p.HDTV.x264",
		},
		{
			name: "suspicious is never picked",
			rows: []indexer.Result{
				row("Night.Harbor.2024.1080p.BluRay.x264-GRP.exe", 1.5, 3000),
				row("Night.Harbor.2024.1080p.WEB-DL.x264", 0.1, 3000),
			},
			best: "",
		},
		{
			name: "known zero seeders is not eligible",
			rows: []indexer.Result{
				row("Night.Harbor.2024.1080p.WEB-DL.x265-GRP", 3, 0),
				row("Night.Harbor.2024.720p.WEB-DL.x265-GRP", 1, 0),
			},
			best: "",
		},
		{
			name: "unknown seeders is eligible",
			rows: []indexer.Result{
				row("Night.Harbor.2024.1080p.WEB-DL.x265-GRP", 3, 0),
				row("Night.Harbor.2024.720p.WEB-DL.x265-GRP", 1, -1),
			},
			best: "Night.Harbor.2024.720p.WEB-DL.x265-GRP",
		},
		{
			name: "unknown size is within the cap",
			rows: []indexer.Result{
				row("Night.Harbor.2024.1080p.WEB-DL.x265-GRP", 0, 10),
				row("Night.Harbor.2024.2160p.WEB-DL.x265-GRP", 20, 500),
			},
			best: "Night.Harbor.2024.1080p.WEB-DL.x265-GRP",
		},
		{
			name: "everything over the cap",
			rows: []indexer.Result{
				row("Night.Harbor.2024.2160p.BluRay.REMUX-GRP", 60, 100),
			},
			best: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := defaultInterpreter().Interpret("night harbor", config.SearchAll, nil, tt.rows)
			if len(in.Groups) != 1 {
				t.Fatalf("groups = %v", groupKeys(in))
			}
			if got := bestTitle(in.Groups[0]); got != tt.best {
				t.Errorf("best = %q, want %q", got, tt.best)
			}
		})
	}
}

func TestSuspiciousSize(t *testing.T) {
	tests := []struct {
		name string
		size float64
		want bool
	}{
		{"Night.Harbor.2024.1080p.WEB-DL.x265-GRP", 0.29, true},
		{"Night.Harbor.2024.1080p.WEB-DL.x265-GRP", 0.31, false},
		{"Night.Harbor.2024.2160p.WEB-DL.x265-GRP", 0.9, true},
		{"Night.Harbor.2024.720p.WEB-DL.x265-GRP", 0.14, true},
		{"Night.Harbor.2024.480p.WEB-DL.x264-GRP", 0.09, false},
		{"Night.Harbor.2024.WEB-DL.x264-GRP", 0.04, true},
		{"Night.Harbor.2024.1080p.WEB-DL.x265-GRP", 0, false},
		{"The.Quiet.Valley.S02E05.1080p.WEB.h264-GOSSIP", 0.15, false},
		{"The.Quiet.Valley.S02E05.1080p.WEB.h264-GOSSIP", 0.09, true},
		{"The.Quiet.Valley.S02E05.2160p.WEB.h265-GGEZ", 0.25, true},
		{"The.Quiet.Valley.S02.720p.WEB.h264-GOSSIP", 0.04, true},
		{"Ubuntu 24.04 LTS Desktop amd64 ISO", 0.001, false},
		{"Some.App.v1.2.Setup.exe", 0.05, false},
	}
	for _, tt := range tests {
		p := ParseName(tt.name)
		if got := isSuspicious(&p, tt.name, int64(tt.size*gib)); got != tt.want {
			t.Errorf("isSuspicious(%q, %v GB) = %v, want %v", tt.name, tt.size, got, tt.want)
		}
	}
}

func TestFlags(t *testing.T) {
	r := row("Night.Harbor.2024.PROPER.REPACK.TELESYNC.x264-GRP", 1.2, 0)
	r.Trusted = true
	in := defaultInterpreter().Interpret("night harbor", config.SearchAll, nil, []indexer.Result{r})
	got := in.Groups[0].Releases[0].Flags
	want := []Flag{FlagCam, FlagTrusted, FlagNoSeeders, FlagProper, FlagRepack}
	if !slices.Equal(got, want) {
		t.Errorf("flags = %v, want %v", got, want)
	}
	rel := in.Groups[0].Releases[0]
	if rel.Source != config.SourceTelesync || rel.Codec != "x264" || rel.ReleaseGroup != "GRP" {
		t.Errorf("parsed fields = %q %q %q", rel.Source, rel.Codec, rel.ReleaseGroup)
	}
}

func TestRankingTiesWithinGroup(t *testing.T) {
	// Equal scores: more seeders first, then smaller known size, then name.
	rows := []indexer.Result{
		row("Night Harbor 2024 1440p b", 0, 10),
		row("Night Harbor 2024 1440p a", 0, 10),
		row("Night Harbor 2024 1440p c", 3, 10),
		row("Night Harbor 2024 1440p d", 2, 10),
	}
	q := config.Default().Quality
	q.Weights.Seeders = 0
	in := New(q).Interpret("night harbor", config.SearchAll, nil, rows)
	want := []string{"Night Harbor 2024 1440p d", "Night Harbor 2024 1440p c", "Night Harbor 2024 1440p a", "Night Harbor 2024 1440p b"}
	if got := releaseTitles(in.Groups[0]); !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
	rows = append(rows, row("Night Harbor 2024 1440p e", 9, 11))
	in = New(q).Interpret("night harbor", config.SearchAll, nil, rows)
	if got := in.Groups[0].Releases[0].Title; got != "Night Harbor 2024 1440p e" {
		t.Errorf("first = %q, want the one with more seeders", got)
	}
}

// allCorpusRows turns the parse corpus into results with varied sizes,
// seeders and duplicate rows from a second indexer.
func allCorpusRows() []indexer.Result {
	var rows []indexer.Result
	for i := range corpus {
		r := row(corpus[i].name, float64(i%9)+0.5, i*37%500-1)
		rows = append(rows, r)
		if i%3 == 0 {
			dup := r
			dup.IndexerID = "second"
			dup.InfoHash = strings.ToUpper(dup.InfoHash)
			dup.Seeders = i
			rows = append(rows, dup)
		}
	}
	return rows
}

// sintelTitles are names found for one openly licensed film across many
// indexers: frame widths and sizes that read as titles or years, year-less
// names, and bare titles filed under no category.
var sintelTitles = []string{
	"Sintel 1920 Anti Banding Edition x264",
	"1024.Sintel.x264.aac",
	"1024 sintel x264",
	"1280.Sintel.x264.aac",
	"1920.sintel.x264.4000kbits.AAC",
	"Sintel 872p mp4",
	"sintel-1024",
	"Sintel 1920x816",
	"Sintel.4k.UHD.ENG.FLAC.ITA.ENG.Sub.DMRip.1744p.X265_ZMachine.mkv",
	"Sintel 1080p h264 AAC",
	"Sintel",
	"sintel.mp4",
	"Sintel (the Durian Open Movie project) 4-DVD Box set",
	"Sintel DCP",
	"Sintel.1080p.h264.AAC",
	"Sintel Blu Ray Test",
	"Sintel [H264 - Eng - Multisubs] [Tntvillage]",
	"[AniDub]_Sintel_[Rus]_[4000p_h264_Ac3]_[Ancord].mkv",
	"Sintel VO",
	"Синтел   Sintel (2010) DMRip 1080p",
	"Сінтел - Sintel (2010) 720p Eng - Sub Eng-Ukr.mkv",
	"Сінтел Sintel 720p x264",
}

// sintelRows are sintelTitles filed under the "other" category, with a
// bare "Sintel" as the best-seeded copy, after a few dated scene releases
// so 2010 is the dominant year.
func sintelRows() []indexer.Result {
	rows := []indexer.Result{
		row("Sintel.2010.1080p.WEB.H264-GRP", 1.1, 40),
		row("Sintel.2010.720p.BluRay.x264-OFT", 0.6, 30),
		row("Sintel 2010 2160p UHD BluRay x265 10bit HDR-SWTYBLZ", 6, 20),
		row("Sintel (2010) [1080p] [YTS.MX]", 1.2, 60),
	}
	for i, name := range sintelTitles {
		r := row(name, 0.4+float64(i%5), 1+i)
		if name == "Sintel" {
			r.Size, r.Seeders = 129_000_000, 109
		}
		rows = append(rows, r)
	}
	return rows
}

func TestSintelEndToEnd(t *testing.T) {
	rows := sintelRows()
	in := defaultInterpreter().Interpret("sintel", config.SearchAll, nil, rows)
	var movies []Group
	for _, g := range in.Groups {
		switch g.Kind {
		case KindMovie:
			movies = append(movies, g)
		case KindOther:
			for _, r := range g.Releases {
				t.Errorf("%q is in %s", r.Title, OtherTitle)
			}
		default:
			t.Errorf("unexpected group %q", g.Key)
		}
	}
	if len(movies) != 1 {
		t.Fatalf("movie groups = %v, want one", groupKeys(in))
	}
	g := movies[0]
	if g.Key != "movie|sintel|2010" || g.Title != "Sintel" || g.Year != 2010 {
		t.Errorf("group = %q %q (%d), want Sintel (2010)", g.Key, g.Title, g.Year)
	}
	if len(g.Releases) != len(rows) {
		got := releaseTitles(g)
		for _, r := range rows {
			if !slices.Contains(got, r.Title) {
				t.Errorf("%q is missing from the group", r.Title)
			}
		}
	}
}

func TestTwoScriptTitles(t *testing.T) {
	dated := []indexer.Result{
		row("Sintel.2010.1080p.WEB.H264-GRP", 1.1, 40),
		row("Sintel.2010.720p.BluRay.x264-OFT", 0.6, 30),
		row("Caminandes.2013.1080p.WEB.H264-GRP", 4, 400),
	}
	tests := []struct {
		name, key string
	}{
		{"Синтел   Sintel (2010) DMRip 1080p", "movie|sintel|2010"},
		{"Сінтел - Sintel (2010) 720p Eng - Sub Eng-Ukr.mkv", "movie|sintel|2010"},
		{"Sintel Синтел 2010 1080p", "movie|sintel|2010"},
		{"Сінтел Sintel 720p x264", "movie|sintel|2010"},        // year-less: the dominant year
		{"Синтел Sintel 2009 720p", "movie|синтел sintel|2009"}, // no 2009 group of Sintel
		{"Синтел Sintel Trailer 2010 720p", "movie|синтел sintel trailer|2010"},
		{"Каминандес Caminandes Llamigos 2013 1080p", "movie|каминандес caminandes llamigos|2013"},
		{"Caminandes.Llamigos.2013.1080p.WEB", "movie|caminandes llamigos|2013"},
		{"СинтелSintel 2010 1080p", "movie|синтелsintel|2010"}, // a word mixing scripts
		{"[philosophy-raws][辛特尔][sintel][BDRIP][1080P][2010]", "movie|辛特尔|2010"},
	}
	for _, tt := range tests {
		in := defaultInterpreter().Interpret("", config.SearchAll, nil, append(slices.Clone(dated), row(tt.name, 1, 5)))
		var key string
		for _, g := range in.Groups {
			if slices.Contains(releaseTitles(g), tt.name) {
				key = g.Key
			}
		}
		if key != tt.key {
			t.Errorf("%q is in %q, want %q", tt.name, key, tt.key)
		}
	}

	// The group keeps the Latin spelling as its title; with only folded
	// releases there is no group to fold into.
	in := defaultInterpreter().Interpret("sintel", config.SearchAll, nil, append(slices.Clone(dated[:1]), row("Синтел Sintel 2010 1080p", 1, 900), row("Синтел Sintel 2010 720p", 1, 900)))
	if len(in.Groups) != 1 || in.Groups[0].Title != "Sintel" {
		t.Errorf("groups = %v, title %q", groupKeys(in), in.Groups[0].Title)
	}
	in = defaultInterpreter().Interpret("sintel", config.SearchAll, nil, []indexer.Result{row("Синтел Sintel 2010 1080p", 1, 900)})
	if got := groupKeys(in); !slices.Equal(got, []string{"movie|синтел sintel|2010"}) {
		t.Errorf("groups = %v", got)
	}
}

func TestBareTitleNeedsDatedGroup(t *testing.T) {
	bare := row("Sintel", 0.129, 109)
	in := defaultInterpreter().Interpret("sintel", config.SearchAll, nil, []indexer.Result{bare, row("Sintel VO", 0.5, 3)})
	if got := groupKeys(in); !slices.Equal(got, []string{OtherKey}) {
		t.Fatalf("groups = %v, want only %s", got, OtherTitle)
	}

	dated := row("Sintel.2010.1080p.WEB.H264-GRP", 1.1, 40)
	music := row("Sintel VO", 0.1, 5)
	music.Category = indexer.CategoryMusic
	tv := row("Sintel S01", 2, 5)
	soundtrack := row("Sintel Original Soundtrack 2010 MP3 320kbps", 0.1, 7)
	in = defaultInterpreter().Interpret("sintel", config.SearchAll, nil, []indexer.Result{bare, dated, music, soundtrack})
	if got := groupKeys(in); !slices.Equal(got, []string{"movie|sintel|2010", "album|sintel vo", "album|sintel original soundtrack"}) {
		t.Fatalf("groups = %v, want the film, then the music-filed release and the soundtrack as albums", got)
	}
	if got := releaseTitles(in.Groups[0]); !slices.Contains(got, "Sintel") || len(got) != 2 {
		t.Errorf("movie releases = %v, want the dated release and the bare title", got)
	}
	in = defaultInterpreter().Interpret("sintel", config.SearchAll, nil, []indexer.Result{dated, tv})
	if got := groupKeys(in); !slices.Equal(got, []string{"movie|sintel|2010", "season|sintel|1"}) {
		t.Errorf("groups = %v, want the season pack apart", got)
	}
}

func TestDeterminism(t *testing.T) {
	rows := allCorpusRows()
	for _, query := range []string{"night harbor", "the quiet valley s02e05", "frontier mage", "", "sintel"} {
		rows := rows
		if query == "sintel" {
			rows = sintelRows()
		}
		want := defaultInterpreter().Interpret(query, config.SearchAll, nil, rows)
		if len(want.Groups) == 0 {
			t.Fatalf("%q: no groups", query)
		}
		rng := rand.New(rand.NewPCG(1, uint64(len(query))))
		for range 20 {
			shuffled := slices.Clone(rows)
			rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
			if got := defaultInterpreter().Interpret(query, config.SearchAll, nil, shuffled); !reflect.DeepEqual(got, want) {
				t.Fatalf("%q: shuffled input changed the result", query)
			}
		}
	}
}

func TestKeyStabilityIncremental(t *testing.T) {
	ip := defaultInterpreter()
	cases := []struct {
		query string
		rows  []indexer.Result
	}{
		{"night harbor", allCorpusRows()},
		{"the quiet valley", allCorpusRows()},
		{"frontier mage", allCorpusRows()},
		{"lighthouse keeper", allCorpusRows()},
		{"sintel", sintelRows()},
	}
	for _, c := range cases {
		final := ip.Interpret(c.query, config.SearchAll, nil, c.rows)
		members := map[string]string{} // info-hash -> group key in the final result
		finalKeys := map[string]bool{}
		for _, g := range final.Groups {
			finalKeys[g.Key] = true
			for _, r := range g.Releases {
				members[r.InfoHash] = g.Key
			}
		}
		for n := 1; n <= len(c.rows); n++ {
			partial := ip.Interpret(c.query, config.SearchAll, nil, c.rows[:n])
			for _, g := range partial.Groups {
				// The cursor rests on a key: a dated group, once shown,
				// keeps it for good.
				if g.Kind != KindOther && !strings.HasSuffix(g.Key, "|0") && !finalKeys[g.Key] {
					t.Fatalf("%q after %d rows: group %q is gone from the final result", c.query, n, g.Key)
				}
				for _, r := range g.Releases {
					finalKey := members[r.InfoHash]
					if g.Key == finalKey {
						continue
					}
					// Only a release whose name gives no year may move:
					// between a title's year-less group, its dominant
					// year and, for a bare title, the KindOther group.
					if ParseName(r.Title).Year != 0 {
						t.Fatalf("%q after %d rows: dated %q is in %q, finally in %q", c.query, n, r.Title, g.Key, finalKey)
					}
				}
			}
		}
	}

	// A group keeps its key while its releases and title spellings change.
	a := row("night harbor 2024 720p", 1, 10)
	b := row("Night.Harbor.2024.1080p.WEB-DL.x265-GRP", 3, 900)
	first := ip.Interpret("night harbor", config.SearchAll, nil, []indexer.Result{a})
	second := ip.Interpret("night harbor", config.SearchAll, nil, []indexer.Result{a, b})
	if first.Groups[0].Key != second.Groups[0].Key {
		t.Errorf("key changed from %q to %q", first.Groups[0].Key, second.Groups[0].Key)
	}
	if first.Groups[0].Title != "night harbor" || second.Groups[0].Title != "Night Harbor" {
		t.Errorf("titles = %q, %q", first.Groups[0].Title, second.Groups[0].Title)
	}
}

func TestConcurrentUse(t *testing.T) {
	ip := defaultInterpreter()
	rows := allCorpusRows()
	want := ip.Interpret("night harbor", config.SearchAll, nil, rows)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if got := ip.Interpret("night harbor", config.SearchAll, nil, rows); !reflect.DeepEqual(got, want) {
				t.Error("concurrent Interpret gave a different result")
			}
		})
	}
	wg.Wait()
}

func TestNewCopiesQuality(t *testing.T) {
	q := config.Default().Quality
	ip := New(q)
	before := ip.Interpret("night harbor", config.SearchAll, nil, preferenceRows)
	q.Resolutions[0] = "2160p"
	q.Weights.Sources[config.SourceCam] = 1000
	after := ip.Interpret("night harbor", config.SearchAll, nil, preferenceRows)
	if !reflect.DeepEqual(before, after) {
		t.Error("changing the caller's Quality changed the interpreter")
	}
}

func TestInputNotModified(t *testing.T) {
	rows := allCorpusRows()
	snapshot := slices.Clone(rows)
	defaultInterpreter().Interpret("night harbor", config.SearchAll, nil, rows)
	if !reflect.DeepEqual(rows, snapshot) {
		t.Error("Interpret modified its input")
	}
}

func FuzzInterpret(f *testing.F) {
	for i := range corpus[:20] {
		f.Add("night harbor", corpus[i].name)
	}
	f.Add("s01e01", "\x1b[31m\x00\xff[]()..--")
	f.Add("", "S99999E99999-E1")
	f.Fuzz(func(t *testing.T, query, name string) {
		rows := []indexer.Result{
			{Title: name, InfoHash: name, Seeders: -1, Leechers: -1},
			{Title: name + " 1080p", Magnet: "magnet:?xt=urn:btih:" + name, Seeders: 0, Leechers: 0},
			{Title: strings.ToUpper(name), TorrentURL: name, Size: 1, Seeders: 5, Leechers: 1},
		}
		in := defaultInterpreter().Interpret(query, config.SearchAll, nil, rows)
		for _, g := range in.Groups {
			if g.Best >= len(g.Releases) || g.Best < -1 {
				t.Fatalf("Best %d out of range for %d releases", g.Best, len(g.Releases))
			}
			if g.Key == "" {
				t.Fatal("empty group key")
			}
		}
		_ = ParseQuery(query)
		_ = ParseName(name)
	})
}

func Example() {
	ip := New(config.Default().Quality)
	in := ip.Interpret("sintel", config.SearchAll, nil, []indexer.Result{
		{IndexerID: "a", Title: "Sintel.2010.1080p.BluRay.x265-GRP", InfoHash: hashOf("1"), Size: 2 * gib, Seeders: 120, Leechers: 4},
		{IndexerID: "b", Title: "Sintel.2010.HDCAM.x264", InfoHash: hashOf("2"), Size: 1 * gib, Seeders: 900, Leechers: 30},
	})
	g := in.Groups[0]
	fmt.Println(g.Title, g.Year, g.Kind)
	fmt.Println(g.Releases[g.Best].Title)
	// Output:
	// Sintel 2010 movie
	// Sintel.2010.1080p.BluRay.x265-GRP
}

func TestAlternativeTitlesMatchGroups(t *testing.T) {
	rows := []indexer.Result{
		row("Night.of.the.Living.Dead.1968.1080p.WEB-DL.x264-GRP", 2, 300),
		row("Night.of.the.Living.Dead.1968.720p.WEBRip.x264-GRP", 1, 100),
		row("Noc.Zywych.Trupow.1968.PL.1080p.WEB-DL.x264-PLG", 2, 10),
		row("Unrelated.Movie.2020.1080p.BluRay.x264-GRP", 2, 900),
	}
	without := defaultInterpreter().Interpret("noc żywych trupów", config.SearchAll, nil, rows)
	if keys := groupKeys(without); !slices.Equal(keys, []string{"movie|noc zywych trupow|1968"}) {
		t.Errorf("without alternatives: %q", keys)
	}
	with := defaultInterpreter().Interpret("noc żywych trupów", config.SearchAll, []string{"Night of the Living Dead"}, rows)
	keys := groupKeys(with)
	if !slices.Contains(keys, "movie|night of the living dead|1968") || slices.Contains(keys, "movie|unrelated movie|2020") {
		t.Fatalf("with alternatives: %q", keys)
	}
	g := findGroup(t, with, "movie|night of the living dead|1968")
	if g.Best < 0 || g.Releases[g.Best].Title != "Night.of.the.Living.Dead.1968.1080p.WEB-DL.x264-GRP" {
		t.Errorf("best pick of the alternative's group = %+v", g)
	}
	// Both groups match their title exactly, so seeders decide the order.
	if keys[0] != "movie|night of the living dead|1968" {
		t.Errorf("order = %q", keys)
	}
}

func TestAlternativeTitlesRankByBestSimilarity(t *testing.T) {
	rows := []indexer.Result{
		row("The.Lone.Ranger.S01E01.1080p.WEB-DL.x264-GRP", 2, 50),
		row("Lone.Star.Rangers.S01E01.1080p.WEB-DL.x264-GRP", 2, 900),
	}
	in := defaultInterpreter().Interpret("Samotny jeździec s01e01", config.SearchAll, []string{"The Lone Ranger"}, rows)
	if keys := groupKeys(in); len(keys) != 2 || keys[0] != "episode|the lone ranger|1|1" {
		t.Errorf("order = %q", keys)
	}
}
