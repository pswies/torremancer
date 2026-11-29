package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pswies/torremancer/internal/api"
	"github.com/pswies/torremancer/internal/report"
	"github.com/pswies/torremancer/internal/sanitize"
)

// Limits of the search tool, kept small for small models.
const (
	defaultSearchLimit = 5
	maxSearchLimit     = 20
	// maxReleasesShown is the number of releases per title in a search's
	// structured answer.
	maxReleasesShown = 5
)

// minPrefix is the shortest download id prefix the tools accept.
const minPrefix = 6

type tools struct{ b Backend }

type searchInput struct {
	Query string `json:"query" jsonschema:"what to look for: a title, best with its year, a show with season and episode, or an artist and album, such as \"sintel 2010\", \"pioneer one s01e05\" or \"nine inch nails the slip\""`
	Kind  string `json:"kind,omitempty" jsonschema:"what to look for: all (films, TV and music), video (films and TV only) or music (albums only); default: the search.kind set in torremancer, normally all"`
	Limit int    `json:"limit,omitempty" jsonschema:"how many titles to list, from 1 to 20; default 5"`
}

type grabInput struct {
	Query  string `json:"query" jsonschema:"the film, episode or album to download, best with its year, season and episode, or artist, such as \"sintel 2010\" or \"nine inch nails the slip\""`
	Kind   string `json:"kind,omitempty" jsonschema:"what to look for: all (films, TV and music), video (films and TV only) or music (albums only); default: the search.kind set in torremancer, normally all"`
	Mode   string `json:"mode,omitempty" jsonschema:"strict (the default) downloads only a clear match; best takes the top result even when it is not clear"`
	DryRun bool   `json:"dry_run,omitempty" jsonschema:"true only checks what would be downloaded, without downloading; default false"`
}

type downloadInput struct {
	ID     string `json:"id,omitempty" jsonschema:"the release id from search or grab, 40 characters"`
	Magnet string `json:"magnet,omitempty" jsonschema:"a magnet link starting with magnet:?"`
}

type idInput struct {
	ID string `json:"id" jsonschema:"the download id from list_downloads; its first 6 or more characters are enough"`
}

type removeInput struct {
	ID          string `json:"id" jsonschema:"the download id from list_downloads; its first 6 or more characters are enough"`
	DeleteFiles bool   `json:"delete_files,omitempty" jsonschema:"true also deletes the downloaded files for good; default false keeps them"`
}

type subtitlesInput struct {
	ID        string   `json:"id" jsonschema:"the download id from list_downloads; its first 6 or more characters are enough"`
	Languages []string `json:"languages,omitempty" jsonschema:"two-letter language codes such as [\"en\", \"pl\"]; default: the languages set in torremancer"`
}

type moveInput struct {
	ID       string `json:"id" jsonschema:"the download id from list_downloads; its first 6 or more characters are enough"`
	To       string `json:"to,omitempty" jsonschema:"where to move it: up or down one place, or to the top or bottom of the list"`
	Position int    `json:"position,omitempty" jsonschema:"the place in the list to move it to, 1 for the top; a number past the end means the bottom"`
}

type noInput struct{}

type downloadOutput struct {
	Download api.Download `json:"download"`
}

type listOutput struct {
	Downloads []api.Download `json:"downloads"`
}

func ptr[T any](v T) *T { return &v }

func readOnly(title string, openWorld bool) *sdk.ToolAnnotations {
	return &sdk.ToolAnnotations{Title: title, ReadOnlyHint: true, OpenWorldHint: ptr(openWorld)}
}

func changes(title string, destructive, idempotent, openWorld bool) *sdk.ToolAnnotations {
	return &sdk.ToolAnnotations{
		Title: title, DestructiveHint: ptr(destructive), IdempotentHint: idempotent, OpenWorldHint: ptr(openWorld),
	}
}

