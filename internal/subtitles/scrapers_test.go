package subtitles

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/release"
)

func TestLegacySearchPath(t *testing.T) {
	got := legacySearchPath(map[string]string{
		"sublanguageid": "pol", "season": "2", "query": "the show", "moviehash": "0123456789abcdef",
		"moviebytesize": "42", "imdbid": "903747", "episode": "5",
	})
	want := "/search/episode-5/imdbid-903747/moviebytesize-42/moviehash-0123456789abcdef/query-the%20show/season-2/sublanguageid-pol"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestOpenSubtitlesLegacy(t *testing.T) {
	var srv *testServer
	hashRow := func() []byte {
		return fmt.Appendf(nil, `[{"MatchedBy":"moviehash","IDSubtitleFile":"77","SubFileName":"Sintel.2010.720p.srt",
			"SubFormat":"srt","SubLanguageID":"pol","SubHearingImpaired":"1","SubRating":"8.5","SubDownloadsCnt":"12",
			"SubSumCD":"1","SubDownloadLink":%q,"MovieReleaseName":"Sintel.2010.720p.BluRay-GRP","MovieYear":"2010",
			"SeriesSeason":"0","SeriesEpisode":"0","SubAutoTranslation":"0"}]`, srv.URL+"/download/77.gz")
	}
	srv = newTestServer(t, map[string]http.HandlerFunc{
		"GET /search/moviebytesize-1234567/moviehash-0123456789abcdef/sublanguageid-pol": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(hashRow())
		},
		"GET /search/imdbid-1727587/sublanguageid-pol": serveBytes("application/json", []byte("[]")),
		"GET /search/imdbid-1727587/sublanguageid-eng": serveBytes("application/json", readFixture(t, "legacy/search_imdb.json")),
		"GET /download/77.gz":                          serveBytes("application/force-download", gzipBytes(t, "", []byte(srtSample))),
	})
	p := NewOpenSubtitlesLegacy(testClient(), ProviderOptions{BaseURL: srv.URL})
	if p.ID() != config.ProviderOpenSubtitlesLegacy {
		t.Fatal(p.ID())
	}

	cands, err := p.Search(t.Context(), Request{Language: "pl", Kind: release.KindMovie, IMDbID: "tt1727587", FileHash: "0123456789ABCDEF", FileSize: 1234567})
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 {
		t.Fatalf("got %+v", cands)
	}
	c := cands[0]
	if !c.HashMatch || !c.HearingImpaired || c.Rating != 8.5 || c.Downloads != 12 || c.Year != 2010 ||
		c.ReleaseName != "Sintel.2010.720p.BluRay-GRP" || c.Format != "srt" || c.Ref != srv.URL+"/download/77.gz" {
		t.Errorf("candidate = %+v", c)
	}
	for _, r := range srv.recorded() {
		if r.Header.Get("X-User-Agent") != "TemporaryUserAgent" {
			t.Errorf("%s: X-User-Agent = %q", r.Path, r.Header.Get("X-User-Agent"))
		}
	}
	data, name, err := p.Download(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	sub, ext, err := extractSubtitle(data, name, extractTarget{Format: c.Format})
	if err != nil || string(sub) != srtSample || ext != "srt" {
		t.Errorf("downloaded %q %q %v", sub, ext, err)
	}

	// The saved live response for Sintel by IMDb id.
	cands, err = p.Search(t.Context(), Request{Language: "en", Kind: release.KindMovie, IMDbID: "tt1727587"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 4 {
		t.Fatalf("got %d candidates", len(cands))
	}
	first := cands[0]
	if first.HashMatch || first.Downloads != 8527 || first.Year != 2010 || first.ReleaseName != "sintel_en" ||
		!strings.HasPrefix(first.Ref, "https://dl.opensubtitles.org/") {
		t.Errorf("first = %+v", first)
	}
	if cands[3].ReleaseName != "Sintel.2010.Xvid-VODO" {
		t.Errorf("release name = %q", cands[3].ReleaseName)
	}
}

func TestOpenSubtitlesLegacyBadResponse(t *testing.T) {
	srv := newTestServer(t, map[string]http.HandlerFunc{
		"GET /search/query-sintel/sublanguageid-eng": serveBytes("text/html", []byte("<html>maintenance</html>")),
	})
	p := NewOpenSubtitlesLegacy(testClient(), ProviderOptions{BaseURL: srv.URL})
	if _, err := p.Search(t.Context(), Request{Language: "en", Title: "Sintel"}); err == nil {
		t.Fatal("want an error for a non-JSON response")
	}
}

func TestGestdown(t *testing.T) {
	srv := newTestServer(t, map[string]http.HandlerFunc{
		"GET /shows/search/Pioneer%20One":                       serveBytes("application/json", readFixture(t, "gestdown/search.json")),
		"GET /subtitles/get/1WLU6zJky4nlJQa5oojv5R/1/1/English": serveBytes("application/json", readFixture(t, "gestdown/subtitles.json")),
		"GET /subtitles/download/5p45mvzz1jBNntcbV3ghQX": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Disposition", `attachment; filename=Pioneer.One.S01E01.Bluray-CtrlHD.en.srt; filename*=UTF-8''Pioneer.One.S01E01.Bluray-CtrlHD.en.srt`)
			_, _ = w.Write([]byte(srtSample))
		},
	})
	p := NewGestdown(testClient(), ProviderOptions{BaseURL: srv.URL})

	if cands, err := p.Search(t.Context(), Request{Language: "en", Kind: release.KindMovie, Title: "Sintel"}); err != nil || cands != nil {
		t.Fatalf("movie: %v %v", cands, err)
	}
	if len(srv.recorded()) != 0 {
		t.Fatal("movie request sent")
	}

	req := Request{Language: "en", Kind: release.KindEpisode, Title: "Pioneer One", Season: 1, Episode: 1}
	cands, err := p.Search(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 4 {
		t.Fatalf("got %d candidates", len(cands))
	}
	var hd Candidate
	for _, c := range cands {
		if c.Season != 1 || c.Episode != 1 || c.Format != "srt" {
			t.Errorf("candidate = %+v", c)
		}
		if strings.Contains(c.Ref, "5p45mvzz1jBNntcbV3ghQX") {
			hd = c
		}
	}
	if hd.ReleaseName != "Pioneer One S01E01 Bluray-CtrlHD 720p 1080p" || hd.Downloads != 504 {
		t.Errorf("Bluray-CtrlHD candidate = %+v", hd)
	}
	data, name, err := p.Download(t.Context(), hd)
	if err != nil || string(data) != srtSample || name != "Pioneer.One.S01E01.Bluray-CtrlHD.en.srt" {
		t.Errorf("download: %q %q %v", data, name, err)
	}
	// Show ids are cached.
	before := len(srv.recorded())
	_, _ = p.Search(t.Context(), req)
	if got := len(srv.recorded()) - before; got != 1 {
		t.Errorf("second search sent %d requests, want 1", got)
	}

	// Unknown show: 404 means no candidates.
	if cands, err := p.Search(t.Context(), Request{Language: "en", Title: "Nope", Season: 1, Episode: 1}); err != nil || cands != nil {
		t.Errorf("unknown show: %v %v", cands, err)
	}
	// A download link from elsewhere is refused.
	if _, _, err := p.Download(t.Context(), Candidate{Ref: "https://example.com/x.srt"}); err == nil {
		t.Error("foreign download link accepted")
	}
}

func TestYIFY(t *testing.T) {
	zipData := zipBytes(t, zipEntry{"Elephants.Dream.2006.1080p.BrRip.x264.YIFY.srt", []byte(srtSample)})
	srv := newTestServer(t, map[string]http.HandlerFunc{
		"GET /movie-imdb/tt0807840": serveBytes("text/html", readFixture(t, "yify/movie.html")),
		"GET /subtitles/*":          serveBytes("text/html", readFixture(t, "yify/subtitle.html")),
		"GET /subtitle/elephants-dream-2006-english-yify-244676.zip": func(w http.ResponseWriter, r *http.Request) {
			// The site answers a bot check without the subtitle page as
			// referrer.
			if !strings.HasSuffix(r.Header.Get("Referer"), "/subtitles/elephants-dream-2006-english-yify-244676") {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_, _ = w.Write(zipData)
		},
	})
	p := NewYIFY(testClient(), ProviderOptions{BaseURL: srv.URL})

	if cands, _ := p.Search(t.Context(), Request{Language: "en", Kind: release.KindEpisode, IMDbID: "tt0807840", Season: 1, Episode: 1}); cands != nil {
		t.Error("TV request served")
	}
	if cands, _ := p.Search(t.Context(), Request{Language: "en", Kind: release.KindMovie, Title: "Elephants Dream"}); cands != nil {
		t.Error("request without IMDb id served")
	}
	if len(srv.recorded()) != 0 {
		t.Fatal("requests sent for unsupported searches")
	}

	cands, err := p.Search(t.Context(), Request{Language: "en", Kind: release.KindMovie, IMDbID: "tt0807840"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 4 {
		t.Fatalf("got %d English candidates: %+v", len(cands), cands)
	}
	hi := 0
	for _, c := range cands {
		if !strings.HasPrefix(c.Ref, srv.URL+"/subtitles/elephants-dream-2006-english-yify-") || c.ReleaseName == "" || strings.Contains(c.ReleaseName, "subtitle ") {
			t.Errorf("candidate = %+v", c)
		}
		if c.HearingImpaired {
			hi++
		}
	}
	if hi != 1 {
		t.Errorf("hearing-impaired candidates = %d, want 1", hi)
	}
	var first Candidate
	for _, c := range cands {
		if strings.HasSuffix(c.Ref, "-244676") {
			first = c
		}
	}
	if first.ReleaseName != "Elephants Dream. 2006" {
		t.Errorf("release name = %q", first.ReleaseName)
	}
	data, name, err := p.Download(t.Context(), first)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, zipData) || name != "elephants-dream-2006-english-yify-244676.zip" {
		t.Errorf("download: %d bytes, name %q", len(data), name)
	}

	ar, _ := p.Search(t.Context(), Request{Language: "ar", Kind: release.KindMovie, IMDbID: "tt0807840"})
	if len(ar) != 1 || ar[0].Rating != 10 {
		t.Fatalf("Arabic candidates = %+v", ar)
	}
	want := strings.Join([]string{
		"Elephants.Dream.2006.720p.BrRip.x264.YIFY", "Elephants.Dream.2006.1080p.BrRip.x264.YIFY",
		"Elephants.Dream.720p.BluRay.x264-CROSSBOW", "Elephants.Dream.2006.720p.BR.1.25GB.MkvCage.com",
	}, ReleaseNameSeparator)
	if ar[0].ReleaseName != want {
		t.Errorf("multi-release row joined as %q", ar[0].ReleaseName)
	}
}

func TestSubf2m(t *testing.T) {
	zipData := zipBytes(t, zipEntry{"Sintel_2010_1080p_DM_x264-EbP_English.srt", []byte(srtSample)})
	var srv *testServer
	srv = newTestServer(t, map[string]http.HandlerFunc{
		"GET /subtitles/searchbytitle": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("query") != "Sintel" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(readFixture(t, "subf2m/search.html"))
		},
		"GET /subtitles/sintel":                serveBytes("text/html", readFixture(t, "subf2m/title.html")),
		"GET /subtitles/sintel/english":        serveBytes("text/html", readFixture(t, "subf2m/language.html")),
		"GET /subtitles/sintel/english/612109": serveBytes("text/html", readFixture(t, "subf2m/subtitle.html")),
		"GET /subtitles/sintel/english/612109/download": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, srv.URL+"/cdn/sintel_english-612109.zip", http.StatusFound)
		},
		"GET /cdn/sintel_english-612109.zip": serveBytes("application/zip", zipData),
	})
	p := NewSubf2m(testClient(), ProviderOptions{BaseURL: srv.URL})

	cands, err := p.Search(t.Context(), Request{Language: "en", Kind: release.KindMovie, Title: "Sintel", Year: 2010})
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 3 {
		t.Fatalf("got %d candidates: %+v", len(cands), cands)
	}
	if cands[1].ReleaseName != "Sintel 2010 1080p DM x264-EbP English" || cands[1].Ref != srv.URL+"/subtitles/sintel/english/612109" || cands[1].Rating != 8 {
		t.Errorf("second = %+v", cands[1])
	}
	data, name, err := p.Download(t.Context(), cands[1])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, zipData) || name != "sintel_english-612109.zip" {
		t.Errorf("download: %d bytes, name %q", len(data), name)
	}

	// A language the title has no subtitles in.
	if cands, err := p.Search(t.Context(), Request{Language: "ja", Title: "Sintel", Year: 2010}); err != nil || cands != nil {
		t.Errorf("Japanese: %v %v", cands, err)
	}
	// A year that matches no result.
	if cands, err := p.Search(t.Context(), Request{Language: "en", Title: "Sintel", Year: 1999}); err != nil || cands != nil {
		t.Errorf("wrong year: %v %v", cands, err)
	}
}

func TestSubf2mSeasonTitle(t *testing.T) {
	page := `<div class="search-result"><h2 class="exact">Exact</h2><ul>
<li><div class="title"> <a href="/subtitles/pioneer-one-fifth-season">Pioneer One - Fifth Season   (2014) </a> </div></li>
<li><div class="title"> <a href="/subtitles/pioneer-one-the-movie-2017">Pioneer One The Movie (2017)  (2017) </a> </div></li>
<li><div class="title"> <a href="/subtitles/pioneer-one-first-season">Pioneer One - First Season  (2010) </a> </div></li>
</ul></div>`
	srv := newTestServer(t, map[string]http.HandlerFunc{
		"GET /subtitles/searchbytitle": serveBytes("text/html", []byte(page)),
	})
	p := NewSubf2m(testClient(), ProviderOptions{BaseURL: srv.URL})
	got, err := p.findTitle(context.Background(), "Pioneer One", 0, 1)
	if err != nil || got != srv.URL+"/subtitles/pioneer-one-first-season" {
		t.Errorf("season 1: %q %v", got, err)
	}
	got, _ = p.findTitle(context.Background(), "Pioneer One", 0, 5)
	if got != srv.URL+"/subtitles/pioneer-one-fifth-season" {
		t.Errorf("season 5: %q", got)
	}
	if got, _ = p.findTitle(context.Background(), "Pioneer One", 0, 0); got != "" {
		t.Errorf("movie search matched %q", got)
	}
}

func TestOrdinal(t *testing.T) {
	for n, want := range map[int]string{1: "First", 12: "Twelfth", 20: "Twentieth", 21: "Twenty-First", 30: "Thirtieth", 33: "Thirty-Third"} {
		if got := ordinal(n); got != want {
			t.Errorf("ordinal(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestResolveRefStaysOnHost(t *testing.T) {
	if _, err := resolveRef("https://a.example/x/", "https://b.example/y"); err == nil {
		t.Error("cross-host link accepted")
	}
	if _, err := resolveRef("https://a.example/x/", "javascript:alert(1)"); err == nil {
		t.Error("javascript link accepted")
	}
	if got, err := resolveRef("https://a.example/x/page", "../y"); err != nil || got != "https://a.example/y" {
		t.Errorf("relative link: %q %v", got, err)
	}
}

func TestNewProviders(t *testing.T) {
	cfg := config.Subtitles{Providers: []string{config.ProviderYIFY, config.ProviderOpenSubtitles, "unknown", config.ProviderGestdown}}
	ps := NewProviders(cfg, testClient(), nil)
	var ids []string
	for _, p := range ps {
		ids = append(ids, p.ID())
	}
	if strings.Join(ids, ",") != "yify,opensubtitles,gestdown" {
		t.Errorf("providers = %v", ids)
	}
}

func TestProviderStates(t *testing.T) {
	cfg := config.Default().Subtitles
	got := ProviderStates(cfg)
	if len(got) != len(config.KnownProviders) {
		t.Fatalf("got %d providers", len(got))
	}
	if got[0].ID != config.ProviderOpenSubtitles || got[0].Available || got[0].Availability != "skipped: no API key" {
		t.Errorf("OpenSubtitles.com without a key: %+v", got[0])
	}
	for _, p := range got[1:] {
		if !p.Available || p.Name == "" || p.Name == p.ID {
			t.Errorf("provider %+v", p)
		}
	}
	cfg.Providers = []string{config.ProviderOpenSubtitles}
	cfg.OpenSubtitles.APIKey = "k"
	if st := ProviderStates(cfg)[0]; !st.Available || !strings.Contains(st.Availability, "without logging in") {
		t.Errorf("with a key only: %+v", st)
	}
	cfg.OpenSubtitles.Username, cfg.OpenSubtitles.Password = "u", "p"
	if st := ProviderStates(cfg)[0]; !st.Available || !strings.Contains(st.Availability, "logging in for") {
		t.Errorf("with an account: %+v", st)
	}
}
