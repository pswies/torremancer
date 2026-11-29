package httpx

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// AddressCheck decides whether a connection to addr may be opened. It
// returns nil to allow it, or a new *BlockedAddressError to refuse it.
type AddressCheck func(addr netip.AddrPort) error

// BlockedAddressError reports a connection refused by Options.AddressCheck.
type BlockedAddressError struct {
	// Addr is the refused address, with IPv4-mapped IPv6 addresses given
	// as IPv4.
	Addr netip.Addr
	// Reason says what kind of address Addr is, such as "an address on a
	// private network".
	Reason string
	// Redirect is set when a redirect, not the requested URL, led to Addr.
	Redirect bool
}

func (e *BlockedAddressError) Error() string {
	via := ""
	if e.Redirect {
		via = " after a redirect"
	}
	return fmt.Sprintf("connection to %s refused%s: %s", e.Addr, via, e.Reason)
}

var (
	thisNetwork  = netip.MustParsePrefix("0.0.0.0/8")
	sharedSpace  = netip.MustParsePrefix("100.64.0.0/10")
	reservedIPv4 = netip.MustParsePrefix("240.0.0.0/4")
)

// NonPublic says why a is not an address on the public internet, as a
// phrase such as "an address on a private network", or returns "" when it
// is public. 100.64.0.0/10 (carrier-grade NAT, also used by Tailscale)
// counts as private; 240.0.0.0/4, which holds the broadcast address
// 255.255.255.255, counts as reserved.
func NonPublic(a netip.Addr) string {
	a = a.Unmap()
	switch {
	case !a.IsValid():
		return "an invalid address"
	case a.IsLoopback(), a.IsUnspecified():
		return "an address of this computer"
	case a.Is4() && thisNetwork.Contains(a):
		return "an address of this network"
	case a.IsPrivate(), a.Is4() && sharedSpace.Contains(a):
		return "an address on a private network"
	case a.IsLinkLocalUnicast():
		return "a link-local address"
	case a.IsMulticast():
		return "a multicast address"
	case a.Is4() && reservedIPv4.Contains(a):
		return "a reserved or broadcast address"
	}
	return ""
}

// PublicOnly is an AddressCheck that refuses every address NonPublic
// describes.
func PublicOnly(addr netip.AddrPort) error {
	if reason := NonPublic(addr.Addr()); reason != "" {
		return &BlockedAddressError{Addr: addr.Addr().Unmap(), Reason: reason}
	}
	return nil
}

// guardTransport returns a copy of base whose connections are checked by
// check once the host name is resolved, so redirects and names that
// resolve to refused addresses are covered too. The copy uses no proxy,
// since a proxy would open the real connection out of check's sight.
func guardTransport(base http.RoundTripper, check AddressCheck) *http.Transport {
	ht, ok := base.(*http.Transport)
	if !ok {
		panic("httpx: Options.AddressCheck needs Options.Transport to be nil or an *http.Transport")
	}
	t := ht.Clone()
	t.Proxy = nil
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return fmt.Errorf("checking address %q: %w", address, err)
			}
			return check(ap)
		},
	}
	t.DialContext = dialer.DialContext
	t.Dial = nil    //nolint:staticcheck // cleared so that DialContext opens every connection
	t.DialTLS = nil //nolint:staticcheck // as above
	t.DialTLSContext = nil
	return t
}
