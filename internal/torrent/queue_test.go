package torrent

import (
	"crypto/rand"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
)

// addMagnets adds n magnet-only downloads that no peer serves, so the
// started ones stay waiting for metadata.
func addMagnets(t *testing.T, e *env, n int) []ID {
	t.Helper()
	var ids []ID
	for range n {
		var ih metainfo.Hash
		_, _ = rand.Read(ih[:])
		id, err := e.m.Add(t.Context(), AddRequest{Magnet: "magnet:?xt=urn:btih:" + ih.HexString()})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

type place struct {
	id            ID
	state         State
	position      int
	queuePosition int
}

func places(e *env) []place {
	var out []place
	snap := e.m.Snapshot()
	for i := range snap {
		s := &snap[i]
		out = append(out, place{s.ID, s.State, s.Position, s.QueuePosition})
	}
	return out
}

func wantPlaces(t *testing.T, e *env, what string, want ...place) {
	t.Helper()
	if got := places(e); !slices.Equal(got, want) {
		t.Fatalf("%s:\n got %v\nwant %v", what, got, want)
	}
}

func TestMoveOperations(t *testing.T) {
	e := newEnv(t)
	e.cfg.MaxActive = 1
	e.start()
	ids := addMagnets(t, e, 4)
	a, b, c, d := ids[0], ids[1], ids[2], ids[3]
	wantPlaces(t, e, "added",
		place{a, StateMetadata, 1, 0}, place{b, StateQueued, 2, 1}, place{c, StateQueued, 3, 2}, place{d, StateQueued, 4, 3})

	moves := []struct {
		id    ID
		req   MoveRequest
		pos   int
		order []ID
		moved bool
	}{
		{d, MoveRequest{To: MoveUp}, 3, []ID{a, b, d, c}, true},
		{d, MoveRequest{To: MoveTop}, 1, []ID{d, a, b, c}, true},
		{d, MoveRequest{To: MoveUp}, 1, []ID{d, a, b, c}, false},
		{c, MoveRequest{To: MoveDown}, 4, []ID{d, a, b, c}, false},
		{c, MoveRequest{To: MoveBottom}, 4, []ID{d, a, b, c}, false},
		{d, MoveRequest{To: MoveDown}, 2, []ID{a, d, b, c}, true},
		{a, MoveRequest{To: MoveBottom}, 4, []ID{d, b, c, a}, true},
		{a, MoveRequest{Position: 2}, 2, []ID{d, a, b, c}, true},
		{d, MoveRequest{Position: 99}, 4, []ID{a, b, c, d}, true},
		{c, MoveRequest{Position: 1}, 1, []ID{c, a, b, d}, true},
		{c, MoveRequest{Position: 1}, 1, []ID{c, a, b, d}, false},
	}
	moved := map[ID]int{}
	for i, mv := range moves {
		pos, err := e.m.Move(mv.id, mv.req)
		if err != nil || pos != mv.pos {
			t.Fatalf("move %d: position %d, %v; want %d", i, pos, err, mv.pos)
		}
		var order []ID
		for _, p := range places(e) {
			order = append(order, p.id)
		}
		if !slices.Equal(order, mv.order) {
			t.Fatalf("move %d: order %v, want %v", i, order, mv.order)
		}
		if mv.moved {
			moved[mv.id]++
			e.waitEvent(EventMoved, mv.id, moved[mv.id])
		}
	}
	// Events arrive in order, so once the events of a last real move have
	// arrived, any event of a move that changed nothing would have too.
	for _, to := range []MoveTo{MoveDown, MoveTop} {
		if _, err := e.m.Move(c, MoveRequest{To: to}); err != nil {
			t.Fatal(err)
		}
		moved[c]++
	}
	e.waitEvent(EventMoved, c, moved[c])
	for _, id := range ids {
		if got := e.seen(EventMoved, id); got != moved[id] {
			t.Errorf("%d moved events for %s, want %d", got, id, moved[id])
		}
	}
	// a kept running through every move, although queued downloads were
	// moved above it.
	wantPlaces(t, e, "after the moves",
		place{c, StateQueued, 1, 1}, place{a, StateMetadata, 2, 0}, place{b, StateQueued, 3, 2}, place{d, StateQueued, 4, 3})

	if _, err := e.m.Move("0000000000000000000000000000000000000000", MoveRequest{To: MoveUp}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown id: %v", err)
	}
	for _, bad := range []MoveRequest{{}, {To: "left"}, {Position: -1}, {To: MoveTop, Position: 1}} {
		if _, err := e.m.Move(a, bad); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
}

func TestMovedDownloadStartsNextAndOrderSurvivesRestart(t *testing.T) {
	e := newEnv(t)
	e.cfg.MaxActive = 1
	e.start()
	ids := addMagnets(t, e, 3)
	a, b, c := ids[0], ids[1], ids[2]
	if _, err := e.m.Move(c, MoveRequest{To: MoveTop}); err != nil {
		t.Fatal(err)
	}
	wantPlaces(t, e, "moved to the top",
		place{c, StateQueued, 1, 1}, place{a, StateMetadata, 2, 0}, place{b, StateQueued, 3, 2})
	if e.loadedTorrents() != 1 {
		t.Fatalf("loaded %d, want only the running one", e.loadedTorrents())
	}

	if err := e.m.Pause(a); err != nil {
		t.Fatal(err)
	}
	wantPlaces(t, e, "after pausing the running one",
		place{c, StateMetadata, 1, 0}, place{a, StatePaused, 2, 0}, place{b, StateQueued, 3, 1})

	e.stop()
	e.start()
	wantPlaces(t, e, "after a restart",
		place{c, StateMetadata, 1, 0}, place{a, StatePaused, 2, 0}, place{b, StateQueued, 3, 1})

	// The saved order also decides which download starts first on a
	// restart.
	if _, err := e.m.Move(b, MoveRequest{To: MoveTop}); err != nil {
		t.Fatal(err)
	}
	if err := e.m.Pause(c); err != nil {
		t.Fatal(err)
	}
	if err := e.m.Resume(c); err != nil {
		t.Fatal(err)
	}
	wantPlaces(t, e, "b first",
		place{b, StateMetadata, 1, 0}, place{c, StateQueued, 2, 1}, place{a, StatePaused, 3, 0})
	e.stop()
	e.start()
	wantPlaces(t, e, "b first after a restart",
		place{b, StateMetadata, 1, 0}, place{c, StateQueued, 2, 1}, place{a, StatePaused, 3, 0})
}

// A state file written before the list could be reordered keeps its
// downloads in the order they were added.
func TestStateFileOfAnEarlierVersionKeepsAddOrder(t *testing.T) {
	e := newEnv(t)
	e.cfg.MaxActive = 1
	const (
		h1 = "1111111111111111111111111111111111111111"
		h2 = "2222222222222222222222222222222222222222"
		h3 = "3333333333333333333333333333333333333333"
	)
	state := `{
  "version": 1,
  "downloads": [
    {"info_hash": "` + h1 + `", "name": "Sintel", "added_at": "2026-01-01T10:00:00Z",
     "magnet": "magnet:?xt=urn:btih:` + h1 + `", "state": "paused", "size": 0, "completed_bytes": 0,
     "uploaded": 0, "seeding_time_ns": 0, "release": {"kind": 1, "title": "Sintel", "year": 2010},
     "swarm_seeders": -1, "swarm_leechers": -1},
    {"info_hash": "` + h2 + `", "name": "Big Buck Bunny", "added_at": "2026-01-01T11:00:00Z",
     "magnet": "magnet:?xt=urn:btih:` + h2 + `", "state": "downloading", "size": 0, "completed_bytes": 0,
     "uploaded": 0, "seeding_time_ns": 0, "release": {"kind": 1, "title": "Big Buck Bunny", "year": 2008},
     "swarm_seeders": 5, "swarm_leechers": 1},
    {"info_hash": "` + h3 + `", "name": "Tears of Steel", "added_at": "2026-01-01T09:00:00Z",
     "magnet": "magnet:?xt=urn:btih:` + h3 + `", "state": "queued", "size": 0, "completed_bytes": 0,
     "uploaded": 0, "seeding_time_ns": 0, "release": {"kind": 1, "title": "Tears of Steel", "year": 2012},
     "swarm_seeders": -1, "swarm_leechers": -1}
  ]
}`
	if err := os.MkdirAll(e.paths.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.paths.StateFile, []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	e.start()
	wantPlaces(t, e, "restored",
		place{h1, StatePaused, 1, 0}, place{h2, StateMetadata, 2, 0}, place{h3, StateQueued, 3, 1})
	if st := e.status(h2); st.Name != "Big Buck Bunny" || st.SwarmSeeders != 5 || st.Release.Year != 2008 {
		t.Errorf("restored record = %+v", st)
	}
}
