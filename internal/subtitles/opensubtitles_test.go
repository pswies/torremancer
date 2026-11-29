package subtitles

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/version"
)

const (
	testAPIKey   = "test-api-key"
	testUsername = "user-SECRET-name"
	testPassword = "pass-SECRET-word"
)

var testCreds = config.OpenSubtitles{
	APIKey:   config.Secret(testAPIKey),
	Username: config.Secret(testUsername),
	Password: config.Secret(testPassword),
}

// loginToken is the token in testdata/opensubtitles/login.json.
const loginToken = "test-login-token"

func newTestOpenSubtitles(t *testing.T, srv *testServer, creds config.OpenSubtitles, clock *fakeClock, logs *logBuffer) *OpenSubtitles {
	t.Helper()
	opts := ProviderOptions{BaseURL: srv.URL + "/api/v1", Now: clock.Now}
	if logs != nil {
		opts.Logger = testLogger(logs)
	}
	return NewOpenSubtitles(testClient(), creds, opts)
}

func TestOpenSubtitlesSearchEpisode(t *testing.T) {
	srv := newTestServer(t, map[string]http.HandlerFunc{
		"POST /api/v1/login":    serveBytes("application/json", readFixture(t, "opensubtitles/login.json")),
		"GET /api/v1/subtitles": serveBytes("application/json", readFixture(t, "opensubtitles/search.json")),
	})
	clock := &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	p := newTestOpenSubtitles(t, srv, testCreds, clock, nil)
	cands, err := p.Search(t.Context(), Request{
		Language: "fr", Kind: release.KindEpisode, Title: "The Beverly Hillbillies", Season: 1, Episode: 5,
		IMDbID: "tt0055662", FileHash: "8E245D9679D31E12",
	})
	if err != nil {
		t.Fatal(err)
	}
	reqs := srv.recorded()
	if len(reqs) != 2 || reqs[0].Path != "/api/v1/login" || reqs[1].Path != "/api/v1/subtitles" {
		t.Fatalf("requests = %+v", reqs)
	}
	var login map[string]string
	if err := json.Unmarshal([]byte(reqs[0].Body), &login); err != nil || login["username"] != testUsername || login["password"] != testPassword {
		t.Errorf("login body = %s", reqs[0].Body)
	}
	search := reqs[1]
	if want := "episode_number=5&languages=fr&moviehash=8e245d9679d31e12&parent_imdb_id=55662&season_number=1"; search.Query != want {
		t.Errorf("query = %s\nwant    %s", search.Query, want)
	}
	if got := search.Header.Get("Api-Key"); got != testAPIKey {
		t.Errorf("Api-Key header = %q", got)
	}
	if got := search.Header.Get("Authorization"); got != "Bearer "+loginToken {
		t.Errorf("Authorization header = %q", got)
	}
	if got := search.Header.Get("User-Agent"); got != "torremancer v"+version.Version {
		t.Errorf("User-Agent = %q", got)
	}
	if len(cands) != 2 {
		t.Fatalf("got %d candidates", len(cands))
	}
	first, second := cands[0], cands[1]
	if first.Ref != "9443515" || !first.HashMatch || first.HearingImpaired || first.Downloads != 147 ||
		first.Season != 1 || first.Episode != 5 || first.Year != 1962 || first.ProviderID != config.ProviderOpenSubtitles ||
		first.ReleaseName != "The Beverly Hillbillies S01E05 Welcome, Stranger (VO+STFR&EN)_track4" {
		t.Errorf("first = %+v", first)
	}
	if second.Ref != "1348525" || second.HashMatch || !second.HearingImpaired || second.ReleaseName != "S01E05" {
		t.Errorf("second = %+v", second)
	}
}

func TestOpenSubtitlesSearchMovieByTitle(t *testing.T) {
	srv := newTestServer(t, map[string]http.HandlerFunc{
		"GET /api/v1/subtitles": serveBytes("application/json", []byte(`{"data":[]}`)),
	})
	clock := &fakeClock{now: time.Now()}
	p := newTestOpenSubtitles(t, srv, config.OpenSubtitles{APIKey: testAPIKey}, clock, nil)
	if _, err := p.Search(t.Context(), Request{Language: "pt-br", Kind: release.KindMovie, Title: "Sintel", Year: 2010}); err != nil {
		t.Fatal(err)
	}
	reqs := srv.recorded()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v (no login without username)", reqs)
	}
	if want := "languages=pt-br&query=sintel&year=2010"; reqs[0].Query != want {
		t.Errorf("query = %s, want %s", reqs[0].Query, want)
	}
	if reqs[0].Header.Get("Authorization") != "" {
		t.Error("Authorization sent without login")
	}
	if _, err := p.Search(t.Context(), Request{Language: "en", Kind: release.KindMovie, IMDbID: "tt1727587"}); err != nil {
		t.Fatal(err)
	}
	if got := srv.recorded()[1].Query; got != "imdb_id=1727587&languages=en" {
		t.Errorf("query = %s", got)
	}
}

