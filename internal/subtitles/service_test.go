package subtitles

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/text/encoding/charmap"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/torrent"
)

func testConfig(langs ...string) config.Subtitles {
	return config.Subtitles{
		Languages:       langs,
		HearingImpaired: config.HearingImpairedAvoid,
		SkipIfEmbedded:  true,
	}
}

// fakeProvider serves candidates from a function and downloads from a map.
type fakeProvider struct {
	id     string
	search func(req Request) []Candidate
	files  map[string][]byte // Ref -> downloaded bytes
	names  map[string]string // Ref -> file name
	block  chan struct{}     // when set, Search waits for it or the context

	mu       sync.Mutex
	searches []Request
}

func (f *fakeProvider) ID() string { return f.id }

func (f *fakeProvider) Search(ctx context.Context, req Request) ([]Candidate, error) {
	f.mu.Lock()
	f.searches = append(f.searches, req)
	f.mu.Unlock()
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if f.search == nil {
		return nil, nil
	}
	return f.search(req), nil
}

func (f *fakeProvider) Download(_ context.Context, c Candidate) ([]byte, string, error) {
	data, ok := f.files[c.Ref]
	if !ok {
		return nil, "", errors.New("no such file")
	}
	return data, f.names[c.Ref], nil
}

func (f *fakeProvider) searched() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.searches)
}

type sinkEvent struct {
	id     torrent.ID
	lang   string
	status Status
}

type recordingSink struct {
	mu     sync.Mutex
	events []sinkEvent
}

func (s *recordingSink) SetSubtitleStatus(id torrent.ID, lang string, status Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, sinkEvent{id, lang, status})
}

func (s *recordingSink) last(id torrent.ID, lang string) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out Status
	for _, e := range s.events {
		if e.id == id && e.lang == lang {
			out = e.status
		}
	}
	return out
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// buildJob writes files under dir/name and returns a job for them, all
// selected.
func buildJob(t *testing.T, dir, name string, files map[string][]byte, rel torrent.ReleaseInfo) Job {
	t.Helper()
	root := filepath.Join(dir, name)
	job := Job{ID: torrent.ID("id-" + name), Root: root, Release: rel}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for i, p := range paths {
		writeFile(t, filepath.Join(root, filepath.FromSlash(p)), files[p])
		job.Files = append(job.Files, torrent.File{Index: i, Path: p, Length: int64(len(files[p])), Completed: int64(len(files[p])), Selected: true})
	}
	return job
}

const movieVideo = "Sintel.2010.1080p.BluRay.x264-GRP.mkv"

func movieJob(t *testing.T, dir string) Job {
	t.Helper()
	return buildJob(t, dir, "Sintel.2010.1080p.BluRay.x264-GRP", map[string][]byte{
		movieVideo:                 bytes.Repeat([]byte("video data "), 30000),
		"Sample/sintel.sample.mkv": bytes.Repeat([]byte("s"), 1000),
		"readme.nfo":               []byte("nfo"),
	}, torrent.ReleaseInfo{Kind: release.KindMovie, Title: "Sintel", Year: 2010, ReleaseGroup: "GRP", Source: "bluray", Resolution: "1080p"})
}

// TestSearchTakesTheTitleFromTheVideoName covers a download added by
// magnet link or torrent URL: it carries no title from a search, so the
// providers get the one the video's name gives, with its year.
func TestSearchTakesTheTitleFromTheVideoName(t *testing.T) {
	dir := t.TempDir()
	job := buildJob(t, dir, "Sintel_201809", map[string][]byte{
		"Sintel.mp4": bytes.Repeat([]byte("video data "), 30000),
	}, torrent.ReleaseInfo{})
	prov := &fakeProvider{id: "fake", search: func(Request) []Candidate { return nil }}
	parse := func(name string) ParsedName {
		p := ParseName(name)
		if strings.HasPrefix(name, "Sintel.") {
			p.Title = "Sintel"
		}
		return p
	}
	m := NewService(t.Context(), Options{Config: testConfig("en"), Providers: []Provider{prov}, ParseName: parse})
	m.Fetch(job)
	waitStatus(t, m, job.ID, "en", StatusNone)
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	searches := prov.searched()
	if len(searches) != 1 || searches[0].Title != "Sintel" || searches[0].FileHash == "" {
		t.Errorf("searches = %+v, want one by the title from the video name and the file hash", searches)
	}
}

