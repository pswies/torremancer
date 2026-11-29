package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/torrent"
	"github.com/pswies/torremancer/internal/tui"
)

// plantedSecrets are distinctive values for every secret of config.toml,
// by name. The test output names a secret, never its value.
var plantedSecrets = map[string]string{
	"api.password":                     "ApiPw-7f3c9e1d",
	"subtitles.opensubtitles.api_key":  "OsKey-2b8d41aa",
	"subtitles.opensubtitles.username": "OsUser-9a1e57bb",
	"subtitles.opensubtitles.password": "OsPass-c4f062cc",
}

var secretEnv = map[string]string{
	"api.password":                     config.EnvAPIPassword,
	"subtitles.opensubtitles.api_key":  config.EnvOpenSubtitlesAPIKey,
	"subtitles.opensubtitles.username": config.EnvOpenSubtitlesUsername,
	"subtitles.opensubtitles.password": config.EnvOpenSubtitlesPassword,
}

// bearer sends the API password with every request.
type bearer struct{ pw string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.pw)
	return http.DefaultTransport.RoundTrip(r)
}

// TestNoRenderingShowsASecret plants a value for each secret, from the
// config file or from the environment, and searches every rendering of the
// settings report for them: config show as text and JSON, the API answer,
// the MCP tool's text and structured content, the terminal interface's
// settings screen at every scroll position, and the log of the runs.
func TestNoRenderingShowsASecret(t *testing.T) {
	for _, from := range []string{"file", "environment"} {
		t.Run(from, func(t *testing.T) {
			offline(t)
			configFile, dataDir := isolate(t)
			addr := freeAddr(t)
			body := fmt.Sprintf("[subtitles]\nlanguages = [\"en\"]\n[api]\nlisten = %q\n", addr)
			if from == "file" {
				body = fmt.Sprintf("[subtitles]\nlanguages = [\"en\"]\n[subtitles.opensubtitles]\napi_key = %q\nusername = %q\npassword = %q\n[api]\nlisten = %q\npassword = %q\n",
					plantedSecrets["subtitles.opensubtitles.api_key"], plantedSecrets["subtitles.opensubtitles.username"],
					plantedSecrets["subtitles.opensubtitles.password"], addr, plantedSecrets["api.password"])
			} else {
				for name, v := range plantedSecrets {
					t.Setenv(secretEnv[name], v)
				}
			}
			if err := os.MkdirAll(filepath.Dir(configFile), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(configFile, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			wantOrigin := "config file"
			if from == "environment" {
				wantOrigin = "environment"
			}
			outputs := map[string]string{}

			text, _, code := runCmd(t, "--debug", "config", "show")
			if code != ExitOK {
				t.Fatalf("config show exit %d", code)
			}
			outputs["config show"] = text
			for _, key := range []string{"api_key", "username", "password"} {
				if !strings.Contains(text, key) {
					t.Errorf("config show lacks %s", key)
				}
			}
			if strings.Count(text, "set  ("+wantOrigin) != 4 {
				t.Errorf("config show does not mark the 4 secrets as set from the %s:\n%s", from, text)
			}
			outputs["config show --json"], _, _ = runCmd(t, "config", "show", "--json")

			apiJSON, mcpText, mcpJSON := serveAndAsk(t, addr)
			outputs["GET /api/v1/config"] = apiJSON
			outputs["get_config text"] = mcpText
			outputs["get_config structured content"] = mcpJSON
			var answer struct {
				Settings []config.Setting `json:"settings"`
			}
			if err := json.Unmarshal([]byte(apiJSON), &answer); err != nil {
				t.Fatalf("API answer is not JSON: %v", err)
			}
			marked := 0
			for _, s := range answer.Settings {
				_, ok := plantedSecrets[s.Key]
				variable := ""
				if from == "environment" {
					variable = secretEnv[s.Key]
				}
				if ok && s.Secret && s.Set != nil && *s.Set && string(s.Origin) == wantOrigin && s.Variable == variable && s.Value == nil {
					marked++
				}
			}
			if marked != len(plantedSecrets) {
				t.Errorf("the API marks %d of %d secrets as set from the %s", marked, len(plantedSecrets), from)
			}

			outputs["settings screen"] = settingsScreen(t)

			logData, err := os.ReadFile(filepath.Join(dataDir, "torremancer.log"))
			if err != nil {
				t.Fatal(err)
			}
			outputs["log"] = string(logData)

			for where, out := range outputs {
				if out == "" {
					t.Errorf("%s: nothing captured", where)
				}
				for name, v := range plantedSecrets {
					if strings.Contains(out, v) {
						t.Errorf("%s shows the value of %s", where, name)
					}
				}
			}
		})
	}
}

// serveAndAsk runs "serve" on addr, asks GET /api/v1/config and the MCP
// tool get_config, and stops serve.
func serveAndAsk(t *testing.T, addr string) (apiJSON, mcpText, mcpJSON string) {
	t.Helper()
	pw := plantedSecrets["api.password"]
	ctx, cancel := context.WithCancel(context.Background())
	stdout, stderr := &lockedBuffer{}, &lockedBuffer{}
	done := make(chan int, 1)
	go func() { done <- Run(ctx, []string{"--debug", "serve"}, stdout, stderr) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Error("serve did not stop")
		}
		if strings.Contains(stdout.String()+stderr.String(), pw) {
			t.Error("serve's output shows the API password")
		}
	}()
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
	code, body := get(t, "http://"+addr+"/api/v1/config", pw)
	if code != http.StatusOK {
		t.Fatalf("GET /config = %d", code)
	}

	tr := &sdk.StreamableClientTransport{Endpoint: "http://" + addr + "/mcp", HTTPClient: &http.Client{Transport: bearer{pw}}, MaxRetries: -1}
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test-client", Version: "1"}, nil).Connect(t.Context(), tr, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	res, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "get_config"})
	if err != nil || res.IsError {
		t.Fatalf("get_config: %v %v", err, res)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	structured, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	return body, b.String(), string(structured)
}

// settingsScreen starts the services as the terminal interface does, opens
// the settings screen and returns every view while the cursor walks from
// the first row to the last, so each row is shown once in full.
func settingsScreen(t *testing.T) string {
	t.Helper()
	env, closeEnv, err := setup("", true, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer closeEnv()
	rt, err := startRuntime(t.Context(), env, nil)
	if err != nil {
		t.Fatal(err)
	}
	rt.startPump(func(torrent.EngineEvent) {})
	defer func() { _ = rt.close() }()
	rt.setAPIState(tuiAPIState(env.Config.API.Listen, env.Config.API.Password, nil))

	m := tui.New(tui.Options{
		Searcher: rt.core, Interpreter: release.New(env.Config.Quality), Engine: rt.core, Subtitles: rt.core,
		Languages: env.Config.Subtitles.Languages, ConfigPath: env.Paths.ConfigFile, NoColor: true, Report: rt.report,
	})
	var model tea.Model = m
	send := func(msg tea.Msg) { model, _ = model.Update(msg) }
	send(tea.WindowSizeMsg{Width: 120, Height: 40})
	send(tea.KeyPressMsg{Code: tea.KeyTab})
	send(tea.KeyPressMsg{Code: 'c', Text: "c"})
	var views []string
	for range 120 {
		views = append(views, model.View().Content)
		send(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	all := strings.Join(views, "\n")
	for _, want := range []string{"Settings in effect", "api_key", "max_active"} {
		if !strings.Contains(all, want) {
			t.Errorf("settings screen lacks %q", want)
		}
	}
	return all
}
