package release

import (
	"encoding/base32"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
)

func TestParseQuery(t *testing.T) {
	tests := []struct {
		in   string
		want Query
	}{
		{"", Query{}},
		{"sintel", Query{Title: "sintel"}},
		{"  Sintel   2010 ", Query{Title: "Sintel", Year: 2010}},
		{"sintel (2010)", Query{Title: "sintel", Year: 2010}},
		{"caminandes llamigos 2016 1080p", Query{Title: "caminandes llamigos", Year: 2016, Resolution: "1080p"}},
		{"the quiet valley s02e05", Query{Title: "the quiet valley", Season: 2, Episode: 5}},
		{"The Quiet Valley S02E05E06", Query{Title: "The Quiet Valley", Season: 2, Episode: 5}},
		{"the quiet valley 2x05", Query{Title: "the quiet valley", Season: 2, Episode: 5}},
		{"the quiet valley season 2", Query{Title: "the quiet valley", Season: 2}},
		{"the quiet valley s02", Query{Title: "the quiet valley", Season: 2}},
		{"the quiet valley s02 e05", Query{Title: "the quiet valley", Season: 2, Episode: 5}},
		{"the quiet valley season 2 episode 5", Query{Title: "the quiet valley", Season: 2, Episode: 5}},
		{"show episode", Query{Title: "show episode"}},
		{"e05 show", Query{Title: "e05 show"}},
		{"1903", Query{Title: "1903"}},
		{"2012 2009", Query{Title: "2012", Year: 2009}},
		{"1903 x265 4k", Query{Title: "1903", Codec: "x265", Resolution: "2160p"}},
		{"station 2049 2017", Query{Title: "station 2049", Year: 2017}},
		{"night harbor 1850", Query{Title: "night harbor 1850"}},
		{"night harbor bluray hevc", Query{Title: "night harbor", Source: "bluray", Codec: "x265"}},
		{"charlotte's web", Query{Title: "charlotte's web"}},
		{"The.Quiet.Valley.S02E05.1080p", Query{Title: "The Quiet Valley", Season: 2, Episode: 5, Resolution: "1080p"}},
		{"Some_Movie_2024", Query{Title: "Some Movie", Year: 2024}},
		{"2024", Query{Title: "2024"}},
		{"s01", Query{Season: 1}},
	}
	for _, tt := range tests {
		if got := ParseQuery(tt.in); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("ParseQuery(%q) = %+v, want %+v", tt.in, got, tt.want)
		}
	}
}

func TestQueryTitle(t *testing.T) {
	title, year, isTV := QueryTitle("Night Harbor 2024 720p")
	if title != "Night Harbor" || year != 2024 || isTV {
		t.Errorf("QueryTitle = %q, %d, %v", title, year, isTV)
	}
	title, year, isTV = QueryTitle("the quiet valley s02")
	if title != "the quiet valley" || year != 0 || !isTV {
		t.Errorf("QueryTitle = %q, %d, %v", title, year, isTV)
	}
}

