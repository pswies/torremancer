package app

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/version"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		config     string // written to the config file when non-empty
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{"version", []string{"version"}, "", ExitOK, version.String(), ""},
		{"version with extra args", []string{"version", "x"}, "", ExitUsage, "", "no arguments"},
		{"config path", []string{"config", "path"}, "", ExitOK, "{xdg}/torremancer/config.toml", ""},
		{"config path with flag", []string{"--config", "/tmp/x/custom.toml", "config", "path"}, "", ExitOK, "/tmp/x/custom.toml", ""},
		{"config without subcommand", []string{"config"}, "", ExitUsage, "", "config path | config show"},
		{"help", []string{"-h"}, "", ExitOK, "", "Usage: torremancer"},
		{"unknown flag", []string{"--nope"}, "", ExitUsage, "", "flag provided but not defined: -nope"},
		{"unknown command", []string{"frobnicate"}, "", ExitUsage, "", `unknown command "frobnicate"`},
		{"indexers without subcommand", []string{"indexers"}, "", ExitUsage, "", "indexers list"},
		{"indexers list extra args", []string{"indexers", "list", "x"}, "", ExitUsage, "", "no arguments"},
		{"indexers list", []string{"indexers", "list"}, "", ExitOK, "apibay", ""},
		{"indexers check unknown id", []string{"--debug", "indexers", "check", "no-such-indexer"}, "", ExitError, "", `unknown indexer "no-such-indexer"`},
		{"invalid config", []string{}, "[torrent]\nmax_activ = 3\n", ExitError, "", "unknown key torrent.max_activ"},
		{"config path ignores invalid config", []string{"config", "path"}, "bogus = 1\n", ExitOK, "config.toml", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			xdg := t.TempDir()
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", xdg)
			t.Setenv("XDG_DATA_HOME", filepath.Join(xdg, "data"))
			if tt.config != "" {
				dir := filepath.Join(xdg, "torremancer")
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(tt.config), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var stdout, stderr bytes.Buffer
			code := Run(context.Background(), tt.args, &stdout, &stderr)
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d (stderr %q)", code, tt.wantCode, stderr.String())
			}
			wantStdout := strings.ReplaceAll(tt.wantStdout, "{xdg}", xdg)
			if !strings.Contains(stdout.String(), wantStdout) {
				t.Errorf("stdout = %q, want it to contain %q", stdout.String(), wantStdout)
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.wantStderr)
			}
		})
	}
}

func TestRunWritesLog(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", xdg)
	var stdout, stderr bytes.Buffer
	Run(context.Background(), []string{"--debug", "indexers", "list"}, &stdout, &stderr)
	data, err := os.ReadFile(filepath.Join(xdg, "torremancer", "torremancer.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "msg=starting") {
		t.Errorf("log = %q", data)
	}
}

func TestCallerHTTPFollowsSetting(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	shared := httpx.New(httpx.Options{})

	if got := callerHTTP(config.API{AllowPrivateTorrentURLs: true}, shared); got != shared {
		t.Error("with api.allow_private_torrent_urls on, caller URLs do not use the shared client")
	}
	guarded := callerHTTP(config.API{}, shared)
	if guarded == shared {
		t.Fatal("with api.allow_private_torrent_urls off, caller URLs use the shared client")
	}
	var blocked *httpx.BlockedAddressError
	if _, err := guarded.Get(t.Context(), srv.URL); !errors.As(err, &blocked) {
		t.Errorf("Get on 127.0.0.1 = %v", err)
	}
	if hits.Load() != 0 {
		t.Errorf("the server got %d requests", hits.Load())
	}
}
