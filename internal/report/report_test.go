package report

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/torrent"
)

func testPaths(dir string) config.Paths {
	return config.Paths{
		ConfigFile:  filepath.Join(dir, "config", "config.toml"),
		IndexersDir: filepath.Join(dir, "config", "indexers"),
		TitlesDir:   filepath.Join(dir, "config", "titles"),
		DataDir:     filepath.Join(dir, "data"),
		StateFile:   filepath.Join(dir, "data", "state.json"),
		LogFile:     filepath.Join(dir, "data", "torremancer.log"),
	}
}

func TestBuildWithoutApp(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DownloadDir = dir
	r := Build(cfg, testPaths(dir), nil)
	if r.Runtime != nil || r.Application.UptimeSeconds != nil {
		t.Errorf("runtime facts without an app: %+v %v", r.Runtime, r.Application.UptimeSeconds)
	}
	if r.Files.ConfigFileExists || r.Files.ConfigFile != filepath.Join(dir, "config", "config.toml") {
		t.Errorf("files = %+v", r.Files)
	}
	if r.Files.DownloadDirFreeBytes == nil || *r.Files.DownloadDirFreeBytes == 0 {
		t.Errorf("free space of an existing folder = %v", r.Files.DownloadDirFreeBytes)
	}
	if len(r.Settings) != len(config.Describe(cfg)) || r.Application.Version == "" || r.Application.Go == "" {
		t.Errorf("report = %+v", r)
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`"runtime"`, `"uptime_seconds"`} {
		if strings.Contains(string(data), bad) {
			t.Errorf("JSON without an app has %s: %s", bad, data)
		}
	}
	txt := Text(&r)
	if !strings.HasSuffix(txt, NotRunningNote+"\n") || strings.Contains(txt, "Running app") {
		t.Errorf("text:\n%s", txt)
	}

	if err := os.MkdirAll(filepath.Dir(r.Files.ConfigFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.Files.ConfigFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.DownloadDir = filepath.Join(dir, "absent")
	r = Build(cfg, testPaths(dir), nil)
	if !r.Files.ConfigFileExists || r.Files.DownloadDirFreeBytes != nil {
		t.Errorf("files = %+v", r.Files)
	}
	if !regexp.MustCompile(`free space there +unknown\n`).MatchString(Text(&r)) {
		t.Errorf("text:\n%s", Text(&r))
	}
}

func TestBuildWithApp(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DownloadDir = dir
	cfg.Subtitles.Languages = nil
	start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	live := &Live{
		Started: start, Now: start.Add(2*time.Hour + 5*time.Minute),
		API:     API{Address: "http://127.0.0.1:42070/api/v1", OffReason: "turned off, as api.enabled is false"},
		Network: torrent.NetworkStatus{Interface: "wg0", Up: true, Degraded: true, Reason: "addresses only", ListenPort: 42069},
		Downloads: []torrent.Status{
			{State: torrent.StateDownloading}, {State: torrent.StateDownloading}, {State: torrent.StatePaused},
		},
		Search: Search{EnginesEnabled: 12, EnginesTotal: 15, TitleSourcesEnabled: 3, TitleSourcesTotal: 4},
	}
	r := Build(cfg, testPaths(dir), live)
	rt := r.Runtime
	if rt == nil || r.Application.UptimeSeconds == nil || *r.Application.UptimeSeconds != 7500 {
		t.Fatalf("report = %+v", r)
	}
	if rt.Subtitles.On || rt.Subtitles.Languages == nil || len(rt.Subtitles.Providers) != len(config.KnownProviders) ||
		rt.Subtitles.Providers[0].Availability != "skipped: no API key" {
		t.Errorf("subtitles = %+v", rt.Subtitles)
	}
	if rt.Downloads.Total != 3 || rt.Downloads.ByState["downloading"] != 2 || rt.Downloads.MaxActive != 3 {
		t.Errorf("downloads = %+v", rt.Downloads)
	}
	if rt.Network.ListenPort != 42069 || !rt.Network.Degraded || rt.Search.LoadProblems == nil {
		t.Errorf("runtime = %+v", rt)
	}
	txt := Text(&r)
	for _, want := range []string{
		"running for", "2 h 5 min",
		"Running app\n  API\n", "off: turned off, as api.enabled is false",
		"bound to wg0, degraded: addresses only", "42069",
		"state ", "off: no languages are set", "OpenSubtitles.com", "skipped: no API key",
		"12 of 15 enabled", "3 of 4 enabled",
		"downloading", "max_active", "3 at once",
		"  [subtitles]\n", "languages", "(none)  (default)",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("text lacks %q:\n%s", want, txt)
		}
	}
	if strings.Contains(txt, NotRunningNote) {
		t.Error("the not-running note is shown for a running app")
	}
}

func TestNetworkText(t *testing.T) {
	for _, tt := range []struct {
		n    Network
		want string
	}{
		{Network{Up: true, ListenPort: 1}, "none: torrent traffic uses the normal route"},
		{Network{Interface: "wg0", Up: true, ListenPort: 1}, "bound to wg0\n"},
		{Network{Interface: "wg0", Reason: "interface wg0 not found"}, "bound to wg0, which is down, downloads wait: interface wg0 not found"},
		{Network{Interface: "wg0", Reason: "x"}, "none while the network is down"},
	} {
		r := Report{Runtime: &Runtime{Network: tt.n}}
		if txt := Text(&r); !strings.Contains(txt, tt.want) {
			t.Errorf("%+v: text lacks %q:\n%s", tt.n, tt.want, txt)
		}
	}
}

func TestUnits(t *testing.T) {
	for n, want := range map[uint64]string{0: "0 B", 999: "999 B", 1500: "1.5 KB", 44_222_881_792: "44.2 GB", 3e12: "3.0 TB"} {
		if got := Bytes(n); got != want {
			t.Errorf("Bytes(%d) = %q, want %q", n, got, want)
		}
	}
	for s, want := range map[int64]string{5: "5 s", 600: "10 min", 7500: "2 h 5 min", 90000: "1 days 1 h"} {
		if got := Duration(s); got != want {
			t.Errorf("Duration(%d) = %q, want %q", s, got, want)
		}
	}
}
