package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	toml "github.com/pelletier/go-toml/v2"
	yaml "go.yaml.in/yaml/v4"
)

func setHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv(EnvOpenSubtitlesAPIKey, "")
	t.Setenv(EnvOpenSubtitlesUsername, "")
	t.Setenv(EnvOpenSubtitlesPassword, "")
	t.Setenv(EnvAPIPassword, "")
	for _, former := range formerEnv {
		t.Setenv(former, "")
	}
	return home
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadMissingFileIsFirstRun(t *testing.T) {
	home := setHome(t)
	cfg, found, err := Load(filepath.Join(t.TempDir(), "absent.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Error("found = true for a missing file")
	}
	want := Default()
	want.DownloadDir = filepath.Join(home, "Downloads", "torremancer")
	want.downloadDirRaw = "~/Downloads/torremancer"
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("config = %+v\nwant %+v", cfg, want)
	}
}

func TestLoadDefaults(t *testing.T) {
	setHome(t)
	cfg, found, err := Load(writeConfig(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Error("found = false for an existing file")
	}
	checks := []struct {
		name      string
		got, want any
	}{
		{"search.timeout", cfg.Search.Timeout.Std(), 15 * time.Second},
		{"search.show_adult", cfg.Search.ShowAdult, false},
		{"search.kind", cfg.Search.Kind, SearchAll},
		{"search.general_sites", cfg.Search.GeneralSites, ""},
		{"quality.resolutions", cfg.Quality.Resolutions, []string{"1080p", "720p", "2160p"}},
		{"quality.music.formats", cfg.Quality.Music.Formats, []string{"mp3-320", "mp3-v0", "flac", "mp3"}},
		{"quality.prefer_codec", cfg.Quality.PreferCodec, "x265"},
		{"quality.max_size_gb", cfg.Quality.MaxSizeGB, 8.0},
		{"torrent.max_active", cfg.Torrent.MaxActive, 3},
		{"torrent.seed_ratio", cfg.Torrent.SeedRatio, 1.0},
		{"torrent.seed_time", cfg.Torrent.SeedTime.Std(), 48 * time.Hour},
		{"torrent.listen_port", cfg.Torrent.ListenPort, 0},
		{"torrent.bind_interface", cfg.Torrent.BindInterface, ""},
		{"subtitles.languages", cfg.Subtitles.Languages, []string{"en"}},
		{"subtitles.hearing_impaired", cfg.Subtitles.HearingImpaired, "avoid"},
		{"subtitles.skip_if_embedded", cfg.Subtitles.SkipIfEmbedded, true},
		{"subtitles.providers", cfg.Subtitles.Providers, []string{"opensubtitles", "opensubtitles-legacy", "gestdown", "yify", "subf2m"}},
		{"quality.weights", cfg.Quality.Weights, DefaultWeights()},
		{"api.enabled", cfg.API.Enabled, false},
		{"api.listen", cfg.API.Listen, "127.0.0.1:42070"},
		{"api.password", cfg.API.Password.Reveal(), ""},
		{"api.allow_private_torrent_urls", cfg.API.AllowPrivateTorrentURLs, false},
	}
	for _, c := range checks {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
}

func TestLoadValues(t *testing.T) {
	home := setHome(t)
	cfg, _, err := Load(writeConfig(t, `
download_dir = "~/media/torrents"

[search]
timeout = "20s"
show_adult = true
disabled_indexers = ["rutor"]
kind = " Music"

[quality]
resolutions = ["2160p", "1080p"]
prefer_codec = "X264"
max_size_gb = 0

[quality.music]
formats = ["FLAC", "mp3-v0"]

[quality.weights]
codec = 3.5

[quality.weights.sources]
webrip = 29

[quality.weights.size_windows]
"1080p" = { min_gb = 2, max_gb = 6 }

[quality.weights.penalties]
dubbed = 0

[torrent]
max_active = 5
seed_ratio = 0
seed_time = "90m"
listen_port = 42069
download_limit_kbps = 1000
upload_limit_kbps = 200
bind_interface = "wg0"

[subtitles]
languages = ["PL", "en", "pt-br"]
hearing_impaired = "prefer"
skip_if_embedded = false
providers = ["gestdown"]

[subtitles.opensubtitles]
api_key = "file-key"
username = "user"
password = "pass"
`))
	if err != nil {
		t.Fatal(err)
	}
	checks := []struct {
		name      string
		got, want any
	}{
		{"download_dir", cfg.DownloadDir, filepath.Join(home, "media", "torrents")},
		{"search.timeout", cfg.Search.Timeout.Std(), 20 * time.Second},
		{"search.show_adult", cfg.Search.ShowAdult, true},
		{"search.disabled_indexers", cfg.Search.DisabledIndexers, []string{"rutor"}},
		{"search.kind", cfg.Search.Kind, SearchMusic},
		{"quality.music.formats", cfg.Quality.Music.Formats, []string{"flac", "mp3-v0"}},
		{"quality.resolutions", cfg.Quality.Resolutions, []string{"2160p", "1080p"}},
		{"quality.prefer_codec", cfg.Quality.PreferCodec, "x264"},
		{"quality.max_size_gb", cfg.Quality.MaxSizeGB, 0.0},
		{"weights.codec", cfg.Quality.Weights.Codec, 3.5},
		{"weights.resolution kept", cfg.Quality.Weights.Resolution, DefaultWeights().Resolution},
		{"weights.sources.webrip", cfg.Quality.Weights.Sources["webrip"], 29.0},
		{"weights.sources.bluray kept", cfg.Quality.Weights.Sources["bluray"], 30.0},
		{"weights.sources count", len(cfg.Quality.Weights.Sources), len(DefaultWeights().Sources)},
		{"weights.size_windows.1080p", cfg.Quality.Weights.SizeWindows["1080p"], SizeWindow{MinGB: 2, MaxGB: 6}},
		{"weights.size_windows.720p kept", cfg.Quality.Weights.SizeWindows["720p"], DefaultWeights().SizeWindows["720p"]},
		{"weights.penalties.dubbed", cfg.Quality.Weights.Penalties.Dubbed, 0.0},
		{"weights.penalties.no_seeders kept", cfg.Quality.Weights.Penalties.NoSeeders, 50.0},
		{"torrent.max_active", cfg.Torrent.MaxActive, 5},
		{"torrent.seed_ratio", cfg.Torrent.SeedRatio, 0.0},
		{"torrent.seed_time", cfg.Torrent.SeedTime.Std(), 90 * time.Minute},
		{"torrent.listen_port", cfg.Torrent.ListenPort, 42069},
		{"torrent.download_limit_kbps", cfg.Torrent.DownloadLimitKbps, 1000},
		{"torrent.upload_limit_kbps", cfg.Torrent.UploadLimitKbps, 200},
		{"torrent.bind_interface", cfg.Torrent.BindInterface, "wg0"},
		{"subtitles.languages", cfg.Subtitles.Languages, []string{"pl", "en", "pt-br"}},
		{"subtitles.hearing_impaired", cfg.Subtitles.HearingImpaired, "prefer"},
		{"subtitles.skip_if_embedded", cfg.Subtitles.SkipIfEmbedded, false},
		{"subtitles.providers", cfg.Subtitles.Providers, []string{"gestdown"}},
		{"opensubtitles.api_key", cfg.Subtitles.OpenSubtitles.APIKey.Reveal(), "file-key"},
		{"opensubtitles.username", cfg.Subtitles.OpenSubtitles.Username.Reveal(), "user"},
		{"opensubtitles.password", cfg.Subtitles.OpenSubtitles.Password.Reveal(), "pass"},
	}
	for _, c := range checks {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
}

func TestDownloadDirExpansion(t *testing.T) {
	home := setHome(t)
	tests := []struct {
		value   string
		want    string
		wantErr bool
	}{
		{"~", home, false},
		{"~/", home, false},
		{"~/a/b/../c", filepath.Join(home, "a", "c"), false},
		{"/srv/torrents/", "/srv/torrents", false},
		{"relative/dir", "", true},
		{"~other/dir", "", true},
		{"", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			cfg, _, err := Load(writeConfig(t, fmt.Sprintf("download_dir = %q\n", tt.value)))
			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "download_dir") {
					t.Fatalf("err = %v, want a download_dir error", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.DownloadDir != tt.want {
				t.Errorf("download_dir = %q, want %q", cfg.DownloadDir, tt.want)
			}
		})
	}
}

func TestEnvOverrides(t *testing.T) {
	tests := []struct {
		name                      string
		file                      string
		env                       map[string]string
		wantKey, wantUser, wantPw string
	}{
		{
			name:    "env only",
			env:     map[string]string{EnvOpenSubtitlesAPIKey: "env-key", EnvOpenSubtitlesUsername: "env-user", EnvOpenSubtitlesPassword: "env-pw"},
			wantKey: "env-key", wantUser: "env-user", wantPw: "env-pw",
		},
		{
			name:    "env beats file",
			file:    "[subtitles.opensubtitles]\napi_key = \"file-key\"\nusername = \"file-user\"\n",
			env:     map[string]string{EnvOpenSubtitlesAPIKey: "env-key"},
			wantKey: "env-key", wantUser: "file-user",
		},
		{
			name:    "empty env keeps file",
			file:    "[subtitles.opensubtitles]\napi_key = \"file-key\"\n",
			env:     map[string]string{EnvOpenSubtitlesAPIKey: ""},
			wantKey: "file-key",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setHome(t)
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			cfg, _, err := Load(writeConfig(t, tt.file))
			if err != nil {
				t.Fatal(err)
			}
			got := cfg.Subtitles.OpenSubtitles
			if got.APIKey.Reveal() != tt.wantKey || got.Username.Reveal() != tt.wantUser || got.Password.Reveal() != tt.wantPw {
				t.Errorf("credentials = %q %q %q, want %q %q %q",
					got.APIKey.Reveal(), got.Username.Reveal(), got.Password.Reveal(), tt.wantKey, tt.wantUser, tt.wantPw)
			}
		})
	}
}

func TestLoadErrors(t *testing.T) {
	tests := []struct {
		name string
		file string
		want []string
	}{
		{"unknown top-level key", "colour = \"red\"\n", []string{"unknown key colour", "line 1"}},
		{"unknown nested key", "[search]\ntimeout = \"10s\"\nshow_adults = true\n", []string{"unknown key search.show_adults", "line 3"}},
		{"unknown table", "[subtitle]\nlanguages = [\"en\"]\n", []string{"unknown key subtitle"}},
		{"unknown weights key", "[quality.weights.penalties]\nugly = 3\n", []string{"quality.weights.penalties.ugly"}},
		{"syntax error", "download_dir = \n", []string{"line 1"}},
		{"wrong type", "[torrent]\nmax_active = \"three\"\n", []string{"torrent.max_active", "line 2"}},
		{"bad duration string", "[search]\ntimeout = \"soon\"\n", []string{"search.timeout", "invalid duration"}},
		{"duration without unit", "[torrent]\nseed_time = 48\n", []string{"torrent.seed_time", "duration string"}},
		{"zero timeout", "[search]\ntimeout = \"0s\"\n", []string{"search.timeout"}},
		{"unknown search kind", "[search]\nkind = \"films\"\n", []string{"search.kind", `"films"`, "all, video, music"}},
		{"empty search kind", "[search]\nkind = \"\"\n", []string{"search.kind", "all, video, music"}},
		{"unknown general sites", "[search]\ngeneral_sites = \"yes\"\n", []string{"search.general_sites", `"yes"`, `"on", "off" or empty`}},
		{"general sites not a string", "[search]\ngeneral_sites = true\n", []string{"search.general_sites"}},
		{"unknown music format", "[quality.music]\nformats = [\"mp3@320\"]\n", []string{"quality.music.formats", "mp3@320", "flac, alac, ape, wav, mp3-320, mp3-v0, mp3, aac, ogg, opus"}},
		{"duplicate music format", "[quality.music]\nformats = [\"flac\", \"FLAC\"]\n", []string{"quality.music.formats", "twice"}},
		{"huge timeout", "[search]\ntimeout = \"1h\"\n", []string{"search.timeout"}},
		{"empty resolutions", "[quality]\nresolutions = []\n", []string{"quality.resolutions", "at least one"}},
		{"unknown resolution", "[quality]\nresolutions = [\"1080i\"]\n", []string{"quality.resolutions", "1080i"}},
		{"duplicate resolution", "[quality]\nresolutions = [\"720p\", \"720P\"]\n", []string{"quality.resolutions", "twice"}},
		{"unknown codec", "[quality]\nprefer_codec = \"mpeg2\"\n", []string{"quality.prefer_codec", "mpeg2"}},
		{"negative max size", "[quality]\nmax_size_gb = -1\n", []string{"quality.max_size_gb"}},
		{"unknown source weight", "[quality.weights.sources]\nvhs = 5\n", []string{"quality.weights.sources.vhs"}},
		{"negative penalty", "[quality.weights.penalties]\nsuspicious = -5\n", []string{"quality.weights.penalties.suspicious"}},
		{"inverted size window", "[quality.weights.size_windows]\n\"720p\" = {min_gb = 5, max_gb = 1}\n", []string{"quality.weights.size_windows.720p"}},
		{"size window bad resolution", "[quality.weights.size_windows]\n\"4k\" = {min_gb = 5, max_gb = 10}\n", []string{"quality.weights.size_windows.4k"}},
		{"zero max active", "[torrent]\nmax_active = 0\n", []string{"torrent.max_active"}},
		{"negative ratio", "[torrent]\nseed_ratio = -0.5\n", []string{"torrent.seed_ratio"}},
		{"negative seed time", "[torrent]\nseed_time = \"-1h\"\n", []string{"torrent.seed_time"}},
		{"port out of range", "[torrent]\nlisten_port = 70000\n", []string{"torrent.listen_port"}},
		{"negative limit", "[torrent]\nupload_limit_kbps = -1\n", []string{"torrent.upload_limit_kbps"}},
		{"bad language", "[subtitles]\nlanguages = [\"english\"]\n", []string{"subtitles.languages", "english"}},
		{"duplicate language", "[subtitles]\nlanguages = [\"en\", \"EN\"]\n", []string{"subtitles.languages", "twice"}},
		{"bad hearing impaired", "[subtitles]\nhearing_impaired = \"sometimes\"\n", []string{"subtitles.hearing_impaired"}},
		{"unknown provider", "[subtitles]\nproviders = [\"addic7ed\"]\n", []string{"subtitles.providers", "addic7ed"}},
		{"api listen without port", "[api]\nlisten = \"127.0.0.1\"\n", []string{"api.listen", "host:port"}},
		{"api listen host name", "[api]\nlisten = \"example.org:42070\"\n", []string{"api.listen", "IP address or localhost"}},
		{"api listen port zero", "[api]\nlisten = \"127.0.0.1:0\"\n", []string{"api.listen", "between 1 and 65535"}},
		{"api listen port too big", "[api]\nlisten = \"[::1]:70000\"\n", []string{"api.listen", "between 1 and 65535"}},
		{"api unknown key", "[api]\nport = 1\n", []string{"unknown key api.port"}},
		{"api private torrent URLs not a boolean", "[api]\nallow_private_torrent_urls = \"yes\"\n", []string{"api.allow_private_torrent_urls"}},
		{
			"several problems reported together",
			"[torrent]\nmax_active = 0\nlisten_port = -1\n",
			[]string{"torrent.max_active", "torrent.listen_port"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setHome(t)
			path := writeConfig(t, tt.file)
			cfg, found, err := Load(path)
			if err == nil {
				t.Fatalf("Load succeeded: %+v", cfg)
			}
			if !found {
				t.Error("found = false for an existing invalid file")
			}
			msg := err.Error()
			for _, w := range append(tt.want, path) {
				if !strings.Contains(msg, w) {
					t.Errorf("error %q does not mention %q", msg, w)
				}
			}
		})
	}
}

func TestSave(t *testing.T) {
	setHome(t)
	dir := filepath.Join(t.TempDir(), "nested", "torremancer")
	path := filepath.Join(dir, "config.toml")

	cfg := Default()
	cfg.DownloadDir = "/srv/torrents"
	cfg.Subtitles.Languages = []string{"pl", "en"}
	cfg.Subtitles.OpenSubtitles.APIKey = "saved-key"
	cfg.Quality.Weights.Sources["webrip"] = 25
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("config mode = %o, want 600", perm)
		}
		dirInfo, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if perm := dirInfo.Mode().Perm(); perm != 0o700 {
			t.Errorf("config dir mode = %o, want 700", perm)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("directory holds %d entries, want only config.toml", len(entries))
	}

	loaded, found, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Error("saved file not found")
	}
	loaded.fileCredentials = OpenSubtitles{}
	loaded.downloadDirRaw = ""
	if !reflect.DeepEqual(loaded, cfg) {
		t.Errorf("round trip differs:\n got %+v\nwant %+v", loaded, cfg)
	}

	// Saving over an existing file replaces it and keeps the mode.
	cfg.Torrent.MaxActive = 7
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, _, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Torrent.MaxActive != 7 {
		t.Errorf("max_active = %d after overwrite, want 7", loaded.Torrent.MaxActive)
	}
}

