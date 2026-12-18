package flourishutil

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
	"github.com/Anastylosis/FSS/parseutil"
	"github.com/Anastylosis/FSS/scraper"
)

type SiteConfig struct {
	SiteID     string
	Domain     string
	StudioName string
}

type Scraper struct {
	cfg    SiteConfig
	client *http.Client
	base   string
}

func New(cfg SiteConfig) *Scraper {
	return &Scraper{
		cfg:    cfg,
		client: httpx.NewClient(30 * time.Second),
		base:   "https://tour." + cfg.Domain,
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string { return s.cfg.SiteID }

func (s *Scraper) Patterns() []string {
	d := s.cfg.Domain
	return []string{
		"tour." + d + "/categories/movies.html",
		"tour." + d + "/models/{slug}.html",
	}
}

func (s *Scraper) MatchesURL(u string) bool {
	return scraper.HostMatches(u, "tour."+s.cfg.Domain, s.cfg.Domain)
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

const perPage = 12

var (
	cardRe     = lazyre.New(`<div class="item item-video">`)
	sceneIDRe  = lazyre.New(`id="set-target-(\d+)"`)
	titleRe    = lazyre.New(`<a[^>]+href="[^"]*trailers/[^"]*\.html"[^>]*title="([^"]+)"`)
	sceneURLRe = lazyre.New(`<a[^>]+href="([^"]*trailers/[^"]*\.html)"`)
	thumbRe    = lazyre.New(`class="mainThumb[^"]*"[^>]*src="([^"]+)"`)
	durationRe = lazyre.New(`(\d+:\d{2})`)
	dateRe     = lazyre.New(`(\d{4}-\d{2}-\d{2})`)
	perfRe     = lazyre.New(`<a\s+href="[^"]*models/[^"]+\.html">([^<]+)</a>`)
	maxPageRe  = lazyre.New(`movies_(\d+)_d\.html`)

	modelSlugRe = lazyre.New(`/models/[^/]+\.html$`)

	detailDescRe = lazyre.New(`(?s)<div class="description">\s*<h3>[^<]*</h3>\s*<p>(.*?)</p>`)
	detailTagsRe = lazyre.New(`(?s)<ul class="tags">(.*?)</ul>`)
	detailTagRe  = lazyre.New(`<a[^>]*>([^<]+)</a>`)

	brTagRe    = lazyre.New(`<br\s*/?\s*>`)
	stripTagRe = lazyre.New(`<[^>]+>`)
)

type sceneItem struct {
	id         string
	title      string
	url        string
	thumb      string
	date       time.Time
	duration   int
	performers []string
}

func parseListingPage(body []byte) []sceneItem {
	page := string(body)
	starts := cardRe.FindAllStringIndex(page, -1)
	items := make([]sceneItem, 0, len(starts))

	for i, loc := range starts {
		start := loc[0]
		end := len(page)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		block := page[start:end]

		var item sceneItem

		if m := sceneIDRe.FindStringSubmatch(block); m != nil {
			item.id = m[1]
		}
		if item.id == "" {
			continue
		}

		if m := titleRe.FindStringSubmatch(block); m != nil {
			item.title = strings.TrimSpace(html.UnescapeString(m[1]))
		}

		if m := sceneURLRe.FindStringSubmatch(block); m != nil {
			item.url = strings.TrimSpace(m[1])
		}

		if m := thumbRe.FindStringSubmatch(block); m != nil {
			item.thumb = m[1]
		}

		if m := durationRe.FindStringSubmatch(block); m != nil {
			item.duration = parseutil.ParseDurationColon(m[1])
		}

		if m := dateRe.FindStringSubmatch(block); m != nil {
			if t, err := time.Parse("2006-01-02", m[1]); err == nil {
				item.date = t.UTC()
			}
		}

		for _, m := range perfRe.FindAllStringSubmatch(block, -1) {
			name := strings.TrimSpace(html.UnescapeString(m[1]))
			if name != "" {
				item.performers = append(item.performers, name)
			}
		}

		items = append(items, item)
	}
	return items
}

type detailData struct {
	description string
	tags        []string
}

func parseDetailPage(body []byte) detailData {
	var d detailData

	if m := detailDescRe.FindSubmatch(body); m != nil {
		raw := strings.TrimSpace(string(m[1]))
		raw = brTagRe.ReplaceAllString(raw, "\n")
		raw = stripTagRe.ReplaceAllString(raw, "")
		d.description = strings.TrimSpace(html.UnescapeString(raw))
	}

	if m := detailTagsRe.FindSubmatch(body); m != nil {
		for _, tm := range detailTagRe.FindAllSubmatch(m[1], -1) {
			tag := strings.TrimSpace(string(tm[1]))
			if tag != "" {
				d.tags = append(d.tags, tag)
			}
		}
	}

	return d
}

func estimateTotal(body []byte) int {
	maxPage := 1
	for _, m := range maxPageRe.FindAllSubmatch(body, -1) {
		n, _ := strconv.Atoi(string(m[1]))
		if n > maxPage {
			maxPage = n
		}
	}
	return maxPage * perPage
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	now := time.Now().UTC()
	model := modelSlugRe.MatchString(studioURL)
	if model {
		scraper.Debugf(1, "%s: detected model page", s.cfg.SiteID)
	}

	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[sceneItem]{
		SiteID:  s.cfg.SiteID,
		Workers: 1,
		CardID:  func(it sceneItem) string { return it.id },
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[sceneItem], error) {
			pageURL := fmt.Sprintf("%s/categories/movies_%d_d.html", s.base, page)
			if model {
				pageURL = studioURL
				if !strings.HasPrefix(pageURL, "http") {
					pageURL = s.base + pageURL
				}
			}
			body, err := s.fetchPage(ctx, pageURL)
			if err != nil {
				return scraper.CrawlPage[sceneItem]{}, err
			}
			res := scraper.CrawlPage[sceneItem]{
				Cards: parseListingPage(body),
				Raw:   len(cardRe.FindAllIndex(body, -1)),
				// A model page is one page; the catalogue is walked to an empty page.
				Done: model,
			}
			if model {
				res.Total = len(res.Cards)
			} else if page == 1 {
				res.Total = estimateTotal(body)
				res.ExpectScenes = true
			}
			return res, nil
		},
		Detail: func(ctx context.Context, it sceneItem) (models.Scene, error) {
			return s.buildScene(ctx, it, now)
		},
	})
}

// buildScene returns the scene the card gives, with the detail page's fields
// when it can be fetched; a failed fetch comes back with the listing scene.
func (s *Scraper) buildScene(ctx context.Context, item sceneItem, now time.Time) (models.Scene, error) {
	url := item.url
	if strings.HasPrefix(url, "/") {
		url = s.base + url
	}
	thumb := item.thumb
	if strings.HasPrefix(thumb, "/") {
		thumb = s.base + thumb
	}

	scene := models.Scene{
		ID:         item.id,
		SiteID:     s.cfg.SiteID,
		StudioURL:  s.base,
		Title:      item.title,
		URL:        url,
		Thumbnail:  thumb,
		Date:       item.date,
		Duration:   item.duration,
		Performers: item.performers,
		Studio:     s.cfg.StudioName,
		ScrapedAt:  now,
	}
	if item.url == "" {
		return scene, nil
	}
	body, err := s.fetchPage(ctx, url)
	if err != nil {
		return scene, err
	}
	detail := parseDetailPage(body)
	scene.Description = detail.description
	scene.Tags = detail.tags
	return scene, nil
}

func (s *Scraper) fetchPage(ctx context.Context, url string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     url,
		Headers: httpx.BrowserHeaders(httpx.UserAgentChrome),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}
