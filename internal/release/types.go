// Package release interprets indexer results: it parses release names,
// merges duplicates, groups releases by title and ranks them.
package release

import (
	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/indexer"
)

// Interpreter turns raw search results into ranked groups. The rule-based
// implementation lives in this package; the interface lets another one
// replace it.
type Interpreter interface {
	// Interpret groups results for the query q of the given kind.
	// alternatives are other titles of the wanted work, such as its
	// original title for a translated query; groups of those titles count
	// as matching too. kind keeps the groups it fits: films and TV for
	// config.SearchVideo, albums and collections for config.SearchMusic,
	// every group for config.SearchAll or an empty kind. It is called again
	// with the full result set each time more results arrive, so it must be
	// cheap and give stable Group.Key values.
	Interpret(q string, kind config.SearchKind, alternatives []string, results []indexer.Result) Interpretation
}

// Interpretation is the outcome of Interpret.
type Interpretation struct {
	Groups []Group // ranked, best match first
}

// Kind classifies a group.
type Kind int

// Group kinds. KindOther holds results that could not be parsed as a movie,
// TV or music release; they are shown flat in one group. KindAlbum is one
// album of an artist; KindCollection is an artist's discography or a
// compilation. The values are stored with downloads, so new kinds go at
// the end.
const (
	KindOther Kind = iota
	KindMovie
	KindEpisode
	KindSeasonPack
	KindAlbum
	KindCollection
)

// IsMusic reports whether k is a music kind: KindAlbum or KindCollection.
func (k Kind) IsMusic() bool {
	return k == KindAlbum || k == KindCollection
}

// IsVideo reports whether k is a movie or TV kind.
func (k Kind) IsVideo() bool {
	return k == KindMovie || k == KindEpisode || k == KindSeasonPack
}

func (k Kind) String() string {
	switch k {
	case KindMovie:
		return "movie"
	case KindEpisode:
		return "episode"
	case KindSeasonPack:
		return "season pack"
	case KindAlbum:
		return "album"
	case KindCollection:
		return "collection"
	default:
		return "other"
	}
}

// Group is one title (a movie, an episode, a season pack, an album or a
// collection) and every release of it.
type Group struct {
	Key string // stable identity, used to keep the cursor in place
	// Title is the display title. An album's is "Artist - Album", or the
	// album alone when no release names the artist; a collection's is
	// "Artist: discography" or "Various Artists: <title>".
	Title string
	// Artist is the artist of an album or a collection; empty for video
	// groups and when no release names it.
	Artist          string
	Year            int // 0 = unknown
	Season, Episode int // Episode 0 with Season > 0 = season pack
	Kind            Kind
	Releases        []Release // ranked by score, highest first
	Best            int       // index into Releases of the automatic pick, -1 if none qualifies
}

// Flag marks a notable property of a release.
type Flag string

// Warning reports whether the flag counts against a release: a cam copy,
// a suspicious release, one without seeders, a 3D or a dubbed copy, each
// of which the score penalises.
func (f Flag) Warning() bool {
	switch f {
	case FlagCam, FlagSuspicious, FlagNoSeeders, Flag3D, FlagDubbed:
		return true
	case FlagTrusted, FlagProper, FlagRepack:
	}
	return false
}

// Release flags.
const (
	FlagCam        Flag = "cam" // cam, telesync or telecine copy
	FlagSuspicious Flag = "suspicious"
	FlagTrusted    Flag = "trusted"
	FlagNoSeeders  Flag = "no-seeders"
	FlagProper     Flag = "proper"
	FlagRepack     Flag = "repack"
	Flag3D         Flag = "3d"
	FlagDubbed     Flag = "dubbed"
)

// Release is one torrent, possibly listed by several indexers.
type Release struct {
	InfoHash string // lowercase hex; empty when no source row carried one
	Title    string // raw release name

	// Parsed attributes; empty when not recognised. Source uses the
	// normalised names from config.KnownSources.
	Resolution, Source, Codec, HDR, Audio, ReleaseGroup string
	// Format is the audio format of a music release, from
	// config.KnownMusicFormats; empty for other releases and when the name
	// gives none.
	Format string

	Size              int64 // bytes, 0 = unknown
	Seeders, Leechers int   // highest across sources, -1 = unknown

	Sources []indexer.Result // every indexer row merged into this release
	Score   float64
	Flags   []Flag
}
