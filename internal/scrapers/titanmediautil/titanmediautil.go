// Package titanmediautil scrapes the Titan Media "gloryhole" network
// (Gloryhole Swallow, CumClinic, Cumpsters, SpyTug). All four run the same
// Elevated X tour: an updates/page_{N}.html listing of date-keyed trailer
// pages. The listing yields the scene id, date and thumbnail; the detail page
// adds runtime, description, tags and the @handle performers. There is no real
// scene title — the title IS the publish date.
//
// The old categories/Movies_{N}_d.html listing now 500s on all four sites;
// updates/page_{N}.html serves the same card markup.
package titanmediautil

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/parseutil"
	"github.com/Anastylosis/FSS/scraper"
)

const detailWorkers = 4

type SiteConfig struct {
	ID       string
	Studio   string
	SiteBase string // e.g. "https://gloryholeswallow.com/tour" or "https://cumpsters.com"
	Patterns []string
	MatchRe  *regexp.Regexp
}

type Scraper struct {
	cfg    SiteConfig
	Client *http.Client
}

func New(cfg SiteConfig) *Scraper {
	return &Scraper{cfg: cfg, Client: httpx.NewClient(30 * time.Second)}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string               { return s.cfg.ID }
func (s *Scraper) Patterns() []string       { return s.cfg.Patterns }
func (s *Scraper) MatchesURL(u string) bool { return s.cfg.MatchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

var (
	cardRe     = lazyre.New(`(?s)data-videoid="bVid(\d+)"\s+data-videoposter="([^"]+)".*?<a href="([^"]+)" title="([^"]+)"`)
	runtimeRe  = lazyre.New(`Runtime:\s*<span>\s*([0-9:]+)\s*</span>`)
	descRe     = lazyre.New(`(?s)<div class="content">\s*<p>(.*?)</p>`)
	tagRe      = lazyre.New(`categories/([A-Za-z0-9_]+)_1_d\.html`)
	handleRe   = lazyre.New(`@([A-Za-z0-9_]+)`)
	tagStripRe = lazyre.New(`<[^>]+>`)
	// Some titles carry a note after the date, e.g. "Dec. 1, 2026 (Interview Only)".
	noteRe = lazyre.New(`\s*\([^)]*\)\s*$`)
)

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	now := time.Now().UTC()
	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[listItem]{
		SiteID:  s.cfg.ID,
		Workers: detailWorkers,
		CardID:  func(it listItem) string { return it.id },
		// Pages past the end repeat the last page.
		ClampsPastEnd: true,
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[listItem], error) {
			items, raw, err := s.fetchListing(ctx, fmt.Sprintf("%s/updates/page_%d.html", s.cfg.SiteBase, page))
			if err != nil {
				return scraper.CrawlPage[listItem]{}, err
			}
			return scraper.CrawlPage[listItem]{Cards: items, Raw: raw, ExpectScenes: page == 1}, nil
		},
		Detail: func(ctx context.Context, it listItem) (models.Scene, error) {
			return s.toScene(ctx, studioURL, it, now)
		},
	})
}

type listItem struct {
	id, poster, url, date string
}

// fetchListing returns the page's cards and how many video entries it holds,
// counted without the card pattern.
func (s *Scraper) fetchListing(ctx context.Context, pageURL string) ([]listItem, int, error) {
	body, err := s.get(ctx, pageURL)
	if err != nil {
		return nil, 0, err
	}
	matches := cardRe.FindAllStringSubmatch(string(body), -1)
	items := make([]listItem, 0, len(matches))
	for _, m := range matches {
		items = append(items, listItem{id: m[1], poster: m[2], url: m[3], date: m[4]})
	}
	return items, strings.Count(string(body), "data-videoid="), nil
}

func (s *Scraper) toScene(ctx context.Context, studioURL string, it listItem, now time.Time) (models.Scene, error) {
	poster := it.poster
	switch {
	case strings.HasPrefix(poster, "//"):
		poster = "https:" + poster
	case !strings.HasPrefix(poster, "http"):
		poster = s.siteRoot() + "/" + strings.TrimPrefix(poster, "/")
	}
	scene := models.Scene{
		ID:        it.id,
		SiteID:    s.cfg.ID,
		StudioURL: studioURL,
		Title:     html.UnescapeString(strings.TrimSpace(it.date)),
		URL:       it.url,
		Thumbnail: poster,
		Studio:    s.cfg.Studio,
		ScrapedAt: now,
	}
	if d, err := parseutil.TryParseDate(noteRe.ReplaceAllString(strings.TrimSpace(html.UnescapeString(it.date)), ""), "Jan. 2, 2006", "Jan 2, 2006"); err == nil {
		scene.Date = d
	}

	body, err := s.get(ctx, it.url)
	if err != nil {
		return scene, fmt.Errorf("detail %s: %w", it.id, err)
	}
	detail := string(body)
	if m := runtimeRe.FindStringSubmatch(detail); m != nil {
		scene.Duration = parseutil.ParseDurationColon(m[1])
	}
	if m := descRe.FindStringSubmatch(detail); m != nil {
		scene.Description = cleanText(m[1])
		seen := map[string]bool{}
		for _, h := range handleRe.FindAllStringSubmatch(m[1], -1) {
			if !seen[h[1]] {
				seen[h[1]] = true
				scene.Performers = append(scene.Performers, h[1])
			}
		}
	}
	var tags []string
	tseen := map[string]bool{}
	for _, t := range tagRe.FindAllStringSubmatch(detail, -1) {
		if !tseen[t[1]] {
			tseen[t[1]] = true
			tags = append(tags, t[1])
		}
	}
	scene.Tags = tags
	return scene, nil
}

// siteRoot strips a trailing /tour so root-absolute poster paths (which already
// include /tour) resolve correctly.
func (s *Scraper) siteRoot() string {
	return strings.TrimSuffix(s.cfg.SiteBase, "/tour")
}

func (s *Scraper) get(ctx context.Context, u string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{URL: u, Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox)})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

func cleanText(s string) string {
	s = tagStripRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
}
