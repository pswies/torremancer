// Package store persists the download list in state.json.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Version is the state.json schema version written by this package.
const Version = 1

// CorruptSuffix is appended to the name of a state file that could not be
// read; the file is moved aside under that name and an empty state is used.
const CorruptSuffix = ".corrupt"

// ErrCorrupt is wrapped by the error Open returns when the state file was
// unreadable and has been moved aside.
var ErrCorrupt = errors.New("state file unreadable")

// Subtitle statuses for Download.Subtitles.
const (
	SubtitleExact   = "exact"   // file-hash match or found inside the torrent
	SubtitleMatched = "matched" // matched by name
	SubtitleNone    = "none"    // nothing found
	// SubtitlePending marks a language whose search has not finished; it is
	// searched again on the next start.
	SubtitlePending  = "pending"
	SubtitleEmbedded = "embedded" // a text track in that language is inside the video
)

// Release is the parsed release description of a download. Kind holds the
// numeric value of release.Kind.
type Release struct {
	Kind         int    `json:"kind"`
	Title        string `json:"title,omitempty"`
	Year         int    `json:"year,omitempty"`
	Season       int    `json:"season,omitempty"`
	Episode      int    `json:"episode,omitempty"`
	ReleaseGroup string `json:"release_group,omitempty"`
	Source       string `json:"source,omitempty"`
	Resolution   string `json:"resolution,omitempty"`
	IMDbID       string `json:"imdb_id,omitempty"`
}

// Download is the persisted record of one download. The engine owns every
// field except Subtitles, which the subtitle service writes through
// SetSubtitleStatus.
type Download struct {
	// InfoHash is the lowercase hex v1 info-hash and identifies the record.
	InfoHash   string    `json:"info_hash"`
	Name       string    `json:"name"`
	AddedAt    time.Time `json:"added_at"`
	Magnet     string    `json:"magnet,omitempty"`
	TorrentURL string    `json:"torrent_url,omitempty"`

	// Selection lists the selected file indices; it is meaningful once
	// SelectionSet is true, before that the default rules apply.
	Selection    []int `json:"selection,omitempty"`
	SelectionSet bool  `json:"selection_set,omitempty"`
	// EverSelected lists every file index that was selected at some point.
	// Unselected files outside it are deleted once the torrent leaves the
	// client; files in it are the user's and are kept.
	EverSelected []int `json:"ever_selected,omitempty"`
	// WantSeason and WantEpisode come from the search query and steer the
	// default selection of a season pack.
	WantSeason  int `json:"want_season,omitempty"`
	WantEpisode int `json:"want_episode,omitempty"`

	State string `json:"state"`
	Error string `json:"error,omitempty"`
	// Completed is set once every selected file has been downloaded.
	Completed bool `json:"completed,omitempty"`
	// Size and CompletedBytes count selected files, as last seen.
	Size           int64 `json:"size"`
	CompletedBytes int64 `json:"completed_bytes"`

	// Uploaded counts bytes sent to peers and Downloaded bytes of useful
	// data received from them, across every run.
	Uploaded    int64         `json:"uploaded"`
	Downloaded  int64         `json:"downloaded"`
	SeedingTime time.Duration `json:"seeding_time_ns"`

	Release Release `json:"release"`

	// SwarmSeeders and SwarmLeechers are the latest known swarm figures,
	// -1 when unknown.
	SwarmSeeders  int `json:"swarm_seeders"`
	SwarmLeechers int `json:"swarm_leechers"`

	// Subtitles maps a language code to one of the Subtitle* statuses.
	Subtitles map[string]string `json:"subtitles,omitempty"`
}

func (d *Download) clone() Download {
	out := *d
	out.Selection = slices.Clone(d.Selection)
	out.EverSelected = slices.Clone(d.EverSelected)
	if d.Subtitles != nil {
		out.Subtitles = make(map[string]string, len(d.Subtitles))
		for k, v := range d.Subtitles {
			out.Subtitles[k] = v
		}
	}
	return out
}

