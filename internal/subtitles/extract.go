package subtitles

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
)

// MaxSubtitleSize caps the decompressed size of one subtitle file.
const MaxSubtitleSize = 5 << 20

// maxArchiveEntries bounds the number of zip entries examined.
const maxArchiveEntries = 1000

// subtitleExtensions are the formats read from archives and saved.
var subtitleExtensions = map[string]bool{"srt": true, "ass": true, "ssa": true, "sub": true, "vtt": true}

// Errors returned by extractSubtitle.
var (
	ErrNoSubtitle   = errors.New("no subtitle file in download")
	ErrTooLarge     = errors.New("subtitle exceeds size limit")
	ErrUnsupported  = errors.New("unsupported archive format")
	ErrNotASubtitle = errors.New("download is not a subtitle")
)

// extractTarget describes the video a downloaded archive is unpacked for.
type extractTarget struct {
	// VideoName is the video's base name, used to prefer the archive entry
	// whose name is closest.
	VideoName string
	// Season and Episode select the entry of a season-pack archive; 0 =
	// unknown.
	Season, Episode int
	// Format is the format the provider announced, used when no name
	// carries an extension.
	Format string
	Parse  NameParser
}

// extractSubtitle unpacks a downloaded subtitle and returns its content and
// format (extension without dot). Gzip and zip are unpacked; anything else is
// taken as the subtitle itself. Names inside archives only select an entry
// and give its extension; they are never used as paths. Every read is capped
// at MaxSubtitleSize regardless of sizes the archive declares.
func extractSubtitle(data []byte, name string, t extractTarget) ([]byte, string, error) {
	switch {
	case bytes.HasPrefix(data, []byte{0x1f, 0x8b}):
		return extractGzip(data, name, t)
	case bytes.HasPrefix(data, []byte("PK\x03\x04")), bytes.HasPrefix(data, []byte("PK\x05\x06")):
		return extractZip(data, t)
	case bytes.HasPrefix(data, []byte("Rar!")), bytes.HasPrefix(data, []byte("7z\xbc\xaf\x27\x1c")):
		return nil, "", ErrUnsupported
	}
	if len(data) > MaxSubtitleSize {
		return nil, "", ErrTooLarge
	}
	if looksLikeHTML(data) {
		return nil, "", ErrNotASubtitle
	}
	return data, formatOf(name, data, t.Format), nil
}

func extractGzip(data []byte, name string, t extractTarget) ([]byte, string, error) {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, "", fmt.Errorf("reading gzip: %w", err)
	}
	defer func() { _ = zr.Close() }()
	out, err := readCapped(zr)
	if err != nil {
		return nil, "", err
	}
	inner := zr.Name
	if inner == "" {
		inner = strings.TrimSuffix(name, path.Ext(name))
	}
	if looksLikeHTML(out) {
		return nil, "", ErrNotASubtitle
	}
	return out, formatOf(inner, out, t.Format), nil
}

func extractZip(data []byte, t extractTarget) ([]byte, string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	// Entry names are never used as paths, so a reader flagged for
	// insecure names is still safe to use.
	if err != nil && (!errors.Is(err, zip.ErrInsecurePath) || zr == nil) {
		return nil, "", fmt.Errorf("reading zip: %w", err)
	}
	parse := t.Parse
	if parse == nil {
		parse = ParseName
	}
	type entry struct {
		f     *zip.File
		ext   string
		score int
	}
	var entries []entry
	for i, f := range zr.File {
		if i >= maxArchiveEntries {
			break
		}
		if f.FileInfo().IsDir() {
			continue
		}
		base := entryBase(f.Name)
		ext := strings.TrimPrefix(strings.ToLower(path.Ext(base)), ".")
		if !subtitleExtensions[ext] {
			continue
		}
		p := parse(base)
		if t.Episode > 0 && p.Episode > 0 && (p.Episode != t.Episode || (p.Season > 0 && t.Season > 0 && p.Season != t.Season)) {
			continue
		}
		score := nameSimilarity(strings.TrimSuffix(base, path.Ext(base)), t.VideoName)
		if t.Episode > 0 && p.Episode == t.Episode {
			score += 100
		}
		entries = append(entries, entry{f: f, ext: ext, score: score})
	}
	if len(entries) == 0 {
		return nil, "", ErrNoSubtitle
	}
	best := entries[0]
	for _, e := range entries[1:] {
		if e.score > best.score {
			best = e
		}
	}
	rc, err := best.f.Open()
	if err != nil {
		return nil, "", fmt.Errorf("opening zip entry: %w", err)
	}
	defer func() { _ = rc.Close() }()
	out, err := readCapped(rc)
	if err != nil {
		return nil, "", err
	}
	return out, best.ext, nil
}

// entryBase returns the last element of an archive entry name, treating
// both slash kinds as separators. The result only feeds name matching.
func entryBase(name string) string {
	name = strings.ReplaceAll(name, `\`, "/")
	return path.Base(name)
}

// readCapped reads r to the end, failing once more than MaxSubtitleSize
// bytes have been produced.
func readCapped(r io.Reader) ([]byte, error) {
	out, err := io.ReadAll(io.LimitReader(r, MaxSubtitleSize+1))
	if err != nil {
		return nil, fmt.Errorf("decompressing subtitle: %w", err)
	}
	if len(out) > MaxSubtitleSize {
		return nil, ErrTooLarge
	}
	return out, nil
}

// formatOf returns the subtitle format from a file name's extension, else
// from the content, else the provider's announced format, else "srt".
func formatOf(name string, data []byte, announced string) string {
	if ext := strings.TrimPrefix(strings.ToLower(path.Ext(entryBase(name))), "."); subtitleExtensions[ext] {
		return ext
	}
	head := bytes.TrimPrefix(data[:min(len(data), 512)], bomUTF8)
	head = bytes.TrimSpace(head)
	switch {
	case bytes.HasPrefix(head, []byte("WEBVTT")):
		return "vtt"
	case bytes.HasPrefix(head, []byte("[Script Info]")):
		if bytes.Contains(data[:min(len(data), 4096)], []byte("[V4+ Styles]")) {
			return "ass"
		}
		return "ssa"
	case bytes.HasPrefix(head, []byte("{")) && bytes.Contains(head, []byte("}{")):
		return "sub"
	}
	if announced = strings.ToLower(announced); subtitleExtensions[announced] {
		return announced
	}
	return "srt"
}

// looksLikeHTML reports a web page served in place of a subtitle, such as a
// rate-limit or bot-check page.
func looksLikeHTML(data []byte) bool {
	head := bytes.ToLower(bytes.TrimSpace(data[:min(len(data), 256)]))
	head = bytes.TrimPrefix(head, bomUTF8)
	return bytes.HasPrefix(head, []byte("<!doctype html")) || bytes.HasPrefix(head, []byte("<html"))
}

// nameSimilarity counts the tokens two names share.
func nameSimilarity(a, b string) int {
	if a == "" || b == "" {
		return 0
	}
	set := make(map[string]bool)
	for _, t := range splitTokens(b) {
		set[t] = true
	}
	n := 0
	for _, t := range splitTokens(a) {
		if set[t] {
			n++
			delete(set, t)
		}
	}
	return n
}
