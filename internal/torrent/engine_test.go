package torrent

import (
	"bytes"
	"crypto/rand"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/pswies/torremancer/internal/release"
)

var movie = content{
	name: "Movie.2010.1080p.WEB-DL",
	files: []contentFile{
		{"Movie.2010.1080p.WEB-DL.mkv", 600 << 10},
		{"Movie.2010.1080p.WEB-DL.en.srt", 3 << 10},
		{"Sample/movie-sample.mkv", 50 << 10},
		{"setup.exe", 40 << 10},
		{"info.nfo", 1 << 10},
	},
}

var seasonPack = content{
	name: "Show.S02.1080p",
	files: []contentFile{
		{"Show.S02E01.1080p.mkv", 200 << 10},
		{"Show.S02E01.1080p.en.srt", 2 << 10},
		{"Show.S02E02.1080p.mkv", 200 << 10},
		{"Show.S02E02.1080p.en.srt", 2 << 10},
		{"Show.S02E03.1080p.mkv", 200 << 10},
		{"Subs/Show.S02E02/2_English.srt", 2 << 10},
		{"Subs/Show.S02E03/2_English.srt", 2 << 10},
	},
}

func selectedPaths(t *testing.T, m *Manager, id ID) []string {
	t.Helper()
	files, err := m.Files(id)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		if f.Selected {
			out = append(out, f.Path)
		}
	}
	return out
}