func addTools(s *sdk.Server, t *tools) {
	sdk.AddTool(s, &sdk.Tool{
		Name: "search",
		Description: "Search the torrent sites for a film, a TV show or music and list the matching titles with their releases and ids, to show the choices. " +
			"To download something, use grab instead: it picks a good release.",
		Annotations: readOnly("Search", true),
	}, t.search)
	sdk.AddTool(s, &sdk.Tool{
		Name: "grab",
		Description: "Search and download the best release, but only when one title clearly matches the query. " +
			"Call it with dry_run true first to check what it would download.",
		Annotations: changes("Search and download", false, false, true),
	}, t.grab)
	sdk.AddTool(s, &sdk.Tool{
		Name:        "download",
		Description: "Start downloading one release, given its id from search or grab, or a magnet link. Give exactly one of id and magnet.",
		Annotations: changes("Download a release", false, true, true),
	}, t.download)
	sdk.AddTool(s, &sdk.Tool{
		Name:        "list_downloads",
		Description: "List every download with its state, progress, speed, time left, amount sent, ratio and id.",
		Annotations: readOnly("List downloads", false),
	}, t.listDownloads)
	sdk.AddTool(s, &sdk.Tool{
		Name:        "get_download",
		Description: "Show one download in detail, with its files, peers, subtitles, amounts sent and received, and seeding progress.",
		Annotations: readOnly("Show a download", false),
	}, t.getDownload)
	sdk.AddTool(s, &sdk.Tool{
		Name:        "pause_download",
		Description: "Pause a download. It stays paused until resume_download.",
		Annotations: changes("Pause a download", false, true, false),
	}, t.pause)
	sdk.AddTool(s, &sdk.Tool{
		Name:        "resume_download",
		Description: "Resume a paused or failed download.",
		Annotations: changes("Resume a download", false, true, false),
	}, t.resume)
	sdk.AddTool(s, &sdk.Tool{
		Name: "remove_download",
		Description: "Remove a download from the list. With delete_files true, its downloaded files are deleted for good; " +
			"ask the user first.",
		Annotations: changes("Remove a download", true, false, false),
	}, t.remove)
	sdk.AddTool(s, &sdk.Tool{
		Name:        "fetch_subtitles",
		Description: "Fetch the subtitles of a finished download again, in the background.",
		Annotations: changes("Fetch subtitles", false, true, true),
	}, t.subtitles)
	sdk.AddTool(s, &sdk.Tool{
		Name: "move_download",
		Description: "Move a download in the download list. Only a few downloads run at once; the others wait and start in list order. " +
			"A running download is never stopped. Give exactly one of to and position.",
		Annotations: changes("Move a download", false, false, false),
	}, t.move)
	sdk.AddTool(s, &sdk.Tool{
		Name:        "status",
		Description: "Show torremancer's state: version, number of downloads, total speed, free disk space, subtitle languages, and all-time amounts sent and received.",
		Annotations: readOnly("Status", false),
	}, t.status)
	sdk.AddTool(s, &sdk.Tool{
		Name: "get_config",
		Description: "Show how torremancer is set up: version, download folder, free space, API and subtitles, " +
			"and every setting with where its value comes from. Keys and passwords show only as set or not set.",
		Annotations: readOnly("Show the settings", false),
	}, t.config)
	sdk.AddTool(s, &sdk.Tool{
		Name:        "list_indexers",
		Description: "List the torrent sites torremancer searches, and how each one did in the last search.",
		Annotations: readOnly("List torrent sites", false),
	}, t.indexers)
}

func text(s string) *sdk.CallToolResult {
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: s}}}
}

// toolError turns a backend error into the error the model reads.
func toolError(err error) error {
	var e *api.Error
	if !errors.As(err, &e) {
		return errors.New(sanitize.Text(err.Error()))
	}
	msg := sanitize.Text(e.Message)
	switch e.Code {
	case "already_present":
		msg += " (id " + sanitize.Text(e.ID) + ")"
	case "unknown_result":
		msg += "; search again to get current ids"
	case "unauthorized", "too_many_attempts":
		msg += "; the password of torremancer's API is set with api.password in its config file or the environment variable TORREMANCER_API_PASSWORD"
	}
	return errors.New(msg)
}