// TestSearchKeepsTheTitleOfTheSearch checks that a title from the search
// the download was added from wins over the one in the video's name.
func TestSearchKeepsTheTitleOfTheSearch(t *testing.T) {
	dir := t.TempDir()
	job := buildJob(t, dir, "Sintel_201809", map[string][]byte{
		"Sintel.mp4": bytes.Repeat([]byte("video data "), 30000),
	}, torrent.ReleaseInfo{Kind: release.KindMovie, Title: "Sintel the Film", Year: 2010})
	prov := &fakeProvider{id: "fake", search: func(Request) []Candidate { return nil }}
	parse := func(name string) ParsedName { p := ParseName(name); p.Title = "Sintel"; return p }
	m := NewService(t.Context(), Options{Config: testConfig("en"), Providers: []Provider{prov}, ParseName: parse})
	m.Fetch(job)
	waitStatus(t, m, job.ID, "en", StatusNone)
	_ = m.Close()
	if s := prov.searched(); len(s) != 1 || s[0].Title != "Sintel the Film" || s[0].Year != 2010 {
		t.Errorf("searches = %+v", s)
	}
}

func waitStatus(t *testing.T, m *Manager, id torrent.ID, lang string, want Status) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if m.Statuses(id)[lang] == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("status of %s/%s = %q, want %q", id, lang, m.Statuses(id)[lang], want)
}

func readString(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestServiceMovie(t *testing.T) {
	dir := t.TempDir()
	job := movieJob(t, dir)
	polish := "1\n00:00:01,000 --> 00:00:02,000\nZażółć gęślą jaźń, świetny łoś.\n"
	cp1250, _ := charmap.Windows1250.NewEncoder().Bytes([]byte(polish))
	writeFile(t, filepath.Join(job.Root, "Subs", "2_Polish.srt"), cp1250)
	job.Files = append(job.Files, torrent.File{Index: 9, Path: "Subs/2_Polish.srt", Length: int64(len(cp1250)), Selected: true})

	f, err := os.Open(filepath.Join(job.Root, movieVideo))
	if err != nil {
		t.Fatal(err)
	}
	fi, _ := f.Stat()
	wantHash, _ := FileHash(f, fi.Size())
	f.Close()

	prov := &fakeProvider{
		id: "fake",
		search: func(req Request) []Candidate {
			out := []Candidate{{Ref: "byname", ReleaseName: "Sintel.2010.1080p.BluRay.x264-GRP", Downloads: 99999, Rating: 10}}
			if req.FileHash == wantHash && req.FileSize == fi.Size() {
				out = append(out, Candidate{Ref: "byhash", ReleaseName: "whatever", HashMatch: true})
			}
			return out
		},
		files: map[string][]byte{
			"byname": []byte("1\n00:00:01,000 --> 00:00:02,000\nname\n"),
			"byhash": gzipBytes(t, "x.srt", []byte("1\n00:00:01,000 --> 00:00:02,000\nhash\n")),
		},
		names: map[string]string{"byhash": "123.gz"},
	}
	sink := &recordingSink{}
	var changes atomic.Int32
	m := NewService(t.Context(), Options{
		Config:    testConfig("en", "pl"),
		Providers: []Provider{prov},
		Sink:      sink,
		OnChange:  func(torrent.ID) { changes.Add(1) },
	})
	m.Fetch(job)
	waitStatus(t, m, job.ID, "en", StatusExact)
	waitStatus(t, m, job.ID, "pl", StatusExact)
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}

	base := filepath.Join(job.Root, "Sintel.2010.1080p.BluRay.x264-GRP")
	if got := readString(t, base+".en.srt"); !strings.Contains(got, "hash") {
		t.Errorf("en subtitle = %q, want the hash match", got)
	}
	if got := readString(t, base+".pl.srt"); got != polish {
		t.Errorf("pl subtitle = %q, want the in-torrent file as UTF-8", got)
	}
	if got := readString(t, filepath.Join(job.Root, "Subs", "2_Polish.srt")); got != string(cp1250) {
		t.Error("the torrent's own subtitle was modified")
	}
	searches := prov.searched()
	if len(searches) != 1 || searches[0].Language != "en" || searches[0].FileName != movieVideo ||
		searches[0].Title != "Sintel" || searches[0].Year != 2010 || searches[0].ReleaseGroup != "GRP" {
		t.Errorf("searches = %+v (sample and in-torrent languages must not be searched)", searches)
	}
	if sink.last(job.ID, "en") != StatusExact || sink.last(job.ID, "pl") != StatusExact {
		t.Errorf("sink events = %+v", sink.events)
	}
	if changes.Load() == 0 {
		t.Error("OnChange never called")
	}
	if _, err := os.Stat(filepath.Join(job.Root, "Sample", "sintel.sample.en.srt")); err == nil {
		t.Error("subtitle saved for the sample")
	}
}

