package subtitles

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"strings"
	"testing"
)

const srtSample = "1\n00:00:01,000 --> 00:00:02,000\nHello\n"

func gzipBytes(t *testing.T, name string, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.Name = name
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type zipEntry struct {
	name string
	data []byte
}

func zipBytes(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractPlain(t *testing.T) {
	data, ext, err := extractSubtitle([]byte(srtSample), "movie.srt", extractTarget{})
	if err != nil || ext != "srt" || string(data) != srtSample {
		t.Fatalf("got %q %q %v", data, ext, err)
	}
	_, ext, _ = extractSubtitle([]byte("WEBVTT\n\n00:01.000 --> 00:02.000\nHi\n"), "download", extractTarget{})
	if ext != "vtt" {
		t.Errorf("WEBVTT content: ext %q", ext)
	}
	_, ext, _ = extractSubtitle([]byte("[Script Info]\nTitle: x\n[V4+ Styles]\n"), "", extractTarget{})
	if ext != "ass" {
		t.Errorf("ASS content: ext %q", ext)
	}
	_, ext, _ = extractSubtitle([]byte(srtSample), "12345", extractTarget{Format: "ssa"})
	if ext != "ssa" {
		t.Errorf("announced format: ext %q", ext)
	}
	if _, _, err := extractSubtitle([]byte("<!DOCTYPE html><html>Just a moment...</html>"), "x.zip", extractTarget{}); !errors.Is(err, ErrNotASubtitle) {
		t.Errorf("HTML page: err %v", err)
	}
	if _, _, err := extractSubtitle([]byte("Rar!\x1a\x07\x00"), "x.rar", extractTarget{}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("RAR: err %v", err)
	}
	if _, _, err := extractSubtitle(bytes.Repeat([]byte("a"), MaxSubtitleSize+1), "big.srt", extractTarget{}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("oversized plain file: err %v", err)
	}
}

func TestExtractGzip(t *testing.T) {
	gz := gzipBytes(t, "sintel_en.srt", []byte(srtSample))
	data, ext, err := extractSubtitle(gz, "1952537611.gz", extractTarget{})
	if err != nil || ext != "srt" || string(data) != srtSample {
		t.Fatalf("got %q %q %v", data, ext, err)
	}
	// Without a name in the gzip header the outer name minus .gz is used.
	gz = gzipBytes(t, "", []byte(srtSample))
	if _, ext, _ = extractSubtitle(gz, "movie.ass.gz", extractTarget{}); ext != "ass" {
		t.Errorf("ext %q, want ass", ext)
	}
	// A hostile header name only supplies the extension.
	gz = gzipBytes(t, "../../etc/passwd.srt", []byte(srtSample))
	if _, ext, err = extractSubtitle(gz, "x.gz", extractTarget{}); err != nil || ext != "srt" {
		t.Errorf("hostile gzip name: %q %v", ext, err)
	}
}

func TestExtractGzipBomb(t *testing.T) {
	// 6 MB of zeros compresses to a few kilobytes.
	gz := gzipBytes(t, "bomb.srt", make([]byte, 6<<20))
	if len(gz) > 64<<10 {
		t.Fatalf("test archive unexpectedly large: %d", len(gz))
	}
	if _, _, err := extractSubtitle(gz, "bomb.gz", extractTarget{}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

func TestExtractZipChoosesEpisode(t *testing.T) {
	z := zipBytes(t,
		zipEntry{"Show.S01E01.srt", []byte("one")},
		zipEntry{"Show.S01E02.srt", []byte("two")},
		zipEntry{"Show.S01E03.srt", []byte("three")},
		zipEntry{"readme.txt", []byte("ad")},
	)
	data, ext, err := extractSubtitle(z, "pack.zip", extractTarget{VideoName: "Show.S01E02.720p-GRP", Season: 1, Episode: 2})
	if err != nil || ext != "srt" || string(data) != "two" {
		t.Fatalf("got %q %q %v", data, ext, err)
	}
	// An archive without the wanted episode yields nothing rather than a
	// wrong episode.
	if _, _, err := extractSubtitle(z, "pack.zip", extractTarget{Season: 1, Episode: 9}); !errors.Is(err, ErrNoSubtitle) {
		t.Errorf("missing episode: err %v", err)
	}
}

func TestExtractZipPrefersClosestName(t *testing.T) {
	z := zipBytes(t,
		zipEntry{"Sintel.2010.DVDRip-XYZ.srt", []byte("dvd")},
		zipEntry{"Sintel.2010.1080p.BluRay-GRP.ass", []byte("bluray")},
	)
	data, ext, err := extractSubtitle(z, "x.zip", extractTarget{VideoName: "Sintel.2010.1080p.BluRay.x264-GRP"})
	if err != nil || ext != "ass" || string(data) != "bluray" {
		t.Fatalf("got %q %q %v", data, ext, err)
	}
}

func TestExtractZipHostileNames(t *testing.T) {
	for _, name := range []string{"../../x.srt", "/etc/x.srt", `..\..\x.srt`, "C:/x.srt", "a/../../../x.srt"} {
		z := zipBytes(t, zipEntry{name, []byte(srtSample)})
		data, ext, err := extractSubtitle(z, "x.zip", extractTarget{})
		if err != nil || ext != "srt" || string(data) != srtSample {
			t.Errorf("%q: got %q %q %v", name, data, ext, err)
		}
	}
	// The entry name never reaches the file system: extraction returns
	// bytes only, and saving uses the video's name (see TestService*).
}

func TestExtractZipBomb(t *testing.T) {
	z := zipBytes(t, zipEntry{"bomb.srt", make([]byte, 6<<20)})
	if _, _, err := extractSubtitle(z, "x.zip", extractTarget{}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

func TestExtractZipLyingSize(t *testing.T) {
	// An entry that declares a small uncompressed size but inflates to
	// more is cut off by the read cap or rejected by the zip reader;
	// either way the declared size is not trusted.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateHeader(&zip.FileHeader{Name: "liar.srt", Method: zip.Deflate})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(make([]byte, 6<<20)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	z := buf.Bytes()
	// Patch the central directory's uncompressed size (offset 24 in the
	// central header) to 10 bytes.
	cd := bytes.LastIndex(z, []byte("PK\x01\x02"))
	z[cd+24], z[cd+25], z[cd+26], z[cd+27] = 10, 0, 0, 0
	if data, _, err := extractSubtitle(z, "x.zip", extractTarget{}); err == nil {
		t.Fatalf("got %d bytes, want an error", len(data))
	}
}

func TestExtractZipNoSubtitle(t *testing.T) {
	z := zipBytes(t, zipEntry{"readme.txt", []byte("x")}, zipEntry{"movie.nfo", []byte("y")}, zipEntry{"dir/", nil})
	if _, _, err := extractSubtitle(z, "x.zip", extractTarget{}); !errors.Is(err, ErrNoSubtitle) {
		t.Fatalf("err = %v, want ErrNoSubtitle", err)
	}
	if _, _, err := extractSubtitle([]byte("PK\x03\x04garbage"), "x.zip", extractTarget{}); err == nil || !strings.Contains(err.Error(), "zip") {
		t.Fatalf("corrupt zip: err = %v", err)
	}
}
