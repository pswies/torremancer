package subtitles

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"
)

// adEdgeCues is how many cues at each end of a file are checked for
// advertisements. Subtitle sites insert their notices there; dialogue in
// the middle is never touched.
const adEdgeCues = 2

var (
	reAdLink = regexp.MustCompile(`(?i)https?://|\bwww\.|\b[a-z0-9-]+\.(?:com|org|net|app|io|tv|co|me|ru|pl)\b`)
	reAdText = regexp.MustCompile(`(?i)\bopensubtitles\b|advertise your product|support us and become vip|\bsubtitles by\b|\bdownloaded from\b|\byts\b|\byify\b`)
)

// srtCue is one SubRip cue: its lines without line endings.
type srtCue struct {
	lines []string
}

// isAd reports whether the cue's text, after its number and timing lines,
// carries a link or a known subtitle-site notice.
func (c srtCue) isAd() bool {
	for i, l := range c.lines {
		if (i == 0 && isDigits(strings.TrimSpace(l))) || strings.Contains(l, "-->") {
			continue
		}
		if reAdLink.MatchString(l) || reAdText.MatchString(l) {
			return true
		}
	}
	return false
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// cleanSRT removes advertisement cues from the first and last adEdgeCues
// cues of a SubRip file, renumbers the rest, and reports how many it
// removed. It returns data unchanged when no cue is removed, and never
// removes every cue. The file's line ending style (LF or CRLF) is kept.
func cleanSRT(data []byte) ([]byte, int) {
	eol := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		eol = "\r\n"
	}
	var cues []srtCue
	var cur []string
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			if len(cur) > 0 {
				cues = append(cues, srtCue{lines: cur})
				cur = nil
			}
			continue
		}
		cur = append(cur, line)
	}
	if len(cur) > 0 {
		cues = append(cues, srtCue{lines: cur})
	}

	drop := make(map[int]bool)
	for i := range cues {
		if (i < adEdgeCues || i >= len(cues)-adEdgeCues) && cues[i].isAd() {
			drop[i] = true
		}
	}
	if len(drop) == 0 || len(drop) == len(cues) {
		return data, 0
	}

	var b strings.Builder
	n := 0
	for i, c := range cues {
		if drop[i] {
			continue
		}
		n++
		if n > 1 {
			b.WriteString(eol)
		}
		for j, l := range c.lines {
			if j == 0 && isDigits(strings.TrimSpace(l)) {
				l = strconv.Itoa(n)
			}
			b.WriteString(l)
			b.WriteString(eol)
		}
	}
	return []byte(b.String()), len(drop)
}
