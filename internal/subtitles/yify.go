package subtitles

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/release"
	"github.com/pswies/torremancer/internal/sanitize"
)

// YIFYBaseURL is the YIFY Subtitles site.
const YIFYBaseURL = "https://yifysubtitles.ch"

// YIFY scrapes YIFY Subtitles, which lists movie subtitles by IMDb id.
type YIFY struct {
	client *httpx.Client
	opts   ProviderOptions
}

// NewYIFY returns the YIFY Subtitles provider.
func NewYIFY(client *httpx.Client, opts ProviderOptions) *YIFY {
	return &YIFY{client: client, opts: opts.withDefaults(YIFYBaseURL)}
}

// ID implements Provider.
func (*YIFY) ID() string { return config.ProviderYIFY }

// Search implements Provider. Only movies with a known IMDb id are served.
func (p *YIFY) Search(ctx context.Context, req Request) ([]Candidate, error) {
	imdb := imdbNumber(req.IMDbID)
	if imdb == "" || req.Season > 0 || req.Episode > 0 || req.Kind == release.KindEpisode || req.Kind == release.KindSeasonPack {
		return nil, nil
	}
	// The site expects the id with its leading zeros: tt0111161.
	id := "tt" + strings.Repeat("0", max(7-len(imdb), 0)) + imdb
	resp, err := getPage(ctx, p.client, p.ID(), p.opts.BaseURL+"/movie-imdb/"+id, nil)
	if err != nil {
		if isStatus(err, http.StatusNotFound) {
			return nil, nil
		}
		return nil, err
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(resp.Body))
	if err != nil {
		return nil, fmt.Errorf("%s: parsing page: %w", p.ID(), err)
	}
	lang := LookupLanguage(req.Language)
	pageURL := resp.URL.String()
	var out []Candidate
	doc.Find("table.other-subs tbody tr").Each(func(_ int, row *goquery.Selection) {
		if !lang.matchesSiteName(row.Find(".sub-lang").Text()) {
			return
		}
		link := row.Find(`a[href*="/subtitles/"]`).First()
		href, ok := link.Attr("href")
		if !ok {
			return
		}
		ref, err := resolveRef(pageURL, href)
		if err != nil {
			return
		}
		link.Find(".text-muted").Remove()
		var names []string
		for _, line := range strings.Split(htmlLines(link), "\n") {
			if line = sanitize.Text(line); line != "" {
				names = append(names, line)
			}
		}
		votes, _ := strconv.Atoi(strings.TrimSpace(row.Find(".rating-cell").Text()))
		out = append(out, Candidate{
			ProviderID:      p.ID(),
			Ref:             ref,
			Language:        req.Language,
			ReleaseName:     strings.Join(names, ReleaseNameSeparator),
			Format:          "srt",
			HearingImpaired: row.Find(".hi-subtitle").Length() > 0,
			Rating:          votesToRating(votes),
		})
	})
	return out, nil
}

// votesToRating maps the site's net vote count to the 0-10 rating scale:
// ten or more net positive votes rate 10.
func votesToRating(votes int) float64 {
	return float64(min(max(votes, 0), 10))
}

// htmlLines returns the text of s with <br> elements as line breaks.
func htmlLines(s *goquery.Selection) string {
	s.Find("br").ReplaceWithHtml("\n")
	return s.Text()
}

// Download implements Provider: it reads the subtitle page for the archive
// link and fetches the archive with the page as referrer, which the site
// requires.
func (p *YIFY) Download(ctx context.Context, c Candidate) ([]byte, string, error) {
	pageURL, err := resolveRef(p.opts.BaseURL, c.Ref)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", p.ID(), err)
	}
	resp, err := getPage(ctx, p.client, p.ID(), pageURL, nil)
	if err != nil {
		return nil, "", err
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(resp.Body))
	if err != nil {
		return nil, "", fmt.Errorf("%s: parsing page: %w", p.ID(), err)
	}
	href, ok := doc.Find("a.download-subtitle").First().Attr("href")
	if !ok {
		return nil, "", fmt.Errorf("%s: no download link on subtitle page", p.ID())
	}
	zipURL, err := resolveRef(pageURL, href)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", p.ID(), err)
	}
	file, err := getPage(ctx, p.client, p.ID(), zipURL, http.Header{"Referer": []string{pageURL}}, httpx.WithMaxBody(MaxArchiveSize))
	if err != nil {
		return nil, "", err
	}
	return file.Body, sanitize.Text(path.Base(file.URL.Path)), nil
}
