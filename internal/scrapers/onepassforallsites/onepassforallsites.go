package onepassforallsites

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	hubBase    = "https://1passforallsites.com"
	siteID     = "1passforallsites"
	studioName = "1 Pass for All Sites"
)

var childDomains = []string{
	"18virginsex.com",
	"amourbabes.com",
	"creampiedsweeties.com",
	"daddiesanddarlings.com",
	"dirtyass2mouth.com",
	"dirtydaddysgirls.com",
	"domywifeslut.com",
	"drilledmouths.com",
	"friskybabysitters.com",
	"hornythieftales.com",
	"hornyinhospital.com",
	"ifuckedherfinally.com",
	"lovelyteenland.com",
	"milfsonsticks.com",
	"mommiesdobunnies.com",
	"oldgoesyoung.com",
	"oldyounganal.com",
	"shabbyvirgins.com",
	"shemadeuslesbians.com",
	"spoiledvirgins.com",
	"straponservice.com",
	"trickyoldteacher.com",
	"wildyounghoneys.com",
	"younganaltryouts.com",
	"youngandbanged.com",
	"youngcumgulpers.com",
	"younglesbiansportal.com",
	"youngmodelscasting.com",
	"youngpornhomevideo.com",
}

var matchRe *regexp.Regexp

// RecommendedDelay is the pace this scraper was written against. It is **not**
// silently enforced — the operator's `opts.Delay` is always honoured, including
// `--delay 0` — but `WarnDelayBelow` surfaces a one-shot stderr warning below it.
const RecommendedDelay = 500 * time.Millisecond

func init() {
	parts := []string{`1passforallsites\.com`}
	for _, d := range childDomains {
		parts = append(parts, regexp.QuoteMeta(d))
	}
	matchRe = regexp.MustCompile(`^https?://(?:www\.)?(?:` + strings.Join(parts, "|") + `)(?:/|$)`)
	scraper.Register(New())
}

type Scraper struct {
	client *http.Client
	base   string
}

func New() *Scraper {
	return &Scraper{
		client: httpx.NewClient(30 * time.Second),
		base:   hubBase,
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"1passforallsites.com",
		"1passforallsites.com/episode/{id}/{slug}",
		"oldgoesyoung.com",
		"trickyoldteacher.com",
		"spoiledvirgins.com",
	}
}

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

type listItem struct {
	id        string
	slug      string
	title     string
	thumb     string
	performer string
	date      string
	series    string
	desc      string
	url       string
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	scraper.WarnDelayBelow(siteID, opts.Delay, RecommendedDelay)
	s.crawl(ctx, s.resolveBase(studioURL), studioURL, opts, out)
}

var childDomainRe = lazyre.New(`^https?://(?:www\.)?([a-z0-9.-]+\.\w+)`)

func (s *Scraper) resolveBase(studioURL string) string {
	m := childDomainRe.FindStringSubmatch(studioURL)
	if m == nil {
		return s.base
	}
	domain := m[1]
	if domain == "1passforallsites.com" {
		return s.base
	}
	for _, d := range childDomains {
		if domain == d || domain == "www."+d {
			return "https://" + d
		}
	}
	return s.base
}

