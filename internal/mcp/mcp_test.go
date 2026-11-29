package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pswies/torremancer/internal/api"
	"github.com/pswies/torremancer/internal/apiclient"
	"github.com/pswies/torremancer/internal/apitest"
	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/report"
	"github.com/pswies/torremancer/internal/torrent"
)

const password = "mcp-Pa55word"

var allTools = []string{
	"download", "fetch_subtitles", "get_config", "get_download", "grab", "list_downloads", "list_indexers", "move_download",
	"pause_download", "remove_download", "resume_download", "search", "status",
}

// connect serves the tools over b and returns a client session over the
// library's in-memory transport.
func connect(t *testing.T, b Backend) *sdk.ClientSession {
	t.Helper()
	st, ct := sdk.NewInMemoryTransports()
	srv := NewServer(b, "test", nil)
	ss, err := srv.Connect(t.Context(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test-client", Version: "1"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func local(t *testing.T) (*sdk.ClientSession, *apitest.Env) {
	t.Helper()
	env := apitest.New(t, api.Options{})
	return connect(t, env.Server), env
}

// call runs a tool and returns its text and structured content, failing
// the test when the call's error state is not wantErr.
func call(t *testing.T, cs *sdk.ClientSession, name string, args map[string]any, wantErr bool) (string, map[string]any) {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	txt := b.String()
	if res.IsError != wantErr {
		t.Fatalf("%s %v: IsError %v, want %v: %s", name, args, res.IsError, wantErr, txt)
	}
	var out map[string]any
	if res.StructuredContent != nil {
		data, _ := json.Marshal(res.StructuredContent)
		_ = json.Unmarshal(data, &out)
	}
	if !wantErr && out == nil {
		t.Errorf("%s: no structured content", name)
	}
	return txt, out
}

func contains(t *testing.T, what, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, got)
		}
	}
}

func TestToolList(t *testing.T) {
	cs, _ := local(t)
	if got := cs.InitializeResult().Instructions; !strings.Contains(got, "dry_run") || !strings.Contains(got, "for good") ||
		!strings.Contains(got, "set kind to music") {
		t.Errorf("instructions = %q", got)
	}
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if tool.Description == "" || len(tool.Description) > 220 {
			t.Errorf("%s: description of %d characters", tool.Name, len(tool.Description))
		}
		a := tool.Annotations
		if a == nil {
			t.Fatalf("%s: no annotations", tool.Name)
		}
		readOnly := slices.Contains([]string{"search", "list_downloads", "get_download", "status", "list_indexers", "get_config"}, tool.Name)
		if a.ReadOnlyHint != readOnly {
			t.Errorf("%s: read-only hint %v", tool.Name, a.ReadOnlyHint)
		}
		destructive := a.DestructiveHint == nil || *a.DestructiveHint
		if !readOnly && destructive != (tool.Name == "remove_download") {
			t.Errorf("%s: destructive hint %v", tool.Name, destructive)
		}
		schema, _ := json.Marshal(tool.InputSchema)
		if strings.Contains(string(schema), "torrent_url") {
			t.Errorf("%s accepts a torrent URL: %s", tool.Name, schema)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, allTools) {
		t.Errorf("tools = %v", names)
	}
}

func TestGetConfig(t *testing.T) {
	cs, _ := local(t)
	txt, out := call(t, cs, "get_config", nil, false)
	contains(t, "get_config", txt,
		"Torremancer test, running for 2 h 5 min.",
		"Download folder: /home/user/Downloads/torremancer, 44 GB free.",
		"API: on at http://127.0.0.1:42070/api/v1, no password needed. MCP: http://127.0.0.1:42070/mcp.",
		"Subtitles: on, in pl, en.",
		"Network: torrent traffic uses the normal route; peer port 42069.",
		"Downloads: 3 downloads run at once (torrent.max_active).",
		"full settings, each with where its value comes from, are in the structured data")
	want := apitest.SampleReport()
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var wantMap map[string]any
	if err := json.Unmarshal(data, &wantMap); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(out)
	exp, _ := json.Marshal(wantMap)
	if !bytes.Equal(got, exp) {
		t.Errorf("structured content differs from the API answer:\n got %s\nwant %s", got, exp)
	}
}

