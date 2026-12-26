package fpnutil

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
	Domain     string
	SiteBase   string
	StudioName string
}

type Scraper struct {
	Client *http.Client
	cfg    SiteConfig
}

// pageSize is the listing's cards per page, for the progress estimate.
const pageSize = 20

func New(cfg SiteConfig) *Scraper {
	return &Scraper{Client: httpx.NewClient(30 * time.Second), cfg: cfg}
}
func (s *Scraper) Run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	kind, value := classifyURL(studioURL)
	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[listingScene]{
		SiteID:  s.cfg.SiteID,
		Workers: 4,
		CardID:  func(ls listingScene) string { return ls.ID },
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[listingScene], error) {
			body, err := s.fetchPage(ctx, listingURL(s.cfg.SiteBase, kind, value, page))
			if err != nil {
				return scraper.CrawlPage[listingScene]{}, err
			}
			// A model page is one un-paginated listing in no date order at all
			// (live, Jessica Starling's ran 2026-09, 2023-12, 2022-10, 2024-11),
			// but it is a single page, so the known-scene stop costs nothing.
			raw := len(cardRe.FindAllIndex(body, -1))
			cards := ParseListingPage(body)
			total := 0
			if page == 1 {
				// Estimate from the pager: the last linked page times a full page.
				total = len(cards)
				if kind != filterModel {
					total = pageSize * extractMaxPage(body)
				}
			}
			return scraper.CrawlPage[listingScene]{
				Cards:        cards,
				Raw:          raw,
				Total:        total,
				Done:         kind == filterModel || (raw > 0 && !hasNextPage(body, page)),
				ExpectScenes: kind == filterAll,
			}, nil
		},
		Detail: func(ctx context.Context, ls listingScene) (models.Scene, error) {
			return s.fetchDetail(ctx, studioURL, ls, 0)
		},
	})
}

type filterKind int

const (
	filterAll filterKind = iota
	filterModel
	filterCategory
)

var (
	modelURLRe    = lazyre.New(`/models/([^/?#]+)\.html`)
	categoryURLRe = lazyre.New(`/(?:porn-categories|channels)/([^/?#]+)`)
)

func classifyURL(u string) (filterKind, string) {
	if m := modelURLRe.FindStringSubmatch(u); m != nil {
		return filterModel, m[1]
	}
	if m := categoryURLRe.FindStringSubmatch(u); m != nil {
		slug := m[1]
		if slug == "movies" || slug == "" {
			return filterAll, ""
		}
		return filterCategory, slug
	}
	return filterAll, ""
}

func listingURL(siteBase string, kind filterKind, value string, page int) string {
	switch kind {
	case filterModel:
		return fmt.Sprintf("%s/models/%s.html", siteBase, value)
	case filterCategory:
		return fmt.Sprintf("%s/porn-categories/%s/?page=%d&sort=most-recent", siteBase, value, page)
	default:
		return fmt.Sprintf("%s/porn-categories/movies/?page=%d&sort=most-recent", siteBase, page)
	}
}

type listingScene struct {
	ID         string
	Slug       string
	Title      string
	Thumb      string
	Duration   int
	Performers []string
}

var (
	// The grid listings carry the scene id in data-setid. The model page was
	// rebuilt as a "swimlane" whose cards leave data-setid empty and put the id
	// in data-scene-id instead, so every model page parsed to zero cards.
	cardRe      = lazyre.New(`data-(?:setid|scene-id)="(\d+)"`)
	titleLinkRe = lazyre.New(`<a[^>]*title="([^"]*)"[^>]*href="/trailers/([^"]+)"`)
	durationRe  = lazyre.New(`class="video-data">(\d+)\s*min</div>`)
	thumbRe     = lazyre.New(`data-src="(https://c[a-f0-9]+\.mjedge\.net/content/contentthumbs/[^"]+)"`)
	performerRe = lazyre.New(`<a[^>]*\shref="/models/[^"]+"[^>]*>([^<]+)</a>`)
)

func ParseListingPage(body []byte) []listingScene {
	s := string(body)
	cardLocs := cardRe.FindAllStringSubmatchIndex(s, -1)
	var scenes []listingScene

	for i, loc := range cardLocs {
		start := loc[0]
		end := len(s)
		if i+1 < len(cardLocs) {
			end = cardLocs[i+1][0]
		}
		block := s[start:end]

		id := s[loc[2]:loc[3]]

		titleM := titleLinkRe.FindStringSubmatch(block)
		if titleM == nil {
			continue
		}
		title := html.UnescapeString(titleM[1])
		slug := titleM[2]

		var dur int
		if m := durationRe.FindStringSubmatch(block); m != nil {
			dur, _ = strconv.Atoi(m[1])
			dur *= 60
		}

		var thumb string
		if m := thumbRe.FindStringSubmatch(block); m != nil {
			thumb = m[1]
		}

		var performers []string
		seen := map[string]bool{}
		for _, m := range performerRe.FindAllStringSubmatch(block, -1) {
			name := strings.TrimSpace(html.UnescapeString(m[1]))
			if name != "" && !seen[name] {
				seen[name] = true
				performers = append(performers, name)
			}
		}

		scenes = append(scenes, listingScene{
			ID:         id,
			Slug:       slug,
			Title:      title,
			Thumb:      thumb,
			Duration:   dur,
			Performers: performers,
		})
	}
	return scenes
}

