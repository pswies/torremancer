package indexer

import (
	"unicode/utf8"
)

// cp1252High maps the characters Windows-1252 assigns to bytes 0x80-0x9F
// back to those bytes.
var cp1252High = map[rune]byte{
	'€': 0x80, '‚': 0x82, 'ƒ': 0x83, '„': 0x84, '…': 0x85, '†': 0x86, '‡': 0x87,
	'ˆ': 0x88, '‰': 0x89, 'Š': 0x8a, '‹': 0x8b, 'Œ': 0x8c, 'Ž': 0x8e,
	'‘': 0x91, '’': 0x92, '“': 0x93, '”': 0x94, '•': 0x95, '–': 0x96, '—': 0x97,
	'˜': 0x98, '™': 0x99, 'š': 0x9a, '›': 0x9b, 'œ': 0x9c, 'ž': 0x9e, 'Ÿ': 0x9f,
}

// repairMojibake undoes one round of a common site bug: UTF-8 text decoded
// as Windows-1252 and encoded as UTF-8 again, which turns "Синтел" into
// "Ð¡Ð¸Ð½Ñ‚ÐµÐ»" and "─" into "â”€". The bytes Windows-1252 leaves
// undefined (0x81, 0x8D, 0x8F, 0x90, 0x9D) arrive as the C1 controls of the
// same value, so s must not have been through sanitize.Text yet.
//
// The repair is all or nothing, so legitimate accented text is never
// altered: s must contain a typical lead character (U+00C2-U+00F4), every
// non-ASCII character must map back to a single byte, those bytes must be
// valid UTF-8, and the result must be shorter. A string that is only partly
// double-encoded fails the mapping or validity test and is left as it is.
func repairMojibake(s string) string {
	lead := false
	for _, r := range s {
		if r >= 0xc2 && r <= 0xf4 {
			lead = true
			break
		}
	}
	if !lead {
		return s
	}
	b := make([]byte, 0, len(s))
	for _, r := range s {
		switch {
		case r < 0x80, r == 0x81, r == 0x8d, r == 0x8f, r == 0x90, r == 0x9d, r >= 0xa0 && r <= 0xff:
			b = append(b, byte(r)) //nolint:gosec // every case is below 0x100
		default:
			c, ok := cp1252High[r]
			if !ok {
				return s
			}
			b = append(b, c)
		}
	}
	if !utf8.Valid(b) || utf8.RuneCount(b) >= utf8.RuneCountInString(s) {
		return s
	}
	return string(b)
}
