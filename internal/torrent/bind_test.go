package torrent

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"
)

func TestResolveTarget(t *testing.T) {
	v4 := netip.MustParseAddr("10.0.0.2")
	ll := netip.MustParseAddr("fe80::1")
	v6 := netip.MustParseAddr("fd00::2")
	tests := []struct {
		name   string
		info   InterfaceInfo
		err    error
		want   bindTarget
		reason string
	}{
		{"missing", InterfaceInfo{}, errors.New("no such interface"), bindTarget{}, "interface wg0 not found"},
		{"down", InterfaceInfo{Name: "wg0", Addrs: []netip.Addr{v4}}, nil, bindTarget{}, "interface wg0 is down"},
		{"link-local only", InterfaceInfo{Name: "wg0", Up: true, Addrs: []netip.Addr{ll}}, nil, bindTarget{}, "interface wg0 has no usable address"},
		{"both", InterfaceInfo{Name: "wg0", Index: 7, Up: true, Addrs: []netip.Addr{ll, v6, v4}}, nil, bindTarget{"wg0", 7, v4, v6}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, reason := resolveTarget("wg0", tt.info, tt.err)
			if !got.equal(tt.want) || reason != tt.reason {
				t.Fatalf("got %+v %q, want %+v %q", got, reason, tt.want, tt.reason)
			}
		})
	}
}

