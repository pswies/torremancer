package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/report"
	"github.com/pswies/torremancer/internal/tui"
)

func runCmd(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = Run(context.Background(), args, &out, &errOut)
	return out.String(), errOut.String(), code
}

func TestConfigShowWithoutConfigFile(t *testing.T) {
	configFile, dataDir := isolate(t)
	out, errOut, code := runCmd(t, "config", "show")
	if code != ExitOK || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	for _, want := range []string{
		"config file", configFile + " (does not exist yet; the defaults apply)",
		"download_dir", "(default)", report.NotRunningNote,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !regexp.MustCompile(`general_sites +\(empty\) +\(default\)`).MatchString(out) {
		t.Errorf("output lacks the general_sites setting:\n%s", out)
	}
	for _, bad := range []string{"(config file)", "(environment)", "Running app"} {
		if strings.Contains(out, bad) {
			t.Errorf("output has %q:\n%s", bad, out)
		}
	}
	for _, path := range []string{configFile, filepath.Dir(configFile), dataDir} {
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("config show created %s (%v)", path, err)
		}
	}
}

func TestConfigShowWithFileEnvironmentAndJSON(t *testing.T) {
	configFile, _ := isolate(t)
	if err := os.MkdirAll(filepath.Dir(configFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configFile, []byte("download_dir = \"/srv/media\"\n[torrent]\nmax_active = 5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.EnvAPIPassword, "show-Pa55word")
	out, errOut, code := runCmd(t, "config", "show")
	if code != ExitOK || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	for _, want := range []string{
		`download_dir +/srv/media  \(config file\)`,
		`max_active +5  \(config file\)`,
		`seed_ratio +1  \(default\)`,
		`\[api\]\n(.*\n)*? +password +set  \(environment: TORREMANCER_API_PASSWORD\)`,
	} {
		if !regexp.MustCompile(want).MatchString(out) {
			t.Errorf("output lacks %s:\n%s", want, out)
		}
	}
	if strings.Contains(out, configFile+" (does not exist") {
		t.Errorf("the existing file is said to be missing:\n%s", out)
	}

	out, _, code = runCmd(t, "config", "show", "--json")
	if code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if _, ok := got["runtime"]; ok {
		t.Error("JSON has the runtime part")
	}
	files, _ := got["files"].(map[string]any)
	if files["config_file"] != configFile || files["config_file_exists"] != true || files["download_dir"] != "/srv/media" {
		t.Errorf("files = %v", files)
	}
	found := false
	for _, s := range got["settings"].([]any) {
		m := s.(map[string]any)
		if m["key"] == "api.password" {
			found = true
			if m["secret"] != true || m["set"] != true || m["origin"] != "environment" || m["variable"] != config.EnvAPIPassword || m["value"] != nil {
				t.Errorf("api.password = %v", m)
			}
		}
	}
	if !found {
		t.Error("api.password is missing")
	}
	if strings.Contains(out, "show-Pa55word") {
		t.Error("the password appears in the JSON")
	}
}

func TestConfigShowCommandLine(t *testing.T) {
	isolate(t)
	for _, tt := range []struct {
		args   []string
		stderr string
	}{
		{[]string{"config", "show", "now"}, "config show takes no arguments"},
		{[]string{"config", "show", "--yaml"}, "flag provided but not defined: -yaml"},
		{[]string{"config"}, "config path | config show [--json]"},
		{[]string{"config", "edit"}, "config path | config show [--json]"},
	} {
		if _, errOut, code := runCmd(t, tt.args...); code != ExitUsage || !strings.Contains(errOut, tt.stderr) {
			t.Errorf("%v: exit %d, stderr %q", tt.args, code, errOut)
		}
	}
}

func TestConfigShowRefusesAnInvalidFile(t *testing.T) {
	configFile, _ := isolate(t)
	if err := os.MkdirAll(filepath.Dir(configFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configFile, []byte("[torrent]\nmax_activ = 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, errOut, code := runCmd(t, "config", "show"); code != ExitError || !strings.Contains(errOut, "unknown key torrent.max_activ") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}

func TestTUIAPIState(t *testing.T) {
	off := tuiAPIState("127.0.0.1:42070", "", nil)()
	if off.On || off.OffReason != "turned off, as api.enabled is false" || off.Address != "http://127.0.0.1:42070/api/v1" {
		t.Errorf("disabled: %+v", off)
	}
	status := tui.APIStatus{Addr: "127.0.0.1:42070", Err: "port 42070 is already in use"}
	busy := tuiAPIState("127.0.0.1:42070", "pw", func() tui.APIStatus { return status })
	if st := busy(); st.On || st.OffReason != status.Err || !st.PasswordRequired || st.MCPAddress != "" {
		t.Errorf("busy: %+v", st)
	}
	status.Err = ""
	if st := busy(); !st.On || st.OffReason != "" || st.MCPAddress != "http://127.0.0.1:42070/mcp" {
		t.Errorf("running: %+v", st)
	}
}

func TestServeReportsTheSettingsInEffect(t *testing.T) {
	offline(t)
	isolate(t)
	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stdout, stderr := &lockedBuffer{}, &lockedBuffer{}
	done := make(chan int, 1)
	go func() { done <- Run(ctx, []string{"serve", "--listen", addr}, stdout, stderr) }()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if code, _ := get(t, "http://"+addr+"/api/v1/health", ""); code == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("serve did not come up; stderr %q", stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	code, body := get(t, "http://"+addr+"/api/v1/config", "")
	cancel()
	<-done
	if code != http.StatusOK {
		t.Fatalf("GET /config = %d %s", code, body)
	}
	var r report.Report
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatal(err)
	}
	for _, s := range r.Settings {
		if s.Key == "api.listen" && (s.Value != addr || s.Origin != config.OriginCommandLine) {
			t.Errorf("api.listen = %+v", s)
		}
		if s.Key == "subtitles.languages" && s.Origin != config.OriginFile {
			t.Errorf("languages written on the first run: %+v", s)
		}
	}
	rt := r.Runtime
	if rt == nil || !rt.API.On || rt.API.Address != "http://"+addr+"/api/v1" || rt.API.MCPAddress != "http://"+addr+"/mcp" ||
		rt.Network.ListenPort == 0 || rt.Subtitles.On || rt.Search.EnginesTotal == 0 || rt.Search.TitleSourcesTotal == 0 ||
		r.Application.UptimeSeconds == nil || !r.Files.ConfigFileExists {
		t.Errorf("report = %+v, runtime %+v", r, rt)
	}
}

func TestConfigShowNamesTheFormerVariableInUse(t *testing.T) {
	isolate(t)
	t.Setenv(config.FormerEnvName(config.EnvAPIPassword), "former-Pa55word")
	out, _, code := runCmd(t, "config", "show")
	if code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if !regexp.MustCompile(`password +set {2}\(environment: TORRENT_AGENT_API_PASSWORD\)`).MatchString(out) {
		t.Errorf("output does not name the former variable:\n%s", out)
	}
	if strings.Contains(out, "former-Pa55word") {
		t.Error("output shows the password")
	}
}
