package tmwutil

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

type SiteConfig struct {
	SiteID     string
	Slug       string // TMW network slug, e.g. "anal-angels" (used in teenmegaworld.net URLs)
	Domain     string // subsite domain, e.g. "anal-angels.com"
	StudioName string
	Hub        bool // true if domain redirects to teenmegaworld.net hub
}

type Scraper struct {
	client *http.Client
	base   string
	cfg    SiteConfig
}

const hubBase = "https://teenmegaworld.net"

func New(cfg SiteConfig) *Scraper {
	base := "https://" + cfg.Domain
	if cfg.Hub {
		base = hubBase
	}
	return &Scraper{
		client: httpx.NewClient(30 * time.Second),
		base:   base,
		cfg:    cfg,
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string { return s.cfg.SiteID }

func (s *Scraper) Patterns() []string {
	return []string{
		s.cfg.Domain + "/categories/movies",
		s.cfg.Domain + "/models/{slug}.html",
		s.cfg.Domain + "/trailers/",
		"teenmegaworld.net/categories/" + s.cfg.Slug,
	}
}

func (s *Scraper) MatchesURL(u string) bool {
	if scraper.HostMatches(u, s.cfg.Domain) {
		return true
	}
	if !scraper.HostMatches(u, "teenmegaworld.net") {
		return false
	}
	lower := strings.ToLower(u)
	slug := strings.ToLower(s.cfg.Slug)
	return strings.Contains(lower, "/categories/"+slug) ||
		strings.Contains(lower, "/sites/"+slug)
}

var modelSlugRe = lazyre.New(`/models/([^_/.]+?)(?:\.html)?$`)

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	model := modelSlugRe.MatchString(studioURL)
	if model {
		scraper.Debugf(1, "%s: detected model page", s.cfg.SiteID)
	}

	var total, seen int
	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[listingItem]{
		SiteID:        s.cfg.SiteID,
		Workers:       4,
		ClampsPastEnd: s.cfg.Hub,
		CardID:        func(it listingItem) string { return it.id },
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[listingItem], error) {
			res, pageTotal, err := s.listPage(ctx, studioURL, page, model)
			if err != nil || model {
				return res, err
			}
			// Hub pages clamp past the end, so the walk must stop on the
			// listing's own total; the repeat guard is the fallback when no
			// total parses or the cards never add up to it.
			if page == 1 {
				total = pageTotal
			}
			seen += len(res.Cards)
			res.Done = total > 0 && seen >= total
			return res, nil
		},
		Detail: func(ctx context.Context, it listingItem) (models.Scene, error) {
			return s.fetchDetail(ctx, studioURL, it)
		},
	})
}

// listPage fetches one listing page. A model page is a single page. The
// second result is the total the page states, zero when it states none.
func (s *Scraper) listPage(ctx context.Context, studioURL string, page int, model bool) (scraper.CrawlPage[listingItem], int, error) {
	var url string
	switch {
	case model:
		url = studioURL
		if !strings.HasPrefix(url, "http") {
			url = s.base + url
		}
	case s.cfg.Hub:
		url = fmt.Sprintf("%s/categories/%s_%d_d.html", s.base, s.cfg.Slug, page)
	default:
		url = fmt.Sprintf("%s/categories/movies_%d_d.html", s.base, page)
	}
	body, err := s.fetchPage(ctx, url)
	if err != nil {
		return scraper.CrawlPage[listingItem]{}, 0, err
	}

	items, raw := parseListing(body, s.base)
	res := scraper.CrawlPage[listingItem]{Cards: items, Raw: raw, Done: model}
	stated := 0
	if page == 1 {
		stated = parseTotal(body)
		res.Total = stated
		if res.Total == 0 {
			res.Total = len(items)
		}
	}
	return res, stated, nil
}

type listingItem struct {
	id         string
	title      string
	date       time.Time
	performers []string
	thumb      string
	url        string
}

var (
	cardRe  = lazyre.New(`(?s)<a\s+class="thumb\s+thumb-(?:video|photo)[^"]*"\s+href="([^"]+)"[^>]*>(.+?)</a>`)
	slugRe  = lazyre.New(`/trailers/([^/.]+)\.html`)
	titleRe = lazyre.New(`class="thumb__title-link"[^>]*title="([^"]+)"`)
	dateRe  = lazyre.New(`<time[^>]*datetime="([^"]+)"`)
	actorRe = lazyre.New(`class="actor__name"[^>]*title="([^"]+)"`)
	thumbRe = lazyre.New(`srcset="[^"]*?([^\s,"]+)\s+2x`)
	totalRe = lazyre.New(`class="list-page-heading__count[^"]*">\s*([\d,]+)\s*</span>`)
)

