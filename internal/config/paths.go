package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const appName = "torremancer"

// Paths lists every file and directory the application reads or writes.
// Both macOS and Linux use the XDG layout.
type Paths struct {
	// ConfigFile is config.toml, or the file given with --config.
	ConfigFile string
	// IndexersDir holds user indexer definitions (*.yaml) and sits next to
	// ConfigFile.
	IndexersDir string
	// TitlesDir holds user title source definitions (*.yaml) and sits next
	// to ConfigFile.
	TitlesDir string
	// DataDir is $XDG_DATA_HOME/torremancer, default
	// ~/.local/share/torremancer.
	DataDir string
	// StateFile is the persisted download state.
	StateFile string
	// TorrentsDir holds saved metainfo files named <infohash>.torrent.
	TorrentsDir string
	// PieceCompletionDir holds the piece-completion database.
	PieceCompletionDir string
	// LogFile is the application log.
	LogFile string
	// TitlesCacheFile keeps the answers of title lookups.
	TitlesCacheFile string
}

// DefaultPaths returns the paths derived from the environment. A non-empty
// configFile replaces the default config file location.
func DefaultPaths(configFile string) (Paths, error) {
	if configFile == "" {
		dir, err := Dir()
		if err != nil {
			return Paths{}, err
		}
		configFile = filepath.Join(dir, "config.toml")
	} else {
		expanded, err := ExpandHome(configFile)
		if err != nil {
			return Paths{}, err
		}
		if configFile, err = filepath.Abs(expanded); err != nil {
			return Paths{}, err
		}
	}
	data, err := DataDir()
	if err != nil {
		return Paths{}, err
	}
	return PathsIn(configFile, data), nil
}

// PathsIn returns the paths for the config file configFile and the data
// directory data.
func PathsIn(configFile, data string) Paths {
	return Paths{
		ConfigFile:         configFile,
		IndexersDir:        filepath.Join(filepath.Dir(configFile), "indexers"),
		TitlesDir:          filepath.Join(filepath.Dir(configFile), "titles"),
		DataDir:            data,
		StateFile:          filepath.Join(data, "state.json"),
		TorrentsDir:        filepath.Join(data, "torrents"),
		PieceCompletionDir: data,
		LogFile:            filepath.Join(data, appName+".log"),
		TitlesCacheFile:    filepath.Join(data, "titles-cache.json"),
	}
}

// Dir returns the config directory: $XDG_CONFIG_HOME/torremancer,
// defaulting to ~/.config/torremancer.
func Dir() (string, error) {
	return xdgDir("XDG_CONFIG_HOME", ".config")
}

// DataDir returns $XDG_DATA_HOME/torremancer, defaulting to
// ~/.local/share/torremancer.
func DataDir() (string, error) {
	return xdgDir("XDG_DATA_HOME", filepath.Join(".local", "share"))
}

// xdgDir follows the XDG Base Directory rule that a relative value in the
// variable is invalid and is ignored.
func xdgDir(env, fallback string) (string, error) {
	if base := os.Getenv(env); filepath.IsAbs(base) {
		return filepath.Join(base, appName), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locating home directory: %w", err)
	}
	return filepath.Join(home, fallback, appName), nil
}

// ExpandHome replaces a leading "~" or "~/" with the user's home directory.
// Other paths, including "~user", are returned unchanged.
func ExpandHome(p string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("expanding %q: %w", p, err)
	}
	if home == "" {
		return "", errors.New("expanding ~: home directory is empty")
	}
	return filepath.Join(home, p[1:]), nil
}