func (s *Scraper) crawl(ctx context.Context, base, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	isHub := base == s.base
	// The hub serves 38 cards a page and the child domains 18, so a hardcoded
	// page size read every child's first page as its last and truncated the
	// catalogue at 18 scenes. The first page's own count is the page size, and
	// the pager's highest page number is the end of the walk.
	pageSize, lastPage := 0, 0

	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[listItem]{
		SiteID:  siteID,
		Workers: 4,
		CardID:  func(it listItem) string { return it.id },
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[listItem], error) {
			var pageURL string
			if isHub {
				pageURL = fmt.Sprintf("%s/scenes?page=%d&site=0", base, page)
			} else {
				pageURL = fmt.Sprintf("%s/?page=%d", base, page)
			}
			body, err := s.fetchPage(ctx, pageURL)
			if err != nil {
				return scraper.CrawlPage[listItem]{}, err
			}
			items := parseListingCards(body, base)
			if page == 1 {
				pageSize, lastPage = len(items), parseTotalPages(body)
			}
			// With no pager to read, a short page is the only end signal left.
			done := (lastPage > 0 && page >= lastPage) || (lastPage == 0 && pageSize > 0 && len(items) < pageSize)
			total := 0
			if page == 1 {
				total = lastPage * pageSize
			}
			return scraper.CrawlPage[listItem]{
				Cards:        items,
				Total:        total,
				Raw:          len(cardRe.FindAll(body, -1)),
				Done:         len(items) > 0 && done,
				ExpectScenes: true,
			}, nil
		},
		Detail: func(ctx context.Context, it listItem) (models.Scene, error) {
			sc, err := s.fetchDetail(ctx, it, studioURL)
			if err != nil {
				if it.title == "" {
					return models.Scene{}, err
				}
				return sc, err
			}
			if it.date != "" && sc.Date.IsZero() {
				return sc, scraper.NonFatal(scraper.ParseError(it.url, fmt.Errorf("unreadable date %q", it.date)))
			}
			return sc, nil
		},
	})
}

var (
	cardRe = lazyre.New(
		`(?s)<a class="tn" href="(?:https?://[^"]*)?/episode/(\d+)/([^"]+)"` +
			`(?:\s+title="([^"]*)")?>` +
			`(.*?)</li>`,
	)
	thumbRe  = lazyre.New(`(?:<img src='([^']+)'|<img src="([^"]+)")`)
	dateRe   = lazyre.New(`(?:added </span>|Added:\s*<span>)([^<]+)`)
	modelsRe = lazyre.New(`<p class="tn-models"><a[^>]*>([^<]+)`)
	perfRe   = lazyre.New(`<p class="tn-title"><a[^>]*href="/model[^"]*"[^>]*>([^<]+)`)
	titleRe  = lazyre.New(`<p class="tn-title"><a[^>]*(?:\s+title="([^"]+)")?[^>]*>([^<]+)`)
	descRe   = lazyre.New(`<p class="tn-desc">([^<]+)`)
	sourceRe = lazyre.New(`<p class="tn-source"><span>from: </span><a[^>]*>([^<]+)`)
)

