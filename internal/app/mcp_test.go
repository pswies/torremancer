package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/pswies/torremancer/internal/api"
	"github.com/pswies/torremancer/internal/apitest"
	"github.com/pswies/torremancer/internal/config"
)

const mcpHelperEnv = "TORREMANCER_TEST_MCP_PROCESS"

// TestMCPProcess is not a test: it is the child process that the tests
// below start, running Run with the arguments after "--".
func TestMCPProcess(t *testing.T) {
	if os.Getenv(mcpHelperEnv) != "1" {
		t.Skip("runs only as a child process")
	}
	i := slices.Index(os.Args, "--")
	os.Exit(Run(context.Background(), os.Args[i+1:], os.Stdout, os.Stderr))
}

// mcpProcess starts "torremancer mcp" with args as a child process and
// returns a client session over its standard input and output, and
// everything it wrote to standard output and standard error.
func mcpProcess(t *testing.T, password string, args ...string) (cs *sdk.ClientSession, stdout, stderr *lockedBuffer, wait func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestMCPProcess$", "--", "mcp"}, args...)...)
	cmd.Env = append(os.Environ(), mcpHelperEnv+"=1", config.EnvAPIPassword+"="+password)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr = &lockedBuffer{}, &lockedBuffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	tr := &sdk.IOTransport{Reader: io.NopCloser(io.TeeReader(out, stdout)), Writer: stdin}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	cs, err = sdk.NewClient(&sdk.Implementation{Name: "test-client", Version: "1"}, nil).Connect(ctx, tr, nil)
	if err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("connect: %v; stderr %s", err, stderr.String())
	}
	waited := false
	wait = func() {
		if waited {
			return
		}
		waited = true
		_ = cs.Close()
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("mcp exited with %v; stderr %s", err, stderr.String())
			}
		case <-time.After(20 * time.Second):
			_ = cmd.Process.Kill()
			t.Error("mcp did not exit after its input closed")
		}
	}
	t.Cleanup(wait)
	return cs, stdout, stderr, wait
}

func toolText(t *testing.T, cs *sdk.ClientSession, name string) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: name})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

// checkProtocolOnly fails unless every line of out is a JSON-RPC message.
func checkProtocolOnly(t *testing.T, out string) {
	t.Helper()
	if out == "" {
		t.Fatal("nothing on standard output")
	}
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for sc.Scan() {
		var msg struct {
			JSONRPC string `json:"jsonrpc"`
		}
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil || msg.JSONRPC != "2.0" {
			t.Errorf("standard output carries a line that is not a protocol message: %q", sc.Text())
		}
	}
	if !strings.HasSuffix(out, "\n") {
		t.Errorf("standard output ends with a partial line: %q", out)
	}
}

func TestMCPCommand(t *testing.T) {
	_, dataDir := isolate(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	const pw = "cmd-Pa55word"
	env := apitest.New(t, api.Options{Listen: ln.Addr().String(), Password: pw})
	ts := httptest.NewUnstartedServer(env.Server.Handler())
	ts.Listener = ln
	ts.Start()
	defer ts.Close()

	cs, stdout, stderr, wait := mcpProcess(t, pw, "--api", ts.URL)
	if got := cs.InitializeResult().ServerInfo.Name; got != "torremancer" {
		t.Errorf("server name %q", got)
	}
	tools, err := cs.ListTools(t.Context(), nil)
	if err != nil || len(tools.Tools) != 13 {
		t.Fatalf("tools = %v, %v", tools, err)
	}
	txt, isErr := toolText(t, cs, "status")
	if isErr || !strings.Contains(txt, "Torremancer test, running for 2 h 5 min.") {
		t.Errorf("status = %v %q", isErr, txt)
	}
	txt, isErr = toolText(t, cs, "get_config")
	if isErr || !strings.Contains(txt, "Download folder: /home/user/Downloads/torremancer") {
		t.Errorf("get_config = %v %q", isErr, txt)
	}
	wait()

	checkProtocolOnly(t, stdout.String())
	if stderr.String() != "" {
		t.Errorf("standard error = %q", stderr.String())
	}
	logData, err := os.ReadFile(filepath.Join(dataDir, "torremancer.log"))
	if err != nil || !bytes.Contains(logData, []byte("mcp: serving over standard input and output")) {
		t.Errorf("log file: %v\n%s", err, logData)
	}
	if bytes.Contains(logData, []byte(pw)) || strings.Contains(stdout.String(), pw) {
		t.Error("the password appears in the log or on standard output")
	}
	if _, err := lockDataDir(dataDir); err != nil {
		t.Errorf("mcp left the data folder locked: %v", err)
	}
}

func TestMCPCommandWithNothingRunning(t *testing.T) {
	isolate(t)
	addr := freeAddr(t)
	cs, stdout, _, wait := mcpProcess(t, "", "--api", "http://"+addr)
	txt, isErr := toolText(t, cs, "list_downloads")
	if !isErr || !strings.Contains(txt, "Torremancer is not running at http://"+addr) || !strings.Contains(txt, "torremancer serve") {
		t.Errorf("list_downloads = %v %q", isErr, txt)
	}
	wait()
	checkProtocolOnly(t, stdout.String())
}

func TestMCPCommandLine(t *testing.T) {
	isolate(t)
	for _, tt := range []struct {
		args   []string
		stderr string
	}{
		{[]string{"mcp", "--api", "127.0.0.1:42070"}, "--api: want the API's address"},
		{[]string{"mcp", "--api"}, "flag needs an argument"},
		{[]string{"mcp", "now"}, "mcp takes no arguments"},
	} {
		var stdout, stderr bytes.Buffer
		if code := Run(context.Background(), tt.args, &stdout, &stderr); code != ExitUsage || !strings.Contains(stderr.String(), tt.stderr) {
			t.Errorf("%v: exit %d, stderr %q", tt.args, code, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("%v: stdout %q", tt.args, stdout.String())
		}
	}
}
