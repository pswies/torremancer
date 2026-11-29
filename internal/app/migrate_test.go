package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// legacyLayout points HOME at a temporary directory, leaves the XDG
// variables unset, and fills the config and data directories of the
// program's former name as that program left them.
func legacyLayout(t *testing.T) (home string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	clearSecretEnv(t)
	offline(t)
	files := map[string]string{
		".config/torrent-agent/config.toml":             "download_dir = \"~/Downloads/torrent-agent\"\n",
		".config/torrent-agent/indexers/mine.yaml":      "id: mine\n",
		".config/torrent-agent/titles/mine.yaml":        "id: mine\n",
		".local/share/torrent-agent/state.json":         "{}\n",
		".local/share/torrent-agent/torrents/a.torrent": "d",
		".local/share/torrent-agent/titles-cache.json":  "{}\n",
		".local/share/torrent-agent/torrent-agent.log":  "old log\n",
		".local/share/torrent-agent/torrent-agent.lock": "",
	}
	for name, body := range files {
		p := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func TestStartMovesTheFormerDirectories(t *testing.T) {
	home := legacyLayout(t)
	_, errOut, code := runCmd(t, "indexers", "list")
	if code != ExitOK {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	for _, want := range []string{
		"torremancer: Moved settings from ~/.config/torrent-agent to ~/.config/torremancer\n",
		"torremancer: Moved data from ~/.local/share/torrent-agent to ~/.local/share/torremancer\n",
	} {
		if strings.Count(errOut, want) != 1 {
			t.Errorf("stderr %q lacks %q once", errOut, want)
		}
	}
	cfg := filepath.Join(home, ".config", "torremancer")
	data := filepath.Join(home, ".local", "share", "torremancer")
	for _, p := range []string{
		filepath.Join(cfg, "indexers", "mine.yaml"),
		filepath.Join(cfg, "titles", "mine.yaml"),
		filepath.Join(data, "state.json"),
		filepath.Join(data, "torrents", "a.torrent"),
		filepath.Join(data, "titles-cache.json"),
	} {
		if !exists(p) {
			t.Errorf("%s was not moved", p)
		}
	}
	if got := readFile(t, filepath.Join(cfg, "config.toml")); got != "download_dir = \"~/Downloads/torrent-agent\"\n" {
		t.Errorf("config file changed: %q", got)
	}
	if exists(filepath.Join(home, ".config", "torrent-agent")) || exists(filepath.Join(home, ".local", "share", "torrent-agent")) {
		t.Error("a former directory is still there")
	}
	if got := readFile(t, filepath.Join(data, "torremancer.log")); !strings.HasPrefix(got, "old log\n") {
		t.Errorf("log does not continue the former log: %q", got)
	}
	if exists(filepath.Join(data, "torrent-agent.log")) || exists(filepath.Join(data, "torrent-agent.lock")) {
		t.Error("the former log or lock file is still there")
	}

	_, errOut, code = runCmd(t, "indexers", "list")
	if code != ExitOK || strings.Contains(errOut, "Moved") {
		t.Errorf("second start: exit %d, stderr %q", code, errOut)
	}
}

func TestStartMovesUnderXDGDirectories(t *testing.T) {
	offline(t)
	t.Setenv("HOME", t.TempDir())
	cfgHome, dataHome := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("XDG_DATA_HOME", dataHome)
	for _, p := range []string{filepath.Join(cfgHome, "torrent-agent", "config.toml"), filepath.Join(dataHome, "torrent-agent", "state.json")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, errOut, code := runCmd(t, "indexers", "list")
	if code != ExitOK {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if !exists(filepath.Join(cfgHome, "torremancer", "config.toml")) || !exists(filepath.Join(dataHome, "torremancer", "state.json")) {
		t.Errorf("not moved; stderr %q", errOut)
	}
	if !strings.Contains(errOut, "Moved settings from "+filepath.Join(cfgHome, "torrent-agent")) {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestStartLeavesTheFormerDirectoriesWhenTheNewOnesExist(t *testing.T) {
	home := legacyLayout(t)
	for _, d := range []string{".config/torremancer", ".local/share/torremancer"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	_, errOut, code := runCmd(t, "indexers", "list")
	if code != ExitOK || strings.Contains(errOut, "Moved") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	for _, p := range []string{
		".config/torrent-agent/config.toml",
		".local/share/torrent-agent/state.json",
		".local/share/torrent-agent/torrent-agent.log",
		".local/share/torrent-agent/torrent-agent.lock",
	} {
		if !exists(filepath.Join(home, p)) {
			t.Errorf("%s was touched", p)
		}
	}
	if exists(filepath.Join(home, ".config", "torremancer", "config.toml")) {
		t.Error("the former config file was copied")
	}
}

func TestStartRefusesWhileTheFormerProgramRuns(t *testing.T) {
	home := legacyLayout(t)
	oldData := filepath.Join(home, ".local", "share", "torrent-agent")
	held, err := lockFile(filepath.Join(oldData, "torrent-agent.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.release() }()

	_, errOut, code := runCmd(t, "serve")
	want := "the program under its former name, torrent-agent, is using " + oldData + "; quit it, then start torremancer again"
	if code != ExitError || !strings.Contains(errOut, want) {
		t.Fatalf("exit %d, stderr %q, want %q", code, errOut, want)
	}
	if strings.Contains(errOut, "Moved") || exists(filepath.Join(home, ".config", "torremancer")) || exists(filepath.Join(home, ".local", "share", "torremancer")) {
		t.Errorf("something moved while the former program runs; stderr %q", errOut)
	}
}

func TestStartWithConfigFlagMovesOnlyTheData(t *testing.T) {
	home := legacyLayout(t)
	own := filepath.Join(t.TempDir(), "own.toml")
	_, errOut, code := runCmd(t, "--config", own, "indexers", "list")
	if code != ExitOK {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if strings.Contains(errOut, "Moved settings") || !exists(filepath.Join(home, ".config", "torrent-agent", "config.toml")) ||
		exists(filepath.Join(home, ".config", "torremancer")) {
		t.Errorf("the config directory moved although --config was given; stderr %q", errOut)
	}
	if !strings.Contains(errOut, "Moved data from ~/.local/share/torrent-agent to ~/.local/share/torremancer") ||
		!exists(filepath.Join(home, ".local", "share", "torremancer", "state.json")) {
		t.Errorf("the data directory did not move; stderr %q", errOut)
	}
}

func TestFailedMoveNamesBothPaths(t *testing.T) {
	home := legacyLayout(t)
	base := filepath.Join(home, ".config")
	if err := os.Chmod(base, 0o500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(base, 0o700) }()
	if f, err := os.Create(filepath.Join(base, "probe")); err == nil {
		_ = f.Close()
		t.Skip("the file system lets this user write to a read-only directory")
	}
	_, errOut, code := runCmd(t, "indexers", "list")
	from, to := filepath.Join(base, "torrent-agent"), filepath.Join(base, "torremancer")
	if code != ExitError || !strings.Contains(errOut, "cannot move "+from+" to "+to) {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if !exists(filepath.Join(from, "config.toml")) {
		t.Error("the former config file is gone")
	}
}

func TestReadOnlyCommandsMoveNothing(t *testing.T) {
	home := legacyLayout(t)
	oldCfg := filepath.Join(home, ".config", "torrent-agent")
	oldData := filepath.Join(home, ".local", "share", "torrent-agent")

	out, errOut, code := runCmd(t, "config", "path")
	if code != ExitOK || out != filepath.Join(oldCfg, "config.toml")+"\n" {
		t.Errorf("config path: exit %d, stdout %q", code, out)
	}
	for _, want := range []string{
		"torremancer: Settings are still in ~/.config/torrent-agent, the folder of the program's former name, torrent-agent; " +
			"the next start of torremancer moves them to ~/.config/torremancer\n",
		"torremancer: Data is still in ~/.local/share/torrent-agent",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("config path: stderr %q lacks %q", errOut, want)
		}
	}

	out, errOut, code = runCmd(t, "config", "show")
	if code != ExitOK {
		t.Fatalf("config show: exit %d, stderr %q", code, errOut)
	}
	for _, want := range []string{
		filepath.Join(oldCfg, "config.toml") + "\n",
		"data folder", oldData + "\n",
		filepath.Join(oldData, "torrent-agent.log"),
		filepath.Join(home, "Downloads", "torrent-agent") + "  (config file)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("config show lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(errOut, "Settings are still in") {
		t.Errorf("config show: stderr %q", errOut)
	}

	if exists(filepath.Join(home, ".config", "torremancer")) || exists(filepath.Join(home, ".local", "share", "torremancer")) ||
		!exists(filepath.Join(oldData, "torrent-agent.lock")) || !exists(filepath.Join(oldCfg, "config.toml")) {
		t.Error("a read-only command moved or created something")
	}
}

func TestReadOnlyCommandsWithoutFormerDirectories(t *testing.T) {
	configFile, _ := isolate(t)
	out, errOut, code := runCmd(t, "config", "path")
	if code != ExitOK || out != configFile+"\n" || errOut != "" {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}
