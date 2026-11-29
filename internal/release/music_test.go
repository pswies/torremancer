package release

import (
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/indexer"
)

func TestParseAlbumNames(t *testing.T) {
	tests := []struct {
		name          string
		artist, album string
		year          int
		format        string
	}{
		{"Nine Inch Nails - The Slip [2CD] (2008) [mp3@320]", "Nine Inch Nails", "The Slip", 2008, "mp3-320"},
		{"Nine Inch Nails - 2008 - The Slip [Japanese, XYZP-12345]", "Nine Inch Nails", "The Slip", 2008, ""},
		{"Nine Inch Nails - The Slip 2CD Limited Edition 2008", "Nine Inch Nails", "The Slip", 2008, ""},
		{"Nine Inch Nails - The Slip [2008]( By Uploader63)", "Nine Inch Nails", "The Slip", 2008, ""},
		{"Nine Inch Nails Ghosts V Together 2020 16Bit 44 1kHz FLAC PMEDIA", "", "Nine Inch Nails Ghosts V Together", 2020, "flac"},
		{"Inch Nine - Nailed Ghosts Of Victory - 2026, MP3", "Inch Nine", "Nailed Ghosts Of Victory", 2026, "mp3"},
		{"Nine_Inch_Nails-The_Slip-2CD-2008-GROUP", "Nine Inch Nails", "The Slip", 2008, ""},
		{"Nine Inch Nails - The Slip (Deluxe Edition) (Remastered 2017) [FLAC 24bit]", "Nine Inch Nails", "The Slip", 2017, "flac"},
		{"Nine Inch Nails - Ghosts I-IV (2008) MP3 V0", "Nine Inch Nails", "Ghosts I-IV", 2008, "mp3-v0"},
		{"Nine Inch Nails - Ghosts VI Locusts Expanded Anniversary Digipak Reissue CBR 320kbps", "Nine Inch Nails", "Ghosts VI Locusts", 0, "mp3-320"},
		{"Ghosts V Together [Bonus] 2020 ALAC", "", "Ghosts V Together", 2020, "alac"},
		{"Ghosts VI Locusts (CD1) OGG", "", "Ghosts VI Locusts", 0, "ogg"},
		{"flac_The_Quiet_Valley_Band-The_Dancers_of_the_Slip", "The Quiet Valley Band", "The Dancers of the Slip", 0, "flac"},
		{"The Quiet Valley Band - The Dancers Of The Slip (2015) MP3", "The Quiet Valley Band", "The Dancers Of The Slip", 2015, "mp3"},
		{"2008 05 05 - Nine Inch Nails - The Slip (lastfm)", "Nine Inch Nails", "The Slip", 2008, ""},
		{"2008-05-05 - Nine Inch Nails - The Slip", "Nine Inch Nails", "The Slip", 2008, ""},
		{"2008.05.05 - Nine Inch Nails - The Slip", "Nine Inch Nails", "The Slip", 2008, ""},
		{"Paper Comet - 1999 (1999) FLAC", "Paper Comet", "1999", 1999, "flac"},
		{"Paper Comet - The Slip | Clock Ticking Sci-Fi Cyberpunk Futuristic", "Paper Comet", "The Slip", 0, ""},
		{"Artist-Album-WEB-FLAC-2020-GRP", "Artist", "Album", 2020, "flac"},
		{"Artist - Album (2020) WEB-DL FLAC", "Artist", "Album", 2020, "flac"},
		{"2008 - The Slip (Japanese Edition)", "", "The Slip", 2008, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := ParseName(tt.name)
			if p.Artist != tt.artist || p.Album != tt.album || p.musicYear != tt.year || p.Format != tt.format {
				t.Errorf("got artist %q, album %q, year %d, format %q; want %q, %q, %d, %q",
					p.Artist, p.Album, p.musicYear, p.Format, tt.artist, tt.album, tt.year, tt.format)
			}
		})
	}
}

