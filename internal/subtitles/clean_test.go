package subtitles

import (
	"strings"
	"testing"
)

// realAdCue is the first cue of a Polish subtitle served by the
// opensubtitles.org REST API.
const realAdCue = "1\n00:00:06,000 --> 00:00:12,000\nNaciśnij play. Napisy się pojawiają.\nPonad 200 języków. Jedna aplikacja:  tryray.app\n"

func TestCleanSRTRemovesRealAdvertisement(t *testing.T) {
	in := realAdCue + "\n" +
		"2\n00:01:00,000 --> 00:01:02,000\nGdzie jest smok?\n\n" +
		"3\n00:01:03,000 --> 00:01:05,000\nNie wiem.\n"
	want := "1\n00:01:00,000 --> 00:01:02,000\nGdzie jest smok?\n\n" +
		"2\n00:01:03,000 --> 00:01:05,000\nNie wiem.\n"
	got, removed := cleanSRT([]byte(in))
	if string(got) != want || removed != 1 {
		t.Errorf("got %d removed:\n%q\nwant\n%q", removed, got, want)
	}
}

func TestCleanSRTEdges(t *testing.T) {
	cue := func(n int, text string) string {
		return strings.Join([]string{itoa(n), "00:00:0" + itoa(n) + ",000 --> 00:00:0" + itoa(n) + ",500", text}, "\n") + "\n"
	}
	tests := []struct {
		name    string
		cues    []string
		removed int
		keep    []string // texts left, in order
	}{
		{"clean file untouched", []string{"Hello", "How are you?", "Fine.", "Bye"}, 0, nil},
		{"middle cue with a domain kept", []string{"Hello", "a", "Go to example.com now", "b", "Bye"}, 0, nil},
		{
			"ads at both ends",
			[]string{"Subtitles by SomeGroup", "Hello", "a", "b", "Bye", "Downloaded from www.subs.example"},
			2,
			[]string{"Hello", "a", "b", "Bye"},
		},
		{"second cue url", []string{"Hello", "https://x.example/sub", "a", "b", "c", "Bye"}, 1, []string{"Hello", "a", "b", "c", "Bye"}},
		{"known phrases", []string{"Advertise your product or brand here", "Hello", "a", "Support us and become VIP member", "YIFY"}, 3, []string{"Hello", "a"}},
		{"never empties the file", []string{"Visit opensubtitles today", "www.example.org"}, 0, nil},
		{"words containing tld-like text kept", []string{"analysts say", "Hello. Done", "a", "b", "c"}, 0, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var in strings.Builder
			for i, text := range tt.cues {
				if i > 0 {
					in.WriteString("\n")
				}
				in.WriteString(cue(i+1, text))
			}
			got, removed := cleanSRT([]byte(in.String()))
			if removed != tt.removed {
				t.Fatalf("removed %d, want %d:\n%s", removed, tt.removed, got)
			}
			if removed == 0 {
				if string(got) != in.String() {
					t.Fatalf("file changed although nothing was removed:\n%q", got)
				}
				return
			}
			blocks := strings.Split(strings.TrimSpace(string(got)), "\n\n")
			if len(blocks) != len(tt.keep) {
				t.Fatalf("got %d cues:\n%s", len(blocks), got)
			}
			for i, b := range blocks {
				lines := strings.Split(b, "\n")
				if lines[0] != itoa(i+1) || lines[2] != tt.keep[i] {
					t.Errorf("cue %d = %q, want number %d text %q", i, b, i+1, tt.keep[i])
				}
			}
		})
	}
}

func TestCleanSRTKeepsCRLF(t *testing.T) {
	in := strings.ReplaceAll(realAdCue+"\n2\n00:01:00,000 --> 00:01:02,000\nGdzie jest smok?\n", "\n", "\r\n")
	got, removed := cleanSRT([]byte(in))
	if removed != 1 {
		t.Fatalf("removed %d", removed)
	}
	if want := "1\r\n00:01:00,000 --> 00:01:02,000\r\nGdzie jest smok?\r\n"; string(got) != want {
		t.Errorf("got %q, want %q", got, want)
	}
	clean := "1\r\n00:00:01,000 --> 00:00:02,000\r\nHi\r\n\r\n2\r\n00:00:03,000 --> 00:00:04,000\r\nBye\r\n"
	if got, _ := cleanSRT([]byte(clean)); string(got) != clean {
		t.Errorf("clean CRLF file changed: %q", got)
	}
}

func itoa(n int) string { return string(rune('0' + n)) }
