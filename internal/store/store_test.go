package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const ih1 = "0123456789abcdef0123456789abcdef01234567"

func sample() Download {
	return Download{
		InfoHash:      ih1,
		Name:          "Sintel",
		AddedAt:       time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		Magnet:        "magnet:?xt=urn:btih:" + ih1,
		Selection:     []int{0, 2},
		SelectionSet:  true,
		EverSelected:  []int{0, 1, 2},
		State:         "downloading",
		Uploaded:      1234,
		SeedingTime:   90 * time.Minute,
		Release:       Release{Kind: 1, Title: "Sintel", Year: 2010},
		SwarmSeeders:  10,
		SwarmLeechers: -1,
	}
}

func TestMissingFileIsEmpty(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := s.List(); len(got) != 0 {
		t.Fatalf("List = %v", got)
	}
}

func TestRoundTripAndMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "state.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Add(sample()) {
		t.Fatal("Add returned false")
	}
	if s.Add(sample()) {
		t.Fatal("duplicate Add returned true")
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode().Perm())
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("leftover files: %v", entries)
	}

	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := s2.Get(ih1)
	if !ok {
		t.Fatal("record missing after reload")
	}
	want := sample()
	if got.Name != want.Name || !got.AddedAt.Equal(want.AddedAt) || got.SeedingTime != want.SeedingTime ||
		got.Uploaded != want.Uploaded || len(got.Selection) != 2 || got.Release != want.Release ||
		got.SwarmLeechers != -1 || len(got.EverSelected) != 3 {
		t.Fatalf("got %+v", got)
	}
}

