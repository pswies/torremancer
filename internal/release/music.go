package release

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/autobrr/rls"

	"github.com/pswies/torremancer/internal/config"
)

// musicName is what a release name says when it is read as a music
// release.
type musicName struct {
	artist, album string
	year          int // 0 = unknown
	format        string
	collection    bool
	// audio is set when the name carries an audio mark: an audio format,
	// a bitrate, a bit depth, a sample rate, V0, vinyl or CD.
	audio bool
}

// Year bounds of a music release. The upper bound is next year, as
// releases are listed ahead of their date.
const minMusicYear = 1900

func maxMusicYear() int { return time.Now().Year() + 1 }

// audioFormatWords map a name word to the audio format it names. "aac" is
// a format but not an audio mark, as video names often give it.
var audioFormatWords = map[string]string{
	"flac": config.FormatFLAC, "alac": config.FormatALAC, "ape": config.FormatAPE,
	"wav": config.FormatWAV, "mp3": config.FormatMP3, "aac": config.FormatAAC,
	"ogg": config.FormatOGG, "opus": config.FormatOpus,
}

// editionWords are name words that describe an edition of an album, not
// its title.
var editionWords = map[string]bool{
	"limited": true, "edition": true, "deluxe": true, "remaster": true, "remastered": true,
	"expanded": true, "bonus": true, "anniversary": true, "japanese": true, "digipak": true,
	"reissue": true,
}

// collectionWords mark a discography or a compilation, in normalised form.
var collectionWords = map[string]bool{
	"discography": true, "discografia": true, "дискография": true, "collection": true, "anthology": true,
}

var (
	reDiscWord   = regexp.MustCompile(`^(?:\d+cd|cd\d*)$`)
	reBitrate320 = regexp.MustCompile(`^320(?:k|kbps|kbit|kbits)?$`)
	reAudioRate  = regexp.MustCompile(`^\d{2,4}(?:kbps|kbit|kbits)$`)
	reBitDepth   = regexp.MustCompile(`^(?:16|24|32)bits?$`)
	reSampleRate = regexp.MustCompile(`(?i)\b\d{2,3}(?:[.,\s]\d{1,3})?\s?khz\b`)
	reYearWord   = regexp.MustCompile(`^\d{4}$`)
	reYearRange  = regexp.MustCompile(`\b(\d{4})\s?[-–]\s?(\d{4})\b`)
	reBracketed  = regexp.MustCompile(`\[[^\]]*\]?|\([^)]*\)?|\{[^}]*\}?`)
	reSceneWords = regexp.MustCompile(`^[\p{L}\p{N}._]+(?:-[\p{L}\p{N}._]+)+$`)
	reSpacedDash = regexp.MustCompile(`\s+[-–—]+\s+|\s+[-–—]+$|^[-–—]+\s+`)
)

// parseMusic reads name, already parsed by the release parser as r, as a
// music release.
//
// Everything from " | " on is a description, not part of the name; only
// the audio marks are read from it.
func parseMusic(name string, r rls.Release) musicName {
	var m musicName
	words := splitWords(name)
	m.format, m.audio = audioFormat(words)
	if reSampleRate.MatchString(name) {
		m.audio = true
	}
	if head, _, ok := strings.Cut(name, " | "); ok {
		name = head
		r = rls.ParseString(head)
	}
	m.year = musicYear(name, r)
	m.artist, m.album = artistAndAlbum(name, r)
	m.collection = isCollection(name, m.artist)
	return m
}

// audioFormat returns the audio format the name words give and whether
// they carry an audio mark. MP3 with a 320 bitrate is "mp3-320" and with V0
// "mp3-v0"; a bitrate of 320 or V0 without a format means MP3. The first
// format named wins.
func audioFormat(words []string) (format string, audio bool) {
	var rate320, v0 bool
	for _, w := range words {
		if f, ok := audioFormatWords[w]; ok {
			if format == "" {
				format = f
			}
			audio = audio || f != config.FormatAAC
		}
		switch {
		case w == "v0":
			v0, audio = true, true
		case reBitrate320.MatchString(w):
			rate320 = true
			audio = audio || w != "320"
		case reAudioRate.MatchString(w), reBitDepth.MatchString(w), reDiscWord.MatchString(w), w == "vinyl":
			audio = true
		}
	}
	switch {
	case format == config.FormatMP3 && rate320, format == "" && rate320 && audio:
		format = config.FormatMP3320
	case format == config.FormatMP3 && v0, format == "" && v0:
		format = config.FormatMP3V0
	}
	return format, audio
}