// Totals count bytes sent and received across all downloads ever listed,
// including removed ones.
type Totals struct {
	Uploaded   int64 `json:"uploaded"`
	Downloaded int64 `json:"downloaded"`
}

// file is the layout of state.json. Totals is absent in files written by
// versions that did not keep them; a reader that does not know the field
// ignores it.
type file struct {
	Version   int        `json:"version"`
	Totals    *Totals    `json:"totals,omitempty"`
	Downloads []Download `json:"downloads"`
}

// Store holds the download records in memory and writes them to disk on
// Save. It is safe for concurrent use.
type Store struct {
	path string

	// saveMu serialises Save so that a later snapshot is never overwritten
	// by an earlier one.
	saveMu sync.Mutex

	mu        sync.Mutex
	downloads []Download
	totals    Totals
	dirty     bool
}

// Open loads the state file at path. A missing file gives an empty store.
// An unreadable file (bad JSON or an unsupported version) is renamed to
// path+CorruptSuffix and Open returns an empty, usable store together with
// an error wrapping ErrCorrupt. Any other error returns a nil store.
func Open(path string) (*Store, error) {
	s := &Store{path: path}
	data, err := os.ReadFile(path) //nolint:gosec // the path comes from the application's data directory
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	var f file
	decodeErr := json.Unmarshal(data, &f)
	if decodeErr == nil && f.Version != Version {
		decodeErr = fmt.Errorf("unsupported version %d", f.Version)
	}
	if decodeErr == nil {
		decodeErr = validate(f.Downloads)
	}
	if decodeErr != nil {
		aside := path + CorruptSuffix
		if err := os.Rename(path, aside); err != nil {
			return nil, fmt.Errorf("%s: %w: %w; moving it aside failed: %w", path, ErrCorrupt, decodeErr, err)
		}
		return s, fmt.Errorf("%s: %w: %w; moved to %s", path, ErrCorrupt, decodeErr, aside)
	}
	s.downloads = f.Downloads
	if f.Totals != nil {
		s.totals = *f.Totals
	} else {
		s.totals = startTotals(s.downloads)
	}
	return s, nil
}

// startTotals fills the totals of a file that has none. Such a file holds
// no received amounts, so each download's received amount starts at its
// completed size; the totals start at the sums over the listed downloads.
func startTotals(ds []Download) Totals {
	var t Totals
	for i := range ds {
		if ds[i].Downloaded == 0 {
			ds[i].Downloaded = ds[i].CompletedBytes
		}
		t.Uploaded += ds[i].Uploaded
		t.Downloaded += ds[i].Downloaded
	}
	return t
}

func validate(ds []Download) error {
	seen := make(map[string]bool, len(ds))
	for i := range ds {
		ih := ds[i].InfoHash
		if len(ih) != 40 || strings.ToLower(ih) != ih {
			return fmt.Errorf("download %d: invalid info-hash %q", i, ih)
		}
		if seen[ih] {
			return fmt.Errorf("duplicate info-hash %s", ih)
		}
		seen[ih] = true
	}
	return nil
}

// Path returns the state file location.
func (s *Store) Path() string { return s.path }

// List returns copies of all records in list order: the order they were
// added in, as changed by Reorder.
func (s *Store) List() []Download {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Download, len(s.downloads))
	for i := range s.downloads {
		out[i] = s.downloads[i].clone()
	}
	return out
}

// Get returns a copy of the record for infoHash.
func (s *Store) Get(infoHash string) (Download, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.index(infoHash); i >= 0 {
		return s.downloads[i].clone(), true
	}
	return Download{}, false
}

func (s *Store) index(infoHash string) int {
	return slices.IndexFunc(s.downloads, func(d Download) bool { return d.InfoHash == infoHash })
}

// Add appends d unless a record with the same info-hash exists. It reports
// whether d was added.
func (s *Store) Add(d Download) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.index(d.InfoHash) >= 0 {
		return false
	}
	s.downloads = append(s.downloads, d.clone())
	s.dirty = true
	return true
}

