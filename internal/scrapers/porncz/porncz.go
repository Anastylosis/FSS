package porncz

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

const (
	defaultBase = "https://www.porncz.com"
	siteID      = "porncz"
	studioName  = "PornCZ"
	perPage     = 30
)

var matchRe = lazyre.New(`^https?://(?:www\.)?porncz\.com(?:/|$)`)

type Scraper struct {
	client *http.Client
	base   string
}

// RecommendedDelay is the pace this scraper was written against. It is **not**
// silently enforced — the operator's `opts.Delay` is always honoured, including
// `--delay 0` — but `WarnDelayBelow` surfaces a one-shot stderr warning below it.
const RecommendedDelay = 500 * time.Millisecond

func New() *Scraper {
	return &Scraper{
		client: httpx.NewClient(30 * time.Second),
		base:   defaultBase,
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"porncz.com",
		"porncz.com/en/pornstars/{slug}",
		"porncz.com/en/free-trailers/{slug}",
	}
}

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

type listItem struct {
	slug  string
	title string
	thumb string
	site  string
}

var (
	pornstarPathRe = lazyre.New(`/en/pornstars/([a-z0-9-]+)`)
	trailersPathRe = lazyre.New(`/en/free-trailers/([a-z0-9-]+)`)
)

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	scraper.WarnDelayBelow("porncz", opts.Delay, RecommendedDelay)

	single := pornstarPathRe.MatchString(studioURL) || trailersPathRe.MatchString(studioURL)
	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[listItem]{
		SiteID:  siteID,
		Workers: 4,
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[listItem], error) {
			if single {
				body, err := s.fetchPage(ctx, studioURL)
				if err != nil {
					return scraper.CrawlPage[listItem]{}, err
				}
				items := parseListingCards(body)
				return scraper.CrawlPage[listItem]{Cards: items, Raw: len(items), Total: len(items), Done: true}, nil
			}
			body, err := s.fetchPage(ctx, fmt.Sprintf("%s/en/videos?sort=new&page=%d", s.base, page))
			if err != nil {
				return scraper.CrawlPage[listItem]{}, err
			}
			items := parseListingCards(body)
			res := scraper.CrawlPage[listItem]{Cards: items, Raw: len(items), Done: len(items) < perPage}
			if page == 1 {
				res.Total = parseTotalPages(body) * perPage
			}
			return res, nil
		},
		CardID: func(it listItem) string { return it.slug },
		Detail: func(ctx context.Context, it listItem) (models.Scene, error) {
			return s.fetchDetail(ctx, it, studioURL)
		},
	})
}

var (
	cardStartRe = lazyre.New(`(?s)class="card card--item video-thumbnails"`)
	slugRe      = lazyre.New(`href="/en/([a-z0-9][a-z0-9-]*)" class="card__link`)
	thumbRe     = lazyre.New(`data-src="(https://img2\.porncz\.com/[^"]+)"`)
	altRe       = lazyre.New(`alt="([^"]+)"`)
	siteRe      = lazyre.New(`icon-website[^<]*</i>\s*([a-z0-9.-]+\.\w+)`)
)

func parseListingCards(body []byte) []listItem {
	starts := cardStartRe.FindAllIndex(body, -1)
	seen := map[string]bool{}
	var items []listItem

	for i, loc := range starts {
		end := len(body)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		card := body[loc[0]:end]

		m := slugRe.FindSubmatch(card)
		if m == nil {
			continue
		}
		slug := string(m[1])
		if seen[slug] {
			continue
		}
		seen[slug] = true

		item := listItem{slug: slug}

		if tm := thumbRe.FindSubmatch(card); tm != nil {
			item.thumb = string(tm[1])
		}
		if am := altRe.FindSubmatch(card); am != nil {
			item.title = html.UnescapeString(string(am[1]))
		}
		if sm := siteRe.FindSubmatch(card); sm != nil {
			item.site = string(sm[1])
		}

		items = append(items, item)
	}
	return items
}

var maxPageRe = lazyre.New(`page=(\d+)`)

func parseTotalPages(body []byte) int {
	maxPage := 0
	for _, m := range maxPageRe.FindAllSubmatch(body, -1) {
		if n, err := strconv.Atoi(string(m[1])); err == nil && n > maxPage {
			maxPage = n
		}
	}
	return maxPage
}

func (s *Scraper) fetchDetail(ctx context.Context, item listItem, studioURL string) (models.Scene, error) {
	sceneURL := s.base + "/en/" + item.slug
	// What the card alone gives, so Crawl can keep the scene when the detail fails.
	stub := models.Scene{
		ID:        item.slug,
		SiteID:    siteID,
		StudioURL: studioURL,
		Title:     item.title,
		URL:       sceneURL,
		Thumbnail: item.thumb,
		Studio:    studioName,
		ScrapedAt: time.Now().UTC(),
	}
	if stub.Title == "" {
		stub = models.Scene{} // no ID: Crawl sends the error alone
	}
	body, err := s.fetchPage(ctx, sceneURL)
	if err != nil {
		return stub, fmt.Errorf("detail %s: %w", item.slug, err)
	}

	vo := parseutil.ExtractVideoObject(body)
	if vo == nil {
		return stub, scraper.ParseError(sceneURL, fmt.Errorf("detail %s: no VideoObject JSON-LD", item.slug))
	}

	title := strings.TrimSpace(vo.Name)
	if title == "" {
		title = item.title
	}

	var date time.Time
	var dateErr error
	if raw := strings.TrimSpace(vo.UploadDate); raw != "" {
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			date = t.UTC()
		} else if t, err := time.Parse("2006-01-02", raw[:min(len(raw), 10)]); err == nil {
			date = t.UTC()
		} else if strings.ContainsAny(raw, "0123456789") {
			dateErr = scraper.NonFatal(scraper.ParseError(sceneURL, fmt.Errorf("unreadable date %q", raw)))
		}
	}

	var performers []string
	for _, name := range vo.Actors {
		name = strings.TrimSpace(name)
		if name != "" {
			performers = append(performers, name)
		}
	}

	thumb := vo.ThumbnailURL
	if thumb == "" {
		thumb = item.thumb
	}

	now := time.Now().UTC()
	return models.Scene{
		ID:          item.slug,
		SiteID:      siteID,
		StudioURL:   studioURL,
		Title:       title,
		URL:         sceneURL,
		Date:        date,
		Description: strings.TrimSpace(vo.Description),
		Thumbnail:   thumb,
		Performers:  performers,
		Studio:      studioName,
		Series:      strings.TrimSpace(vo.PartOfSeries),
		Duration:    parseutil.ParseDurationISO(vo.Duration),
		ScrapedAt:   now,
	}, dateErr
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