func TestConfigTextWithoutRuntimeOrAPI(t *testing.T) {
	r := apitest.SampleReport()
	r.Runtime.API = report.API{Address: "http://127.0.0.1:42070/api/v1", OffReason: "port 42070 is already in use"}
	r.Runtime.Subtitles.On = false
	r.Runtime.Network = report.Network{Interface: "wg0", Reason: "interface wg0 not found"}
	txt := configText(&r)
	contains(t, "config text", txt, "API: off (port 42070 is already in use).", "Subtitles: off, no languages are set.",
		"Network: bound to wg0, which is down: interface wg0 not found.")
	if strings.Contains(txt, "peer port") {
		t.Errorf("a down network shows a peer port:\n%s", txt)
	}
	long := "/home/user/" + strings.Repeat("very-long-folder-name/", 8) + "torremancer"
	r.Files.DownloadDir = long
	if txt := configText(&r); !strings.Contains(txt, "Download folder: "+long+", 44 GB free.") {
		t.Errorf("a long download folder is cut:\n%s", txt)
	}
	r.Runtime, r.Application.UptimeSeconds = nil, nil
	if txt := configText(&r); strings.Contains(txt, "API") || strings.Contains(txt, "running for") {
		t.Errorf("text without a running app:\n%s", txt)
	}
}

func TestSearchAndGrab(t *testing.T) {
	cs, env := local(t)
	txt, out := call(t, cs, "search", map[string]any{"query": "sintel"}, false)
	contains(t, "search", txt, `Search for "sintel": 2 titles`, "1. Sintel (2010), film, 2 releases",
		"recommended: Sintel.2010.1080p.BluRay.x264-GRP · 1080p · 1.5 GB · 80 seeders · id "+apitest.HashSintel,
		"Sites: 1 gave results", "call grab with a query naming it", "call download with its id")
	if len(out["groups"].([]any)) != 2 {
		t.Errorf("structured groups = %v", out["groups"])
	}
	txt, _ = call(t, cs, "search", map[string]any{"query": "sintel", "limit": 1}, false)
	contains(t, "search with limit 1", txt, "1 title,", "More titles were found")
	txt, _ = call(t, cs, "search", map[string]any{"query": "nothing at all"}, false)
	contains(t, "empty search", txt, "nothing found")
	txt, _ = call(t, cs, "search", map[string]any{"query": "sintel", "limit": 21}, true)
	contains(t, "big limit", txt, "between 1 and 20")
	txt, _ = call(t, cs, "search", map[string]any{"query": " "}, true)
	contains(t, "empty query", txt, "query must not be empty")

	txt, out = call(t, cs, "grab", map[string]any{"query": "noc żywych trupów", "dry_run": true}, false)
	contains(t, "dry run", txt, "Dry run, nothing was downloaded", "Night.of.the.Living.Dead.1968.1080p.WEB-DL.x265-GRP",
		"Night of the Living Dead (1968), film", "60 seeders", "Also searched as: Night of the Living Dead.", "call download with id "+apitest.HashNight)
	if out["decision"] != "would_download" || len(env.Engine.Snapshot()) != 0 {
		t.Errorf("dry run = %v", out)
	}
	txt, _ = call(t, cs, "grab", map[string]any{"query": "sintel"}, false)
	contains(t, "ambiguous", txt, "Nothing was downloaded: the match is not clear", "Why: more than one title",
		"Candidates:", "1. Sintel (2010), film: Sintel.2010.1080p", "2. Sintel (2012), film")
	txt, _ = call(t, cs, "grab", map[string]any{"query": "sintel", "mode": "best"}, false)
	contains(t, "grab best", txt, "Download started: Sintel.2010.1080p.BluRay.x264-GRP", "list_downloads")
	txt, _ = call(t, cs, "grab", map[string]any{"query": "sintel 2010"}, false)
	contains(t, "grab again", txt, "Already in the download list")
	txt, _ = call(t, cs, "grab", map[string]any{"query": "nothing"}, false)
	contains(t, "no match", txt, "no release of \"nothing\" can be recommended")
	txt, _ = call(t, cs, "grab", map[string]any{"query": "sintel", "mode": "any"}, true)
	contains(t, "bad mode", txt, `mode must be "strict" or "best"`)
}

