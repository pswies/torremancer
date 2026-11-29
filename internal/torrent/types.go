// Package torrent is the download engine around anacrolix/torrent.
package torrent

import (
	"context"
	"errors"
	"time"

	"github.com/pswies/torremancer/internal/release"
)

// ID identifies a download: its info-hash as lowercase hex.
type ID string

// Engine adds, runs and seeds downloads.
type Engine interface {
	// Add queues a download and returns its ID. Adding a torrent that is
	// already present returns its existing ID.
	Add(ctx context.Context, req AddRequest) (ID, error)
	Pause(id ID) error
	Resume(id ID) error
	// Remove drops the download from the list, deleting its files when
	// deleteData is set.
	Remove(id ID, deleteData bool) error
	// Files lists the torrent's files; it fails before metadata is known.
	Files(id ID) ([]File, error)
	// SetFileSelection selects exactly the files with the given indices.
	SetFileSelection(id ID, indices []int) error
	// Move changes the download's place in the list and returns its new
	// 1-based position. Queued downloads start in list order; a move never
	// stops a running download.
	Move(id ID, req MoveRequest) (int, error)
	// Snapshot returns the status of every download in list order. It is
	// cheap and is called every second by the TUI.
	Snapshot() []Status
	// Totals returns the bytes sent and received across all downloads ever
	// listed, removed ones included.
	Totals() Totals
	// Events delivers state changes. The channel is closed by Close.
	Events() <-chan EngineEvent
	// Close pauses everything, saves state and releases resources.
	Close() error
}

// ReleaseInfo is the parsed release description carried with a download for
// display, file selection and subtitle matching.
type ReleaseInfo struct {
	Kind            release.Kind
	Title           string
	Year            int // 0 = unknown
	Season, Episode int // 0 = unknown; Episode 0 with Season > 0 = season pack
	ReleaseGroup    string
	Source          string // normalised, as in config.KnownSources
	Resolution      string
	IMDbID          string
}

// AddRequest describes a download to add. At least one of Magnet and
// TorrentURL must be set; a magnet is used when both are.
type AddRequest struct {
	Magnet     string
	TorrentURL string
	// CallerURL marks a TorrentURL given by an API or MCP caller rather
	// than found by a search. It is fetched through Options.CallerHTTP,
	// any other TorrentURL through Options.HTTP.
	CallerURL bool
	InfoHash  string // lowercase hex, when the indexer reported it
	Name      string // display name until metadata provides one
	Release   ReleaseInfo
	// SwarmSeeders and SwarmLeechers are the indexer's figures, -1 when
	// unknown; tracker scrapes refresh them later.
	SwarmSeeders, SwarmLeechers int
	// WantSeason and WantEpisode come from the search query (0 = not
	// given). With a season pack they restrict the default file selection
	// to that episode.
	WantSeason, WantEpisode int
}

// File is one file inside a torrent.
type File struct {
	Index     int
	Path      string // relative to the torrent root, slash-separated, sanitised
	DiskPath  string // path relative to the torrent root as stored on disk, slash-separated; Path is its display-safe form
	Length    int64  // bytes
	Completed int64  // bytes downloaded and verified
	Selected  bool
}

// State is the lifecycle state of a download. Its value is the text shown in
// the UI and stored in state.json.
type State string

// Download states.
const (
	StateQueued      State = "queued"
	StateMetadata    State = "metadata"    // waiting for metadata from peers
	StateNoMetadata  State = "no metadata" // no metadata after 60 s; still trying
	StateDownloading State = "downloading"
	StateSeeding     State = "seeding"
	StateDone        State = "done" // complete and no longer seeding
	StatePaused      State = "paused"
	StateError       State = "error"
	StateNetworkDown State = "network down" // bound interface missing or without address
)

// Status is a point-in-time view of one download.
type Status struct {
	ID    ID
	Name  string // sanitised
	State State
	Err   string // sanitised reason when State is StateError or StateNetworkDown

	Release ReleaseInfo
	AddedAt time.Time
	// Path is the absolute path of the torrent's root file or directory.
	Path string

	// Size and Completed count selected files only, in bytes.
	Size, Completed int64
	Progress        float64 // Completed / Size, 0..1
	// DownloadRate and UploadRate are smoothed, in bytes per second.
	DownloadRate, UploadRate float64
	// ETA is the remaining selected bytes over the smoothed download rate;
	// negative when stalled or unknown.
	ETA time.Duration

	// ConnectedSeeders counts connected peers that hold the whole torrent;
	// ConnectedPeers counts all connected peers, seeds included.
	ConnectedSeeders, ConnectedPeers int
	// ConnectedLeechers is ConnectedPeers minus ConnectedSeeders: connected
	// peers that are still downloading. Never negative.
	ConnectedLeechers int
	// SwarmSeeders and SwarmLeechers come from the indexer or the latest
	// tracker scrape; -1 = unknown.
	SwarmSeeders, SwarmLeechers int

	// Uploaded is the bytes sent to peers and Downloaded the bytes of
	// useful data received from them; both count across restarts.
	Uploaded, Downloaded int64
	// Ratio is Uploaded divided by Size, the size of the selected files;
	// 0 while the size is unknown. It is the ratio seed_ratio is compared
	// with.
	Ratio       float64
	SeedingTime time.Duration // running time spent seeding, persisted
	// Complete is set once every selected file is downloaded and verified.
	Complete bool
	// Seeding is the progress toward the limits that end seeding; it is
	// meaningful once Complete is set.
	Seeding Seeding

	// Position is the 1-based place in the whole list.
	Position int
	// QueuePosition is the 1-based place among the queued downloads, which
	// start in that order; 0 when the download is not queued.
	QueuePosition int
}

