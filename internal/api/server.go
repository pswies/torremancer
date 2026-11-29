// Package api is the local HTTP API: JSON over plain HTTP under /api/v1,
// served next to the terminal interface or by the serve command. It calls
// the same core.Service as the interface.
//
// Every request passes these checks, in order, before it reaches a
// handler: the Host header must name this server (which defeats DNS
// rebinding), CORS preflights are refused, an Origin header must match the
// Host, the password must be given unless none is set (with a limit on
// wrong attempts), and a POST or DELETE body must be JSON of at most
// MaxBodyBytes. No CORS headers are ever sent, so web pages cannot read the
// answers. The MCP endpoint, when there is one, sits behind the same
// checks.
package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/core"
	"github.com/pswies/torremancer/internal/report"
)

// Server limits.
const (
	ReadHeaderTimeout = 5 * time.Second
	ReadTimeout       = 15 * time.Second
	WriteTimeout      = 30 * time.Second
	IdleTimeout       = 60 * time.Second
	// ShutdownTimeout bounds the wait for running requests when the server
	// stops.
	ShutdownTimeout = 5 * time.Second
	// MaxBodyBytes caps a request body.
	MaxBodyBytes   = 1 << 20
	maxHeaderBytes = 64 << 10
	// requestBudget bounds a search or grab so its answer is written
	// before WriteTimeout.
	requestBudget = WriteTimeout - 3*time.Second
)

// Options configures a Server.
type Options struct {
	Core *core.Service
	// Listen is the configured host:port.
	Listen   string
	Password config.Secret
	// DownloadDir is where downloads go; its free space is reported.
	DownloadDir string
	Version     string
	// AllowedHosts are extra host names a client may put in the Host
	// header, with the server's port.
	AllowedHosts []string
	// Report, when set, describes the settings in effect and the running
	// app for the config endpoint.
	Report func() report.Report
	// MCP, when set, builds the handler served at MCPPath from the new
	// Server.
	MCP func(*Server) http.Handler
	// Ready, when set, is called by Start with the address listened on,
	// after the listener opens and before any request is served, so state
	// that requests read can be in place for the first one.
	Ready  func(addr string)
	Logger *slog.Logger
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

// Server is the HTTP API server.
type Server struct {
	core        *core.Service
	listen      string
	port        string
	password    config.Secret
	downloadDir string
	version     string
	report      func() report.Report
	log         *slog.Logger
	now         func() time.Time
	started     time.Time
	allowed     map[string]bool
	limiter     *limiter
	mux         *http.ServeMux
	// stopping ends the MCP event streams when the server shuts down.
	stopping context.Context
	stop     context.CancelFunc

	http *http.Server
	addr string
	done chan struct{}
	err  error

	// fresh holds the connections that have not sent a request yet. Go's
	// HTTP server counts such a connection as busy for its first five
	// seconds, so Shutdown closes them itself instead of waiting.
	freshMu sync.Mutex
	fresh   map[net.Conn]struct{}
}

// New returns a Server that is not yet listening; Handler serves its
// requests.
func New(opts Options) *Server {
	s := &Server{
		core:        opts.Core,
		listen:      opts.Listen,
		password:    opts.Password,
		downloadDir: opts.DownloadDir,
		version:     opts.Version,
		report:      opts.Report,
		log:         opts.Logger,
		now:         opts.Now,
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.now == nil {
		s.now = time.Now
	}
	if _, port, err := net.SplitHostPort(opts.Listen); err == nil {
		s.port = port
	}
	s.allowed = map[string]bool{}
	for _, h := range opts.AllowedHosts {
		s.allowed[strings.ToLower(h)] = true
	}
	s.started = s.now()
	s.limiter = newLimiter(s.now)
	s.stopping, s.stop = context.WithCancel(context.Background())
	var mcp http.Handler
	if opts.MCP != nil {
		mcp = opts.MCP(s)
	}
	s.mux = s.routes(mcp)
	return s
}

// CheckListen reports why the API must not listen on addr with password:
// an invalid address, or an address reachable from other machines without
// a password.
func CheckListen(addr string, password config.Secret) error {
	if err := config.ValidateListen(addr); err != nil {
		return fmt.Errorf("api.listen: %w", err)
	}
	if !config.IsLoopbackListen(addr) && !password.IsSet() {
		return fmt.Errorf("the API listens on %s, which other machines can reach, so it needs a password: set api.password in the config file or %s",
			addr, config.EnvAPIPassword)
	}
	return nil
}

// Start checks the address, listens on it and serves in the background.
// A busy port gives an error saying so.
func Start(opts Options) (*Server, error) {
	if err := CheckListen(opts.Listen, opts.Password); err != nil {
		return nil, err
	}
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", opts.Listen)
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			_, port, _ := net.SplitHostPort(opts.Listen)
			return nil, fmt.Errorf("port %s is already in use, perhaps by another torremancer; set api.listen to another port", port)
		}
		return nil, fmt.Errorf("listening on %s: %w", opts.Listen, err)
	}
	s := New(opts)
	if opts.Ready != nil {
		opts.Ready(ln.Addr().String())
	}
	s.Serve(ln)
	return s, nil
}

