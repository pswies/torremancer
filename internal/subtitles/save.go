package subtitles

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
)

// ErrExists means a subtitle file is already present at the target path.
var ErrExists = errors.New("subtitle file already exists")

// subtitleFileMode is the permission of saved subtitle files.
const subtitleFileMode = 0o644

// subtitleTarget returns the slash-separated path, relative to the job
// directory, of the subtitle for videoRel in lang with format ext:
// "<dir>/<video name without extension>.<lang>.<ext>".
func subtitleTarget(videoRel, lang, ext string) string {
	dir, file := path.Split(videoRel)
	base := strings.TrimSuffix(file, path.Ext(file))
	return dir + base + "." + lang + "." + ext
}

// existingSubtitle returns the path of a subtitle already saved for
// videoRel in lang in any supported format, or "" when there is none.
func existingSubtitle(root *os.Root, videoRel, lang string) string {
	for _, ext := range []string{"srt", "ass", "ssa", "vtt", "sub"} {
		rel := subtitleTarget(videoRel, lang, ext)
		if fi, err := root.Stat(rel); err == nil && fi.Mode().IsRegular() {
			return rel
		}
	}
	return ""
}

// writeSubtitle writes data to rel inside root atomically: it writes a
// temporary file next to the target and renames it into place. With
// overwrite unset an existing target is left alone and ErrExists returned.
// Every path goes through root, so neither the name nor a symbolic link on
// the way can place the file outside the job directory.
func writeSubtitle(root *os.Root, rel string, data []byte, overwrite bool) error {
	if !fs.ValidPath(rel) {
		return fmt.Errorf("invalid subtitle path %q", rel)
	}
	dir := path.Dir(rel)
	tmp := path.Join(dir, "."+path.Base(rel)+"."+randomSuffix()+".tmp")
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, subtitleFileMode)
	if err != nil {
		return fmt.Errorf("creating subtitle file: %w", err)
	}
	cleanup := func() { _ = root.Remove(tmp) }
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		cleanup()
		return fmt.Errorf("writing subtitle file: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		cleanup()
		return fmt.Errorf("writing subtitle file: %w", err)
	}
	if err := f.Close(); err != nil {
		cleanup()
		return fmt.Errorf("writing subtitle file: %w", err)
	}
	// The umask may have narrowed the mode given to OpenFile.
	if err := root.Chmod(tmp, subtitleFileMode); err != nil {
		cleanup()
		return fmt.Errorf("setting subtitle file mode: %w", err)
	}
	if overwrite {
		if err := root.Rename(tmp, rel); err != nil {
			cleanup()
			return fmt.Errorf("saving subtitle file: %w", err)
		}
		return nil
	}
	// A hard link fails when the target exists, which makes the
	// no-overwrite check and the write one step.
	err = root.Link(tmp, rel)
	switch {
	case err == nil:
		cleanup()
		return nil
	case errors.Is(err, fs.ErrExist):
		cleanup()
		return ErrExists
	}
	// File systems without hard links fall back to check-then-rename.
	if _, serr := root.Lstat(rel); serr == nil {
		cleanup()
		return ErrExists
	}
	if err := root.Rename(tmp, rel); err != nil {
		cleanup()
		return fmt.Errorf("saving subtitle file: %w", err)
	}
	return nil
}

func randomSuffix() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