func TestBinderSocketsUseInterface(t *testing.T) {
	lo := loopbackName(t)
	info, err := SystemInterface(lo)
	if err != nil {
		t.Fatal(err)
	}
	target, reason := resolveTarget(lo, info, nil)
	if reason != "" {
		t.Fatal(reason)
	}
	b := newBinder(target, testLogger())

	ln, err := b.listenTCP("tcp4", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if ap := netip.MustParseAddrPort(ln.Addr().String()); ap.Addr() != target.ip4 {
		t.Fatalf("listener on %v, want %v", ap, target.ip4)
	}
	accepted := make(chan struct{})
	go func() {
		defer close(accepted)
		if c, err := ln.Accept(); err == nil {
			_ = c.Close()
		}
	}()
	conn, err := b.dialContext(context.Background(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if ap := netip.MustParseAddrPort(conn.LocalAddr().String()); ap.Addr() != target.ip4 {
		t.Fatalf("dialled from %v", ap)
	}
	_ = conn.Close()
	<-accepted

	pc, err := b.listenPacket("udp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	if ap := netip.MustParseAddrPort(pc.LocalAddr().String()); ap.Addr() != target.ip4 {
		t.Fatalf("packet conn on %v", ap)
	}
	_ = pc.Close()

	if b.sockets.Load() < 3 {
		t.Fatalf("sockets through the binder = %d", b.sockets.Load())
	}
	if b.deviceBound.Load() == 0 && !b.degraded.Load() {
		t.Fatal("device binding neither applied nor reported as degraded")
	}
}

func TestBoundEngineDownloadsOverLoopback(t *testing.T) {
	lo := loopbackName(t)
	s, mi, _, _ := seeder(t, movie)

	l := newEnv(t)
	l.cfg.BindInterface = lo
	l.start()
	ns := l.m.NetworkStatus()
	if !ns.Up || ns.Interface != lo {
		t.Fatalf("network status %+v", ns)
	}
	for _, a := range l.m.ListenAddrs() {
		ap, err := netip.ParseAddrPort(a)
		if err != nil || !ap.Addr().IsLoopback() {
			t.Fatalf("listening on %q, want only loopback", a)
		}
	}
	id, err := l.m.Add(t.Context(), AddRequest{Magnet: magnetOf(mi)})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.m.AddPeer(id, peerAddr(t, s)); err != nil {
		t.Fatal(err)
	}
	l.waitEvent(EventCompleted, id, 1)

	var b *binder
	_ = l.m.call(func() error { b = l.m.sess.binder; return nil })
	// uTP/DHT socket, TCP listener and at least one outgoing peer dial.
	if b.sockets.Load() < 3 {
		t.Fatalf("sockets through the binder = %d", b.sockets.Load())
	}
	if b.degraded.Load() != l.m.NetworkStatus().Degraded {
		t.Fatal("degraded state not reported")
	}
}

func TestMissingInterfaceKeepsEngineDown(t *testing.T) {
	l := newEnv(t)
	l.cfg.BindInterface = "nonexistent-if0"
	l.start()
	ns := l.m.NetworkStatus()
	if ns.Up || ns.Reason != "interface nonexistent-if0 not found" {
		t.Fatalf("network status %+v", ns)
	}
	l.waitEvent(EventNetworkDown, "", 1)
	id, err := l.m.Add(t.Context(), AddRequest{Magnet: "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"})
	if err != nil {
		t.Fatal(err)
	}
	if st := l.status(id); st.State != StateNetworkDown || st.Err != ns.Reason {
		t.Fatalf("status %+v", st)
	}
	_ = l.m.call(func() error {
		if l.m.sess != nil {
			t.Error("client created without an interface")
		}
		return nil
	})
	if addrs := l.m.ListenAddrs(); len(addrs) != 0 {
		t.Fatalf("listening on %v", addrs)
	}
	// Pausing and resuming work while down.
	if err := l.m.Pause(id); err != nil {
		t.Fatal(err)
	}
	if st := l.status(id); st.State != StatePaused {
		t.Fatalf("state %v", st.State)
	}
}

// fakeInterfaces serves a mutable view of the loopback interface.
type fakeInterfaces struct {
	mu   sync.Mutex
	info InterfaceInfo
	err  error
}

func (f *fakeInterfaces) lookup(string) (InterfaceInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.info, f.err
}

func (f *fakeInterfaces) set(info InterfaceInfo, err error) {
	f.mu.Lock()
	f.info, f.err = info, err
	f.mu.Unlock()
}

func TestWatcherStopsAndRebuildsClient(t *testing.T) {
	lo := loopbackName(t)
	sys, err := SystemInterface(lo)
	if err != nil {
		t.Fatal(err)
	}
	v4only := sys
	v4only.Addrs = nil
	for _, a := range sys.Addrs {
		if a.Is4() {
			v4only.Addrs = append(v4only.Addrs, a)
		}
	}
	fake := &fakeInterfaces{info: v4only}

	s, mi, _, _ := seeder(t, movie)
	l := newEnv(t)
	l.cfg.BindInterface = "vpn0"
	l.lookup = fake.lookup
	l.start()
	if ns := l.m.NetworkStatus(); !ns.Up || ns.ListenPort == 0 {
		t.Fatalf("network status %+v", ns)
	}
	id, err := l.m.Add(t.Context(), AddRequest{Magnet: magnetOf(mi)})
	if err != nil {
		t.Fatal(err)
	}

	fake.set(InterfaceInfo{}, errors.New("gone"))
	l.checkNetwork()
	l.waitEvent(EventNetworkDown, "", 1)
	if st := l.status(id); st.State != StateNetworkDown || st.Err != "interface vpn0 not found" {
		t.Fatalf("status while down %+v", st)
	}
	if ns := l.m.NetworkStatus(); ns.Up || ns.Reason != "interface vpn0 not found" || ns.ListenPort != 0 {
		t.Fatalf("network status %+v", ns)
	}
	if len(l.m.ListenAddrs()) != 0 {
		t.Fatal("client still running")
	}
	l.checkNetwork()
	if l.seen(EventNetworkDown, "") != 1 {
		t.Fatal("repeated down event")
	}

	fake.set(v4only, nil)
	l.checkNetwork()
	l.waitEvent(EventNetworkUp, "", 1)
	if st := l.status(id); st.State != StateMetadata {
		t.Fatalf("status after return %+v", st)
	}
	if err := l.m.AddPeer(id, peerAddr(t, s)); err != nil {
		t.Fatal(err)
	}
	l.waitEvent(EventCompleted, id, 1)

	// An address change restarts the client on the new addresses: here the
	// interface gains its IPv6 address.
	if len(sys.Addrs) == len(v4only.Addrs) {
		t.Log("loopback has no IPv6 address; address change not exercised")
		return
	}
	fake.set(sys, nil)
	l.checkNetwork()
	l.waitEvent(EventNetworkDown, "", 2)
	l.waitEvent(EventNetworkUp, "", 2)
	if st := l.status(id); st.State != StateSeeding {
		t.Fatalf("status after address change %+v", st)
	}
}