var pageNumRe = lazyre.New(`[?&]page=(\d+)`)

func extractMaxPage(body []byte) int {
	matches := pageNumRe.FindAllSubmatch(body, -1)
	maxPage := 1
	for _, m := range matches {
		n, _ := strconv.Atoi(string(m[1]))
		if n > maxPage {
			maxPage = n
		}
	}
	return maxPage
}

func hasNextPage(body []byte, current int) bool {
	for _, m := range pageNumRe.FindAllSubmatch(body, -1) {
		n, _ := strconv.Atoi(string(m[1]))
		if n > current {
			return true
		}
	}
	return false
}

var (
	detailDescRe = lazyre.New(`<p\s+id="description"[^>]*>\s*([\s\S]*?)\s*</p>`)
	detailDateRe = lazyre.New(`Date Added:\s*</label>\s*(\d{4}-\d{2}-\d{2})`)
	detailTagRe  = lazyre.New(`href="/porn-categories/([^/]+)/"[^>]*>([^<]+)</a>`)
)

// fetchDetail returns the listing-only scene with the error when the detail
// page fails; Crawl paces the request.
func (s *Scraper) fetchDetail(ctx context.Context, studioURL string, ls listingScene, _ time.Duration) (models.Scene, error) {
	url := fmt.Sprintf("%s/trailers/%s/", s.cfg.SiteBase, ls.Slug)
	base := models.Scene{
		ID:         ls.ID,
		SiteID:     s.cfg.SiteID,
		StudioURL:  studioURL,
		Title:      ls.Title,
		URL:        url,
		Duration:   ls.Duration,
		Performers: ls.Performers,
		Thumbnail:  ls.Thumb,
		Studio:     s.cfg.StudioName,
		ScrapedAt:  time.Now().UTC(),
	}
	body, err := s.fetchPage(ctx, url)
	if err != nil {
		return base, fmt.Errorf("detail %s: %w", ls.ID, err)
	}

	var date time.Time
	if m := detailDateRe.FindSubmatch(body); m != nil {
		if t, err := time.Parse("2006-01-02", string(m[1])); err == nil {
			date = t.UTC()
		}
	}

	var desc string
	if m := detailDescRe.FindSubmatch(body); m != nil {
		desc = strings.TrimSpace(string(m[1]))
		desc = html.UnescapeString(desc)
	}

	var tags []string
	seen := map[string]bool{}
	for _, m := range detailTagRe.FindAllSubmatch(body, -1) {
		name := strings.TrimSpace(string(m[2]))
		if name != "" && !seen[name] {
			seen[name] = true
			tags = append(tags, name)
		}
	}

	performers := ls.Performers
	if len(performers) == 0 {
		performers = parseDetailPerformers(body)
	}

	return models.Scene{
		ID:          ls.ID,
		SiteID:      s.cfg.SiteID,
		StudioURL:   studioURL,
		Title:       ls.Title,
		URL:         url,
		Date:        date,
		Description: desc,
		Duration:    ls.Duration,
		Performers:  performers,
		Tags:        tags,
		Thumbnail:   ls.Thumb,
		Studio:      s.cfg.StudioName,
		ScrapedAt:   time.Now().UTC(),
	}, nil
}

var (
	detailPerformerBlockRe = lazyre.New(`(?s)<a\s+href="/models/[^"]+\.html">(.*?)</a>`)
	stripTagsRe            = lazyre.New(`<[^>]+>`)
)

func parseDetailPerformers(body []byte) []string {
	var performers []string
	seen := map[string]bool{}
	for _, m := range detailPerformerBlockRe.FindAllSubmatch(body, -1) {
		text := stripTagsRe.ReplaceAll(m[1], nil)
		name := strings.TrimSpace(html.UnescapeString(string(text)))
		if name != "" && !seen[name] {
			seen[name] = true
			performers = append(performers, name)
		}
	}
	return performers
}

func (s *Scraper) fetchPage(ctx context.Context, url string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{
		URL:     url,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}
