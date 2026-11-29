// Package config loads, validates and saves config.toml and resolves the
// application's file locations.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	toml "github.com/pelletier/go-toml/v2"
)

// Environment variables that override the OpenSubtitles.com credentials.
const (
	EnvOpenSubtitlesAPIKey   = "TORREMANCER_OPENSUBTITLES_API_KEY" //nolint:gosec // variable name, not a credential
	EnvOpenSubtitlesUsername = "TORREMANCER_OPENSUBTITLES_USERNAME"
	EnvOpenSubtitlesPassword = "TORREMANCER_OPENSUBTITLES_PASSWORD" //nolint:gosec // variable name, not a credential
)

// EnvAPIPassword overrides api.password.
const EnvAPIPassword = "TORREMANCER_API_PASSWORD" //nolint:gosec // variable name, not a credential

// formerEnv maps each environment variable above to its name under the
// program's former name, torrent-agent. The former name is read when the
// current one is unset or empty.
var formerEnv = map[string]string{ //nolint:gosec // variable names, not credentials
	EnvOpenSubtitlesAPIKey:   "TORRENT_AGENT_OPENSUBTITLES_API_KEY",
	EnvOpenSubtitlesUsername: "TORRENT_AGENT_OPENSUBTITLES_USERNAME",
	EnvOpenSubtitlesPassword: "TORRENT_AGENT_OPENSUBTITLES_PASSWORD",
	EnvAPIPassword:           "TORRENT_AGENT_API_PASSWORD",
}

// FormerEnvName returns the former name of the environment variable name;
// empty for a variable that has none.
func FormerEnvName(name string) string { return formerEnv[name] }

// lookupEnv returns the value of the environment variable name, or of its
// former name when name is unset or empty, and the variable the value came
// from. Both are empty when neither variable has a value.
func lookupEnv(name string) (value, variable string) {
	if v := os.Getenv(name); v != "" {
		return v, name
	}
	if former := formerEnv[name]; former != "" {
		if v := os.Getenv(former); v != "" {
			return v, former
		}
	}
	return "", ""
}

func envValue(name string) string {
	v, _ := lookupEnv(name)
	return v
}

// DefaultAPIListen is the default address of the local HTTP API.
const DefaultAPIListen = "127.0.0.1:42070"

// Config is the content of config.toml. Every key is optional; Default
// supplies the missing ones.
type Config struct {
	// DownloadDir is where torrents are saved. It is absolute after Load.
	DownloadDir string    `toml:"download_dir"`
	Search      Search    `toml:"search"`
	Quality     Quality   `toml:"quality"`
	Torrent     Torrent   `toml:"torrent"`
	Subtitles   Subtitles `toml:"subtitles"`
	API         API       `toml:"api"`

	// downloadDirRaw is DownloadDir as written in the file or the
	// defaults, before expansion; Save writes it back unchanged.
	downloadDirRaw string

	// fileCredentials holds the credentials as read from the file, before
	// environment overrides, so Save never copies an environment secret
	// into the file.
	fileCredentials OpenSubtitles
	// fileAPIPassword is api.password as read from the file, for the same
	// reason.
	fileAPIPassword Secret

	// fileKeys holds the dotted key of every table and value in the config
	// file, such as "torrent", "torrent.max_active" and
	// "quality.weights.sources.cam"; nil when there is no file.
	fileKeys map[string]bool
	// envKeys maps each key an environment variable replaced to that
	// variable's name; nil when
	// none did.
	envKeys map[string]string
	// listenFromFlag is set when a command-line flag replaced api.listen;
	// fileListen then holds the value it replaced, which Save writes.
	listenFromFlag bool
	fileListen     string
}