// musicYear returns the year of a music release: the parser's year when it
// is a plausible one, otherwise the first plausible four-digit number in
// the name, or 0.
func musicYear(name string, r rls.Release) int {
	if validMusicYear(r.Year) {
		return r.Year
	}
	for _, w := range splitWords(name) {
		if reYearWord.MatchString(w) {
			if y := atoi(w); validMusicYear(y) {
				return y
			}
		}
	}
	return 0
}

func validMusicYear(y int) bool {
	return y >= minMusicYear && y <= maxMusicYear()
}

// artistAndAlbum splits a music release name into its artist and album.
// The release parser's split is used when it gives both and the name has a
// separator; otherwise the name is split at its first separator, " - " or
// the scene form's "-" between words, once bracketed text is cut. A part
// made only of numbers, such as a year or a date ("2008 05 05"), is
// skipped, unless it is the last of two parts ("Paper Comet - 1999"), and the
// parts after one whose title ends at a tag are tags too. Without a
// separator the artist is empty and the whole cleaned name is the album.
func artistAndAlbum(name string, r rls.Release) (artist, album string) {
	segments := musicSegments(name)
	if len(segments) > 1 && r.Type == rls.Music && r.Artist != "" && r.Title != "" {
		artist, _ = cleanMusicPart(r.Artist)
		album, _ = cleanMusicPart(r.Title)
		if artist != "" && album != "" {
			return artist, album
		}
	}
	var parts []string
	for _, s := range segments {
		c, cut := cleanMusicPart(s)
		if c != "" {
			parts = append(parts, c)
		}
		if cut {
			break
		}
	}
	if len(parts) == 2 && !isNumbersOnly(parts[0]) && isNumbersOnly(parts[1]) {
		return parts[0], parts[1]
	}
	titled := slices.DeleteFunc(slices.Clone(parts), isNumbersOnly)
	if len(titled) > 0 {
		parts = titled
	}
	switch len(parts) {
	case 0:
		return "", ""
	case 1:
		return "", parts[0]
	}
	return parts[0], parts[1]
}

// musicSegments cuts bracketed text from a name and splits it at its
// separators. A name without spaces in the scene form
// ("Artist_Name-Album_Title-2010-GROUP") splits at every "-", its
// underscores and dots read as spaces.
func musicSegments(name string) []string {
	s := strings.TrimSpace(name)
	if !strings.ContainsAny(s, " \t") && reSceneWords.MatchString(s) {
		s = strings.NewReplacer("_", " ", ".", " ").Replace(s)
		return strings.Split(s, "-")
	}
	if !strings.ContainsAny(s, " \t") {
		s = strings.NewReplacer("_", " ", ".", " ").Replace(s)
	}
	s = reBracketed.ReplaceAllString(s, " ")
	return reSpacedDash.Split(s, -1)
}

// cleanMusicPart returns one part of a music name without its edition
// words and the audio marks in front of its first word, and without
// everything from the first year, audio mark or release tag that follows;
// cut reports whether such a tag ended it. Punctuation around words is
// dropped; the words keep their spelling.
func cleanMusicPart(s string) (text string, cut bool) {
	s = reBracketed.ReplaceAllString(s, " ")
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || r == ',' || r == ';' || r == '_' || r == '/' || r == '+'
	})
	var out []string
	for _, f := range fields {
		f = strings.TrimFunc(f, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		if f == "" {
			continue
		}
		w := strings.ToLower(f)
		if editionWords[w] || reDiscWord.MatchString(w) || len(out) == 0 && isAudioMark(w) {
			continue
		}
		if len(out) > 0 && isMusicTag(w) {
			cut = true
			break
		}
		out = append(out, f)
	}
	return strings.Join(out, " "), cut
}