func TestOpenSubtitlesWithoutKey(t *testing.T) {
	srv := newTestServer(t, nil)
	var logs logBuffer
	p := newTestOpenSubtitles(t, srv, config.OpenSubtitles{}, &fakeClock{now: time.Now()}, &logs)
	for range 3 {
		cands, err := p.Search(t.Context(), Request{Language: "en", Title: "Sintel"})
		if err != nil || cands != nil {
			t.Fatalf("got %v %v", cands, err)
		}
	}
	if len(srv.recorded()) != 0 {
		t.Error("requests sent without an API key")
	}
	if n := strings.Count(logs.String(), "no API key"); n != 1 {
		t.Errorf("notice logged %d times:\n%s", n, logs.String())
	}
	if !strings.Contains(logs.String(), "level=INFO") {
		t.Errorf("notice not at info level: %s", logs.String())
	}
}

func TestOpenSubtitlesSkippedWithEmptyKeysInFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv(config.EnvOpenSubtitlesAPIKey, "")
	t.Setenv(config.EnvOpenSubtitlesUsername, "")
	t.Setenv(config.EnvOpenSubtitlesPassword, "")
	for _, name := range []string{config.EnvOpenSubtitlesAPIKey, config.EnvOpenSubtitlesUsername, config.EnvOpenSubtitlesPassword} {
		t.Setenv(config.FormerEnvName(name), "")
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	file := "[subtitles.opensubtitles]\napi_key = ''\nusername = ''\npassword = ''\n"
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	srv := newTestServer(t, nil)
	var logs logBuffer
	p := newTestOpenSubtitles(t, srv, cfg.Subtitles.OpenSubtitles, &fakeClock{now: time.Now()}, &logs)
	cands, err := p.Search(t.Context(), Request{Language: "en", Title: "Sintel"})
	if err != nil || cands != nil {
		t.Fatalf("got %v %v", cands, err)
	}
	if len(srv.recorded()) != 0 {
		t.Error("requests sent with an empty API key")
	}
	if !strings.Contains(logs.String(), "no API key") {
		t.Errorf("skip notice not logged:\n%s", logs.String())
	}
}

func TestOpenSubtitlesDownload(t *testing.T) {
	var srv *testServer
	srv = newTestServer(t, map[string]http.HandlerFunc{
		"POST /api/v1/download": func(w http.ResponseWriter, _ *http.Request) {
			var body map[string]any
			_ = json.Unmarshal(readFixture(t, "opensubtitles/download.json"), &body)
			body["link"] = srv.URL + "/file/ranger.srt"
			_ = json.NewEncoder(w).Encode(body)
		},
		"GET /file/ranger.srt": serveBytes("application/x-subrip", []byte(srtSample)),
	})
	p := newTestOpenSubtitles(t, srv, config.OpenSubtitles{APIKey: testAPIKey}, &fakeClock{now: time.Now()}, nil)
	data, name, err := p.Download(t.Context(), Candidate{Ref: "9443515"})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != srtSample || name != "the.lone.ranger.s01e03.webrip.x264-tbs.ettv.-eng.ro.srt" {
		t.Errorf("got %q %q", data, name)
	}
	req := srv.recorded()[0]
	if req.Body != `{"file_id":9443515}` || req.Header.Get("Content-Type") != "application/json" || req.Header.Get("Api-Key") != testAPIKey {
		t.Errorf("download request = %+v", req)
	}
	if _, _, err := p.Download(t.Context(), Candidate{Ref: "not-a-number"}); err == nil {
		t.Error("invalid file id accepted")
	}
}