func TestSearchAndGrabMusic(t *testing.T) {
	cs, env := local(t)
	txt, out := call(t, cs, "search", map[string]any{"query": "nine inch nails the slip", "kind": "music"}, false)
	contains(t, "music search", txt, `Search for "nine inch nails the slip" among music: 2 titles`,
		"1. Nine Inch Nails - The Slip (2008), album, 2 releases",
		"recommended: Nine Inch Nails - The Slip (2008) MP3 320kbps · mp3-320 · 200 MB · 40 seeders · id "+apitest.HashAlbum,
		"Nine Inch Nails - The Slip (2008) FLAC · flac · 500 MB · 30 seeders · id "+apitest.HashAlbumFLAC,
		"2. Nine Inch Nails: discography, collection, 1 release")
	if out["kind"] != "music" || len(out["groups"].([]any)) != 2 {
		t.Errorf("structured music search = %v", out)
	}
	txt, out = call(t, cs, "search", map[string]any{"query": "nine inch nails the slip"}, false)
	contains(t, "search in all", txt, `Search for "nine inch nails the slip": 3 titles`, "film")
	if out["kind"] != "all" {
		t.Errorf("default kind = %v", out["kind"])
	}
	txt, _ = call(t, cs, "search", map[string]any{"query": "sintel", "kind": "films"}, true)
	contains(t, "bad kind", txt, `kind must be "all", "video" or "music"`)

	txt, _ = call(t, cs, "grab", map[string]any{"query": "the slip", "dry_run": true}, false)
	contains(t, "grab in all", txt, "the match is not clear", "kind")
	txt, out = call(t, cs, "grab", map[string]any{"query": "the slip", "kind": "music", "dry_run": true}, false)
	contains(t, "grab music", txt, "grab would download: Nine Inch Nails - The Slip (2008) MP3 320kbps",
		"Title: Nine Inch Nails - The Slip (2008), album", "Release: mp3-320 · 200 MB · 40 seeders")
	if out["kind"] != "music" || out["decision"] != "would_download" || len(env.Engine.Snapshot()) != 0 {
		t.Errorf("music grab = %v", out)
	}
	txt, _ = call(t, cs, "grab", map[string]any{"query": "the slip", "kind": "video", "dry_run": true}, false)
	contains(t, "grab video", txt, "The Slip (2008), film")
	txt, out = call(t, cs, "grab", map[string]any{"query": "nine inch nails discography", "kind": "music", "dry_run": true}, false)
	contains(t, "grab a discography", txt, "a discography or compilation is never downloaded automatically; choose a release from the search results")
	if out["decision"] != "ambiguous" || out["chosen"] != nil {
		t.Errorf("discography grab = %v", out)
	}
	txt, _ = call(t, cs, "grab", map[string]any{"query": "x", "kind": "films"}, true)
	contains(t, "grab bad kind", txt, `kind must be "all", "video" or "music"`)
}