// API configures the local HTTP API.
type API struct {
	// Enabled starts the API with the terminal interface. The serve
	// command starts it regardless.
	Enabled bool `toml:"enabled"`
	// Listen is host:port, the host a literal IP address or "localhost".
	Listen string `toml:"listen"`
	// Password is required from clients when set; it must be set when
	// Listen is not a loopback address.
	Password Secret `toml:"password"`
	// AllowedHosts are extra host names, without port, that clients may use
	// to reach the API, such as "host.docker.internal". They are lowercase
	// after Load.
	AllowedHosts []string `toml:"allowed_hosts"`
	// AllowPrivateTorrentURLs lets the .torrent file at a torrent_url given
	// by an API or MCP caller be fetched from any address. When false, only
	// public internet addresses are reached; links found by searches are
	// fetched from any address either way.
	AllowPrivateTorrentURLs bool `toml:"allow_private_torrent_urls"`
}

// Search configures the indexer fan-out.
type Search struct {
	// Timeout ends the whole search.
	Timeout   Duration `toml:"timeout"`
	ShowAdult bool     `toml:"show_adult"`
	// DisabledIndexers lists indexer ids to skip.
	DisabledIndexers []string `toml:"disabled_indexers"`
	// Kind is the kind of search a search that names none runs, from
	// KnownSearchKinds.
	Kind SearchKind `toml:"kind"`
	// GeneralSites is GeneralSitesOn, GeneralSitesOff or empty, which
	// means not decided yet and counts as off.
	GeneralSites string `toml:"general_sites"`
}

// Values of search.general_sites.
const (
	GeneralSitesOn  = "on"
	GeneralSitesOff = "off"
)

// GeneralSitesEnabled reports whether the general torrent sites are
// searched: only once search.general_sites is "on".
func (s Search) GeneralSitesEnabled() bool { return s.GeneralSites == GeneralSitesOn }

// GeneralSitesDecided reports whether search.general_sites holds an
// answer, "on" or "off".
func (s Search) GeneralSitesDecided() bool { return s.GeneralSites != "" }

// SearchKind is what a search looks for: everything, films and TV, or
// music. It decides which indexers are asked and which groups are shown.
type SearchKind string

// Search kinds.
const (
	SearchAll   SearchKind = "all"
	SearchVideo SearchKind = "video"
	SearchMusic SearchKind = "music"
)

// ParseSearchKind returns the search kind named by s, ignoring case and
// surrounding spaces; ok is false for any other value. An empty s is not a
// kind.
func ParseSearchKind(s string) (kind SearchKind, ok bool) {
	k := SearchKind(strings.ToLower(strings.TrimSpace(s)))
	return k, slices.Contains(KnownSearchKinds, k)
}

// Next returns the kind after k in KnownSearchKinds, wrapping around: all,
// video, music, all. A kind not in the list gives the first one.
func (k SearchKind) Next() SearchKind {
	i := slices.Index(KnownSearchKinds, k)
	return KnownSearchKinds[(i+1)%len(KnownSearchKinds)]
}

// KnownSearchKinds lists the search kinds in the order the terminal
// interface cycles through them.
var KnownSearchKinds = []SearchKind{SearchAll, SearchVideo, SearchMusic}

// Quality configures how releases are ranked and which one is the best pick.
type Quality struct {
	// Resolutions is the preference order, most preferred first. Values come
	// from KnownResolutions.
	Resolutions []string `toml:"resolutions"`
	// PreferCodec earns Weights.Codec; empty disables the bonus. Values come
	// from KnownCodecs.
	PreferCodec string `toml:"prefer_codec"`
	// MaxSizeGB caps the automatic best pick; 0 means no cap.
	MaxSizeGB float64 `toml:"max_size_gb"`
	Weights   Weights `toml:"weights"`
	Music     Music   `toml:"music"`
}

// Music configures how music releases are ranked.
type Music struct {
	// Formats is the preference order of audio formats, most preferred
	// first, from KnownMusicFormats. A listed format earns
	// Weights.Resolution scaled by its place, as a resolution does for
	// video; an empty list leaves the order to seeders.
	Formats []string `toml:"formats"`
}

// Audio formats of music releases, as a release name gives them.
const (
	FormatFLAC   = "flac"
	FormatALAC   = "alac"
	FormatAPE    = "ape"
	FormatWAV    = "wav"
	FormatMP3320 = "mp3-320"
	FormatMP3V0  = "mp3-v0"
	FormatMP3    = "mp3"
	FormatAAC    = "aac"
	FormatOGG    = "ogg"
	FormatOpus   = "opus"
)

