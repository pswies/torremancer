package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/store"
	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/torrent"
)

type fakeEngine struct {
	items    []torrent.Status
	files    map[torrent.ID][]torrent.File
	filesErr error
}

func (f *fakeEngine) Snapshot() []torrent.Status { return f.items }

func (f *fakeEngine) Files(id torrent.ID) ([]torrent.File, error) {
	if f.filesErr != nil {
		return nil, f.filesErr
	}
	files, ok := f.files[id]
	if !ok {
		return nil, torrent.ErrNoMetadata
	}
	return files, nil
}

type fakeSubs struct {
	mu       sync.Mutex
	calls    []string
	restored map[torrent.ID]map[string]subtitles.Status
	jobs     []subtitles.Job
	log      *[]string
}

func (f *fakeSubs) add(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
	if f.log != nil {
		*f.log = append(*f.log, s)
	}
}

func (f *fakeSubs) Restore(job subtitles.Job, st map[string]subtitles.Status) {
	f.add("restore " + string(job.ID))
	if f.restored == nil {
		f.restored = map[torrent.ID]map[string]subtitles.Status{}
	}
	f.restored[job.ID] = st
}

func (f *fakeSubs) Fetch(job subtitles.Job) {
	f.add("fetch " + string(job.ID))
	f.mu.Lock()
	f.jobs = append(f.jobs, job)
	f.mu.Unlock()
}
func (f *fakeSubs) Statuses(torrent.ID) map[string]subtitles.Status { return nil }
func (f *fakeSubs) Candidates(context.Context, torrent.ID, string) ([]subtitles.Candidate, error) {
	return nil, nil
}
func (f *fakeSubs) Replace(context.Context, torrent.ID, subtitles.Candidate) error { return nil }
func (f *fakeSubs) Forget(id torrent.ID)                                           { f.add("forget " + string(id)) }

func (f *fakeSubs) Close() error { f.add("subtitles close"); return nil }

func discard() *slog.Logger { return slog.New(slog.DiscardHandler) }