// Serve serves on ln in the background until Shutdown. The Host check
// uses ln's port.
func (s *Server) Serve(ln net.Listener) {
	if tcp, ok := ln.Addr().(*net.TCPAddr); ok {
		s.port = strconv.Itoa(tcp.Port)
	}
	s.addr = ln.Addr().String()
	s.http = &http.Server{
		Handler:           s,
		ReadHeaderTimeout: ReadHeaderTimeout,
		ReadTimeout:       ReadTimeout,
		WriteTimeout:      WriteTimeout,
		IdleTimeout:       IdleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelWarn),
		ConnState:         s.trackFresh,
	}
	s.done = make(chan struct{})
	go func() {
		defer close(s.done)
		if err := s.http.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			s.err = err
			s.log.Error("api: server stopped", "err", err)
		}
	}()
	s.log.Info("api: listening", "addr", s.addr)
}

// Addr returns the address the server listens on.
func (s *Server) Addr() string { return s.addr }

// Done is closed when the server stops serving; Err then tells why.
func (s *Server) Done() <-chan struct{} { return s.done }

// Err returns the error that stopped the server, or nil after Shutdown.
func (s *Server) Err() error {
	select {
	case <-s.done:
		return s.err
	default:
		return nil
	}
}

// Shutdown stops accepting requests and waits up to ShutdownTimeout for
// running ones; then it closes the remaining connections.
func (s *Server) Shutdown() error {
	s.stop()
	if s.http == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), ShutdownTimeout)
	defer cancel()
	s.closeFresh()
	err := s.http.Shutdown(ctx)
	if err != nil {
		_ = s.http.Close()
	}
	<-s.done
	s.log.Info("api: stopped")
	return err
}

// trackFresh records which connections have not sent a request yet.
func (s *Server) trackFresh(c net.Conn, state http.ConnState) {
	s.freshMu.Lock()
	defer s.freshMu.Unlock()
	if state == http.StateNew {
		if s.fresh == nil {
			s.fresh = map[net.Conn]struct{}{}
		}
		s.fresh[c] = struct{}{}
		return
	}
	delete(s.fresh, c)
}

// closeFresh closes the connections that have not sent a request yet. No
// request is lost: a client whose request was on its way sees the
// connection close, as it would once the server has stopped.
func (s *Server) closeFresh() {
	s.freshMu.Lock()
	defer s.freshMu.Unlock()
	for c := range s.fresh {
		_ = c.Close()
	}
	clear(s.fresh)
}

// Handler returns the server's request handler, checks included.
func (s *Server) Handler() http.Handler { return s }

// ServeHTTP runs the request checks and then the endpoint.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := s.now()
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	h := rec.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	s.guard(rec, r)
	s.log.Debug("api: request", "method", r.Method, "path", r.URL.Path, "status", rec.status,
		"duration", s.now().Sub(start).Round(time.Millisecond))
}

// statusRecorder remembers the status code for the request log.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap gives http.ResponseController the underlying writer, for flushing
// and deadlines.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// mcpStream serves the MCP handler. Its GET requests are event streams that
// stay open for as long as the client listens, so they are exempt from the
// server's write timeout and end when the server shuts down.
func (s *Server) mcpStream(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			stopWatch := context.AfterFunc(s.stopping, cancel)
			defer stopWatch()
			r = r.WithContext(ctx)
		}
		h.ServeHTTP(w, r)
	})
}
