package subtitles

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/wlynxg/chardet"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/encoding/ianaindex"
	"golang.org/x/text/encoding/unicode"
)

var (
	bomUTF8    = []byte{0xef, 0xbb, 0xbf}
	bomUTF16LE = []byte{0xff, 0xfe}
	bomUTF16BE = []byte{0xfe, 0xff}
)

// legacyCodepages are the 8-bit code pages subtitles in a language are
// usually written in, most common first. Detection of single-byte encodings
// from statistics alone often settles on a Western code page for Central
// European or Cyrillic text; the language of the subtitle decides between
// the plausible ones.
var legacyCodepages = map[string][]*charmap.Charmap{
	"pl": {charmap.Windows1250, charmap.ISO8859_2},
	"cs": {charmap.Windows1250, charmap.ISO8859_2},
	"sk": {charmap.Windows1250, charmap.ISO8859_2},
	"hu": {charmap.Windows1250, charmap.ISO8859_2},
	"sl": {charmap.Windows1250, charmap.ISO8859_2},
	"hr": {charmap.Windows1250, charmap.ISO8859_2},
	"bs": {charmap.Windows1250, charmap.ISO8859_2},
	"ro": {charmap.Windows1250, charmap.ISO8859_16},
	"ru": {charmap.Windows1251, charmap.KOI8R},
	"uk": {charmap.Windows1251, charmap.KOI8U},
	"bg": {charmap.Windows1251},
	"be": {charmap.Windows1251},
	"mk": {charmap.Windows1251},
	"sr": {charmap.Windows1251, charmap.Windows1250},
	"el": {charmap.Windows1253, charmap.ISO8859_7},
	"tr": {charmap.Windows1254, charmap.ISO8859_9},
	"he": {charmap.Windows1255, charmap.ISO8859_8},
	"ar": {charmap.Windows1256, charmap.ISO8859_6},
	"fa": {charmap.Windows1256},
	"lt": {charmap.Windows1257, charmap.ISO8859_13},
	"lv": {charmap.Windows1257, charmap.ISO8859_13},
	"et": {charmap.Windows1257, charmap.ISO8859_15},
	"th": {charmap.Windows874},
	"vi": {charmap.Windows1258},
}

// toUTF8 returns data as UTF-8 without a byte order mark, and the name of
// the encoding it was read as. Valid UTF-8 is otherwise returned unchanged.
// UTF-16 is recognised by its byte order mark. Anything else is detected
// statistically, with lang (the subtitle's configured language code)
// choosing among the code pages usual for that language.
func toUTF8(data []byte, lang string) ([]byte, string, error) {
	out, enc, err := decodeUTF8(data, lang)
	if err != nil {
		return nil, "", err
	}
	return bytes.TrimPrefix(out, bomUTF8), enc, nil
}

func decodeUTF8(data []byte, lang string) ([]byte, string, error) {
	switch {
	case bytes.HasPrefix(data, bomUTF8) && utf8.Valid(data):
		return data, "UTF-8", nil
	case bytes.HasPrefix(data, bomUTF16LE):
		out, err := unicode.UTF16(unicode.LittleEndian, unicode.ExpectBOM).NewDecoder().Bytes(data)
		return out, "UTF-16LE", err
	case bytes.HasPrefix(data, bomUTF16BE):
		out, err := unicode.UTF16(unicode.BigEndian, unicode.ExpectBOM).NewDecoder().Bytes(data)
		return out, "UTF-16BE", err
	case utf8.Valid(data):
		return data, "UTF-8", nil
	}

	result := chardet.Detect(data)
	enc, name := lookupEncoding(result.Encoding)
	if cps := legacyCodepages[primaryLanguage(lang)]; len(cps) > 0 {
		if cm, ok := enc.(*charmap.Charmap); !ok || !containsCharmap(cps, cm) {
			enc, name = bestCodepage(data, cps)
		}
	}
	if enc == nil {
		return nil, "", fmt.Errorf("unknown text encoding %q", result.Encoding)
	}
	out, err := enc.NewDecoder().Bytes(data)
	if err != nil {
		return nil, "", fmt.Errorf("decoding %s: %w", name, err)
	}
	if !utf8.Valid(out) {
		return nil, "", errors.New("decoded text is not valid UTF-8")
	}
	return out, name, nil
}

func lookupEncoding(label string) (encoding.Encoding, string) {
	if label == "" {
		return nil, ""
	}
	if enc, err := htmlindex.Get(label); err == nil {
		name, _ := htmlindex.Name(enc)
		return enc, name
	}
	if enc, err := ianaindex.IANA.Encoding(label); err == nil && enc != nil {
		return enc, label
	}
	return nil, ""
}

func primaryLanguage(code string) string {
	p, _, _ := strings.Cut(strings.ToLower(code), "-")
	return p
}

func containsCharmap(list []*charmap.Charmap, cm *charmap.Charmap) bool {
	for _, c := range list {
		if c == cm {
			return true
		}
	}
	return false
}

// bestCodepage picks, among a language's usual code pages, the one under
// which data decodes to the fewest characters that are unusual in text:
// C1 controls and symbols that only occur when the wrong table is used.
func bestCodepage(data []byte, cps []*charmap.Charmap) (encoding.Encoding, string) {
	best, bestBad := cps[0], -1
	for _, cm := range cps {
		out, err := cm.NewDecoder().Bytes(data)
		if err != nil {
			continue
		}
		bad := 0
		for _, r := range string(out) {
			if isUnusualRune(r) {
				bad++
			}
		}
		if bestBad < 0 || bad < bestBad {
			best, bestBad = cm, bad
		}
	}
	name := best.String()
	return best, name
}

// isUnusualRune reports characters that rarely appear in subtitle text but
// are what a misread 8-bit letter typically turns into.
func isUnusualRune(r rune) bool {
	switch {
	case r >= 0x80 && r <= 0x9f, r == utf8.RuneError:
		return true
	case r == '¤', r == '¦', r == '¨', r == '¬', r == '¯', r == '´', r == '¸', r == '±', r == 'µ', r == '¶', r == '·':
		return true
	case r == '˘', r == '˛', r == '˝', r == 'ˇ', r == '˙':
		return true
	}
	return false
}
