package release

import (
	"regexp"
	"strings"
)

// Frame-size tokens are pixel dimensions written into a name ("1920x816",
// "1024", "872p"). They are neither part of the title nor a year, and the
// release parser reads them as one or the other, so they are cut from the
// name before it is parsed.

// frameWidths maps a standalone frame width to the resolution it implies;
// "" where the width does not settle the resolution.
var frameWidths = map[string]string{
	"1024": "", "1280": "720p", "1920": "1080p", "2048": "",
	"2560": "", "3840": "2160p", "4096": "2160p",
}

// yearLikeWidths are widths that are also plausible film years. One is read
// as a width only when the name gives no resolution and carries a video
// hint: a video or audio codec, a bitrate or a video container.
var yearLikeWidths = map[string]bool{"1920": true, "2048": true}

// frameHeights maps the height of a "WxH" token to a resolution when its
// width is not in frameWidths.
var frameHeights = map[string]string{
	"2160": "2160p", "1080": "1080p", "720": "720p", "576": "576p", "480": "480p",
}

// standardResolutions are the "<n>p" values the release parser reads as a
// resolution; any other "<n>p" is cut from the name.
var standardResolutions = map[string]bool{
	"360p": true, "480p": true, "540p": true, "576p": true, "720p": true, "900p": true,
	"1080p": true, "1440p": true, "1800p": true, "2160p": true, "2880p": true,
	"3240p": true, "4320p": true,
}

// videoHintWords mark a name as describing a video encode.
var videoHintWords = map[string]bool{
	"x264": true, "h264": true, "x265": true, "h265": true, "hevc": true, "avc": true,
	"xvid": true, "divx": true, "av1": true, "aac": true, "ac3": true,
	"mkv": true, "mp4": true, "avi": true, "m4v": true,
}

var (
	reAlnumWord = regexp.MustCompile(`[A-Za-z0-9]+`)
	reFrameSize = regexp.MustCompile(`^(\d{3,4})x(\d{3,4})$`)
	reNumberP   = regexp.MustCompile(`^\d{3,4}p$`)
	reBitrate   = regexp.MustCompile(`^\d+k(?:bits?|bps|b)$`)
	reDigits    = regexp.MustCompile(`^\d+$`)
)

// placeholderResolution stands in for a frame-size token that follows the
// title when the name has no resolution of its own. The parser then reads
// the words after it as tags, as it would after a year, instead of joining
// them to the title; the resolution it yields is replaced by the one the
// token implies.
const placeholderResolution = "1080p"

// cutFrameTokens removes frame-size tokens from name and returns the rest
// and the resolution they imply, known resolutions before other "<n>p"
// values. hasResolution reports whether the parser found a resolution in
// the whole name. placed reports whether placeholderResolution was put in
// place of a token. Rules:
//
//   - "WxH" ("1920x816", also "1920 x 816") is always cut; the width, or
//     else the height, gives the resolution.
//   - A non-standard "<n>p" ("872p", "4000p") is cut and kept as the
//     resolution.
//   - A width from frameWidths is cut anywhere when the name gives no
//     resolution and carries a video hint (see yearLikeWidths). A width
//     that is not year-like is also cut, without that condition, when it
//     is the first or last word (a trailing container extension aside).
//
// Nothing is cut when no word with a letter would remain.
func cutFrameTokens(name string, hasResolution bool) (cleaned, resolution string, placed bool) {
	locs := reAlnumWord.FindAllStringIndex(name, -1)
	words := make([]string, len(locs))
	videoHint := false
	for i, l := range locs {
		words[i] = strings.ToLower(name[l[0]:l[1]])
		videoHint = videoHint || videoHintWords[words[i]] || reBitrate.MatchString(words[i])
	}
	last := len(words) - 1
	if last > 0 && isContainer(words[last]) {
		last--
	}

	cut := make([]bool, len(words))
	known, other := "", ""
	setRes := func(r string) {
		switch {
		case r == "":
		case standardResolutions[r] && known == "":
			known = r
		case other == "":
			other = r
		}
	}
	for i, w := range words {
		switch {
		case reFrameSize.MatchString(w):
			m := reFrameSize.FindStringSubmatch(w)
			cut[i] = true
			setRes(frameResolution(m[1], m[2]))
		case reDigits.MatchString(w) && i+2 < len(words) && words[i+1] == "x" && reDigits.MatchString(words[i+2]) &&
			(frameWidths[w] != "" || frameHeights[words[i+2]] != ""):
			cut[i], cut[i+1], cut[i+2] = true, true, true
			setRes(frameResolution(w, words[i+2]))
		case reNumberP.MatchString(w) && !standardResolutions[w]:
			cut[i] = true
			setRes(w)
		default:
			res, ok := frameWidths[w]
			if !ok {
				continue
			}
			ok = !hasResolution && videoHint || !yearLikeWidths[w] && (i == 0 || i == last)
			if ok {
				cut[i] = true
				setRes(res)
			}
		}
	}

	var b strings.Builder
	prev, titleSeen, placed := 0, false, false
	for i, l := range locs {
		if !cut[i] {
			titleSeen = titleSeen || strings.ContainsAny(words[i], "abcdefghijklmnopqrstuvwxyz")
			continue
		}
		b.WriteString(name[prev:l[0]])
		prev = l[1]
		if titleSeen && !hasResolution && !placed {
			b.WriteString(placeholderResolution)
			placed = true
			continue
		}
		// Drop one separator after the token so no empty field is left.
		if prev < len(name) && strings.ContainsRune(" ._-", rune(name[prev])) {
			prev++
		}
	}
	if !titleSeen || prev == 0 {
		return name, "", false
	}
	b.WriteString(name[prev:])
	cleaned = strings.Trim(b.String(), " ._-")
	if known != "" {
		return cleaned, known, placed
	}
	return cleaned, other, placed
}

func frameResolution(width, height string) string {
	if r := frameWidths[width]; r != "" {
		return r
	}
	return frameHeights[height]
}

func isContainer(w string) bool {
	switch w {
	case "mkv", "mp4", "avi", "m4v", "ts", "webm", "mov":
		return true
	}
	return false
}