func TestDownloadTools(t *testing.T) {
	cs, env := local(t)
	call(t, cs, "search", map[string]any{"query": "sintel"}, false)

	txt, out := call(t, cs, "download", map[string]any{"id": apitest.HashSintel}, false)
	contains(t, "download", txt, "Download started.", "Sintel.2010.1080p.BluRay.x264-GRP", "id "+apitest.HashSintel)
	if out["download"].(map[string]any)["id"] != apitest.HashSintel {
		t.Errorf("structured = %v", out)
	}
	txt, _ = call(t, cs, "download", map[string]any{"id": apitest.HashSintel}, true)
	contains(t, "again", txt, "already in the list (id "+apitest.HashSintel+")")
	txt, _ = call(t, cs, "download", map[string]any{"id": apitest.HashNight}, true)
	contains(t, "unknown release", txt, "no search in the last 30 minutes", "search again")
	txt, _ = call(t, cs, "download", map[string]any{"id": "aaaaaa"}, true)
	contains(t, "release prefix", txt, "40 hexadecimal digits")
	txt, _ = call(t, cs, "download", map[string]any{}, true)
	contains(t, "nothing given", txt, "give exactly one of id")
	txt, _ = call(t, cs, "download", map[string]any{"id": apitest.HashSintel, "magnet": "magnet:?xt=urn:btih:" + apitest.HashNight}, true)
	contains(t, "both given", txt, "give exactly one of id")
	txt, _ = call(t, cs, "download", map[string]any{"magnet": "https://example.org/x.torrent"}, true)
	contains(t, "torrent URL", txt, "no BitTorrent v1 info-hash")
	txt, _ = call(t, cs, "download", map[string]any{"torrent_url": "https://example.org/x.torrent"}, true)
	contains(t, "torrent_url field", txt, "torrent_url")
	txt, _ = call(t, cs, "download", map[string]any{"magnet": indexer.MagnetFromInfoHash(apitest.HashNight, "Night of the Living Dead")}, false)
	contains(t, "magnet", txt, "Night of the Living Dead", "starting: getting the file list")

	env.Engine.SetItems(
		torrent.Status{
			ID: apitest.HashSintel, Name: "Sintel.2010.1080p", State: torrent.StateDownloading, Progress: 0.145,
			Size: 576_700_012, Completed: 83_886_080, DownloadRate: 7_798_940, ETA: 75_000_000_000, Path: "/dl/Sintel",
		},
		torrent.Status{ID: apitest.HashNight, Name: "Night of the\x1b[31m Living Dead\u202e", State: torrent.StatePaused, Progress: 0.5, Size: 2_000_000_000},
		torrent.Status{
			ID: apitest.HashSintel720, Name: "Sintel.720p", State: torrent.StateSeeding, Size: 1_000_000_000, Completed: 1_000_000_000,
			Uploaded: 710_000_000, Downloaded: 1_000_000_000, Ratio: 0.71, Complete: true, SeedingTime: 90 * time.Minute,
			Seeding: torrent.Seeding{RatioGoal: 1, TimeLimit: 48 * time.Hour, Progress: 0.71, EndsBy: torrent.SeedByRatio},
		},
	)
	txt, out = call(t, cs, "list_downloads", nil, false)
	contains(t, "list", txt, "3 downloads:",
		"1. Sintel.2010.1080p — downloading, 14% of 577 MB, at 7.8 MB/s, about 1 min left; sent 0 B, ratio 0.00. id "+apitest.HashSintel,
		"2. Night of the Living Dead — paused at 50% of 2.0 GB; sent 0 B, ratio 0.00. id "+apitest.HashNight,
		"3. Sintel.720p — finished (1.0 GB), now sharing it with other peers; sent 710 MB, ratio 0.71 (seeding stops at 1.00). id "+apitest.HashSintel720)
	if strings.ContainsAny(txt, "\x1b\u202e") || len(out["downloads"].([]any)) != 3 {
		t.Errorf("list = %q %v", txt, out)
	}

	env.Engine.SetFiles(apitest.HashSintel, []torrent.File{
		{Path: "Sintel.mkv", Length: 576_000_000, Completed: 83_000_000, Selected: true},
		{Path: "Sintel.nfo", Length: 9000},
	})
	txt, out = call(t, cs, "get_download", map[string]any{"id": "AAAAAA"}, false)
	contains(t, "details", txt, "Sintel.2010.1080p\nid: "+apitest.HashSintel, "State: downloading",
		"Saved in: /dl/Sintel", "Files (2):", "- Sintel.mkv · 576 MB · 14%", "- Sintel.nfo · 9.0 KB · not downloaded")
	if len(out["download"].(map[string]any)["files"].([]any)) != 2 {
		t.Errorf("structured files = %v", out)
	}
	call(t, cs, "get_download", map[string]any{"id": apitest.HashSintel}, false)
	txt, _ = call(t, cs, "get_download", map[string]any{"id": apitest.HashSintel720}, false)
	contains(t, "seeding details", txt,
		"Sharing: sent 710 MB, ratio 0.71 (seeding stops at 1.00); received 1.0 GB.",
		"Seeding: 1 h 30 min so far of at most 2 days 0 h, 71% of the way to the end of seeding; the ratio limit comes first, with 290 MB still to send.")

	txt, _ = call(t, cs, "pause_download", map[string]any{"id": "aaaaaaaa"}, false)
	contains(t, "pause", txt, "Paused.", "paused at")
	txt, _ = call(t, cs, "resume_download", map[string]any{"id": "aaaaaaaa"}, false)
	contains(t, "resume", txt, "Resumed.", "waiting for its turn")

	txt, _ = call(t, cs, "get_download", map[string]any{"id": "aaaaa"}, true)
	contains(t, "short prefix", txt, "at least its first 6 characters")
	txt, _ = call(t, cs, "get_download", map[string]any{"id": "../../etc"}, true)
	contains(t, "not hex", txt, "is not a download id")
	txt, _ = call(t, cs, "get_download", map[string]any{"id": "cccccc"}, true)
	contains(t, "unknown prefix", txt, "no download id starts with cccccc", "The downloads are:", "- Sintel.720p: "+apitest.HashSintel720)
	txt, _ = call(t, cs, "get_download", map[string]any{"id": strings.Repeat("c", 40)}, true)
	contains(t, "unknown id", txt, "no download has this id")

	env.Engine.SetItems(
		torrent.Status{ID: "abcdef0000000000000000000000000000000001", Name: "One", State: torrent.StatePaused},
		torrent.Status{ID: "abcdef0000000000000000000000000000000002", Name: "Two", State: torrent.StatePaused},
		torrent.Status{ID: apitest.HashSintel, Name: "Sintel", State: torrent.StateSeeding, Size: 1, Completed: 1, Path: "/dl/Sintel"},
	)
	txt, _ = call(t, cs, "pause_download", map[string]any{"id": "abcdef"}, true)
	contains(t, "ambiguous prefix", txt, "2 downloads have an id starting with abcdef", "- One: abcdef0000000000000000000000000000000001", "- Two:")
	txt, _ = call(t, cs, "resume_download", map[string]any{"id": "abcdef00000000000000000000000000000000020"}, true)
	contains(t, "too long", txt, "is not a download id")

	txt, out = call(t, cs, "fetch_subtitles", map[string]any{"id": "aaaaaa", "languages": []string{"pl"}}, false)
	contains(t, "subtitles", txt, "Fetching subtitles in pl for Sintel")
	if len(env.Subs.Jobs()) != 1 || out["languages"].([]any)[0] != "pl" {
		t.Errorf("subtitle jobs = %v, %v", env.Subs.Jobs(), out)
	}
	txt, _ = call(t, cs, "fetch_subtitles", map[string]any{"id": "abcdef0000000000000000000000000000000001"}, true)
	contains(t, "subtitles of an unfinished download", txt, "not complete")
	txt, _ = call(t, cs, "fetch_subtitles", map[string]any{"id": "aaaaaa", "languages": []string{"polish"}}, true)
	contains(t, "bad language", txt, "invalid language")

	txt, out = call(t, cs, "remove_download", map[string]any{"id": "abcdef0000000000000000000000000000000001"}, false)
	contains(t, "remove", txt, "Removed One from the download list; its files were kept")
	if out["files_deleted"] != false {
		t.Errorf("remove = %v", out)
	}
	txt, out = call(t, cs, "remove_download", map[string]any{"id": "aaaaaaa", "delete_files": true}, false)
	contains(t, "remove with files", txt, "Removed Sintel from the download list and deleted its files.")
	if out["files_deleted"] != true {
		t.Errorf("remove = %v", out)
	}
	if got := env.Engine.CallLog(); !slices.Contains(got, "remove+data "+apitest.HashSintel) || !slices.Contains(got, "remove abcdef0000000000000000000000000000000001") {
		t.Errorf("engine calls = %v", got)
	}

	env.Engine.SetItems()
	txt, _ = call(t, cs, "list_downloads", nil, false)
	contains(t, "empty list", txt, "The download list is empty.")
	txt, _ = call(t, cs, "pause_download", map[string]any{"id": "aaaaaa"}, true)
	contains(t, "prefix on an empty list", txt, "the download list is empty")
}