func TestServiceSeasonPack(t *testing.T) {
	dir := t.TempDir()
	englishMKV := matroskaFile(
		testTrack{number: 1, typ: 1, codec: "V_MPEG4/ISO/AVC"},
		testTrack{number: 2, typ: 0x11, codec: "S_TEXT/UTF8", lang: "eng"},
	)
	job := buildJob(t, dir, "Show.S01.1080p.WEB-DL-GRP", map[string][]byte{
		"Show.S01E01.1080p.WEB-DL-GRP.mkv":                bytes.Repeat([]byte("1"), 4096),
		"Show.S01E02.1080p.WEB-DL-GRP.mkv":                bytes.Repeat([]byte("2"), 4096),
		"Show.S01E03.1080p.WEB-DL-GRP.mkv":                englishMKV,
		"Show.S01E04.1080p.WEB-DL-GRP.mkv":                bytes.Repeat([]byte("4"), 4096),
		"Subs/Show.S01E01.1080p.WEB-DL-GRP/2_English.srt": []byte("1\n00:00:01,000 --> 00:00:02,000\ne01 from torrent\n"),
	}, torrent.ReleaseInfo{Kind: release.KindSeasonPack, Title: "Show", Season: 1, ReleaseGroup: "GRP"})

	prov := &fakeProvider{
		id: "fake",
		search: func(req Request) []Candidate {
			switch req.Episode {
			case 2:
				return []Candidate{
					{Ref: "e05", ReleaseName: "Show.S01E05.1080p.WEB-DL-GRP", Downloads: 1000},
					{Ref: "pack", ReleaseName: "Show.S01.Complete.1080p.WEB-DL-GRP"},
				}
			case 4:
				return []Candidate{{Ref: "wrong", ReleaseName: "Show.S01E07.1080p.WEB-DL-GRP"}}
			}
			return nil
		},
		files: map[string][]byte{
			"pack": zipBytes(t,
				zipEntry{"Show.S01E01.srt", []byte("1\n00:00:01,000 --> 00:00:02,000\nzip e01\n")},
				zipEntry{"Show.S01E02.srt", []byte("1\n00:00:01,000 --> 00:00:02,000\nzip e02\n")},
			),
			"e05":   []byte("wrong episode"),
			"wrong": []byte("wrong episode"),
		},
		names: map[string]string{"pack": "pack.zip"},
	}
	m := NewService(t.Context(), Options{Config: testConfig("en"), Providers: []Provider{prov}})
	m.Fetch(job)
	// E01 exact (torrent), E02 approximate (provider), E03 embedded, E04
	// none: the download shows the weakest.
	waitStatus(t, m, job.ID, "en", StatusNone)
	_ = m.Close()

	sub := func(ep string) string { return filepath.Join(job.Root, "Show.S01E0"+ep+".1080p.WEB-DL-GRP.en.srt") }
	if got := readString(t, sub("1")); !strings.Contains(got, "e01 from torrent") {
		t.Errorf("E01 = %q", got)
	}
	if got := readString(t, sub("2")); !strings.Contains(got, "zip e02") {
		t.Errorf("E02 = %q", got)
	}
	for _, ep := range []string{"3", "4"} {
		if _, err := os.Stat(sub(ep)); err == nil {
			t.Errorf("E0%s: subtitle saved", ep)
		}
	}
	var episodes []int
	for _, r := range prov.searched() {
		episodes = append(episodes, r.Episode)
		if r.Season != 1 || r.Kind != release.KindEpisode {
			t.Errorf("request %+v: want season 1 episode kind", r)
		}
	}
	slices.Sort(episodes)
	if !slices.Equal(episodes, []int{2, 4}) {
		t.Errorf("searched episodes %v, want [2 4]", episodes)
	}

	m.mu.Lock()
	videos := m.downloads[job.ID].videos
	m.mu.Unlock()
	want := map[string]Status{
		"Show.S01E01.1080p.WEB-DL-GRP.mkv": StatusExact,
		"Show.S01E02.1080p.WEB-DL-GRP.mkv": StatusApproximate,
		"Show.S01E03.1080p.WEB-DL-GRP.mkv": StatusEmbedded,
		"Show.S01E04.1080p.WEB-DL-GRP.mkv": StatusNone,
	}
	for v, st := range want {
		if videos[v]["en"] != st {
			t.Errorf("%s: %q, want %q", v, videos[v]["en"], st)
		}
	}
}

