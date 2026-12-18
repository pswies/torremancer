package torrent

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// serveBytes serves body with status code to every request.
func serveBytes(t *testing.T, code int, body []byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAddUnreadableTorrentFile(t *testing.T) {
	mi, _ := movie.build(t, t.TempDir())
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		t.Fatal(err)
	}
	whole := buf.Bytes()

	tests := []struct {
		name string
		body []byte
	}{
		{"cut off", whole[:len(whole)/2]},
		{"web page", []byte("<html><body>Not found</body></html>")},
	}
	l := newEnv(t)
	l.start()
	for _, tt := range tests {
		srv := serveBytes(t, http.StatusOK, tt.body)
		id, err := l.m.Add(t.Context(), AddRequest{TorrentURL: srv.URL + "/x.torrent"})
		if !errors.Is(err, ErrTorrentFile) || id != "" {
			t.Fatalf("%s: Add = %q, %v", tt.name, id, err)
		}
		if !strings.HasPrefix(err.Error(), "the site sent an incomplete or unreadable torrent file: ") {
			t.Errorf("%s: err = %v", tt.name, err)
		}
	}
	if len(l.m.Snapshot()) != 0 {
		t.Errorf("downloads listed: %+v", l.m.Snapshot())
	}
}

func TestAddTorrentFileFetchFails(t *testing.T) {
	failing := serveBytes(t, http.StatusInternalServerError, nil)
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()

	l := newEnv(t)
	l.start()
	for name, u := range map[string]string{"status 500": failing.URL + "/x.torrent", "connection refused": gone.URL + "/x.torrent"} {
		_, err := l.m.Add(t.Context(), AddRequest{TorrentURL: u})
		if !errors.Is(err, ErrTorrentFile) || !strings.HasPrefix(err.Error(), "fetching torrent file: ") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