func TestDownloadSmartSelectionAndRemoveWithData(t *testing.T) {
	s, mi, data, _ := seeder(t, movie)
	l := newEnv(t)
	l.start()
	id, err := l.m.Add(t.Context(), AddRequest{
		Magnet: magnetOf(mi), Name: "Movie (2010)", Release: ReleaseInfo{Kind: release.KindMovie},
		SwarmSeeders: 12, SwarmLeechers: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if st := l.status(id); st.State != StateMetadata || st.Name != "Movie (2010)" || st.SwarmSeeders != 12 {
		t.Fatalf("status after add = %+v", st)
	}
	if _, err := l.m.Files(id); err == nil {
		t.Fatal("Files before metadata: want error")
	}
	// Adding the same torrent again returns the same ID.
	if again, err := l.m.Add(t.Context(), AddRequest{Magnet: magnetOf(mi)}); err != nil || again != id {
		t.Fatalf("duplicate add = %q, %v", again, err)
	}
	if err := l.m.AddPeer(id, peerAddr(t, s)); err != nil {
		t.Fatal(err)
	}
	l.waitEvent(EventMetadataReady, id, 1)
	l.waitEvent(EventCompleted, id, 1)

	want := []string{"Movie.2010.1080p.WEB-DL.en.srt", "Movie.2010.1080p.WEB-DL.mkv"}
	if got := selectedPaths(t, l.m, id); !slices.Equal(got, want) {
		t.Fatalf("selected = %v, want %v", got, want)
	}
	st := l.status(id)
	if st.State != StateSeeding || st.Progress != 1 || st.Size != (600+3)<<10 || st.Completed != st.Size || st.ETA != 0 {
		t.Fatalf("status = %+v", st)
	}
	root := filepath.Join(l.download, movie.name)
	if st.Path != root || st.Name != movie.name {
		t.Fatalf("path %q name %q", st.Path, st.Name)
	}
	for _, p := range want {
		if !bytes.Equal(readFile(t, filepath.Join(root, p)), data[p]) {
			t.Fatalf("%s differs", p)
		}
	}
	for _, p := range []string{"setup.exe", "info.nfo", "Sample/movie-sample.mkv"} {
		if exists(filepath.Join(root, filepath.FromSlash(p))) {
			t.Fatalf("deselected %s exists at its final name", p)
		}
	}
	if !exists(filepath.Join(l.paths.TorrentsDir, mi.HashInfoBytes().HexString()+".torrent")) {
		t.Fatal("metainfo not saved")
	}

	outside := filepath.Join(l.dir, "outside.txt")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := l.m.Remove(id, true); err != nil {
		t.Fatal(err)
	}
	if exists(root) {
		entries, _ := os.ReadDir(root)
		t.Fatalf("torrent directory left behind: %v", entries)
	}
	if !exists(l.download) || !exists(outside) {
		t.Fatal("removed something outside the torrent")
	}
	if len(l.m.Snapshot()) != 0 || l.loadedTorrents() != 0 {
		t.Fatal("download still listed or loaded")
	}
	if exists(filepath.Join(l.paths.TorrentsDir, mi.HashInfoBytes().HexString()+".torrent")) {
		t.Fatal("metainfo left behind")
	}
}

func TestEpisodeSelectionFromSeasonPack(t *testing.T) {
	s, mi, _, _ := seeder(t, seasonPack)
	l := newEnv(t)
	l.start()
	id, err := l.m.Add(t.Context(), AddRequest{
		Magnet:  magnetOf(mi),
		Release: ReleaseInfo{Kind: release.KindSeasonPack, Season: 2},
		// From a query such as "show s02e02".
		WantSeason: 2, WantEpisode: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.m.AddPeer(id, peerAddr(t, s)); err != nil {
		t.Fatal(err)
	}
	l.waitEvent(EventCompleted, id, 1)
	want := []string{"Show.S02E02.1080p.en.srt", "Show.S02E02.1080p.mkv", "Subs/Show.S02E02/2_English.srt"}
	if got := selectedPaths(t, l.m, id); !slices.Equal(got, want) {
		t.Fatalf("selected = %v, want %v", got, want)
	}
	root := filepath.Join(l.download, seasonPack.name)
	if exists(filepath.Join(root, "Show.S02E01.1080p.mkv")) || !exists(filepath.Join(root, "Show.S02E02.1080p.mkv")) {
		t.Fatal("wrong episode on disk")
	}

	// Selecting another episode during seeding downloads it.
	files, err := l.m.Files(id)
	if err != nil {
		t.Fatal(err)
	}
	var sel []int
	for _, f := range files {
		if f.Path == "Show.S02E01.1080p.mkv" || f.Path == "Show.S02E02.1080p.mkv" {
			sel = append(sel, f.Index)
		}
	}
	if err := l.m.SetFileSelection(id, sel); err != nil {
		t.Fatal(err)
	}
	if st := l.status(id); st.State != StateDownloading && st.State != StateSeeding {
		t.Fatalf("state after selection = %v", st.State)
	}
	l.waitEvent(EventCompleted, id, 2)
	if !exists(filepath.Join(root, "Show.S02E01.1080p.mkv")) {
		t.Fatal("newly selected episode missing")
	}
	if err := l.m.SetFileSelection(id, []int{99}); err == nil {
		t.Fatal("out of range selection accepted")
	}
}

func TestSeedingStopsAtRatio(t *testing.T) {
	s, mi, _, sid := seeder(t, movie)
	s.stop()
	s.cfg.SeedRatio = 1
	s.start()

	l := newEnv(t)
	l.cfg.SeedRatio = 0 // done as soon as complete
	l.start()
	id, err := l.m.Add(t.Context(), AddRequest{Magnet: magnetOf(mi)})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.m.AddPeer(id, peerAddr(t, s)); err != nil {
		t.Fatal(err)
	}
	l.waitEvent(EventCompleted, id, 1)
	l.waitEvent(EventSeedingDone, id, 1)
	if st := l.status(id); st.State != StateDone || l.loadedTorrents() != 0 {
		t.Fatalf("leecher with ratio 0: %+v, loaded %d", st, l.loadedTorrents())
	}

	lst := l.status(id)
	if lst.Downloaded < lst.Size || !lst.Complete || lst.Seeding.Progress != 1 || lst.Seeding.EndsBy != "" {
		t.Fatalf("leecher figures: %+v", lst)
	}
	if tot := l.m.Totals(); tot.Downloaded != lst.Downloaded || tot.Uploaded != lst.Uploaded {
		t.Fatalf("leecher totals %+v, download %+v", tot, lst)
	}

	// The seeder sent the whole torrent: ratio 1 reached.
	s.tick(time.Second)
	s.waitEvent(EventSeedingDone, sid, 1)
	st := s.status(sid)
	if st.State != StateDone || st.Uploaded < st.Size || s.loadedTorrents() != 0 {
		t.Fatalf("seeder: %+v", st)
	}
	if st.Ratio < 1 || st.Ratio != float64(st.Uploaded)/float64(st.Size) ||
		st.Seeding.Progress != 1 || !st.Seeding.Reached || st.Seeding.EndsBy != SeedByRatio || st.Seeding.RatioGoal != 1 {
		t.Fatalf("seeder figures: %+v", st)
	}
	if tot := s.m.Totals(); tot.Uploaded != st.Uploaded {
		t.Fatalf("seeder totals %+v, uploaded %d", tot, st.Uploaded)
	}

	// The totals survive a restart and removing the download.
	want := l.m.Totals()
	l.stop()
	l.start()
	if got := l.m.Totals(); got != want {
		t.Fatalf("totals after restart %+v, want %+v", got, want)
	}
	if got := l.status(id); got.Downloaded != lst.Downloaded || got.Uploaded != lst.Uploaded {
		t.Fatalf("download after restart %+v, want %+v", got, lst)
	}
	if err := l.m.Remove(id, false); err != nil {
		t.Fatal(err)
	}
	if got := l.m.Totals(); got != want {
		t.Fatalf("totals after remove %+v, want %+v", got, want)
	}
	l.stop()
	l.start()
	if got := l.m.Totals(); got != want || len(l.m.Snapshot()) != 0 {
		t.Fatalf("totals after remove and restart %+v, want %+v", got, want)
	}
}

func TestSeedTimeCapAcrossRestarts(t *testing.T) {
	s, _, _, id := seeder(t, movie)
	s.stop()
	s.cfg.SeedRatio = 1
	s.cfg.SeedTime = 60 * 60e9 // 1h
	s.start()
	if st := s.status(id); st.State != StateSeeding {
		t.Fatalf("restored state = %v", st.State)
	}
	s.tick(40 * time.Minute)
	if st := s.status(id); st.State != StateSeeding || st.SeedingTime != 40*time.Minute {
		t.Fatalf("after 40m: %+v", st)
	}
	sd := s.status(id).Seeding
	if sd.EndsBy != SeedByTime || sd.TimeLeft != 20*time.Minute || math.Abs(sd.Progress-40.0/60) > 1e-9 ||
		sd.TimeLimit != time.Hour || sd.RatioGoal != 1 || sd.Reached {
		t.Fatalf("seeding after 40m: %+v", sd)
	}
	s.stop()

	s.start()
	if st := s.status(id); st.SeedingTime != 40*time.Minute || st.State != StateSeeding {
		t.Fatalf("restored: %+v", st)
	}
	s.tick(19 * time.Minute)
	if st := s.status(id); st.State != StateSeeding || st.Seeding.Progress >= 1 {
		t.Fatalf("stopped early: %+v", st)
	}
	s.tick(time.Minute)
	s.waitEvent(EventSeedingDone, id, 1)
	if st := s.status(id); st.State != StateDone || s.loadedTorrents() != 0 ||
		st.Seeding.Progress != 1 || st.Seeding.EndsBy != SeedByTime || st.Seeding.TimeLeft != 0 {
		t.Fatalf("after cap: %+v", st)
	}
	s.stop()

	s.start()
	if st := s.status(id); st.State != StateDone || st.SeedingTime != time.Hour || s.loadedTorrents() != 0 {
		t.Fatalf("done download after restart: %+v, loaded %d", st, s.loadedTorrents())
	}
	if files, err := s.m.Files(id); err != nil || len(files) != len(movie.files) {
		t.Fatalf("files of done download: %v, %v", files, err)
	}
}

func TestPauseResumeAcrossRestart(t *testing.T) {
	s, mi, data, _ := seeder(t, movie)
	l := newEnv(t)
	l.cfg.DownloadLimitKbps = 16 // slow enough to pause mid-way
	l.start()
	id, err := l.m.Add(t.Context(), AddRequest{Magnet: magnetOf(mi), Release: ReleaseInfo{Kind: release.KindOther}})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.m.AddPeer(id, peerAddr(t, s)); err != nil {
		t.Fatal(err)
	}
	l.waitEvent(EventMetadataReady, id, 1)
	if err := l.m.Pause(id); err != nil {
		t.Fatal(err)
	}
	if st := l.status(id); st.State != StatePaused || l.loadedTorrents() != 0 {
		t.Fatalf("paused: %+v loaded %d", st, l.loadedTorrents())
	}
	if l.seen(EventCompleted, id) != 0 {
		t.Fatal("completed before pause")
	}
	l.stop()

	l.cfg.DownloadLimitKbps = 0
	l.start()
	if st := l.status(id); st.State != StatePaused || st.Name != movie.name || l.loadedTorrents() != 0 {
		t.Fatalf("restored: %+v loaded %d", st, l.loadedTorrents())
	}
	if files, err := l.m.Files(id); err != nil || len(files) != len(movie.files) {
		t.Fatalf("Files from saved metainfo: %v, %v", files, err)
	}
	if err := l.m.Resume(id); err != nil {
		t.Fatal(err)
	}
	if st := l.status(id); st.State != StateMetadata && st.State != StateDownloading {
		t.Fatalf("resumed state = %v", st.State)
	}
	if err := l.m.AddPeer(id, peerAddr(t, s)); err != nil {
		t.Fatal(err)
	}
	l.waitEvent(EventCompleted, id, 1)
	if l.seen(EventMetadataReady, id) != 0 {
		t.Fatal("metadata announced again although it was saved")
	}
	p := "Movie.2010.1080p.WEB-DL.mkv"
	if !bytes.Equal(readFile(t, filepath.Join(l.download, movie.name, p)), data[p]) {
		t.Fatal("content differs")
	}
}

func TestQueueLimitAndMetadataTimeout(t *testing.T) {
	s, _, _, sid := seeder(t, movie)
	s.stop()
	s.cfg.MaxActive = 1
	s.start()

	var ids []ID
	for range 3 {
		var ih metainfo.Hash
		_, _ = rand.Read(ih[:])
		id, err := s.m.Add(t.Context(), AddRequest{Magnet: "magnet:?xt=urn:btih:" + ih.HexString()})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	states := func() []State {
		var out []State
		for _, id := range ids {
			out = append(out, s.status(id).State)
		}
		return out
	}
	// Seeding does not occupy the single slot.
	if st := s.status(sid).State; st != StateSeeding {
		t.Fatalf("seeder state %v", st)
	}
	if got := states(); !slices.Equal(got, []State{StateMetadata, StateQueued, StateQueued}) {
		t.Fatalf("states = %v", got)
	}
	s.tick(61 * time.Second)
	if got := states(); !slices.Equal(got, []State{StateNoMetadata, StateQueued, StateQueued}) {
		t.Fatalf("after timeout = %v", got)
	}
	if err := s.m.Remove(ids[0], false); err != nil {
		t.Fatal(err)
	}
	ids = ids[1:]
	if got := states(); !slices.Equal(got, []State{StateMetadata, StateQueued}) {
		t.Fatalf("after remove = %v", got)
	}
	if err := s.m.Pause(ids[0]); err != nil {
		t.Fatal(err)
	}
	if got := states(); !slices.Equal(got, []State{StatePaused, StateMetadata}) {
		t.Fatalf("after pause = %v", got)
	}
	if err := s.m.Resume(ids[0]); err != nil {
		t.Fatal(err)
	}
	if got := states(); !slices.Equal(got, []State{StateQueued, StateMetadata}) {
		t.Fatalf("after resume = %v", got)
	}
	if s.loadedTorrents() != 2 {
		t.Fatalf("loaded = %d, want seeder and one metadata download", s.loadedTorrents())
	}
}

// unsafeTorrent builds a metainfo whose single file escapes the torrent
// directory.
func unsafeTorrent(t *testing.T) (*metainfo.MetaInfo, []byte) {
	t.Helper()
	payload := make([]byte, 40<<10)
	_, _ = rand.Read(payload)
	info := metainfo.Info{
		Name:        "evil",
		PieceLength: 16 << 10,
		Files:       []metainfo.FileInfo{{Path: []string{"..", "escape.txt"}, Length: int64(len(payload))}},
	}
	if err := info.GeneratePieces(func(metainfo.FileInfo) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(payload)), nil
	}); err != nil {
		t.Fatal(err)
	}
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	return &metainfo.MetaInfo{InfoBytes: ib}, ib
}

func assertNothingWritten(t *testing.T, l *env, mi *metainfo.MetaInfo) {
	t.Helper()
	if exists(filepath.Join(l.paths.TorrentsDir, mi.HashInfoBytes().HexString()+".torrent")) {
		t.Fatal("metainfo saved for an unsafe torrent")
	}
	if exists(filepath.Join(l.dir, "escape.txt")) || exists(filepath.Join(l.download, "evil")) {
		t.Fatal("unsafe torrent wrote files")
	}
	if l.loadedTorrents() != 0 {
		t.Fatal("unsafe torrent left in the client")
	}
}

func TestUnsafePathsRejected(t *testing.T) {
	mi, ib := unsafeTorrent(t)

	t.Run("torrent file", func(t *testing.T) {
		srv := serveMetainfo(t, mi)
		l := newEnv(t)
		l.start()
		id, err := l.m.Add(t.Context(), AddRequest{TorrentURL: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		l.waitEvent(EventError, id, 1)
		if st := l.status(id); st.State != StateError || st.Err == "" {
			t.Fatalf("status = %+v", st)
		}
		assertNothingWritten(t, l, mi)
		// Resume and remove with data never touch the escaping path.
		if err := l.m.Resume(id); err == nil {
			t.Fatal("resume of an unsafe torrent succeeded")
		}
		if err := os.WriteFile(filepath.Join(l.dir, "escape.txt"), []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := l.m.Remove(id, true); err != nil {
			t.Fatal(err)
		}
		if !exists(filepath.Join(l.dir, "escape.txt")) {
			t.Fatal("remove deleted a file outside the download directory")
		}
	})

	t.Run("magnet", func(t *testing.T) {
		// A bare library client serves the metadata; its storage is never
		// opened, so the unsafe paths are not touched on that side either.
		cfg := torrent.NewDefaultClientConfig()
		cfg.ListenHost = torrent.LoopbackListenHost
		cfg.ListenPort = 0
		cfg.DisableIPv6 = true
		cfg.NoDHT = true
		cfg.DisableTrackers = true
		cfg.NoDefaultPortForwarding = true
		cfg.Seed = true
		cfg.AlwaysWantConns = true
		cfg.DefaultStorage = storage.NewMMap(t.TempDir())
		cfg.Slogger = testLogger()
		cl, err := torrent.NewClient(cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer cl.Close()
		cl.AddTorrentOpt(torrent.AddTorrentOpts{InfoHash: mi.HashInfoBytes(), InfoBytes: ib, DeferStorageOpen: true})

		l := newEnv(t)
		l.start()
		id, err := l.m.Add(t.Context(), AddRequest{Magnet: magnetOf(mi)})
		if err != nil {
			t.Fatal(err)
		}
		if err := l.m.AddPeer(id, cl.ListenAddrs()[0].String()); err != nil {
			t.Fatal(err)
		}
		l.waitEvent(EventError, id, 1)
		if st := l.status(id); st.State != StateError {
			t.Fatalf("status = %+v", st)
		}
		if l.seen(EventMetadataReady, id) != 0 {
			t.Fatal("metadata of an unsafe torrent announced")
		}
		assertNothingWritten(t, l, mi)
	})
}

func TestNoGoroutineLeak(t *testing.T) {
	cycle := func(t *testing.T) {
		s, mi, _, _ := seeder(t, movie)
		l := newEnv(t)
		l.start()
		id, err := l.m.Add(t.Context(), AddRequest{Magnet: magnetOf(mi)})
		if err != nil {
			t.Fatal(err)
		}
		if err := l.m.AddPeer(id, peerAddr(t, s)); err != nil {
			t.Fatal(err)
		}
		l.waitEvent(EventCompleted, id, 1)
		l.stop()
		s.stop()
	}
	// The first cycle starts the library's lazily created global
	// goroutines.
	t.Run("warm-up", cycle)
	base := stableGoroutines()
	t.Run("measured", cycle)
	goroutinesSettle(t, base)
}