func TestOpenSubtitlesQuota(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)}
	reset := clock.Now().Add(2 * time.Hour)
	var downloads atomic.Int32
	var srv *testServer
	srv = newTestServer(t, map[string]http.HandlerFunc{
		"POST /api/v1/download": func(w http.ResponseWriter, _ *http.Request) {
			downloads.Add(1)
			fmt.Fprintf(w, `{"link":%q,"file_name":"a.srt","requests":5,"remaining":0,"message":"","reset_time":"2 hours","reset_time_utc":%q}`,
				srv.URL+"/file/a.srt", reset.Format(time.RFC3339))
		},
		"GET /file/a.srt":       serveBytes("text/plain", []byte(srtSample)),
		"GET /api/v1/subtitles": serveBytes("application/json", []byte(`{"data":[]}`)),
	})
	p := newTestOpenSubtitles(t, srv, config.OpenSubtitles{APIKey: testAPIKey}, clock, nil)

	// The last allowed download still succeeds.
	if _, _, err := p.Download(t.Context(), Candidate{Ref: "1"}); err != nil {
		t.Fatal(err)
	}
	// Then the provider is skipped until the reset time.
	if _, _, err := p.Download(t.Context(), Candidate{Ref: "1"}); !errors.Is(err, ErrQuotaExhausted) {
		t.Fatalf("err = %v, want ErrQuotaExhausted", err)
	}
	cands, err := p.Search(t.Context(), Request{Language: "en", Title: "x"})
	if err != nil || cands != nil {
		t.Fatalf("search during exhausted quota: %v %v", cands, err)
	}
	if n := len(srv.recorded()); n != 2 {
		t.Fatalf("requests during exhausted quota: %d total, want 2", n)
	}
	clock.Advance(2*time.Hour + time.Second)
	if _, err := p.Search(t.Context(), Request{Language: "en", Title: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.Download(t.Context(), Candidate{Ref: "1"}); err != nil {
		t.Fatalf("after reset: %v", err)
	}
	if downloads.Load() != 2 {
		t.Errorf("download calls = %d, want 2", downloads.Load())
	}
}

func TestOpenSubtitlesQuotaErrorResponse(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)}
	srv := newTestServer(t, map[string]http.HandlerFunc{
		"POST /api/v1/download": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotAcceptable)
			fmt.Fprint(w, `{"requests":6,"remaining":-1,"message":"You have downloaded your allowed 5 subtitles for 24h.Your quota will be renewed in 03 hours","reset_time":"03 hours","reset_time_utc":"2026-03-01T13:00:00.000Z"}`)
		},
	})
	p := newTestOpenSubtitles(t, srv, config.OpenSubtitles{APIKey: testAPIKey}, clock, nil)
	if _, _, err := p.Download(t.Context(), Candidate{Ref: "1"}); !errors.Is(err, ErrQuotaExhausted) {
		t.Fatalf("err = %v, want ErrQuotaExhausted", err)
	}
	clock.Advance(2 * time.Hour)
	if _, _, err := p.Download(t.Context(), Candidate{Ref: "1"}); !errors.Is(err, ErrQuotaExhausted) {
		t.Fatalf("before reset: err = %v", err)
	}
	if n := len(srv.recorded()); n != 1 {
		t.Errorf("requests = %d, want 1", n)
	}
	clock.Advance(time.Hour + time.Second)
	_, _, _ = p.Download(t.Context(), Candidate{Ref: "1"})
	if n := len(srv.recorded()); n != 2 {
		t.Errorf("after reset: requests = %d, want 2", n)
	}
}