func TestEmptyLanguagesAreValid(t *testing.T) {
	setHome(t)
	cfg, _, err := Load(writeConfig(t, "[subtitles]\nlanguages = []\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Subtitles.Languages) != 0 {
		t.Errorf("languages = %q", cfg.Subtitles.Languages)
	}
	if err := ValidateLanguages(nil); err == nil || !strings.Contains(err.Error(), "at least one") {
		t.Errorf("ValidateLanguages(nil) = %v", err)
	}
}

func TestAPIValues(t *testing.T) {
	setHome(t)
	cfg, _, err := Load(writeConfig(t, "[api]\nenabled = true\nlisten = \" [::1]:4000 \"\npassword = \"file-pw\"\nallow_private_torrent_urls = true\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.API.Enabled || cfg.API.Listen != "[::1]:4000" || cfg.API.Password.Reveal() != "file-pw" || !cfg.API.AllowPrivateTorrentURLs {
		t.Errorf("api = %+v", cfg.API)
	}
	t.Setenv(EnvAPIPassword, "env-pw")
	cfg, _, err = Load(writeConfig(t, "[api]\npassword = \"file-pw\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.API.Password.Reveal() != "env-pw" {
		t.Errorf("password = %q, want the environment's", cfg.API.Password.Reveal())
	}
}

func TestListenChecks(t *testing.T) {
	for addr, loopback := range map[string]bool{
		"127.0.0.1:42070": true, "localhost:1": true, "[::1]:80": true, "127.5.0.1:9": true,
		"0.0.0.0:42070": false, "[::]:42070": false, "192.168.1.5:42070": false,
	} {
		if err := ValidateListen(addr); err != nil {
			t.Errorf("ValidateListen(%q) = %v", addr, err)
		}
		if got := IsLoopbackListen(addr); got != loopback {
			t.Errorf("IsLoopbackListen(%q) = %v, want %v", addr, got, loopback)
		}
	}
	for _, addr := range []string{"", "42070", ":42070", "host.example:1", "[fe80::1%en0]:1", "127.0.0.1:x"} {
		if err := ValidateListen(addr); err == nil {
			t.Errorf("ValidateListen(%q) accepted", addr)
		}
	}
}

func TestSaveKeepsAPIPasswordFromEnvironmentOutOfFile(t *testing.T) {
	setHome(t)
	path := writeConfig(t, "[api]\npassword = \"file-pw\"\n")
	t.Setenv(EnvAPIPassword, "env-only-pw")
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("env-only-pw")) || !bytes.Contains(data, []byte("password = 'file-pw'")) {
		t.Errorf("saved file:\n%s", data)
	}
}

func TestSaveKeepsEnvironmentSecretsOutOfFile(t *testing.T) {
	setHome(t)
	path := writeConfig(t, "[subtitles.opensubtitles]\nusername = \"file-user\"\n")
	t.Setenv(EnvOpenSubtitlesAPIKey, "env-only-key")
	t.Setenv(EnvOpenSubtitlesUsername, "env-user")
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Subtitles.OpenSubtitles.Password = "typed-in-dialog"
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, leaked := range []string{"env-only-key", "env-user"} {
		if bytes.Contains(data, []byte(leaked)) {
			t.Errorf("saved file contains environment value %q", leaked)
		}
	}
	for _, kept := range []string{"file-user", "typed-in-dialog"} {
		if !bytes.Contains(data, []byte(kept)) {
			t.Errorf("saved file lacks %q:\n%s", kept, data)
		}
	}
}

func TestSecretRedaction(t *testing.T) {
	const value = "sk-very-secret-value"
	cfg := Default()
	cfg.Subtitles.OpenSubtitles = OpenSubtitles{APIKey: value, Username: value, Password: value}
	s := Secret(value)

	var textLog, jsonLog bytes.Buffer
	slog.New(slog.NewTextHandler(&textLog, nil)).Info("msg", "key", s, "cfg", cfg, "creds", cfg.Subtitles.OpenSubtitles)
	slog.New(slog.NewJSONHandler(&jsonLog, nil)).Info("msg", "key", s, "cfg", cfg, "creds", cfg.Subtitles.OpenSubtitles)
	jsonOut, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	yamlOut, err := yaml.Marshal(cfg.Subtitles.OpenSubtitles)
	if err != nil {
		t.Fatal(err)
	}

	outputs := map[string]string{
		"%v":           fmt.Sprintf("%v", s), //nolint:gocritic // exercises fmt's handling of Secret
		"%s":           fmt.Sprintf("%s", s), //nolint:gocritic,staticcheck // exercises fmt's handling of Secret
		"%q":           fmt.Sprintf("%q", s),
		"%x":           fmt.Sprintf("%x", s),
		"%#v":          fmt.Sprintf("%#v", s),
		"%+v config":   fmt.Sprintf("%+v", cfg),
		"%#v config":   fmt.Sprintf("%#v", cfg.Subtitles),
		"Sprint":       fmt.Sprint(s), //nolint:gocritic // exercises fmt's handling of Secret
		"slog text":    textLog.String(),
		"slog json":    jsonLog.String(),
		"json.Marshal": string(jsonOut),
		"yaml.Marshal": string(yamlOut),
	}
	for name, out := range outputs {
		if strings.Contains(out, value) {
			t.Errorf("%s leaks the secret: %s", name, out)
		}
		if name != "%x" && !strings.Contains(out, "[redacted]") {
			t.Errorf("%s does not show [redacted]: %s", name, out)
		}
	}

	if Secret("").String() != "" {
		t.Error("empty secret should print as empty")
	}
	if s.Reveal() != value {
		t.Error("Reveal does not return the value")
	}

	// TOML still carries the real value both ways.
	encoded, err := toml.Marshal(cfg.Subtitles.OpenSubtitles)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), value) {
		t.Errorf("TOML encoding lost the value: %s", encoded)
	}
	var decoded OpenSubtitles
	if err := toml.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.APIKey.Reveal() != value {
		t.Errorf("TOML decoding = %q", decoded.APIKey.Reveal())
	}
}