// Weights are the release scoring parameters. A release's score is the sum
// of the applicable bonuses minus the applicable penalties:
//
//	Resolution * (n-i)/n            for the i-th (0-based) of n preferred resolutions; 0 if unlisted
//	Sources[source]                 for the release's normalised source; 0 if absent
//	Codec                           when the codec matches Quality.PreferCodec
//	Seeders * log10(1+seeders)
//	Size                            when the size lies inside SizeWindows[resolution]
//	Trusted                         when an indexer marks the uploader trusted
//	Penalties.*                     for each matching condition
type Weights struct {
	Resolution float64 `toml:"resolution"`
	// Sources maps a normalised source name from KnownSources to its score.
	// Keys given in the file are merged over the defaults.
	Sources map[string]float64 `toml:"sources"`
	Codec   float64            `toml:"codec"`
	Seeders float64            `toml:"seeders"`
	Size    float64            `toml:"size"`
	// SizeWindows maps a resolution from KnownResolutions to its preferred
	// size range. Keys given in the file are merged over the defaults.
	SizeWindows map[string]SizeWindow `toml:"size_windows"`
	Trusted     float64               `toml:"trusted"`
	Penalties   Penalties             `toml:"penalties"`
}

// SizeWindow is a size range in gigabytes (10^9 bytes), inclusive.
type SizeWindow struct {
	MinGB float64 `toml:"min_gb"`
	MaxGB float64 `toml:"max_gb"`
}

// Penalties are subtracted from a release's score; all are non-negative.
type Penalties struct {
	NoSeeders  float64 `toml:"no_seeders"`
	ThreeD     float64 `toml:"three_d"`
	Dubbed     float64 `toml:"dubbed"`
	Suspicious float64 `toml:"suspicious"`
}

// Torrent configures the download engine.
type Torrent struct {
	// MaxActive is the number of downloads running at once.
	MaxActive int `toml:"max_active"`
	// SeedRatio stops seeding once uploaded ÷ selected size reaches it; 0
	// disables seeding.
	SeedRatio float64 `toml:"seed_ratio"`
	// SeedTime stops seeding after this much running time; 0 means no time
	// cap.
	SeedTime Duration `toml:"seed_time"`
	// ListenPort is the peer port; 0 lets the library choose.
	ListenPort int `toml:"listen_port"`
	// DownloadLimitKbps and UploadLimitKbps are in kilobytes per second; 0
	// means unlimited.
	DownloadLimitKbps int `toml:"download_limit_kbps"`
	UploadLimitKbps   int `toml:"upload_limit_kbps"`
	// BindInterface names the network interface all torrent traffic is
	// bound to; empty uses the normal route.
	BindInterface string `toml:"bind_interface"`
}

// Subtitles configures subtitle fetching.
type Subtitles struct {
	// Languages are lowercase ISO 639-1 codes, optionally with a region
	// ("pt-br"). An empty list fetches no subtitles.
	Languages []string `toml:"languages"`
	// HearingImpaired is one of HearingImpairedAvoid, HearingImpairedAllow
	// or HearingImpairedPrefer.
	HearingImpaired string `toml:"hearing_impaired"`
	SkipIfEmbedded  bool   `toml:"skip_if_embedded"`
	// Providers is the search order, from KnownProviders.
	Providers     []string      `toml:"providers"`
	OpenSubtitles OpenSubtitles `toml:"opensubtitles"`
}

// OpenSubtitles holds the OpenSubtitles.com credentials.
type OpenSubtitles struct {
	APIKey   Secret `toml:"api_key"`
	Username Secret `toml:"username"`
	Password Secret `toml:"password"`
}

// Values accepted by Subtitles.HearingImpaired.
const (
	HearingImpairedAvoid  = "avoid"
	HearingImpairedAllow  = "allow"
	HearingImpairedPrefer = "prefer"
)

// Subtitle provider ids accepted in Subtitles.Providers.
const (
	ProviderOpenSubtitles       = "opensubtitles"
	ProviderOpenSubtitlesLegacy = "opensubtitles-legacy"
	ProviderGestdown            = "gestdown"
	ProviderYIFY                = "yify"
	ProviderSubf2m              = "subf2m"
)

