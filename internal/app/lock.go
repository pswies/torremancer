package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// lockFileName is the single-instance lock inside the data directory.
const lockFileName = "torremancer.lock"

// errLocked means another process holds the data directory's lock.
var errLocked = errors.New("data directory in use")

// lockedError reports the data directory held by another process.
type lockedError struct{ dir string }

func (e lockedError) Error() string {
	return fmt.Sprintf("another torremancer is using the data directory %s; quit it first", e.dir)
}

func (lockedError) Is(target error) bool { return target == errLocked }

// instanceLock is an exclusive advisory lock on the data directory. The
// operating system releases it when the process exits, however it exits.
type instanceLock struct{ f *os.File }

// lockDataDir takes the lock without waiting. It fails with an error
// wrapping errLocked when another torremancer holds it.
func lockDataDir(dataDir string) (*instanceLock, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("creating data directory: %w", err)
	}
	l, err := lockFile(filepath.Join(dataDir, lockFileName))
	if errors.Is(err, errLocked) {
		return nil, lockedError{dir: dataDir}
	}
	if err != nil {
		return nil, fmt.Errorf("locking data directory %s: %w", dataDir, err)
	}
	return l, nil
}

// lockFile takes an exclusive lock on the file at path, creating it, without
// waiting. It fails with errLocked when another process holds the lock.
func lockFile(path string) (*instanceLock, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // a lock file in the application's own data directory
	if err != nil {
		return nil, fmt.Errorf("opening lock file: %w", err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errLocked
		}
		return nil, err
	}
	return &instanceLock{f: f}, nil
}

// release drops the lock.
func (l *instanceLock) release() error { return l.f.Close() }