func TestPaths(t *testing.T) {
	tests := []struct {
		name       string
		xdgConfig  string
		xdgData    string
		configFlag string
		wantConfig string
		wantData   string
	}{
		{"defaults", "", "", "", "{home}/.config/torremancer/config.toml", "{home}/.local/share/torremancer"},
		{"xdg set", "/xdg/config", "/xdg/data", "", "/xdg/config/torremancer/config.toml", "/xdg/data/torremancer"},
		{"relative xdg ignored", "rel/config", "rel/data", "", "{home}/.config/torremancer/config.toml", "{home}/.local/share/torremancer"},
		{"config flag", "/xdg/config", "", "/etc/ta/custom.toml", "/etc/ta/custom.toml", "{home}/.local/share/torremancer"},
		{"config flag with tilde", "", "", "~/ta.toml", "{home}/ta.toml", "{home}/.local/share/torremancer"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := setHome(t)
			t.Setenv("XDG_CONFIG_HOME", tt.xdgConfig)
			t.Setenv("XDG_DATA_HOME", tt.xdgData)
			p, err := DefaultPaths(tt.configFlag)
			if err != nil {
				t.Fatal(err)
			}
			sub := func(s string) string { return filepath.FromSlash(strings.ReplaceAll(s, "{home}", home)) }
			if p.ConfigFile != sub(tt.wantConfig) {
				t.Errorf("ConfigFile = %q, want %q", p.ConfigFile, sub(tt.wantConfig))
			}
			if p.DataDir != sub(tt.wantData) {
				t.Errorf("DataDir = %q, want %q", p.DataDir, sub(tt.wantData))
			}
			if p.IndexersDir != filepath.Join(filepath.Dir(p.ConfigFile), "indexers") {
				t.Errorf("IndexersDir = %q", p.IndexersDir)
			}
			if p.TitlesDir != filepath.Join(filepath.Dir(p.ConfigFile), "titles") {
				t.Errorf("TitlesDir = %q", p.TitlesDir)
			}
			if p.TitlesCacheFile != filepath.Join(p.DataDir, "titles-cache.json") {
				t.Errorf("TitlesCacheFile = %q", p.TitlesCacheFile)
			}
			if p.StateFile != filepath.Join(p.DataDir, "state.json") || p.LogFile != filepath.Join(p.DataDir, "torremancer.log") {
				t.Errorf("paths = %+v", p)
			}
		})
	}
}