const (
	idA = torrent.ID("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	idB = torrent.ID("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	idC = torrent.ID("cccccccccccccccccccccccccccccccccccccccc")
	idD = torrent.ID("dddddddddddddddddddddddddddddddddddddddd")
	idE = torrent.ID("eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee")
)

func TestRestoreSubtitles(t *testing.T) {
	files := []torrent.File{{Index: 0, Path: "Movie.mkv", Length: 1e9, Selected: true}}
	eng := &fakeEngine{files: map[torrent.ID][]torrent.File{idA: files, idB: files, idC: files, idD: files}}
	for _, id := range []torrent.ID{idA, idB, idC, idD, idE} {
		eng.items = append(eng.items, torrent.Status{
			ID: id, Path: "/dl/" + string(id),
			Release: torrent.ReleaseInfo{Kind: release.KindMovie, Title: "Movie", Year: 2020},
		})
	}
	records := []store.Download{
		// Complete, every language final: restored only.
		{InfoHash: string(idA), Completed: true, Subtitles: map[string]string{"en": store.SubtitleExact, "pl": store.SubtitleMatched}},
		// Complete, one language still pending: fetched again.
		{InfoHash: string(idB), Completed: true, Subtitles: map[string]string{"en": store.SubtitleNone, "pl": store.SubtitlePending}},
		// Complete without any status: fetched.
		{InfoHash: string(idC), Completed: true},
		// Not complete: restored, not fetched.
		{InfoHash: string(idD)},
		// File list unknown: skipped.
		{InfoHash: string(idE), Completed: true},
	}
	subs := &fakeSubs{}
	restoreSubtitles(records, eng, subs, []string{"en", "pl"})
	want := []string{
		"restore " + string(idA),
		"restore " + string(idB), "fetch " + string(idB),
		"restore " + string(idC), "fetch " + string(idC),
		"restore " + string(idD),
	}
	if !reflect.DeepEqual(subs.calls, want) {
		t.Errorf("calls = %q\nwant %q", subs.calls, want)
	}
	if got := subs.restored[idA]; got["en"] != subtitles.StatusExact || got["pl"] != subtitles.StatusApproximate {
		t.Errorf("restored statuses = %v", got)
	}
	job := subs.jobs[0]
	if job.ID != idB || job.Root != "/dl/"+string(idB) || len(job.Files) != 1 || job.Release.Title != "Movie" {
		t.Errorf("job = %+v", job)
	}
}

func TestNeedsFetchWhenALanguageWasAdded(t *testing.T) {
	st := map[string]subtitles.Status{"en": subtitles.StatusExact}
	if needsFetch(st, []string{"en"}) {
		t.Error("final status needs no fetch")
	}
	if !needsFetch(st, []string{"en", "de"}) {
		t.Error("a newly configured language needs a fetch")
	}
}

func TestStatusMappingRoundTrip(t *testing.T) {
	for st, stored := range subtitleToStore {
		got := fromStore(map[string]string{"en": stored})
		if got["en"] != st {
			t.Errorf("%s -> %q -> %q", st, stored, got["en"])
		}
	}
	if got := fromStore(map[string]string{"en": "bogus"}); len(got) != 0 {
		t.Errorf("unknown value kept: %v", got)
	}
}

func TestStoreSinkPersists(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	st.Add(store.Download{InfoHash: string(idA), Name: "x"})
	sink := storeSink{store: st, log: discard()}
	sink.SetSubtitleStatus(idA, "en", subtitles.StatusApproximate)
	sink.SetSubtitleStatus(idA, "pl", subtitles.StatusEmbedded)
	sink.SetSubtitleStatus(idB, "en", subtitles.StatusExact) // unknown download: ignored
	got := st.SubtitleStatus(string(idA))
	if got["en"] != store.SubtitleMatched || got["pl"] != store.SubtitleEmbedded {
		t.Errorf("stored = %v", got)
	}
}

func TestPumpEventsHandlesThenSends(t *testing.T) {
	events := make(chan torrent.EngineEvent, 2)
	events <- torrent.EngineEvent{Kind: torrent.EventMetadataReady, ID: idA}
	events <- torrent.EngineEvent{Kind: torrent.EventCompleted, ID: idA}
	close(events)
	var log []string
	pumpEvents(events,
		func(ev torrent.EngineEvent) { log = append(log, "handle "+ev.Kind.String()) },
		func(ev torrent.EngineEvent) { log = append(log, "send "+ev.Kind.String()) })
	want := []string{"handle metadata ready", "send metadata ready", "handle completed", "send completed"}
	if !reflect.DeepEqual(log, want) {
		t.Errorf("order = %q", log)
	}
}

type recorder struct {
	name string
	log  *[]string
	err  error
}

func (r recorder) Close() error { *r.log = append(*r.log, r.name+" close"); return r.err }
func (r recorder) Save() error  { *r.log = append(*r.log, r.name+" save"); return r.err }

func TestShutdownOrder(t *testing.T) {
	var log []string
	subs := &fakeSubs{log: &log}
	pumpDone := make(chan struct{})
	eng := recorder{name: "engine", log: &log}
	engCloser := closerFunc(func() error {
		err := eng.Close()
		// Closing the engine closes its event channel, which ends the pump.
		log = append(log, "pump done")
		close(pumpDone)
		return err
	})
	err := shutdown(subs, engCloser, pumpDone, recorder{name: "store", log: &log}, discard())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"subtitles close", "engine close", "pump done", "store save"}
	if !reflect.DeepEqual(log, want) {
		t.Errorf("order = %q, want %q", log, want)
	}

	log = nil
	done := make(chan struct{})
	close(done)
	err = shutdown(&fakeSubs{log: &log}, recorder{name: "engine", log: &log, err: errors.New("stuck")}, done,
		recorder{name: "store", log: &log, err: errors.New("disk full")}, discard())
	if err == nil || !strings.Contains(err.Error(), "stuck") || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("err = %v", err)
	}
	if !slices.Contains(log, "store save") {
		t.Error("state not saved after an engine error")
	}
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

func TestSubtitleSwitchForwards(t *testing.T) {
	subs := &fakeSubs{}
	sw := &subtitleSwitch{cur: subs}
	sw.Forget(idA)
	if subs.calls[0] != "forget "+string(idA) {
		t.Errorf("calls = %q", subs.calls)
	}
	next := &fakeSubs{}
	if old := sw.swap(next); old != subs {
		t.Error("swap returned the wrong service")
	}
	sw.Fetch(subtitles.Job{ID: idB})
	if len(next.calls) != 1 || len(subs.calls) != 1 {
		t.Error("calls not forwarded to the new service")
	}
}

func TestParseNameAdapter(t *testing.T) {
	got := parseName("Movie.2010.Extended.1080p.BluRay.x264-GRP.mkv")
	if got.Title != "Movie" || got.Year != 2010 || got.Resolution != "1080p" || got.Source != "bluray" || got.ReleaseGroup != "GRP" || got.Edition != "extended" {
		t.Errorf("parseName = %+v", got)
	}
}

func TestEngineStartFailureIsReported(t *testing.T) {
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Skip("cannot listen:", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	xdg := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", filepath.Join(xdg, "data"))
	dir := filepath.Join(xdg, "torremancer")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf("download_dir = %q\n[torrent]\nlisten_port = %d\n", filepath.Join(xdg, "dl"), port)
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), nil, &stdout, &stderr)
	if code != ExitError {
		t.Fatalf("exit code %d, stderr %q", code, stderr.String())
	}
	if msg := stderr.String(); !strings.Contains(msg, "cannot start the download engine") ||
		!strings.Contains(msg, fmt.Sprintf("port %d is taken", port)) {
		t.Errorf("stderr = %q", msg)
	}
}