// Normalised source names used as keys of Weights.Sources.
const (
	SourceRemux    = "remux"
	SourceBluRay   = "bluray"
	SourceWebDL    = "web-dl"
	SourceWebRip   = "webrip"
	SourceHDTV     = "hdtv"
	SourceDVDRip   = "dvdrip"
	SourceScreener = "screener"
	SourceTelecine = "telecine"
	SourceTelesync = "telesync"
	SourceCam      = "cam"
	SourceUnknown  = "unknown"
)

// Known value sets used by validation.
var (
	KnownResolutions = []string{"2160p", "1080p", "720p", "576p", "480p"}
	KnownCodecs      = []string{"x264", "x265", "av1", "xvid"}
	KnownSources     = []string{
		SourceRemux, SourceBluRay, SourceWebDL, SourceWebRip, SourceHDTV, SourceDVDRip,
		SourceScreener, SourceTelecine, SourceTelesync, SourceCam, SourceUnknown,
	}
	KnownProviders = []string{
		ProviderOpenSubtitles, ProviderOpenSubtitlesLegacy, ProviderGestdown, ProviderYIFY, ProviderSubf2m,
	}
	KnownMusicFormats = []string{
		FormatFLAC, FormatALAC, FormatAPE, FormatWAV, FormatMP3320, FormatMP3V0, FormatMP3,
		FormatAAC, FormatOGG, FormatOpus,
	}
)

// Default returns the configuration used for every key the file omits.
func Default() *Config {
	return &Config{
		DownloadDir: "~/Downloads/torremancer",
		Search: Search{
			Timeout:          Duration(15 * time.Second),
			DisabledIndexers: []string{},
			Kind:             SearchAll,
		},
		Quality: Quality{
			Resolutions: []string{"1080p", "720p", "2160p"},
			PreferCodec: "x265",
			MaxSizeGB:   8,
			Music:       Music{Formats: []string{FormatMP3320, FormatMP3V0, FormatFLAC, FormatMP3}},
			Weights:     DefaultWeights(),
		},
		Torrent: Torrent{
			MaxActive: 3,
			SeedRatio: 1.0,
			SeedTime:  Duration(48 * time.Hour),
		},
		Subtitles: Subtitles{
			Languages:       []string{"en"},
			HearingImpaired: HearingImpairedAvoid,
			SkipIfEmbedded:  true,
			Providers:       append([]string(nil), KnownProviders...),
		},
		API: API{Listen: DefaultAPIListen, AllowedHosts: []string{}},
	}
}

// DefaultWeights returns the default scoring parameters: BluRay and WEB-DL
// above WEBRip, HDTV and DVDRip, with screener, telecine, telesync and cam
// far below everything else.
func DefaultWeights() Weights {
	return Weights{
		Resolution: 40,
		Sources: map[string]float64{
			SourceRemux:    26,
			SourceBluRay:   30,
			SourceWebDL:    30,
			SourceWebRip:   22,
			SourceHDTV:     12,
			SourceDVDRip:   10,
			SourceUnknown:  0,
			SourceScreener: -40,
			SourceTelecine: -50,
			SourceTelesync: -60,
			SourceCam:      -80,
		},
		Codec:   10,
		Seeders: 10,
		Size:    10,
		SizeWindows: map[string]SizeWindow{
			"2160p": {MinGB: 4, MaxGB: 30},
			"1080p": {MinGB: 1, MaxGB: 10},
			"720p":  {MinGB: 0.5, MaxGB: 4},
			"576p":  {MinGB: 0.3, MaxGB: 2.5},
			"480p":  {MinGB: 0.3, MaxGB: 2},
		},
		Trusted: 8,
		Penalties: Penalties{
			NoSeeders:  50,
			ThreeD:     20,
			Dubbed:     15,
			Suspicious: 100,
		},
	}
}