func TestValidateLanguages(t *testing.T) {
	tests := []struct {
		langs []string
		want  string // substring of the error; empty for valid
	}{
		{[]string{"en"}, ""},
		{[]string{"en", "pt-br"}, ""},
		{nil, "at least one"},
		{[]string{"english"}, `invalid language "english"`},
		{[]string{"EN"}, `invalid language "EN"`},
		{[]string{"en", "en"}, "listed twice"},
	}
	for _, tt := range tests {
		err := ValidateLanguages(tt.langs)
		switch {
		case tt.want == "" && err != nil:
			t.Errorf("ValidateLanguages(%q) = %v, want nil", tt.langs, err)
		case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
			t.Errorf("ValidateLanguages(%q) = %v, want error containing %q", tt.langs, err, tt.want)
		}
	}
}

func TestGeneralSitesValues(t *testing.T) {
	setHome(t)
	for _, tt := range []struct {
		file, want  string
		on, decided bool
	}{
		{"", "", false, false},
		{"[search]\ngeneral_sites = \"\"\n", "", false, false},
		{"[search]\ngeneral_sites = \"on\"\n", GeneralSitesOn, true, true},
		{"[search]\ngeneral_sites = \" OFF\"\n", GeneralSitesOff, false, true},
	} {
		cfg, _, err := Load(writeConfig(t, tt.file))
		if err != nil {
			t.Errorf("%q: %v", tt.file, err)
			continue
		}
		s := cfg.Search
		if s.GeneralSites != tt.want || s.GeneralSitesEnabled() != tt.on || s.GeneralSitesDecided() != tt.decided {
			t.Errorf("%q: general_sites %q, enabled %v, decided %v", tt.file, s.GeneralSites, s.GeneralSitesEnabled(), s.GeneralSitesDecided())
		}
	}
}

