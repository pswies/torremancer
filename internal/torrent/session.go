package torrent

import (
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/storage"
	"golang.org/x/time/rate"
)

// libraryDefaultPort is the library's default peer port, used when
// listen_port is 0.
const libraryDefaultPort = 42069

// session is one running library client with its storage. It is replaced
// as a whole when the bound interface changes.
type session struct {
	cl        *torrent.Client
	storage   storage.ClientImplCloser
	listeners []net.Listener
	binder    *binder // nil when traffic is not bound to an interface
	// port is the peer port the client listens on.
	port int
}

// newSession starts a library client. With b set, every socket the client
// can open is created through b:
//
//   - peer uTP and the DHT share UDP sockets opened by b.listenPacket;
//   - peer TCP listeners and dialers are b's own, added with AddListener and
//     AddDialer, while the library's TCP listener and default dialers are
//     off (DisableTCP, DialForPeerConns = false);
//   - HTTP and UDP tracker announces, webseeds and metainfo sources use
//     b.dialContext and b.listenPacket; host names resolve through b's
//     resolver, UDP tracker hosts before they reach the library;
//   - DHT bootstrap hosts resolve through b's resolver;
//   - UPnP port forwarding, local service discovery and WebRTC peers
//     (WebTorrent), whose sockets cannot be bound, are off.
func (m *Manager) newSession(b *binder) (s *session, err error) {
	if err := os.MkdirAll(m.downloadDir, 0o750); err != nil {
		return nil, fmt.Errorf("creating download directory: %w", err)
	}
	if err := os.MkdirAll(m.paths.PieceCompletionDir, 0o700); err != nil {
		return nil, fmt.Errorf("creating data directory: %w", err)
	}
	libLog := libraryLogger(m.log)
	completion, err := storage.NewBoltPieceCompletion(m.paths.PieceCompletionDir)
	if err != nil {
		return nil, fmt.Errorf("opening piece completion database: %w", err)
	}
	sess := &session{
		storage: storage.NewFileOpts(storage.NewFileClientOpts{
			ClientBaseDir:   m.downloadDir,
			PieceCompletion: completion,
			Logger:          libLog,
		}),
		binder: b,
	}
	// The error returns below set s to nil, so the cleanup closes sess.
	defer func() {
		if err != nil {
			_ = sess.close()
			s = nil
		}
	}()
	s = sess

	cfg := torrent.NewDefaultClientConfig()
	cfg.Slogger = libLog
	cfg.DefaultStorage = s.storage
	cfg.Seed = true
	cfg.ListenPort = m.cfg.ListenPort
	if cfg.ListenPort == 0 {
		cfg.ListenPort = libraryDefaultPort
		if m.testNetwork {
			cfg.ListenPort = 0
		}
	}
	if m.noPeerDiscovery {
		cfg.NoDHT = true
		cfg.DisableTrackers = true
	}
	if kbps := m.cfg.DownloadLimitKbps; kbps > 0 {
		cfg.DownloadRateLimiter = rate.NewLimiter(rate.Limit(kbps*1024), 0)
	}
	if kbps := m.cfg.UploadLimitKbps; kbps > 0 {
		cfg.UploadRateLimiter = rate.NewLimiter(rate.Limit(kbps*1024), 0)
	}

	if b == nil {
		if m.testNetwork {
			cfg.ListenHost = torrent.LoopbackListenHost
			cfg.DisableIPv6 = true
			cfg.NoDefaultPortForwarding = true
		}
		s.cl, err = torrent.NewClient(cfg)
		if err != nil {
			return nil, fmt.Errorf("starting BitTorrent client: %w", err)
		}
		s.port = s.cl.LocalPort()
		return s, nil
	}

	cfg.DisableTCP = true
	cfg.DialForPeerConns = false
	cfg.NoDefaultPortForwarding = true
	cfg.DisableWebtorrent = true
	cfg.LocalServiceDiscovery = nil
	cfg.DisableIPv4 = !b.target.ip4.IsValid()
	cfg.DisableIPv6 = !b.target.ip6.IsValid()
	cfg.ListenHost = b.listenHost
	cfg.ListenPacket = b.listenPacket
	cfg.TrackerDialContext = b.dialContext
	cfg.TrackerListenPacket = b.listenPacket
	cfg.HTTPDialContext = b.dialContext
	cfg.DhtStartingNodes = b.dhtStartingNodes
	s.cl, err = torrent.NewClient(cfg)
	if err != nil {
		return nil, &startError{port: cfg.ListenPort, err: err}
	}
	// The uTP sockets were opened through b.listenPacket; they dial too.
	for _, l := range s.cl.Listeners() {
		if d, ok := l.(torrent.Dialer); ok {
			s.cl.AddDialer(d)
		}
	}
	port := s.cl.LocalPort()
	s.port = port
	for _, network := range []string{"tcp4", "tcp6"} {
		if (network == "tcp4" && cfg.DisableIPv4) || (network == "tcp6" && cfg.DisableIPv6) {
			continue
		}
		s.cl.AddDialer(torrent.NetworkDialer{Network: network, Dialer: b.tcpDialer(network)})
		ln, err := b.listenTCP(network, port)
		if err != nil {
			m.log.Warn("no incoming TCP peer connections", "network", network, "port", port, "err", err)
			continue
		}
		s.listeners = append(s.listeners, ln)
		s.cl.AddListener(ln)
	}
	return s, nil
}

// startError is a failure to start a bound client for a reason other than
// the interface itself, such as a busy port.
type startError struct {
	port int
	err  error
}

func (e *startError) Error() string {
	switch {
	case errors.Is(e.err, syscall.EADDRINUSE):
		return fmt.Sprintf("cannot listen on port %d (address already in use)", e.port)
	case errors.Is(e.err, syscall.EACCES):
		return fmt.Sprintf("cannot listen on port %d (permission denied)", e.port)
	case errors.Is(e.err, syscall.EADDRNOTAVAIL):
		return "cannot use the interface address (address not available)"
	}
	return "cannot start the BitTorrent client: " + e.err.Error()
}

func (e *startError) Unwrap() error { return e.err }

// close stops the client, closes the extra listeners and then the storage,
// which releases the piece completion database.
func (s *session) close() error {
	var errs []error
	if s.cl != nil {
		errs = append(errs, s.cl.Close()...)
	}
	for _, l := range s.listeners {
		if err := l.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			errs = append(errs, err)
		}
	}
	if s.storage != nil {
		errs = append(errs, s.storage.Close())
	}
	return errors.Join(errs...)
}
