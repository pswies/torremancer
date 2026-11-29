package release

import (
	"strings"
	"testing"
)

// corpusCase is the expected parse of one release name. flags lists, space
// separated, the set ones of: cam, susp (suspicious by name), proper,
// repack, 3d, dub.
type corpusCase struct {
	name                      string
	kind                      Kind
	title                     string
	year, season, episode     int
	resolution, source, codec string
	group                     string
	flags                     string
}

// corpus holds release names in the styles indexers return: scene dotted,
// spaced, bracketed, anime, season packs, remakes sharing a title, year-less
// names, non-video content and hostile names.
var corpus = []corpusCase{
	{"Sintel.2010.1080p.BluRay.x264-OFT", KindMovie, "Sintel", 2010, 0, 0, "1080p", "bluray", "x264", "OFT", ""},
	{"Sintel 2010 2160p UHD BluRay x265 10bit HDR DTS-HD MA 5.1-SWTYBLZ", KindMovie, "Sintel", 2010, 0, 0, "2160p", "bluray", "x265", "SWTYBLZ", ""},
	{"Sintel (2010) [720p] [BluRay] [YTS.MX]", KindMovie, "Sintel", 2010, 0, 0, "720p", "bluray", "", "YTS.MX", ""},
	{"Sintel.2010.720p.WEBRip.x265-RARBG", KindMovie, "Sintel", 2010, 0, 0, "720p", "webrip", "x265", "RARBG", ""},
	{"Sintel.2010.DVDRip.XviD-EVO", KindMovie, "Sintel", 2010, 0, 0, "", "dvdrip", "xvid", "EVO", ""},
	{"Big.Buck.Bunny.2008.1080p.BluRay.x264-HDEX", KindMovie, "Big Buck Bunny", 2008, 0, 0, "1080p", "bluray", "x264", "HDEX", ""},
	{"Big Buck Bunny (2008) [1080p] [YTS.MX]", KindMovie, "Big Buck Bunny", 2008, 0, 0, "1080p", "", "", "YTS.MX", ""},
	{"Big.Buck.Bunny.2008.3D.1080p.BluRay.Half-SBS.x264-GRP", KindMovie, "Big Buck Bunny", 2008, 0, 0, "1080p", "bluray", "x264", "GRP", "3d"},
	{"Big_Buck_Bunny_2008_480p_HDTV_XviD", KindMovie, "Big Buck Bunny", 2008, 0, 0, "480p", "hdtv", "xvid", "", ""},
	{"Tears.of.Steel.2012.2160p.WEB-DL.DDP5.1.Atmos.DV.HDR10.H.265-FLUX", KindMovie, "Tears of Steel", 2012, 0, 0, "2160p", "web-dl", "x265", "FLUX", ""},
	{"Tears of Steel 2012 1080p WEB-DL DD5.1 H264-FGT", KindMovie, "Tears of Steel", 2012, 0, 0, "1080p", "web-dl", "x264", "FGT", ""},
	{"Tears.of.Steel.2012.REPACK.720p.BluRay.x264-AMIABLE", KindMovie, "Tears of Steel", 2012, 0, 0, "720p", "bluray", "x264", "AMIABLE", "repack"},
	{"Tears.of.Steel.2012.PROPER.1080p.WEB.h264-KOGi", KindMovie, "Tears of Steel", 2012, 0, 0, "1080p", "web-dl", "x264", "KOGi", "proper"},
	{"Elephants.Dream.2006.576p.DVDRip.x264-HANDJOB", KindMovie, "Elephants Dream", 2006, 0, 0, "576p", "dvdrip", "x264", "HANDJOB", ""},
	{"Cosmos.Laundromat.2015.1080p.WEB-DL.AAC2.0.H.264", KindMovie, "Cosmos Laundromat", 2015, 0, 0, "1080p", "web-dl", "x264", "", ""},
	{"Spring.2019.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb", KindMovie, "Spring", 2019, 0, 0, "1080p", "web-dl", "x264", "NTb", ""},
	{"Agent.327.Operation.Barbershop.2017.1080p.WEBRip.x264-ION10", KindMovie, "Agent 327 Operation Barbershop", 2017, 0, 0, "1080p", "webrip", "x264", "ION10", ""},
	{"The.Lighthouse.Keeper.1999.1080p.BluRay.x264-AMIABLE", KindMovie, "The Lighthouse Keeper", 1999, 0, 0, "1080p", "bluray", "x264", "AMIABLE", ""},
	{"The.Lighthouse.Keeper.2023.1080p.WEB-DL.DDP5.1.H.264-CMRG", KindMovie, "The Lighthouse Keeper", 2023, 0, 0, "1080p", "web-dl", "x264", "CMRG", ""},
	{"The Lighthouse Keeper 2023 720p WEBRip x264", KindMovie, "The Lighthouse Keeper", 2023, 0, 0, "720p", "webrip", "x264", "", ""},
	{"The.Lighthouse.Keeper.1080p.BluRay.x264-GRP", KindMovie, "The Lighthouse Keeper", 0, 0, 0, "1080p", "bluray", "x264", "GRP", ""},
	{"Night.Harbor.1987.720p.BluRay.x264-SiNNERS", KindMovie, "Night Harbor", 1987, 0, 0, "720p", "bluray", "x264", "SiNNERS", ""},
	{"Night.Harbor.2024.2160p.AMZN.WEB-DL.DDP5.1.HDR.H.265-FLUX", KindMovie, "Night Harbor", 2024, 0, 0, "2160p", "web-dl", "x265", "FLUX", ""},
	{"Night.Harbor.2024.HDCAM.x264-SUNSCREEN", KindMovie, "Night Harbor", 2024, 0, 0, "", "cam", "x264", "SUNSCREEN", "cam"},
	{"Night Harbor 2024 HDTS 720p x264-COLLECTiVE", KindMovie, "Night Harbor", 2024, 0, 0, "720p", "telesync", "x264", "COLLECTiVE", "cam"},
	{"Night.Harbor.2024.TELESYNC.XviD-PLAYNOW", KindMovie, "Night Harbor", 2024, 0, 0, "", "telesync", "xvid", "PLAYNOW", "cam"},
	{"Night.Harbor.2024.HDTC.x264-PRiME", KindMovie, "Night Harbor", 2024, 0, 0, "", "telecine", "x264", "PRiME", "cam"},
	{"Night.Harbor.2024.DVDSCR.XviD-COCAIN", KindMovie, "Night Harbor", 2024, 0, 0, "", "screener", "xvid", "COCAIN", "cam"},
	{"Night.Harbor.2024.HDCAMRip.x264", KindMovie, "Night Harbor", 2024, 0, 0, "", "cam", "x264", "", "cam"},
	{"Night.Harbor.2024.HQCAM.x264-MeGusta", KindMovie, "Night Harbor", 2024, 0, 0, "", "cam", "x264", "MeGusta", "cam"},
	{"Night.Harbor.2024.1080p.BluRay.REMUX.AVC.DTS-HD.MA.5.1-FGT", KindMovie, "Night Harbor", 2024, 0, 0, "1080p", "remux", "x264", "FGT", ""},
	{"Night.Harbor.2024.GERMAN.DUBBED.1080p.BluRay.x264-DETAiLS", KindMovie, "Night Harbor", 2024, 0, 0, "1080p", "bluray", "x264", "DETAiLS", "dub"},
	{"Night Harbor 2024 1080p WEB-DL x264 [Ita Eng]", KindMovie, "Night Harbor", 2024, 0, 0, "1080p", "web-dl", "x264", "", ""},
	{"Night.Harbor.2024.MULTi.1080p.BluRay.x264-FtLi", KindMovie, "Night Harbor", 2024, 0, 0, "1080p", "bluray", "x264", "FtLi", ""},
	{"Night.Harbor.2024.1080p.AV1.WEB-GRP", KindMovie, "Night Harbor", 2024, 0, 0, "1080p", "web-dl", "av1", "GRP", ""},
	{"Night.Harbor.2024.720p.HEVC.x265-MeGusta", KindMovie, "Night Harbor", 2024, 0, 0, "720p", "", "x265", "MeGusta", ""},
	{"Night.Harbor.2024.BRRip.XviD-ETRG", KindMovie, "Night Harbor", 2024, 0, 0, "", "bluray", "xvid", "ETRG", ""},
	{"Night.Harbor.2024.HDRip.XviD-EVO", KindMovie, "Night Harbor", 2024, 0, 0, "", "webrip", "xvid", "EVO", ""},
	{"Night.Harbor.2024.1080p.BluRay.x264-GRP.exe", KindMovie, "Night Harbor", 2024, 0, 0, "1080p", "bluray", "x264", "", "susp"},
	{"Night Harbor 2024 1080p BluRay x264.mkv.exe", KindMovie, "Night Harbor", 2024, 0, 0, "1080p", "bluray", "x264", "", "susp"},
	{"Night Harbor 2024 1080p WEB-DL password.rar", KindMovie, "Night Harbor", 2024, 0, 0, "1080p", "web-dl", "", "", "susp"},
	{"Night.Harbor.2024.1080p.WEB-DL.x264.zip", KindMovie, "Night Harbor", 2024, 0, 0, "1080p", "web-dl", "x264", "", "susp"},
	{"Night.Harbor.2024.1080p.BluRay.x264-GRP.scr", KindMovie, "Night Harbor", 2024, 0, 0, "1080p", "bluray", "x264", "GRP", "susp"},
	{"Night Harbor 2024 1080p [Codec Pack Required].msi", KindMovie, "Night Harbor", 2024, 0, 0, "1080p", "", "", "", "susp"},
	{"Häxan.1922.1080p.BluRay.x264-CiNEFiLE", KindMovie, "Häxan", 1922, 0, 0, "1080p", "bluray", "x264", "CiNEFiLE", ""},
	{"Haxan 1922 720p BluRay x264", KindMovie, "Haxan", 1922, 0, 0, "720p", "bluray", "x264", "", ""},
	{"Mr. & Mrs. Fox 2005 720p BluRay x264", KindMovie, "Mr. & Mrs. Fox", 2005, 0, 0, "720p", "bluray", "x264", "", ""},
	{"Mr and Mrs Fox 2005 1080p WEB-DL", KindMovie, "Mr and Mrs Fox", 2005, 0, 0, "1080p", "web-dl", "", "", ""},
	{"Gulliver's Travels 1939 1080p BluRay", KindMovie, "Gulliver's Travels", 1939, 0, 0, "1080p", "bluray", "", "", ""},
	{"Gullivers Travels 1939 720p WEB", KindMovie, "Gullivers Travels", 1939, 0, 0, "720p", "web-dl", "", "", ""},
	{"1903.2019.1080p.BluRay.x264-SPARKS", KindMovie, "1903", 2019, 0, 0, "1080p", "bluray", "x264", "SPARKS", ""},
	{"2012.2009.720p.BluRay.x264-SiNNERS", KindMovie, "2012", 2009, 0, 0, "720p", "bluray", "x264", "SiNNERS", ""},
	{"Station.2049.2017.2160p.UHD.BluRay.x265-TERMiNAL", KindMovie, "Station 2049", 2017, 0, 0, "2160p", "bluray", "x265", "TERMiNAL", ""},
	{"Some.Movie.(2024).1080p.WEB", KindMovie, "Some Movie", 2024, 0, 0, "1080p", "web-dl", "", "", ""},
	{"[ www.Torrenting.com ] - Night.Harbor.2024.1080p.WEB.H264-GRP", KindMovie, "Night Harbor", 2024, 0, 0, "1080p", "web-dl", "x264", "GRP", ""},
	{"Night Harbor 2024 1080p WEB-DL x265 HEVC 10bit AAC 5.1-Joy", KindMovie, "Night Harbor", 2024, 0, 0, "1080p", "web-dl", "x265", "Joy", ""},
	{"The.Quiet.Valley.S02E05.1080p.WEB.h264-GOSSIP", KindEpisode, "The Quiet Valley", 0, 2, 5, "1080p", "web-dl", "x264", "GOSSIP", ""},
	{"The.Quiet.Valley.S02E05.720p.HDTV.x264-SYNCOPY", KindEpisode, "The Quiet Valley", 0, 2, 5, "720p", "hdtv", "x264", "SYNCOPY", ""},
	{"The Quiet Valley 2x05 HDTV x264", KindEpisode, "The Quiet Valley", 0, 2, 5, "", "hdtv", "x264", "", ""},
	{"The.Quiet.Valley.S02E05.REPACK.1080p.AMZN.WEB-DL.DDP5.1.H.264-NTb", KindEpisode, "The Quiet Valley", 0, 2, 5, "1080p", "web-dl", "x264", "NTb", "repack"},
	{"The.Quiet.Valley.S02E05.2160p.WEB.H265-GGEZ", KindEpisode, "The Quiet Valley", 0, 2, 5, "2160p", "web-dl", "x265", "GGEZ", ""},
	{"The.Quiet.Valley.S02E05.1080p.WEB.h264-GOSSIP[eztv]", KindEpisode, "The Quiet Valley", 0, 2, 5, "1080p", "web-dl", "x264", "GOSSIP", ""},
	{"The.Quiet.Valley.S02E05.720p.HDTV.x264-SYNCOPY[eztv].mkv", KindEpisode, "The Quiet Valley", 0, 2, 5, "720p", "hdtv", "x264", "SYNCOPY", ""},
	{"The.Quiet.Valley.S02E05E06.720p.HDTV.x264-SYNCOPY", KindEpisode, "The Quiet Valley", 0, 2, 5, "720p", "hdtv", "x264", "SYNCOPY", ""},
	{"The.Quiet.Valley.S02E06.1080p.WEB.h264-GOSSIP", KindEpisode, "The Quiet Valley", 0, 2, 6, "1080p", "web-dl", "x264", "GOSSIP", ""},
	{"The.Quiet.Valley.S02.1080p.WEB-DL.x265-GRP", KindSeasonPack, "The Quiet Valley", 0, 2, 0, "1080p", "web-dl", "x265", "GRP", ""},
	{"The.Quiet.Valley.Season.2.Complete.720p.WEBRip.x264", KindSeasonPack, "The Quiet Valley", 0, 2, 0, "720p", "webrip", "x264", "", ""},
	{"The Quiet Valley S02 2160p WEB-DL DDP5.1 HDR x265", KindSeasonPack, "The Quiet Valley", 0, 2, 0, "2160p", "web-dl", "x265", "", ""},
	{"The.Quiet.Valley.S01-S03.1080p.BluRay.x264-GRP", KindOther, "The Quiet Valley", 0, 0, 0, "1080p", "bluray", "x264", "GRP", ""},
	{"The Quiet Valley Complete Series S01-S05 720p", KindOther, "The Quiet Valley Complete Series", 0, 0, 0, "720p", "", "", "", ""},
	{"The.Quiet.Valley.2019.S01E01.1080p.WEB.h264-GRP", KindEpisode, "The Quiet Valley", 2019, 1, 1, "1080p", "web-dl", "x264", "GRP", ""},
	{"The.Quiet.Valley.S00E01.Special.720p.HDTV", KindEpisode, "The Quiet Valley", 0, 0, 1, "720p", "hdtv", "", "", ""},
	{"The.Quiet.Valley.S02E05.1080p.WEB.h264-GRP.exe", KindEpisode, "The Quiet Valley", 0, 2, 5, "1080p", "web-dl", "x264", "", "susp"},
	{"The.Late.Hour.2024.05.12.Guest.Name.720p.WEB.h264-JEBAITED", KindEpisode, "The Late Hour", 2024, 0, 0, "720p", "web-dl", "x264", "JEBAITED", ""},
	{"[SubsPlease] Frontier Mage - 12 (1080p) [ABCDEF12].mkv", KindEpisode, "Frontier Mage", 0, 0, 12, "1080p", "", "", "SubsPlease", ""},
	{"[SubsPlease] Frontier Mage - 12 (720p) [12345678].mkv", KindEpisode, "Frontier Mage", 0, 0, 12, "720p", "", "", "SubsPlease", ""},
	{"[Erai-raws] Frontier Mage - 05 [1080p][Multiple Subtitle].mkv", KindEpisode, "Frontier Mage", 0, 0, 5, "1080p", "", "", "Erai-raws", ""},
	{"[Judas] Frontier Mage (Season 1) [1080p][HEVC x265 10bit][Batch]", KindSeasonPack, "Frontier Mage", 0, 1, 0, "1080p", "", "x265", "Judas", ""},
	{"[SubsPlease] Frontier Mage - 01-12 (1080p) [Batch]", KindOther, "Frontier Mage", 0, 0, 0, "1080p", "", "", "SubsPlease", ""},
	{"[HorribleSubs] Frontier Mage - 05 [720p].mkv", KindEpisode, "Frontier Mage", 0, 0, 5, "720p", "", "", "HorribleSubs", ""},
	{"Frontier.Mage.S01E05.1080p.WEB.H264-SKYANiME", KindEpisode, "Frontier Mage", 0, 1, 5, "1080p", "web-dl", "x264", "SKYANiME", ""},
	{"Ubuntu 24.04 LTS Desktop amd64 ISO", KindOther, "Ubuntu 24 04 LTS Desktop", 0, 0, 0, "", "", "", "", ""},
	{"Debian 12.5 DVD amd64", KindOther, "Debian 12 5 DVD", 0, 0, 0, "", "", "", "", ""},
	{"Brad Sucks - Out of It (2012) [FLAC]", KindOther, "Out of It", 2012, 0, 0, "", "", "", "", ""},
	{"Some.Game-CODEX", KindOther, "Some Game", 0, 0, 0, "", "", "", "CODEX", ""},
	{"Learn Go Programming - Udemy Course", KindOther, "Learn Go Programming - Udemy Course", 0, 0, 0, "", "", "", "", ""},
	{"Night Harbor Original Soundtrack 2024 MP3 320kbps", KindOther, "Night Harbor", 2024, 0, 0, "", "", "", "", ""},
	{"Night Harbor (2024) EPUB", KindOther, "Night Harbor", 2024, 0, 0, "", "", "", "", ""},
	{"Night Harbor", KindOther, "Night Harbor", 0, 0, 0, "", "", "", "", ""},
	{"night harbor 2024 dub 1080p", KindMovie, "night harbor", 2024, 0, 0, "1080p", "", "", "", "dub"},
	{"NIGHT.HARBOR.2024.1080P.WEB.H264-GRP", KindMovie, "NIGHT HARBOR", 2024, 0, 0, "1080p", "web-dl", "x264", "GRP", ""},
}