func TestSaveWritesCompactFile(t *testing.T) {
	home := setHome(t)
	path := filepath.Join(t.TempDir(), "config.toml")
	// A first run: no file, defaults loaded and normalised.
	cfg, found, err := Load(path)
	if err != nil || found {
		t.Fatalf("Load = %v, found %v", err, found)
	}
	cfg.Subtitles.Languages = []string{"en", "pl"}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"download_dir = '~/Downloads/torremancer'", "[search]", "timeout = '15s'", "[quality]",
		"[torrent]", "seed_time = '48h'", "[subtitles]", "languages = ['en', 'pl']",
		"kind = 'all'", "general_sites = ''", "[quality.music]\nformats = ['mp3-320', 'mp3-v0', 'flac', 'mp3']\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("saved file lacks %q:\n%s", want, text)
		}
	}
	if !strings.Contains(text, emptyCredentialsSection) {
		t.Errorf("saved file lacks the empty credentials section:\n%s", text)
	}
	if !strings.Contains(text, defaultAPISection) || !strings.Contains(text, "\nallow_private_torrent_urls = false\n") {
		t.Errorf("saved file lacks the [api] section:\n%s", text)
	}
	for _, unwanted := range []string{"[quality.weights", home} {
		if strings.Contains(text, unwanted) {
			t.Errorf("saved file contains %q:\n%s", unwanted, text)
		}
	}
	// Loading the compact file gives the defaults for what it omits.
	loaded, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded.Quality.Weights, DefaultWeights()) {
		t.Errorf("weights after reload = %+v", loaded.Quality.Weights)
	}
	if loaded.DownloadDir != filepath.Join(home, "Downloads", "torremancer") {
		t.Errorf("download_dir after reload = %q", loaded.DownloadDir)
	}

	// Customised weights and set credentials are written.
	loaded.Quality.Weights.Codec = 3
	loaded.Subtitles.OpenSubtitles.APIKey = "k"
	if err := Save(path, loaded); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(path)
	if !strings.Contains(string(data), "[quality.weights]") ||
		!strings.Contains(string(data), "[subtitles.opensubtitles]\napi_key = 'k'\nusername = ''\npassword = ''\n") {
		t.Errorf("customised file:\n%s", data)
	}
}