func TestParseCollectionNames(t *testing.T) {
	for name, want := range map[string]bool{
		"Nine Inch Nails - Discography (1989-2020) FLAC":   true,
		"Nine Inch Nails - Дискография 1989 - 2020 MP3":    true,
		"Nine Inch Nails Discografia MP3 320":              true,
		"Nine Inch Nails - The Complete Albums Collection": true,
		"Nine Inch Nails - Anthology [FLAC]":               true,
		"Nine Inch Nails 1989-2020 MP3":                    true,
		"VA - Open Music Showcase (2004) MP3":              true,
		"Various Artists - Open Music Hits 2005 FLAC":      true,
		"Nine Inch Nails - The Slip (2008) MP3 320":        false,
	} {
		if got := ParseName(name).Collection; got != want {
			t.Errorf("%q: Collection = %v, want %v", name, got, want)
		}
	}
}

// filed returns a row filed under the given categories, one source row per
// category, all of one torrent.
func filed(name string, size float64, seeders int, cats ...indexer.Category) []indexer.Result {
	if len(cats) == 0 {
		cats = []indexer.Category{indexer.CategoryOther}
	}
	var out []indexer.Result
	for i, c := range cats {
		r := row(name, size, seeders)
		r.IndexerID = string(rune('a' + i))
		r.Category = c
		out = append(out, r)
	}
	return out
}

func TestMusicClassification(t *testing.T) {
	const album = "Nine Inch Nails - The Slip (2008)"
	tests := []struct {
		name string
		rows []indexer.Result
		want Kind
	}{
		{"filed under music only", filed(album, 0.1, 5, indexer.CategoryMusic), KindAlbum},
		{"filed under music and other", filed(album, 0.1, 5, indexer.CategoryMusic, indexer.CategoryOther), KindAlbum},
		{"filed under music and movies", filed(album, 0.1, 5, indexer.CategoryMusic, indexer.CategoryMovies), KindMovie},
		{"filed under music and books", filed(album, 0.1, 5, indexer.CategoryMusic, indexer.CategoryBooks), KindOther},
		{"uncategorised without an audio mark", filed(album, 0.1, 5), KindOther},
		{"uncategorised with an audio mark", filed(album+" FLAC", 0.1, 5), KindAlbum},
		{"uncategorised with a bitrate", filed(album+" 320kbps", 0.1, 5), KindAlbum},
		{"uncategorised with a sample rate", filed(album+" 24bit 96kHz", 0.1, 5), KindAlbum},
		{"uncategorised vinyl rip", filed(album+" Vinyl", 0.1, 5), KindAlbum},
		{"uncategorised discography", filed("Nine Inch Nails - Discography 1989-2020 FLAC", 3, 5), KindCollection},
		{"filed under tv", filed(album+" FLAC", 0.1, 5, indexer.CategoryTV), KindOther},
		{"a film with FLAC audio", filed("Sintel.2010.1080p.BluRay.FLAC.x264-GRP", 1.2, 5), KindMovie},
		{"a film with AAC audio", filed("Sintel.2010.720p.WEB-DL.AAC.x264-GRP", 0.8, 5), KindMovie},
		{"an episode with FLAC audio", filed("Show.S01E02.FLAC.x264-GRP", 0.4, 5), KindEpisode},
		{"uncategorised web music", filed("Artist-Album-WEB-FLAC-2020-GRP", 0.4, 5), KindAlbum},
		{"uncategorised web-dl music", filed("Artist - Album (2020) WEB-DL FLAC", 0.4, 5), KindAlbum},
		{"uncategorised web film with AAC", filed("Film.2020.WEB-DL.AAC", 0.8, 5), KindMovie},
		{"uncategorised web music with a resolution", filed("Artist - Album 2020 1080p WEB FLAC", 0.4, 5), KindMovie},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := defaultInterpreter().Interpret("", config.SearchAll, nil, tt.rows)
			if len(in.Groups) != 1 {
				t.Fatalf("groups = %v, want one", groupKeys(in))
			}
			if got := in.Groups[0].Kind; got != tt.want {
				t.Errorf("kind = %v, want %v (group %q)", got, tt.want, in.Groups[0].Key)
			}
		})
	}
}