func TestDownloadRefusedAddress(t *testing.T) {
	cs, env := local(t)
	call(t, cs, "search", map[string]any{"query": "sintel"}, false)
	blocked := &httpx.BlockedAddressError{Addr: netip.MustParseAddr("192.168.1.10"), Reason: "an address on a private network", Redirect: true}
	env.Engine.AddErr = fmt.Errorf("fetching torrent file: %w", blocked)
	txt, _ := call(t, cs, "download", map[string]any{"id": apitest.HashSintel}, true)
	want := "a redirect from the torrent_url leads to 192.168.1.10, an address on a private network; set api.allow_private_torrent_urls to allow it"
	if txt != want {
		t.Errorf("tool error = %q, want %q", txt, want)
	}
}

func TestStatusAndIndexers(t *testing.T) {
	cs, env := local(t)
	env.Engine.SetItems(
		torrent.Status{ID: apitest.HashSintel, State: torrent.StateDownloading, DownloadRate: 1_500_000},
		torrent.Status{ID: apitest.HashNight, State: torrent.StatePaused},
	)
	env.Engine.SetTotals(torrent.Totals{Uploaded: 12_400_000_000, Downloaded: 31_000_000_000})
	txt, out := call(t, cs, "status", nil, false)
	contains(t, "totals", txt, "All-time totals, removed downloads included: sent 12 GB, received 31 GB, ratio 0.40.")
	contains(t, "status", txt, "Torremancer test, running for 2 h 5 min.", "Downloads: 2 (1 downloading, 1 paused).",
		"Speed: 1.5 MB/s down, 0 B/s up.", "Free space: ", "torrent traffic uses the normal route", "Subtitle languages: pl, en.")
	if out["version"] != "test" {
		t.Errorf("structured status = %v", out)
	}
	txt, out = call(t, cs, "list_indexers", nil, false)
	contains(t, "indexers", txt, "2 torrent sites are known; 1 used in searches.", "Used: apibay.", "Not used: rutor.", "No search has run yet.")
	if ix, _ := out["indexers"].([]any); len(ix) != 2 || ix[0].(map[string]any)["content"] != "general" || ix[0].(map[string]any)["enabled"] != true {
		t.Errorf("structured indexers = %v", out)
	}
	call(t, cs, "search", map[string]any{"query": "sintel"}, false)
	txt, out = call(t, cs, "list_indexers", nil, false)
	contains(t, "indexers after a search", txt, `Last search, for "sintel": Sites: 1 gave results`)
	if out["last_query"] != "sintel" {
		t.Errorf("structured indexers = %v", out)
	}
}