func TestNormaliseTitle(t *testing.T) {
	tests := map[string]string{
		"Häxan":                "haxan",
		"Mr. & Mrs. Fox":       "mr and mrs fox",
		"Gulliver's Travels":   "gullivers travels",
		"Gulliver’s Travels":   "gullivers travels",
		"D.O.A.":               "doa",
		"The  Quiet__Valley":   "the quiet valley",
		"Caminandes: Llamigos": "caminandes llamigos",
		"A Farewell to Arms":   "a farewell to arms",
		"C0SM0S":               "c0sm0s",
		"!!!":                  "",
		"Fantômas":             "fantomas",
	}
	for in, want := range tests {
		if got := NormaliseTitle(in); got != want {
			t.Errorf("NormaliseTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormaliseInfoHash(t *testing.T) {
	const hexHash = "c9e15763f722f23e98a29decdfae341b98d53056"
	raw, _ := hex.DecodeString(hexHash)
	b32 := base32.StdEncoding.EncodeToString(raw)
	tests := map[string]string{
		hexHash:                            hexHash,
		strings.ToUpper(hexHash):           hexHash,
		" " + hexHash + " ":                hexHash,
		b32:                                hexHash,
		strings.ToLower(b32):               hexHash,
		"urn:btih:" + hexHash:              hexHash,
		"URN:BTIH:" + b32:                  hexHash,
		"":                                 "",
		"not-a-hash":                       "",
		strings.Repeat("z", 40):            "",
		hexHash[:39]:                       "",
		"0123456789abcdef0123456789abcdeg": "",
	}
	for in, want := range tests {
		if got := NormaliseInfoHash(in); got != want {
			t.Errorf("NormaliseInfoHash(%q) = %q, want %q", in, got, want)
		}
	}
	if got := hashFromMagnet("magnet:?xt=urn:btih:" + b32 + "&dn=Sintel&tr=udp%3A%2F%2Ftracker"); got != hexHash {
		t.Errorf("hashFromMagnet = %q, want %q", got, hexHash)
	}
	if got := hashFromMagnet("magnet:?dn=%zz&xt=urn:btih:" + hexHash); got != hexHash {
		t.Errorf("hashFromMagnet with a malformed parameter = %q, want %q", got, hexHash)
	}
	if got := hashFromMagnet("https://example.org/?xt=urn:btih:" + hexHash); got != "" {
		t.Errorf("hashFromMagnet on a non-magnet = %q, want empty", got)
	}
}

func TestReplaceTitle(t *testing.T) {
	tests := []struct{ query, title, want string }{
		{"noc żywych trupów", "Night of the Living Dead", "Night of the Living Dead"},
		{"Samotny jeździec s01e01", "The Lone Ranger", "The Lone Ranger s01e01"},
		{"noc żywych trupów 1968 1080p x265", "Night of the Living Dead", "Night of the Living Dead 1968 1080p x265"},
		{"1080p samotny jeździec season 2", "The Lone Ranger", "1080p The Lone Ranger season 2"},
		{"Samotny.jezdziec.S01E01", "The Lone Ranger", "The Lone Ranger S01E01"},
		{"s01e01", "The Lone Ranger", "The Lone Ranger s01e01"},
		{"1999 2019", "Nineteen Ninety-Nine", "Nineteen Ninety-Nine 2019"},
		{"nosferatu symfonia grozy", "  Nosferatu,   eine Symphonie des Grauens ", "Nosferatu, eine Symphonie des Grauens"},
	}
	for _, tt := range tests {
		if got := ReplaceTitle(tt.query, tt.title); got != tt.want {
			t.Errorf("ReplaceTitle(%q, %q) = %q, want %q", tt.query, tt.title, got, tt.want)
		}
	}
}

func TestNormaliseTitleFoldsLettersWithBuiltInMarks(t *testing.T) {
	if got := NormaliseTitle("Łódź, Noc żywych trupów!"); got != "lodz noc zywych trupow" {
		t.Errorf("NormaliseTitle = %q", got)
	}
}

func TestSignificantWordsAndSharesWord(t *testing.T) {
	if got := SignificantWords("Night of the Living Dead"); !reflect.DeepEqual(got, []string{"night", "living", "dead"}) {
		t.Errorf("SignificantWords = %q", got)
	}
	if got := SignificantWords("The"); !reflect.DeepEqual(got, []string{"the"}) {
		t.Errorf("SignificantWords of stop words only = %q", got)
	}
	if !SharesWord("Brad Sucks: Out of It", "brad sucks") || !SharesWord("Ubuntu 14.04: Everyday Usage", "ubuntu 24.04") ||
		SharesWord("Night of the Living Dead", "noc żywych trupów") || SharesWord("Out of It", "the brad sucks") {
		t.Error("SharesWord")
	}
}
