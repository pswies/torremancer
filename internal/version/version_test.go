package version

import (
	"runtime/debug"
	"testing"
)

func TestResolve(t *testing.T) {
	const (
		rev  = "0123456789abcdef0123456789abcdef01234567"
		when = "2026-11-30T10:20:30Z"
	)
	vcs := []debug.BuildSetting{
		{Key: "vcs", Value: "git"},
		{Key: "vcs.revision", Value: rev},
		{Key: "vcs.time", Value: when},
		{Key: "vcs.modified", Value: "false"},
	}
	type values struct{ version, commit, date string }
	unset := values{unsetVersion, unsetCommit, unsetDate}
	tests := []struct {
		name   string
		linker values
		bi     *debug.BuildInfo
		want   values
	}{
		{
			name:   "no build information",
			linker: unset,
			bi:     nil,
			want:   unset,
		},
		{
			// go install …@v0.7.2 builds from the module zip, which carries
			// no VCS information.
			name:   "go install of a tagged version",
			linker: unset,
			bi:     &debug.BuildInfo{Main: debug.Module{Version: "v0.7.2"}},
			want:   values{"v0.7.2", unsetCommit, unsetDate},
		},
		{
			name:   "go build in a Git checkout",
			linker: unset,
			bi:     &debug.BuildInfo{Main: debug.Module{Version: "v0.7.3-0.20261130102030-0123456789ab+dirty"}, Settings: vcs},
			want:   values{"v0.7.3-0.20261130102030-0123456789ab+dirty", "0123456", when},
		},
		{
			name:   "devel version is ignored",
			linker: unset,
			bi:     &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: vcs},
			want:   values{unsetVersion, "0123456", when},
		},
		{
			name:   "empty version is ignored",
			linker: unset,
			bi:     &debug.BuildInfo{},
			want:   unset,
		},
		{
			name:   "short revision is kept whole",
			linker: unset,
			bi:     &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "abc"}}},
			want:   values{unsetVersion, "abc", unsetDate},
		},
		{
			name:   "linker values win",
			linker: values{"v1.0.0", "fedcba9", "2026-01-02T03:04:05Z"},
			bi:     &debug.BuildInfo{Main: debug.Module{Version: "v0.7.2"}, Settings: vcs},
			want:   values{"v1.0.0", "fedcba9", "2026-01-02T03:04:05Z"},
		},
		{
			name:   "each value falls back on its own",
			linker: values{"v1.0.0", unsetCommit, unsetDate},
			bi:     &debug.BuildInfo{Main: debug.Module{Version: "v0.7.2"}, Settings: vcs},
			want:   values{"v1.0.0", "0123456", when},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, c, d := resolve(tt.linker.version, tt.linker.commit, tt.linker.date, tt.bi)
			if got := (values{v, c, d}); got != tt.want {
				t.Errorf("resolve() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestFormat(t *testing.T) {
	tests := []struct {
		name, version, commit, date, want string
	}{
		{"commit and date unknown", "v0.7.2", unsetCommit, unsetDate, "torremancer v0.7.2"},
		{"local build without information", unsetVersion, unsetCommit, unsetDate, "torremancer dev"},
		{"full information", "v0.7.2", "0123456", "2026-11-30T10:20:30Z", "torremancer v0.7.2 (commit 0123456, built 2026-11-30T10:20:30Z)"},
		{"commit known, date unknown", "dev", "0123456", unsetDate, "torremancer dev (commit 0123456, built unknown)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := format(tt.version, tt.commit, tt.date); got != tt.want {
				t.Errorf("format() = %q, want %q", got, tt.want)
			}
		})
	}
}
