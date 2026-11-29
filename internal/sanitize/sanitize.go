// Package sanitize makes text from remote sources safe to print on a terminal.
package sanitize

import (
	"bytes"
	"unicode/utf8"
)

const (
	esc = 0x1b
	bel = 0x07
	// C1 control codes that open escape sequences in 8-bit form.
	c1DCS = 0x90
	c1SOS = 0x98
	c1CSI = 0x9b
	c1ST  = 0x9c
	c1OSC = 0x9d
	c1PM  = 0x9e
	c1APC = 0x9f
)

// Text returns s with every terminal escape sequence, control character and
// bidirectional formatting character removed. A run of whitespace containing
// a line break or tab becomes one space, invalid UTF-8 becomes U+FFFD, and
// the result is trimmed of spaces. All other Unicode, including emoji joiners
// and combining marks, is kept.
func Text(s string) string {
	if isPlain(s) {
		return s
	}
	buf := make([]byte, 0, len(s))
	collapsing := false
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == esc:
			i = skipEscape(s, i+size)
			continue
		case r == c1CSI:
			i = skipCSI(s, i+size)
			continue
		case r == c1OSC || r == c1DCS || r == c1SOS || r == c1PM || r == c1APC:
			i = skipString(s, i+size)
			continue
		case isSpaceLike(r):
			buf = bytes.TrimRight(buf, " ")
			collapsing = true
		case r == ' ' && collapsing:
		case isControl(r) || isBidi(r):
		default:
			if collapsing {
				buf = append(buf, ' ')
				collapsing = false
			}
			buf = utf8.AppendRune(buf, r)
		}
		i += size
	}
	return string(bytes.Trim(buf, " "))
}

// isPlain reports whether s is printable ASCII without surrounding spaces,
// the common case that needs no rewriting.
func isPlain(s string) bool {
	if s == "" {
		return true
	}
	if s[0] == ' ' || s[len(s)-1] == ' ' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

func isSpaceLike(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', '\u0085', '\u2028', '\u2029':
		return true
	}
	return false
}

func isControl(r rune) bool {
	return r < 0x20 || (r >= 0x7f && r <= 0x9f)
}

// isBidi reports bidirectional formatting characters, which can reorder
// how the surrounding text is displayed.
func isBidi(r rune) bool {
	switch {
	case r == '\u061c', r == '\u200e', r == '\u200f':
		return true
	case r >= '\u202a' && r <= '\u202e':
		return true
	case r >= '\u2066' && r <= '\u2069':
		return true
	}
	return false
}

// skipEscape returns the index just past the escape sequence whose ESC byte
// ends at i.
func skipEscape(s string, i int) int {
	if i >= len(s) {
		return i
	}
	switch s[i] {
	case '[':
		return skipCSI(s, i+1)
	case ']', 'P', 'X', '^', '_':
		return skipString(s, i+1)
	}
	// nF sequences: intermediate bytes 0x20-0x2F, then one final byte.
	for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
		i++
	}
	if i < len(s) && s[i] >= 0x30 && s[i] <= 0x7e {
		i++
	}
	return i
}

// skipCSI returns the index just past a control sequence body starting at i:
// parameter bytes 0x30-0x3F, intermediate bytes 0x20-0x2F, final byte
// 0x40-0x7E. A malformed sequence ends at the first byte outside those ranges.
func skipCSI(s string, i int) int {
	for i < len(s) && s[i] >= 0x30 && s[i] <= 0x3f {
		i++
	}
	for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
		i++
	}
	if i < len(s) && s[i] >= 0x40 && s[i] <= 0x7e {
		i++
	}
	return i
}

// skipString returns the index just past a control string (OSC, DCS, SOS, PM,
// APC) starting at i. The string ends at BEL, ESC \, or the 8-bit ST; an
// unterminated string runs to the end of s.
func skipString(s string, i int) int {
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch r {
		case bel, c1ST:
			return i + size
		case esc:
			if i+1 < len(s) && s[i+1] == '\\' {
				return i + 2
			}
			// ESC without a backslash aborts the string and starts a new
			// sequence, which the caller handles.
			return i
		}
		i += size
	}
	return i
}