func (t *tools) search(ctx context.Context, _ *sdk.CallToolRequest, in searchInput) (*sdk.CallToolResult, api.SearchResult, error) {
	limit := in.Limit
	switch {
	case limit == 0:
		limit = defaultSearchLimit
	case limit < 0 || limit > maxSearchLimit:
		return nil, api.SearchResult{}, errors.New("limit must be between 1 and 20")
	}
	// One group more than asked tells whether more titles exist.
	sr, err := t.b.Search(ctx, api.SearchRequest{Query: in.Query, Kind: in.Kind, Limit: limit + 1})
	if err != nil {
		return nil, api.SearchResult{}, toolError(err)
	}
	more := len(sr.Groups) > limit
	sr.Groups = sr.Groups[:min(len(sr.Groups), limit)]
	for i := range sr.Groups {
		g := &sr.Groups[i]
		g.Releases = g.Releases[:min(len(g.Releases), maxReleasesShown)]
	}
	summary := text(searchText(&sr, more))
	return summary, sr, nil
}

func (t *tools) grab(ctx context.Context, _ *sdk.CallToolRequest, in grabInput) (*sdk.CallToolResult, api.GrabResult, error) {
	g, err := t.b.Grab(ctx, api.GrabRequest{Query: in.Query, Kind: in.Kind, Mode: in.Mode, DryRun: in.DryRun})
	if err != nil {
		return nil, api.GrabResult{}, toolError(err)
	}
	summary := text(grabText(in.Query, &g))
	return summary, g, nil
}

func (t *tools) download(ctx context.Context, _ *sdk.CallToolRequest, in downloadInput) (*sdk.CallToolResult, downloadOutput, error) {
	id, magnet := strings.TrimSpace(in.ID), strings.TrimSpace(in.Magnet)
	if (id == "") == (magnet == "") {
		return nil, downloadOutput{}, errors.New("give exactly one of id (a release id from search or grab) and magnet (a magnet link)")
	}
	d, err := t.b.AddDownload(ctx, api.AddRequest{ID: id, Magnet: magnet})
	if err != nil {
		return nil, downloadOutput{}, toolError(err)
	}
	return text("Download started.\n" + downloadText(&d)), downloadOutput{Download: d}, nil
}

func (t *tools) listDownloads(ctx context.Context, _ *sdk.CallToolRequest, _ noInput) (*sdk.CallToolResult, listOutput, error) {
	list, err := t.b.ListDownloads(ctx)
	if err != nil {
		return nil, listOutput{}, toolError(err)
	}
	if list == nil {
		list = []api.Download{}
	}
	return text(listText(list)), listOutput{Downloads: list}, nil
}

func (t *tools) getDownload(ctx context.Context, _ *sdk.CallToolRequest, in idInput) (*sdk.CallToolResult, downloadOutput, error) {
	d, err := t.resolve(ctx, in.ID)
	if err != nil {
		return nil, downloadOutput{}, err
	}
	if len(d.Files) == 0 {
		if d, err = t.b.GetDownload(ctx, d.ID); err != nil {
			return nil, downloadOutput{}, toolError(err)
		}
	}
	return text(detailText(&d)), downloadOutput{Download: d}, nil
}

func (t *tools) pause(ctx context.Context, _ *sdk.CallToolRequest, in idInput) (*sdk.CallToolResult, downloadOutput, error) {
	return t.control(ctx, in.ID, t.b.PauseDownload, "Paused")
}

func (t *tools) resume(ctx context.Context, _ *sdk.CallToolRequest, in idInput) (*sdk.CallToolResult, downloadOutput, error) {
	return t.control(ctx, in.ID, t.b.ResumeDownload, "Resumed")
}

func (t *tools) control(ctx context.Context, raw string, op func(context.Context, string) (api.Download, error), done string) (*sdk.CallToolResult, downloadOutput, error) {
	d, err := t.resolve(ctx, raw)
	if err != nil {
		return nil, downloadOutput{}, err
	}
	got, err := op(ctx, d.ID)
	if err != nil {
		return nil, downloadOutput{}, toolError(err)
	}
	return text(done + ".\n" + downloadText(&got)), downloadOutput{Download: got}, nil
}

func (t *tools) remove(ctx context.Context, _ *sdk.CallToolRequest, in removeInput) (*sdk.CallToolResult, api.Removed, error) {
	d, err := t.resolve(ctx, in.ID)
	if err != nil {
		return nil, api.Removed{}, err
	}
	out, err := t.b.RemoveDownload(ctx, d.ID, in.DeleteFiles)
	if err != nil {
		return nil, api.Removed{}, toolError(err)
	}
	msg := fmt.Sprintf("Removed %s from the download list", clip(d.Name))
	if in.DeleteFiles {
		msg += " and deleted its files."
	} else {
		msg += "; its files were kept in " + sanitize.Text(d.Path) + "."
	}
	return text(msg + "\nid: " + d.ID), out, nil
}