func TestNotRunning(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	c, err := apiclient.New(apiclient.Options{BaseURL: "http://" + addr})
	if err != nil {
		t.Fatal(err)
	}
	cs := connect(t, c)
	for _, tool := range allTools {
		args := map[string]any{"query": "sintel", "id": apitest.HashSintel}
		switch tool {
		case "status", "list_downloads", "list_indexers", "get_config":
			args = nil
		case "search", "grab":
			delete(args, "id")
		case "move_download":
			delete(args, "query")
			args["to"] = "top"
		default:
			delete(args, "query")
		}
		txt, _ := call(t, cs, tool, args, true)
		contains(t, tool, txt, "Torremancer is not running at http://"+addr, "torremancer serve", "[api]")
	}
}

// remote returns a client session whose tools call the API over HTTP.
func remote(t *testing.T, serverPassword, clientPassword string) *sdk.ClientSession {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	env := apitest.New(t, api.Options{Listen: ln.Addr().String(), Password: config.Secret(serverPassword)})
	ts := httptest.NewUnstartedServer(env.Server.Handler())
	ts.Listener = ln
	ts.Start()
	t.Cleanup(ts.Close)
	c, err := apiclient.New(apiclient.Options{BaseURL: ts.URL, Password: config.Secret(clientPassword)})
	if err != nil {
		t.Fatal(err)
	}
	return connect(t, c)
}

