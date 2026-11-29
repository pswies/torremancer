package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/pswies/torremancer/internal/config"
)

// The program's former name is torrent-agent. Its config and data
// directories sit next to the current ones and are moved to the current
// names at start.
const (
	formerAppName      = "torrent-agent"
	formerLockFileName = formerAppName + ".lock"
	formerLogFileName  = formerAppName + ".log"
)

// legacyDirs are the directories of the former name that are waiting to be
// moved: a field is empty when there is nothing to move.
type legacyDirs struct {
	// configFrom and configTo are the default config directory under the
	// former and the current name; empty when --config is given.
	configFrom, configTo string
	// dataFrom and dataTo are the data directory under the former and the
	// current name.
	dataFrom, dataTo string
}

// findLegacyDirs reports each default directory whose current name does not
// exist while its former name is a directory. The config directory is left
// out when configPath is set.
func findLegacyDirs(configPath string) (legacyDirs, error) {
	var d legacyDirs
	if configPath == "" {
		dir, err := config.Dir()
		if err != nil {
			return d, err
		}
		if from, ok, err := pendingMove(dir); err != nil {
			return d, err
		} else if ok {
			d.configFrom, d.configTo = from, dir
		}
	}
	dir, err := config.DataDir()
	if err != nil {
		return d, err
	}
	if from, ok, err := pendingMove(dir); err != nil {
		return d, err
	} else if ok {
		d.dataFrom, d.dataTo = from, dir
	}
	return d, nil
}

// pendingMove returns the former-name sibling of dir and whether it is to be
// moved to dir: dir does not exist and the sibling is a directory.
func pendingMove(dir string) (from string, ok bool, err error) {
	from = filepath.Join(filepath.Dir(dir), formerAppName)
	if _, err := os.Lstat(dir); err == nil {
		return from, false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return from, false, fmt.Errorf("checking %s: %w", dir, err)
	}
	info, err := os.Stat(from)
	if errors.Is(err, fs.ErrNotExist) {
		return from, false, nil
	}
	if err != nil {
		return from, false, fmt.Errorf("checking %s: %w", from, err)
	}
	return from, info.IsDir(), nil
}

// moveLegacyDirs moves the config and data directories of the former name
// to the current names and returns one line per move, for the user. The data
// directory moves only while no process holds its former lock; its log file
// is renamed and its lock file removed. Nothing is copied: a failed rename
// stops with an error.
func moveLegacyDirs(configPath string) ([]string, error) {
	d, err := findLegacyDirs(configPath)
	if err != nil {
		return nil, err
	}
	var lock *instanceLock
	if d.dataFrom != "" {
		lock, err = lockFile(filepath.Join(d.dataFrom, formerLockFileName))
		if errors.Is(err, errLocked) {
			return nil, fmt.Errorf("the program under its former name, %s, is using %s; quit it, then start torremancer again",
				formerAppName, d.dataFrom)
		}
		if err != nil {
			return nil, fmt.Errorf("locking %s: %w", d.dataFrom, err)
		}
		// The lock is held while the directory moves, so the program under
		// its former name cannot start in it meanwhile.
		defer func() { _ = lock.release() }()
	}

	var moved []string
	if d.configFrom != "" {
		if err := renameDir(d.configFrom, d.configTo); err != nil {
			return moved, err
		}
		moved = append(moved, fmt.Sprintf("Moved settings from %s to %s", tildeHome(d.configFrom), tildeHome(d.configTo)))
	}
	if d.dataFrom != "" {
		if err := renameDir(d.dataFrom, d.dataTo); err != nil {
			return moved, err
		}
		moved = append(moved, fmt.Sprintf("Moved data from %s to %s", tildeHome(d.dataFrom), tildeHome(d.dataTo)))
		if err := renameLegacyFiles(d.dataTo); err != nil {
			return moved, err
		}
	}
	return moved, nil
}

func renameDir(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return fmt.Errorf("cannot move %s to %s, so nothing was moved or copied; move it yourself, then start torremancer again: %w",
			from, to, err)
	}
	return nil
}

// renameLegacyFiles gives the log file in the moved data directory dir its
// current name and removes the former lock file.
func renameLegacyFiles(dir string) error {
	oldLog := filepath.Join(dir, formerLogFileName)
	newLog := config.PathsIn("", dir).LogFile
	if _, err := os.Lstat(newLog); errors.Is(err, fs.ErrNotExist) {
		if err := os.Rename(oldLog, newLog); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("cannot rename %s to %s: %w", oldLog, newLog, err)
		}
	}
	if err := os.Remove(filepath.Join(dir, formerLockFileName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("removing %s: %w", filepath.Join(dir, formerLockFileName), err)
	}
	return nil
}

// readOnlyPaths returns the paths in use without moving anything: a default
// directory still under the former name stands in for the current one. The
// notes tell the user about each such directory.
func readOnlyPaths(configPath string) (config.Paths, []string, error) {
	paths, err := config.DefaultPaths(configPath)
	if err != nil {
		return paths, nil, err
	}
	d, err := findLegacyDirs(configPath)
	if err != nil {
		return paths, nil, err
	}
	configFile, dataDir := paths.ConfigFile, paths.DataDir
	var notes []string
	if d.configFrom != "" {
		configFile = filepath.Join(d.configFrom, filepath.Base(paths.ConfigFile))
		notes = append(notes, legacyNote("Settings are", "them", d.configFrom, d.configTo))
	}
	if d.dataFrom != "" {
		dataDir = d.dataFrom
		notes = append(notes, legacyNote("Data is", "it", d.dataFrom, d.dataTo))
	}
	if d.configFrom == "" && d.dataFrom == "" {
		return paths, nil, nil
	}
	out := config.PathsIn(configFile, dataDir)
	if d.dataFrom != "" {
		out.LogFile = filepath.Join(dataDir, formerLogFileName)
	}
	return out, notes, nil
}

func legacyNote(subject, object, from, to string) string {
	return fmt.Sprintf("%s still in %s, the folder of the program's former name, %s; the next start of torremancer moves %s to %s",
		subject, tildeHome(from), formerAppName, object, tildeHome(to))
}

// tildeHome writes a path inside the home directory with a leading "~".
func tildeHome(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(p, home+string(filepath.Separator)); ok {
		return "~/" + rest
	}
	return p
}
