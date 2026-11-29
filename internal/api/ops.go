package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/core"
	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/report"
	"github.com/pswies/torremancer/internal/sanitize"
	"github.com/pswies/torremancer/internal/torrent"
)

// The methods below do the work of the endpoints. The REST handlers and the
// MCP tools both call them, so they give the same answers. A failure is
// always an *Error.

const maxQueryLength = 200

// asError turns an error of the core or the engine into the API's answer
// for it.
func (s *Server) asError(err error) *Error {
	var apiErr *Error
	var present *core.AlreadyPresentError
	var blocked *httpx.BlockedAddressError
	switch {
	case errors.As(err, &apiErr):
		return apiErr
	case errors.As(err, &blocked):
		return privateAddress(blocked)
	case errors.As(err, &present):
		return &Error{Status: http.StatusConflict, Code: "already_present", Message: "the download is already in the list", ID: string(present.ID)}
	case errors.Is(err, core.ErrInvalid):
		return badRequest(err.Error())
	case errors.Is(err, core.ErrUnknownResult):
		return &Error{Status: http.StatusNotFound, Code: "unknown_result", Message: "no search in the last 30 minutes found a release with this id"}
	case errors.Is(err, torrent.ErrNotFound):
		return &Error{Status: http.StatusNotFound, Code: "not_found", Message: "no download has this id"}
	case errors.Is(err, core.ErrNotComplete):
		return &Error{Status: http.StatusConflict, Code: "not_complete", Message: "the download is not complete yet"}
	case errors.Is(err, core.ErrNoVideo):
		return &Error{Status: http.StatusConflict, Code: "no_video", Message: "the download has no video file, so it gets no subtitles"}
	case errors.Is(err, core.ErrNoLanguages):
		return &Error{Status: http.StatusConflict, Code: "no_languages", Message: "no subtitle languages are set; fill in subtitles.languages or send languages"}
	case errors.Is(err, torrent.ErrClosed):
		return &Error{Status: http.StatusServiceUnavailable, Code: "engine_unavailable", Message: "the download engine is not running"}
	case errors.Is(err, context.DeadlineExceeded):
		return &Error{Status: http.StatusGatewayTimeout, Code: "timeout", Message: "the request took too long"}
	default:
		s.log.Warn("api: request failed", "err", err)
		return &Error{Status: http.StatusBadGateway, Code: "failed", Message: err.Error()}
	}
}

// privateAddress is the answer to a torrent_url whose .torrent file would
// be fetched from an address that is not on the public internet.
func privateAddress(b *httpx.BlockedAddressError) *Error {
	lead := "torrent_url leads to"
	if b.Redirect {
		lead = "a redirect from the torrent_url leads to"
	}
	return &Error{
		Status: http.StatusBadRequest, Code: "private_address",
		Message: fmt.Sprintf("%s %s, %s; set api.allow_private_torrent_urls to allow it", lead, b.Addr, b.Reason),
	}
}

func parseID(id string) (torrent.ID, error) {
	h, err := core.ParseID(id)
	if err != nil {
		return "", badRequest(err.Error())
	}
	return h, nil
}

// parseKind reads the kind of a search request; empty means the server's
// default kind.
func parseKind(kind string) (config.SearchKind, error) {
	if kind == "" {
		return "", nil
	}
	k, ok := config.ParseSearchKind(kind)
	if !ok {
		return "", badRequest(`kind must be "all", "video" or "music"`)
	}
	return k, nil
}

func checkQuery(q string) error {
	q = strings.TrimSpace(q)
	switch {
	case q == "":
		return badRequest("query must not be empty")
	case len([]rune(q)) > maxQueryLength:
		return badRequest("query is longer than 200 characters")
	}
	return nil
}