func TestParseNameCorpus(t *testing.T) {
	if len(corpus) < 80 {
		t.Fatalf("corpus has %d names, want at least 80", len(corpus))
	}
	for _, c := range corpus {
		t.Run(c.name, func(t *testing.T) {
			p := ParseName(c.name)
			var flags []string
			for _, f := range []struct {
				on   bool
				name string
			}{
				{p.Cam, "cam"},
				{isSuspicious(&p, c.name, 0), "susp"},
				{p.Proper, "proper"},
				{p.Repack, "repack"},
				{p.ThreeD, "3d"},
				{p.Dubbed, "dub"},
			} {
				if f.on {
					flags = append(flags, f.name)
				}
			}
			got := corpusCase{
				c.name, p.Kind, p.Title, p.Year, p.Season, p.Episode,
				p.Resolution, p.Source, p.Codec, p.Group, strings.Join(flags, " "),
			}
			if got != c {
				t.Errorf("ParseName(%q)\n got %#v\nwant %#v", c.name, got, c)
			}
		})
	}
}

func TestParseNameFrameTokens(t *testing.T) {
	tests := []struct {
		name, title string
		year        int
		resolution  string
		kind        Kind
	}{
		// Widths and frame sizes are neither title nor year.
		{"Sintel 1920 Anti Banding Edition x264", "Sintel", 0, "1080p", KindMovie},
		// Nothing separates words before the width from the title.
		{"Sintel Anti Banding Edition 1280 x264", "Sintel Anti Banding Edition", 0, "720p", KindMovie},
		{"1024.Sintel.x264.aac", "Sintel", 0, "", KindMovie},
		{"1024 sintel x264", "sintel", 0, "", KindMovie},
		{"1280.Sintel.x264.aac", "Sintel", 0, "720p", KindMovie},
		{"1920.sintel.x264.4000kbits.AAC", "sintel", 0, "1080p", KindMovie},
		{"Sintel 872p mp4", "Sintel", 0, "872p", KindMovie},
		{"sintel-1024", "sintel", 0, "", KindOther},
		{"Sintel 1920x816", "Sintel", 0, "1080p", KindMovie},
		{"Sintel 1280x720 x264", "Sintel", 0, "720p", KindMovie},
		{"Sintel 1440x1080 x264", "Sintel", 0, "1080p", KindMovie},
		{"Sintel 1920 x 800 HEVC", "Sintel", 0, "1080p", KindMovie},
		{"Sintel.3840.x265", "Sintel", 0, "2160p", KindMovie},
		{"Sintel.4k.UHD.ENG.FLAC.ITA.ENG.Sub.DMRip.1744p.X265_ZMachine.mkv", "Sintel", 0, "2160p", KindMovie},
		{"[AniDub]_Sintel_[Rus]_[4000p_h264_Ac3]_[Ancord].mkv", "Sintel", 0, "4000p", KindMovie},
		{"Sintel 872p", "Sintel", 0, "872p", KindMovie},
		// Year-like numbers that are years, or part of the title.
		{"The.Cabinet.of.Dr.Caligari.1920.1080p.BluRay.x264-GRP", "The Cabinet of Dr Caligari", 1920, "1080p", KindMovie},
		{"Metropolis.1927.720p.BluRay", "Metropolis", 1927, "720p", KindMovie},
		{"Night.Harbor.2049.2017.1080p", "Night Harbor 2049", 2017, "1080p", KindMovie},
		{"1903.2019.1080p.WEB-DL", "1903", 2019, "1080p", KindMovie},
		{"2048.Nowhere.to.Run.2017.720p", "2048 Nowhere to Run", 2017, "720p", KindMovie},
		{"The.Cabinet.of.Dr.Caligari.1920.DVDRip", "The Cabinet of Dr Caligari", 1920, "", KindMovie},
		{"1920", "1920", 0, "", KindOther},
		{"Sintel.x265.3840", "Sintel", 0, "2160p", KindMovie},
	}
	for _, tt := range tests {
		p := ParseName(tt.name)
		if p.Title != tt.title || p.Year != tt.year || p.Resolution != tt.resolution || p.Kind != tt.kind {
			t.Errorf("ParseName(%q) = title %q year %d resolution %q kind %v, want %q %d %q %v",
				tt.name, p.Title, p.Year, p.Resolution, p.Kind, tt.title, tt.year, tt.resolution, tt.kind)
		}
	}
}
