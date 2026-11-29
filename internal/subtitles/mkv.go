package subtitles

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/remko/go-mkvparse"
)

// matroskaTrackSubtitle is the TrackType value of subtitle tracks.
const matroskaTrackSubtitle = 0x11

// textSubtitleCodecs are the Matroska codec ids of text subtitles. Image
// subtitles (S_HDMV/PGS, S_VOBSUB) need OCR to be read and do not count.
var textSubtitleCodecs = map[string]bool{
	"S_TEXT/UTF8":   true,
	"S_TEXT/ASCII":  true,
	"S_TEXT/ASS":    true,
	"S_TEXT/SSA":    true,
	"S_TEXT/WEBVTT": true,
	"S_ASS":         true,
	"S_SSA":         true,
}

// subtitleTrack is one subtitle track of a Matroska file.
type subtitleTrack struct {
	Codec string
	// Language is the ISO 639-2 code; the Matroska default "eng" when the
	// element is absent.
	Language string
	// LanguageIETF is the BCP 47 tag; empty when absent.
	LanguageIETF string
	Forced       bool
}

// isText reports whether the track is a text subtitle.
func (t subtitleTrack) isText() bool { return textSubtitleCodecs[t.Codec] }

var errTracksDone = errors.New("tracks parsed")

// trackHandler collects subtitle tracks and stops the parse at the end of
// the Tracks element.
type trackHandler struct {
	mkvparse.DefaultHandler
	tracks  []subtitleTrack
	inEntry bool
	cur     subtitleTrack
	curType int64
}

func (h *trackHandler) HandleMasterBegin(id mkvparse.ElementID, _ mkvparse.ElementInfo) (bool, error) {
	switch id {
	case mkvparse.SegmentElement, mkvparse.TracksElement:
		return true, nil
	case mkvparse.TrackEntryElement:
		h.inEntry = true
		h.cur = subtitleTrack{Language: "eng"}
		h.curType = 0
		return true, nil
	}
	return false, nil
}

func (h *trackHandler) HandleMasterEnd(id mkvparse.ElementID, _ mkvparse.ElementInfo) error {
	switch id {
	case mkvparse.TrackEntryElement:
		h.inEntry = false
		if h.curType == matroskaTrackSubtitle {
			h.tracks = append(h.tracks, h.cur)
		}
	case mkvparse.TracksElement:
		return errTracksDone
	}
	return nil
}

func (h *trackHandler) HandleString(id mkvparse.ElementID, value string, _ mkvparse.ElementInfo) error {
	if !h.inEntry {
		return nil
	}
	switch id {
	case mkvparse.CodecIDElement:
		h.cur.Codec = value
	case mkvparse.LanguageElement:
		h.cur.Language = strings.ToLower(value)
	case mkvparse.LanguageIETFElement:
		h.cur.LanguageIETF = value
	}
	return nil
}

func (h *trackHandler) HandleInteger(id mkvparse.ElementID, value int64, _ mkvparse.ElementInfo) error {
	if !h.inEntry {
		return nil
	}
	switch id {
	case mkvparse.TrackTypeElement:
		h.curType = value
	case mkvparse.FlagForcedElement:
		h.cur.Forced = value != 0
	}
	return nil
}

func (h *trackHandler) HandleDate(mkvparse.ElementID, time.Time, mkvparse.ElementInfo) error {
	return nil
}

// matroskaSubtitleTracks reads the Tracks element of a Matroska file and
// returns its subtitle tracks. It follows the SeekHead index when present, so
// clusters are skipped without being read.
func matroskaSubtitleTracks(r io.ReadSeeker) (tracks []subtitleTrack, err error) {
	defer func() {
		// The parser indexes into element data without length checks, so a
		// corrupt file can panic it.
		if p := recover(); p != nil {
			tracks, err = nil, fmt.Errorf("corrupt Matroska file: %v", p)
		}
	}()
	h := &trackHandler{}
	err = mkvparse.ParseSections(r, h, mkvparse.TracksElement)
	if err != nil && !errors.Is(err, errTracksDone) {
		return nil, fmt.Errorf("parsing Matroska tracks: %w", err)
	}
	return h.tracks, nil
}

// hasEmbeddedText reports whether tracks include a full (not forced) text
// subtitle in lang.
func hasEmbeddedText(tracks []subtitleTrack, lang *Language) bool {
	for _, t := range tracks {
		if t.isText() && !t.Forced && lang.matchesTrack(t.Language, t.LanguageIETF) {
			return true
		}
	}
	return false
}
