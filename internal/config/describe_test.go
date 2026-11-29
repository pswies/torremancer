package config

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// configKeys walks Config by its toml tags and returns every key in field
// order. The scoring weights are one key: the report shows them as a whole.
func configKeys(t reflect.Type, prefix string) []string {
	var out []string
	for i := range t.NumField() {
		f := t.Field(i)
		tag, _, _ := strings.Cut(f.Tag.Get("toml"), ",")
		if !f.IsExported() || tag == "" || tag == "-" {
			continue
		}
		key := tag
		if prefix != "" {
			key = prefix + "." + tag
		}
		if f.Type.Kind() == reflect.Struct && f.Type != reflect.TypeFor[Weights]() {
			out = append(out, configKeys(f.Type, key)...)
			continue
		}
		out = append(out, key)
	}
	return out
}

func TestEveryConfigKeyIsDescribed(t *testing.T) {
	want := configKeys(reflect.TypeFor[Config](), "")
	var got []string
	for _, d := range descriptions {
		got = append(got, d.key)
	}
	for _, k := range want {
		if !slices.Contains(got, k) {
			t.Errorf("config key %s has no entry in descriptions", k)
		}
	}
	for _, k := range got {
		if !slices.Contains(want, k) {
			t.Errorf("descriptions lists %s, which is not a config key", k)
		}
	}
	if !t.Failed() && !slices.Equal(got, want) {
		t.Errorf("descriptions are not in config.toml order:\n got %v\nwant %v", got, want)
	}
	if len(want) < 25 {
		t.Errorf("the walk found only %d keys: %v", len(want), want)
	}
}

func TestSecretsAreDescribedAsSetOnly(t *testing.T) {
	secrets := map[string]bool{}
	for _, k := range configKeys(reflect.TypeFor[Config](), "") {
		secrets[k] = false
	}
	var walk func(reflect.Type, string)
	walk = func(t reflect.Type, prefix string) {
		for i := range t.NumField() {
			f := t.Field(i)
			tag, _, _ := strings.Cut(f.Tag.Get("toml"), ",")
			if tag == "" {
				continue
			}
			key := strings.TrimPrefix(prefix+"."+tag, ".")
			switch {
			case f.Type == reflect.TypeFor[Secret]():
				secrets[key] = true
			case f.Type.Kind() == reflect.Struct:
				walk(f.Type, key)
			}
		}
	}
	walk(reflect.TypeFor[Config](), "")

	setHome(t)
	cfg, _, err := Load(writeConfig(t, "[api]\npassword = \"p\"\n[subtitles.opensubtitles]\napi_key = \"k\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range descriptions {
		if secrets[d.key] != (d.isSet != nil) {
			t.Errorf("%s: secret %v, but described with isSet %v", d.key, secrets[d.key], d.isSet != nil)
		}
	}
	for _, s := range Describe(cfg) {
		if s.Secret && (s.Value != nil || s.Set == nil) {
			t.Errorf("%s: a secret carries a value or lacks the set marker", s.Key)
		}
		if !s.Secret && s.Set != nil {
			t.Errorf("%s: a plain setting carries the set marker", s.Key)
		}
	}
}

func settingsByKey(list []Setting) map[string]Setting {
	out := map[string]Setting{}
	for _, s := range list {
		out[s.Key] = s
	}
	return out
}

func TestDescribeOrigins(t *testing.T) {
	setHome(t)
	path := writeConfig(t, `download_dir = "/srv/media"
[search]
kind = "music"
general_sites = "on"
[torrent]
max_active = 5
[quality.music]
formats = []
[quality.weights.sources]
cam = -90
[subtitles.opensubtitles]
api_key = "from-file"
username = "from-file"
[api]
password = "from-file"
allow_private_torrent_urls = true
`)
	t.Setenv(EnvOpenSubtitlesUsername, "from-env")
	t.Setenv(EnvAPIPassword, "from-env")
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.SetListenFromCommandLine("127.0.0.1:43001")
	got := settingsByKey(Describe(cfg))
	for key, want := range map[string]Origin{
		"download_dir":                     OriginFile,
		"torrent.max_active":               OriginFile,
		"torrent.seed_ratio":               OriginDefault,
		"quality.weights":                  OriginFile,
		"quality.resolutions":              OriginDefault,
		"subtitles.opensubtitles.api_key":  OriginFile,
		"subtitles.opensubtitles.username": OriginEnvironment,
		"subtitles.opensubtitles.password": OriginDefault,
		"api.password":                     OriginEnvironment,
		"api.listen":                       OriginCommandLine,
		"api.enabled":                      OriginDefault,
		"search.kind":                      OriginFile,
		"search.general_sites":             OriginFile,
		"quality.music.formats":            OriginFile,
		"api.allow_private_torrent_urls":   OriginFile,
	} {
		if got[key].Origin != want {
			t.Errorf("%s: origin %q, want %q", key, got[key].Origin, want)
		}
	}
	if v := got["download_dir"].Value; v != "/srv/media" {
		t.Errorf("download_dir = %v", v)
	}
	if v := got["api.listen"].Value; v != "127.0.0.1:43001" {
		t.Errorf("api.listen = %v", v)
	}
	if v := got["api.allow_private_torrent_urls"].Value; v != true {
		t.Errorf("api.allow_private_torrent_urls = %v", v)
	}
	if v := got["search.kind"].Value; v != "music" {
		t.Errorf("search.kind = %#v", v)
	}
	if v := got["search.general_sites"].Value; v != "on" {
		t.Errorf("search.general_sites = %#v", v)
	}
	if v, ok := got["quality.music.formats"].Value.([]string); !ok || len(v) != 0 || v == nil {
		t.Errorf("quality.music.formats = %#v, want an empty list", got["quality.music.formats"].Value)
	}
	if v := FormatValue(new(got["quality.music.formats"])); v != "(none)" {
		t.Errorf("formatted quality.music.formats = %q", v)
	}
	if v := got["torrent.max_active"].Value; v != 5 {
		t.Errorf("max_active = %#v", v)
	}
	w := got["quality.weights"]
	if w.Value != WeightsChanged || !slices.Equal(w.Changed, []string{"sources.cam"}) {
		t.Errorf("weights = %v %v", w.Value, w.Changed)
	}
	if s := got["subtitles.opensubtitles.password"]; s.Set == nil || *s.Set {
		t.Errorf("password set = %v", s.Set)
	}
	if s := got["api.password"]; s.Set == nil || !*s.Set {
		t.Errorf("api password set = %v", s.Set)
	}
}

func TestDescribeDefaults(t *testing.T) {
	home := setHome(t)
	cfg, _, err := Load(writeConfig(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	list := Describe(cfg)
	for _, s := range list {
		if s.Origin != OriginDefault {
			t.Errorf("%s: origin %q in an empty file", s.Key, s.Origin)
		}
	}
	got := settingsByKey(list)
	if v := got["download_dir"].Value; v != home+"/Downloads/torremancer" {
		t.Errorf("download_dir is not expanded: %v", v)
	}
	if v := got["quality.weights"]; v.Value != WeightsDefault || v.Changed != nil {
		t.Errorf("weights = %+v", v)
	}
	data, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`{"key":"search.timeout","value":"15s","origin":"default"}`,
		`{"key":"search.show_adult","value":false,"origin":"default"}`,
		`{"key":"search.disabled_indexers","value":[],"origin":"default"}`,
		`{"key":"search.kind","value":"all","origin":"default"}`,
		`{"key":"search.general_sites","value":"","origin":"default"}`,
		`{"key":"quality.music.formats","value":["mp3-320","mp3-v0","flac","mp3"],"origin":"default"}`,
		`{"key":"torrent.listen_port","value":0,"origin":"default"}`,
		`{"key":"api.password","secret":true,"set":false,"origin":"default"}`,
		`{"key":"api.allow_private_torrent_urls","value":false,"origin":"default"}`,
		`{"key":"quality.weights","value":"default","origin":"default"}`,
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("JSON lacks %s:\n%s", want, data)
		}
	}
}

func TestChangedWeights(t *testing.T) {
	w := DefaultWeights()
	if got := ChangedWeights(w); got != nil {
		t.Errorf("defaults changed: %v", got)
	}
	w.Codec = 11
	w.Sources = map[string]float64{}
	for k, v := range DefaultWeights().Sources {
		w.Sources[k] = v
	}
	w.Sources["cam"] = -1
	w.SizeWindows = map[string]SizeWindow{}
	for k, v := range DefaultWeights().SizeWindows {
		w.SizeWindows[k] = v
	}
	w.SizeWindows["1080p"] = SizeWindow{MinGB: 1, MaxGB: 12}
	w.Penalties.Dubbed = 0
	want := []string{"sources.cam", "codec", "size_windows.1080p.max_gb", "penalties.dubbed"}
	if got := ChangedWeights(w); !slices.Equal(got, want) {
		t.Errorf("changed = %v, want %v", got, want)
	}
}

func TestSaveKeepsCommandLineListenOutOfFile(t *testing.T) {
	setHome(t)
	path := writeConfig(t, "[api]\nlisten = \"127.0.0.1:43100\"\n")
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.SetListenFromCommandLine("127.0.0.1:43200")
	cfg.SetListenFromCommandLine("127.0.0.1:43300")
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "listen = '127.0.0.1:43100'") || strings.Contains(string(data), "432") || strings.Contains(string(data), "433") {
		t.Errorf("saved file:\n%s", data)
	}
	if cfg.API.Listen != "127.0.0.1:43300" {
		t.Errorf("listen in effect = %s", cfg.API.Listen)
	}
}

