// Package indexer searches torrent sites described by declarative
// definitions and streams their results.
package indexer

import (
	"context"
	"time"

	"github.com/pswies/torremancer/internal/config"
)

// Category is a normalised content category. Indexer definitions map their
// own category codes onto these values.
type Category string

// Categories.
const (
	CategoryMovies   Category = "movies"
	CategoryTV       Category = "tv"
	CategoryAnime    Category = "anime"
	CategoryMusic    Category = "music"
	CategoryBooks    Category = "books"
	CategorySoftware Category = "software"
	CategoryGames    Category = "games"
	// CategoryAdult results are dropped unless search.show_adult is set.
	CategoryAdult Category = "adult"
	CategoryOther Category = "other"
)

// Valid reports whether c is one of the defined categories.
func (c Category) Valid() bool {
	switch c {
	case CategoryMovies, CategoryTV, CategoryAnime, CategoryMusic, CategoryBooks,
		CategorySoftware, CategoryGames, CategoryAdult, CategoryOther:
		return true
	}
	return false
}

// Result is one row returned by an indexer. Text fields are sanitised.
type Result struct {
	IndexerID  string
	Title      string // raw release name
	InfoHash   string // lowercase hex, may be empty until resolved
	Magnet     string
	TorrentURL string
	DetailsURL string
	Size       int64 // bytes, 0 = unknown
	Seeders    int   // -1 = unknown
	Leechers   int   // -1 = unknown
	Published  time.Time
	Category   Category
	IMDbID     string // "tt" followed by digits, empty if unknown
	Trusted    bool
}

// Query is one search request.
type Query struct {
	// Text is the user's input as typed.
	Text string
	// IMDbID ("tt0063350") serves indexers that search by IMDb id. When it
	// is empty the Searcher resolves it from Text for those indexers and
	// skips them if that fails.
	IMDbID string
	// Limit is the number of results requested per indexer, substituted for
	// {{limit}}; 0 lets each indexer use its own default.
	Limit int
	// Kind selects the indexers asked: those listing movies, TV or anime
	// for config.SearchVideo, those listing music for config.SearchMusic,
	// every one for config.SearchAll or an empty kind. An indexer listing
	// other is a general site and is asked for every kind. A music search looks
	// up no other titles and no IMDb id.
	Kind config.SearchKind
}

// Event reports progress of one indexer within a search. An indexer sends
// zero or more events carrying results, then exactly one event with Done
// set; that last event may carry results too, and Err when the indexer
// failed or timed out.
type Event struct {
	IndexerID string
	Results   []Result
	Err       error
	Done      bool
	// Note is a short status that is not a failure, such as
	// "skipped: no IMDb id" on a Done event of an indexer that did not run.
	Note string
	// Titles is set on the one event that reports the outcome of the
	// search for other titles of the query. That event belongs to no
	// indexer: IndexerID is empty and Done is false.
	Titles *TitleLookup
}

// AltTitle is another title under which the searched work is known, such
// as "Night of the Living Dead" for the Polish "Noc żywych trupów".
type AltTitle struct {
	Title string
	Year  int      // 0 = unknown
	Kind  Category // empty = unknown
	// IMDbID is "tt" followed by digits, or empty.
	IMDbID string
	// Sources are the ids of the title sources that gave this title, with
	// the language in brackets where the source was asked per language,
	// such as "wikipedia (pl)".
	Sources []string
	// Verified is set when a source reported that it matched the query to
	// one of the work's titles, rather than only ranking the work first.
	Verified bool
}

// TitleSourceReport is the outcome of asking one title source.
type TitleSourceReport struct {
	ID string
	// Language is the language the source was asked in, or empty.
	Language string
	// Rows is the number of rows in the answer.
	Rows int
	// Accepted is the number of alternative titles kept from the answer.
	Accepted int
	Elapsed  time.Duration
	// Err is why the source gave no answer; nil when it answered.
	Err error
}

// TitleLookup is the outcome of looking up other titles of a query.
type TitleLookup struct {
	// Alternatives are the accepted other titles, best first.
	Alternatives []AltTitle
	// IMDbID is the IMDb id of the query's own title, when a source listed
	// a work of exactly that title.
	IMDbID string
	// Sources holds one report per source and language asked. It is empty
	// when the answer came from the cache.
	Sources []TitleSourceReport
	// Cached is set when the answer was saved from an earlier lookup.
	Cached bool
}

// Searcher runs searches across all enabled indexers.
type Searcher interface {
	// Search starts the indexers in parallel and streams their events. The
	// channel is closed when all indexers are done or ctx ends.
	Search(ctx context.Context, q Query) <-chan Event
	// Resolve fills in the fields a result lacks (magnet, info-hash, torrent
	// URL) from its indexer's detail page. It is called only when the user
	// picks the result.
	Resolve(ctx context.Context, r Result) (Result, error)
}