const defaultAPISection = "[api]\nenabled = false\nlisten = '127.0.0.1:42070'\npassword = ''\n"

const emptyCredentialsSection = "[subtitles.opensubtitles]\napi_key = ''\nusername = ''\npassword = ''\n"

func TestEmptyCredentialsLoadLikeMissingOnes(t *testing.T) {
	setHome(t)
	withEmpty, _, err := Load(writeConfig(t, emptyCredentialsSection))
	if err != nil {
		t.Fatal(err)
	}
	without, _, err := Load(writeConfig(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	// Only the values are compared; the keys present in each file differ.
	withEmpty.fileKeys, without.fileKeys = nil, nil
	if !reflect.DeepEqual(withEmpty, without) {
		t.Errorf("empty credentials load differently:\n got %+v\nwant %+v", withEmpty, without)
	}
}

func TestSaveWritesEnvironmentCredentialsEmpty(t *testing.T) {
	setHome(t)
	path := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv(EnvOpenSubtitlesAPIKey, "env-key")
	t.Setenv(EnvOpenSubtitlesUsername, "env-user")
	t.Setenv(EnvOpenSubtitlesPassword, "env-pw")
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), emptyCredentialsSection) {
		t.Errorf("saved file lacks the empty credentials section:\n%s", data)
	}
}

