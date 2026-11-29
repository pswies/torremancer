package httpx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/version"
)

func newClient(opts Options) *Client {
	if opts.RetryDelay == 0 {
		opts.RetryDelay = time.Millisecond
	}
	return New(opts)
}

func TestBodyCap(t *testing.T) {
	tests := []struct {
		name     string
		size     int
		chunked  bool
		maxBody  int64
		override int64
		wantErr  bool
	}{
		{"under default cap", DefaultMaxBody - 1, false, 0, 0, false},
		{"exactly default cap", DefaultMaxBody, false, 0, 0, false},
		{"over default cap with length", DefaultMaxBody + 1, false, 0, 0, true},
		{"over default cap chunked", DefaultMaxBody + 1, true, 0, 0, true},
		{"over client cap", 101, true, 100, 0, true},
		{"per-call override allows torrent size", DefaultMaxBody + 1, false, 0, TorrentMaxBody, false},
		{"per-call override still enforced", TorrentMaxBody + 1, true, 0, TorrentMaxBody, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				if !tt.chunked {
					w.Header().Set("Content-Length", strconv.Itoa(tt.size))
				}
				chunk := []byte(strings.Repeat("x", 4096))
				for left := tt.size; left > 0; left -= len(chunk) {
					if left < len(chunk) {
						chunk = chunk[:left]
					}
					if _, err := w.Write(chunk); err != nil {
						return
					}
					if tt.chunked {
						w.(http.Flusher).Flush()
					}
				}
			}))
			defer srv.Close()
			c := newClient(Options{MaxBody: tt.maxBody})
			var opts []CallOption
			if tt.override > 0 {
				opts = append(opts, WithMaxBody(tt.override))
			}
			resp, err := c.Get(context.Background(), srv.URL, opts...)
			if tt.wantErr {
				if !errors.Is(err, ErrBodyTooLarge) {
					t.Fatalf("err = %v, want ErrBodyTooLarge", err)
				}
				if resp != nil {
					t.Error("response returned with oversized body")
				}
				if hits.Load() != 1 {
					t.Errorf("oversized body was retried: %d hits", hits.Load())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(resp.Body) != tt.size {
				t.Errorf("body length = %d, want %d", len(resp.Body), tt.size)
			}
		})
	}
}

func TestRetry(t *testing.T) {
	tests := []struct {
		name       string
		failures   int
		failStatus int
		hijack     bool
		post       bool
		replayable bool
		wantHits   int32
		wantStatus int
		wantErr    bool
	}{
		{"success first time", 0, 0, false, false, false, 1, 200, false},
		{"one 503 then success", 1, 503, false, false, false, 2, 200, false},
		{"two 500s gives up after one retry", 2, 500, false, false, false, 2, 500, true},
		{"404 not retried", 1, 404, false, false, false, 1, 404, true},
		{"429 not retried", 1, 429, false, false, false, 1, 429, true},
		{"network error then success", 1, 0, true, false, false, 2, 200, false},
		{"network error twice", 2, 0, true, false, false, 2, 0, true},
		{"replayable post retried", 1, 502, false, true, true, 2, 200, false},
		{"one-shot post body not retried", 1, 502, false, true, false, 1, 502, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := hits.Add(1)
				if tt.post {
					if b, _ := io.ReadAll(r.Body); string(b) != `{"q":"x"}` {
						t.Errorf("attempt %d body = %q", n, b)
					}
				}
				if int(n) <= tt.failures {
					if tt.hijack {
						conn, _, err := w.(http.Hijacker).Hijack()
						if err == nil {
							_ = conn.Close()
						}
						return
					}
					w.WriteHeader(tt.failStatus)
					_, _ = fmt.Fprint(w, "failure")
					return
				}
				_, _ = fmt.Fprint(w, "ok")
			}))
			defer srv.Close()
			c := newClient(Options{})
			var req *http.Request
			var err error
			if tt.post {
				var body io.Reader = strings.NewReader(`{"q":"x"}`)
				if !tt.replayable {
					body = io.NopCloser(body)
				}
				req, err = http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL, body)
			} else {
				req, err = http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, http.NoBody)
			}
			if err != nil {
				t.Fatal(err)
			}
			resp, err := c.Do(req)
			if got := hits.Load(); got != tt.wantHits {
				t.Errorf("hits = %d, want %d", got, tt.wantHits)
			}
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantStatus == 0 {
				if resp != nil {
					t.Errorf("response = %+v, want nil", resp)
				}
				return
			}
			if resp == nil || resp.StatusCode != tt.wantStatus {
				t.Fatalf("response = %+v, want status %d", resp, tt.wantStatus)
			}
			var se *StatusError
			if tt.wantErr && (!errors.As(err, &se) || se.StatusCode != tt.wantStatus) {
				t.Errorf("err = %v, want StatusError %d", err, tt.wantStatus)
			}
		})
	}
}

func TestStatusErrorHidesQuery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	_, err := newClient(Options{}).Get(context.Background(), srv.URL+"/api?apikey=secret123")
	if err == nil || strings.Contains(err.Error(), "secret123") {
		t.Fatalf("err = %v, want status error without query", err)
	}
}

