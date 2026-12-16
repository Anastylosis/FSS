package adultprimeutil

import (
	"context"
	"encoding/json"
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

const defaultBase = "https://adultprime.com"

type SiteConfig struct {
	SiteID     string
	Slug       string // e.g. "Clubsweethearts" — used in ?website= and ?site= params
	StudioName string
}

type Scraper struct {
	client *http.Client
	base   string
	cfg    SiteConfig
}

func New(cfg SiteConfig) *Scraper {
	return &Scraper{
		client: httpx.NewClient(30 * time.Second),
		base:   defaultBase,
		cfg:    cfg,
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string { return s.cfg.SiteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"adultprime.com/studios/studio/" + s.cfg.Slug,
		"adultprime.com/studios/videos?website=" + s.cfg.Slug,
		"adultprime.com/studios/videos?website=" + s.cfg.Slug + "&niche={niche}",
	}
}

var matchRe = lazyre.New(`^https?://(?:www\.)?adultprime\.com/studios/(?:studio|videos)`)

func (s *Scraper) MatchesURL(u string) bool {
	if !matchRe.MatchString(u) {
		return false
	}
	lower := strings.ToLower(u)
	slug := strings.ToLower(s.cfg.Slug)
	return strings.Contains(lower, "/studio/"+slug) ||
		strings.Contains(lower, "website="+slug)
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

var nicheRe = lazyre.New(`[?&]niche=([^&#]+)`)

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	niche := ""
	if m := nicheRe.FindStringSubmatch(studioURL); m != nil {
		niche = m[1]
		scraper.Debugf(1, "%s: detected niche filter: %s", s.cfg.SiteID, niche)
	}

	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[listingItem]{
		SiteID:  s.cfg.SiteID,
		Workers: 4,
		CardID:  func(it listingItem) string { return it.id },
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[listingItem], error) {
			url := fmt.Sprintf("%s/studios/videos?website=%s&page=%d", s.base, s.cfg.Slug, page)
			if niche != "" {
				url += "&niche=" + niche
			}
			body, err := s.fetchPage(ctx, url)
			if err != nil {
				return scraper.CrawlPage[listingItem]{}, err
			}
			items := parseListingPage(body)
			p := parseParams(body)
			total := p.Total
			if total == 0 {
				total = len(items)
			}
			raw := len(blockRe.FindAllIndex(body, -1))
			return scraper.CrawlPage[listingItem]{
				Cards: items,
				Raw:   raw,
				Total: total,
				// A page with no cards is never "the last page": that would hide an empty page 1.
				Done: raw > 0 && page*p.PageSize >= p.Total,
				// Without a niche filter the walk is the whole catalogue.
				ExpectScenes: niche == "",
			}, nil
		},
		Detail: func(ctx context.Context, it listingItem) (models.Scene, error) {
			return s.fetchDetail(ctx, studioURL, it)
		},
	})
}

type listingItem struct {
	id       string
	title    string
	date     string
	duration string
	thumb    string
}

type pageParams struct {
	Total    int    `json:"total"`
	PageSize int    `json:"pageSize"`
	Page     int    `json:"page"`
	Website  string `json:"website"`
}

var paramsRe = lazyre.New(`var params = (\{[^}]+\})`)

func parseParams(body []byte) pageParams {
	m := paramsRe.FindSubmatch(body)
	if m == nil {
		return pageParams{}
	}
	var p pageParams
	_ = json.Unmarshal(m[1], &p)
	return p
}

var (
	blockRe     = lazyre.New(`(?s)static-thumb-view[^"]*">\s*<div class="model-wrapper portal-video-wrapper">(.*?)</div>\s*</div>\s*</div>`)
	videoLinkRe = lazyre.New(`href="/studios/video/(\d+)\?site=([^"]*)"`)
	titleListRe = lazyre.New(`class="description-title[^"]*">([^<]+)</span>`)
	dateListRe  = lazyre.New(`class="description-releasedate"><i class="fa fa-calendar"></i>\s*([^<]+)</span>`)
	durListRe   = lazyre.New(`class="description-duration"><i class="fa fa-clock-o"></i>\s*([^<]+)</span>`)
	thumbListRe = lazyre.New(`background-image:\s*url\(([^)]+)\)`)
)

