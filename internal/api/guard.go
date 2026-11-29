package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Limits on wrong passwords: after maxFailures within failureWindow from
// one client address, that address is refused for blockDuration.
const (
	maxFailures   = 5
	failureWindow = time.Minute
	blockDuration = time.Minute
	// maxTracked bounds the number of client addresses remembered.
	maxTracked = 4096
)

const healthPath = "/api/v1/health"

// guard runs the checks every request passes, then the endpoint.
func (s *Server) guard(w http.ResponseWriter, r *http.Request) {
	if !s.hostAllowed(r.Host) {
		writeError(w, http.StatusForbidden, "forbidden_host", "the Host header does not name this server")
		return
	}
	if r.Method == http.MethodOptions {
		writeError(w, http.StatusForbidden, "preflight_refused", "cross-origin requests are not allowed")
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && !sameOrigin(origin, r.Host) {
		writeError(w, http.StatusForbidden, "forbidden_origin", "requests from web pages of other sites are not allowed")
		return
	}
	if r.URL.Path != healthPath && !s.authorized(w, r) {
		return
	}
	if r.Method == http.MethodPost || r.Method == http.MethodDelete {
		if !jsonBody(r) {
			writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "a request body must be sent as Content-Type: application/json")
			return
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
	s.mux.ServeHTTP(w, r)
}

// hostAllowed reports whether host, a Host header, names this server: the
// listen address, localhost, 127.0.0.1, [::1] or a name of
// api.allowed_hosts, each with the server's port. When the server listens
// on every address, any literal IP address with the port is allowed too.
// No other host name is, so a web page whose name resolves to this machine
// cannot reach it.
func (s *Server) hostAllowed(host string) bool {
	h, port, err := net.SplitHostPort(host)
	if err != nil || port != s.port {
		return false
	}
	h = strings.ToLower(h)
	if h == "localhost" || s.allowed[h] {
		return true
	}
	ip, err := netip.ParseAddr(h)
	if err != nil {
		return false
	}
	if ip == netip.AddrFrom4([4]byte{127, 0, 0, 1}) || ip == netip.IPv6Loopback() {
		return true
	}
	lh, _, err := net.SplitHostPort(s.listen)
	if err != nil {
		return false
	}
	listenIP, err := netip.ParseAddr(lh)
	if err != nil {
		return false
	}
	return listenIP.IsUnspecified() || listenIP.Unmap() == ip.Unmap()
}

// sameOrigin reports whether an Origin header names the same http host
// and port as the request's Host header.
func sameOrigin(origin, host string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, host)
}

// jsonBody reports whether a POST or DELETE request's body is acceptable:
// declared as JSON, or absent with no other type declared.
func jsonBody(r *http.Request) bool {
	ct := r.Header.Get("Content-Type")
	if ct == "" {
		return r.ContentLength == 0
	}
	mt, _, err := mime.ParseMediaType(ct)
	return err == nil && mt == "application/json"
}

// authorized checks the password, writing the error answer when the
// request may not proceed.
func (s *Server) authorized(w http.ResponseWriter, r *http.Request) bool {
	if !s.password.IsSet() {
		return true
	}
	client := clientAddr(r)
	if wait := s.limiter.blocked(client); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Round(time.Second).Seconds())))
		writeError(w, http.StatusTooManyRequests, "too_many_attempts", "too many wrong passwords; try again in a minute")
		return false
	}
	given, ok := password(r)
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="torremancer"`)
		writeError(w, http.StatusUnauthorized, "unauthorized", "this server needs a password: send Authorization: Bearer <password>")
		return false
	}
	if !equalSecret(given, s.password.Reveal()) {
		s.limiter.fail(client)
		s.log.Warn("api: wrong password", "client", client)
		w.Header().Set("WWW-Authenticate", `Bearer realm="torremancer"`)
		writeError(w, http.StatusUnauthorized, "unauthorized", "the password is wrong")
		return false
	}
	return true
}

// password returns the password of a Bearer or Basic Authorization header.
func password(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	if scheme, rest, ok := strings.Cut(h, " "); ok && strings.EqualFold(scheme, "Bearer") {
		return strings.TrimSpace(rest), true
	}
	if _, pw, ok := r.BasicAuth(); ok {
		return pw, true
	}
	return "", false
}

// equalSecret compares in time that depends on neither the content nor
// the length of the values.
func equalSecret(a, b string) bool {
	ha, hb := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

func clientAddr(r *http.Request) string {
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return h
	}
	return r.RemoteAddr
}

// limiter counts wrong passwords per client address.
type limiter struct {
	now     func() time.Time
	mu      sync.Mutex
	clients map[string]*attempts
}

type attempts struct {
	failures []time.Time
	until    time.Time
}

func newLimiter(now func() time.Time) *limiter {
	return &limiter{now: now, clients: map[string]*attempts{}}
}

// blocked returns how long client is still refused; 0 when it is not.
func (l *limiter) blocked(client string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.clients[client]
	if a == nil {
		return 0
	}
	return max(a.until.Sub(l.now()), 0)
}

// fail records a wrong password from client.
func (l *limiter) fail(client string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.forgetOld(now)
	a := l.clients[client]
	if a == nil {
		a = &attempts{}
		l.clients[client] = a
	}
	kept := a.failures[:0]
	for _, t := range a.failures {
		if now.Sub(t) < failureWindow {
			kept = append(kept, t)
		}
	}
	kept = append(kept, now)
	a.failures = kept
	if len(a.failures) >= maxFailures {
		a.until = now.Add(blockDuration)
		a.failures = nil
	}
}

// forgetOld drops clients with no recent failure and no block, then any
// beyond maxTracked. It is called with mu held.
func (l *limiter) forgetOld(now time.Time) {
	for c, a := range l.clients {
		recent := len(a.failures) > 0 && now.Sub(a.failures[len(a.failures)-1]) < failureWindow
		if !recent && !a.until.After(now) {
			delete(l.clients, c)
		}
	}
	for c := range l.clients {
		if len(l.clients) < maxTracked {
			break
		}
		delete(l.clients, c)
	}
}
