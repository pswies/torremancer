package torrent

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/pswies/torremancer/internal/release"
)

// treeOf lists the files below dir, slash-separated and relative to it.
func treeOf(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

func TestFilesKeepsDiskPath(t *testing.T) {
	raw := "Movie \x1b[31mred\x1b[0m.mkv"
	c := content{name: "Movie", files: []contentFile{{raw, 40 << 10}, {"a.srt", 1 << 10}}}
	mi, _ := c.build(t, t.TempDir())
	srv := serveMetainfo(t, mi)
	l := newEnv(t)
	l.start()
	id, err := l.m.Add(t.Context(), AddRequest{TorrentURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	files, err := l.m.Files(id)
	if err != nil {
		t.Fatal(err)
	}
	var f File
	for _, x := range files {
		if x.DiskPath == raw {
			f = x
		}
	}
	if f.DiskPath != raw || f.Path != "Movie red.mkv" {
		t.Fatalf("files = %+v", files)
	}
}

func TestDeleteTorrentDataRemovesSidecars(t *testing.T) {
	dl := t.TempDir()
	root := filepath.Join(dl, "Sintel")
	keep := []string{"sintel-extra.srt", "other.srt", "notes.txt", "sintel.pl.txt", "Subs/sintel.en.srt"}
	gone := []string{"sintel.mkv", "sintel.pl.srt", "sintel.srt", "sintel.en.forced.ASS", "sintel.mkv.part"}
	for _, p := range append(slices.Clone(keep), gone...) {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	info := metainfo.Info{Name: "Sintel", Files: []metainfo.FileInfo{{Path: []string{"sintel.mkv"}, Length: 1}}}
	if err := deleteTorrentData(dl, &info); err != nil {
		t.Fatal(err)
	}
	want := slices.Clone(keep)
	slices.Sort(want)
	if got := treeOf(t, root); !slices.Equal(got, want) {
		t.Fatalf("left %v, want %v", got, want)
	}

	// With only sidecars beside it the directory goes too.
	only := filepath.Join(dl, "Only")
	for _, p := range []string{"v.mkv", "v.en.srt"} {
		if err := os.MkdirAll(only, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(only, p), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	info = metainfo.Info{Name: "Only", Files: []metainfo.FileInfo{{Path: []string{"v.mkv"}, Length: 1}}}
	if err := deleteTorrentData(dl, &info); err != nil {
		t.Fatal(err)
	}
	if exists(only) || !exists(dl) {
		t.Fatal("torrent directory not removed, or download directory removed")
	}
}

func TestDeleteUnselected(t *testing.T) {
	dl := t.TempDir()
	root := filepath.Join(dl, "T")
	files := []string{
		"movie.mkv",           // 0 selected
		"movie.nfo",           // 1 never selected, complete
		"Screens/s1.png",      // 2 never selected, complete
		"Screens/s3.png.part", // 3 never selected, partial
		"extras.mkv",          // 4 selected once, complete: kept
		"bonus.mkv.part",      // 5 selected once, partial: removed
		"movie.en.srt",        // not a torrent file: kept
	}
	for _, p := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		_ = os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fi := func(p ...string) metainfo.FileInfo { return metainfo.FileInfo{Path: p, Length: 1} }
	info := metainfo.Info{Name: "T", Files: []metainfo.FileInfo{
		fi("movie.mkv"), fi("movie.nfo"), fi("Screens", "s1.png"), fi("Screens", "s3.png"),
		fi("extras.mkv"), fi("bonus.mkv"),
	}}
	if err := deleteUnselected(dl, &info, []int{0}, []int{0, 4, 5}); err != nil {
		t.Fatal(err)
	}
	if got, want := treeOf(t, root), []string{"extras.mkv", "movie.en.srt", "movie.mkv"}; !slices.Equal(got, want) {
		t.Fatalf("left %v, want %v", got, want)
	}
	if exists(filepath.Join(root, "Screens")) {
		t.Fatal("empty directory left")
	}
}

func TestDoneRemovesUnselectedLeftovers(t *testing.T) {
	s, mi, _, _ := seeder(t, movie)
	l := newEnv(t)
	l.cfg.SeedRatio = 0
	l.start()
	id, err := l.m.Add(t.Context(), AddRequest{Magnet: magnetOf(mi), Release: ReleaseInfo{Kind: release.KindMovie}})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.m.AddPeer(id, peerAddr(t, s)); err != nil {
		t.Fatal(err)
	}
	l.waitEvent(EventSeedingDone, id, 1)
	want := []string{"Movie.2010.1080p.WEB-DL.en.srt", "Movie.2010.1080p.WEB-DL.mkv"}
	if got := treeOf(t, filepath.Join(l.download, movie.name)); !slices.Equal(got, want) {
		t.Fatalf("done download holds %v, want %v", got, want)
	}
	if st := l.status(id); st.DownloadRate != 0 || st.UploadRate != 0 {
		t.Fatalf("rates after done: %+v", st)
	}
}

func TestRemoveWithoutDataKeepsChosenFiles(t *testing.T) {
	s, mi, _, _ := seeder(t, seasonPack)
	l := newEnv(t)
	l.start()
	id, err := l.m.Add(t.Context(), AddRequest{
		Magnet: magnetOf(mi), Release: ReleaseInfo{Kind: release.KindSeasonPack}, WantSeason: 2, WantEpisode: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.m.AddPeer(id, peerAddr(t, s)); err != nil {
		t.Fatal(err)
	}
	l.waitEvent(EventCompleted, id, 1)
	// Untick the folder subtitle: it was chosen once, so it stays.
	files, err := l.m.Files(id)
	if err != nil {
		t.Fatal(err)
	}
	var sel []int
	for _, f := range files {
		if f.Selected && !strings.HasPrefix(f.Path, "Subs/") {
			sel = append(sel, f.Index)
		}
	}
	if err := l.m.SetFileSelection(id, sel); err != nil {
		t.Fatal(err)
	}
	if err := l.m.Remove(id, false); err != nil {
		t.Fatal(err)
	}
	want := []string{"Show.S02E02.1080p.en.srt", "Show.S02E02.1080p.mkv", "Subs/Show.S02E02/2_English.srt"}
	if got := treeOf(t, filepath.Join(l.download, seasonPack.name)); !slices.Equal(got, want) {
		t.Fatalf("left %v, want %v", got, want)
	}
}

func TestLibraryLoggerFloor(t *testing.T) {
	for _, tt := range []struct {
		app              slog.Level
		dropped, emitted slog.Level
	}{
		{slog.LevelDebug, slog.LevelDebug, slog.LevelInfo},
		{slog.LevelInfo, slog.LevelInfo, slog.LevelWarn},
	} {
		h := &captureHandler{level: tt.app}
		app := slog.New(h)
		lib := libraryLogger(app)
		lib.Log(context.Background(), tt.dropped, "dropped")
		lib.With("k", "v").WithGroup("g").Log(context.Background(), tt.dropped, "dropped")
		lib.Log(context.Background(), tt.emitted, "emitted")
		app.Log(context.Background(), tt.app, "app")
		if h.count("dropped") != 0 || h.count("emitted") != 1 || h.count("app") != 1 {
			t.Fatalf("app level %v: records %v", tt.app, h.records)
		}
		if lib.Enabled(context.Background(), tt.dropped) {
			t.Fatalf("app level %v: library enabled at %v", tt.app, tt.dropped)
		}
	}
}

func TestRateSnapsToZeroAfterIdleSamples(t *testing.T) {
	var m rateMeter
	t0 := time.Unix(0, 0)
	m.sample(0, t0)
	m.sample(1_000_000, t0.Add(time.Second))
	for i := 2; i <= zeroSamples; i++ {
		if r := m.sample(1_000_000, t0.Add(time.Duration(i)*time.Second)); r == 0 {
			t.Fatalf("rate zero after %d idle samples", i-1)
		}
	}
	if r := m.sample(1_000_000, t0.Add(time.Duration(zeroSamples+1)*time.Second)); r != 0 {
		t.Fatalf("rate after %d idle samples = %v", zeroSamples, r)
	}
	if r := m.sample(1_001_000, t0.Add(time.Duration(zeroSamples+2)*time.Second)); r == 0 {
		t.Fatal("rate stuck at zero after progress")
	}
}

func TestStatusRatesAndLeechers(t *testing.T) {
	m := &Manager{sess: &session{}}
	for _, tt := range []struct {
		state    State
		dl, ul   float64
		seeders  int
		peers    int
		leechers int
	}{
		{StateDownloading, 100, 50, 2, 5, 3},
		{StateSeeding, 0, 50, 3, 1, 0},
		{StatePaused, 0, 0, 0, 0, 0},
		{StateDone, 0, 0, 0, 0, 0},
	} {
		d := &download{state: tt.state, dlBps: 100, ulBps: 50, connSeeders: tt.seeders, connPeers: tt.peers}
		st := m.status(d)
		if st.DownloadRate != tt.dl || st.UploadRate != tt.ul || st.ConnectedLeechers != tt.leechers ||
			st.ConnectedPeers != tt.peers || st.ConnectedSeeders != tt.seeders {
			t.Errorf("%v: %+v", tt.state, st)
		}
	}
}

func TestResumeKeepsProgressAndSkipsMetadata(t *testing.T) {
	s, mi, _, _ := seeder(t, movie)
	l := newEnv(t)
	l.cfg.DownloadLimitKbps = 64
	l.start()
	id, err := l.m.Add(t.Context(), AddRequest{Magnet: magnetOf(mi), Release: ReleaseInfo{Kind: release.KindOther}})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.m.AddPeer(id, peerAddr(t, s)); err != nil {
		t.Fatal(err)
	}
	l.waitFor("partial progress", func() bool { return l.status(id).Completed >= 64<<10 })
	if err := l.m.Pause(id); err != nil {
		t.Fatal(err)
	}
	done := l.status(id).Completed
	if done == 0 || done >= l.status(id).Size {
		t.Fatalf("paused at %d of %d", done, l.status(id).Size)
	}
	l.stop()
	l.start()
	if got := l.status(id).Completed; got != done {
		t.Fatalf("restored progress %d, want %d", got, done)
	}
	if err := l.m.Resume(id); err != nil {
		t.Fatal(err)
	}
	if st := l.status(id); st.State != StateDownloading || st.Completed < done {
		t.Fatalf("after resume: state %v, completed %d (was %d)", st.State, st.Completed, done)
	}
	l.tick(saveInterval)
	raw, err := os.ReadFile(l.paths.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Downloads []map[string]json.RawMessage `json:"downloads"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	cb, ok := f.Downloads[0]["completed_bytes"]
	if n, _ := strconv.ParseInt(string(cb), 10, 64); !ok || n < done {
		t.Fatalf("persisted completed_bytes %s, want >= %d", cb, done)
	}
	if st := l.status(id); st.State != StateDownloading {
		t.Fatalf("state %v", st.State)
	}
}

func TestBoundStartFailureReason(t *testing.T) {
	lo := loopbackName(t)
	sys, err := SystemInterface(lo)
	if err != nil {
		t.Fatal(err)
	}
	v4 := sys
	v4.Addrs = nil
	for _, a := range sys.Addrs {
		if a.Is4() {
			v4.Addrs = append(v4.Addrs, a)
		}
	}
	busy, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := netip.MustParseAddrPort(busy.LocalAddr().String()).Port()

	h := &captureHandler{level: slog.LevelDebug}
	l := newEnv(t)
	l.logger = slog.New(h)
	l.cfg.BindInterface = lo
	l.cfg.ListenPort = int(port)
	l.lookup = func(string) (InterfaceInfo, error) { return v4, nil }
	l.start()
	want := "cannot listen on port " + strconv.Itoa(int(port)) + " (address already in use)"
	if ns := l.m.NetworkStatus(); ns.Up || ns.Reason != want {
		t.Fatalf("network status %+v, want reason %q", ns, want)
	}
	l.checkNetwork()
	l.checkNetwork()
	if n := h.count("network down"); n != 1 {
		t.Fatalf("logged the same reason %d times", n)
	}
	_ = busy.Close()
	l.checkNetwork()
	if ns := l.m.NetworkStatus(); !ns.Up {
		t.Fatalf("not up after the port was freed: %+v", ns)
	}
}

func TestNetworkStatusReportsTheListenPort(t *testing.T) {
	l := newEnv(t)
	l.start()
	ns := l.m.NetworkStatus()
	addrs := l.m.ListenAddrs()
	if !ns.Up || ns.ListenPort == 0 || len(addrs) == 0 {
		t.Fatalf("network status %+v, listen addresses %v", ns, addrs)
	}
	if want := netip.MustParseAddrPort(addrs[0]).Port(); ns.ListenPort != int(want) {
		t.Errorf("listen port %d, want %d", ns.ListenPort, want)
	}
}

// TestPauseRecordsACompletionNotYetSeen pauses a download whose data is
// all there while the engine has not yet noticed it, as when the last piece
// lands just before the pause. The pause records the completion, so the
// download is not left paused at 100% as incomplete.
func TestPauseRecordsACompletionNotYetSeen(t *testing.T) {
	s, mi, _, _ := seeder(t, movie)
	l := newEnv(t)
	l.start()
	id, err := l.m.Add(t.Context(), AddRequest{Magnet: magnetOf(mi), Release: ReleaseInfo{Kind: release.KindOther}})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.m.AddPeer(id, peerAddr(t, s)); err != nil {
		t.Fatal(err)
	}
	l.waitEvent(EventCompleted, id, 1)
	if err := l.m.call(func() error {
		d := l.m.downloads[id]
		d.state, d.completed = StateDownloading, false
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := l.m.Pause(id); err != nil {
		t.Fatal(err)
	}
	l.waitEvent(EventCompleted, id, 2)
	if st := l.status(id); st.State != StatePaused || !st.Complete || st.Progress != 1 || l.loadedTorrents() != 0 {
		t.Fatalf("paused: %+v, loaded %d", st, l.loadedTorrents())
	}
	if err := l.m.Resume(id); err != nil {
		t.Fatal(err)
	}
	if st := l.status(id); st.State != StateSeeding {
		t.Fatalf("resumed a complete download into %v", st.State)
	}
}