func TestServiceExistingFileIsApproximateAndKept(t *testing.T) {
	dir := t.TempDir()
	job := movieJob(t, dir)
	existing := filepath.Join(job.Root, "Sintel.2010.1080p.BluRay.x264-GRP.en.srt")
	writeFile(t, existing, []byte("my own subtitle"))
	prov := &fakeProvider{
		id:     "fake",
		search: func(Request) []Candidate { return []Candidate{{Ref: "r", ReleaseName: "Sintel.2010"}} },
		files:  map[string][]byte{"r": []byte("1\n00:00:01,000 --> 00:00:02,000\nnew\n")},
	}
	var logs logBuffer
	var changes atomic.Int32
	m := NewService(t.Context(), Options{
		Config: testConfig("en"), Providers: []Provider{prov}, Logger: testLogger(&logs),
		OnChange: func(torrent.ID) { changes.Add(1) },
	})
	defer m.Close()
	m.Fetch(job)
	// A subtitle already next to the video, of unknown origin (for example
	// one matched by name before the download was removed and added
	// again), counts as approximate.
	waitStatus(t, m, job.ID, "en", StatusApproximate)
	if got := readString(t, existing); got != "my own subtitle" {
		t.Fatalf("existing file changed to %q", got)
	}
	if len(prov.searched()) != 0 {
		t.Error("providers searched although a subtitle exists")
	}
	if !strings.Contains(logs.String(), `decided_by="existing file"`) {
		t.Errorf("decision not logged:\n%s", logs.String())
	}

	// The picker replaces it on request, and the change is announced even
	// though the status stays approximate.
	cands, err := m.Candidates(t.Context(), job.ID, "en")
	if err != nil || len(cands) != 1 {
		t.Fatalf("Candidates = %+v, %v", cands, err)
	}
	before := waitChanges(t, &changes, 0)
	if err := m.Replace(t.Context(), job.ID, cands[0]); err != nil {
		t.Fatal(err)
	}
	if got := readString(t, existing); !strings.Contains(got, "new") {
		t.Fatalf("after Replace: %q", got)
	}
	waitChanges(t, &changes, before+1)
	if st := m.Statuses(job.ID)["en"]; st != StatusApproximate {
		t.Errorf("status after Replace = %q", st)
	}
}