func TestOpenSubtitlesRateLimit(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)}
	var retryAfterHeader atomic.Value
	retryAfterHeader.Store("30")
	var limited atomic.Bool
	limited.Store(true)
	srv := newTestServer(t, map[string]http.HandlerFunc{
		"GET /api/v1/subtitles": func(w http.ResponseWriter, _ *http.Request) {
			if limited.Load() {
				if v := retryAfterHeader.Load().(string); v != "" {
					w.Header().Set("Retry-After", v)
				}
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			fmt.Fprint(w, `{"data":[]}`)
		},
	})
	p := newTestOpenSubtitles(t, srv, config.OpenSubtitles{APIKey: testAPIKey}, clock, nil)
	req := Request{Language: "en", Title: "x"}

	if _, err := p.Search(t.Context(), req); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v, want ErrRateLimited", err)
	}
	clock.Advance(29 * time.Second)
	if _, err := p.Search(t.Context(), req); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("within Retry-After: err = %v", err)
	}
	if _, _, err := p.Download(t.Context(), Candidate{Ref: "1"}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("download within Retry-After: err = %v", err)
	}
	if n := len(srv.recorded()); n != 1 {
		t.Fatalf("requests during back-off = %d, want 1", n)
	}

	// Without Retry-After the pause starts at the minimum and doubles.
	retryAfterHeader.Store("")
	clock.Advance(2 * time.Second)
	_, _ = p.Search(t.Context(), req)
	clock.Advance(minBackoff - time.Second)
	_, _ = p.Search(t.Context(), req)
	if n := len(srv.recorded()); n != 2 {
		t.Fatalf("requests = %d, want 2", n)
	}
	clock.Advance(2 * time.Second)
	_, _ = p.Search(t.Context(), req) // third 429: pause doubles
	clock.Advance(2*minBackoff - time.Second)
	_, _ = p.Search(t.Context(), req)
	if n := len(srv.recorded()); n != 3 {
		t.Fatalf("requests = %d, want 3 (doubled pause)", n)
	}

	limited.Store(false)
	clock.Advance(2 * time.Second)
	if _, err := p.Search(t.Context(), req); err != nil {
		t.Fatalf("after back-off: %v", err)
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	if d := retryAfter("120", now); d != 2*time.Minute {
		t.Errorf("seconds: %v", d)
	}
	if d := retryAfter(now.Add(time.Minute).Format(http.TimeFormat), now); d != time.Minute {
		t.Errorf("date: %v", d)
	}
	if d := retryAfter("soon", now); d != 0 {
		t.Errorf("garbage: %v", d)
	}
}

// TestOpenSubtitlesSecretsNeverLeak drives the provider and the service
// through login rejection, API errors echoing the credentials and a
// successful run, and checks that neither errors nor log output contain any
// credential.
func TestOpenSubtitlesSecretsNeverLeak(t *testing.T) {
	echo := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			body, _ := json.Marshal(map[string]string{
				"message": "bad request from " + r.Header.Get("Api-Key") + " " + r.Header.Get("Authorization"),
			})
			w.WriteHeader(status)
			_, _ = w.Write(body)
		}
	}
	srv := newTestServer(t, map[string]http.HandlerFunc{
		"POST /api/v1/login":     echo(http.StatusUnauthorized),
		"GET /api/v1/subtitles":  echo(http.StatusForbidden),
		"POST /api/v1/download":  echo(http.StatusBadRequest),
		"GET /api/v1/infos/user": echo(http.StatusOK),
	})
	var logs logBuffer
	clock := &fakeClock{now: time.Now()}
	p := newTestOpenSubtitles(t, srv, testCreds, clock, &logs)

	_, searchErr := p.Search(t.Context(), Request{Language: "en", Title: "Sintel"})
	_, _, downloadErr := p.Download(t.Context(), Candidate{Ref: "1"})
	errs := []error{searchErr, downloadErr, p.scrub(errors.New("wrapped " + testAPIKey + " and " + testPassword))}

	// The service logs provider errors too.
	dir := t.TempDir()
	job := movieJob(t, dir)
	m := NewService(t.Context(), Options{
		Config:    testConfig("en"),
		Providers: []Provider{p},
		Logger:    testLogger(&logs),
	})
	m.Fetch(job)
	waitStatus(t, m, job.ID, "en", StatusNone)
	_, err := m.Candidates(t.Context(), job.ID, "en")
	errs = append(errs, err)
	_ = m.Close()

	for _, err := range errs {
		if err == nil {
			continue
		}
		assertNoSecret(t, "error", err.Error())
		assertNoSecret(t, "error %+v", fmt.Sprintf("%+v", err))
	}
	assertNoSecret(t, "log", logs.String())
	assertNoSecret(t, "credentials %v", fmt.Sprintf("%v %+v %#v", testCreds, testCreds, testCreds))
	if !strings.Contains(logs.String(), "login rejected") {
		t.Errorf("login failure not logged:\n%s", logs.String())
	}
	// A rejected login is not retried.
	_, _ = p.Search(t.Context(), Request{Language: "en", Title: "Sintel"})
	logins := 0
	for _, r := range srv.recorded() {
		if r.Path == "/api/v1/login" {
			logins++
		}
	}
	if logins != 1 {
		t.Errorf("login attempts = %d, want 1", logins)
	}
}

func assertNoSecret(t *testing.T, what, s string) {
	t.Helper()
	for _, secret := range []string{testAPIKey, testUsername, testPassword, "SECRET"} {
		if strings.Contains(s, secret) {
			t.Errorf("%s contains a credential: %s", what, s)
		}
	}
}