// Only the studio's own grid uses static-thumb-view; the network carousel below it
// uses scrollable-row-item and lists other studios' scenes.
func parseListingPage(body []byte) []listingItem {
	blocks := blockRe.FindAllSubmatch(body, -1)
	seen := map[string]bool{}
	var items []listingItem

	for _, b := range blocks {
		block := b[1]

		lm := videoLinkRe.FindSubmatch(block)
		if lm == nil {
			continue
		}
		id := string(lm[1])
		if seen[id] {
			continue
		}
		seen[id] = true

		item := listingItem{id: id}

		if m := titleListRe.FindSubmatch(block); m != nil {
			item.title = strings.TrimSpace(html.UnescapeString(string(m[1])))
		}
		if m := dateListRe.FindSubmatch(block); m != nil {
			item.date = strings.TrimSpace(string(m[1]))
		}
		if m := durListRe.FindSubmatch(block); m != nil {
			item.duration = strings.TrimSpace(string(m[1]))
		}
		if m := thumbListRe.FindSubmatch(block); m != nil {
			item.thumb = string(m[1])
		}

		items = append(items, item)
	}
	return items
}

var (
	detailTitleRe = lazyre.New(`(?s)<h1 class="\s*update-info-title">\s*(.*?)\s*(?:Full video by|</h1>)`)
	detailDescRe  = lazyre.New(`(?s)class="update-info-line ap-limited-description-text[^"]*">\s*(.*?)\s*</p>`)
	detailPerfRe  = lazyre.New(`href="/pornstar/[^"]*"[^>]*>\s*([^<]+?)\s*</a>`)
	detailNicheRe = lazyre.New(`href='/studios/videos\?niche=[^']*'\s*class='site-link'>([^<]+)</a>`)
	detailDateRe  = lazyre.New(`class="description-releasedate"><i class="fa fa-calendar"></i>\s*(\d{2}-\d{2}-\d{4})</span>`)
	detailDurRe   = lazyre.New(`class="description-duration[^"]*"><i class="fa fa-clock-o"></i>\s*(\d+)\s*min`)
)

func (s *Scraper) fetchDetail(ctx context.Context, studioURL string, item listingItem) (models.Scene, error) {
	scene := models.Scene{
		ID:        item.id,
		SiteID:    s.cfg.SiteID,
		StudioURL: studioURL,
		Title:     item.title,
		URL:       fmt.Sprintf("%s/studios/video/%s?site=%s", s.base, item.id, strings.ToLower(s.cfg.Slug)),
		Thumbnail: item.thumb,
		Studio:    s.cfg.StudioName,
		Date:      listingDate(item.date),
		Duration:  parseutil.ParseDurationColon(item.duration),
		ScrapedAt: time.Now().UTC(),
	}

	url := fmt.Sprintf("%s/studios/video/%s?site=%s", s.base, item.id, s.cfg.Slug)
	body, err := s.fetchPage(ctx, url)
	if err != nil {
		return scene, fmt.Errorf("detail %s: %w", item.id, err)
	}

	if m := detailTitleRe.FindSubmatch(body); m != nil {
		t := strings.TrimSpace(html.UnescapeString(string(m[1])))
		if t != "" {
			scene.Title = t
		}
	}

	if m := detailDescRe.FindSubmatch(body); m != nil {
		scene.Description = strings.TrimSpace(html.UnescapeString(string(m[1])))
	}

	perfMatches := detailPerfRe.FindAllSubmatch(body, -1)
	seen := map[string]bool{}
	for _, m := range perfMatches {
		name := strings.TrimSpace(html.UnescapeString(string(m[1])))
		if name != "" && !seen[name] {
			seen[name] = true
			scene.Performers = append(scene.Performers, name)
		}
	}

	nicheMatches := detailNicheRe.FindAllSubmatch(body, -1)
	seenTag := map[string]bool{}
	for _, m := range nicheMatches {
		tag := strings.TrimSpace(html.UnescapeString(string(m[1])))
		if tag != "" && !seenTag[tag] {
			seenTag[tag] = true
			scene.Tags = append(scene.Tags, tag)
		}
	}

	if m := detailDateRe.FindSubmatch(body); m != nil {
		if t, err := time.Parse("2-1-2006", string(m[1])); err == nil {
			scene.Date = t.UTC()
		}
	}

	if m := detailDurRe.FindSubmatch(body); m != nil {
		if mins, _ := strconv.Atoi(string(m[1])); mins > 0 {
			scene.Duration = mins * 60
		}
	}

	return scene, nil
}

func listingDate(s string) time.Time {
	t, err := time.Parse("Jan 2, 2006", s)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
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