// waitChanges waits until the counter settles at atLeast or more and returns
// its value.
func waitChanges(t *testing.T, n *atomic.Int32, atLeast int32) int32 {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	last, stable := int32(-1), 0
	for time.Now().Before(deadline) {
		v := n.Load()
		if v >= atLeast && v == last {
			stable++
			if stable > 5 {
				return v
			}
		} else {
			stable = 0
		}
		last = v
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("OnChange count = %d, want at least %d", n.Load(), atLeast)
	return 0
}

func TestServiceInTorrentAndEmbeddedBeforeExistingFile(t *testing.T) {
	dir := t.TempDir()
	mkv := matroskaFile(
		testTrack{number: 1, typ: 1, codec: "V_MPEG4/ISO/AVC"},
		testTrack{number: 2, typ: 0x11, codec: "S_TEXT/UTF8", lang: "ger"},
	)
	job := buildJob(t, dir, "Movie.2010", map[string][]byte{
		"Movie.2010.mkv":    mkv,
		"Movie.2010.en.srt": []byte("1\n00:00:01,000 --> 00:00:02,000\nshipped\n"),
		"Subs/Polish.srt":   []byte("1\n00:00:01,000 --> 00:00:02,000\npl shipped\n"),
	}, torrent.ReleaseInfo{Kind: release.KindMovie, Title: "Movie", Year: 2010})
	// Earlier runs left files for pl and de.
	writeFile(t, filepath.Join(job.Root, "Movie.2010.pl.srt"), []byte("old pl"))
	writeFile(t, filepath.Join(job.Root, "Movie.2010.de.srt"), []byte("old de"))
	var logs logBuffer
	m := NewService(t.Context(), Options{Config: testConfig("en", "pl", "de", "fr"), Logger: testLogger(&logs)})
	m.Fetch(job)
	waitStatus(t, m, job.ID, "fr", StatusNone)
	_ = m.Close()
	want := map[string]Status{"en": StatusExact, "pl": StatusExact, "de": StatusEmbedded, "fr": StatusNone}
	for lang, st := range want {
		if got := m.Statuses(job.ID)[lang]; got != st {
			t.Errorf("%s = %q, want %q", lang, got, st)
		}
	}
	if got := readString(t, filepath.Join(job.Root, "Movie.2010.pl.srt")); got != "old pl" {
		t.Errorf("existing pl file overwritten: %q", got)
	}
	out := logs.String()
	for _, s := range []string{`decided_by="in-torrent file"`, `decided_by="embedded track"`, "decided_by=none candidates=0 ineligible=0"} {
		if !strings.Contains(out, s) {
			t.Errorf("log lacks %s:\n%s", s, out)
		}
	}
	if n := strings.Count(out, "subtitles: decided"); n != 4 {
		t.Errorf("%d decision records, want one per video and language", n)
	}
}

func TestServiceSavesCleanUTF8(t *testing.T) {
	dir := t.TempDir()
	job := movieJob(t, dir)
	body := "1\n00:00:06,000 --> 00:00:12,000\nSubtitles by someone at www.example.org\n\n" +
		"2\n00:01:00,000 --> 00:01:02,000\nDialogue.\n\n3\n00:01:03,000 --> 00:01:05,000\nMore.\n"
	prov := &fakeProvider{
		id: "fake",
		search: func(Request) []Candidate {
			return []Candidate{{Ref: "r", ReleaseName: "Sintel.2010.1080p.BluRay.x264-GRP", Downloads: 10, Rating: 10}}
		},
		files: map[string][]byte{"r": append(append([]byte{}, bomUTF8...), body...)},
	}
	var logs logBuffer
	m := NewService(t.Context(), Options{Config: testConfig("en"), Providers: []Provider{prov}, Logger: testLogger(&logs)})
	m.Fetch(job)
	waitStatus(t, m, job.ID, "en", StatusApproximate)
	_ = m.Close()
	got := readString(t, filepath.Join(job.Root, "Sintel.2010.1080p.BluRay.x264-GRP.en.srt"))
	want := "1\n00:01:00,000 --> 00:01:02,000\nDialogue.\n\n2\n00:01:03,000 --> 00:01:05,000\nMore.\n"
	if got != want {
		t.Errorf("saved %q\nwant  %q", got, want)
	}
	if !strings.Contains(logs.String(), `decided_by=provider provider=fake release=Sintel.2010.1080p.BluRay.x264-GRP hash_match=false`) {
		t.Errorf("provider decision not logged:\n%s", logs.String())
	}
}

func TestServiceCandidates(t *testing.T) {
	dir := t.TempDir()
	job := buildJob(t, dir, "Show.S01", map[string][]byte{
		"Show.S01E01.720p-GRP.mkv": []byte("one"),
		"Show.S01E02.720p-GRP.mkv": []byte("two"),
	}, torrent.ReleaseInfo{Kind: release.KindSeasonPack, Title: "Show", Season: 1})
	a := &fakeProvider{id: "a", search: func(req Request) []Candidate {
		return []Candidate{{Ref: "a" + string(rune('0'+req.Episode)), ReleaseName: "Show.S01E0" + string(rune('0'+req.Episode)) + ".720p-GRP"}}
	}}
	b := &fakeProvider{id: "b", search: func(req Request) []Candidate {
		return []Candidate{{Ref: "b" + string(rune('0'+req.Episode)), ReleaseName: "Show.S01E0" + string(rune('0'+req.Episode)) + ".HDTV-XYZ", HearingImpaired: true}}
	}}
	m := NewService(t.Context(), Options{Config: testConfig("en"), Providers: []Provider{a, b}})
	defer m.Close()

	if _, err := m.Candidates(t.Context(), job.ID, "en"); !errors.Is(err, ErrUnknownDownload) {
		t.Fatalf("unknown download: err = %v", err)
	}
	m.Restore(job, map[string]Status{"en": StatusNone, "xx": StatusExact})
	if got := m.Statuses(job.ID); len(got) != 1 || got["en"] != StatusNone {
		t.Fatalf("restored statuses = %v", got)
	}
	cands, err := m.Candidates(t.Context(), job.ID, "en")
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 4 {
		t.Fatalf("got %d candidates", len(cands))
	}
	for i := 1; i < len(cands); i++ {
		if cands[i].Score > cands[i-1].Score {
			t.Errorf("not sorted: %+v", cands)
		}
	}
	for _, c := range cands {
		if c.Language != "en" || c.VideoPath == "" || c.ProviderID == "" {
			t.Errorf("candidate missing fields: %+v", c)
		}
		if strings.HasPrefix(c.Ref, "a1") && c.VideoPath != "Show.S01E01.720p-GRP.mkv" {
			t.Errorf("a1 attributed to %s", c.VideoPath)
		}
	}
	if cands[0].ProviderID != "a" || cands[1].ProviderID != "a" {
		t.Errorf("group matches should rank first: %+v", cands)
	}
	n := len(a.searched())
	if _, err := m.Candidates(t.Context(), job.ID, "en"); err != nil {
		t.Fatal(err)
	}
	if len(a.searched()) != n {
		t.Error("Candidates not cached")
	}

	if err := m.Replace(t.Context(), job.ID, Candidate{ProviderID: "a", Ref: "x", VideoPath: "missing.mkv", Language: "en"}); err == nil {
		t.Error("Replace accepted a video outside the download")
	}
	m.Forget(job.ID)
	if m.Statuses(job.ID) != nil {
		t.Error("Forget kept the download")
	}
}

func TestServiceStopsAtHashMatch(t *testing.T) {
	dir := t.TempDir()
	job := movieJob(t, dir)
	first := &fakeProvider{
		id:     "first",
		search: func(Request) []Candidate { return []Candidate{{Ref: "h", ReleaseName: "x", HashMatch: true}} },
		files:  map[string][]byte{"h": []byte("1\n00:00:01,000 --> 00:00:02,000\nhash\n")},
	}
	second := &fakeProvider{id: "second"}
	m := NewService(t.Context(), Options{Config: testConfig("en"), Providers: []Provider{first, second}})
	m.Fetch(job)
	waitStatus(t, m, job.ID, "en", StatusExact)
	_ = m.Close()
	if len(second.searched()) != 0 {
		t.Error("second provider searched after a hash match")
	}
}

func TestServiceHostileArchiveStaysInside(t *testing.T) {
	dir := t.TempDir()
	job := movieJob(t, dir)
	prov := &fakeProvider{
		id:     "fake",
		search: func(Request) []Candidate { return []Candidate{{Ref: "z", ReleaseName: "Sintel.2010"}} },
		files: map[string][]byte{"z": zipBytes(t,
			zipEntry{"../../../evil.srt", []byte("1\n00:00:01,000 --> 00:00:02,000\nevil\n")},
		)},
		names: map[string]string{"z": "../../evil.zip"},
	}
	m := NewService(t.Context(), Options{Config: testConfig("en"), Providers: []Provider{prov}})
	m.Fetch(job)
	waitStatus(t, m, job.ID, "en", StatusApproximate)
	_ = m.Close()
	if got := readString(t, filepath.Join(job.Root, "Sintel.2010.1080p.BluRay.x264-GRP.en.srt")); !strings.Contains(got, "evil") {
		t.Errorf("subtitle = %q", got)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("files outside the download: %v", entries)
	}
}

func TestServiceSingleFileTorrent(t *testing.T) {
	dir := t.TempDir()
	video := filepath.Join(dir, "Sintel.2010.720p.mkv")
	writeFile(t, video, []byte("video"))
	job := Job{
		ID: "single", Root: video,
		Files:   []torrent.File{{Path: "Sintel.2010.720p.mkv", Length: 5, Selected: true}},
		Release: torrent.ReleaseInfo{Kind: release.KindMovie, Title: "Sintel", Year: 2010},
	}
	prov := &fakeProvider{
		id:     "fake",
		search: func(Request) []Candidate { return []Candidate{{Ref: "r", ReleaseName: "Sintel.2010.720p"}} },
		files:  map[string][]byte{"r": []byte("1\n00:00:01,000 --> 00:00:02,000\nx\n")},
	}
	m := NewService(t.Context(), Options{Config: testConfig("de"), Providers: []Provider{prov}})
	m.Fetch(job)
	waitStatus(t, m, job.ID, "de", StatusApproximate)
	_ = m.Close()
	if _, err := os.Stat(filepath.Join(dir, "Sintel.2010.720p.de.srt")); err != nil {
		t.Fatal(err)
	}
}

func TestServiceResolvesIMDb(t *testing.T) {
	dir := t.TempDir()
	job := movieJob(t, dir)
	var calls atomic.Int32
	resolver := resolverFunc(func(_ context.Context, title string, year int, kind release.Kind) (string, error) {
		calls.Add(1)
		if title != "Sintel" || year != 2010 || kind != release.KindMovie {
			return "", nil
		}
		return "tt1727587", nil
	})
	prov := &fakeProvider{id: "fake"}
	m := NewService(t.Context(), Options{Config: testConfig("en", "fr"), Providers: []Provider{prov}, Resolver: resolver})
	m.Fetch(job)
	waitStatus(t, m, job.ID, "fr", StatusNone)
	_ = m.Close()
	for _, r := range prov.searched() {
		if r.IMDbID != "tt1727587" {
			t.Errorf("request without IMDb id: %+v", r)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("resolver called %d times, want 1", calls.Load())
	}
}

type resolverFunc func(ctx context.Context, title string, year int, kind release.Kind) (string, error)

func (f resolverFunc) Resolve(ctx context.Context, title string, year int, kind release.Kind) (string, error) {
	return f(ctx, title, year, kind)
}

func TestServiceCloseCancelsWork(t *testing.T) {
	dir := t.TempDir()
	job := movieJob(t, dir)
	prov := &fakeProvider{id: "slow", block: make(chan struct{})}
	m := NewService(t.Context(), Options{Config: testConfig("en"), Providers: []Provider{prov}, Workers: 1})
	m.Fetch(job)
	other := job
	other.ID = "other"
	m.Fetch(other) // queued behind the first
	deadline := time.Now().Add(5 * time.Second)
	for len(prov.searched()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	done := make(chan struct{})
	go func() {
		_ = m.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return")
	}
	m.Fetch(job) // ignored after Close
	// Work cut short by Close records no outcome.
	for _, id := range []torrent.ID{job.ID, other.ID} {
		if st := m.Statuses(id)["en"]; st != StatusPending {
			t.Errorf("%s: status after Close = %q, want pending", id, st)
		}
	}
}

func TestServiceIgnoresNonVideoDownloads(t *testing.T) {
	dir := t.TempDir()
	job := buildJob(t, dir, "Album", map[string][]byte{"01.flac": []byte("x")}, torrent.ReleaseInfo{})
	m := NewService(t.Context(), Options{Config: testConfig("en")})
	m.Fetch(job)
	deadline := time.Now().Add(5 * time.Second)
	for m.Statuses(job.ID) != nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	_ = m.Close()
	if m.Statuses(job.ID) != nil {
		t.Errorf("statuses for a download without video: %v", m.Statuses(job.ID))
	}
}

func TestAggregate(t *testing.T) {
	tests := []struct {
		in   []Status
		want Status
	}{
		{nil, StatusPending},
		{[]Status{StatusExact, StatusEmbedded}, StatusExact},
		{[]Status{StatusEmbedded, StatusEmbedded}, StatusEmbedded},
		{[]Status{StatusExact, StatusApproximate}, StatusApproximate},
		{[]Status{StatusExact, StatusNone, StatusApproximate}, StatusNone},
		{[]Status{StatusExact, StatusPending}, StatusPending},
	}
	for _, tt := range tests {
		videos := make(map[string]map[string]Status)
		for i, st := range tt.in {
			videos[string(rune('a'+i))] = map[string]Status{"en": st}
		}
		if got := aggregate(videos, "en"); got != tt.want {
			t.Errorf("aggregate(%v) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestServiceUsesDiskPath covers file names that the display sanitiser
// changes: every file access and target name uses the on-disk path.
func TestServiceUsesDiskPath(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "Pack")
	diskVideo := " Sintel\t2010.mkv"
	diskSub := "Subs/\tPolish.srt"
	writeFile(t, filepath.Join(root, diskVideo), bytes.Repeat([]byte("v"), 4096))
	writeFile(t, filepath.Join(root, filepath.FromSlash(diskSub)), []byte("1\n00:00:01,000 --> 00:00:02,000\npl\n"))
	job := Job{
		ID: "disk", Root: root,
		Files: []torrent.File{
			{Index: 0, Path: "Sintel 2010.mkv", DiskPath: diskVideo, Length: 4096, Selected: true},
			{Index: 1, Path: "Subs/Polish.srt", DiskPath: diskSub, Length: 30, Selected: true},
		},
		Release: torrent.ReleaseInfo{Kind: release.KindMovie, Title: "Sintel", Year: 2010},
	}
	prov := &fakeProvider{
		id: "fake",
		search: func(req Request) []Candidate {
			if req.FileHash == "" || req.FileSize != 4096 {
				return nil
			}
			return []Candidate{{Ref: "r", ReleaseName: "Sintel.2010", HashMatch: true}}
		},
		files: map[string][]byte{"r": []byte("1\n00:00:01,000 --> 00:00:02,000\nen\n")},
	}
	m := NewService(t.Context(), Options{Config: testConfig("en", "pl"), Providers: []Provider{prov}})
	m.Fetch(job)
	waitStatus(t, m, job.ID, "en", StatusExact)
	waitStatus(t, m, job.ID, "pl", StatusExact)
	_ = m.Close()
	for _, name := range []string{" Sintel\t2010.en.srt", " Sintel\t2010.pl.srt"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Errorf("%q not saved: %v", name, err)
		}
	}
	m.mu.Lock()
	_, ok := m.downloads[job.ID].videos["Sintel 2010.mkv"]
	m.mu.Unlock()
	if !ok {
		t.Error("video not identified by its display path")
	}
}

func TestFetchSomeLanguagesKeepsTheOthers(t *testing.T) {
	dir := t.TempDir()
	job := movieJob(t, dir)
	prov := &fakeProvider{
		id: "fake",
		search: func(req Request) []Candidate {
			if req.Language != "pl" {
				return nil
			}
			return []Candidate{{Ref: "pl", ReleaseName: "Sintel.2010.1080p.BluRay.x264-GRP"}}
		},
		files: map[string][]byte{"pl": []byte("1\n00:00:01,000 --> 00:00:02,000\npl\n")},
	}
	m := NewService(t.Context(), Options{Config: testConfig("en", "pl"), Providers: []Provider{prov}})
	defer func() { _ = m.Close() }()
	m.Fetch(job)
	waitStatus(t, m, job.ID, "en", StatusNone)
	waitStatus(t, m, job.ID, "pl", StatusApproximate)
	before := len(prov.searched())

	again := job
	again.Languages = []string{"pl"}
	m.Fetch(again)
	waitStatus(t, m, job.ID, "pl", StatusApproximate)
	deadline := time.Now().Add(5 * time.Second)
	for len(prov.searched()) == before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	waitStatus(t, m, job.ID, "pl", StatusApproximate)
	if got := m.Statuses(job.ID)["en"]; got != StatusNone {
		t.Errorf("en = %q after fetching pl only, want it kept", got)
	}
	for _, r := range prov.searched()[before:] {
		if r.Language != "pl" {
			t.Errorf("searched %q in a pl-only fetch", r.Language)
		}
	}
}

func TestFetchWithoutLanguagesDoesNothing(t *testing.T) {
	job := movieJob(t, t.TempDir())
	prov := &fakeProvider{id: "fake"}
	m := NewService(t.Context(), Options{Config: testConfig(), Providers: []Provider{prov}})
	m.Fetch(job)
	_ = m.Close()
	if st := m.Statuses(job.ID); st != nil {
		t.Errorf("statuses = %v", st)
	}
	if n := len(prov.searched()); n != 0 {
		t.Errorf("%d searches with no language configured", n)
	}
}

func TestAudioOnlyDownloadGetsNoSubtitleWork(t *testing.T) {
	job := buildJob(t, t.TempDir(), "Nine Inch Nails - The Slip (2008) FLAC", map[string][]byte{
		"CD1/01 - Discipline.flac": bytes.Repeat([]byte("a"), 5000),
		"CD1/02 - Echoplex.flac":   bytes.Repeat([]byte("a"), 5000),
		"cover.jpg":                []byte("jpg"),
		"album.cue":                []byte("cue"),
	}, torrent.ReleaseInfo{Kind: release.KindAlbum, Title: "Nine Inch Nails - The Slip", Year: 2008})
	prov := &fakeProvider{id: "fake"}
	sink := &recordingSink{}
	var changes atomic.Int32
	m := NewService(t.Context(), Options{
		Config: testConfig("en"), Providers: []Provider{prov}, Sink: sink,
		OnChange: func(torrent.ID) { changes.Add(1) },
	})
	m.Restore(job, map[string]Status{"en": StatusPending})
	if st := m.Statuses(job.ID); st != nil {
		t.Errorf("restored statuses = %v", st)
	}
	m.Fetch(job)
	if st := m.Statuses(job.ID); st != nil {
		t.Errorf("statuses right after Fetch = %v", st)
	}
	m.Fetch(Job{ID: job.ID, Root: job.Root, Files: job.Files, Languages: []string{"en"}})
	_ = m.Close()
	if st := m.Statuses(job.ID); st != nil {
		t.Errorf("statuses = %v", st)
	}
	if n := len(prov.searched()); n != 0 {
		t.Errorf("%d subtitle searches for an album", n)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.events) != 0 || changes.Load() != 0 {
		t.Errorf("status events %v and %d changes for an album", sink.events, changes.Load())
	}
}

func TestHasVideo(t *testing.T) {
	for _, tt := range []struct {
		files []torrent.File
		want  bool
	}{
		{nil, false},
		{[]torrent.File{{Path: "a/01.flac", Selected: true}, {Path: "a/cover.jpg", Selected: true}}, false},
		{[]torrent.File{{Path: "a/01.flac", Selected: true}, {Path: "a/video.mkv", Selected: false}}, false},
		{[]torrent.File{{Path: "a/01.flac", Selected: true}, {Path: "a/Video.MKV", Selected: true}}, true},
		{[]torrent.File{{Path: "shown name", DiskPath: "movie.mp4", Selected: true}}, true},
	} {
		if got := HasVideo(tt.files); got != tt.want {
			t.Errorf("HasVideo(%+v) = %v, want %v", tt.files, got, tt.want)
		}
	}
}