// albumSpellings are five names of one album as sites list them.
var albumSpellings = []string{
	"Nine Inch Nails - The Slip [2CD] (2008) [mp3@320]",
	"Nine Inch Nails - 2008 - The Slip [Japanese, XYZP-12345]",
	"Nine Inch Nails - The Slip 2CD Limited Edition 2008",
	"Nine Inch Nails - The Slip [2008]( By Uploader63)",
	"Nine_Inch_Nails-The_Slip-2CD-2008-GROUP",
}

func TestAlbumGrouping(t *testing.T) {
	var rows []indexer.Result
	for i, name := range albumSpellings {
		rows = append(rows, filed(name, 0.2, 10+i, indexer.CategoryMusic)...)
	}
	rows = append(rows, filed("Nine Inch Nails - Discography (1989-2020) FLAC", 9, 30, indexer.CategoryMusic)...)
	in := defaultInterpreter().Interpret("nine inch nails", config.SearchAll, nil, rows)
	if got := groupKeys(in); !slices.Equal(got, []string{"album|nine inch nails the slip", "collection|nine inch nails collection"}) {
		t.Fatalf("groups = %v", got)
	}
	g := in.Groups[0]
	if g.Kind != KindAlbum || len(g.Releases) != len(albumSpellings) {
		t.Errorf("album group = %v with %d releases", g.Kind, len(g.Releases))
	}
	if g.Title != "Nine Inch Nails - The Slip" || g.Artist != "Nine Inch Nails" || g.Year != 2008 {
		t.Errorf("album = %q by %q (%d)", g.Title, g.Artist, g.Year)
	}
	if g.Best < 0 {
		t.Error("the album has no recommended release")
	}
	for _, r := range g.Releases {
		want := ""
		if strings.Contains(r.Title, "mp3@320") {
			want = config.FormatMP3320
		}
		if r.Format != want {
			t.Errorf("%s: format %q, want %q", r.Title, r.Format, want)
		}
	}
	c := in.Groups[1]
	if c.Kind != KindCollection || c.Title != "Nine Inch Nails: discography" || c.Artist != "Nine Inch Nails" || c.Year != 0 {
		t.Errorf("collection = %v %q by %q (%d)", c.Kind, c.Title, c.Artist, c.Year)
	}
	if c.Releases[0].Format != config.FormatFLAC {
		t.Errorf("collection format = %q", c.Releases[0].Format)
	}
}

func TestAlbumTitleSpellings(t *testing.T) {
	var rows []indexer.Result
	for _, name := range []string{
		"NINE INCH NAILS - THE SLIP (2008) MP3",
		"Nine Inch Nails - The Slip (2008) FLAC",
		"Nine Inch Nails - The Slip (2008) MP3 320",
		"nine inch nails the slip 2007 flac",
	} {
		rows = append(rows, filed(name, 0.2, 10, indexer.CategoryMusic)...)
	}
	in := defaultInterpreter().Interpret("the slip", config.SearchAll, nil, rows)
	if len(in.Groups) != 1 {
		t.Fatalf("groups = %v", groupKeys(in))
	}
	g := in.Groups[0]
	if g.Title != "Nine Inch Nails - The Slip" || g.Artist != "Nine Inch Nails" || g.Year != 2008 {
		t.Errorf("album = %q by %q (%d)", g.Title, g.Artist, g.Year)
	}

	vaRows := slices.Concat(
		filed("VA - Open Music Showcase (2004) MP3", 0.2, 10, indexer.CategoryMusic),
		filed("Various Artists - Open Music Showcase 2004 FLAC", 0.4, 10, indexer.CategoryMusic),
		filed("VA - Open Music Hits 2005 MP3", 0.2, 10, indexer.CategoryMusic),
	)
	in = defaultInterpreter().Interpret("open music showcase", config.SearchAll, nil, vaRows)
	if got := groupKeys(in); !slices.Equal(got, []string{"collection|various artists open music showcase collection", "collection|various artists open music hits collection"}) {
		t.Fatalf("compilations = %v", got)
	}
	if g := in.Groups[0]; g.Title != "Various Artists: Open Music Showcase" || g.Artist != "Various Artists" || len(g.Releases) != 2 {
		t.Errorf("compilation = %q by %q with %d releases", g.Title, g.Artist, len(g.Releases))
	}
}

