// Package report describes how torremancer is set up: the build, the
// files it uses, every setting in effect with its origin and, in a running
// app, the state of the API, the network, subtitles, searches and
// downloads. The terminal interface, the HTTP API, the MCP tool get_config
// and the command "config show" all render the Report that Build returns.
//
// Secrets never enter a Report: they appear as config.Setting values that
// tell only whether the secret is set.
package report

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	goruntime "runtime"
	"slices"
	"time"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/subtitles"
	"github.com/pswies/torremancer/internal/torrent"
	"github.com/pswies/torremancer/internal/version"
)

// Report is the whole description. Runtime is nil when no app is running,
// as for "config show".
type Report struct {
	Application Application      `json:"application"`
	Files       Files            `json:"files"`
	Settings    []config.Setting `json:"settings"`
	Runtime     *Runtime         `json:"runtime,omitempty"`
}

// Application is the build and, in a running app, how long it has run.
type Application struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Built   string `json:"built"`
	Go      string `json:"go"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	// UptimeSeconds is absent when no app is running.
	UptimeSeconds *int64 `json:"uptime_seconds,omitempty"`
}

// Files are the files and folders the application uses, as absolute paths.
type Files struct {
	ConfigFile       string `json:"config_file"`
	ConfigFileExists bool   `json:"config_file_exists"`
	DataDir          string `json:"data_dir"`
	LogFile          string `json:"log_file"`
	StateFile        string `json:"state_file"`
	// IndexersDir and TitlesDir hold the user's own indexer and title
	// source definitions.
	IndexersDir string `json:"indexers_dir"`
	TitlesDir   string `json:"titles_dir"`
	DownloadDir string `json:"download_dir"`
	// DownloadDirFreeBytes is null when the free space cannot be read, such
	// as before the folder exists.
	DownloadDirFreeBytes *uint64 `json:"download_dir_free_bytes"`
}

// Runtime is the state of a running app.
type Runtime struct {
	API       API       `json:"api"`
	Network   Network   `json:"network"`
	Subtitles Subtitles `json:"subtitles"`
	Search    Search    `json:"search"`
	Downloads Downloads `json:"downloads"`
}

// API is the state of the local HTTP API and its MCP endpoint.
type API struct {
	On bool `json:"on"`
	// Address is the API's base URL, such as "http://127.0.0.1:42070/api/v1";
	// while it is off, the one it would have.
	Address          string `json:"address"`
	PasswordRequired bool   `json:"password_required"`
	// MCPAddress is the URL of the MCP endpoint; empty while the API is off.
	MCPAddress string `json:"mcp_address,omitempty"`
	// OffReason says why the API is off: turned off in the config file, or
	// the reason it could not start or stopped.
	OffReason string `json:"off_reason,omitempty"`
}

// Network is the torrent traffic's interface binding and peer port.
type Network struct {
	// Interface is the bound interface; empty when traffic uses the normal
	// route.
	Interface string `json:"interface"`
	Up        bool   `json:"up"`
	Degraded  bool   `json:"degraded"`
	Reason    string `json:"reason,omitempty"`
	// ListenPort is the peer port in use; 0 while the network is down.
	ListenPort int `json:"listen_port"`
}

// Subtitles tells whether subtitles are fetched, in which languages and
// from which providers.
type Subtitles struct {
	// On is false when no languages are set.
	On        bool       `json:"on"`
	Languages []string   `json:"languages"`
	Providers []Provider `json:"providers"`
}

// Provider is one subtitle provider in search order.
type Provider struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Available    bool   `json:"available"`
	Availability string `json:"availability"`
}

// Search counts the search engines (indexers) and title sources.
type Search struct {
	EnginesEnabled      int `json:"engines_enabled"`
	EnginesTotal        int `json:"engines_total"`
	TitleSourcesEnabled int `json:"title_sources_enabled"`
	TitleSourcesTotal   int `json:"title_sources_total"`
	// LoadProblems are the definition files that were skipped because they
	// could not be read or are invalid.
	LoadProblems []string `json:"load_problems"`
}

// Downloads counts the downloads by state.
type Downloads struct {
	Total   int            `json:"total"`
	ByState map[string]int `json:"by_state"`
	// MaxActive is the number of downloads that run at once.
	MaxActive int `json:"max_active"`
}

// Live are the facts only a running app knows.
type Live struct {
	Started, Now time.Time
	API          API
	Network      torrent.NetworkStatus
	Downloads    []torrent.Status
	Search       Search
}

// Build describes cfg, read from paths.ConfigFile, and, when live is set,
// the running app.
func Build(cfg *config.Config, paths config.Paths, live *Live) Report {
	r := Report{
		Application: Application{
			Version: version.Version, Commit: version.Commit, Built: version.Date,
			Go: goruntime.Version(), OS: goruntime.GOOS, Arch: goruntime.GOARCH,
		},
		Files: Files{
			ConfigFile: paths.ConfigFile, ConfigFileExists: exists(paths.ConfigFile),
			DataDir: paths.DataDir, LogFile: paths.LogFile, StateFile: paths.StateFile,
			IndexersDir: paths.IndexersDir, TitlesDir: paths.TitlesDir,
			DownloadDir: cfg.DownloadDir,
		},
		Settings: config.Describe(cfg),
	}
	if free, err := DiskFree(cfg.DownloadDir); err == nil {
		r.Files.DownloadDirFreeBytes = &free
	}
	if live == nil {
		return r
	}
	up := int64(live.Now.Sub(live.Started) / time.Second)
	r.Application.UptimeSeconds = &up

	ns := live.Network
	rt := &Runtime{
		API: live.API,
		Network: Network{
			Interface: ns.Interface, Up: ns.Up, Degraded: ns.Degraded, Reason: ns.Reason, ListenPort: ns.ListenPort,
		},
		Subtitles: Subtitles{
			On:        len(cfg.Subtitles.Languages) > 0,
			Languages: slices.Clone(nonNil(cfg.Subtitles.Languages)),
			Providers: []Provider{},
		},
		Search:    live.Search,
		Downloads: Downloads{Total: len(live.Downloads), ByState: map[string]int{}, MaxActive: cfg.Torrent.MaxActive},
	}
	rt.Search.LoadProblems = slices.Clone(nonNil(rt.Search.LoadProblems))
	for _, p := range subtitles.ProviderStates(cfg.Subtitles) {
		rt.Subtitles.Providers = append(rt.Subtitles.Providers, Provider(p))
	}
	for i := range live.Downloads {
		rt.Downloads.ByState[string(live.Downloads[i].State)]++
	}
	r.Runtime = rt
	return r
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil || !errors.Is(err, fs.ErrNotExist)
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// states returns the download states of d in a stable order.
func states(d Downloads) []string { return slices.Sorted(maps.Keys(d.ByState)) }
