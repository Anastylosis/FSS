// Package venuslux scrapes Venus Lux Entertainment (venus-lux.com), an NATS
// tour whose listing cards are `div.product-item` blocks paged as
// `/categories/movies_{N}_d.html`. The detail page adds the description only;
// the site publishes no dates or performer lists. See docs/scrapers.md.
package venuslux

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	siteID     = "venuslux"
	studioName = "Venus Lux Entertainment"
)

var siteBase = "https://venus-lux.com"

var (
	matchRe    = lazyre.New(`^https?://(?:www\.)?venus-lux\.com(?:/|$)`)
	categoryRe = lazyre.New(`/categories/([^/?#]+?)(?:_\d+_[a-z])?\.html`)

	pageLinkRe = lazyre.New(`/categories/[^"'/]+_(\d+)_[a-z]\.html`)
	cardRe     = lazyre.New(`<div class="product-item">`)
	hrefRe     = lazyre.New(`href="([^"]*/trailers/([^"/]+)\.html)"`)
	titleRe    = lazyre.New(`(?s)<h3 class="vid[^"]*">\s*<a[^>]*>(.*?)</a>`)
	thumbRe    = lazyre.New(`<img[^>]*\ssrc="([^"]+)"`)
	thumbIDRe  = lazyre.New(`/(\d+)-\d+x\.[a-z]+$`)
	previewRe  = lazyre.New(`<source src="([^"#]+)`)
	descRe     = lazyre.New(`(?s)<h4>(.*?)(?:</h4>|</div>)`)
	tagRe      = lazyre.New(`<[^>]*>`)
)

type Scraper struct {
	Client *http.Client
}

func New() *Scraper { return &Scraper{Client: httpx.NewClient(30 * time.Second)} }

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{"venus-lux.com", "venus-lux.com/categories/{category}.html"}
}

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

func category(u string) string {
	if m := categoryRe.FindStringSubmatch(u); m != nil {
		return m[1]
	}
	return "movies"
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	cat := category(studioURL)
	scraper.Debugf(1, "%s: scraping category %q", siteID, cat)
	now := time.Now().UTC()

	// The site gives no page count, so a 404 right after a page shorter than
	// the fullest one seen is read as the end of the listing, and so is a 404
	// on page 2 when page 1 links to no further page.
	fullest, last, linked := 0, 0, 0
	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[models.Scene]{
		SiteID:  siteID,
		Workers: 4,
		CardID:  func(sc models.Scene) string { return sc.ID },
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[models.Scene], error) {
			body, err := s.fetch(ctx, fmt.Sprintf("%s/categories/%s_%d_d.html", siteBase, cat, page))
			var se *httpx.StatusError
			if errors.As(err, &se) && se.StatusCode == http.StatusNotFound && page > 1 && (last < fullest || page == 2 && linked < 2) {
				return scraper.CrawlPage[models.Scene]{}, nil
			}
			if err != nil {
				return scraper.CrawlPage[models.Scene]{}, err
			}
			scenes := parseListing(string(body), studioURL, now)
			raw := len(cardRe.FindAllStringIndex(string(body), -1))
			last, fullest = raw, max(fullest, raw)
			for _, m := range pageLinkRe.FindAllStringSubmatch(string(body), -1) {
				n, _ := strconv.Atoi(m[1])
				linked = max(linked, n)
			}
			return scraper.CrawlPage[models.Scene]{Cards: scenes, Raw: raw}, nil
		},
		// The listing already names the scene, so a failed detail costs the
		// description only; Crawl keeps the card and reports the error.
		Detail: func(ctx context.Context, sc models.Scene) (models.Scene, error) {
			body, err := s.fetch(ctx, sc.URL)
			if err != nil {
				return sc, fmt.Errorf("detail %s: %w", sc.URL, err)
			}
			sc.Description = parseDescription(string(body))
			return sc, nil
		},
	})
}

func (s *Scraper) fetch(ctx context.Context, u string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{URL: u, Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox)})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

func parseListing(body, studioURL string, now time.Time) []models.Scene {
	locs := cardRe.FindAllStringIndex(body, -1)
	var scenes []models.Scene
	for i, loc := range locs {
		end := len(body)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		block := body[loc[0]:end]
		href := hrefRe.FindStringSubmatch(block)
		title := titleRe.FindStringSubmatch(block)
		if href == nil || title == nil {
			continue
		}
		sc := models.Scene{
			ID:        href[2],
			SiteID:    siteID,
			StudioURL: studioURL,
			Title:     clean(title[1]),
			URL:       absolute(html.UnescapeString(href[1])),
			Studio:    studioName,
			ScrapedAt: now,
		}
		if t := thumbRe.FindStringSubmatch(block); t != nil {
			sc.Thumbnail = absolute(html.UnescapeString(t[1]))
			if m := thumbIDRe.FindStringSubmatch(sc.Thumbnail); m != nil {
				sc.ID = m[1]
			}
		}
		if p := previewRe.FindStringSubmatch(block); p != nil {
			sc.Preview = absolute(html.UnescapeString(p[1]))
		}
		scenes = append(scenes, sc)
	}
	return scenes
}

func parseDescription(body string) string {
	if m := descRe.FindStringSubmatch(body); m != nil {
		return clean(m[1])
	}
	return ""
}

func absolute(u string) string {
	base, err := url.Parse(siteBase + "/")
	if err != nil {
		return u
	}
	ref, err := url.Parse(u)
	if err != nil {
		return u
	}
	return base.ResolveReference(ref).String()
}

func clean(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(tagRe.ReplaceAllString(s, " "))), " ")
}
