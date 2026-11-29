package release

import (
	"encoding/base32"
	"encoding/hex"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// NormaliseTitle reduces a title to the form used to compare titles:
// lowercase, diacritics removed (including letters such as "ł" that carry
// their mark in the letter itself), apostrophes dropped ("Gulliver's" = "Gullivers"),
// "&" spelled "and", every other non-alphanumeric character a word break,
// and runs of single letters joined ("D.O.A." = "DOA"). Words are
// separated by one space.
func NormaliseTitle(s string) string {
	var b strings.Builder
	for _, r := range norm.NFKD.String(s) {
		switch {
		case unicode.Is(unicode.Mn, r):
		case r == '\'' || r == '’' || r == '`':
		case r == '&':
			b.WriteString(" and ")
		case foldedLetters[r] != 0:
			b.WriteRune(foldedLetters[r])
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(unicode.ToLower(r))
		default:
			b.WriteByte(' ')
		}
	}
	return strings.Join(joinInitials(strings.Fields(b.String())), " ")
}

// foldedLetters maps letters whose mark Unicode decomposition does not
// remove to their base letter.
var foldedLetters = map[rune]rune{
	'ł': 'l', 'Ł': 'l', 'đ': 'd', 'Đ': 'd', 'ø': 'o', 'Ø': 'o', 'ħ': 'h', 'Ħ': 'h',
}

// joinInitials merges consecutive one-letter words into one word.
func joinInitials(words []string) []string {
	out := words[:0]
	for i := 0; i < len(words); {
		j := i
		for j < len(words) && isInitial(words[j]) {
			j++
		}
		if j-i >= 2 {
			out = append(out, strings.Join(words[i:j], ""))
			i = j
			continue
		}
		out = append(out, words[i])
		i++
	}
	return out
}

func isInitial(w string) bool {
	r := []rune(w)
	return len(r) == 1 && unicode.IsLetter(r[0])
}

// titleWords returns the words of the normalised form of s.
func titleWords(s string) []string {
	return strings.Fields(NormaliseTitle(s))
}

// stopWords do not on their own make a title match the query.
var stopWords = map[string]bool{
	"the": true, "a": true, "an": true, "and": true, "of": true,
	"in": true, "on": true, "to": true, "at": true, "for": true,
}

// SignificantWords returns the normalised words of a title without
// articles and other stop words, or every word when the title has nothing
// else.
func SignificantWords(title string) []string {
	words := titleWords(title)
	significant := slices.DeleteFunc(slices.Clone(words), func(w string) bool { return stopWords[w] })
	if len(significant) == 0 {
		return words
	}
	return significant
}

// SharesWord reports whether other contains a significant word of title,
// compared in normalised form.
func SharesWord(other, title string) bool {
	words := titleWords(other)
	return slices.ContainsFunc(SignificantWords(title), func(w string) bool { return slices.Contains(words, w) })
}

// NormaliseInfoHash returns h as 40 lowercase hex digits. It accepts hex in
// either case and the 32-character base32 form used by some magnet links,
// with or without a "urn:btih:" prefix. It returns "" for anything else.
func NormaliseInfoHash(h string) string {
	h = strings.TrimSpace(h)
	if len(h) > len("urn:btih:") && strings.EqualFold(h[:len("urn:btih:")], "urn:btih:") {
		h = h[len("urn:btih:"):]
	}
	switch len(h) {
	case 40:
		if b, err := hex.DecodeString(h); err == nil {
			return hex.EncodeToString(b)
		}
	case 32:
		if b, err := base32.StdEncoding.DecodeString(strings.ToUpper(h)); err == nil && len(b) == 20 {
			return hex.EncodeToString(b)
		}
	}
	return ""
}

// MagnetInfoHash returns the BitTorrent v1 info-hash carried by a magnet
// link as 40 lowercase hex digits, or "".
func MagnetInfoHash(magnet string) string { return hashFromMagnet(magnet) }

// hashFromMagnet returns the normalised BitTorrent v1 info-hash carried by a
// magnet link, or "".
func hashFromMagnet(magnet string) string {
	if !strings.HasPrefix(strings.ToLower(magnet), "magnet:?") {
		return ""
	}
	// ParseQuery keeps every well-formed parameter even when another one is
	// malformed, so its error is not a reason to give up.
	values, _ := url.ParseQuery(magnet[len("magnet:?"):])
	for _, xt := range values["xt"] {
		if h := NormaliseInfoHash(xt); h != "" {
			return h
		}
	}
	return ""
}
