// Package timtales scrapes Timtales (https://www.timtales.com/), a TYPO3 gay
// bareback site. The /videos/latest/ listing yields one card per scene with the
// slug, short title and splash thumbnail; the detail page (/videos/{slug}) adds
// the full title, publish date, runtime, description, performers and
// categories. Pages past the end repeat the last page, so pagination stops once
// a page yields no new scenes.
package timtales

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/parseutil"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	siteID        = "timtales"
	studioName    = "Timtales"
	detailWorkers = 4
)

var baseURL = "https://www.timtales.com"

type Scraper struct {
	client *http.Client
}

func New() *Scraper {
	return &Scraper{client: httpx.NewClient(30 * time.Second)}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"timtales.com/videos/latest/",
		"timtales.com/videos/{category}/",
	}
}

var matchRe = lazyre.New(`^https?://(?:www\.)?timtales\.com(?:/|$)`)

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

// ---- runner ----

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	listBase := strings.TrimRight(studioURL, "/")
	if listBase == "" || !matchRe.MatchString(listBase) {
		listBase = baseURL + "/videos/latest"
	}

	now := time.Now().UTC()
	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[listItem]{
		SiteID:  siteID,
		Workers: detailWorkers,
		// Pages past the end repeat the last page.
		ClampsPastEnd: true,
		CardID:        func(it listItem) string { return it.id },
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[listItem], error) {
			pageURL := listBase
			if page > 1 {
				pageURL = fmt.Sprintf("%s/page-%d", listBase, page)
			}
			items, err := s.fetchListing(ctx, pageURL)
			if err != nil {
				return scraper.CrawlPage[listItem]{}, err
			}
			if len(items) == 0 && page == 1 {
				return scraper.CrawlPage[listItem]{}, scraper.ParseError(pageURL, errors.New("listing loaded but no scene cards matched"))
			}
			return scraper.CrawlPage[listItem]{Cards: items}, nil
		},
		Detail: func(ctx context.Context, it listItem) (models.Scene, error) {
			sc, derr, dateErr := s.fetchScene(ctx, studioURL, it, now)
			if dateErr != nil {
				select {
				case out <- scraper.Error(scraper.ParseError(it.url, dateErr)):
				case <-ctx.Done():
				}
			}
			return sc, derr
		},
	})
}

// ---- listing ----

// Scene cards live in <div class="video-item ...">; each has an <h2> title, a
// player div carrying the splash thumbnail, and a /videos/{slug} anchor (the
// trailing slash was dropped in 2026 and is accepted either way).
// Category/sidebar links are plain <a> tags outside any video-item, so a card
// regex naturally excludes them.
var cardRe = lazyre.New(`(?s)<div class="video-item[^"]*">\s*<h2>(.*?)</h2>.*?background-image:\s*url\(&#0?39;([^&]+)&#0?39;\).*?<a href="(/videos/[^"/]+)/?"`)

type listItem struct {
	id, url, title, thumbnail string
}

func (s *Scraper) fetchListing(ctx context.Context, pageURL string) ([]listItem, error) {
	body, err := s.get(ctx, pageURL)
	if err != nil {
		return nil, err
	}
	matches := cardRe.FindAllStringSubmatch(string(body), -1)
	items := make([]listItem, 0, len(matches))
	for _, m := range matches {
		slug := strings.TrimPrefix(m[3], "/videos/")
		if slug == "" {
			continue
		}
		items = append(items, listItem{
			id:        slug,
			url:       baseURL + m[3],
			title:     cleanText(m[1]),
			thumbnail: html.UnescapeString(strings.TrimSpace(m[2])),
		})
	}
	scraper.Debugf(1, "%s: listing %s yielded %d cards", siteID, pageURL, len(items))
	return items, nil
}

// ---- detail ----

var (
	h1Re   = lazyre.New(`(?s)<h1>(.*?)</h1>`)
	dateRe = lazyre.New(`(?s)<p class="date">\s*(.*?)\s*(?:&#8211;|–|-)\s*Runtime:\s*([0-9:]+)\s*</p>`)
	descRe = lazyre.New(`(?s)<p class="bodytext">(.*?)</p>`)
	menRe  = lazyre.New(`(?s)<p class="categories">\s*Men:(.*?)</p>`)
	catsRe = lazyre.New(`(?s)<p class="categories">\s*Categories:(.*?)</p>`)
	aRe    = lazyre.New(`(?s)<a[^>]*>(.*?)</a>`)
)

func (s *Scraper) toScene(ctx context.Context, studioURL string, it listItem, now time.Time) models.Scene {
	sc, _, _ := s.fetchScene(ctx, studioURL, it, now)
	return sc
}

// fetchScene returns the scene built from the card and, when the detail page
// loads, its fields. fetchErr is a failed detail request (the scene is then the
// card alone); dateErr is a date that did not parse (the scene is otherwise
// complete).
func (s *Scraper) fetchScene(ctx context.Context, studioURL string, it listItem, now time.Time) (scene models.Scene, fetchErr, dateErr error) {
	scene = models.Scene{
		ID:        it.id,
		SiteID:    siteID,
		StudioURL: studioURL,
		Title:     it.title,
		URL:       it.url,
		Thumbnail: it.thumbnail,
		Studio:    studioName,
		ScrapedAt: now,
	}

	body, err := s.get(ctx, it.url)
	if err != nil {
		return scene, fmt.Errorf("detail %s: %w", it.id, err), nil
	}
	detail := string(body)

	if m := h1Re.FindStringSubmatch(detail); m != nil {
		if t := cleanText(m[1]); t != "" {
			scene.Title = t
		}
	}
	if m := dateRe.FindStringSubmatch(detail); m != nil {
		if d, err := parseutil.TryParseDate(strings.TrimSpace(m[1]), "January 2, 2006"); err == nil {
			scene.Date = d
		} else {
			dateErr = err
		}
		scene.Duration = parseutil.ParseDurationColon(m[2])
	}
	if m := descRe.FindStringSubmatch(detail); m != nil {
		scene.Description = cleanText(m[1])
	}
	if m := menRe.FindStringSubmatch(detail); m != nil {
		scene.Performers = anchorTexts(m[1])
	}
	if m := catsRe.FindStringSubmatch(detail); m != nil {
		scene.Categories = anchorTexts(m[1])
	}
	return scene, nil, dateErr
}

func anchorTexts(block string) []string {
	var out []string
	for _, m := range aRe.FindAllStringSubmatch(block, -1) {
		if t := cleanText(m[1]); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// ---- helpers ----

func (s *Scraper) get(ctx context.Context, u string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{URL: u, Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox)})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

var tagStripRe = lazyre.New(`<[^>]+>`)

func cleanText(s string) string {
	s = tagStripRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
}