func (t *tools) subtitles(ctx context.Context, _ *sdk.CallToolRequest, in subtitlesInput) (*sdk.CallToolResult, api.SubtitlesStarted, error) {
	d, err := t.resolve(ctx, in.ID)
	if err != nil {
		return nil, api.SubtitlesStarted{}, err
	}
	out, err := t.b.FetchSubtitles(ctx, d.ID, in.Languages)
	if err != nil {
		return nil, api.SubtitlesStarted{}, toolError(err)
	}
	msg := fmt.Sprintf("Fetching subtitles in %s for %s in the background; get_download shows the result.\nid: %s",
		strings.Join(sanitizeAll(out.Languages), ", "), clip(d.Name), d.ID)
	return text(msg), out, nil
}

func (t *tools) move(ctx context.Context, _ *sdk.CallToolRequest, in moveInput) (*sdk.CallToolResult, api.Moved, error) {
	to := strings.ToLower(strings.TrimSpace(in.To))
	if (to == "") == (in.Position == 0) {
		return nil, api.Moved{}, errors.New("give exactly one of to (up, down, top or bottom) and position (1 for the top of the list)")
	}
	d, err := t.resolve(ctx, in.ID)
	if err != nil {
		return nil, api.Moved{}, err
	}
	req := api.MoveRequest{To: to}
	if in.Position != 0 {
		req.Position = ptr(in.Position)
	}
	out, err := t.b.MoveDownload(ctx, d.ID, req)
	if err != nil {
		return nil, api.Moved{}, toolError(err)
	}
	summary := text(movedText(clip(d.Name), &out))
	return summary, out, nil
}

func (t *tools) status(ctx context.Context, _ *sdk.CallToolRequest, _ noInput) (*sdk.CallToolResult, api.Status, error) {
	st, err := t.b.Status(ctx)
	if err != nil {
		return nil, api.Status{}, toolError(err)
	}
	summary := text(statusText(&st))
	return summary, st, nil
}

func (t *tools) config(ctx context.Context, _ *sdk.CallToolRequest, _ noInput) (*sdk.CallToolResult, report.Report, error) {
	r, err := t.b.Config(ctx)
	if err != nil {
		return nil, report.Report{}, toolError(err)
	}
	summary := text(configText(&r))
	return summary, r, nil
}

func (t *tools) indexers(ctx context.Context, _ *sdk.CallToolRequest, _ noInput) (*sdk.CallToolResult, api.IndexerList, error) {
	list, err := t.b.Indexers(ctx)
	if err != nil {
		return nil, api.IndexerList{}, toolError(err)
	}
	summary := text(indexersText(&list))
	return summary, list, nil
}

// resolve finds the download named by a full id or by a unique prefix of
// at least minPrefix characters.
func (t *tools) resolve(ctx context.Context, raw string) (api.Download, error) {
	id := strings.ToLower(strings.TrimSpace(raw))
	if len(id) < minPrefix || len(id) > 40 || strings.Trim(id, "0123456789abcdef") != "" {
		return api.Download{}, fmt.Errorf("%q is not a download id: give the 40-character id from list_downloads, or at least its first %d characters",
			clip(raw), minPrefix)
	}
	if len(id) == 40 {
		d, err := t.b.GetDownload(ctx, id)
		if err != nil {
			return api.Download{}, toolError(err)
		}
		return d, nil
	}
	list, err := t.b.ListDownloads(ctx)
	if err != nil {
		return api.Download{}, toolError(err)
	}
	var matches []api.Download
	for i := range list {
		if strings.HasPrefix(list[i].ID, id) {
			matches = append(matches, list[i])
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		msg := fmt.Sprintf("no download id starts with %s", id)
		if len(list) == 0 {
			return api.Download{}, errors.New(msg + "; the download list is empty")
		}
		return api.Download{}, errors.New(msg + ". The downloads are:\n" + idLines(list))
	default:
		return api.Download{}, fmt.Errorf("%d downloads have an id starting with %s; give more characters:\n%s", len(matches), id, idLines(matches))
	}
}