func TestCorruptFileMovedAside(t *testing.T) {
	for name, content := range map[string]string{
		"bad json":    "{not json",
		"bad version": `{"version": 99, "downloads": []}`,
		"bad hash":    `{"version": 1, "downloads": [{"info_hash": "xyz"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.json")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			s, err := Open(path)
			if !errors.Is(err, ErrCorrupt) {
				t.Fatalf("err = %v, want ErrCorrupt", err)
			}
			if s == nil || len(s.List()) != 0 {
				t.Fatal("want an empty usable store")
			}
			aside, rerr := os.ReadFile(path + CorruptSuffix)
			if rerr != nil || string(aside) != content {
				t.Fatalf("corrupt copy = %q, %v", aside, rerr)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("original still present: %v", err)
			}
		})
	}
}

func TestUpdateDeleteAndSubtitles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, _ := Open(path)
	s.Add(sample())
	if !s.Update(ih1, func(d *Download) { d.State = "paused" }) {
		t.Fatal("Update returned false")
	}
	if s.Update(strings.Repeat("f", 40), func(*Download) {}) {
		t.Fatal("Update of a missing record returned true")
	}
	if err := s.SetSubtitleStatus(ih1, "en", SubtitleExact); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSubtitleStatus(strings.Repeat("f", 40), "en", SubtitleExact); err == nil {
		t.Fatal("want error for a missing download")
	}
	// The subtitle status was saved immediately.
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s2.SubtitleStatus(ih1); got["en"] != SubtitleExact {
		t.Fatalf("subtitles = %v", got)
	}
	if d, _ := s2.Get(ih1); d.State != "paused" {
		t.Fatalf("state = %q", d.State)
	}

	// Returned records are copies.
	d, _ := s.Get(ih1)
	d.Subtitles["en"] = "changed"
	d.Selection[0] = 99
	d.EverSelected[0] = 99
	if got, _ := s.Get(ih1); got.Subtitles["en"] != SubtitleExact || got.Selection[0] != 0 || got.EverSelected[0] != 0 {
		t.Fatal("Get leaked internal state")
	}

	s.Delete(ih1)
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	s3, _ := Open(path)
	if len(s3.List()) != 0 {
		t.Fatal("record survived Delete")
	}
}

func TestConcurrentUse(t *testing.T) {
	s, _ := Open(filepath.Join(t.TempDir(), "state.json"))
	s.Add(sample())
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for j := range 20 {
				s.Update(ih1, func(d *Download) { d.Uploaded += int64(i + j) })
				_ = s.SetSubtitleStatus(ih1, "en", SubtitleMatched)
				_ = s.List()
				if err := s.Save(); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
}

// stateV030 is a state file in the shape torremancer v0.3.0 writes: one
// record per download, in the order they were added, with no other
// ordering information.
const stateV030 = `{
  "version": 1,
  "downloads": [
    {
      "info_hash": "1111111111111111111111111111111111111111",
      "name": "Sintel",
      "added_at": "2026-01-02T03:04:05Z",
      "magnet": "magnet:?xt=urn:btih:1111111111111111111111111111111111111111",
      "selection": [0, 2],
      "selection_set": true,
      "ever_selected": [0, 1, 2],
      "state": "seeding",
      "completed": true,
      "size": 1000,
      "completed_bytes": 1000,
      "uploaded": 1234,
      "seeding_time_ns": 5400000000000,
      "release": {"kind": 1, "title": "Sintel", "year": 2010, "resolution": "1080p"},
      "swarm_seeders": 10,
      "swarm_leechers": -1,
      "subtitles": {"en": "exact"}
    },
    {
      "info_hash": "2222222222222222222222222222222222222222",
      "name": "Big Buck Bunny",
      "added_at": "2026-01-03T03:04:05Z",
      "torrent_url": "https://example.org/bbb.torrent",
      "want_season": 0,
      "state": "queued",
      "size": 0,
      "completed_bytes": 0,
      "uploaded": 0,
      "seeding_time_ns": 0,
      "release": {"kind": 1, "title": "Big Buck Bunny", "year": 2008},
      "swarm_seeders": -1,
      "swarm_leechers": -1
    },
    {
      "info_hash": "3333333333333333333333333333333333333333",
      "name": "Tears of Steel",
      "added_at": "2026-01-01T03:04:05Z",
      "state": "paused",
      "error": "",
      "size": 500,
      "completed_bytes": 250,
      "uploaded": 0,
      "seeding_time_ns": 0,
      "release": {"kind": 1, "title": "Tears of Steel", "year": 2012},
      "swarm_seeders": 3,
      "swarm_leechers": 4
    }
  ]
}`

func hashes(list []Download) []string {
	var out []string
	for i := range list {
		out = append(out, list[i].InfoHash[:1])
	}
	return out
}

func TestReorderKeepsEveryRecordOfAnEarlierVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(stateV030), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	before := s.List()
	if got := strings.Join(hashes(before), ""); got != "123" {
		t.Fatalf("loaded in order %s, want the file's order", got)
	}

	s.Reorder([]string{before[2].InfoHash, before[0].InfoHash, before[1].InfoHash})
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	after := s2.List()
	if got := strings.Join(hashes(after), ""); got != "312" {
		t.Fatalf("order after a reload %s, want 312", got)
	}
	want := []Download{before[2], before[0], before[1]}
	for i := range want {
		if !reflect.DeepEqual(after[i], want[i]) {
			t.Errorf("record %d changed:\n got %+v\nwant %+v", i, after[i], want[i])
		}
	}
}

func TestReorderWithPartialOrUnknownHashes(t *testing.T) {
	s, _ := Open(filepath.Join(t.TempDir(), "state.json"))
	for _, h := range []string{"a", "b", "c", "d"} {
		s.Add(Download{InfoHash: strings.Repeat(h, 40)})
	}
	s.Reorder([]string{strings.Repeat("c", 40), strings.Repeat("f", 40), strings.Repeat("a", 40)})
	if got := strings.Join(hashes(s.List()), ""); got != "cabd" {
		t.Fatalf("order %s, want the named records first, then the rest in their order", got)
	}
}

// v030State is a state file as version 0.3.0 wrote it: no totals and no
// received amounts.
const v030State = `{
  "version": 1,
  "downloads": [
    {
      "info_hash": "0123456789abcdef0123456789abcdef01234567",
      "name": "Sintel",
      "added_at": "2026-01-02T03:04:05Z",
      "state": "seeding",
      "completed": true,
      "size": 1000,
      "completed_bytes": 1000,
      "uploaded": 700,
      "seeding_time_ns": 60000000000,
      "release": {"kind": 1, "title": "Sintel", "year": 2010},
      "swarm_seeders": 3,
      "swarm_leechers": -1
    },
    {
      "info_hash": "89abcdef0123456789abcdef0123456789abcdef",
      "name": "Big Buck Bunny",
      "added_at": "2026-01-02T03:04:06Z",
      "state": "paused",
      "size": 4000,
      "completed_bytes": 1500,
      "uploaded": 20,
      "seeding_time_ns": 0,
      "release": {"kind": 1},
      "swarm_seeders": -1,
      "swarm_leechers": -1
    }
  ]
}`

func TestStateWithoutTotalsStartsFromTheListedDownloads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(v030State), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := s.Totals(), (Totals{Uploaded: 720, Downloaded: 2500}); got != want {
		t.Fatalf("totals = %+v, want %+v", got, want)
	}
	list := s.List()
	if len(list) != 2 || list[0].Downloaded != 1000 || list[1].Downloaded != 1500 || list[0].Uploaded != 700 {
		t.Fatalf("downloads = %+v", list)
	}
}

func TestTotalsSavedAndKeptAfterRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, _ := Open(path)
	d := sample()
	d.Downloaded = 5000
	s.Add(d)
	s.SetTotals(Totals{Uploaded: 9000, Downloaded: 20000})
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s2.Totals(); got != (Totals{Uploaded: 9000, Downloaded: 20000}) {
		t.Fatalf("restored totals = %+v", got)
	}
	if got, _ := s2.Get(ih1); got.Downloaded != 5000 {
		t.Fatalf("restored downloaded = %d", got.Downloaded)
	}
	s2.Delete(ih1)
	if err := s2.Save(); err != nil {
		t.Fatal(err)
	}
	s3, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s3.Totals(); got != (Totals{Uploaded: 9000, Downloaded: 20000}) || len(s3.List()) != 0 {
		t.Fatalf("after remove: totals %+v, list %v", got, s3.List())
	}
}

func TestSavedStateReadsAsTheEarlierLayout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, _ := Open(path)
	s.Add(sample())
	s.SetTotals(Totals{Uploaded: 1, Downloaded: 2})
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The fields version 0.3.0 reads, decoded the way it decodes them.
	var old struct {
		Version   int `json:"version"`
		Downloads []struct {
			InfoHash string `json:"info_hash"`
			Uploaded int64  `json:"uploaded"`
			State    string `json:"state"`
		} `json:"downloads"`
	}
	if err := json.Unmarshal(data, &old); err != nil {
		t.Fatal(err)
	}
	if old.Version != 1 || len(old.Downloads) != 1 || old.Downloads[0].InfoHash != ih1 || old.Downloads[0].Uploaded != 1234 {
		t.Fatalf("earlier layout = %+v", old)
	}
}