func TestSecondInstanceIsRefused(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", filepath.Join(xdg, "data"))
	dataDir := filepath.Join(xdg, "data", "torremancer")
	held, err := lockDataDir(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.release() }()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), nil, &stdout, &stderr)
	if code != ExitError {
		t.Fatalf("exit code %d, stderr %q", code, stderr.String())
	}
	if msg := stderr.String(); !strings.HasSuffix(strings.TrimSpace(msg), "another torremancer is using the data directory "+dataDir+"; quit it first") {
		t.Errorf("stderr = %q", msg)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "state.json")); err == nil {
		t.Error("refused instance touched the state file")
	}
	// Commands other than the TUI take no lock.
	stdout.Reset()
	stderr.Reset()
	if code := Run(context.Background(), []string{"indexers", "list"}, &stdout, &stderr); code != ExitOK {
		t.Errorf("indexers list under a held lock: code %d, stderr %q", code, stderr.String())
	}
}

func TestSaveGeneralSitesSwitchesWithoutRestart(t *testing.T) {
	offline(t)
	configFile, _ := isolate(t)
	env, closeEnv, err := setup("", false, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer closeEnv()
	rt, err := startRuntime(t.Context(), env, nil)
	if err != nil {
		t.Fatal(err)
	}
	rt.startPump(func(torrent.EngineEvent) {})
	defer func() { _ = rt.close() }()

	enabled := func() map[string]bool {
		out := map[string]bool{}
		for _, info := range rt.core.Indexers() {
			out[info.ID] = info.Enabled
		}
		return out
	}
	if rt.generalSites() != 14 {
		t.Errorf("%d general sites, want 14", rt.generalSites())
	}
	before := rt.activeIndexerIDs()
	if slices.Contains(before, "yts") || !slices.Contains(before, "linuxtracker") || len(before) != 4 {
		t.Errorf("active before the answer = %v", before)
	}
	if e := enabled(); e["yts"] || !e["linuxtracker"] {
		t.Errorf("enabled before the answer = %v", e)
	}

	ids, err := rt.saveGeneralSites(config.GeneralSitesOn)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 18 || !slices.Contains(ids, "yts") || !slices.Equal(ids, rt.activeIndexerIDs()) {
		t.Errorf("active after yes = %v", ids)
	}
	if got := len(rt.searcher.Indexers()); got != 18 {
		t.Errorf("the searcher runs %d indexers, want 18", got)
	}
	if e := enabled(); !e["yts"] || !e["linuxtracker"] {
		t.Errorf("enabled after yes = %v", e)
	}
	if r := rt.report(); r.Runtime.Search.EnginesEnabled != 18 {
		t.Errorf("report counts %d enabled engines", r.Runtime.Search.EnginesEnabled)
	}
	if !env.Config.Search.GeneralSitesEnabled() || strings.Join(env.Config.Subtitles.Languages, ",") != "en" {
		t.Errorf("config in effect: general_sites %q, languages %v", env.Config.Search.GeneralSites, env.Config.Subtitles.Languages)
	}
	data, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatal(err)
	}
	// No config file existed, so the languages stay unanswered in the file.
	for _, want := range []string{"general_sites = 'on'", "languages = []"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("config file lacks %q:\n%s", want, data)
		}
	}

	if ids, err = rt.saveGeneralSites(config.GeneralSitesOff); err != nil || len(ids) != 4 {
		t.Errorf("active after no = %v, %v", ids, err)
	}
	if data, _ = os.ReadFile(configFile); !strings.Contains(string(data), "general_sites = 'off'") {
		t.Errorf("config file after no:\n%s", data)
	}
	if e := enabled(); e["yts"] {
		t.Errorf("enabled after no = %v", e)
	}
}

func TestSaveGeneralSitesKeepsSavedLanguages(t *testing.T) {
	offline(t)
	configFile, _ := isolate(t)
	env, closeEnv, err := setup("", false, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer closeEnv()
	rt, err := startRuntime(t.Context(), env, nil)
	if err != nil {
		t.Fatal(err)
	}
	rt.startPump(func(torrent.EngineEvent) {})
	defer func() { _ = rt.close() }()
	if err := rt.saveLanguages([]string{"pl", "en"}); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.saveGeneralSites(config.GeneralSitesOff); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"general_sites = 'off'", "languages = ['pl', 'en']"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("config file lacks %q:\n%s", want, data)
		}
	}
}
