package torrent

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/pswies/torremancer/internal/release"
)

var (
	videoExts    = []string{".mkv", ".mp4", ".avi", ".m4v", ".webm", ".mov", ".ts"}
	subtitleExts = []string{".srt", ".ass", ".ssa", ".sub", ".idx", ".vtt"}
)

// sampleShare is the size, relative to the largest video, below which a
// file whose name contains "sample" counts as a sample.
const sampleShare = 0.15

// selFile is the part of a torrent file the selection rules look at.
type selFile struct {
	Path   string // relative to the torrent root, slash-separated
	Length int64
}

func extOf(p string) string { return strings.ToLower(path.Ext(p)) }

func isVideo(p string) bool    { return slices.Contains(videoExts, extOf(p)) }
func isSubtitle(p string) bool { return slices.Contains(subtitleExts, extOf(p)) }

// defaultSelection applies the smart selection rules and returns the
// selected file indices in ascending order.
//
// For a movie or TV release holding at least one video file, videos and
// subtitles are selected, samples (name contains "sample" and smaller than
// sampleShare of the largest video) and everything else are not. When an
// episode is wanted and several episode videos are present, only that
// episode's video and its subtitles are kept. Anything else selects every
// file.
func defaultSelection(files []selFile, kind release.Kind, wantSeason, wantEpisode int) []int {
	all := make([]int, len(files))
	for i := range files {
		all[i] = i
	}
	if kind != release.KindMovie && kind != release.KindEpisode && kind != release.KindSeasonPack {
		return all
	}
	var largest int64
	for _, f := range files {
		if isVideo(f.Path) && f.Length > largest {
			largest = f.Length
		}
	}
	if largest == 0 && !slices.ContainsFunc(files, func(f selFile) bool { return isVideo(f.Path) }) {
		return all
	}
	isSample := func(f selFile) bool {
		return strings.Contains(strings.ToLower(f.Path), "sample") && float64(f.Length) < sampleShare*float64(largest)
	}

	var videos, subs []int
	for i, f := range files {
		switch {
		case isSample(f):
		case isVideo(f.Path):
			videos = append(videos, i)
		case isSubtitle(f.Path):
			subs = append(subs, i)
		}
	}

	if wantSeason > 0 && wantEpisode > 0 {
		if sel, ok := episodeSelection(files, videos, subs, wantSeason, wantEpisode); ok {
			return sel
		}
	}
	sel := slices.Concat(videos, subs)
	slices.Sort(sel)
	return sel
}

// episodeSelection keeps the video of the wanted episode and the subtitles
// that belong to it: those whose base name starts with the video's base name
// and those whose own path names the same episode. ok is false when the
// torrent does not hold several episodes or lacks the wanted one.
func episodeSelection(files []selFile, videos, subs []int, season, episode int) (sel []int, ok bool) {
	episodeVideos := 0
	var match []int
	for _, i := range videos {
		m, found := parseEpisode(files[i].Path)
		if !found {
			continue
		}
		episodeVideos++
		if m.has(season, episode) {
			match = append(match, i)
		}
	}
	if episodeVideos < 2 || len(match) == 0 {
		return nil, false
	}
	sel = append(sel, match...)
	for _, s := range subs {
		subBase := stem(files[s].Path)
		belongs := false
		for _, v := range match {
			if strings.HasPrefix(subBase, stem(files[v].Path)) {
				belongs = true
				break
			}
		}
		if !belongs {
			if m, found := parseEpisode(files[s].Path); found && m.has(season, episode) {
				belongs = true
			}
		}
		if belongs {
			sel = append(sel, s)
		}
	}
	slices.Sort(sel)
	return sel, true
}

// stem is the lowercase base name without extension.
func stem(p string) string {
	b := strings.ToLower(path.Base(p))
	return strings.TrimSuffix(b, path.Ext(b))
}

// episodeMatch is the season and the episodes a file name refers to.
type episodeMatch struct {
	Season   int
	Episodes []int
}

func (m episodeMatch) has(season, episode int) bool {
	return m.Season == season && slices.Contains(m.Episodes, episode)
}

var (
	// sxxeyy matches S02E05, s2e5, S02.E05, S02 E05, followed by further
	// episodes such as E06, -E07 or -07 for multi-episode files.
	sxxeyy   = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])s(\d{1,2})[ ._-]?e(\d{1,3})((?:[ ._-]?-?[ ._]?e\d{1,3}|-\d{1,3})*)`)
	moreEps  = regexp.MustCompile(`(?i)(-)?[ ._]?e?(\d{1,3})`)
	nxnn     = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(\d{1,2})x(\d{2})(?:\D|$)`)
	maxRange = 50
)

// parseEpisode finds an episode marker in the last path elements of p,
// trying the file name first and then its directories.
func parseEpisode(p string) (episodeMatch, bool) {
	parts := strings.Split(p, "/")
	for i := len(parts) - 1; i >= 0; i-- {
		if m, ok := parseEpisodeName(parts[i]); ok {
			return m, true
		}
	}
	return episodeMatch{}, false
}

func parseEpisodeName(name string) (episodeMatch, bool) {
	if sm := sxxeyy.FindStringSubmatch(name); sm != nil {
		season, _ := strconv.Atoi(sm[1])
		first, _ := strconv.Atoi(sm[2])
		m := episodeMatch{Season: season, Episodes: []int{first}}
		last := first
		for _, em := range moreEps.FindAllStringSubmatch(sm[3], -1) {
			n, _ := strconv.Atoi(em[2])
			if em[1] == "-" && n > last && n-last <= maxRange {
				for e := last + 1; e <= n; e++ {
					m.Episodes = append(m.Episodes, e)
				}
			} else {
				m.Episodes = append(m.Episodes, n)
			}
			last = n
		}
		return m, true
	}
	if nm := nxnn.FindStringSubmatch(name); nm != nil {
		season, _ := strconv.Atoi(nm[1])
		ep, _ := strconv.Atoi(nm[2])
		return episodeMatch{Season: season, Episodes: []int{ep}}, true
	}
	return episodeMatch{}, false
}