// reportedSearch holds the results of the two music searches that once
// buried the album under films and TV episodes, with their sites'
// categories.
func reportedSearch() []indexer.Result {
	return slices.Concat(
		filed("Night Harbor The Slip 2024 1080p WEB-DL x264-GRP", 1.8, 400, indexer.CategoryMovies),
		filed("The Slip Away S08E04 1080p HDTV x264-GRP", 0.9, 60, indexer.CategoryTV),
		filed("The Slip Away S08E05 1080p HDTV x264-GRP", 0.9, 55, indexer.CategoryTV),
		filed("The.Slip.Away.S08E06.720p.HDTV.x264-GRP", 0.5, 40, indexer.CategoryTV),
		filed("Nails 2014 1080p BluRay x264-GRP", 1.6, 300, indexer.CategoryMovies),
		filed("Nine Harbors 1987 1080p BluRay x264-GRP", 1.4, 250, indexer.CategoryMovies),
		filed("Nine Inch Nails - The Slip [2CD] (2008) [mp3@320]", 0.2, 12, indexer.CategoryMusic, indexer.CategoryOther),
		filed("Nine Inch Nails - 2008 - The Slip [Japanese, XYZP-12345]", 0.4, 6, indexer.CategoryMusic),
		filed("Nine Inch Nails - The Slip 2CD Limited Edition 2008", 0.4, 3, indexer.CategoryMusic),
		filed("Nine Inch Nails - The Slip [2008]( By Uploader63)", 0.1, 2, indexer.CategoryMusic),
		filed("Nine_Inch_Nails-The_Slip-2CD-2008-GROUP", 0.2, 9),
		filed("Nine Inch Nails - The Slip (2008) FLAC", 0.5, 8),
		filed("Nine Inch Nails Ghosts V Together 2020 16Bit 44 1kHz FLAC PMEDIA", 1.1, 20, indexer.CategoryMusic),
		filed("Inch Nine - Nailed Ghosts Of Victory - 2026, MP3", 0.1, 4, indexer.CategoryMusic),
		filed("Nine Inch Nails - Discography (1989-2020) FLAC", 12, 15, indexer.CategoryMusic),
		filed("Glass Lantern - The Slip (2018) MP3 320", 0.1, 30, indexer.CategoryMusic),
		filed("Glass Lantern - The Slip (2018) FLAC", 0.3, 9, indexer.CategoryMusic),
		filed("The Slip", 0.1, 5, indexer.CategoryMusic),
		filed("2008 - The Slip (Japanese Edition)", 0.2, 7, indexer.CategoryMusic),
	)
}

func TestReportedMusicSearches(t *testing.T) {
	const albumKey = "album|nine inch nails the slip"
	for _, q := range []string{"The Slip", "nine inch nails The Slip"} {
		t.Run(q, func(t *testing.T) {
			ip := defaultInterpreter()
			all := ip.Interpret(q, config.SearchAll, nil, reportedSearch())
			if len(all.Groups) == 0 || all.Groups[0].Key != albumKey {
				t.Fatalf("all: groups = %v, want the album first", groupKeys(all))
			}
			if all.Groups[0].Best < 0 {
				t.Error("all: the album has no recommended release")
			}
			if n := len(all.Groups[0].Releases); n != 7 {
				t.Errorf("all: the album has %d releases, want 7", n)
			}
			if !slices.Contains(releaseTitles(all.Groups[0]), "2008 - The Slip (Japanese Edition)") {
				t.Errorf("all: the dated artist-less release did not join the album: %v", releaseTitles(all.Groups[0]))
			}

			music := ip.Interpret(q, config.SearchMusic, nil, reportedSearch())
			if len(music.Groups) == 0 || music.Groups[0].Key != albumKey {
				t.Errorf("music: groups = %v, want the album first", groupKeys(music))
			}
			for _, g := range music.Groups {
				if !g.Kind.IsMusic() {
					t.Errorf("music: group %q of kind %v", g.Key, g.Kind)
				}
			}

			video := ip.Interpret(q, config.SearchVideo, nil, reportedSearch())
			if len(video.Groups) == 0 {
				t.Fatal("video: no groups")
			}
			for _, g := range video.Groups {
				if !g.Kind.IsVideo() {
					t.Errorf("video: group %q of kind %v", g.Key, g.Kind)
				}
			}
		})
	}
}