func TestRemoteBackend(t *testing.T) {
	cs := remote(t, password, password)
	txt, _ := call(t, cs, "grab", map[string]any{"query": "noc żywych trupów", "dry_run": true}, false)
	contains(t, "remote dry run", txt, "Dry run", "Night of the Living Dead (1968), film")
	call(t, cs, "download", map[string]any{"id": apitest.HashNight}, false)
	txt, _ = call(t, cs, "pause_download", map[string]any{"id": "bbbbbb"}, false)
	contains(t, "remote pause", txt, "Paused.")
	txt, _ = call(t, cs, "remove_download", map[string]any{"id": "bbbbbbb", "delete_files": true}, false)
	contains(t, "remote remove", txt, "deleted its files")
	if strings.Contains(txt, password) {
		t.Error("tool output shows the password")
	}

	cs = remote(t, password, "wr0ng-guess")
	txt, _ = call(t, cs, "status", nil, true)
	contains(t, "wrong password", txt, "the password is wrong", "api.password", "TORREMANCER_API_PASSWORD")
	if strings.Contains(txt, password) || strings.Contains(txt, "wr0ng-guess") {
		t.Errorf("tool error shows a password: %s", txt)
	}
}

// httpServer runs the API with the MCP endpoint on a loopback listener.
func httpServer(t *testing.T, pw string, allowed []string, logs *logBuffer) (*apitest.Env, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	var log *slog.Logger
	if logs != nil {
		log = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	env := apitest.New(t, api.Options{
		Listen: ln.Addr().String(), Password: config.Secret(pw), AllowedHosts: allowed, Logger: log,
		MCP: func(s *api.Server) http.Handler { return Handler(NewServer(s, "test", log), log) },
	})
	env.Server.Serve(ln)
	t.Cleanup(func() { _ = env.Server.Shutdown() })
	return env, env.Server.Addr()
}

// logBuffer collects log lines that server goroutines write; every access
// takes its lock.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// headers adds fixed headers to every request, and records the answers'
// status codes.
type headers struct {
	set  map[string]string
	host string
	mu   sync.Mutex
	got  []int
}

func (h *headers) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range h.set {
		r.Header.Set(k, v)
	}
	if h.host != "" {
		r.Host = h.host
	}
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil {
		h.mu.Lock()
		h.got = append(h.got, resp.StatusCode)
		h.mu.Unlock()
	}
	return resp, err
}

func httpSession(t *testing.T, addr string, h *headers) (*sdk.ClientSession, error) {
	t.Helper()
	tr := &sdk.StreamableClientTransport{Endpoint: "http://" + addr + "/mcp", HTTPClient: &http.Client{Transport: h}, MaxRetries: -1}
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test-client", Version: "1"}, nil).Connect(t.Context(), tr, nil)
	if err == nil {
		t.Cleanup(func() { _ = cs.Close() })
	}
	return cs, err
}

