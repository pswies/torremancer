package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/pswies/torremancer/internal/core"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/sanitize"
	"github.com/pswies/torremancer/internal/torrent"
)

// maxReleasesPerGroup caps the releases listed per group.
const maxReleasesPerGroup = 20

// Search limits on the number of groups.
const (
	defaultGroupLimit = 20
	maxGroupLimit     = 100
)

// Error is an answer of the API that is not a success: the HTTP status,
// a code that names the kind of problem, and a plain message.
type Error struct {
	Status  int
	Code    string
	Message string
	// ID is the existing download of an already_present error.
	ID string
}

func (e *Error) Error() string { return e.Message }

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	ID      string `json:"id,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(v); err != nil {
		status = http.StatusInternalServerError
		buf.Reset()
		buf.WriteString(`{"error":{"code":"internal_error","message":"the answer could not be encoded"}}` + "\n")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeAPIError(w, &Error{Status: status, Code: code, Message: message})
}

func writeAPIError(w http.ResponseWriter, e *Error) {
	writeJSON(w, e.Status, errorBody{Error: errorDetail{Code: e.Code, Message: sanitize.Text(e.Message), ID: e.ID}})
}

func badRequest(msg string) *Error {
	return &Error{Status: http.StatusBadRequest, Code: "bad_request", Message: msg}
}

// decodeBody reads the request body into dst. An empty body leaves dst
// unchanged when optional is set. Unknown fields, trailing data and a body
// over MaxBodyBytes are errors.
func decodeBody(r *http.Request, dst any, optional bool) error {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return &Error{Status: http.StatusRequestEntityTooLarge, Code: "body_too_large", Message: "the request body is larger than 1 MB"}
		}
		return badRequest("the request body could not be read")
	}
	if len(bytes.TrimSpace(data)) == 0 {
		if optional {
			return nil
		}
		return badRequest("the request needs a JSON body")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return &Error{Status: http.StatusBadRequest, Code: "invalid_json", Message: "the body is not valid for this request: " + err.Error()}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return &Error{Status: http.StatusBadRequest, Code: "invalid_json", Message: "the body must hold one JSON object only"}
	}
	return nil
}

// Release is one release of a search result group.
type Release struct {
	// ID is the info-hash; null when no indexer gave one, and then the
	// release cannot be added by id.
	ID         *string `json:"id"`
	Name       string  `json:"name"`
	Size       int64   `json:"size"`
	Seeders    int     `json:"seeders"`
	Leechers   int     `json:"leechers"`
	Resolution string  `json:"resolution"`
	Source     string  `json:"source"`
	Codec      string  `json:"codec"`
	// Format is the audio format of a music release, empty otherwise.
	Format   string   `json:"format"`
	Flags    []string `json:"flags"`
	Indexers []string `json:"indexers"`
	Best     bool     `json:"best"`
}

// GroupSummary names a title: a film, an episode, a season pack, an album
// or a collection. Artist is empty for video and when no release of the
// group names one.
type GroupSummary struct {
	Title   string `json:"title"`
	Artist  string `json:"artist"`
	Year    int    `json:"year"`
	Kind    string `json:"kind"`
	Season  int    `json:"season"`
	Episode int    `json:"episode"`
}

// Group is one title of a search with its releases, best first.
type Group struct {
	GroupSummary
	Releases []Release `json:"releases"`
	// ReleaseCount is the number of releases before the cap.
	ReleaseCount int `json:"release_count"`
}

// Outcome is how one indexer did in a search: ok, failed or skipped.
type Outcome struct {
	ID      string `json:"id"`
	Outcome string `json:"outcome"`
	Results int    `json:"results"`
	Reason  string `json:"reason,omitempty"`
}

var kindNames = map[release.Kind]string{
	release.KindMovie:      "movie",
	release.KindEpisode:    "episode",
	release.KindSeasonPack: "season_pack",
	release.KindAlbum:      "album",
	release.KindCollection: "collection",
	release.KindOther:      "other",
}

func summary(g *release.Group) GroupSummary {
	return GroupSummary{
		Title: sanitize.Text(g.Title), Artist: sanitize.Text(g.Artist), Year: g.Year, Kind: kindNames[g.Kind],
		Season: g.Season, Episode: g.Episode,
	}
}

func toRelease(r *release.Release, best bool) Release {
	out := Release{
		Name: sanitize.Text(r.Title), Size: r.Size, Seeders: r.Seeders, Leechers: r.Leechers,
		Resolution: r.Resolution, Source: r.Source, Codec: r.Codec, Format: r.Format,
		Flags: []string{}, Indexers: []string{}, Best: best,
	}
	if r.InfoHash != "" {
		id := r.InfoHash
		out.ID = &id
	}
	for _, f := range r.Flags {
		out.Flags = append(out.Flags, string(f))
	}
	seen := map[string]bool{}
	for i := range r.Sources {
		if id := r.Sources[i].IndexerID; !seen[id] {
			seen[id] = true
			out.Indexers = append(out.Indexers, id)
		}
	}
	return out
}

func toGroup(query string, g *release.Group) Group {
	pick := release.GrabPick(query, g, release.GrabBest, nil)
	out := Group{GroupSummary: summary(g), Releases: []Release{}, ReleaseCount: len(g.Releases)}
	for i := range g.Releases[:min(len(g.Releases), maxReleasesPerGroup)] {
		out.Releases = append(out.Releases, toRelease(&g.Releases[i], i == pick))
	}
	return out
}

func toOutcomes(list []core.IndexerOutcome) []Outcome {
	out := make([]Outcome, 0, len(list))
	for _, o := range list {
		out = append(out, Outcome{ID: o.ID, Outcome: string(o.Outcome), Results: o.Results, Reason: o.Reason})
	}
	return out
}

// SearchResult is the answer of a search.
type SearchResult struct {
	Query string `json:"query"`
	// Kind is the search kind used: all, video or music.
	Kind        string    `json:"kind"`
	OtherTitles []string  `json:"other_titles"`
	Groups      []Group   `json:"groups"`
	Indexers    []Outcome `json:"indexers"`
}

func toSearch(sr *core.SearchResult, limit int) SearchResult {
	out := SearchResult{
		Query: sanitize.Text(sr.Query), Kind: string(sr.Kind), OtherTitles: nonNil(sr.OtherTitles),
		Groups: []Group{}, Indexers: toOutcomes(sr.Indexers),
	}
	for i := range sr.Groups[:min(len(sr.Groups), limit)] {
		out.Groups = append(out.Groups, toGroup(sr.Query, &sr.Groups[i]))
	}
	return out
}

// DownloadRef names the download a grab added, found present, or would
// add; ID is null for a release whose info-hash is known only once added.
type DownloadRef struct {
	ID   *string `json:"id"`
	Name string  `json:"name"`
}

// Chosen is the release a grab decided on, with its group.
type Chosen struct {
	Release
	Group GroupSummary `json:"group"`
}

// Candidate is one of the first groups of a grab, with the release the
// mode would take from it; Release is null when the group has none.
type Candidate struct {
	GroupSummary
	Release *Release `json:"release"`
}

// GrabResult is the answer of a grab.
type GrabResult struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
	// Kind is the search kind used: all, video or music.
	Kind        string       `json:"kind"`
	Download    *DownloadRef `json:"download,omitempty"`
	Chosen      *Chosen      `json:"chosen,omitempty"`
	Candidates  []Candidate  `json:"candidates"`
	OtherTitles []string     `json:"other_titles"`
	Indexers    []Outcome    `json:"indexers"`
}

func toGrab(g *core.GrabResult) GrabResult {
	out := GrabResult{
		Decision: string(g.Decision), Reason: g.Reason, Kind: string(g.Search.Kind), Candidates: []Candidate{},
		OtherTitles: nonNil(g.OtherTitles), Indexers: toOutcomes(g.Search.Indexers),
	}
	switch g.Decision {
	case core.GrabDownloaded, core.GrabAlreadyPresent, core.GrabWouldDownload:
		ref := &DownloadRef{Name: sanitize.Text(g.Name)}
		if g.ID != "" {
			id := string(g.ID)
			ref.ID = &id
		}
		out.Download = ref
	case core.GrabAmbiguous, core.GrabNoMatch:
	}
	if c := g.Chosen; c != nil && c.Release != nil {
		out.Chosen = &Chosen{Release: toRelease(c.Release, c.Recommended), Group: summary(&c.Group)}
	}
	for i := range g.Candidates {
		c := &g.Candidates[i]
		cj := Candidate{GroupSummary: summary(&c.Group)}
		if c.Release != nil {
			r := toRelease(c.Release, c.Recommended)
			cj.Release = &r
		}
		out.Candidates = append(out.Candidates, cj)
	}
	return out
}

// Download is one entry of the download list. Files is filled only for a
// single download whose file list is known.
type Download struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	State             string  `json:"state"`
	Error             string  `json:"error,omitempty"`
	Progress          float64 `json:"progress"`
	Size              int64   `json:"size"`
	Completed         int64   `json:"completed"`
	DownloadRate      float64 `json:"download_rate"`
	UploadRate        float64 `json:"upload_rate"`
	ConnectedSeeders  int     `json:"connected_seeders"`
	ConnectedLeechers int     `json:"connected_leechers"`
	SwarmSeeders      int     `json:"swarm_seeders"`
	SwarmLeechers     int     `json:"swarm_leechers"`
	SecondsLeft       *int64  `json:"seconds_left"`
	Uploaded          int64   `json:"uploaded"`
	Downloaded        int64   `json:"downloaded"`
	// Ratio is Uploaded divided by Size, the size of the selected files.
	Ratio float64 `json:"ratio"`
	// Seeding is present once the download is complete.
	Seeding   *Seeding          `json:"seeding,omitempty"`
	AddedAt   time.Time         `json:"added_at"`
	Path      string            `json:"path"`
	Release   GroupSummary      `json:"release"`
	Subtitles map[string]string `json:"subtitles"`
	// Position is the 1-based place in the download list.
	Position int `json:"position"`
	// QueuePosition is the 1-based place in line of a queued download,
	// absent for one that is not queued.
	QueuePosition int    `json:"queue_position,omitempty"`
	Files         []File `json:"files,omitempty"`
}

// Seeding is a complete download's progress toward the limits that end
// seeding. RatioGoal is absent when seeding is turned off and
// SecondsLimit when there is no time limit. Progress runs from 0 to 1 toward
// the limit closer to being reached and is 1 exactly when seeding stops;
// EndsBy names that limit, "ratio" or "time", and is absent when seeding is
// turned off.
type Seeding struct {
	RatioGoal    float64 `json:"ratio_goal,omitempty"`
	Seconds      int64   `json:"seconds"`
	SecondsLimit int64   `json:"seconds_limit,omitempty"`
	Progress     float64 `json:"progress"`
	EndsBy       string  `json:"ends_by,omitempty"`
}

// File is one file of a download.
type File struct {
	Path     string  `json:"path"`
	Size     int64   `json:"size"`
	Selected bool    `json:"selected"`
	Progress float64 `json:"progress"`
}

func (s *Server) toDownload(st *torrent.Status) Download {
	out := Download{
		ID: string(st.ID), Name: sanitize.Text(st.Name), State: string(st.State), Error: sanitize.Text(st.Err),
		Progress: st.Progress, Size: st.Size, Completed: st.Completed,
		DownloadRate: st.DownloadRate, UploadRate: st.UploadRate,
		ConnectedSeeders: st.ConnectedSeeders, ConnectedLeechers: st.ConnectedLeechers,
		SwarmSeeders: st.SwarmSeeders, SwarmLeechers: st.SwarmLeechers,
		Uploaded: st.Uploaded, Downloaded: st.Downloaded, Ratio: st.Ratio,
		AddedAt: st.AddedAt.UTC(), Path: st.Path,
		Release: GroupSummary{
			Title: sanitize.Text(st.Release.Title), Year: st.Release.Year, Kind: kindNames[st.Release.Kind],
			Season: st.Release.Season, Episode: st.Release.Episode,
		},
		Subtitles:     map[string]string{},
		Position:      st.Position,
		QueuePosition: st.QueuePosition,
	}
	if st.State == torrent.StateDownloading && st.ETA >= 0 {
		secs := int64(st.ETA.Round(time.Second).Seconds())
		out.SecondsLeft = &secs
	}
	if st.Complete {
		sd := st.Seeding
		out.Seeding = &Seeding{
			RatioGoal: sd.RatioGoal, Seconds: int64(st.SeedingTime / time.Second),
			SecondsLimit: int64(sd.TimeLimit / time.Second), Progress: sd.Progress, EndsBy: string(sd.EndsBy),
		}
	}
	for lang, status := range s.core.Statuses(st.ID) {
		out.Subtitles[lang] = string(status)
	}
	return out
}

func toFiles(files []torrent.File) []File {
	out := make([]File, 0, len(files))
	for _, f := range files {
		p := 0.0
		if f.Length > 0 {
			p = float64(f.Completed) / float64(f.Length)
		}
		out = append(out, File{Path: f.Path, Size: f.Length, Selected: f.Selected, Progress: p})
	}
	return out
}

// Indexer is one indexer definition and how it did in the last search.
type Indexer struct {
	ID         string             `json:"id"`
	Name       string             `json:"name"`
	Categories []indexer.Category `json:"categories"`
	// Content is "open" for a site of openly licensed works, "general"
	// for a general torrent site, and empty for a user definition that
	// does not say.
	Content    indexer.Content `json:"content"`
	Enabled    bool            `json:"enabled"`
	LastSearch *Outcome        `json:"last_search"`
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// SearchRequest is the body of a search.
type SearchRequest struct {
	Query string `json:"query"`
	// Kind is "all", "video" or "music"; empty means search.kind.
	Kind string `json:"kind,omitempty"`
	// Limit is the largest number of groups; 0 means the default.
	Limit int `json:"limit,omitempty"`
}

// GrabRequest is the body of a grab.
type GrabRequest struct {
	Query string `json:"query"`
	// Kind is "all", "video" or "music"; empty means search.kind.
	Kind string `json:"kind,omitempty"`
	// Mode is "strict" or "best"; empty means strict.
	Mode   string `json:"mode,omitempty"`
	DryRun bool   `json:"dry_run,omitempty"`
}

// AddRequest is the body of adding a download: exactly one of its fields.
type AddRequest struct {
	ID         string `json:"id,omitempty"`
	Magnet     string `json:"magnet,omitempty"`
	TorrentURL string `json:"torrent_url,omitempty"`
}

// MoveRequest is the body of a move: exactly one of To ("up", "down",
// "top" or "bottom") and Position (1-based in the whole list; a value past
// the end means the bottom).
type MoveRequest struct {
	To       string `json:"to,omitempty"`
	Position *int   `json:"position,omitempty"`
}

// Moved is the answer of a move: the download's new place in the list and,
// when it is queued, its place in line.
type Moved struct {
	ID            string `json:"id"`
	Position      int    `json:"position"`
	QueuePosition int    `json:"queue_position,omitempty"`
}

// Status is the answer of the status endpoint.
type Status struct {
	Version       string         `json:"version"`
	UptimeSeconds int64          `json:"uptime_seconds"`
	DownloadRate  float64        `json:"download_rate"`
	UploadRate    float64        `json:"upload_rate"`
	Downloads     DownloadCounts `json:"downloads"`
	// DiskFree is null when the free space cannot be read.
	DiskFree    *uint64          `json:"disk_free_bytes"`
	DownloadDir string           `json:"download_dir"`
	Network     NetworkState     `json:"network"`
	Subtitles   SubtitleSettings `json:"subtitles"`
	Totals      Totals           `json:"totals"`
}

// Totals are the bytes sent and received across all downloads ever listed,
// removed ones included. Ratio is Uploaded divided by Downloaded, 0 before
// anything was received.
type Totals struct {
	Uploaded   int64   `json:"uploaded"`
	Downloaded int64   `json:"downloaded"`
	Ratio      float64 `json:"ratio"`
}

// DownloadCounts counts the downloads, in all and per state.
type DownloadCounts struct {
	Total   int            `json:"total"`
	ByState map[string]int `json:"by_state"`
}

// NetworkState tells whether torrent traffic is bound to an interface and
// whether that interface is usable.
type NetworkState struct {
	Interface string `json:"interface"`
	Up        bool   `json:"up"`
	Degraded  bool   `json:"degraded"`
	Reason    string `json:"reason,omitempty"`
}

// SubtitleSettings are the configured subtitle languages.
type SubtitleSettings struct {
	Configured bool     `json:"configured"`
	Languages  []string `json:"languages"`
}

// IndexerList is the answer of the indexers endpoint. LastQuery is null
// before the first search.
type IndexerList struct {
	LastQuery *string   `json:"last_query"`
	Indexers  []Indexer `json:"indexers"`
}

// Removed is the answer of removing a download.
type Removed struct {
	FilesDeleted bool   `json:"files_deleted"`
	ID           string `json:"id"`
	Removed      bool   `json:"removed"`
}

// SubtitlesStarted is the answer of a subtitle fetch: the languages being
// fetched in the background.
type SubtitlesStarted struct {
	ID        string   `json:"id"`
	Languages []string `json:"languages"`
}