func TestMusicQueryReadsOnlyTheYear(t *testing.T) {
	q := ParseMusicQuery("Brad Sucks S&M2 s01e02 1080p x265 2020")
	if q.Title != "Brad Sucks S&M2 s01e02 1080p x265" || q.Year != 2020 || q.Season != 0 || q.Episode != 0 ||
		q.Resolution != "" || q.Codec != "" {
		t.Errorf("ParseMusicQuery = %+v", q)
	}
	if q := ParseQueryKind("Show s01e02", config.SearchMusic); q.Season != 0 || q.Title != "Show s01e02" {
		t.Errorf("music ParseQueryKind = %+v", q)
	}
	if q := ParseQueryKind("Show s01e02", config.SearchAll); q.Season != 1 || q.Episode != 2 {
		t.Errorf("all ParseQueryKind = %+v", q)
	}

	rows := filed("Season 2 - Episode 5 (2019) FLAC", 0.2, 10, indexer.CategoryMusic)
	in := defaultInterpreter().Interpret("Season 2 Episode 5", config.SearchMusic, nil, rows)
	if len(in.Groups) != 1 || in.Groups[0].Kind != KindAlbum {
		t.Errorf("music search for a season-like album = %v", groupKeys(in))
	}
}

func TestMusicScoring(t *testing.T) {
	rows := slices.Concat(
		filed("Nine Inch Nails - The Slip (2008) FLAC", 0.5, 20, indexer.CategoryMusic),
		filed("Nine Inch Nails - The Slip (2008) MP3 320kbps", 0.2, 20, indexer.CategoryMusic),
		filed("Nine Inch Nails - The Slip (2008) MP3 V0", 0.2, 20, indexer.CategoryMusic),
		filed("Nine Inch Nails - The Slip (2008) MP3 192kbps", 0.1, 20, indexer.CategoryMusic),
		filed("Nine Inch Nails - The Slip (2008) OGG", 0.1, 20, indexer.CategoryMusic),
	)
	formats := func(g Group) []string {
		out := make([]string, len(g.Releases))
		for i := range g.Releases {
			out[i] = g.Releases[i].Format
		}
		return out
	}
	q := config.Default().Quality
	in := New(q).Interpret("the slip", config.SearchAll, nil, rows)
	if got := formats(in.Groups[0]); !slices.Equal(got, []string{"mp3-320", "mp3-v0", "flac", "mp3", "ogg"}) {
		t.Errorf("default order = %v", got)
	}
	if b := in.Groups[0].Best; b != 0 {
		t.Errorf("recommended release = %d, want the MP3 320", b)
	}
	w := q.Weights
	want := w.Resolution + w.Seeders*math.Log10(21)
	if got := in.Groups[0].Releases[0].Score; math.Abs(got-want) > 1e-9 {
		t.Errorf("MP3 320 score = %v, want %v", got, want)
	}

	q.Music.Formats = []string{"FLAC"}
	in = New(q).Interpret("the slip", config.SearchAll, nil, rows)
	if got := formats(in.Groups[0]); got[0] != "flac" {
		t.Errorf("flac preferred: order = %v", got)
	}

	q.Music.Formats = nil
	seeded := slices.Concat(
		filed("Nine Inch Nails - The Slip (2008) MP3 320kbps", 0.2, 10, indexer.CategoryMusic),
		filed("Nine Inch Nails - The Slip (2008) FLAC", 0.5, 40, indexer.CategoryMusic),
	)
	in = New(q).Interpret("the slip", config.SearchAll, nil, seeded)
	g := in.Groups[0]
	if got := formats(g); !slices.Equal(got, []string{"flac", "mp3-320"}) {
		t.Errorf("no formats: order = %v, want seeders to decide", got)
	}
	if got, want := g.Releases[0].Score, w.Seeders*math.Log10(41); math.Abs(got-want) > 1e-9 {
		t.Errorf("no formats: score = %v, want %v", got, want)
	}
}