func TestNetworkErrorHidesQuery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	addr := srv.URL
	srv.Close()
	_, err := newClient(Options{}).Get(context.Background(), addr+"/api?apikey=secret123")
	if err == nil || strings.Contains(err.Error(), "secret123") {
		t.Fatalf("err = %v, want network error without query", err)
	}
}

func TestRedirects(t *testing.T) {
	tests := []struct {
		name    string
		hops    int
		target  string
		wantErr bool
	}{
		{"no redirect", 0, "", false},
		{"five redirects followed", 5, "", false},
		{"six redirects refused", 6, "", true},
		{"redirect to ftp refused", 1, "ftp://example.com/file", true},
		{"redirect to file refused", 1, "file:///etc/passwd", true},
		{"redirect to magnet refused", 1, "magnet:?xt=urn:btih:abc", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/"))
				if n < tt.hops {
					next := "/" + strconv.Itoa(n+1)
					if tt.target != "" {
						next = tt.target
					}
					http.Redirect(w, r, next, http.StatusFound)
					return
				}
				_, _ = fmt.Fprint(w, "landed")
			}))
			defer srv.Close()
			resp, err := newClient(Options{}).Get(context.Background(), srv.URL+"/0")
			if tt.wantErr {
				if !errors.Is(err, ErrRedirect) {
					t.Fatalf("err = %v, want ErrRedirect", err)
				}
				if int(hits.Load()) > tt.hops+1 {
					t.Errorf("refused redirect was retried: %d hits", hits.Load())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if string(resp.Body) != "landed" || resp.URL.Path != "/"+strconv.Itoa(tt.hops) {
				t.Errorf("body %q at %s", resp.Body, resp.URL)
			}
		})
	}
}

func TestUnsupportedScheme(t *testing.T) {
	for _, u := range []string{"ftp://example.com/x", "file:///etc/passwd", "magnet:?xt=urn:btih:abc"} {
		if _, err := newClient(Options{}).Get(context.Background(), u); err == nil {
			t.Errorf("Get(%q) succeeded", u)
		}
	}
}

func TestPerHostLimit(t *testing.T) {
	tests := []struct {
		name     string
		limit    int
		requests int
		want     int32
	}{
		{"default limit", 0, 6, DefaultPerHostLimit},
		{"custom limit", 3, 6, 3},
		{"fewer requests than limit", 4, 2, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var cur, peak atomic.Int32
			release := make(chan struct{})
			arrived := make(chan struct{}, tt.requests)
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
				n := cur.Add(1)
				for {
					p := peak.Load()
					if n <= p || peak.CompareAndSwap(p, n) {
						break
					}
				}
				arrived <- struct{}{}
				<-release
				cur.Add(-1)
			}))
			defer srv.Close()
			c := newClient(Options{PerHostLimit: tt.limit})
			var wg sync.WaitGroup
			for range tt.requests {
				wg.Go(func() {
					if _, err := c.Get(context.Background(), srv.URL); err != nil {
						t.Error(err)
					}
				})
			}
			for range tt.want {
				<-arrived
			}
			// Give any request that slipped past the limit time to arrive.
			time.Sleep(50 * time.Millisecond)
			close(release)
			wg.Wait()
			if got := peak.Load(); got != tt.want {
				t.Errorf("peak concurrency = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestPerHostLimitHonoursContext(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	c := newClient(Options{PerHostLimit: 1})
	go func() { _, _ = c.Get(context.Background(), srv.URL) }()
	time.Sleep(20 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := c.Get(ctx, srv.URL); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded while waiting for a slot", err)
	}
}

func TestUserAgent(t *testing.T) {
	tests := []struct {
		name   string
		client string
		header string
		want   string
	}{
		{"default", "", "", "torremancer/" + version.Version},
		{"client option", "custom/1", "", "custom/1"},
		{"request header wins", "", "explicit/2", "explicit/2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got = r.UserAgent()
			}))
			defer srv.Close()
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, http.NoBody)
			if err != nil {
				t.Fatal(err)
			}
			if tt.header != "" {
				req.Header.Set("User-Agent", tt.header)
			}
			if _, err := newClient(Options{UserAgent: tt.client}).Do(req); err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("User-Agent = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTimeout(t *testing.T) {
	var hits atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		hits.Add(1)
		<-release
	}))
	defer srv.Close()
	defer close(release)
	start := time.Now()
	_, err := newClient(Options{Timeout: 30 * time.Millisecond}).Get(context.Background(), srv.URL)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	if hits.Load() != 2 {
		t.Errorf("hits = %d, want one retry after a timed out attempt", hits.Load())
	}
	if time.Since(start) > 2*time.Second {
		t.Error("timeout not enforced")
	}
}

func TestTLSVerification(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	if _, err := newClient(Options{}).Get(context.Background(), srv.URL); err == nil {
		t.Fatal("self-signed certificate accepted by the default transport")
	}
	if _, err := newClient(Options{Transport: srv.Client().Transport}).Get(context.Background(), srv.URL); err != nil {
		t.Fatalf("injected transport: %v", err)
	}
}
