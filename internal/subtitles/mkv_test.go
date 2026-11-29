package subtitles

import (
	"bytes"
	"encoding/binary"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
)

// ebmlElement encodes one EBML element: its id bytes, an 8-byte size and
// the payload.
func ebmlElement(id uint32, payload ...[]byte) []byte {
	var idBytes []byte
	for shift := 24; shift >= 0; shift -= 8 {
		if b := byte(id >> shift); b != 0 || len(idBytes) > 0 {
			idBytes = append(idBytes, b)
		}
	}
	body := bytes.Join(payload, nil)
	size := make([]byte, 8)
	binary.BigEndian.PutUint64(size, uint64(len(body)))
	size[0] = 0x01 // 8-byte length marker
	out := make([]byte, 0, len(idBytes)+len(size)+len(body))
	out = append(out, idBytes...)
	out = append(out, size...)
	return append(out, body...)
}

func ebmlUint(id uint32, v uint8) []byte { return ebmlElement(id, []byte{v}) }

func ebmlString(id uint32, s string) []byte { return ebmlElement(id, []byte(s)) }

// Matroska element ids used by the test file.
const (
	idEBML         = 0x1A45DFA3
	idDocType      = 0x4282
	idSegment      = 0x18538067
	idInfo         = 0x1549A966
	idTimecode     = 0x2AD7B1
	idTracks       = 0x1654AE6B
	idTrackEntry   = 0xAE
	idTrackNumber  = 0xD7
	idTrackType    = 0x83
	idCodecID      = 0x86
	idLanguage     = 0x22B59C
	idLanguageIETF = 0x22B59D
	idFlagForced   = 0x55AA
	idCluster      = 0x1F43B675
	idClusterTime  = 0xE7
)

type testTrack struct {
	number    uint8
	typ       uint8
	codec     string
	lang      string // omitted when empty
	ietf      string // omitted when empty
	forced    bool
	omitCodec bool
}

func matroskaFile(tracks ...testTrack) []byte {
	var entries [][]byte
	for _, tr := range tracks {
		parts := [][]byte{ebmlUint(idTrackNumber, tr.number), ebmlUint(idTrackType, tr.typ)}
		if !tr.omitCodec {
			parts = append(parts, ebmlString(idCodecID, tr.codec))
		}
		if tr.lang != "" {
			parts = append(parts, ebmlString(idLanguage, tr.lang))
		}
		if tr.ietf != "" {
			parts = append(parts, ebmlString(idLanguageIETF, tr.ietf))
		}
		if tr.forced {
			parts = append(parts, ebmlUint(idFlagForced, 1))
		}
		entries = append(entries, ebmlElement(idTrackEntry, parts...))
	}
	header := ebmlElement(idEBML, ebmlString(idDocType, "matroska"))
	segment := ebmlElement(idSegment,
		ebmlElement(idInfo, ebmlUint(idTimecode, 1)),
		ebmlElement(idTracks, entries...),
		ebmlElement(idCluster, ebmlUint(idClusterTime, 0), make([]byte, 4096)),
	)
	return append(header, segment...)
}

func sampleMatroska() []byte {
	return matroskaFile(
		testTrack{number: 1, typ: 1, codec: "V_MPEG4/ISO/AVC", lang: "und"},
		testTrack{number: 2, typ: 0x11, codec: "S_TEXT/UTF8", lang: "pol"},
		testTrack{number: 3, typ: 0x11, codec: "S_HDMV/PGS", lang: "ger"},
		testTrack{number: 4, typ: 0x11, codec: "S_TEXT/ASS"}, // no Language: eng
		testTrack{number: 5, typ: 0x11, codec: "S_TEXT/UTF8", lang: "fre", forced: true},
		testTrack{number: 6, typ: 0x11, codec: "S_TEXT/WEBVTT", lang: "und", ietf: "pt-BR"},
		testTrack{number: 7, typ: 0x11, codec: "S_VOBSUB", lang: "spa"},
	)
}

func TestMatroskaSubtitleTracks(t *testing.T) {
	tracks, err := matroskaSubtitleTracks(bytes.NewReader(sampleMatroska()))
	if err != nil {
		t.Fatal(err)
	}
	want := []subtitleTrack{
		{Codec: "S_TEXT/UTF8", Language: "pol"},
		{Codec: "S_HDMV/PGS", Language: "ger"},
		{Codec: "S_TEXT/ASS", Language: "eng"},
		{Codec: "S_TEXT/UTF8", Language: "fre", Forced: true},
		{Codec: "S_TEXT/WEBVTT", Language: "und", LanguageIETF: "pt-BR"},
		{Codec: "S_VOBSUB", Language: "spa"},
	}
	if len(tracks) != len(want) {
		t.Fatalf("got %d tracks %+v, want %d", len(tracks), tracks, len(want))
	}
	for i := range want {
		if tracks[i] != want[i] {
			t.Errorf("track %d = %+v, want %+v", i, tracks[i], want[i])
		}
	}

	cases := map[string]bool{
		"pl":    true,  // text track
		"de":    false, // only an image (PGS) track
		"en":    true,  // missing Language defaults to eng
		"fr":    false, // forced only
		"pt-br": true,  // LanguageIETF
		"es":    false, // VobSub is image-based
		"it":    false,
	}
	for code, want := range cases {
		l := LookupLanguage(code)
		if got := hasEmbeddedText(tracks, &l); got != want {
			t.Errorf("hasEmbeddedText(%s) = %v, want %v", code, got, want)
		}
	}
}

func TestMatroskaCorruptFile(*testing.T) {
	data := sampleMatroska()
	for _, cut := range []int{3, 20, 60, len(data) / 2} {
		// Must neither panic nor report tracks it could not read in full.
		_, _ = matroskaSubtitleTracks(bytes.NewReader(data[:cut]))
	}
	garbage := bytes.Repeat([]byte{0xff, 0x00, 0x42}, 1000)
	_, _ = matroskaSubtitleTracks(bytes.NewReader(garbage))
}

func TestHasEmbeddedSubtitle(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "movie.mkv"), sampleMatroska(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "movie.mp4"), sampleMatroska(), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	log := slog.New(slog.DiscardHandler)
	if !hasEmbeddedSubtitle(root, "movie.mkv", "pl", log) {
		t.Error("pl track not found")
	}
	if hasEmbeddedSubtitle(root, "movie.mkv", "de", log) {
		t.Error("PGS track counted as text")
	}
	if hasEmbeddedSubtitle(root, "movie.mp4", "pl", log) {
		t.Error("non-Matroska file was parsed")
	}
	if hasEmbeddedSubtitle(root, "missing.mkv", "pl", log) {
		t.Error("missing file reported a track")
	}
}
