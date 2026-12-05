// Package version holds build information. Release builds and `make build`
// set it through the linker, e.g.
//
//	-ldflags "-X github.com/pswies/torremancer/internal/version.Version=v1.2.3"
//
// Values the linker leaves unset come from the build information that the Go
// toolchain embeds in every binary, so `go install …@v1.2.3` and `go build`
// in a Git checkout report a real version too.
package version

import (
	"fmt"
	"runtime/debug"
)

// Placeholders for values that neither the linker nor the Go toolchain set.
const (
	unsetVersion = "dev"
	unsetCommit  = "none"
	unsetDate    = "unknown"
)

// shortCommitLen matches the commit length that release builds print.
const shortCommitLen = 7

// Build information. Package initialisation resolves these, so every reader
// sees the final values.
var (
	Version = unsetVersion
	Commit  = unsetCommit
	Date    = unsetDate
)

func init() {
	bi, _ := debug.ReadBuildInfo()
	Version, Commit, Date = resolve(Version, Commit, Date, bi)
}

// resolve fills each placeholder value from bi. Values set by the linker
// win. bi may be nil.
func resolve(version, commit, date string, bi *debug.BuildInfo) (string, string, string) {
	if bi == nil {
		return version, commit, date
	}
	if version == unsetVersion && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		version = bi.Main.Version
	}
	for _, s := range bi.Settings {
		switch {
		case s.Key == "vcs.revision" && commit == unsetCommit && s.Value != "":
			commit = s.Value[:min(len(s.Value), shortCommitLen)]
		case s.Key == "vcs.time" && date == unsetDate && s.Value != "":
			date = s.Value
		}
	}
	return version, commit, date
}

// String returns a one-line description of the build.
func String() string {
	return format(Version, Commit, Date)
}

func format(version, commit, date string) string {
	if commit == unsetCommit && date == unsetDate {
		return "torremancer " + version
	}
	return fmt.Sprintf("torremancer %s (commit %s, built %s)", version, commit, date)
}
