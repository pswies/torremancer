package sanitize

import (
	"strings"
	"testing"
	"unicode"
)

func TestText(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"plain ascii", "Sintel.2010.1080p.WEB-DL.x264", "Sintel.2010.1080p.WEB-DL.x264"},
		{"unicode kept", "Häxan (1922) 吸血鬼ノスフェラトゥ Носферату", "Häxan (1922) 吸血鬼ノスフェラトゥ Носферату"},
		{"emoji with joiner kept", "family 👨\u200d👩\u200d👧 ok", "family 👨\u200d👩\u200d👧 ok"},
		{"combining mark kept", "Cafe\u0301", "Cafe\u0301"},
		{"surrounding spaces trimmed", "  title  ", "title"},
		{"inner spaces kept", "a  b", "a  b"},
		{"newline to space", "line1\nline2", "line1 line2"},
		{"crlf to one space", "line1\r\nline2", "line1 line2"},
		{"tabs and spaces collapse", "a \t\n  b", "a b"},
		{"leading newline dropped", "\n\ttitle", "title"},
		{"trailing newline dropped", "title\r\n", "title"},
		{"unicode line separators", "a\u2028b\u2029c\u0085d", "a b c d"},
		{"nul and bell removed", "a\x00b\x07c", "abc"},
		{"backspace removed", "evil\bgood", "evilgood"},
		{"delete removed", "a\x7fb", "ab"},
		{"csi colour removed", "\x1b[31mred\x1b[0m text", "red text"},
		{"csi cursor move removed", "a\x1b[2;5Hb\x1b[Kc", "abc"},
		{"csi private mode removed", "a\x1b[?1049hb", "ab"},
		{"csi with intermediate removed", "a\x1b[1 qb", "ab"},
		{"osc title with bel removed", "\x1b]0;pwned\x07title", "title"},
		{"osc title with st removed", "\x1b]2;pwned\x1b\\title", "title"},
		{"osc hyperlink removed", "\x1b]8;;https://evil.example\x1b\\click\x1b]8;;\x1b\\", "click"},
		{"unterminated osc removed to end", "safe\x1b]0;rest of string", "safe"},
		{"osc aborted by new escape", "a\x1b]0;x\x1b[31mb", "ab"},
		{"dcs removed", "a\x1bPq#0;2;0;0;0\x1b\\b", "ab"},
		{"apc removed", "a\x1b_payload\x1b\\b", "ab"},
		{"pm removed", "a\x1b^payload\x07b", "ab"},
		{"sos removed", "a\x1bXpayload\x1b\\b", "ab"},
		{"two-byte escape removed", "a\x1bcb", "ab"},
		{"charset designation removed", "a\x1b(0b", "ab"},
		{"keypad mode removed", "a\x1b=b", "ab"},
		{"lone esc at end removed", "abc\x1b", "abc"},
		{"lone esc bracket at end removed", "abc\x1b[", "abc"},
		{"c1 csi removed", "a\u009b31mb", "ab"},
		{"c1 osc removed", "a\u009d0;title\u009cb", "ab"},
		{"c1 dcs removed", "a\u0090data\u009cb", "ab"},
		{"other c1 removed", "a\u0085\u0084\u008eb", "a b"},
		{"bidi override removed", "file\u202egpj.exe", "filegpj.exe"},
		{"bidi isolates removed", "a\u2066b\u2067c\u2068d\u2069e", "abcde"},
		{"bidi marks removed", "a\u200eb\u200fc\u061cd", "abcd"},
		{"bidi embeddings removed", "a\u202ab\u202bc\u202cd\u202de", "abcde"},
		{"invalid utf8 replaced", "a\xffb", "a\uFFFDb"},
		{"raw 8-bit csi byte replaced", "a\x9b31mb", "a\uFFFD31mb"},
		{"controls between spaces", "a \x01 b", "a  b"},
		{"escape inside collapse", "a\n\x1b[0m\nb", "a b"},
		{"only controls", "\x1b[0m\x00\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Text(tt.in); got != tt.want {
				t.Errorf("Text(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestTextNeverEmitsControls checks the core guarantee on arbitrary input:
// no output rune can drive the terminal.
func TestTextNeverEmitsControls(t *testing.T) {
	inputs := []string{
		"\x1b\x1b\x1b[[[\x9b\x9d",
		strings.Repeat("\x1b]", 50),
		"\u009b\u009d\u0090\u0098\u009e\u009f",
		"a\x1b[" + strings.Repeat("9", 1000) + "mb",
	}
	for b := range 256 {
		inputs = append(inputs, "x"+string(rune(b))+"y", "x"+string([]byte{byte(b)})+"y")
	}
	for _, in := range inputs {
		for _, r := range Text(in) {
			if r != ' ' && (unicode.IsControl(r) || isBidi(r) || isSpaceLike(r)) {
				t.Errorf("Text(%q) contains %U", in, r)
			}
		}
	}
}

func FuzzText(f *testing.F) {
	f.Add("\x1b[31mred\x1b]0;t\x07\u202e")
	f.Fuzz(func(t *testing.T, in string) {
		out := Text(in)
		for _, r := range out {
			if unicode.IsControl(r) || isBidi(r) || isSpaceLike(r) {
				t.Fatalf("Text(%q) = %q contains %U", in, out, r)
			}
		}
		if Text(out) != out {
			t.Fatalf("Text is not idempotent on %q", in)
		}
	})
}