// SeedLimit names the limit that ends seeding.
type SeedLimit string

// Seeding limits.
const (
	SeedByRatio SeedLimit = "ratio" // torrent.seed_ratio
	SeedByTime  SeedLimit = "time"  // torrent.seed_time
)

// Seeding is the progress of a complete download toward the limits that end
// seeding. Seeding stops at the first limit reached.
type Seeding struct {
	// RatioGoal is torrent.seed_ratio; 0 means seeding is turned off and
	// a download is done as soon as it is complete.
	RatioGoal float64
	// TimeLimit is torrent.seed_time; 0 means no time limit.
	TimeLimit time.Duration
	// Progress runs from 0 to 1 toward the limit closer to being reached,
	// measured as a share of each limit. It is 1 exactly when a limit is
	// reached, and always 1 for a done download.
	Progress float64
	// EndsBy is the limit closer to being reached, or the one reached;
	// empty when seeding is turned off.
	EndsBy SeedLimit
	// BytesLeft is what is still to be sent to reach RatioGoal; TimeLeft is
	// the seeding time left before TimeLimit. Each is 0 when its limit is
	// off or reached.
	BytesLeft int64
	TimeLeft  time.Duration
	// Reached is set once a limit is reached; seeding then stops.
	Reached bool
}

// Totals are the bytes sent and received across all downloads.
type Totals struct {
	Uploaded, Downloaded int64
}

// Ratio is the bytes sent divided by the bytes received; 0 before anything
// was received.
func (t Totals) Ratio() float64 {
	if t.Downloaded <= 0 {
		return 0
	}
	return float64(t.Uploaded) / float64(t.Downloaded)
}

// SetPositions fills Position and QueuePosition of a list in list order.
func SetPositions(list []Status) {
	queued := 0
	for i := range list {
		list[i].Position = i + 1
		list[i].QueuePosition = 0
		if list[i].State == StateQueued {
			queued++
			list[i].QueuePosition = queued
		}
	}
}

// MoveTo names a relative move in the download list.
type MoveTo string

// Relative moves.
const (
	MoveUp     MoveTo = "up"
	MoveDown   MoveTo = "down"
	MoveTop    MoveTo = "top"
	MoveBottom MoveTo = "bottom"
)

// MoveRequest says where a download goes in the list: exactly one of To
// and Position is set. Position is 1-based in the whole list; a value past
// the end means the bottom.
type MoveRequest struct {
	To       MoveTo
	Position int
}

// Validate reports a request that does not name exactly one valid target.
func (r MoveRequest) Validate() error {
	switch {
	case r.To != "" && r.Position != 0:
		return errors.New(`give either "to" or "position", not both`)
	case r.To == "" && r.Position == 0:
		return errors.New(`give "to" (up, down, top or bottom) or "position"`)
	case r.To == "" && r.Position < 1:
		return errors.New("position must be 1 or more")
	}
	switch r.To {
	case "", MoveUp, MoveDown, MoveTop, MoveBottom:
		return nil
	}
	return errors.New(`"to" must be up, down, top or bottom`)
}

// Target returns the 0-based index a download at index from ends up at in
// a list of n, for a valid request. Moving past either end stays there.
func (r MoveRequest) Target(from, n int) int {
	to := from
	switch r.To {
	case MoveUp:
		to--
	case MoveDown:
		to++
	case MoveTop:
		to = 0
	case MoveBottom:
		to = n - 1
	default:
		to = r.Position - 1
	}
	return min(max(to, 0), n-1)
}

// Reorder moves the element at index from to index to, shifting the ones
// in between.
func Reorder[T any](list []T, from, to int) {
	v := list[from]
	if from < to {
		copy(list[from:to], list[from+1:to+1])
	} else {
		copy(list[to+1:from+1], list[to:from])
	}
	list[to] = v
}

// EventKind identifies an EngineEvent.
type EventKind int

// Engine event kinds.
const (
	EventMetadataReady EventKind = iota + 1
	EventCompleted               // all selected files downloaded and verified
	EventSeedingDone             // seed ratio or seed time reached; the torrent left the client
	EventError
	EventNetworkDown // bound interface lost; the client is stopped
	EventNetworkUp   // bound interface back; the client is rebuilt
	EventMoved       // the download changed its place in the list
)

func (k EventKind) String() string {
	switch k {
	case EventMetadataReady:
		return "metadata ready"
	case EventCompleted:
		return "completed"
	case EventSeedingDone:
		return "seeding done"
	case EventError:
		return "error"
	case EventNetworkDown:
		return "network down"
	case EventNetworkUp:
		return "network up"
	case EventMoved:
		return "moved"
	default:
		return "unknown"
	}
}

// EngineEvent is a state change reported by the Engine.
type EngineEvent struct {
	Kind EventKind
	ID   ID    // empty for EventNetworkDown and EventNetworkUp
	Err  error // the cause for EventError and EventNetworkDown
}