// Status reports the version, uptime, speeds, download counts, free space,
// network binding, subtitle languages and all-time totals.
func (s *Server) Status(context.Context) (Status, error) {
	snap := s.core.Snapshot()
	byState := map[string]int{}
	var down, up float64
	for i := range snap {
		byState[string(snap[i].State)]++
		down += snap[i].DownloadRate
		up += snap[i].UploadRate
	}
	ns := s.core.NetworkStatus()
	langs := nonNil(s.core.Languages())
	out := Status{
		Version:       s.version,
		UptimeSeconds: int64(s.now().Sub(s.started) / time.Second),
		DownloadRate:  down,
		UploadRate:    up,
		Downloads:     DownloadCounts{Total: len(snap), ByState: byState},
		DownloadDir:   s.downloadDir,
		Network:       NetworkState{Interface: ns.Interface, Up: ns.Up, Degraded: ns.Degraded, Reason: sanitize.Text(ns.Reason)},
		Subtitles:     SubtitleSettings{Configured: len(langs) > 0, Languages: langs},
	}
	t := s.core.Totals()
	out.Totals = Totals{Uploaded: t.Uploaded, Downloaded: t.Downloaded, Ratio: t.Ratio()}
	if free, err := report.DiskFree(s.downloadDir); err == nil {
		out.DiskFree = &free
	}
	return out, nil
}

// Config reports the settings in effect, with secrets shown only as set or
// not set, and the state of the running app.
func (s *Server) Config(context.Context) (report.Report, error) {
	if s.report == nil {
		return report.Report{}, &Error{Status: http.StatusServiceUnavailable, Code: "unavailable", Message: "this server does not report its settings"}
	}
	return s.report(), nil
}

// Indexers lists every indexer definition with its outcome in the last
// search.
func (s *Server) Indexers(context.Context) (IndexerList, error) {
	query, outcomes, searched := s.core.LastSearch()
	byID := map[string]core.IndexerOutcome{}
	for _, o := range outcomes {
		byID[o.ID] = o
	}
	list := []Indexer{}
	for _, info := range s.core.Indexers() {
		ij := Indexer{ID: info.ID, Name: sanitize.Text(info.Name), Categories: nonNil(info.Categories), Content: info.Content, Enabled: info.Enabled}
		if o, ok := byID[info.ID]; ok {
			oj := toOutcomes([]core.IndexerOutcome{o})[0]
			ij.LastSearch = &oj
		}
		list = append(list, ij)
	}
	out := IndexerList{Indexers: list}
	if searched {
		q := sanitize.Text(query)
		out.LastQuery = &q
	}
	return out, nil
}

// Search runs a full search and returns up to req.Limit groups.
func (s *Server) Search(ctx context.Context, req SearchRequest) (SearchResult, error) {
	if err := checkQuery(req.Query); err != nil {
		return SearchResult{}, err
	}
	switch {
	case req.Limit == 0:
		req.Limit = defaultGroupLimit
	case req.Limit < 0 || req.Limit > maxGroupLimit:
		return SearchResult{}, badRequest("limit must be between 1 and 100")
	}
	kind, err := parseKind(req.Kind)
	if err != nil {
		return SearchResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, requestBudget)
	defer cancel()
	sr, err := s.core.SearchAll(ctx, req.Query, kind)
	if err != nil {
		return SearchResult{}, s.asError(err)
	}
	return toSearch(&sr, req.Limit), nil
}

// Grab searches and downloads the result when the match is clear.
func (s *Server) Grab(ctx context.Context, req GrabRequest) (GrabResult, error) {
	if err := checkQuery(req.Query); err != nil {
		return GrabResult{}, err
	}
	kind, err := parseKind(req.Kind)
	if err != nil {
		return GrabResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, requestBudget)
	defer cancel()
	res, err := s.core.Grab(ctx, req.Query, kind, release.GrabMode(req.Mode), req.DryRun)
	if err != nil {
		return GrabResult{}, s.asError(err)
	}
	if res.Decision == core.GrabDownloaded {
		s.log.Info("api: grabbed", "id", string(res.ID), "name", res.Name)
	}
	return toGrab(&res), nil
}

// ListDownloads returns every download in list order.
func (s *Server) ListDownloads(context.Context) ([]Download, error) {
	snap := s.core.Snapshot()
	list := make([]Download, 0, len(snap))
	for i := range snap {
		list = append(list, s.toDownload(&snap[i]))
	}
	return list, nil
}

