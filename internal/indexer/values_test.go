package indexer

import (
	"math"
	"net/url"
	"testing"
	"time"
)

func TestNormaliseInfoHash(t *testing.T) {
	const hex = "08ada5a7a6183aae1e09d831df6748d566095a10"
	for in, want := range map[string]string{
		hex: hex,
		"08ADA5A7A6183AAE1E09D831DF6748D566095A10": hex,
		"BCW2LJ5GDA5K4HQJ3AY56Z2I2VTASWQQ":         hex,
		"bcw2lj5gda5k4hqj3ay56z2i2vtaswqq":         hex,
		"  " + hex + " ":                           hex,
		"08ada5a7a6183aae1e09d831df6748d566095a1":  "",
		"zzada5a7a6183aae1e09d831df6748d566095a10": "",
		"": "",
	} {
		if got := NormaliseInfoHash(in); got != want {
			t.Errorf("NormaliseInfoHash(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMagnetLinks(t *testing.T) {
	const hex = "08ada5a7a6183aae1e09d831df6748d566095a10"
	for in, want := range map[string]string{
		"magnet:?xt=urn:btih:BCW2LJ5GDA5K4HQJ3AY56Z2I2VTASWQQ&dn=x":         hex,
		"magnet:?dn=x&xt=urn:btih:08ADA5A7A6183AAE1E09D831DF6748D566095A10": hex,
		"magnet:?xt=urn:btmh:1220abcd":                                      "",
		"https://example.org/?xt=urn:btih:" + hex:                           "",
	} {
		if got := InfoHashFromMagnet(in); got != want {
			t.Errorf("InfoHashFromMagnet(%q) = %q, want %q", in, got, want)
		}
	}
	m := MagnetFromInfoHash(hex, "Big Buck Bunny & co")
	if m != "magnet:?xt=urn:btih:"+hex+"&dn=Big+Buck+Bunny+%26+co" {
		t.Errorf("MagnetFromInfoHash = %q", m)
	}
	if InfoHashFromMagnet(m) != hex {
		t.Errorf("built magnet does not round-trip")
	}
}

func TestParseRules(t *testing.T) {
	sizes := []struct {
		in, rule string
		want     int64
		ok       bool
	}{
		{"183567938", ParseBytes, 183567938, true},
		{"1,234", ParseInt, 1234, true},
		{"1.5 GB", ParseHumanSize, 1610612736, true},
		{"700 MiB", ParseHumanSize, 734003200, true},
		{"1,234.5 KB", ParseHumanSize, 1264128, true},
		{"1,5 GB", ParseHumanSize, 1610612736, true},
		{"512 B", ParseHumanSize, 512, true},
		{"42", ParseHumanSize, 42, true},
		{"2.1G", ParseHumanSize, 2254857830, true},
		{"1.4 GB", ParseHumanSize, 1503238554, true},
		{"big", ParseHumanSize, 0, false},
		{"3 GB", "", 3221225472, true},
	}
	for _, c := range sizes {
		got, ok := parseSize(c.in, c.rule)
		if got != c.want || ok != c.ok {
			t.Errorf("parseSize(%q, %q) = %d, %v; want %d, %v", c.in, c.rule, got, ok, c.want, c.ok)
		}
	}

	want := time.Date(2010, 1, 28, 20, 53, 23, 0, time.UTC)
	times := []struct {
		in, rule string
		ok       bool
	}{
		{"1264712003", ParseUnix, true},
		{"1264712003000", ParseUnix, true},
		{"Thu, 28 Jan 2010 20:53:23 +0000", ParseRFC1123, true},
		{"Thu, 28 Jan 2010 21:53:23 +0100", ParseRFC1123, true},
		{"Thu, 28 Jan 2010 20:53:23 GMT", ParseRFC1123, true},
		{"2010-01-28T20:53:23Z", ParseRFC3339, true},
		{"2010-01-28T22:53:23+02:00", ParseRFC3339, true},
		{"2010-01-28 20:53:23", ParseRFC3339, true},
		{"28.01.2010 20:53:23", "layout:02.01.2006 15:04:05", true},
		{"2010-01-28T20:53:23Z", "", true},
		{"yesterday", ParseRFC1123, false},
		{"0", ParseUnix, false},
	}
	for _, c := range times {
		got, ok := parseTime(c.in, c.rule)
		if ok != c.ok || (ok && !got.Equal(want)) {
			t.Errorf("parseTime(%q, %q) = %v, %v; want %v, %v", c.in, c.rule, got, ok, want, c.ok)
		}
	}

	for in, want := range map[string]int64{"12": 12, "1,024": 1024, "\t7\t": 7, "3.0": 3} {
		if got, ok := parseInt(in); !ok || got != want {
			t.Errorf("parseInt(%q) = %d, %v; want %d", in, got, ok, want)
		}
	}
}

func TestNormaliseIMDbID(t *testing.T) {
	for in, want := range map[string]string{
		"tt0063350":  "tt0063350",
		"0063350":    "tt0063350",
		"63350":      "tt0063350",
		"TT1727587":  "tt1727587",
		"tt12345678": "tt12345678",
		"":           "",
		"0":          "",
		"nm123":      "",
	} {
		if got := normaliseIMDbID(in); got != want {
			t.Errorf("normaliseIMDbID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLookupMap(t *testing.T) {
	m := map[string]string{"205": "tv", "2*": "movies", "20*": "anime", "*": "other", "Music": "music"}
	for in, want := range map[string]string{
		"205":   "tv",
		"201":   "anime",
		"299":   "movies",
		"999":   "other",
		"music": "music",
	} {
		if got := lookupMap(m, in); got != want {
			t.Errorf("lookupMap(%q) = %q, want %q", in, got, want)
		}
	}
	if got := lookupMap(map[string]string{"1": "x"}, "2"); got != "" {
		t.Errorf("no match = %q, want empty", got)
	}
}

func TestAbsoluteURL(t *testing.T) {
	base, err := url.Parse("https://site.example/search/x/")
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"/torrent/1":                       "https://site.example/torrent/1",
		"../2":                             "https://site.example/search/2",
		"//cdn.example/a.torrent":          "https://cdn.example/a.torrent",
		"http://other.example/t?title=a b": "http://other.example/t?title=a%20b",
		"javascript:alert(1)":              "",
		"magnet:?xt=urn:btih:abc":          "",
		"":                                 "",
	} {
		if got := absoluteURL(base, in); got != want {
			t.Errorf("absoluteURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestClampInt(t *testing.T) {
	tests := []struct {
		in   int64
		want int
	}{
		{0, 0},
		{42, 42},
		{-1, 0},
		{math.MinInt64, 0},
		{math.MaxInt64, math.MaxInt},
	}
	for _, tt := range tests {
		if got := clampInt(tt.in); got != tt.want {
			t.Errorf("clampInt(%d) = %d, want %d", tt.in, got, tt.want)
		}
	}
}