func TestMusicVideoTermsDoNotApply(t *testing.T) {
	r := filed("Nine Inch Nails - The Slip (2008) FLAC TS DUBBED 3D", 0.0001, 0, indexer.CategoryMusic)
	r[0].Trusted = true
	in := defaultInterpreter().Interpret("the slip", config.SearchAll, nil, r)
	rel := in.Groups[0].Releases[0]
	if want := []Flag{FlagTrusted, FlagNoSeeders}; !slices.Equal(rel.Flags, want) {
		t.Errorf("flags = %v, want %v", rel.Flags, want)
	}
	w := config.Default().Quality.Weights
	if want := w.Resolution*2/4 + w.Trusted - w.Penalties.NoSeeders; math.Abs(rel.Score-want) > 1e-9 {
		t.Errorf("score = %v, want %v", rel.Score, want)
	}
}

func TestMusicSuspiciousAndEligible(t *testing.T) {
	q := config.Default().Quality
	q.MaxSizeGB = 1
	for _, tt := range []struct {
		name       string
		size       float64
		suspicious bool
		best       bool
	}{
		{"Nine Inch Nails - The Slip (2008) MP3.exe", 0.2, true, false},
		{"Nine Inch Nails - The Slip (2008) MP3 (password inside)", 0.2, true, false},
		{"Nine Inch Nails - The Slip (2008) MP3.rar", 0.2, false, true},
		{"Nine Inch Nails - The Slip (2008) MP3", 0.000_5, false, true},
		{"Nine Inch Nails - The Slip (2008) FLAC", 2, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := New(q).Interpret("the slip", config.SearchAll, nil, filed(tt.name, tt.size, 20, indexer.CategoryMusic))
			g := in.Groups[0]
			if got := g.Releases[0].HasFlag(FlagSuspicious); got != tt.suspicious {
				t.Errorf("suspicious = %v, want %v", got, tt.suspicious)
			}
			if got := g.Best == 0; got != tt.best {
				t.Errorf("recommended = %v, want %v", got, tt.best)
			}
		})
	}
}

func TestCollectionRanking(t *testing.T) {
	rows := slices.Concat(
		filed("Nine Inch Nails - Discography (1989-2020) FLAC", 12, 900, indexer.CategoryMusic),
		filed("Nine Inch Nails - The Slip (2008) MP3 320", 0.2, 5, indexer.CategoryMusic),
		filed("Nine Inch Nails - Ghosts I-IV (2008) MP3 320", 0.2, 3, indexer.CategoryMusic),
		filed("Inch.Nails.2020.1080p.WEB-DL.x264-GRP", 1, 2, indexer.CategoryMovies),
		filed("Nine Inch Nails poster pack", 0.01, 2, indexer.CategoryOther),
	)
	in := defaultInterpreter().Interpret("nine inch nails", config.SearchAll, nil, rows)
	want := []string{
		"movie|inch nails|2020",
		"album|nine inch nails the slip",
		"album|nine inch nails ghosts i iv",
		"collection|nine inch nails collection",
		OtherKey,
	}
	if got := groupKeys(in); !slices.Equal(got, want) {
		t.Errorf("groups = %v, want %v", got, want)
	}
	in = defaultInterpreter().Interpret("nine inch nails discography", config.SearchAll, nil, rows)
	if got := groupKeys(in); len(got) == 0 || got[0] != "collection|nine inch nails collection" {
		t.Errorf("asking for a discography: groups = %v, want the collection first", got)
	}
}

