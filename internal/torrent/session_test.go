package torrent

import (
	"net"
	"strings"
	"testing"

	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/store"
)

// A client that cannot listen makes New fail with an error, not a panic,
// and releases the piece-completion database so a later start succeeds.
func TestNewReportsBusyListenPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("cannot listen:", err)
	}
	defer ln.Close()
	e := newEnv(t)
	e.cfg.ListenPort = ln.Addr().(*net.TCPAddr).Port
	st, err := store.Open(e.paths.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{
		Config:          e.cfg,
		DownloadDir:     e.download,
		Paths:           e.paths,
		HTTP:            httpx.New(httpx.Options{}),
		Logger:          testLogger(),
		Store:           st,
		Clock:           e.clock,
		NoPeerDiscovery: true,
		TestNetwork:     true,
	}
	m, err := New(opts)
	if err == nil {
		_ = m.Close()
		t.Fatal("New succeeded on a busy port")
	}
	if !strings.Contains(err.Error(), "address already in use") {
		t.Errorf("err = %v", err)
	}
	opts.Config.ListenPort = 0
	m, err = New(opts)
	if err != nil {
		t.Fatalf("restart after failure: %v", err)
	}
	_ = m.Close()
}
