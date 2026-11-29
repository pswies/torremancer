package subtitles

import "testing"

func TestParseName(t *testing.T) {
	tests := []struct {
		name string
		want ParsedName
	}{
		{"Sintel.2010.1080p.BluRay.x264-GRP.mkv", ParsedName{ReleaseGroup: "GRP", Source: "bluray", Resolution: "1080p", Year: 2010}},
		{"Show.S02E05.720p.WEB-DL.DD5.1.H.264-NTb.mkv", ParsedName{ReleaseGroup: "NTb", Source: "web-dl", Resolution: "720p", Season: 2, Episode: 5}},
		{"Show.2x05.HDTV.XviD-LOL.avi", ParsedName{ReleaseGroup: "LOL", Source: "hdtv", Season: 2, Episode: 5}},
		{"Show.Season.3.Complete.1080p.WEBRip", ParsedName{Source: "webrip", Resolution: "1080p", Season: 3}},
		{"Movie.2004.Extended.Cut.2160p.UHD.BluRay.REMUX-FGT", ParsedName{ReleaseGroup: "FGT", Source: "remux", Resolution: "2160p", Edition: "extended", Year: 2004}},
		{"Movie 2001 Directors Cut DVDRip", ParsedName{Source: "dvdrip", Edition: "directors cut", Year: 2001}},
		{"2012.2009.720p.BrRip.x264-YIFY", ParsedName{ReleaseGroup: "YIFY", Source: "bluray", Resolution: "720p", Year: 2009}},
		{"Sintel 2010 1080p DM x264-EbP English", ParsedName{Resolution: "1080p", Year: 2010}},
		{"Movie.2019.WEB-DL", ParsedName{Source: "web-dl", Year: 2019}},
		{"show_s01e01_hdtv", ParsedName{Source: "hdtv", Season: 1, Episode: 1}},
		{"", ParsedName{}},
	}
	for _, tt := range tests {
		if got := ParseName(tt.name); got != tt.want {
			t.Errorf("ParseName(%q) = %+v, want %+v", tt.name, got, tt.want)
		}
	}
}
