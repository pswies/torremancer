// Package version holds build information injected by the linker, e.g.
//
//	-ldflags "-X github.com/pswies/torremancer/internal/version.Version=v1.2.3"
package version

import "fmt"

// Build information. Unset values keep their defaults in local builds.
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

// String returns a one-line description of the build.
func String() string {
	return fmt.Sprintf("torremancer %s (commit %s, built %s)", Version, Commit, Date)
}