func TestStreamableHTTP(t *testing.T) {
	var logs logBuffer
	env, addr := httpServer(t, password, nil, &logs)
	h := &headers{set: map[string]string{"Authorization": "Bearer " + password}}
	cs, err := httpSession(t, addr, h)
	if err != nil {
		t.Fatal(err)
	}
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil || len(res.Tools) != len(allTools) {
		t.Fatalf("tools = %v, %v", res, err)
	}
	txt, _ := call(t, cs, "status", nil, false)
	contains(t, "status over HTTP", txt, "Torremancer test")
	call(t, cs, "search", map[string]any{"query": "sintel"}, false)
	call(t, cs, "download", map[string]any{"id": apitest.HashSintel}, false)
	if len(env.Engine.Snapshot()) != 1 {
		t.Error("download over HTTP did not reach the engine")
	}
	if err := cs.Close(); err != nil {
		t.Errorf("closing the session: %v", err)
	}
	// Shutdown waits for the running requests, so every request is logged
	// by the time the log is read.
	if err := env.Server.Shutdown(); err != nil {
		t.Errorf("shutdown: %v", err)
	}
	got := logs.String()
	if strings.Contains(got, password) {
		t.Errorf("log shows the password:\n%s", got)
	}
	if !strings.Contains(got, "path=/mcp") {
		t.Errorf("MCP requests not logged:\n%s", got)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, code := range h.got {
		if code == http.StatusForbidden || code == http.StatusUnsupportedMediaType || code == http.StatusUnauthorized {
			t.Errorf("a request of the session was refused by the guard: %v", h.got)
		}
	}
}

func TestStreamableHTTPRefusals(t *testing.T) {
	_, addr := httpServer(t, password, nil, nil)
	for name, h := range map[string]*headers{
		"no password":    {},
		"wrong password": {set: map[string]string{"Authorization": "Bearer nope"}},
		"foreign host":   {set: map[string]string{"Authorization": "Bearer " + password}, host: "evil.example:" + port(addr)},
		"foreign origin": {set: map[string]string{"Authorization": "Bearer " + password, "Origin": "http://evil.example"}},
	} {
		if _, err := httpSession(t, addr, h); err == nil {
			t.Errorf("%s: session started", name)
		}
	}

	_, addr = httpServer(t, "", []string{"host.docker.internal"}, nil)
	h := &headers{host: "host.docker.internal:" + port(addr), set: map[string]string{"Origin": "http://host.docker.internal:" + port(addr)}}
	cs, err := httpSession(t, addr, h)
	if err != nil {
		t.Fatalf("allowed host refused: %v", err)
	}
	call(t, cs, "list_downloads", nil, false)
}

func port(addr string) string {
	_, p, _ := net.SplitHostPort(addr)
	return p
}

func TestMoveTool(t *testing.T) {
	cs, env := local(t)
	env.Engine.SetItems(
		torrent.Status{ID: apitest.HashSintel, Name: "Sintel", State: torrent.StateDownloading, ETA: -1},
		torrent.Status{ID: apitest.HashNight, Name: "Night of the Living Dead", State: torrent.StateQueued},
		torrent.Status{ID: apitest.HashSintel720, Name: "Sintel 720p", State: torrent.StateQueued},
	)
	txt, _ := call(t, cs, "list_downloads", nil, false)
	contains(t, "list", txt, "2. Night of the Living Dead — queued #1, waiting for its turn", "3. Sintel 720p — queued #2, waiting for its turn",
		"Waiting downloads start in list order; move_download changes the order.")

	txt, out := call(t, cs, "move_download", map[string]any{"id": "dddddd", "to": "top"}, false)
	contains(t, "to the top", txt, "Moved Sintel 720p to place 1 in the download list. It is queued #1: it starts next", "id: "+apitest.HashSintel720)
	if out["position"] != 1.0 || out["queue_position"] != 1.0 {
		t.Errorf("structured = %v", out)
	}
	txt, _ = call(t, cs, "move_download", map[string]any{"id": apitest.HashNight, "position": 1}, false)
	contains(t, "to position 1", txt, "Moved Night of the Living Dead to place 1", "It is queued #1")
	txt, _ = call(t, cs, "move_download", map[string]any{"id": "dddddd", "to": "Bottom"}, false)
	contains(t, "to the bottom", txt, "Moved Sintel 720p to place 3", "It is queued #2: it starts after the 1 waiting download ahead of it.")
	txt, _ = call(t, cs, "move_download", map[string]any{"id": "aaaaaa", "to": "down"}, false)
	contains(t, "a running download", txt, "Moved Sintel to place 3")
	if strings.Contains(txt, "queued") {
		t.Errorf("a running download reported as queued: %s", txt)
	}
	txt, _ = call(t, cs, "list_downloads", nil, false)
	contains(t, "list after the moves", txt, "1. Night of the Living Dead — queued #1", "2. Sintel 720p — queued #2", "3. Sintel — downloading")

	for _, bad := range []map[string]any{
		{"id": "aaaaaa"},
		{"id": "aaaaaa", "to": "top", "position": 2},
	} {
		txt, _ = call(t, cs, "move_download", bad, true)
		contains(t, "bad target", txt, "give exactly one of to")
	}
	txt, _ = call(t, cs, "move_download", map[string]any{"id": "aaaaaa", "to": "left"}, true)
	contains(t, "unknown to", txt, `"to" must be up, down, top or bottom`)
	txt, _ = call(t, cs, "move_download", map[string]any{"id": "aaaaaa", "position": -1}, true)
	contains(t, "negative position", txt, "position must be 1 or more")
	txt, _ = call(t, cs, "move_download", map[string]any{"id": "cccccc", "to": "up"}, true)
	contains(t, "unknown id", txt, "no download id starts with cccccc")
}