// Update applies fn to the record for infoHash in place. It reports whether
// the record exists. fn must not retain d.
func (s *Store) Update(infoHash string, fn func(d *Download)) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(infoHash)
	if i < 0 {
		return false
	}
	fn(&s.downloads[i])
	s.dirty = true
	return true
}

// Reorder puts the records in the order of infoHashes. Records it does not
// name keep their relative order after the named ones; unknown hashes are
// ignored.
func (s *Store) Reorder(infoHashes []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rank := make(map[string]int, len(infoHashes))
	for i, h := range infoHashes {
		if _, dup := rank[h]; !dup {
			rank[h] = i
		}
	}
	key := func(d *Download) int {
		if r, ok := rank[d.InfoHash]; ok {
			return r
		}
		return len(infoHashes)
	}
	slices.SortStableFunc(s.downloads, func(a, b Download) int { return key(&a) - key(&b) })
	s.dirty = true
}

// Totals returns the all-time byte counts.
func (s *Store) Totals() Totals {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.totals
}

// SetTotals replaces the all-time byte counts. Removing a download leaves
// them as they are.
func (s *Store) SetTotals(t Totals) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t != s.totals {
		s.totals = t
		s.dirty = true
	}
}

// Delete removes the record for infoHash.
func (s *Store) Delete(infoHash string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.index(infoHash); i >= 0 {
		s.downloads = slices.Delete(s.downloads, i, i+1)
		s.dirty = true
	}
}

// SetSubtitleStatus records the subtitle outcome for one language of a
// download and saves the file.
func (s *Store) SetSubtitleStatus(infoHash, lang, status string) error {
	ok := s.Update(infoHash, func(d *Download) {
		if d.Subtitles == nil {
			d.Subtitles = make(map[string]string)
		}
		d.Subtitles[lang] = status
	})
	if !ok {
		return fmt.Errorf("no download %s", infoHash)
	}
	return s.Save()
}

// SubtitleStatus returns the subtitle statuses of a download by language.
func (s *Store) SubtitleStatus(infoHash string) map[string]string {
	d, ok := s.Get(infoHash)
	if !ok {
		return nil
	}
	return d.Subtitles
}

// Save writes the state file if anything changed since the last save. The
// file is written with mode 0600 to a temporary file in the same directory,
// synced and renamed over the old one, so a crash leaves either the old or
// the new state.
func (s *Store) Save() error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()

	s.mu.Lock()
	if !s.dirty {
		s.mu.Unlock()
		return nil
	}
	totals := s.totals
	data, err := json.MarshalIndent(file{Version: Version, Totals: &totals, Downloads: s.downloads}, "", "  ")
	s.dirty = false
	s.mu.Unlock()
	if err != nil {
		return fmt.Errorf("encoding state: %w", err)
	}
	if err := WriteFileAtomic(s.path, data); err != nil {
		s.mu.Lock()
		s.dirty = true
		s.mu.Unlock()
		return err
	}
	return nil
}

// WriteFileAtomic writes data to path with mode 0600: to a temporary file
// in the same directory, synced and renamed over the old file, so a crash
// leaves either the old or the new content. Missing directories are
// created with mode 0700.
func WriteFileAtomic(path string, data []byte) (err error) {
	dir := filepath.Dir(path)
	fail := func(err error) error { return fmt.Errorf("saving %s: %w", filepath.Base(path), err) }
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fail(err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*")
	if err != nil {
		return fail(err)
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err = tmp.Chmod(0o600); err != nil {
		return fail(err)
	}
	if _, err = tmp.Write(data); err != nil {
		return fail(err)
	}
	if err = tmp.Sync(); err != nil {
		return fail(err)
	}
	if err = tmp.Close(); err != nil {
		return fail(err)
	}
	if err = os.Rename(tmpName, path); err != nil {
		return fail(err)
	}
	if d, derr := os.Open(dir); derr == nil { //nolint:gosec // directory of the file just written
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