func parseListingPage(body []byte, base string) []listingItem {
	items, _ := parseListing(body, base)
	return items
}

// parseListing also returns how many cards the page held, photo sets and
// repeats included.
func parseListing(body []byte, base string) ([]listingItem, int) {
	cards := cardRe.FindAllSubmatch(body, -1)
	seen := map[string]bool{}
	var items []listingItem

	for _, c := range cards {
		href := string(c[1])
		card := c[2]

		sm := slugRe.FindStringSubmatch(href)
		if sm == nil {
			continue
		}
		id := sm[1]
		if seen[id] {
			continue
		}
		seen[id] = true

		item := listingItem{
			id:  id,
			url: href,
		}

		if m := titleRe.FindSubmatch(card); m != nil {
			item.title = strings.TrimSpace(html.UnescapeString(string(m[1])))
		}

		if m := dateRe.FindSubmatch(card); m != nil {
			if t, err := time.Parse("2006-01-02T15:04:05", string(m[1])); err == nil {
				item.date = t.UTC()
			}
		}

		actorMatches := actorRe.FindAllSubmatch(card, -1)
		for _, m := range actorMatches {
			name := strings.TrimSpace(html.UnescapeString(string(m[1])))
			if name != "" {
				item.performers = append(item.performers, name)
			}
		}

		if m := thumbRe.FindSubmatch(card); m != nil {
			thumb := string(m[1])
			if !strings.HasPrefix(thumb, "http") {
				thumb = base + "/" + strings.TrimPrefix(thumb, "/")
			}
			item.thumb = thumb
		}

		items = append(items, item)
	}
	return items, len(cards)
}

func parseTotal(body []byte) int {
	m := totalRe.FindSubmatch(body)
	if m == nil {
		return 0
	}
	s := strings.ReplaceAll(string(m[1]), ",", "")
	n, _ := strconv.Atoi(s)
	return n
}

var (
	detailDescRe = lazyre.New(`(?s)<p\s+class="video-description-text"[^>]*>(.*?)</p>`)
	detailDurRe  = lazyre.New(`<meta\s+property="video:duration"\s+content="(\d+)"`)
	detailTagRe  = lazyre.New(`<meta\s+property="video:tag"\s+content="([^"]*)"`)
	detailPerfRe = lazyre.New(`class="video-actor-link[^"]*"[^>]*title="([^"]+)"`)
)

func (s *Scraper) fetchDetail(ctx context.Context, studioURL string, item listingItem) (models.Scene, error) {
	scene := models.Scene{
		ID:         item.id,
		SiteID:     s.cfg.SiteID,
		StudioURL:  studioURL,
		Title:      item.title,
		URL:        item.url,
		Thumbnail:  item.thumb,
		Studio:     s.cfg.StudioName,
		Date:       item.date,
		Performers: item.performers,
		ScrapedAt:  time.Now().UTC(),
	}

	body, err := s.fetchPage(ctx, item.url)
	if err != nil {
		return scene, fmt.Errorf("detail %s: %w", item.id, err)
	}

	if m := detailDescRe.FindSubmatch(body); m != nil {
		scene.Description = strings.TrimSpace(html.UnescapeString(string(m[1])))
	}

	if m := detailDurRe.FindSubmatch(body); m != nil {
		dur, _ := strconv.Atoi(string(m[1]))
		scene.Duration = dur
	}

	tagMatches := detailTagRe.FindAllSubmatch(body, -1)
	seenTag := map[string]bool{}
	for _, m := range tagMatches {
		tag := strings.TrimSpace(html.UnescapeString(string(m[1])))
		if tag != "" && !seenTag[tag] {
			seenTag[tag] = true
			scene.Tags = append(scene.Tags, tag)
		}
	}

	perfMatches := detailPerfRe.FindAllSubmatch(body, -1)
	if len(perfMatches) > 0 {
		scene.Performers = nil
		seen := map[string]bool{}
		for _, m := range perfMatches {
			name := strings.TrimSpace(html.UnescapeString(string(m[1])))
			if name != "" && !seen[name] {
				seen[name] = true
				scene.Performers = append(scene.Performers, name)
			}
		}
	}

	return scene, nil
}

func (s *Scraper) fetchPage(ctx context.Context, url string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     url,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}