// isMusicTag reports whether a lowercase word ends the title part of a
// music name: a plausible year, an audio mark, a web source or a video
// resolution.
func isMusicTag(w string) bool {
	if reYearWord.MatchString(w) && validMusicYear(atoi(w)) {
		return true
	}
	return isAudioMark(w) || webSourceWords[w] || reResolution.MatchString(w)
}

// webSourceWords are the name words of a web source, which music releases
// share with video ones.
var webSourceWords = map[string]bool{"web": true, "web-dl": true, "webdl": true, "webrip": true}

// isAudioMark reports whether a lowercase word is an audio format, V0,
// vinyl, a bitrate, a bit depth or a sample rate.
func isAudioMark(w string) bool {
	if _, ok := audioFormatWords[w]; ok {
		return true
	}
	return w == "v0" || w == "vinyl" || reAudioRate.MatchString(w) || reBitDepth.MatchString(w) ||
		reBitrate320.MatchString(w) && w != "320" || strings.HasSuffix(w, "khz")
}

// isNumbersOnly reports whether a name part holds digits and separators
// only, such as a year or a date.
func isNumbersOnly(s string) bool {
	digits := false
	for _, r := range s {
		switch {
		case unicode.IsDigit(r):
			digits = true
		case r == ' ' || r == '.' || r == '-' || r == '/':
		default:
			return false
		}
	}
	return digits
}

// isCollection reports whether a music name is a discography or a
// compilation: it says so, it gives a range of years, or its artist is
// Various Artists.
func isCollection(name, artist string) bool {
	norm := NormaliseTitle(name)
	words := strings.Fields(norm)
	if slices.ContainsFunc(words, func(w string) bool { return collectionWords[w] }) ||
		strings.Contains(" "+norm+" ", " complete albums ") || isVariousArtists(artist) {
		return true
	}
	for _, m := range reYearRange.FindAllStringSubmatch(name, -1) {
		from, to := atoi(m[1]), atoi(m[2])
		if validMusicYear(from) && validMusicYear(to) && from < to {
			return true
		}
	}
	return false
}

func isVariousArtists(artist string) bool {
	switch NormaliseTitle(artist) {
	case "va", "various artists", "various":
		return true
	}
	return false
}

// collectionFillerWords stand around the collection words in the names of
// discographies ("Full Discography", "Discography LOSSY") and do not name
// the artist.
var collectionFillerWords = map[string]bool{
	"full": true, "complete": true, "lossy": true, "lossless": true, "studio": true,
	"albums": true, "album": true, "official": true,
}

// withoutCollectionWords returns title without the words that mark a
// collection, the filler words around them, audio marks, years and ranges
// of years, compared in normalised form. What remains of a collection name
// without a separator is its artist.
func withoutCollectionWords(title string) string {
	title = reYearRange.ReplaceAllString(title, " ")
	var out []string
	for _, f := range strings.Fields(title) {
		n := NormaliseTitle(f)
		if collectionWords[n] || collectionFillerWords[n] || isAudioMark(n) ||
			reYearWord.MatchString(n) && validMusicYear(atoi(n)) {
			continue
		}
		out = append(out, f)
	}
	return strings.Join(out, " ")
}

// wantsCollection reports whether query words ask for a collection.
func wantsCollection(words []string) bool {
	for i, w := range words {
		if collectionWords[w] || w == "complete" && i+1 < len(words) && words[i+1] == "albums" {
			return true
		}
	}
	return false
}

// hasVideoMark reports whether a parsed name carries a video attribute or
// a season or an episode. A web source alone is no video mark in a name
// that gives an audio format other than AAC, as music is sold on the web
// too ("Artist-Album-WEB-FLAC-2020-GRP").
func (p *Parsed) hasVideoMark() bool {
	if p.Resolution != "" || slices.Contains(config.KnownCodecs, p.Codec) || p.tvLike {
		return true
	}
	web := p.Source == config.SourceWebDL || p.Source == config.SourceWebRip
	if web && p.Format != "" && p.Format != config.FormatAAC {
		return false
	}
	return p.Source != ""
}