func TestSaveMarksWrittenKeysAsFromFile(t *testing.T) {
	setHome(t)
	path := writeConfig(t, "")
	t.Setenv(EnvAPIPassword, "env-secret")
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Subtitles.Languages = []string{"pl"}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	got := settingsByKey(Describe(cfg))
	for key, want := range map[string]Origin{
		"subtitles.languages": OriginFile,
		"torrent.max_active":  OriginFile,
		"quality.weights":     OriginDefault,
		"api.password":        OriginEnvironment,
	} {
		if got[key].Origin != want {
			t.Errorf("%s: origin %q, want %q", key, got[key].Origin, want)
		}
	}
}

func TestFormatValue(t *testing.T) {
	yes, no := true, false
	for _, tt := range []struct {
		s    Setting
		want string
	}{
		{Setting{Value: "x"}, "x"},
		{Setting{Value: ""}, "(empty)"},
		{Setting{Value: []string{}}, "(none)"},
		{Setting{Value: []string{"en", "pl"}}, "en, pl"},
		{Setting{Value: []any{"en", "pl"}}, "en, pl"},
		{Setting{Value: 3}, "3"},
		{Setting{Value: 1000000.0}, "1000000"},
		{Setting{Value: 0.5}, "0.5"},
		{Setting{Value: true}, "true"},
		{Setting{Secret: true, Set: &yes}, "set"},
		{Setting{Secret: true, Set: &no}, "not set"},
		{Setting{Value: WeightsChanged, Changed: []string{"codec", "sources.cam"}}, "changed: codec, sources.cam"},
	} {
		if got := FormatValue(&tt.s); got != tt.want {
			t.Errorf("FormatValue(%+v) = %q, want %q", tt.s, got, tt.want)
		}
	}
}
