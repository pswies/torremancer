package torrent

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/anacrolix/torrent/metainfo"
)

// partSuffix is the suffix the library's file storage gives a file until it
// is complete.
const partSuffix = ".part"

// sidecarExts are the extensions of subtitle files saved next to a video.
var sidecarExts = []string{".srt", ".ass", ".ssa", ".sub", ".vtt"}

// deleteTorrentData removes the torrent's files (final and partial), the
// subtitle files saved next to its videos, and then the directories of the
// torrent that are left empty. A subtitle sidecar of video <base>.<ext> is a
// file in the same directory named <base>.<sub ext> or
// <base>.<anything>.<sub ext>. Only paths whose real location, after
// resolving symlinks in their parent directories, lies inside downloadDir
// are touched; a symlink is removed as a link and never followed.
// downloadDir itself is never removed.
func deleteTorrentData(downloadDir string, info *metainfo.Info) error {
	all := make([]int, len(info.UpvertedFiles()))
	for i := range all {
		all[i] = i
	}
	return deleteFiles(downloadDir, info, all, all, true)
}

// deleteUnselected removes leftovers of files that are not selected: the
// partial (.part) file of each, and the complete file of each that was never
// selected. Files once selected are the user's choice and are kept. Then the
// torrent's directories left empty are removed. The same path rules as
// deleteTorrentData apply.
func deleteUnselected(downloadDir string, info *metainfo.Info, selected, everSelected []int) error {
	var partial, complete []int
	for i := range info.UpvertedFiles() {
		if slices.Contains(selected, i) {
			continue
		}
		partial = append(partial, i)
		if !slices.Contains(everSelected, i) {
			complete = append(complete, i)
		}
	}
	return deleteFiles(downloadDir, info, partial, complete, false)
}

// deleteFiles removes the .part files of the files in partial, the final
// files of those in complete, with sidecars the subtitles next to videos in
// complete, and then empty torrent directories.
func deleteFiles(downloadDir string, info *metainfo.Info, partial, complete []int, sidecars bool) error {
	if err := checkInfoPaths(info); err != nil {
		return err
	}
	downloadDir = filepath.Clean(downloadDir)
	root, err := filepath.EvalSymlinks(downloadDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("resolving download directory: %w", err)
	}
	_, comps, _ := infoFiles(info)
	dirs := map[string]bool{}
	var errs []error
	remove := func(p string) {
		if err := removeInside(root, p); err != nil {
			errs = append(errs, err)
		}
	}
	for i, c := range comps {
		p := filepath.Join(append([]string{downloadDir}, c...)...)
		if slices.Contains(partial, i) {
			remove(p + partSuffix)
		}
		if slices.Contains(complete, i) {
			remove(p)
			if sidecars && isVideo(p) {
				for _, s := range sidecarsOf(p) {
					remove(s)
				}
			}
		}
		for d := filepath.Dir(p); d != downloadDir && strings.HasPrefix(d, downloadDir); d = filepath.Dir(d) {
			dirs[d] = true
		}
	}
	ordered := make([]string, 0, len(dirs))
	for d := range dirs {
		ordered = append(ordered, d)
	}
	// Deepest first, so parents are empty by the time they are tried.
	slices.SortFunc(ordered, func(a, b string) int { return len(b) - len(a) })
	for _, d := range ordered {
		removeEmptyDirInside(root, d)
	}
	return errors.Join(errs...)
}

// sidecarsOf lists the subtitle files next to the video at p.
func sidecarsOf(p string) []string {
	dir := filepath.Dir(p)
	base := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if !slices.Contains(sidecarExts, ext) || !strings.HasPrefix(name, base+".") {
			continue
		}
		middle := strings.TrimSuffix(strings.TrimPrefix(name, base), filepath.Ext(name))
		// middle is "" for <base>.<ext>, or ".<tag>" for <base>.<tag>.<ext>.
		if middle == "" || (len(middle) > 1 && middle[0] == '.') {
			out = append(out, filepath.Join(dir, name))
		}
	}
	return out
}

// removeInside removes the file at p when its parent directory resolves to a
// location strictly inside root.
func removeInside(root, p string) error {
	fi, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.IsDir() {
		return nil
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(p))
	if err != nil {
		return nil
	}
	if !within(root, filepath.Join(parent, filepath.Base(p))) {
		return nil
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// removeEmptyDirInside removes d if it is a real directory (not a symlink)
// inside root and empty.
func removeEmptyDirInside(root, d string) {
	fi, err := os.Lstat(d)
	if err != nil || !fi.IsDir() {
		return
	}
	resolved, err := filepath.EvalSymlinks(d)
	if err != nil || !within(root, resolved) {
		return
	}
	_ = os.Remove(d) // fails harmlessly when the directory is not empty
}

// within reports whether p lies strictly below root. Both must be clean,
// symlink-free absolute paths.
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