// Load reads the config file at path over the defaults, applies environment
// overrides, expands paths and validates the result. found is false when the
// file does not exist, which marks a first run; the defaults are returned
// then.
func Load(path string) (cfg *Config, found bool, err error) {
	cfg = Default()
	data, err := os.ReadFile(path) //nolint:gosec // the user chooses the config path
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, false, fmt.Errorf("reading config: %w", err)
	default:
		found = true
		if err := decode(data, cfg); err != nil {
			return nil, true, fmt.Errorf("%s: %w", path, err)
		}
		if cfg.fileKeys, err = keysIn(data); err != nil {
			return nil, true, fmt.Errorf("%s: %w", path, err)
		}
	}
	applyEnv(cfg)
	if err := cfg.normalise(); err != nil {
		return nil, found, fmt.Errorf("%s: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, found, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, found, nil
}

// decode parses data over cfg, rejecting unknown keys. Map tables replace
// the decoded map, so the default entries are merged back for keys the file
// omits.
func decode(data []byte, cfg *Config) error {
	if err := checkDurationTypes(data); err != nil {
		return err
	}
	defaults := cfg.Quality.Weights
	cfg.Quality.Weights.Sources = nil
	cfg.Quality.Weights.SizeWindows = nil

	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(cfg); err != nil {
		return describeDecodeError(err)
	}

	w := &cfg.Quality.Weights
	w.Sources = mergeDefaults(w.Sources, defaults.Sources)
	w.SizeWindows = mergeDefaults(w.SizeWindows, defaults.SizeWindows)
	return nil
}

func mergeDefaults[V any](m, defaults map[string]V) map[string]V {
	out := maps.Clone(defaults)
	maps.Copy(out, m)
	return out
}

// checkDurationTypes rejects non-string values for duration keys. The TOML
// decoder reports those without the key name.
func checkDurationTypes(data []byte) error {
	var raw map[string]any
	if err := toml.Unmarshal(data, &raw); err != nil {
		return describeDecodeError(err)
	}
	for _, key := range [][2]string{{"search", "timeout"}, {"torrent", "seed_time"}} {
		table, ok := raw[key[0]].(map[string]any)
		if !ok {
			continue
		}
		if v, ok := table[key[1]]; ok {
			if _, isString := v.(string); !isString {
				return fmt.Errorf("%s.%s: want a duration string such as \"15s\" or \"48h\", got %v", key[0], key[1], v)
			}
		}
	}
	return nil
}

func describeDecodeError(err error) error {
	var strict *toml.StrictMissingError
	if errors.As(err, &strict) {
		keys := make([]string, 0, len(strict.Errors))
		for i := range strict.Errors {
			row, _ := strict.Errors[i].Position()
			keys = append(keys, fmt.Sprintf("%s (line %d)", strings.Join(strict.Errors[i].Key(), "."), row))
		}
		return fmt.Errorf("unknown key %s", strings.Join(keys, ", "))
	}
	var de *toml.DecodeError
	if errors.As(err, &de) {
		row, _ := de.Position()
		msg := strings.TrimPrefix(de.Error(), "toml: ")
		if key := de.Key(); len(key) > 0 {
			return fmt.Errorf("%s (line %d): %s", strings.Join(key, "."), row, msg)
		}
		return fmt.Errorf("line %d: %s", row, msg)
	}
	return err
}

func applyEnv(cfg *Config) {
	creds := &cfg.Subtitles.OpenSubtitles
	cfg.fileCredentials = *creds
	cfg.fileAPIPassword = cfg.API.Password
	for _, e := range []struct {
		name, key string
		dst       *Secret
	}{
		{EnvOpenSubtitlesAPIKey, "subtitles.opensubtitles.api_key", &creds.APIKey},
		{EnvOpenSubtitlesUsername, "subtitles.opensubtitles.username", &creds.Username},
		{EnvOpenSubtitlesPassword, "subtitles.opensubtitles.password", &creds.Password},
		{EnvAPIPassword, "api.password", &cfg.API.Password},
	} {
		if v, variable := lookupEnv(e.name); v != "" {
			*e.dst = Secret(v)
			if cfg.envKeys == nil {
				cfg.envKeys = map[string]string{}
			}
			cfg.envKeys[e.key] = variable
		}
	}
}

// keysIn returns the dotted key of every table and value in a TOML
// document, lowercased.
func keysIn(data []byte) (map[string]bool, error) {
	var raw map[string]any
	if err := toml.Unmarshal(data, &raw); err != nil {
		return nil, describeDecodeError(err)
	}
	keys := map[string]bool{}
	var walk func(prefix string, table map[string]any)
	walk = func(prefix string, table map[string]any) {
		for k, v := range table {
			key := strings.ToLower(k)
			if prefix != "" {
				key = prefix + "." + key
			}
			keys[key] = true
			if sub, ok := v.(map[string]any); ok {
				walk(key, sub)
			}
		}
	}
	walk("", raw)
	return keys, nil
}

// SetListenFromCommandLine replaces api.listen for this run. Save keeps
// writing the value it replaced.
func (c *Config) SetListenFromCommandLine(addr string) {
	if !c.listenFromFlag {
		c.fileListen = c.API.Listen
	}
	c.API.Listen = addr
	c.listenFromFlag = true
}

// listenForFile returns the api.listen to persist.
func (c *Config) listenForFile() string {
	if c.listenFromFlag {
		return c.fileListen
	}
	return c.API.Listen
}

// normalise expands the download directory and lowercases identifiers.
func (c *Config) normalise() error {
	c.downloadDirRaw = strings.TrimSpace(c.DownloadDir)
	dir, err := ExpandHome(c.downloadDirRaw)
	if err != nil {
		return fmt.Errorf("download_dir: %w", err)
	}
	if dir != "" {
		dir = filepath.Clean(dir)
	}
	c.DownloadDir = dir
	lower := func(s []string) {
		for i := range s {
			s[i] = strings.ToLower(strings.TrimSpace(s[i]))
		}
	}
	lower(c.Quality.Resolutions)
	lower(c.Quality.Music.Formats)
	lower(c.Subtitles.Languages)
	lower(c.Subtitles.Providers)
	lower(c.API.AllowedHosts)
	c.Quality.PreferCodec = strings.ToLower(strings.TrimSpace(c.Quality.PreferCodec))
	c.Search.Kind = SearchKind(strings.ToLower(strings.TrimSpace(string(c.Search.Kind))))
	c.Search.GeneralSites = strings.ToLower(strings.TrimSpace(c.Search.GeneralSites))
	c.Subtitles.HearingImpaired = strings.ToLower(strings.TrimSpace(c.Subtitles.HearingImpaired))
	c.API.Listen = strings.TrimSpace(c.API.Listen)
	c.Quality.Weights.Sources = lowerKeys(c.Quality.Weights.Sources)
	c.Quality.Weights.SizeWindows = lowerKeys(c.Quality.Weights.SizeWindows)
	return nil
}

// credentialsForFile returns the credentials to persist: each one set from
// the environment is replaced by the value the file had.
func (c *Config) credentialsForFile() OpenSubtitles {
	creds := c.Subtitles.OpenSubtitles
	if envValue(EnvOpenSubtitlesAPIKey) == creds.APIKey.Reveal() && creds.APIKey.IsSet() {
		creds.APIKey = c.fileCredentials.APIKey
	}
	if envValue(EnvOpenSubtitlesUsername) == creds.Username.Reveal() && creds.Username.IsSet() {
		creds.Username = c.fileCredentials.Username
	}
	if envValue(EnvOpenSubtitlesPassword) == creds.Password.Reveal() && creds.Password.IsSet() {
		creds.Password = c.fileCredentials.Password
	}
	return creds
}

// apiPasswordForFile returns the API password to persist: one set from the
// environment is replaced by the value the file had.
func (c *Config) apiPasswordForFile() Secret {
	pw := c.API.Password
	if envValue(EnvAPIPassword) == pw.Reveal() && pw.IsSet() {
		return c.fileAPIPassword
	}
	return pw
}

// nonNilStrings returns s, or an empty list for nil, so the file shows the
// key as [].
func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func lowerKeys[V any](m map[string]V) map[string]V {
	out := make(map[string]V, len(m))
	for k, v := range m {
		out[strings.ToLower(strings.TrimSpace(k))] = v
	}
	return out
}

// fileConfig is the subset of Config that Save writes. Scoring weights
// equal to the defaults are left out, so the file keeps only what a user is
// likely to edit. The OpenSubtitles.com credentials and the [api] keys are
// always written, empty when unset, so a user can fill them in.
type fileConfig struct {
	DownloadDir string        `toml:"download_dir"`
	Search      Search        `toml:"search"`
	Quality     fileQuality   `toml:"quality"`
	Torrent     Torrent       `toml:"torrent"`
	Subtitles   fileSubtitles `toml:"subtitles"`
	API         API           `toml:"api"`
}

type fileQuality struct {
	Resolutions []string `toml:"resolutions"`
	PreferCodec string   `toml:"prefer_codec"`
	MaxSizeGB   float64  `toml:"max_size_gb"`
	Music       Music    `toml:"music"`
	Weights     *Weights `toml:"weights,omitempty"`
}

type fileSubtitles struct {
	Languages       []string      `toml:"languages"`
	HearingImpaired string        `toml:"hearing_impaired"`
	SkipIfEmbedded  bool          `toml:"skip_if_embedded"`
	Providers       []string      `toml:"providers"`
	OpenSubtitles   OpenSubtitles `toml:"opensubtitles"`
}

// fileView returns what Save writes for cfg.
func (c *Config) fileView() fileConfig {
	dir := c.DownloadDir
	if c.downloadDirRaw != "" {
		if exp, err := ExpandHome(c.downloadDirRaw); err == nil && filepath.Clean(exp) == c.DownloadDir {
			dir = c.downloadDirRaw
		}
	}
	out := fileConfig{
		DownloadDir: dir,
		Search:      c.Search,
		Quality: fileQuality{
			Resolutions: c.Quality.Resolutions,
			PreferCodec: c.Quality.PreferCodec,
			MaxSizeGB:   c.Quality.MaxSizeGB,
			Music:       Music{Formats: nonNilStrings(c.Quality.Music.Formats)},
		},
		Torrent: c.Torrent,
		Subtitles: fileSubtitles{
			Languages:       c.Subtitles.Languages,
			HearingImpaired: c.Subtitles.HearingImpaired,
			SkipIfEmbedded:  c.Subtitles.SkipIfEmbedded,
			Providers:       c.Subtitles.Providers,
			OpenSubtitles:   c.credentialsForFile(),
		},
		API: API{
			Enabled: c.API.Enabled, Listen: c.listenForFile(), Password: c.apiPasswordForFile(),
			AllowedHosts:            nonNilStrings(c.API.AllowedHosts),
			AllowPrivateTorrentURLs: c.API.AllowPrivateTorrentURLs,
		},
	}
	if w := c.Quality.Weights; !reflect.DeepEqual(w, DefaultWeights()) {
		out.Quality.Weights = &w
	}
	return out
}

// Save writes cfg to path with mode 0600, atomically: a temporary file in
// the same directory is written, synced and renamed over path. The parent
// directory is created with mode 0700 if missing. download_dir is written
// as the file or the defaults gave it, before "~" expansion. Credentials
// that came from environment variables are not written; in their place the
// file keeps its own value, which may be empty. The same holds for the API
// password, and for an api.listen given on the command line. After a
// successful save, the keys written count as coming from the file.
func Save(path string, cfg *Config) (err error) {
	view := cfg.fileView()
	data, err := toml.Marshal(&view)
	if err != nil {
		return fmt.Errorf("encoding config: %w", err)
	}
	written, err := keysIn(data)
	if err != nil {
		return fmt.Errorf("encoding config: %w", err)
	}
	defer func() {
		if err == nil {
			cfg.fileKeys = written
		}
	}()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating config directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.toml")
	if err != nil {
		return fmt.Errorf("saving config: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(tmpName)
		}
	}()
	if err = tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("saving config: %w", err)
	}
	if _, err = tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("saving config: %w", err)
	}
	if err = tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("saving config: %w", err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("saving config: %w", err)
	}
	if err = os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("saving config: %w", err)
	}
	return nil
}
