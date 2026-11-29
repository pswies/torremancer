package subtitles

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/pswies/torremancer/internal/config"
	"github.com/pswies/torremancer/internal/httpx"
	"github.com/pswies/torremancer/internal/sanitize"
)

// Subf2mBaseURL is the Subf2m site.
const Subf2mBaseURL = "https://subf2m.co"

// Subf2m scrapes Subf2m: a title search, the title's page for the language
// link, then the language page listing subtitles. TV seasons are separate
// titles named "<Show> - <Ordinal> Season".
type Subf2m struct {
	client *httpx.Client
	opts   ProviderOptions
}

// NewSubf2m returns the Subf2m provider.
func NewSubf2m(client *httpx.Client, opts ProviderOptions) *Subf2m {
	return &Subf2m{client: client, opts: opts.withDefaults(Subf2mBaseURL)}
}

// ID implements Provider.
func (*Subf2m) ID() string { return config.ProviderSubf2m }

var reTitleYear = regexp.MustCompile(`^(.*?)\s*\((\d{4})\)\s*$`)

// Search implements Provider.
func (p *Subf2m) Search(ctx context.Context, req Request) ([]Candidate, error) {
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return nil, nil
	}
	titleURL, err := p.findTitle(ctx, title, req.Year, req.Season)
	if err != nil || titleURL == "" {
		return nil, err
	}
	langURL, err := p.findLanguage(ctx, titleURL, LookupLanguage(req.Language))
	if err != nil || langURL == "" {
		return nil, err
	}
	doc, pageURL, err := p.document(ctx, langURL)
	if err != nil || doc == nil {
		return nil, err
	}
	var out []Candidate
	doc.Find("li.item").Each(func(_ int, item *goquery.Selection) {
		href, ok := item.Find("a.download").First().Attr("href")
		if !ok {
			return
		}
		ref, err := resolveRef(pageURL, href)
		if err != nil {
			return
		}
		var names []string
		item.Find("ul.scrolllist li").Each(func(_ int, li *goquery.Selection) {
			if n := sanitize.Text(li.Text()); n != "" {
				names = append(names, n)
			}
		})
		out = append(out, Candidate{
			ProviderID:  p.ID(),
			Ref:         ref,
			Language:    req.Language,
			ReleaseName: strings.Join(names, ReleaseNameSeparator),
			Rating:      subf2mRating(item.Find(".rate")),
		})
	})
	return out, nil
}

// subf2mRating maps the site's good, neutral and bad marks to the 0-10
// rating scale.
func subf2mRating(s *goquery.Selection) float64 {
	switch {
	case s.HasClass("good"):
		return 8
	case s.HasClass("neutral"):
		return 5
	case s.HasClass("bad"):
		return 1
	}
	return 0
}

// findTitle searches for the title page of a movie or of one TV season.
// It returns "" when no result matches.
func (p *Subf2m) findTitle(ctx context.Context, title string, year, season int) (string, error) {
	doc, pageURL, err := p.document(ctx, p.opts.BaseURL+"/subtitles/searchbytitle?query="+url.QueryEscape(title))
	if err != nil || doc == nil {
		return "", err
	}
	want := normaliseTitle(title)
	if season > 0 {
		want = normaliseTitle(title + " " + ordinal(season) + " season")
	}
	var found string
	doc.Find(".search-result li .title a").EachWithBreak(func(_ int, a *goquery.Selection) bool {
		text := strings.TrimSpace(a.Text())
		name, y := text, 0
		if m := reTitleYear.FindStringSubmatch(text); m != nil {
			name = m[1]
			y, _ = strconv.Atoi(m[2])
		}
		if normaliseTitle(name) != want {
			return true
		}
		if season == 0 && year > 0 && y > 0 && y != year {
			return true
		}
		href, ok := a.Attr("href")
		if !ok {
			return true
		}
		u, err := resolveRef(pageURL, href)
		if err != nil {
			return true
		}
		found = u
		return false
	})
	return found, nil
}

// findLanguage returns the URL of the title's page for lang, or "" when
// the title has no subtitles in it.
func (p *Subf2m) findLanguage(ctx context.Context, titleURL string, lang Language) (string, error) {
	doc, pageURL, err := p.document(ctx, titleURL)
	if err != nil || doc == nil {
		return "", err
	}
	tu, _ := url.Parse(pageURL)
	prefix := strings.TrimRight(tu.Path, "/") + "/"
	var found string
	doc.Find("a[href]").EachWithBreak(func(_ int, a *goquery.Selection) bool {
		href, _ := a.Attr("href")
		u, err := resolveRef(pageURL, href)
		if err != nil {
			return true
		}
		pu, _ := url.Parse(u)
		rest, ok := strings.CutPrefix(pu.Path, prefix)
		if !ok || rest == "" || strings.Contains(rest, "/") {
			return true
		}
		label := a.Clone()
		label.Find(".count").Remove()
		if !lang.matchesSiteName(label.Text()) {
			return true
		}
		found = u
		return false
	})
	return found, nil
}

func (p *Subf2m) document(ctx context.Context, rawURL string) (*goquery.Document, string, error) {
	resp, err := getPage(ctx, p.client, p.ID(), rawURL, nil)
	if err != nil {
		if isStatus(err, http.StatusNotFound) {
			return nil, "", nil
		}
		return nil, "", err
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(resp.Body))
	if err != nil {
		return nil, "", fmt.Errorf("%s: parsing page: %w", p.ID(), err)
	}
	return doc, resp.URL.String(), nil
}

// Download implements Provider: it reads the subtitle page for the
// download link, which redirects to the archive.
func (p *Subf2m) Download(ctx context.Context, c Candidate) ([]byte, string, error) {
	pageURL, err := resolveRef(p.opts.BaseURL, c.Ref)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", p.ID(), err)
	}
	doc, finalURL, err := p.document(ctx, pageURL)
	if err != nil {
		return nil, "", err
	}
	if doc == nil {
		return nil, "", fmt.Errorf("%s: subtitle page not found", p.ID())
	}
	href, ok := doc.Find("#downloadButton").First().Attr("href")
	if !ok {
		href, ok = doc.Find(".download a").First().Attr("href")
	}
	if !ok {
		return nil, "", fmt.Errorf("%s: no download link on subtitle page", p.ID())
	}
	dl, err := resolveRef(finalURL, href)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", p.ID(), err)
	}
	file, err := getPage(ctx, p.client, p.ID(), dl, http.Header{"Referer": []string{finalURL}}, httpx.WithMaxBody(MaxArchiveSize))
	if err != nil {
		return nil, "", err
	}
	return file.Body, attachmentName(file.Header, file.URL), nil
}

var ordinals = []string{
	"", "First", "Second", "Third", "Fourth", "Fifth", "Sixth", "Seventh", "Eighth", "Ninth", "Tenth",
	"Eleventh", "Twelfth", "Thirteenth", "Fourteenth", "Fifteenth", "Sixteenth", "Seventeenth",
	"Eighteenth", "Nineteenth", "Twentieth",
}

var tens = []string{"", "", "Twenty", "Thirty", "Forty", "Fifty"}

// ordinal spells out n as an English ordinal ("Third", "Twenty-First"), as
// Subf2m names seasons.
func ordinal(n int) string {
	switch {
	case n <= 0:
		return ""
	case n < len(ordinals):
		return ordinals[n]
	case n < 60 && n%10 == 0:
		return strings.TrimSuffix(tens[n/10], "y") + "ieth"
	case n < 60:
		return tens[n/10] + "-" + ordinals[n%10]
	}
	return strconv.Itoa(n) + "th"
}
