package config

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Origin tells where the value in effect of a setting comes from.
type Origin string

// Origins of a setting, from the weakest to the strongest.
const (
	OriginDefault     Origin = "default"
	OriginFile        Origin = "config file"
	OriginEnvironment Origin = "environment"
	OriginCommandLine Origin = "command line"
)

// Setting is one key of config.toml with its value in effect and where that
// value comes from. A secret carries only whether it is set: Describe reads
// a secret through a function that returns a bool, so its value never
// reaches a Setting.
type Setting struct {
	// Key is the dotted key, such as "torrent.max_active".
	Key string `json:"key"`
	// Value is a string, number, boolean or list of strings; nil for a
	// secret.
	Value any `json:"value,omitempty"`
	// Secret marks api.password and the OpenSubtitles.com credentials.
	Secret bool `json:"secret,omitempty"`
	// Set tells, for a secret only, whether it has a value.
	Set *bool `json:"set,omitempty"`
	// Changed lists, for quality.weights only, the weights that differ
	// from the defaults, as keys below quality.weights.
	Changed []string `json:"changed,omitempty"`
	Origin  Origin   `json:"origin"`
	// Variable names the environment variable the value comes from, for
	// OriginEnvironment only.
	Variable string `json:"variable,omitempty"`
}

// Values of the quality.weights setting.
const (
	WeightsDefault = "default"
	WeightsChanged = "changed"
)

// described is one row of the table Describe follows: a key and how to read
// its value, or for a secret, whether it is set.
type described struct {
	key   string
	value func(*Config) any
	isSet func(*Config) bool
}

func strs(s []string) []string { return slices.Clone(nonNilStrings(s)) }

// descriptions lists every key of config.toml in the order of the file.
// A test walks Config and fails on a key missing here.
var descriptions = []described{
	{key: "download_dir", value: func(c *Config) any { return c.DownloadDir }},

	{key: "search.timeout", value: func(c *Config) any { return c.Search.Timeout.String() }},
	{key: "search.show_adult", value: func(c *Config) any { return c.Search.ShowAdult }},
	{key: "search.disabled_indexers", value: func(c *Config) any { return strs(c.Search.DisabledIndexers) }},
	{key: "search.kind", value: func(c *Config) any { return string(c.Search.Kind) }},
	{key: "search.general_sites", value: func(c *Config) any { return c.Search.GeneralSites }},

	{key: "quality.resolutions", value: func(c *Config) any { return strs(c.Quality.Resolutions) }},
	{key: "quality.prefer_codec", value: func(c *Config) any { return c.Quality.PreferCodec }},
	{key: "quality.max_size_gb", value: func(c *Config) any { return c.Quality.MaxSizeGB }},
	{key: "quality.weights"},
	{key: "quality.music.formats", value: func(c *Config) any { return strs(c.Quality.Music.Formats) }},

	{key: "torrent.max_active", value: func(c *Config) any { return c.Torrent.MaxActive }},
	{key: "torrent.seed_ratio", value: func(c *Config) any { return c.Torrent.SeedRatio }},
	{key: "torrent.seed_time", value: func(c *Config) any { return c.Torrent.SeedTime.String() }},
	{key: "torrent.listen_port", value: func(c *Config) any { return c.Torrent.ListenPort }},
	{key: "torrent.download_limit_kbps", value: func(c *Config) any { return c.Torrent.DownloadLimitKbps }},
	{key: "torrent.upload_limit_kbps", value: func(c *Config) any { return c.Torrent.UploadLimitKbps }},
	{key: "torrent.bind_interface", value: func(c *Config) any { return c.Torrent.BindInterface }},

	{key: "subtitles.languages", value: func(c *Config) any { return strs(c.Subtitles.Languages) }},
	{key: "subtitles.hearing_impaired", value: func(c *Config) any { return c.Subtitles.HearingImpaired }},
	{key: "subtitles.skip_if_embedded", value: func(c *Config) any { return c.Subtitles.SkipIfEmbedded }},
	{key: "subtitles.providers", value: func(c *Config) any { return strs(c.Subtitles.Providers) }},
	{key: "subtitles.opensubtitles.api_key", isSet: func(c *Config) bool { return c.Subtitles.OpenSubtitles.APIKey.IsSet() }},
	{key: "subtitles.opensubtitles.username", isSet: func(c *Config) bool { return c.Subtitles.OpenSubtitles.Username.IsSet() }},
	{key: "subtitles.opensubtitles.password", isSet: func(c *Config) bool { return c.Subtitles.OpenSubtitles.Password.IsSet() }},

	{key: "api.enabled", value: func(c *Config) any { return c.API.Enabled }},
	{key: "api.listen", value: func(c *Config) any { return c.API.Listen }},
	{key: "api.password", isSet: func(c *Config) bool { return c.API.Password.IsSet() }},
	{key: "api.allowed_hosts", value: func(c *Config) any { return strs(c.API.AllowedHosts) }},
	{key: "api.allow_private_torrent_urls", value: func(c *Config) any { return c.API.AllowPrivateTorrentURLs }},
}

