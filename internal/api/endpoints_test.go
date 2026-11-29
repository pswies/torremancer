package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/indexer"
	"github.com/pswies/torremancer/internal/report"
	"github.com/pswies/torremancer/internal/torrent"
)

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

func obj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func TestStatusAndIndexers(t *testing.T) {
	ts := newTestServer(t, "")
	ts.engine.items = []torrent.Status{
		{ID: hashA, State: torrent.StateDownloading, DownloadRate: 100, UploadRate: 10},
		{ID: hashB, State: torrent.StateDownloading, DownloadRate: 50},
		{ID: hashC, State: torrent.StatePaused},
	}
	ts.advance(90_000_000_000)
	resp, body := ts.do(req{method: "GET", path: "/api/v1/status"})
	expect(t, resp, body, http.StatusOK, "")
	byState := obj(obj(body["downloads"])["by_state"])
	if body["version"] != "test" || body["uptime_seconds"] != 90.0 || body["download_rate"] != 150.0 || body["upload_rate"] != 10.0 ||
		byState["downloading"] != 2.0 || byState["paused"] != 1.0 || obj(body["downloads"])["total"] != 3.0 {
		t.Errorf("status = %v", body)
	}
	if body["disk_free_bytes"] == nil || obj(body["network"])["up"] != true || obj(body["subtitles"])["configured"] != true {
		t.Errorf("status = %v", body)
	}
	if tot := obj(body["totals"]); tot["uploaded"] != 300.0 || tot["downloaded"] != 1200.0 || tot["ratio"] != 0.25 {
		t.Errorf("totals = %v", body["totals"])
	}

	resp, body = ts.do(req{method: "GET", path: "/api/v1/indexers"})
	expect(t, resp, body, http.StatusOK, "")
	if body["last_query"] != nil || len(list(body["indexers"])) != 2 || obj(list(body["indexers"])[0])["last_search"] != nil {
		t.Errorf("indexers before a search = %v", body)
	}
	ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"sintel"}`})
	_, body = ts.do(req{method: "GET", path: "/api/v1/indexers"})
	first, second := obj(list(body["indexers"])[0]), obj(list(body["indexers"])[1])
	if body["last_query"] != "sintel" || first["id"] != "apibay" || first["enabled"] != true ||
		obj(first["last_search"])["outcome"] != "ok" || obj(first["last_search"])["results"] != 3.0 ||
		second["enabled"] != false || second["last_search"] != nil || list(first["categories"])[0] != "movies" ||
		first["content"] != "general" || second["content"] != "general" {
		t.Errorf("indexers = %v", body)
	}
}

func TestSearch(t *testing.T) {
	ts := newTestServer(t, "")
	resp, body := ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"sintel","limit":1}`})
	expect(t, resp, body, http.StatusOK, "")
	groups := list(body["groups"])
	if len(groups) != 1 {
		t.Fatalf("groups = %v", groups)
	}
	g := obj(groups[0])
	releases := list(g["releases"])
	best := obj(releases[0])
	if g["title"] != "Sintel" || g["kind"] != "movie" || g["release_count"] != 2.0 || len(releases) != 2 ||
		best["id"] != hashA || best["best"] != true || obj(releases[1])["best"] != false ||
		best["resolution"] != "1080p" || list(best["indexers"])[0] != "apibay" || best["seeders"] != 80.0 {
		t.Errorf("group = %v", g)
	}
	if ind := list(body["indexers"]); len(ind) != 1 || obj(ind[0])["outcome"] != "ok" {
		t.Errorf("indexers = %v", body["indexers"])
	}
	_, body = ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"sintel"}`})
	if len(list(body["groups"])) != 2 {
		t.Errorf("default limit gave %v", body["groups"])
	}
}

func TestSearchKind(t *testing.T) {
	ts := newTestServer(t, "")
	_, body := ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"nine inch nails the slip"}`})
	if body["kind"] != "all" || len(list(body["groups"])) != 3 {
		t.Errorf("default kind: kind %v, groups %v", body["kind"], body["groups"])
	}
	resp, body := ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"nine inch nails the slip","kind":"music"}`})
	expect(t, resp, body, http.StatusOK, "")
	groups := list(body["groups"])
	if body["kind"] != "music" || len(groups) != 2 {
		t.Fatalf("music: kind %v, groups %v", body["kind"], groups)
	}
	album, collection := obj(groups[0]), obj(groups[1])
	r := obj(list(album["releases"])[0])
	if album["kind"] != "album" || album["title"] != "Nine Inch Nails - The Slip" || album["artist"] != "Nine Inch Nails" ||
		album["year"] != 2008.0 || r["format"] != "mp3-320" || r["resolution"] != "" || r["best"] != true {
		t.Errorf("album = %v", album)
	}
	if collection["kind"] != "collection" || collection["title"] != "Nine Inch Nails: discography" || collection["artist"] != "Nine Inch Nails" {
		t.Errorf("collection = %v", collection)
	}
	_, body = ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"nine inch nails the slip","kind":"Video"}`})
	if g := list(body["groups"]); body["kind"] != "video" || len(g) != 1 || obj(g[0])["kind"] != "movie" || obj(g[0])["artist"] != "" ||
		obj(list(obj(g[0])["releases"])[0])["format"] != "" {
		t.Errorf("video: %v", body)
	}
	resp, body = ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"x","kind":"films"}`})
	expect(t, resp, body, http.StatusBadRequest, "bad_request")
}

func TestGrabKind(t *testing.T) {
	ts := newTestServer(t, "")
	_, body := ts.do(req{method: "POST", path: "/api/v1/grab", body: `{"query":"the slip","dry_run":true}`})
	if body["kind"] != "all" || body["decision"] != "ambiguous" || !strings.Contains(body["reason"].(string), "kind") {
		t.Errorf("default kind = %v", body)
	}
	resp, body := ts.do(req{method: "POST", path: "/api/v1/grab", body: `{"query":"the slip","kind":"music","dry_run":true}`})
	expect(t, resp, body, http.StatusOK, "")
	chosen := obj(body["chosen"])
	if body["kind"] != "music" || body["decision"] != "would_download" || obj(chosen["group"])["kind"] != "album" ||
		obj(chosen["group"])["artist"] != "Nine Inch Nails" || chosen["format"] != "mp3-320" {
		t.Errorf("music = %v", body)
	}
	resp, body = ts.do(req{method: "POST", path: "/api/v1/grab", body: `{"query":"nine inch nails discography","kind":"music"}`})
	expect(t, resp, body, http.StatusOK, "")
	if body["decision"] != "ambiguous" || body["chosen"] != nil ||
		body["reason"] != "a discography or compilation is never downloaded automatically; choose a release from the search results" {
		t.Errorf("discography = %v", body)
	}
	resp, body = ts.do(req{method: "POST", path: "/api/v1/grab", body: `{"query":"x","kind":"films"}`})
	expect(t, resp, body, http.StatusBadRequest, "bad_request")
	if len(ts.engine.added) != 0 {
		t.Errorf("added %v", ts.engine.added)
	}
}

func TestGrab(t *testing.T) {
	ts := newTestServer(t, "")
	resp, body := ts.do(req{method: "POST", path: "/api/v1/grab", body: `{"query":"noc żywych trupów","dry_run":true}`})
	expect(t, resp, body, http.StatusOK, "")
	chosen := obj(body["chosen"])
	if body["decision"] != "would_download" || obj(body["download"])["id"] != hashB ||
		obj(chosen["group"])["title"] != "Night of the Living Dead" || obj(chosen["group"])["year"] != 1968.0 || chosen["id"] != hashB ||
		list(body["other_titles"])[0] != "Night of the Living Dead" || len(ts.engine.added) != 0 {
		t.Fatalf("dry run = %v", body)
	}

	_, body = ts.do(req{method: "POST", path: "/api/v1/grab", body: `{"query":"sintel"}`})
	if body["decision"] != "ambiguous" || !strings.Contains(body["reason"].(string), "more than one title") ||
		body["download"] != nil || len(list(body["candidates"])) != 2 || len(ts.engine.added) != 0 {
		t.Errorf("ambiguous = %v", body)
	}
	_, body = ts.do(req{method: "POST", path: "/api/v1/grab", body: `{"query":"sintel","mode":"best"}`})
	if body["decision"] != "downloaded" || obj(body["download"])["id"] != hashA || len(ts.engine.added) != 1 {
		t.Errorf("best = %v", body)
	}
	_, body = ts.do(req{method: "POST", path: "/api/v1/grab", body: `{"query":"sintel 2010"}`})
	if body["decision"] != "already_present" || obj(body["download"])["id"] != hashA || len(ts.engine.added) != 1 {
		t.Errorf("again = %v", body)
	}
	_, body = ts.do(req{method: "POST", path: "/api/v1/grab", body: `{"query":"weak seeds","dry_run":true}`})
	if body["decision"] != "would_download" || obj(body["chosen"])["id"] != hashC || obj(body["chosen"])["best"] != false ||
		!strings.Contains(body["reason"].(string), "has 1 seeder") {
		t.Errorf("under-seeded recommended release = %v", body)
	}
	resp, body = ts.do(req{method: "POST", path: "/api/v1/grab", body: `{"query":"sintel","mode":"any"}`})
	expect(t, resp, body, http.StatusBadRequest, "bad_request")
}

func TestDownloads(t *testing.T) {
	ts := newTestServer(t, "")
	ts.do(req{method: "POST", path: "/api/v1/search", body: `{"query":"sintel"}`})

	resp, body := ts.do(req{method: "POST", path: "/api/v1/downloads", body: `{"id":"` + hashA + `"}`})
	expect(t, resp, body, http.StatusCreated, "")
	if d := obj(body["download"]); d["id"] != hashA || d["state"] != "metadata" {
		t.Errorf("added = %v", body)
	}
	resp, body = ts.do(req{method: "POST", path: "/api/v1/downloads", body: `{"id":"` + hashA + `"}`})
	expect(t, resp, body, http.StatusConflict, "already_present")
	if obj(body["error"])["id"] != hashA {
		t.Errorf("conflict = %v", body)
	}
	resp, body = ts.do(req{method: "POST", path: "/api/v1/downloads", body: `{"id":"` + hashC + `"}`})
	expect(t, resp, body, http.StatusNotFound, "unknown_result")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/downloads", body: `{"id":"../../etc/passwd"}`})
	expect(t, resp, body, http.StatusBadRequest, "bad_request")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/downloads", body: `{"id":"` + hashA + `","magnet":"magnet:?xt=urn:btih:` + hashB + `"}`})
	expect(t, resp, body, http.StatusBadRequest, "bad_request")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/downloads", body: `{}`})
	expect(t, resp, body, http.StatusBadRequest, "bad_request")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/downloads", body: `{"torrent_url":"file:///etc/passwd"}`})
	expect(t, resp, body, http.StatusBadRequest, "bad_request")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/downloads", body: `{"magnet":"` + indexer.MagnetFromInfoHash(hashB, "Big Buck Bunny") + `"}`})
	expect(t, resp, body, http.StatusCreated, "")
	if obj(body["download"])["name"] != "Big Buck Bunny" {
		t.Errorf("magnet add = %v", body)
	}

	resp, body = ts.do(req{method: "GET", path: "/api/v1/downloads"})
	expect(t, resp, body, http.StatusOK, "")
	ds := list(body["downloads"])
	if len(ds) != 2 || obj(obj(ds[0])["subtitles"])["pl"] != "exact" || obj(ds[0])["seconds_left"] != nil {
		t.Errorf("downloads = %v", body)
	}

	ts.engine.files[hashA] = []torrent.File{{Index: 0, Path: "Sintel.mkv", Length: 100, Completed: 25, Selected: true}}
	resp, body = ts.do(req{method: "GET", path: "/api/v1/downloads/" + strings.ToUpper(hashA)})
	expect(t, resp, body, http.StatusOK, "")
	files := list(obj(body["download"])["files"])
	if len(files) != 1 || obj(files[0])["path"] != "Sintel.mkv" || obj(files[0])["progress"] != 0.25 || obj(files[0])["selected"] != true {
		t.Errorf("files = %v", body)
	}
	_, body = ts.do(req{method: "GET", path: "/api/v1/downloads/" + hashB})
	if _, has := obj(body["download"])["files"]; has {
		t.Errorf("files before metadata = %v", body)
	}
	resp, body = ts.do(req{method: "GET", path: "/api/v1/downloads/" + hashC})
	expect(t, resp, body, http.StatusNotFound, "not_found")
	resp, body = ts.do(req{method: "GET", path: "/api/v1/downloads/zz"})
	expect(t, resp, body, http.StatusBadRequest, "bad_request")

	resp, body = ts.do(req{method: "POST", path: "/api/v1/downloads/" + hashA + "/pause"})
	expect(t, resp, body, http.StatusOK, "")
	if obj(body["download"])["state"] != "paused" {
		t.Errorf("paused = %v", body)
	}
	resp, body = ts.do(req{method: "POST", path: "/api/v1/downloads/" + hashA + "/resume", body: `{}`})
	expect(t, resp, body, http.StatusOK, "")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/downloads/" + hashA + "/resume", body: `{"now":true}`})
	expect(t, resp, body, http.StatusBadRequest, "invalid_json")
	resp, body = ts.do(req{method: "POST", path: "/api/v1/downloads/" + hashC + "/pause"})
	expect(t, resp, body, http.StatusNotFound, "not_found")

	resp, body = ts.do(req{method: "POST", path: "/api/v1/downloads/" + hashA + "/subtitles"})
	expect(t, resp, body, http.StatusConflict, "not_complete")

	resp, body = ts.do(req{method: "DELETE", path: "/api/v1/downloads/" + hashB})
	expect(t, resp, body, http.StatusOK, "")
	if body["removed"] != true || body["files_deleted"] != false {
		t.Errorf("removed = %v", body)
	}
	resp, body = ts.do(req{method: "DELETE", path: "/api/v1/downloads/" + hashA, body: `{"delete_files":true}`})
	expect(t, resp, body, http.StatusOK, "")
	if body["files_deleted"] != true {
		t.Errorf("removed = %v", body)
	}
	want := []string{"pause " + hashA, "resume " + hashA, "remove " + hashB, "remove+data " + hashA}
	if strings.Join(ts.engine.calls, ",") != strings.Join(want, ",") {
		t.Errorf("engine calls = %q", ts.engine.calls)
	}
	resp, body = ts.do(req{method: "DELETE", path: "/api/v1/downloads/" + hashA})
	expect(t, resp, body, http.StatusNotFound, "not_found")
}

func TestDownloadSeedingFields(t *testing.T) {
	ts := newTestServer(t, "")
	ts.engine.items = []torrent.Status{
		{
			ID: hashA, State: torrent.StateSeeding, Size: 1000, Completed: 1000, Uploaded: 710, Downloaded: 1100, Ratio: 0.71,
			Complete: true, SeedingTime: 5400 * time.Second,
			Seeding: torrent.Seeding{RatioGoal: 1, TimeLimit: 48 * time.Hour, Progress: 0.71, EndsBy: torrent.SeedByRatio},
		},
		{
			ID: hashB, State: torrent.StateDone, Size: 1000, Completed: 1000, Uploaded: 5, Downloaded: 1000, Ratio: 0.005,
			Complete: true, Seeding: torrent.Seeding{Progress: 1, Reached: true},
		},
		{
			ID: hashC, State: torrent.StateDownloading, Size: 1000, Completed: 400, Uploaded: 30, Downloaded: 400, Ratio: 0.03,
			Seeding: torrent.Seeding{RatioGoal: 1, Progress: 0.03, EndsBy: torrent.SeedByRatio},
		},
	}
	_, body := ts.do(req{method: "GET", path: "/api/v1/downloads"})
	ds := list(body["downloads"])
	seeding, done, downloading := obj(ds[0]), obj(ds[1]), obj(ds[2])
	sd := obj(seeding["seeding"])
	if seeding["uploaded"] != 710.0 || seeding["downloaded"] != 1100.0 || seeding["ratio"] != 0.71 ||
		sd["ratio_goal"] != 1.0 || sd["seconds"] != 5400.0 || sd["seconds_limit"] != 172800.0 || sd["progress"] != 0.71 || sd["ends_by"] != "ratio" {
		t.Errorf("seeding download = %v", seeding)
	}
	dd := obj(done["seeding"])
	_, hasGoal := dd["ratio_goal"]
	_, hasLimit := dd["seconds_limit"]
	_, hasEnds := dd["ends_by"]
	if dd == nil || hasGoal || hasLimit || hasEnds || dd["progress"] != 1.0 || dd["seconds"] != 0.0 {
		t.Errorf("done download with seeding off = %v", done)
	}
	if _, has := downloading["seeding"]; has || downloading["ratio"] != 0.03 || downloading["downloaded"] != 400.0 {
		t.Errorf("incomplete download = %v", downloading)
	}
	_, body = ts.do(req{method: "GET", path: "/api/v1/downloads/" + hashA})
	if obj(obj(body["download"])["seeding"])["ends_by"] != "ratio" {
		t.Errorf("one download = %v", body)
	}
}

func TestSubtitles(t *testing.T) {
	ts := newTestServer(t, "")
	ts.engine.items = []torrent.Status{{ID: hashA, State: torrent.StateSeeding, Path: "/dl/Sintel", Size: 1, Completed: 1}}
	ts.engine.files[hashA] = []torrent.File{{Path: "Sintel.mkv", Length: 1, Completed: 1, Selected: true}}
	resp, body := ts.do(req{method: "POST", path: "/api/v1/downloads/" + hashA + "/subtitles", body: `{"languages":["pl"]}`})
	expect(t, resp, body, http.StatusAccepted, "")
	if len(list(body["languages"])) != 1 || len(ts.subs.jobs) != 1 || ts.subs.jobs[0].Languages[0] != "pl" {
		t.Errorf("answer %v jobs %+v", body, ts.subs.jobs)
	}
	resp, body = ts.do(req{method: "POST", path: "/api/v1/downloads/" + hashA + "/subtitles"})
	expect(t, resp, body, http.StatusAccepted, "")
	if len(list(body["languages"])) != 2 {
		t.Errorf("default languages = %v", body)
	}
	resp, body = ts.do(req{method: "POST", path: "/api/v1/downloads/" + hashA + "/subtitles", body: `{"languages":["polish"]}`})
	expect(t, resp, body, http.StatusBadRequest, "bad_request")

	ts.engine.items = append(ts.engine.items, torrent.Status{ID: hashB, State: torrent.StateSeeding, Path: "/dl/album", Size: 1, Completed: 1})
	ts.engine.files[hashB] = []torrent.File{{Path: "01 - Discipline.flac", Length: 1, Completed: 1, Selected: true}}
	resp, body = ts.do(req{method: "POST", path: "/api/v1/downloads/" + hashB + "/subtitles"})
	expect(t, resp, body, http.StatusConflict, "no_video")
	if len(ts.subs.jobs) != 2 {
		t.Errorf("jobs = %+v", ts.subs.jobs)
	}
}

func TestEngineUnavailable(t *testing.T) {
	ts := newTestServer(t, "")
	ts.engine.closed = true
	resp, body := ts.do(req{method: "POST", path: "/api/v1/downloads", body: `{"magnet":"` + indexer.MagnetFromInfoHash(hashB, "x") + `"}`})
	expect(t, resp, body, http.StatusServiceUnavailable, "engine_unavailable")
}

func TestMove(t *testing.T) {
	ts := newTestServer(t, "")
	ts.engine.items = []torrent.Status{
		{ID: hashA, State: torrent.StateDownloading},
		{ID: hashB, State: torrent.StateQueued},
		{ID: hashC, State: torrent.StateQueued},
	}
	order := func() string {
		_, body := ts.do(req{method: "GET", path: "/api/v1/downloads"})
		var b strings.Builder
		for i, d := range list(body["downloads"]) {
			d := obj(d)
			if d["position"] != float64(i+1) {
				t.Errorf("download %d has position %v", i, d["position"])
			}
			b.WriteString(d["id"].(string)[:1])
			if q, ok := d["queue_position"]; ok {
				b.WriteString("#" + strconv.Itoa(int(q.(float64))))
			}
		}
		return b.String()
	}
	if got := order(); got != "ab#1c#2" {
		t.Fatalf("list = %s", got)
	}

	move := func(id, body string) (*httptest.ResponseRecorder, map[string]any) {
		return ts.do(req{method: "POST", path: "/api/v1/downloads/" + id + "/move", body: body})
	}
	resp, body := move(hashC, `{"to":"top"}`)
	expect(t, resp, body, http.StatusOK, "")
	if body["id"] != hashC || body["position"] != 1.0 || body["queue_position"] != 1.0 || len(body) != 3 {
		t.Errorf("moved = %v", body)
	}
	if got := order(); got != "c#1ab#2" {
		t.Errorf("list = %s", got)
	}
	resp, body = move(hashA, `{"position":99}`)
	expect(t, resp, body, http.StatusOK, "")
	if body["position"] != 3.0 || len(body) != 2 {
		t.Errorf("moved a running download = %v", body)
	}
	resp, body = move(strings.ToUpper(hashA), `{"position":2}`)
	expect(t, resp, body, http.StatusOK, "")
	resp, body = move(hashC, `{"to":"up"}`)
	expect(t, resp, body, http.StatusOK, "")
	if body["position"] != 1.0 {
		t.Errorf("up at the top = %v", body)
	}
	if got := order(); got != "c#1ab#2" {
		t.Errorf("list = %s", got)
	}

	for _, bad := range []struct{ body, code string }{
		{`{"to":"up","position":1}`, "bad_request"},
		{`{}`, "bad_request"},
		{``, "bad_request"},
		{`{"to":"left"}`, "bad_request"},
		{`{"position":0}`, "bad_request"},
		{`{"position":-2}`, "bad_request"},
		{`{"position":"1"}`, "invalid_json"},
		{`{"to":"top","now":true}`, "invalid_json"},
	} {
		resp, body := move(hashB, bad.body)
		expect(t, resp, body, http.StatusBadRequest, bad.code)
	}
	resp, body = move("zz", `{"to":"up"}`)
	expect(t, resp, body, http.StatusBadRequest, "bad_request")
	resp, body = move(strings.Repeat("d", 40), `{"to":"up"}`)
	expect(t, resp, body, http.StatusNotFound, "not_found")
	resp, body = ts.do(req{method: "GET", path: "/api/v1/downloads/" + hashA + "/move"})
	expect(t, resp, body, http.StatusNotFound, "not_found")
	if got := order(); got != "c#1ab#2" {
		t.Errorf("a refused move changed the list: %s", got)
	}
}

func TestConfig(t *testing.T) {
	ts := newTestServer(t, testPassword)
	resp, body := ts.do(req{method: "GET", path: "/api/v1/config"})
	expect(t, resp, body, http.StatusServiceUnavailable, "unavailable")

	cfg := config.Default()
	ts.srv.report = func() report.Report {
		return report.Report{Settings: config.Describe(cfg), Runtime: &report.Runtime{API: report.API{On: true}}}
	}
	resp, body = ts.do(req{method: "GET", path: "/api/v1/config", header: map[string]string{"Authorization": ""}})
	expect(t, resp, body, http.StatusUnauthorized, "unauthorized")

	resp, body = ts.do(req{method: "GET", path: "/api/v1/config"})
	expect(t, resp, body, http.StatusOK, "")
	settings := list(body["settings"])
	if len(settings) != len(config.Describe(cfg)) || obj(settings[0])["key"] != "download_dir" {
		t.Fatalf("settings = %v", settings)
	}
	for _, s := range settings {
		if m := obj(s); m["key"] == "api.password" && (m["secret"] != true || m["set"] != false || m["value"] != nil) {
			t.Errorf("api.password = %v", m)
		}
	}
	if obj(obj(body["runtime"])["api"])["on"] != true {
		t.Errorf("runtime = %v", body["runtime"])
	}
	resp, body = ts.do(req{method: "POST", path: "/api/v1/config", body: `{}`})
	expect(t, resp, body, http.StatusNotFound, "not_found")
}
