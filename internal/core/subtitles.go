package core

import (
	"slices"
	"strings"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/torrent"
)

// EngineView is the part of the engine used to build subtitle jobs.
type EngineView interface {
	Snapshot() []torrent.Status
	Files(id torrent.ID) ([]torrent.File, error)
}

// BuildJob describes a download for the subtitle service. ok is false
// when the download is unknown or its file list is not available.
func BuildJob(eng EngineView, id torrent.ID) (subtitles.Job, bool) {
	snap := eng.Snapshot()
	i := slices.IndexFunc(snap, func(s torrent.Status) bool { return s.ID == id })
	if i < 0 {
		return subtitles.Job{}, false
	}
	s := snap[i]
	files, err := eng.Files(id)
	if err != nil {
		return subtitles.Job{}, false
	}
	return subtitles.Job{ID: id, Root: s.Path, Files: files, Release: s.Release}, true
}

// EngineEvent reacts to an engine event: a completed download gets its
// subtitles fetched.
func (s *Service) EngineEvent(ev torrent.EngineEvent) {
	if ev.Kind != torrent.EventCompleted {
		return
	}
	if job, ok := BuildJob(s.engine, ev.ID); ok {
		s.subs.Fetch(job)
	} else {
		s.log.Warn("completed download has no file list; subtitles skipped", "id", string(ev.ID))
	}
}

// Complete reports whether every selected file of a download is
// downloaded.
func Complete(st torrent.Status) bool {
	switch st.State {
	case torrent.StateSeeding, torrent.StateDone:
		return true
	case torrent.StateQueued, torrent.StateMetadata, torrent.StateNoMetadata, torrent.StateDownloading,
		torrent.StatePaused, torrent.StateError, torrent.StateNetworkDown:
	}
	return st.Size > 0 && st.Completed >= st.Size
}

// FetchSubtitles fetches the subtitles of a complete download again in the
// background, for langs or, when langs is empty, for the configured
// languages. It returns the languages being fetched, or ErrNoVideo for a
// download without a selected video file.
func (s *Service) FetchSubtitles(id torrent.ID, langs []string) ([]string, error) {
	if len(langs) > 0 {
		langs = slices.Clone(langs)
		for i := range langs {
			langs[i] = strings.ToLower(strings.TrimSpace(langs[i]))
		}
		if err := config.ValidateLanguages(langs); err != nil {
			return nil, invalid("languages: " + strings.ReplaceAll(err.Error(), "\n", "; "))
		}
	} else {
		langs = s.Languages()
	}
	st, ok := s.Download(id)
	if !ok {
		return nil, torrent.ErrNotFound
	}
	if !Complete(st) {
		return nil, ErrNotComplete
	}
	if len(langs) == 0 {
		return nil, ErrNoLanguages
	}
	job, ok := BuildJob(s.engine, id)
	if !ok {
		return nil, ErrNotComplete
	}
	if !subtitles.HasVideo(job.Files) {
		return nil, ErrNoVideo
	}
	job.Languages = slices.Clone(langs)
	s.subs.Fetch(job)
	s.changed(ChangeSubtitles, id)
	return langs, nil
}