func TestDecideGrabAlbums(t *testing.T) {
	ip := defaultInterpreter()
	decide := func(q string, kind config.SearchKind, mode GrabMode, rows []indexer.Result) (GrabDecision, []Group) {
		groups := ip.Interpret(q, kind, nil, rows).Groups
		return DecideGrab(q, kind, nil, groups, mode, ip.Eligible), groups
	}
	picked := func(d GrabDecision, groups []Group) string {
		if d.Group < 0 || d.Release < 0 {
			return ""
		}
		return groups[d.Group].Releases[d.Release].Title
	}
	const mp3 = "Nine Inch Nails - The Slip [2CD] (2008) [mp3@320]"

	for _, q := range []string{"Nine Inch Nails The Slip", "nine inch nails - the slip 2008", "The Slip 2008"} {
		d, groups := decide(q, config.SearchAll, GrabStrict, reportedSearch())
		if d.Outcome != GrabMatch || picked(d, groups) != mp3 {
			t.Errorf("%q: decision = %+v, picked %q", q, d, picked(d, groups))
		}
	}

	if d, groups := decide("The Slip 2008", config.SearchMusic, GrabStrict, reportedSearch()); d.Outcome != GrabMatch || picked(d, groups) != mp3 {
		t.Errorf("music, with the year: decision = %+v", d)
	}
	d, _ := decide("The Slip", config.SearchMusic, GrabStrict, reportedSearch())
	if d.Outcome != GrabAmbiguous || !strings.HasSuffix(d.Reason, "name the artist or the year to choose") {
		t.Errorf("two artists: decision = %+v", d)
	}

	d, _ = decide("Nine Inch Nails The Slip 2009", config.SearchAll, GrabStrict, reportedSearch())
	if d.Outcome != GrabAmbiguous || !strings.Contains(d.Reason, "year 2009") {
		t.Errorf("wrong year: decision = %+v", d)
	}

	d, _ = decide("Nine Inch Nails The", config.SearchAll, GrabStrict, reportedSearch())
	if d.Outcome != GrabAmbiguous || !strings.Contains(d.Reason, "does not have the title") {
		t.Errorf("partial title: decision = %+v", d)
	}

	film := slices.Concat(reportedSearch(), filed("The.Slip.2008.1080p.BluRay.x264-GRP", 2, 900, indexer.CategoryMovies))
	d, _ = decide("The Slip 2008", config.SearchAll, GrabStrict, film)
	if d.Outcome != GrabAmbiguous || !strings.Contains(d.Reason, "kind") || !strings.Contains(d.Reason, "the album Nine Inch Nails - The Slip (2008)") {
		t.Errorf("film and album in all: decision = %+v", d)
	}
	if d, groups := decide("The Slip 2008", config.SearchMusic, GrabStrict, film); d.Outcome != GrabMatch || picked(d, groups) != mp3 {
		t.Errorf("film and album in music: decision = %+v", d)
	}
	if d, groups := decide("The Slip 2008", config.SearchVideo, GrabStrict, film); d.Outcome != GrabMatch || groups[d.Group].Kind != KindMovie {
		t.Errorf("film and album in video: decision = %+v", d)
	}

	collection := filed("Nine Inch Nails - Discography (1989-2020) FLAC", 12, 900, indexer.CategoryMusic)
	if d, _ := decide("nine inch nails discography", config.SearchMusic, GrabBest, collection); d.Outcome != GrabNoMatch {
		t.Errorf("best: a collection was picked: %+v", d)
	}
	for _, rows := range [][]indexer.Result{collection, slices.Concat(collection, reportedSearch())} {
		d, _ := decide("nine inch nails discography", config.SearchMusic, GrabStrict, rows)
		if d.Outcome != GrabAmbiguous || d.Reason != CollectionReason || d.Group != -1 || d.Release != -1 {
			t.Errorf("strict, asking for a discography: decision = %+v", d)
		}
	}
	if d, _ := decide("nine inch nails", config.SearchMusic, GrabStrict, collection); d.Outcome != GrabAmbiguous || d.Reason != CollectionReason {
		t.Errorf("strict, a collection ranked first: decision = %+v", d)
	}
	if d, groups := decide("nine inch nails discography", config.SearchMusic, GrabBest, slices.Concat(collection, reportedSearch())); d.Outcome != GrabMatch || groups[d.Group].Kind != KindAlbum {
		t.Errorf("best mode with a collection first: decision = %+v", d)
	}

	few := filed("Nine Inch Nails - The Slip (2008) MP3 320", 0.2, 4, indexer.CategoryMusic)
	if d, _ := decide("the slip", config.SearchMusic, GrabStrict, few); d.Outcome != GrabAmbiguous || !strings.Contains(d.Reason, "at least 5 seeders") {
		t.Errorf("4 seeders: decision = %+v", d)
	}
	if d, _ := decide("the slip", config.SearchMusic, GrabBest, few); d.Outcome != GrabMatch {
		t.Errorf("4 seeders in best mode: decision = %+v", d)
	}
}

