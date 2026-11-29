package httpx

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNonPublic(t *testing.T) {
	blocked := map[string]string{
		"127.0.0.1":                 "an address of this computer",
		"127.255.255.254":           "an address of this computer",
		"::1":                       "an address of this computer",
		"0.0.0.0":                   "an address of this computer",
		"::":                        "an address of this computer",
		"0.1.2.3":                   "an address of this network",
		"10.0.0.1":                  "an address on a private network",
		"10.255.255.255":            "an address on a private network",
		"172.16.0.1":                "an address on a private network",
		"172.31.255.255":            "an address on a private network",
		"192.168.1.10":              "an address on a private network",
		"fc00::1":                   "an address on a private network",
		"fd12:3456::1":              "an address on a private network",
		"100.64.0.1":                "an address on a private network",
		"100.127.255.255":           "an address on a private network",
		"169.254.169.254":           "a link-local address",
		"fe80::1":                   "a link-local address",
		"224.0.0.1":                 "a multicast address",
		"239.255.255.250":           "a multicast address",
		"ff02::1":                   "a multicast address",
		"255.255.255.255":           "a reserved or broadcast address",
		"240.0.0.1":                 "a reserved or broadcast address",
		"::ffff:127.0.0.1":          "an address of this computer",
		"::ffff:192.168.1.10":       "an address on a private network",
		"::ffff:169.254.169.254":    "a link-local address",
		"::ffff:100.64.0.1":         "an address on a private network",
		"::ffff:255.255.255.255":    "a reserved or broadcast address",
		"::ffff:0.0.0.0":            "an address of this computer",
		"::ffff:10.1.2.3":           "an address on a private network",
		"::ffff:172.16.5.4":         "an address on a private network",
		"::ffff:224.0.0.251":        "a multicast address",
		"fe80::1%en0":               "a link-local address",
		"::ffff:7f00:1":             "an address of this computer",
		"0000:0000:0000:0000::0001": "an address of this computer",
	}
	for s, want := range blocked {
		if got := NonPublic(netip.MustParseAddr(s)); got != want {
			t.Errorf("NonPublic(%s) = %q, want %q", s, got, want)
		}
	}
	for _, s := range []string{
		"1.1.1.1", "8.8.8.8", "93.184.216.34", "172.15.255.255", "172.32.0.1", "100.63.255.255", "100.128.0.1",
		"169.253.255.255", "192.167.1.1", "223.255.255.255", "2606:4700::1111", "2001:4860:4860::8888", "::ffff:1.1.1.1",
	} {
		if got := NonPublic(netip.MustParseAddr(s)); got != "" {
			t.Errorf("NonPublic(%s) = %q, want public", s, got)
		}
	}
	if got := NonPublic(netip.Addr{}); got == "" {
		t.Error("the zero address counts as public")
	}
}

func TestPublicOnly(t *testing.T) {
	err := PublicOnly(netip.MustParseAddrPort("[::ffff:192.168.1.10]:80"))
	var blocked *BlockedAddressError
	if !errors.As(err, &blocked) || blocked.Addr != netip.MustParseAddr("192.168.1.10") || blocked.Reason != "an address on a private network" {
		t.Fatalf("PublicOnly = %v", err)
	}
	if err := PublicOnly(netip.MustParseAddrPort("1.1.1.1:443")); err != nil {
		t.Errorf("PublicOnly(1.1.1.1) = %v", err)
	}
}

func TestAddressCheckRefusesLoopback(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()

	c := newClient(Options{AddressCheck: PublicOnly})
	_, err := c.Get(t.Context(), srv.URL+"/x.torrent?key=secret")
	var blocked *BlockedAddressError
	if !errors.As(err, &blocked) || blocked.Addr != netip.MustParseAddr("127.0.0.1") || blocked.Redirect {
		t.Fatalf("Get = %v", err)
	}
	if hits.Load() != 0 {
		t.Errorf("the server got %d requests", hits.Load())
	}
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("error shows the query: %v", err)
	}

	// A name that resolves to the refused address is refused the same way.
	u, _ := url.Parse(srv.URL)
	_, err = c.Get(t.Context(), "http://localhost:"+u.Port()+"/x.torrent")
	if !errors.As(err, &blocked) || NonPublic(blocked.Addr) != "an address of this computer" {
		t.Fatalf("Get by name = %v", err)
	}

	if _, err := newClient(Options{}).Get(t.Context(), srv.URL); err != nil {
		t.Errorf("without a check: %v", err)
	}
}

func TestAddressCheckCoversRedirects(t *testing.T) {
	var privateHits atomic.Int32
	private := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { privateHits.Add(1) }))
	defer private.Close()
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, private.URL+"/x.torrent", http.StatusFound)
	}))
	defer public.Close()

	privatePort := netip.MustParseAddrPort(private.Listener.Addr().String()).Port()
	check := func(ap netip.AddrPort) error {
		if ap.Port() == privatePort {
			return &BlockedAddressError{Addr: ap.Addr(), Reason: "an address on a private network"}
		}
		return nil
	}
	c := newClient(Options{AddressCheck: check})
	_, err := c.Get(t.Context(), public.URL+"/start")
	var blocked *BlockedAddressError
	if !errors.As(err, &blocked) || !blocked.Redirect {
		t.Fatalf("Get = %v", err)
	}
	if !strings.Contains(err.Error(), "refused after a redirect") {
		t.Errorf("error = %v", err)
	}
	if privateHits.Load() != 0 {
		t.Errorf("the private server got %d requests", privateHits.Load())
	}
}

func TestAddressCheckNeedsHTTPTransport(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("New accepted an AddressCheck with a transport it cannot guard")
		}
	}()
	New(Options{AddressCheck: PublicOnly, Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, nil })})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
