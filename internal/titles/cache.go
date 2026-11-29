package titles

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/store"
)

// How long a cached answer is used. An answer with no other title is kept
// briefly, so a title that a catalogue learns later is found soon.
const (
	foundTTL    = 30 * 24 * time.Hour
	notFoundTTL = 24 * time.Hour
)

const cacheVersion = 1

type cacheFile struct {
	Version int                   `json:"version"`
	Entries map[string]cacheEntry `json:"entries"`
}

type cacheEntry struct {
	Saved        time.Time        `json:"saved"`
	IMDbID       string           `json:"imdb_id,omitempty"`
	Alternatives []cachedAltTitle `json:"alternatives,omitempty"`
}

type cachedAltTitle struct {
	Title    string   `json:"title"`
	Year     int      `json:"year,omitempty"`
	Kind     string   `json:"kind,omitempty"`
	IMDbID   string   `json:"imdb_id,omitempty"`
	Sources  []string `json:"sources,omitempty"`
	Verified bool     `json:"verified,omitempty"`
}

func (e *cacheEntry) expires() time.Time {
	if len(e.Alternatives) == 0 {
		return e.Saved.Add(notFoundTTL)
	}
	return e.Saved.Add(foundTTL)
}

// cache keeps lookup answers in memory and, when path is set, in a JSON
// file. A file that cannot be read is ignored and replaced on the next
// save. It is safe for concurrent use.
type cache struct {
	path string
	// prefix starts the key of every entry made with the current
	// definitions; entries with another prefix are dropped on save.
	prefix string

	mu      sync.Mutex
	entries map[string]cacheEntry
	loaded  bool
	// saveMu serialises writes so a later snapshot is never overwritten by
	// an earlier one.
	saveMu sync.Mutex
}

func (c *cache) load() {
	if c.loaded {
		return
	}
	c.loaded = true
	c.entries = map[string]cacheEntry{}
	if c.path == "" {
		return
	}
	data, err := os.ReadFile(c.path)
	if err != nil {
		return
	}
	var f cacheFile
	if json.Unmarshal(data, &f) != nil || f.Version != cacheVersion {
		return
	}
	for k, e := range f.Entries {
		c.entries[k] = e
	}
}

func (c *cache) get(key string, now time.Time) (indexer.TitleLookup, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.load()
	e, ok := c.entries[key]
	if !ok || !now.Before(e.expires()) {
		return indexer.TitleLookup{}, false
	}
	out := indexer.TitleLookup{IMDbID: e.IMDbID, Cached: true}
	for _, a := range e.Alternatives {
		out.Alternatives = append(out.Alternatives, indexer.AltTitle{
			Title: a.Title, Year: a.Year, Kind: indexer.Category(a.Kind), IMDbID: a.IMDbID,
			Sources: a.Sources, Verified: a.Verified,
		})
	}
	return out, true
}

// put stores an answer and writes the file, leaving out expired entries.
func (c *cache) put(key string, l indexer.TitleLookup, now time.Time) error {
	e := cacheEntry{Saved: now, IMDbID: l.IMDbID}
	for _, a := range l.Alternatives {
		e.Alternatives = append(e.Alternatives, cachedAltTitle{
			Title: a.Title, Year: a.Year, Kind: string(a.Kind), IMDbID: a.IMDbID,
			Sources: a.Sources, Verified: a.Verified,
		})
	}
	c.saveMu.Lock()
	defer c.saveMu.Unlock()
	c.mu.Lock()
	c.load()
	c.entries[key] = e
	f := cacheFile{Version: cacheVersion, Entries: map[string]cacheEntry{}}
	for k, e := range c.entries {
		if now.Before(e.expires()) && strings.HasPrefix(k, c.prefix) {
			f.Entries[k] = e
		} else {
			delete(c.entries, k)
		}
	}
	c.mu.Unlock()
	if c.path == "" {
		return nil
	}
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(c.path, data)
}