func parseListingCards(body []byte, base string) []listItem {
	matches := cardRe.FindAllSubmatch(body, -1)
	seen := map[string]bool{}
	var items []listItem

	for _, m := range matches {
		id := string(m[1])
		if seen[id] {
			continue
		}
		seen[id] = true

		slug := string(m[2])
		rest := m[4]

		title := html.UnescapeString(string(m[3]))
		if title == "" {
			// The hub's tn-title line names the model; its title is on the detail page.
			if tm := titleRe.FindSubmatch(rest); tm != nil && !perfRe.Match(rest) {
				if len(tm[1]) > 0 {
					title = html.UnescapeString(string(tm[1]))
				} else {
					title = strings.TrimSuffix(strings.TrimSpace(html.UnescapeString(string(tm[2]))), "…")
				}
			}
		}

		item := listItem{
			id:    id,
			slug:  slug,
			title: title,
			url:   base + "/episode/" + id + "/" + slug,
		}

		if tm := thumbRe.FindSubmatch(rest); tm != nil {
			if len(tm[1]) > 0 {
				item.thumb = string(tm[1])
			} else {
				item.thumb = string(tm[2])
			}
		}
		if dm := dateRe.FindSubmatch(rest); dm != nil {
			item.date = strings.TrimSpace(string(dm[1]))
		}
		if pm := modelsRe.FindSubmatch(rest); pm != nil {
			item.performer = strings.TrimSpace(html.UnescapeString(string(pm[1])))
		} else if pm := perfRe.FindSubmatch(rest); pm != nil {
			item.performer = strings.TrimSpace(html.UnescapeString(string(pm[1])))
		}
		if dm := descRe.FindSubmatch(rest); dm != nil {
			item.desc = strings.TrimSpace(html.UnescapeString(string(dm[1])))
		}
		if sm := sourceRe.FindSubmatch(rest); sm != nil {
			item.series = strings.TrimSpace(string(sm[1]))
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

var (
	detailDescRe  = lazyre.New(`(?s)<h\d[^>]*>Description</h\d>\s*<p[^>]*>(.*?)</p>`)
	detailTagsRe  = lazyre.New(`(?s)<p class="niches-list">(.*?)</p>`)
	detailTagRe   = lazyre.New(`>([^<]+)</a>`)
	detailModelRe = lazyre.New(`<p class="sp-info-name">.*?<a[^>]*>([^<]+)`)
	detailPathRe  = lazyre.New(`(?s)<p class="path">(.*?)</p>`)
	detailLinkRe  = lazyre.New(`<a[^>]*>([^<]+)</a>`)
)

type detailData struct {
	title       string
	description string
	tags        []string
	performer   string
	series      string
}

func parseDetailPage(body []byte) detailData {
	var d detailData

	if m := detailDescRe.FindSubmatch(body); m != nil {
		d.description = strings.TrimSpace(html.UnescapeString(string(m[1])))
	}

	if m := detailTagsRe.FindSubmatch(body); m != nil {
		for _, tm := range detailTagRe.FindAllSubmatch(m[1], -1) {
			tag := strings.TrimSpace(string(tm[1]))
			if tag != "" {
				d.tags = append(d.tags, tag)
			}
		}
	}

	if m := detailModelRe.FindSubmatch(body); m != nil {
		name := strings.TrimSpace(string(m[1]))
		if i := strings.Index(name, " <"); i >= 0 {
			name = name[:i]
		}
		d.performer = strings.TrimSpace(name)
	}

	if m := detailPathRe.FindSubmatch(body); m != nil {
		if i := bytes.LastIndex(m[1], []byte(">")); i >= 0 {
			tail := strings.ReplaceAll(html.UnescapeString(string(m[1][i+1:])), "\u00a0", " ")
			d.title = strings.TrimSpace(tail)
		}
		links := detailLinkRe.FindAllSubmatch(m[1], -1)
		for _, l := range links {
			name := strings.TrimSpace(string(l[1]))
			if name != "" && !strings.EqualFold(name, "Home") {
				d.series = name
				break
			}
		}
	}

	return d
}

// fetchDetail returns the scene built from the listing card plus its detail
// page. When the page cannot be fetched it returns the card's scene with the
// error.
func (s *Scraper) fetchDetail(ctx context.Context, item listItem, studioURL string) (models.Scene, error) {
	var date time.Time
	if item.date != "" {
		if t, err := time.Parse("2 Jan 2006", item.date); err == nil {
			date = t.UTC()
		}
	}
	scene := models.Scene{
		ID:          item.id,
		SiteID:      siteID,
		StudioURL:   studioURL,
		Title:       item.title,
		URL:         item.url,
		Date:        date,
		Description: item.desc,
		Thumbnail:   item.thumb,
		Studio:      studioName,
		Series:      item.series,
		ScrapedAt:   time.Now().UTC(),
	}
	if item.performer != "" {
		scene.Performers = []string{item.performer}
	}

	body, err := s.fetchPage(ctx, item.url)
	if err != nil {
		return scene, fmt.Errorf("detail %s: %w", item.id, err)
	}

	detail := parseDetailPage(body)
	if scene.Title == "" {
		scene.Title = detail.title
	}
	if scene.Title == "" {
		return models.Scene{}, scraper.ParseError(item.url, errors.New("no title on the listing card or the scene page"))
	}
	if detail.description != "" {
		scene.Description = detail.description
	}
	if detail.performer != "" {
		scene.Performers = []string{detail.performer}
	}
	if detail.series != "" {
		scene.Series = detail.series
	}
	scene.Tags = detail.tags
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