// AddDownload adds one download from exactly one of a recent release id, a
// magnet link and a torrent URL.
func (s *Server) AddDownload(ctx context.Context, req AddRequest) (Download, error) {
	given := 0
	for _, v := range []string{req.ID, req.Magnet, req.TorrentURL} {
		if v != "" {
			given++
		}
	}
	if given != 1 {
		return Download{}, badRequest(`give exactly one of "id", "magnet" and "torrent_url"`)
	}
	ctx, cancel := context.WithTimeout(ctx, requestBudget)
	defer cancel()
	var id torrent.ID
	var err error
	if req.ID != "" {
		id, err = s.core.AddByID(ctx, req.ID)
	} else {
		id, err = s.core.AddLink(ctx, req.Magnet, req.TorrentURL)
	}
	if err != nil {
		return Download{}, s.asError(err)
	}
	st, ok := s.core.Download(id)
	if !ok {
		st = torrent.Status{ID: id}
	}
	s.log.Info("api: added", "id", string(id), "name", st.Name)
	return s.toDownload(&st), nil
}

// GetDownload returns one download with its files once they are known.
func (s *Server) GetDownload(_ context.Context, id string) (Download, error) {
	h, err := parseID(id)
	if err != nil {
		return Download{}, err
	}
	st, ok := s.core.Download(h)
	if !ok {
		return Download{}, s.asError(torrent.ErrNotFound)
	}
	out := s.toDownload(&st)
	files, err := s.core.Files(h)
	switch {
	case err == nil:
		out.Files = toFiles(files)
	case errors.Is(err, torrent.ErrNoMetadata):
	default:
		return Download{}, s.asError(err)
	}
	return out, nil
}

// PauseDownload pauses a download.
func (s *Server) PauseDownload(_ context.Context, id string) (Download, error) {
	return s.applyControl(id, s.core.Pause)
}

// ResumeDownload resumes a paused or failed download.
func (s *Server) ResumeDownload(_ context.Context, id string) (Download, error) {
	return s.applyControl(id, s.core.Resume)
}

func (s *Server) applyControl(id string, op func(torrent.ID) error) (Download, error) {
	h, err := parseID(id)
	if err != nil {
		return Download{}, err
	}
	if err := op(h); err != nil {
		return Download{}, s.asError(err)
	}
	st, _ := s.core.Download(h)
	return s.toDownload(&st), nil
}

// RemoveDownload removes a download from the list and, with deleteFiles,
// deletes its files.
func (s *Server) RemoveDownload(_ context.Context, id string, deleteFiles bool) (Removed, error) {
	h, err := parseID(id)
	if err != nil {
		return Removed{}, err
	}
	if err := s.core.Remove(h, deleteFiles); err != nil {
		return Removed{}, s.asError(err)
	}
	s.log.Info("api: removed", "id", string(h), "delete_files", deleteFiles)
	return Removed{Removed: true, ID: string(h), FilesDeleted: deleteFiles}, nil
}

// FetchSubtitles fetches the subtitles of a complete download again in the
// background, for langs or the configured languages.
func (s *Server) FetchSubtitles(_ context.Context, id string, langs []string) (SubtitlesStarted, error) {
	h, err := parseID(id)
	if err != nil {
		return SubtitlesStarted{}, err
	}
	got, err := s.core.FetchSubtitles(h, langs)
	if err != nil {
		return SubtitlesStarted{}, s.asError(err)
	}
	return SubtitlesStarted{ID: string(h), Languages: got}, nil
}

// MoveDownload changes a download's place in the list. Queued downloads
// start in list order; a move never stops a running download.
func (s *Server) MoveDownload(_ context.Context, id string, req MoveRequest) (Moved, error) {
	h, err := parseID(id)
	if err != nil {
		return Moved{}, err
	}
	var mr torrent.MoveRequest
	switch {
	case req.To != "" && req.Position != nil:
		return Moved{}, badRequest(`give exactly one of "to" and "position"`)
	case req.To != "":
		mr.To = torrent.MoveTo(req.To)
	case req.Position != nil:
		if *req.Position < 1 {
			return Moved{}, badRequest("position must be 1 or more")
		}
		mr.Position = *req.Position
	default:
		return Moved{}, badRequest(`give exactly one of "to" (up, down, top or bottom) and "position"`)
	}
	pos, err := s.core.Move(h, mr)
	if err != nil {
		return Moved{}, s.asError(err)
	}
	out := Moved{ID: string(h), Position: pos}
	if st, ok := s.core.Download(h); ok {
		out.Position, out.QueuePosition = st.Position, st.QueuePosition
	}
	s.log.Info("api: moved", "id", string(h), "position", out.Position)
	return out, nil
}
