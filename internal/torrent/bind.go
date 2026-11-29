package torrent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/anacrolix/dht/v2"
)

// InterfaceInfo describes a network interface as the binding watcher sees
// it.
type InterfaceInfo struct {
	Name  string
	Index int
	Up    bool
	Addrs []netip.Addr
}

// InterfaceLookup returns the named interface. An error means the interface
// does not exist.
type InterfaceLookup func(name string) (InterfaceInfo, error)

// SystemInterface looks the interface up in the operating system.
func SystemInterface(name string) (InterfaceInfo, error) {
	ifi, err := net.InterfaceByName(name)
	if err != nil {
		return InterfaceInfo{}, err
	}
	info := InterfaceInfo{Name: ifi.Name, Index: ifi.Index, Up: ifi.Flags&net.FlagUp != 0}
	addrs, err := ifi.Addrs()
	if err != nil {
		return InterfaceInfo{}, err
	}
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if addr, ok := netip.AddrFromSlice(ip); ok {
			info.Addrs = append(info.Addrs, addr.Unmap())
		}
	}
	return info, nil
}

// bindTarget is the interface and the addresses sockets are bound to.
type bindTarget struct {
	name     string
	index    int
	ip4, ip6 netip.Addr
}

func (t bindTarget) equal(o bindTarget) bool {
	return t.name == o.name && t.index == o.index && t.ip4 == o.ip4 && t.ip6 == o.ip6
}

// resolveTarget picks the first IPv4 address and the first IPv6 address
// that is not link-local. reason explains why the interface is unusable;
// it is empty when the target is usable.
func resolveTarget(name string, info InterfaceInfo, err error) (target bindTarget, reason string) {
	if err != nil {
		return bindTarget{}, fmt.Sprintf("interface %s not found", name)
	}
	if !info.Up {
		return bindTarget{}, fmt.Sprintf("interface %s is down", name)
	}
	target = bindTarget{name: info.Name, index: info.Index}
	for _, a := range info.Addrs {
		a = a.Unmap()
		switch {
		case a.IsUnspecified():
		case a.Is4() && !target.ip4.IsValid():
			target.ip4 = a
		case a.Is6() && !a.IsLinkLocalUnicast() && !target.ip6.IsValid():
			target.ip6 = a
		}
	}
	if !target.ip4.IsValid() && !target.ip6.IsValid() {
		return bindTarget{}, fmt.Sprintf("interface %s has no usable address", name)
	}
	return target, ""
}

// binder creates sockets bound to one interface: to its address through the
// local address of every listen and dial, and to the device itself through
// bindToDevice in the socket's Control hook, so the kernel routes the
// traffic out of that interface or drops it.
//
// When the operating system refuses device binding for lack of privilege
// (EPERM or EACCES, seen on Linux without CAP_NET_RAW), sockets stay bound
// to the address only and the binder reports itself as degraded.
type binder struct {
	target   bindTarget
	log      *slog.Logger
	resolver *net.Resolver

	degraded atomic.Bool
	// sockets counts sockets created through the binder.
	sockets atomic.Int64
	// deviceBound counts sockets the device binding succeeded on.
	deviceBound atomic.Int64
}

func newBinder(target bindTarget, log *slog.Logger) *binder {
	b := &binder{target: target, log: log}
	// DNS for trackers, webseeds and DHT bootstrap nodes goes through the
	// pure-Go resolver over bound sockets, so lookups leave through the
	// interface too.
	b.resolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			return b.dialContext(ctx, network, address)
		},
	}
	return b
}

func (b *binder) control(network, _ string, c syscall.RawConn) error {
	b.sockets.Add(1)
	var opErr error
	if err := c.Control(func(fd uintptr) {
		opErr = bindToDevice(int(fd), network, b.target.name, b.target.index) //nolint:gosec // file descriptors fit in int
	}); err != nil {
		return err
	}
	switch {
	case opErr == nil:
		b.deviceBound.Add(1)
		return nil
	case errors.Is(opErr, syscall.EPERM) || errors.Is(opErr, syscall.EACCES):
		if b.degraded.CompareAndSwap(false, true) {
			b.log.Warn("binding sockets to the interface device is not permitted; binding to its addresses only",
				"interface", b.target.name, "err", opErr)
		}
		return nil
	default:
		return fmt.Errorf("binding socket to %s: %w", b.target.name, opErr)
	}
}

// local returns the bound address of the family of ip.
func (b *binder) local(ip netip.Addr) (netip.Addr, bool) {
	if ip.Unmap().Is4() {
		return b.target.ip4, b.target.ip4.IsValid()
	}
	return b.target.ip6, b.target.ip6.IsValid()
}

// familyNetwork turns "tcp" or "udp" into the variant for ip's family.
func familyNetwork(network string, ip netip.Addr) string {
	base := strings.TrimRight(network, "46")
	if ip.Unmap().Is4() {
		return base + "4"
	}
	return base + "6"
}