func TestDurationString(t *testing.T) {
	for d, want := range map[time.Duration]string{
		48 * time.Hour: "48h", 15 * time.Second: "15s", 90 * time.Second: "1m30s",
		time.Hour + 30*time.Second: "1h0m30s", 2*time.Hour + 5*time.Minute: "2h5m", 0: "0s", 1500 * time.Millisecond: "1.5s",
	} {
		if got := Duration(d).String(); got != want {
			t.Errorf("Duration(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestAllowedHosts(t *testing.T) {
	setHome(t)
	cfg, _, err := Load(writeConfig(t, "[api]\nallowed_hosts = [\" Host.Docker.Internal \", \"nas.local\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg.API.AllowedHosts, []string{"host.docker.internal", "nas.local"}) {
		t.Errorf("allowed_hosts = %q", cfg.API.AllowedHosts)
	}
	cfg, _, err = Load(writeConfig(t, ""))
	if err != nil || cfg.API.AllowedHosts == nil || len(cfg.API.AllowedHosts) != 0 {
		t.Errorf("default allowed_hosts = %#v, %v", cfg.API.AllowedHosts, err)
	}

	for _, bad := range []string{
		"http://host.docker.internal", "host.docker.internal:42070", "host.docker.internal/mcp",
		"*.docker.internal", "*", "", "-bad.example", "bad-.example", "a..b", "[::1]", "::1", "host name", "user@host",
	} {
		file := fmt.Sprintf("[api]\nallowed_hosts = [%q]\n", bad)
		if _, _, err := Load(writeConfig(t, file)); err == nil || !strings.Contains(err.Error(), "api.allowed_hosts") {
			t.Errorf("allowed_hosts %q: %v", bad, err)
		}
	}
	if _, _, err := Load(writeConfig(t, "[api]\nallowed_hosts = [\"nas\", \"NAS\"]\n")); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("duplicate allowed host: %v", err)
	}
	for _, good := range []string{"host.docker.internal", "nas", "192.168.1.5", "my-box.lan"} {
		if err := ValidateHostName(good); err != nil {
			t.Errorf("ValidateHostName(%q) = %v", good, err)
		}
	}
}

func TestSaveWritesAllowedHosts(t *testing.T) {
	setHome(t)
	path := writeConfig(t, "")
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), defaultAPISection+"allowed_hosts = []\nallow_private_torrent_urls = false\n") {
		t.Errorf("saved file lacks an empty allowed_hosts:\n%s", data)
	}
	cfg.API.AllowedHosts = []string{"host.docker.internal"}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, _, err := Load(path)
	if err != nil || !reflect.DeepEqual(loaded.API.AllowedHosts, []string{"host.docker.internal"}) {
		t.Errorf("allowed_hosts after reload = %q, %v", loaded.API.AllowedHosts, err)
	}
}

func TestSearchKinds(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want SearchKind
		ok   bool
	}{
		{"all", SearchAll, true},
		{" Video ", SearchVideo, true},
		{"MUSIC", SearchMusic, true},
		{"", "", false},
		{"films", "films", false},
	} {
		got, ok := ParseSearchKind(tt.in)
		if got != tt.want || ok != tt.ok {
			t.Errorf("ParseSearchKind(%q) = %q, %v; want %q, %v", tt.in, got, ok, tt.want, tt.ok)
		}
	}
	for k, want := range map[SearchKind]SearchKind{
		SearchAll: SearchVideo, SearchVideo: SearchMusic, SearchMusic: SearchAll, "": SearchAll,
	} {
		if got := k.Next(); got != want {
			t.Errorf("%q.Next() = %q, want %q", k, got, want)
		}
	}
}

