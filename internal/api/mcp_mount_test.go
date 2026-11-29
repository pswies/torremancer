package api

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/config"
)

// stubMCP records the requests that get past the guard.
type stubMCP struct {
	mu   sync.Mutex
	seen []string
}

func (m *stubMCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	m.mu.Lock()
	m.seen = append(m.seen, r.Method)
	m.mu.Unlock()
	if err != nil {
		http.Error(w, "too big", http.StatusRequestEntityTooLarge)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"len":` + strconv.Itoa(len(body)) + `}}`))
}

func (m *stubMCP) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.seen)
}

func mcpServer(t *testing.T, password string, allowed ...string) (*Server, *stubMCP) {
	t.Helper()
	stub := &stubMCP{}
	ts := newTestServer(t, "")
	s := New(Options{
		Core: ts.srv.core, Listen: "127.0.0.1:42070", Password: config.Secret(password), AllowedHosts: allowed,
		MCP: func(*Server) http.Handler { return stub },
	})
	return s, stub
}

func mcpRequest(t *testing.T, s *Server, method, host, body string, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	r := httptest.NewRequestWithContext(t.Context(), method, "http://"+host+"/mcp", rd)
	r.Host = host
	r.RemoteAddr = "127.0.0.1:50000"
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for k, v := range header {
		if v == "" {
			r.Header.Del(k)
		} else {
			r.Header.Set(k, v)
		}
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func TestMCPEndpointIsGuarded(t *testing.T) {
	s, stub := mcpServer(t, testPassword)
	auth := map[string]string{"Authorization": "Bearer " + testPassword}
	refused := []struct {
		name, method, host, body string
		header                   map[string]string
		status                   int
		code                     string
	}{
		{"no password", "POST", "127.0.0.1:42070", `{}`, nil, http.StatusUnauthorized, "unauthorized"},
		{"wrong password", "POST", "127.0.0.1:42070", `{}`, map[string]string{"Authorization": "Bearer nope"}, http.StatusUnauthorized, "unauthorized"},
		{"foreign host", "POST", "evil.example:42070", `{}`, auth, http.StatusForbidden, "forbidden_host"},
		{"wrong port", "POST", "127.0.0.1:80", `{}`, auth, http.StatusForbidden, "forbidden_host"},
		{"foreign origin", "POST", "127.0.0.1:42070", `{}`, map[string]string{"Authorization": "Bearer " + testPassword, "Origin": "http://evil.example"}, http.StatusForbidden, "forbidden_origin"},
		{"preflight", "OPTIONS", "127.0.0.1:42070", "", map[string]string{"Origin": "http://evil.example"}, http.StatusForbidden, "preflight_refused"},
		{"form body", "POST", "127.0.0.1:42070", `a=b`, map[string]string{"Authorization": "Bearer " + testPassword, "Content-Type": "application/x-www-form-urlencoded"}, http.StatusUnsupportedMediaType, "unsupported_media_type"},
	}
	for _, tt := range refused {
		w := mcpRequest(t, s, tt.method, tt.host, tt.body, tt.header)
		if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.code) {
			t.Errorf("%s: %d %s", tt.name, w.Code, w.Body)
		}
	}
	if n := stub.count(); n != 0 {
		t.Fatalf("%d refused requests reached the MCP handler", n)
	}

	for _, method := range []string{"POST", "GET", "DELETE"} {
		body := ""
		if method == "POST" {
			body = `{"jsonrpc":"2.0","id":1,"method":"ping"}`
		}
		w := mcpRequest(t, s, method, "localhost:42070", body, auth)
		if w.Code != http.StatusOK {
			t.Errorf("%s /mcp: %d %s", method, w.Code, w.Body)
		}
	}
	if n := stub.count(); n != 3 {
		t.Errorf("%d requests reached the MCP handler, want 3", n)
	}

	w := mcpRequest(t, s, "POST", "127.0.0.1:42070", `{"x":"`+strings.Repeat("x", MaxBodyBytes)+`"}`, auth)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("large body: %d", w.Code)
	}
}

func TestNoMCPEndpointWithoutHandler(t *testing.T) {
	ts := newTestServer(t, "")
	resp, body := ts.do(req{method: "POST", path: "/mcp", body: `{}`})
	expect(t, resp, body, http.StatusNotFound, "not_found")
}

func TestAllowedHosts(t *testing.T) {
	s, stub := mcpServer(t, "", "host.docker.internal")
	for host, ok := range map[string]bool{
		"host.docker.internal:42070":  true,
		"HOST.Docker.Internal:42070":  true,
		"localhost:42070":             true,
		"host.docker.internal:80":     false,
		"host.docker.internal":        false,
		"other.docker.internal:42070": false,
		"docker.internal:42070":       false,
		"evil.example:42070":          false,
	} {
		w := mcpRequest(t, s, "POST", host, `{}`, nil)
		if got := w.Code == http.StatusOK; got != ok {
			t.Errorf("Host %q: %d %s", host, w.Code, w.Body)
		}
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/api/v1/health", nil)
		r.Host = host
		hw := httptest.NewRecorder()
		s.Handler().ServeHTTP(hw, r)
		if got := hw.Code == http.StatusOK; got != ok {
			t.Errorf("REST with Host %q: %d", host, hw.Code)
		}
	}
	if stub.count() != 3 {
		t.Errorf("%d requests reached the MCP handler", stub.count())
	}

	for _, tt := range []struct {
		host, origin string
		ok           bool
	}{
		{"host.docker.internal:42070", "http://host.docker.internal:42070", true},
		{"host.docker.internal:42070", "http://Host.Docker.Internal:42070", true},
		{"127.0.0.1:42070", "http://127.0.0.1:42070", true},
		{"127.0.0.1:42070", "http://host.docker.internal:42070", false},
		{"host.docker.internal:42070", "http://127.0.0.1:42070", false},
		{"host.docker.internal:42070", "https://host.docker.internal:42070", false},
		{"host.docker.internal:42070", "http://evil.example:42070", false},
	} {
		w := mcpRequest(t, s, "POST", tt.host, `{}`, map[string]string{"Origin": tt.origin})
		if got := w.Code == http.StatusOK; got != tt.ok {
			t.Errorf("Host %q Origin %q: %d %s", tt.host, tt.origin, w.Code, w.Body)
		}
	}

	// Without allowed_hosts the name is refused.
	plain, _ := mcpServer(t, "")
	if w := mcpRequest(t, plain, "POST", "host.docker.internal:42070", `{}`, nil); w.Code != http.StatusForbidden {
		t.Errorf("name refused without allowed_hosts: %d", w.Code)
	}
}

// TestMCPEventStreamEndsAtShutdown holds a GET /mcp open on a real listener
// and checks that Shutdown ends it without waiting for ShutdownTimeout.
func TestMCPEventStreamEndsAtShutdown(t *testing.T) {
	started := make(chan struct{})
	ended := make(chan struct{})
	ts := newTestServer(t, "")
	s := New(Options{Core: ts.srv.core, Listen: "127.0.0.1:1", MCP: func(*Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_ = http.NewResponseController(w).Flush()
			close(started)
			<-r.Context().Done()
			close(ended)
		})
	}})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	s.Serve(ln)
	hreq, _ := http.NewRequestWithContext(context.Background(), "GET", "http://"+s.Addr()+"/mcp", http.NoBody)
	go func() {
		if resp, err := http.DefaultClient.Do(hreq); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	}()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("stream did not start")
	}
	begin := time.Now()
	_ = s.Shutdown()
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("stream still open after Shutdown")
	}
	if d := time.Since(begin); d >= ShutdownTimeout {
		t.Errorf("Shutdown waited %s for the stream", d)
	}
}