func (b *binder) netDialer(network string, local netip.Addr) *net.Dialer {
	d := &net.Dialer{Control: b.control, FallbackDelay: -1, Timeout: 30 * time.Second}
	if strings.HasPrefix(network, "udp") {
		d.LocalAddr = net.UDPAddrFromAddrPort(netip.AddrPortFrom(local, 0))
	} else {
		d.LocalAddr = net.TCPAddrFromAddrPort(netip.AddrPortFrom(local, 0))
	}
	return d
}

// dialContext dials addr from the bound address of the matching family,
// resolving a host name through the bound resolver.
func (b *binder) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else {
		ips, err = b.resolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
	}
	lastErr := fmt.Errorf("no address of %s matches the address families of interface %s", host, b.target.name)
	for _, ip := range ips {
		ip = ip.Unmap()
		local, ok := b.local(ip)
		if !ok {
			continue
		}
		n := familyNetwork(network, ip)
		conn, err := b.netDialer(n, local).DialContext(ctx, n, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// tcpDialer returns a dialer bound to the address of the given family
// ("tcp4" or "tcp6"), for peer connections.
func (b *binder) tcpDialer(network string) *net.Dialer {
	local := b.target.ip4
	if network == "tcp6" {
		local = b.target.ip6
	}
	d := b.netDialer(network, local)
	d.KeepAlive = -1 // the peer protocol has its own keep-alives
	d.Timeout = 0    // the library bounds each dial with its context
	return d
}

// listenPacket opens a UDP socket on the bound address of the family the
// network names; any host in addr is replaced by that address.
func (b *binder) listenPacket(network, addr string) (net.PacketConn, error) {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	local, n, err := b.pick(network, "udp")
	if err != nil {
		return nil, err
	}
	lc := net.ListenConfig{Control: b.control}
	return lc.ListenPacket(context.Background(), n, net.JoinHostPort(local.String(), port))
}

// listenTCP opens a TCP listener on the bound address of network's family.
func (b *binder) listenTCP(network string, port int) (net.Listener, error) {
	local, n, err := b.pick(network, "tcp")
	if err != nil {
		return nil, err
	}
	lc := net.ListenConfig{Control: b.control, KeepAlive: -1}
	return lc.Listen(context.Background(), n, net.JoinHostPort(local.String(), strconv.Itoa(port)))
}

// pick chooses the bound address for network: the named family for "x4" and
// "x6", IPv4 first otherwise.
func (b *binder) pick(network, base string) (netip.Addr, string, error) {
	switch {
	case strings.HasSuffix(network, "6"):
		if b.target.ip6.IsValid() {
			return b.target.ip6, base + "6", nil
		}
	case strings.HasSuffix(network, "4"):
		if b.target.ip4.IsValid() {
			return b.target.ip4, base + "4", nil
		}
	default:
		if b.target.ip4.IsValid() {
			return b.target.ip4, base + "4", nil
		}
		if b.target.ip6.IsValid() {
			return b.target.ip6, base + "6", nil
		}
	}
	return netip.Addr{}, "", fmt.Errorf("interface %s has no address for %s", b.target.name, network)
}

// listenHost is the library's ListenHost hook.
func (b *binder) listenHost(network string) string {
	if strings.Contains(network, "6") {
		return b.target.ip6.String()
	}
	return b.target.ip4.String()
}

// dhtStartingNodes resolves the default DHT bootstrap hosts through the
// bound resolver.
func (b *binder) dhtStartingNodes(network string) dht.StartingNodesGetter {
	return func() ([]dht.Addr, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out []dht.Addr
		for _, hp := range dht.DefaultGlobalBootstrapHostPorts {
			host, port, err := net.SplitHostPort(hp)
			if err != nil {
				continue
			}
			p, err := strconv.ParseUint(port, 10, 16)
			if err != nil {
				continue
			}
			ips, err := b.resolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				continue
			}
			for _, ip := range ips {
				ip = ip.Unmap()
				if ip.Is4() != !strings.Contains(network, "6") {
					continue
				}
				out = append(out, dht.NewAddr(net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, uint16(p)))))
			}
		}
		if len(out) == 0 {
			return nil, errors.New("no DHT bootstrap node resolved")
		}
		return out, nil
	}
}

// resolveUDPTrackers returns the tracker URLs with the host of every UDP
// tracker replaced by its addresses, resolved through the bound resolver.
// The library resolves UDP tracker hosts with the system resolver, which
// would bypass the interface. Unresolvable UDP trackers are left out.
func (b *binder) resolveUDPTrackers(ctx context.Context, urls []string) []string {
	var out []string
	for _, raw := range urls {
		scheme, rest, ok := strings.Cut(raw, "://")
		if !ok || !strings.HasPrefix(strings.ToLower(scheme), "udp") {
			out = append(out, raw)
			continue
		}
		hostport, path, _ := strings.Cut(rest, "/")
		host, port, err := net.SplitHostPort(hostport)
		if err != nil {
			continue
		}
		if _, err := netip.ParseAddr(host); err == nil {
			out = append(out, raw)
			continue
		}
		ips, err := b.resolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			b.log.Debug("resolving tracker", "host", host, "err", err)
			continue
		}
		for _, ip := range ips {
			if _, ok := b.local(ip); ok {
				out = append(out, scheme+"://"+net.JoinHostPort(ip.Unmap().String(), port)+"/"+path)
			}
		}
	}
	return out
}