func TestFormerEnvironmentNames(t *testing.T) {
	setHome(t)
	path := writeConfig(t, "[api]\npassword = \"file-pw\"\n")
	t.Setenv("TORRENT_AGENT_API_PASSWORD", "former-pw")
	t.Setenv("TORRENT_AGENT_OPENSUBTITLES_API_KEY", "former-key")
	t.Setenv("TORRENT_AGENT_OPENSUBTITLES_USERNAME", "former-user")
	t.Setenv(EnvOpenSubtitlesUsername, "current-user")
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.API.Password.Reveal(); got != "former-pw" {
		t.Errorf("api.password = %q, want the former variable's", got)
	}
	creds := cfg.Subtitles.OpenSubtitles
	if creds.APIKey.Reveal() != "former-key" || creds.Username.Reveal() != "current-user" {
		t.Errorf("credentials = %q, %q; the current name wins over the former one", creds.APIKey.Reveal(), creds.Username.Reveal())
	}
	got := settingsByKey(Describe(cfg))
	for key, want := range map[string]string{
		"api.password":                     "TORRENT_AGENT_API_PASSWORD",
		"subtitles.opensubtitles.api_key":  "TORRENT_AGENT_OPENSUBTITLES_API_KEY",
		"subtitles.opensubtitles.username": EnvOpenSubtitlesUsername,
		"subtitles.opensubtitles.password": "",
	} {
		s := got[key]
		wantOrigin := OriginEnvironment
		if want == "" {
			wantOrigin = OriginDefault
		}
		if s.Origin != wantOrigin || s.Variable != want {
			t.Errorf("%s: origin %q, variable %q; want %q, %q", key, s.Origin, s.Variable, wantOrigin, want)
		}
	}

	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"former-pw", "former-key", "current-user"} {
		if strings.Contains(string(data), secret) {
			t.Errorf("Save wrote %q from the environment into the file:\n%s", secret, data)
		}
	}
	if !strings.Contains(string(data), "file-pw") {
		t.Errorf("Save lost the file's password:\n%s", data)
	}
}