func TestArtistlessAlbumsJoinOneArtist(t *testing.T) {
	rows := slices.Concat(
		filed("Nine Inch Nails - The Slip (2008) MP3 320", 0.2, 40, indexer.CategoryMusic),
		filed("Glass Lantern - The Slip (2018) MP3 320", 0.1, 30, indexer.CategoryMusic),
		filed("The Slip", 0.1, 5, indexer.CategoryMusic),
		filed("2008 - The Slip (Japanese Edition)", 0.2, 7, indexer.CategoryMusic),
		filed("The Slip 2018 FLAC", 0.3, 3, indexer.CategoryMusic),
		filed("The Slip 1999 FLAC", 0.3, 3, indexer.CategoryMusic),
	)
	want := map[string][]string{
		"album|nine inch nails the slip": {"Nine Inch Nails - The Slip (2008) MP3 320", "2008 - The Slip (Japanese Edition)"},
		"album|glass lantern the slip":   {"Glass Lantern - The Slip (2018) MP3 320", "The Slip 2018 FLAC"},
		"album|the slip":                 {"The Slip", "The Slip 1999 FLAC"},
	}
	for range 20 {
		shuffled := slices.Clone(rows)
		rand.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		in := defaultInterpreter().Interpret("the slip", config.SearchMusic, nil, shuffled)
		if len(in.Groups) != len(want) {
			t.Fatalf("groups = %v", groupKeys(in))
		}
		for key, titles := range want {
			got := releaseTitles(findGroup(t, in, key))
			slices.Sort(got)
			titles = slices.Sorted(slices.Values(titles))
			if !slices.Equal(got, titles) {
				t.Errorf("%s: releases %v, want %v", key, got, titles)
			}
		}
		if g := findGroup(t, in, "album|the slip"); g.Artist != "" || g.Year != 1999 {
			t.Errorf("artist-less group = %q by %q (%d)", g.Title, g.Artist, g.Year)
		}
	}

	// With a single artist, a year-less name joins it.
	in := defaultInterpreter().Interpret("the slip", config.SearchMusic, nil, slices.Concat(rows[:1], rows[2:3]))
	if got := groupKeys(in); !slices.Equal(got, []string{"album|nine inch nails the slip"}) {
		t.Errorf("one artist: groups = %v", got)
	}
}

func TestCollectionNamesWithoutSeparator(t *testing.T) {
	rows := slices.Concat(
		filed("Nine Inch Nails - Discography (1989-2020) FLAC", 12, 15, indexer.CategoryMusic),
		filed("Nine Inch Nails Full Discography", 10, 10, indexer.CategoryMusic),
		filed("Nine Inch Nails Discography LOSSY", 4, 8, indexer.CategoryMusic),
		filed("Nine Inch Nails Complete Studio Albums Discography 1989-2020 MP3 320kbps", 4, 8, indexer.CategoryMusic),
		filed("Nine Inch Nails Official Discography Lossless 24bit FLAC", 30, 2, indexer.CategoryMusic),
	)
	in := defaultInterpreter().Interpret("nine inch nails discography", config.SearchMusic, nil, rows)
	if got := groupKeys(in); !slices.Equal(got, []string{"collection|nine inch nails collection"}) {
		t.Fatalf("groups = %v", got)
	}
	if g := in.Groups[0]; g.Title != "Nine Inch Nails: discography" || len(g.Releases) != len(rows) {
		t.Errorf("collection = %q with %d releases", g.Title, len(g.Releases))
	}
	in = defaultInterpreter().Interpret("nine inch nails discography", config.SearchMusic, nil, rows[1:])
	if g := in.Groups[0]; g.Title != "Nine Inch Nails: discography" {
		t.Errorf("collection without an artist-named release = %q", g.Title)
	}
}
