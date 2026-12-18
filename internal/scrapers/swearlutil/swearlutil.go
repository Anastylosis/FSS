// Package swearlutil is the shared scraper for the Swearl / VR Bangers network
// of VR sites (vrbangers.com, vrbtrans.com, blowvr.com, arporn.com, vrbgay.com).
//
// All five sites share one anonymous JSON content API hosted on a per-site
// "content." subdomain:
//
//	https://content.{domain}/api/content/v1/videos?page={N}&limit=24&sort=latest
//
// The listing response carries the full per-scene metadata (title, slug,
// publishedAt, duration, models, poster, viewCount, description) under
// data.items[], plus data.pages (total page count). Categories are only on the
// per-scene detail endpoint (data.item.categories[]), which is fetched
// per scene; a failed fetch keeps the scene, marked as missing its detail.
package swearlutil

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
	"github.com/Anastylosis/FSS/scraper"
)

// SiteConfig holds the per-site values that vary across the network.
type SiteConfig struct {
	ID          string         // stable scraper ID, e.g. "vrbangers"
	ContentHost string         // API host, e.g. "content.vrbangers.com"
	SiteBase    string         // public site root, e.g. "https://vrbangers.com"
	Studio      string         // human studio name, e.g. "VR Bangers"
	MatchRe     *regexp.Regexp // URL matcher
}

// Scraper is one StudioScraper instance per network site.
type Scraper struct {
	cfg SiteConfig
	// APIBase is the base URL for the content API. It defaults to
	// "https://" + cfg.ContentHost; tests override it to point at an
	// httptest server.
	APIBase string
	// Client is the HTTP client; exported so tests can inject one.
	Client *http.Client
}

// New constructs a scraper for the given site config.
func New(cfg SiteConfig) *Scraper {
	return &Scraper{
		cfg:     cfg,
		APIBase: "https://" + cfg.ContentHost,
		Client:  httpx.NewClient(30 * time.Second),
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string { return s.cfg.ID }

func (s *Scraper) Patterns() []string {
	domain := strings.TrimPrefix(s.cfg.SiteBase, "https://")
	return []string{domain, domain + "/video/{slug}"}
}

func (s *Scraper) MatchesURL(u string) bool { return s.cfg.MatchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

const pageSize = 24

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	now := time.Now().UTC()
	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[videoItem]{
		SiteID:  s.cfg.ID,
		Workers: 1,
		CardID:  itemID,
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[videoItem], error) {
			items, pages, err := s.fetchPage(ctx, page)
			if err != nil {
				return scraper.CrawlPage[videoItem]{}, err
			}
			return scraper.CrawlPage[videoItem]{
				Cards: items,
				Raw:   len(items),
				Total: pages * pageSize,
				// An empty page is never "the last page": that would hide an empty page 1.
				Done:         len(items) > 0 && pages > 0 && page >= pages,
				ExpectScenes: true,
			}, nil
		},
		Detail: func(ctx context.Context, it videoItem) (models.Scene, error) {
			sc := s.toScene(studioURL, it, now)
			cats, err := s.fetchCategories(ctx, it.Slug)
			sc.Categories = cats
			return sc, err
		},
	})
}

func itemID(it videoItem) string {
	if it.ID != "" {
		return it.ID
	}
	return it.Slug
}

// ---- API types ----

type listResponse struct {
	Data struct {
		Items []videoItem `json:"items"`
		Pages int         `json:"pages"`
	} `json:"data"`
}

type detailResponse struct {
	Data struct {
		Item struct {
			Categories []struct {
				Name string `json:"name"`
			} `json:"categories"`
		} `json:"item"`
	} `json:"data"`
}

type videoItem struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Slug          string `json:"slug"`
	Description   string `json:"description"`
	PublishedAt   int64  `json:"publishedAt"`
	ViewCount     int    `json:"viewCount"`
	VideoSettings struct {
		Duration int `json:"duration"`
	} `json:"videoSettings"`
	Models []struct {
		Slug  string `json:"slug"`
		Title string `json:"title"`
	} `json:"models"`
	Poster struct {
		Permalink string `json:"permalink"`
	} `json:"poster"`
}

func (s *Scraper) fetchPage(ctx context.Context, page int) ([]videoItem, int, error) {
	u := fmt.Sprintf("%s/api/content/v1/videos?page=%d&limit=%d&sort=latest", s.APIBase, page, pageSize)
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{
		URL:     u,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, 0, err
	}
	var lr listResponse
	if err := func() error {
		defer func() { _ = resp.Body.Close() }()
		return httpx.DecodeJSON(resp.Body, &lr)
	}(); err != nil {
		return nil, 0, fmt.Errorf("decode list: %w", err)
	}
	return lr.Data.Items, lr.Data.Pages, nil
}

// fetchCategories reads a scene's categories from its detail endpoint; the
// listing already carries everything else.
func (s *Scraper) fetchCategories(ctx context.Context, slug string) ([]string, error) {
	if slug == "" {
		return nil, nil
	}
	u := fmt.Sprintf("%s/api/content/v1/videos/%s", s.APIBase, slug)
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{
		URL:     u,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, err
	}
	var dr detailResponse
	if err := func() error {
		defer func() { _ = resp.Body.Close() }()
		return httpx.DecodeJSON(resp.Body, &dr)
	}(); err != nil {
		return nil, scraper.ParseError(u, err)
	}
	var cats []string
	for _, c := range dr.Data.Item.Categories {
		if n := strings.TrimSpace(c.Name); n != "" {
			cats = append(cats, n)
		}
	}
	return cats, nil
}

var tagRe = lazyre.New(`<[^>]+>`)

// cleanText strips HTML tags and unescapes entities.
func cleanText(s string) string {
	s = tagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	return strings.TrimSpace(s)
}

func (s *Scraper) toScene(studioURL string, it videoItem, now time.Time) models.Scene {
	scene := models.Scene{
		ID:          itemID(it),
		SiteID:      s.cfg.ID,
		StudioURL:   studioURL,
		Title:       html.UnescapeString(strings.TrimSpace(it.Title)),
		URL:         fmt.Sprintf("%s/video/%s/", s.cfg.SiteBase, it.Slug),
		Description: cleanText(it.Description),
		Studio:      s.cfg.Studio,
		Duration:    it.VideoSettings.Duration,
		Views:       it.ViewCount,
		ScrapedAt:   now,
	}
	if it.PublishedAt > 0 {
		scene.Date = time.Unix(it.PublishedAt, 0).UTC()
	}
	if p := strings.TrimSpace(it.Poster.Permalink); p != "" {
		scene.Thumbnail = s.APIBase + p
	}
	for _, m := range it.Models {
		if n := strings.TrimSpace(m.Title); n != "" {
			scene.Performers = append(scene.Performers, n)
		}
	}
	return scene
}
