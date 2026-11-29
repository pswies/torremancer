package torrent

import (
	"errors"
	"fmt"
	"strings"

	"github.com/anacrolix/torrent/metainfo"
)

// errUnsafePath marks a torrent whose name or file paths could write
// outside its own directory.
var errUnsafePath = errors.New("unsafe file path in torrent")

// checkInfoPaths rejects a torrent whose name or any file path is empty,
// absolute, or has an empty, "." or ".." component or one containing a path
// separator or NUL. Every file of the torrent then lives strictly below
// <download dir>/<name>.
func checkInfoPaths(info *metainfo.Info) error {
	if err := checkComponent(info.BestName()); err != nil {
		return fmt.Errorf("%w: torrent name: %w", errUnsafePath, err)
	}
	if !info.IsDir() {
		return nil
	}
	files := info.UpvertedFiles()
	for i := range files {
		p := files[i].BestPath()
		if len(p) == 0 {
			return fmt.Errorf("%w: file %d: empty path", errUnsafePath, i)
		}
		for _, c := range p {
			if err := checkComponent(c); err != nil {
				return fmt.Errorf("%w: file %d: %w", errUnsafePath, i, err)
			}
		}
	}
	return nil
}

func checkComponent(c string) error {
	switch {
	case c == "":
		return errors.New("empty path component")
	case c == "." || c == "..":
		return fmt.Errorf("path component %q", c)
	case strings.ContainsAny(c, "/\\\x00"):
		return errors.New("path component contains a separator")
	}
	return nil
}

// infoFiles returns the torrent's files in library order with their paths
// relative to the torrent root (slash-separated) and their path components
// relative to the download directory.
func infoFiles(info *metainfo.Info) (rel []string, comps [][]string, lengths []int64) {
	name := info.BestName()
	files := info.UpvertedFiles()
	for i := range files {
		if info.IsDir() {
			p := files[i].BestPath()
			rel = append(rel, strings.Join(p, "/"))
			comps = append(comps, append([]string{name}, p...))
		} else {
			rel = append(rel, name)
			comps = append(comps, []string{name})
		}
		lengths = append(lengths, files[i].Length)
	}
	return rel, comps, lengths
}
