package torrent

import (
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/release"
)

func TestDefaultSelection(t *testing.T) {
	movieFiles := []selFile{
		{"Movie.mkv", 1000},
		{"Movie.en.srt", 5},
		{"Sample/movie.sample.mkv", 100},
		{"setup.exe", 50},
		{"Movie.nfo", 1},
		{"Subs/English.SSA", 5},
		{"Movie.Sample.Extended.mkv", 900}, // too large to be a sample
	}
	pack := []selFile{
		{"Show.S01E01.mkv", 500},
		{"Show.S01E01.en.srt", 5},
		{"Show.S01E02.mkv", 500},
		{"Show.S01E02.en.srt", 5},
		{"Show.S01E02.forced.pl.srt", 5},
		{"Subs/Show.S01E02/3_Polish.srt", 5},
		{"Show.S01E03.mkv", 500},
		{"Subs/Show.S01E03/2_English.srt", 5},
		{"Show.S01.sample.mkv", 20},
	}
	tests := []struct {
		name         string
		files        []selFile
		kind         release.Kind
		season, epis int
		want         []int
	}{
		{"movie", movieFiles, release.KindMovie, 0, 0, []int{0, 1, 5, 6}},
		{"other kind selects all", movieFiles, release.KindOther, 0, 0, []int{0, 1, 2, 3, 4, 5, 6}},
		{"no video selects all", []selFile{{"a.flac", 10}, {"b.cue", 1}}, release.KindMovie, 0, 0, []int{0, 1}},
		{"pack without wanted episode", pack, release.KindSeasonPack, 0, 0, []int{0, 1, 2, 3, 4, 5, 6, 7}},
		{"pack episode 2", pack, release.KindSeasonPack, 1, 2, []int{2, 3, 4, 5}},
		{"pack missing episode", pack, release.KindSeasonPack, 1, 9, []int{0, 1, 2, 3, 4, 5, 6, 7}},
		{"pack wrong season", pack, release.KindSeasonPack, 2, 2, []int{0, 1, 2, 3, 4, 5, 6, 7}},
		{"single episode torrent", pack[:2], release.KindEpisode, 1, 1, []int{0, 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := defaultSelection(tt.files, tt.kind, tt.season, tt.epis)
			if !slices.Equal(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParseEpisode(t *testing.T) {
	tests := []struct {
		in     string
		season int
		eps    []int
		ok     bool
	}{
		{"Show.S02E05.1080p.mkv", 2, []int{5}, true},
		{"show s2e5 720p.mp4", 2, []int{5}, true},
		{"Show.S02.E05.mkv", 2, []int{5}, true},
		{"Show S02 E05.mkv", 2, []int{5}, true},
		{"Show.S01E01E02.mkv", 1, []int{1, 2}, true},
		{"Show.S01E01-E03.mkv", 1, []int{1, 2, 3}, true},
		{"Show.S01E01-03.mkv", 1, []int{1, 2, 3}, true},
		{"Show.1x05.HDTV.avi", 1, []int{5}, true},
		{"Subs/Show.S03E10/2_English.srt", 3, []int{10}, true},
		{"Movie.1920x1080.mkv", 0, nil, false},
		{"Movie.DD5.1x264.mkv", 0, nil, false},
		{"Movie.2010.mkv", 0, nil, false},
		{"Dress.mkv", 0, nil, false},
	}
	for _, tt := range tests {
		m, ok := parseEpisode(tt.in)
		if ok != tt.ok || m.Season != tt.season || !slices.Equal(m.Episodes, tt.eps) {
			t.Errorf("%s: got %+v %v, want %d %v %v", tt.in, m, ok, tt.season, tt.eps, tt.ok)
		}
	}
}

func TestRateSmoothing(t *testing.T) {
	var m rateMeter
	t0 := time.Unix(0, 0)
	if r := m.sample(0, t0); r != 0 {
		t.Fatalf("first sample rate %v", r)
	}
	// A steady 1000 B/s converges to 1000.
	var total int64
	for i := 1; i <= 30; i++ {
		total += 1000
		m.sample(total, t0.Add(time.Duration(i)*time.Second))
	}
	if math.Abs(m.rate-1000) > 1 {
		t.Fatalf("steady rate %v", m.rate)
	}
	// One second at zero drops it by the smoothing factor only.
	r := m.sample(total, t0.Add(31*time.Second))
	if want := 1000 * (1 - rateSmoothing); math.Abs(r-want) > 1 {
		t.Fatalf("after one idle second %v, want %v", r, want)
	}
	// A two-second gap weighs like two one-second samples.
	var a, b rateMeter
	a.sample(0, t0)
	b.sample(0, t0)
	a.sample(2000, t0.Add(time.Second))
	a.sample(4000, t0.Add(2*time.Second))
	b.sample(4000, t0.Add(2*time.Second))
	if math.Abs(a.rate-b.rate) > 1e-9 {
		t.Fatalf("gap weighting: %v vs %v", a.rate, b.rate)
	}
	// A counter reset (new library session) starts over without a spike.
	m.reset()
	before := m.rate
	if r := m.sample(10, t0.Add(32*time.Second)); r != before {
		t.Fatalf("rate after reset %v, want %v", r, before)
	}
	// Long idle decays to zero.
	for i := 33; i < 200; i++ {
		m.sample(10, t0.Add(time.Duration(i)*time.Second))
	}
	if m.rate != 0 {
		t.Fatalf("idle rate %v", m.rate)
	}
}

func TestETA(t *testing.T) {
	tests := []struct {
		remaining int64
		rate      float64
		want      time.Duration
	}{
		{0, 0, 0},
		{1000, 0, -1},
		{1000, 0.5, -1},
		{1000, 100, 10 * time.Second},
		{90_000, 1000, 90 * time.Second},
		{math.MaxInt64, 1, -1},
	}
	for _, tt := range tests {
		if got := eta(tt.remaining, tt.rate); got != tt.want {
			t.Errorf("eta(%d, %v) = %v, want %v", tt.remaining, tt.rate, got, tt.want)
		}
	}
}

func TestCheckInfoPaths(t *testing.T) {
	file := func(p ...string) metainfo.FileInfo { return metainfo.FileInfo{Path: p, Length: 1} }
	tests := []struct {
		name string
		info metainfo.Info
		ok   bool
	}{
		{"single file", metainfo.Info{Name: "a.mkv", Length: 1}, true},
		{"multi", metainfo.Info{Name: "dir", Files: []metainfo.FileInfo{file("sub", "a.mkv")}}, true},
		{"dotdot name", metainfo.Info{Name: "..", Length: 1}, false},
		{"empty name", metainfo.Info{Name: "", Length: 1}, false},
		{"slash in name", metainfo.Info{Name: "a/b", Length: 1}, false},
		{"absolute name", metainfo.Info{Name: "/etc", Length: 1}, false},
		{"dotdot path", metainfo.Info{Name: "d", Files: []metainfo.FileInfo{file("..", "x")}}, false},
		{"inner dotdot", metainfo.Info{Name: "d", Files: []metainfo.FileInfo{file("a", "..", "..", "x")}}, false},
		{"absolute path", metainfo.Info{Name: "d", Files: []metainfo.FileInfo{file("/etc/passwd")}}, false},
		{"empty path", metainfo.Info{Name: "d", Files: []metainfo.FileInfo{file()}}, false},
		{"empty component", metainfo.Info{Name: "d", Files: []metainfo.FileInfo{file("a", "", "b")}}, false},
		{"backslash", metainfo.Info{Name: "d", Files: []metainfo.FileInfo{file(`..\x`)}}, false},
		{"utf8 path wins", metainfo.Info{Name: "d", Files: []metainfo.FileInfo{{Path: []string{"ok"}, PathUtf8: []string{".."}, Length: 1}}}, false},
	}
	for _, tt := range tests {
		err := checkInfoPaths(&tt.info)
		if (err == nil) != tt.ok {
			t.Errorf("%s: err = %v", tt.name, err)
		}
	}
}

func TestDeleteTorrentDataStaysInside(t *testing.T) {
	base := t.TempDir()
	dl := filepath.Join(base, "downloads")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{dl, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(outside, "a.mkv"))
	write(filepath.Join(outside, "b.mkv"))
	write(filepath.Join(dl, "Other", "keep.mkv"))

	// The torrent directory is a symlink to a directory outside.
	if err := os.Symlink(outside, filepath.Join(dl, "Linked")); err != nil {
		t.Fatal(err)
	}
	linked := metainfo.Info{Name: "Linked", Files: []metainfo.FileInfo{{Path: []string{"a.mkv"}, Length: 1}}}
	if err := deleteTorrentData(dl, &linked); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(outside, "a.mkv")) || !exists(filepath.Join(dl, "Linked")) {
		t.Fatal("followed a directory symlink out of the download directory")
	}

	// A file inside is a symlink to a file outside: only the link goes.
	write(filepath.Join(dl, "Real", "sub", "c.mkv"))
	write(filepath.Join(dl, "Real", "sub", "c.mkv.part"))
	if err := os.Symlink(filepath.Join(outside, "b.mkv"), filepath.Join(dl, "Real", "b.mkv")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(dl, "Real", "user-notes.txt"))
	realDir := metainfo.Info{Name: "Real", Files: []metainfo.FileInfo{
		{Path: []string{"b.mkv"}, Length: 1},
		{Path: []string{"sub", "c.mkv"}, Length: 1},
	}}
	if err := deleteTorrentData(dl, &realDir); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(outside, "b.mkv")) {
		t.Fatal("deleted a symlink target outside")
	}
	if _, err := os.Lstat(filepath.Join(dl, "Real", "b.mkv")); err == nil {
		t.Fatal("symlink inside not removed")
	}
	if exists(filepath.Join(dl, "Real", "sub")) {
		t.Fatal("empty directory left")
	}
	if !exists(filepath.Join(dl, "Real", "user-notes.txt")) {
		t.Fatal("removed a file that is not the torrent's")
	}

	// Escaping paths are refused outright.
	escape := metainfo.Info{Name: "x", Files: []metainfo.FileInfo{{Path: []string{"..", "..", "outside", "a.mkv"}, Length: 1}}}
	if err := deleteTorrentData(dl, &escape); err == nil {
		t.Fatal("escaping torrent accepted")
	}
	if !exists(filepath.Join(outside, "a.mkv")) || !exists(filepath.Join(dl, "Other", "keep.mkv")) || !exists(dl) {
		t.Fatal("deleted outside the torrent")
	}
}

func TestSpecTrackers(t *testing.T) {
	dir := t.TempDir()
	m := &Manager{paths: config.Paths{TorrentsDir: dir}}
	ih := "0123456789abcdef0123456789abcdef01234567"
	var h metainfo.Hash
	if err := h.FromHexString(ih); err != nil {
		t.Fatal(err)
	}

	bare := &download{ih: h, magnet: "magnet:?xt=urn:btih:" + ih}
	spec, err := m.spec(bare)
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Trackers) == 0 || !slices.EqualFunc(spec.Trackers, defaultTrackers(), slices.Equal) || !spec.DeferStorageOpen {
		t.Fatalf("bare magnet trackers %v", spec.Trackers)
	}
	for _, tier := range spec.Trackers {
		for _, u := range tier {
			if !strings.Contains(u, "://") {
				t.Fatalf("bad default tracker %q", u)
			}
		}
	}

	own := &download{
		ih: h, magnet: "magnet:?xt=urn:btih:" + ih + "&tr=udp://t.example:1/announce",
		trackers: [][]string{{"udp://t.example:1/announce"}},
	}
	if spec, _ := m.spec(own); !slices.EqualFunc(spec.Trackers, [][]string{{"udp://t.example:1/announce"}}, slices.Equal) {
		t.Fatalf("magnet with tracker got %v", spec.Trackers)
	}

	m.noPeerDiscovery = true
	if spec, _ := m.spec(bare); len(spec.Trackers) != 0 {
		t.Fatalf("trackers without peer discovery: %v", spec.Trackers)
	}
}

func TestScrapeHTTPTracker(t *testing.T) {
	var a, b metainfo.Hash
	a[0], b[0] = 1, 2
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/scrape" {
			http.NotFound(w, r)
			return
		}
		body, _ := bencode.Marshal(map[string]any{"files": map[string]any{
			string(a[:]): map[string]int{"complete": 7, "incomplete": 3, "downloaded": 100},
		}})
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer bad.Close()

	jobs := map[string][]metainfo.Hash{
		srv.URL + "/announce": {a, b},
		bad.URL + "/announce": {a},
	}
	got := scrapeAll(t.Context(), jobs, nil, testLogger())
	if got[a] != (swarm{7, 3}) {
		t.Fatalf("a = %+v", got[a])
	}
	if s, ok := got[b]; ok && (s.seeders > 0 || s.leechers > 0) {
		t.Fatalf("b = %+v", s)
	}
}

func TestSeedingProgress(t *testing.T) {
	const size = 1000
	h := time.Hour
	below := math.Nextafter(1, 0)
	tests := []struct {
		name     string
		goal     float64
		limit    time.Duration
		uploaded int64
		seeded   time.Duration
		want     Seeding
	}{
		{
			"both limits, ratio closer", 1, 2 * h, 600, 30 * time.Minute,
			Seeding{RatioGoal: 1, TimeLimit: 2 * h, Progress: 0.6, EndsBy: SeedByRatio, BytesLeft: 400, TimeLeft: 90 * time.Minute},
		},
		{
			"both limits, time closer", 2, 2 * h, 200, 90 * time.Minute,
			Seeding{RatioGoal: 2, TimeLimit: 2 * h, Progress: 0.75, EndsBy: SeedByTime, BytesLeft: 1800, TimeLeft: 30 * time.Minute},
		},
		{
			"ratio reached", 1, 2 * h, 1000, 0,
			Seeding{RatioGoal: 1, TimeLimit: 2 * h, Progress: 1, EndsBy: SeedByRatio, TimeLeft: 2 * h, Reached: true},
		},
		{
			"time reached", 1, 2 * h, 10, 2 * h,
			Seeding{RatioGoal: 1, TimeLimit: 2 * h, Progress: 1, EndsBy: SeedByTime, BytesLeft: 990, Reached: true},
		},
		{
			"no time limit", 1, 0, 250, 50 * h,
			Seeding{RatioGoal: 1, Progress: 0.25, EndsBy: SeedByRatio, BytesLeft: 750},
		},
		{
			"seeding off", 0, 2 * h, 250, 0,
			Seeding{TimeLimit: 2 * h, Progress: 1, Reached: true},
		},
		{
			"no limit of either kind", 0, 0, 0, 0,
			Seeding{Progress: 1, Reached: true},
		},
		{
			"one byte short", 1, 0, 999, 0,
			Seeding{RatioGoal: 1, Progress: 0.999, EndsBy: SeedByRatio, BytesLeft: 1},
		},
		{
			"one tick short of the time limit", 1, h, 0, h - time.Nanosecond,
			Seeding{RatioGoal: 1, TimeLimit: h, Progress: float64(h-time.Nanosecond) / float64(h), EndsBy: SeedByTime, BytesLeft: 1000, TimeLeft: time.Nanosecond},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := seedingProgress(tt.goal, tt.limit, tt.uploaded, size, tt.seeded)
			if math.Abs(got.Progress-tt.want.Progress) < 1e-12 {
				got.Progress = tt.want.Progress
			}
			if got != tt.want {
				t.Fatalf("got  %+v\nwant %+v", got, tt.want)
			}
			if (got.Progress == 1) != got.Reached || got.Progress > 1 || got.Progress < below && got.Reached {
				t.Fatalf("progress %v disagrees with reached %v", got.Progress, got.Reached)
			}
		})
	}
}

// TestSeedingProgressReachesOneExactlyAtTheLimit walks uploads up to and
// past the ratio goal, where float rounding of uploaded/size/goal could
// otherwise show a full bar while seeding goes on, or the reverse.
func TestSeedingProgressReachesOneExactlyAtTheLimit(t *testing.T) {
	for _, goal := range []float64{0.1, 0.3, 0.7, 1, 1.1, 2.3} {
		for _, size := range []int64{7, 1000, 1 << 30, 1234567891} {
			need := int64(math.Ceil(goal * float64(size)))
			for up := need - 3; up <= need+3; up++ {
				s := seedingProgress(goal, 0, up, size, 0)
				stops := float64(up)/float64(size) >= goal
				if s.Reached != stops || (s.Progress == 1) != stops || s.Progress > 1 {
					t.Fatalf("goal %v size %d uploaded %d: %+v, engine stops %v", goal, size, up, s, stops)
				}
			}
		}
	}
}
