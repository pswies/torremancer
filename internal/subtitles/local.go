package subtitles

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/torrent"
)

// videoExtensions are the file types treated as videos.
var videoExtensions = map[string]bool{
	"mkv": true, "mp4": true, "avi": true, "m4v": true, "webm": true, "mov": true, "ts": true,
}

// HasVideo reports whether a selected file among files is a video. A
// download without one gets no subtitle work.
func HasVideo(files []torrent.File) bool {
	return slices.ContainsFunc(files, func(f torrent.File) bool {
		return f.Selected && videoExtensions[extOf(diskPath(f))]
	})
}

// sampleShare is the size, relative to the largest video, under which a
// video named "sample" is a sample clip.
const sampleShare = 0.15

// localFile is a torrent file located inside the job directory.
type localFile struct {
	// Path is the file's display-safe path, as in torrent.File.Path; it
	// identifies the video in candidates and statuses.
	Path string
	// Rel is the slash-separated path of the file as stored on disk,
	// relative to the job directory. Every file access uses it.
	Rel  string
	Size int64
}

// jobLayout returns the directory that contains every file of job, and
// each file's path relative to it. For a single-file torrent Root is the
// file itself and the directory is its parent.
func jobLayout(job Job) (string, []localFile, error) {
	fi, err := os.Stat(job.Root)
	if err != nil {
		return "", nil, fmt.Errorf("download folder: %w", err)
	}
	files := make([]localFile, 0, len(job.Files))
	if fi.Mode().IsRegular() {
		for _, f := range job.Files {
			if !f.Selected {
				continue
			}
			files = append(files, localFile{Path: f.Path, Rel: filepath.Base(job.Root), Size: f.Length})
			break
		}
		return filepath.Dir(job.Root), files, nil
	}
	if !fi.IsDir() {
		return "", nil, fmt.Errorf("download folder %s is neither a file nor a directory", filepath.Base(job.Root))
	}
	for _, f := range job.Files {
		disk := diskPath(f)
		if !f.Selected || !fs.ValidPath(disk) {
			continue
		}
		files = append(files, localFile{Path: f.Path, Rel: disk, Size: f.Length})
	}
	return job.Root, files, nil
}

// diskPath returns the file's path as stored on disk, falling back to the
// display path when the engine did not report one.
func diskPath(f torrent.File) string {
	if f.DiskPath != "" {
		return f.DiskPath
	}
	return f.Path
}

func extOf(rel string) string {
	return strings.TrimPrefix(strings.ToLower(path.Ext(rel)), ".")
}

func stem(rel string) string {
	b := path.Base(rel)
	return strings.TrimSuffix(b, path.Ext(b))
}

// videoFiles returns the videos among files, without sample clips.
func videoFiles(files []localFile) []localFile {
	var largest int64
	for _, f := range files {
		if videoExtensions[extOf(f.Rel)] {
			largest = max(largest, f.Size)
		}
	}
	var out []localFile
	for _, f := range files {
		if !videoExtensions[extOf(f.Rel)] {
			continue
		}
		if isSample(f, largest) {
			continue
		}
		out = append(out, f)
	}
	return out
}

func isSample(f localFile, largest int64) bool {
	if !strings.Contains(strings.ToLower(f.Rel), "sample") {
		return false
	}
	return float64(f.Size) < sampleShare*float64(largest)
}

// subtitleFiles returns the text subtitle files among files. A .sub next to
// an .idx of the same name is a VobSub image subtitle and is left out, as are
// forced-only subtitles.
func subtitleFiles(all []torrent.File, files []localFile) []localFile {
	idx := make(map[string]bool)
	for _, f := range all {
		if p := diskPath(f); extOf(p) == "idx" {
			idx[strings.TrimSuffix(p, path.Ext(p))] = true
		}
	}
	var out []localFile
	for _, f := range files {
		ext := extOf(f.Rel)
		if !subtitleExtensions[ext] {
			continue
		}
		if ext == "sub" && idx[strings.TrimSuffix(f.Rel, path.Ext(f.Rel))] {
			continue
		}
		if slices.Contains(splitTokens(stem(f.Rel)), "forced") {
			continue
		}
		out = append(out, f)
	}
	return out
}

// inTorrentSubtitle picks the subtitle shipped in the torrent for video in
// lang, or returns false. A subtitle belongs to a language only when its
// name says so. With several videos in the torrent the subtitle must also
// belong to this video: its path names the same episode or its name starts
// with the video's name.
func inTorrentSubtitle(video localFile, lang string, subs []localFile, multiVideo bool, parse NameParser, hi string) (localFile, bool) {
	videoStem := strings.ToLower(stem(video.Rel))
	videoParsed := parse(path.Base(video.Rel))
	var found []localFile
	for _, s := range subs {
		if detectLanguage(stem(s.Rel)) != lang {
			continue
		}
		if multiVideo && !strings.HasPrefix(strings.ToLower(stem(s.Rel)), videoStem) {
			p := parse(strings.ReplaceAll(s.Rel, "/", " "))
			if videoParsed.Episode == 0 || p.Episode != videoParsed.Episode ||
				(p.Season > 0 && videoParsed.Season > 0 && p.Season != videoParsed.Season) {
				continue
			}
		}
		found = append(found, s)
	}
	if len(found) == 0 {
		return localFile{}, false
	}
	rank := func(s localFile) int {
		r := nameSimilarity(s.Rel, video.Rel) * 10
		if isHearingImpairedName(s.Rel) {
			switch hi {
			case config.HearingImpairedAvoid:
				r -= 5
			case config.HearingImpairedPrefer:
				r += 5
			}
		}
		return r
	}
	slices.SortStableFunc(found, func(a, b localFile) int {
		if ra, rb := rank(a), rank(b); ra != rb {
			return rb - ra
		}
		if len(a.Rel) != len(b.Rel) {
			return len(a.Rel) - len(b.Rel)
		}
		return strings.Compare(a.Rel, b.Rel)
	})
	return found[0], true
}

func isHearingImpairedName(rel string) bool {
	for _, t := range splitTokens(stem(rel)) {
		if t == "sdh" || t == "hi" || t == "cc" {
			return true
		}
	}
	return false
}