// Describe returns every setting in effect in config.toml order, with its
// origin. Secrets appear only as set or not set; the scoring weights appear
// as WeightsDefault or WeightsChanged, with the changed keys.
func Describe(c *Config) []Setting {
	out := make([]Setting, 0, len(descriptions))
	for _, d := range descriptions {
		s := Setting{Key: d.key, Origin: c.origin(d.key), Variable: c.envKeys[d.key]}
		switch {
		case d.isSet != nil:
			set := d.isSet(c)
			s.Secret, s.Set = true, &set
		case d.key == "quality.weights":
			s.Value = WeightsDefault
			if s.Changed = ChangedWeights(c.Quality.Weights); len(s.Changed) > 0 {
				s.Value = WeightsChanged
			}
		default:
			s.Value = d.value(c)
		}
		out = append(out, s)
	}
	return out
}

func (c *Config) origin(key string) Origin {
	switch {
	case key == "api.listen" && c.listenFromFlag:
		return OriginCommandLine
	case c.envKeys[key] != "":
		return OriginEnvironment
	case c.fileKeys[key]:
		return OriginFile
	}
	return OriginDefault
}

// ChangedWeights lists the weights in w that differ from DefaultWeights, as
// keys below quality.weights such as "codec", "sources.cam" or
// "size_windows.1080p.max_gb", in file order with map keys sorted.
func ChangedWeights(w Weights) []string {
	var out []string
	diffValues("", reflect.ValueOf(w), reflect.ValueOf(DefaultWeights()), &out)
	return out
}

func diffValues(prefix string, got, def reflect.Value, out *[]string) {
	join := func(k string) string {
		if prefix == "" {
			return k
		}
		return prefix + "." + k
	}
	switch got.Kind() {
	case reflect.Struct:
		for i := range got.NumField() {
			tag, _, _ := strings.Cut(got.Type().Field(i).Tag.Get("toml"), ",")
			diffValues(join(tag), got.Field(i), def.Field(i), out)
		}
	case reflect.Map:
		keys := map[string]bool{}
		for _, m := range []reflect.Value{got, def} {
			for _, k := range m.MapKeys() {
				keys[k.String()] = true
			}
		}
		for _, k := range slices.Sorted(maps.Keys(keys)) {
			g, d := got.MapIndex(reflect.ValueOf(k)), def.MapIndex(reflect.ValueOf(k))
			switch {
			case !g.IsValid() || !d.IsValid():
				*out = append(*out, join(k))
			default:
				diffValues(join(k), g, d, out)
			}
		}
	default:
		if !got.Equal(def) {
			*out = append(*out, prefix)
		}
	}
}

// FormatValue writes a setting's value for people: lists joined with
// commas, an empty string or list as "(empty)" or "(none)", a secret as
// "set" or "not set", changed weights with the keys that changed.
func FormatValue(s *Setting) string {
	if s.Secret {
		if s.Set != nil && *s.Set {
			return "set"
		}
		return "not set"
	}
	if len(s.Changed) > 0 {
		return fmt.Sprintf("%v: %s", s.Value, strings.Join(s.Changed, ", "))
	}
	return formatAny(s.Value)
}

func formatAny(v any) string {
	switch v := v.(type) {
	case nil:
		return "(none)"
	case string:
		if v == "" {
			return "(empty)"
		}
		return v
	case []string:
		if len(v) == 0 {
			return "(none)"
		}
		return strings.Join(v, ", ")
	case []any:
		if len(v) == 0 {
			return "(none)"
		}
		parts := make([]string, len(v))
		for i, e := range v {
			parts[i] = formatAny(e)
		}
		return strings.Join(parts, ", ")
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}
