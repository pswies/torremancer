// Package subtitles finds, downloads and saves subtitles for completed
// downloads.
package subtitles

import (
	"context"

	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/torrent"
)

// Provider is one subtitle source.
type Provider interface {
	// ID returns the provider id used in subtitles.providers.
	ID() string
	// Search returns candidates for one video file and language. A provider
	// that cannot serve the request (missing key, TV-only source asked for a
	// movie, quota exhausted) returns no candidates and no error.
	Search(ctx context.Context, req Request) ([]Candidate, error)
	// Download fetches a candidate and returns the subtitle file's bytes,
	// possibly still gzip or zip compressed, and the provider's file name.
	Download(ctx context.Context, c Candidate) ([]byte, string, error)
}

// Request describes the video a subtitle is wanted for.
type Request struct {
	Language string // ISO 639-1, optionally with region ("pt-br")
	Kind     release.Kind
	Title    string
	Year     int    // 0 = unknown
	Season   int    // 0 = not a TV release
	Episode  int    // 0 = not a single episode
	IMDbID   string // "tt0903747", empty if unknown

	// FileName is the video's base name, used to match release names.
	FileName string
	// FileHash is the OpenSubtitles hash as 16 lowercase hex digits; empty
	// when the file could not be read.
	FileHash string
	FileSize int64

	ReleaseGroup string
	Source       string // normalised, as in config.KnownSources
	Resolution   string
}

// Candidate is one subtitle offered by a provider.
type Candidate struct {
	ProviderID string
	// Ref is the provider's own handle for Download: a file id, a URL or a
	// page path.
	Ref string
	// VideoPath is the video file the candidate is for, relative to the
	// torrent root as in torrent.File.Path.
	VideoPath string
	Language  string
	// ReleaseName is the release the subtitle was made for, sanitised.
	ReleaseName string
	// Format is the file extension: srt, ass, ssa, sub or vtt; empty if
	// unknown before download.
	Format            string
	HashMatch         bool
	HearingImpaired   bool
	MachineTranslated bool
	Rating            float64 // provider rating, 0 = unknown
	Downloads         int
	// Year, Season and Episode are the provider's own figures, 0 = unknown.
	Year, Season, Episode int
	// Score is set by the matcher; higher is better.
	Score float64
}

// Status is the subtitle outcome for one language of a download.
type Status string

// Subtitle statuses.
const (
	StatusPending     Status = "pending"     // not searched yet or searching
	StatusExact       Status = "exact"       // file-hash match, or copied from the torrent
	StatusApproximate Status = "approximate" // matched by name
	StatusNone        Status = "none"        // nothing found
	StatusEmbedded    Status = "embedded"    // a text track in that language is inside the video
)

// Job is a completed download whose videos need subtitles.
type Job struct {
	ID torrent.ID
	// Root is the absolute path of the torrent's root file or directory.
	Root    string
	Files   []torrent.File // every file of the torrent; selection and samples are read from it
	Release torrent.ReleaseInfo
	// Languages limits a Fetch to these languages; empty means every
	// configured language. The statuses of other languages are kept.
	Languages []string
}

// Service runs subtitle fetching for downloads. The TUI depends on it.
type Service interface {
	// Fetch starts fetching subtitles for every configured language, or for
	// job.Languages when set, in the background and returns at once.
	// Statuses show the progress. With no language to fetch it does
	// nothing; for a download without a selected video file (see
	// HasVideo) it does nothing and forgets the download's statuses.
	Fetch(job Job)
	// Statuses returns the status per language for a download; nil when
	// the download is unknown to the service.
	Statuses(id torrent.ID) map[string]Status
	// Candidates searches every provider and returns all candidates for one
	// language of a download, best first, across its video files.
	Candidates(ctx context.Context, id torrent.ID, lang string) ([]Candidate, error)
	// Replace downloads c and writes it as the subtitle for c.VideoPath and
	// c.Language, replacing the saved file.
	Replace(ctx context.Context, id torrent.ID, c Candidate) error
	// Forget drops a removed download's state.
	Forget(id torrent.ID)
}
