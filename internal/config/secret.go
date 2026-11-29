package config

import "log/slog"

const redacted = "[redacted]"

// Secret is a credential read from the config file or the environment. Every
// way of printing it — fmt verbs, slog, JSON, YAML — shows "[redacted]";
// Reveal returns the real value. MarshalText returns the real value because
// Save writes it back to config.toml through the TOML encoder.
type Secret string

// Reveal returns the secret's value.
func (s Secret) Reveal() string { return string(s) }

// IsSet reports whether the secret is non-empty.
func (s Secret) IsSet() bool { return s != "" }

func (s Secret) String() string {
	if s == "" {
		return ""
	}
	return redacted
}

// GoString keeps %#v from printing the value.
func (s Secret) GoString() string { return `config.Secret("` + s.String() + `")` }

// LogValue keeps slog handlers from printing the value.
func (s Secret) LogValue() slog.Value { return slog.StringValue(s.String()) }

// MarshalJSON keeps JSON output, including slog's JSON handler, from printing
// the value.
func (s Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + s.String() + `"`), nil }

// MarshalYAML keeps YAML output from printing the value.
func (s Secret) MarshalYAML() (any, error) { return s.String(), nil }

// MarshalText returns the real value for the TOML encoder used by Save.
func (s Secret) MarshalText() ([]byte, error) { return []byte(s), nil }

// UnmarshalText reads the value from TOML.
func (s *Secret) UnmarshalText(b []byte) error {
	*s = Secret(b)
	return nil
}
