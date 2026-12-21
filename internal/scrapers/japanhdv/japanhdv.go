// Package japanhdv scrapes scene metadata from japanhdv.com, an uncensored
// JAV studio running WordPress (custom post type vms_videos).
//
// The listing at /japan-porn/ (then /japan-porn/page/N/) is newest-first and
// carries title, duration, performer, categories and thumbnail in each card. A
// worker pool then fetches each scene's detail page for the full description,
// tags, series and upload date. The scene slug is the ID.
package japanhdv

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

func init() { scraper.Register(New()) }

const studioName = "Japan HDV"

// Scraper implements scraper.StudioScraper for japanhdv.com.
type Scraper struct {
	client *http.Client
	base   string
}

// New returns a Scraper configured for the live site.
func New() *Scraper {
	return &Scraper{
		client: httpx.NewClient(30 * time.Second),
		base:   "https://japanhdv.com",
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string { return "japanhdv" }

func (s *Scraper) Patterns() []string {
	return []string{
		"japanhdv.com",
		"japanhdv.com/japan-porn",
	}
}

var matchRe = lazyre.New(`(?i)^https?://(?:www\.)?japanhdv\.com(?:/|$)`)

func (s *Scraper) MatchesURL(u string) bool {
	return matchRe.MatchString(u)
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

var (
	// cardRe isolates one scene card of the listing grid.
	cardRe      = lazyre.New(`(?s)<li class="card"[^>]*>.*?</li>`)
	cardLinkRe  = lazyre.New(`<a class="thumb" href="(https?://[^"]*?/([a-z0-9-]+)/)"`)
	cardTitleRe = lazyre.New(`(?s)<h3><a href="[^"]*">(.*?)</a></h3>`)
	cardThumbRe = lazyre.New(`<img[^>]+src="([^"]+)"`)
	cardDurRe   = lazyre.New(`<span class="dur">(\d{1,2}:\d{2}(?::\d{2})?)</span>`)
	cardWhoRe   = lazyre.New(`<p class="who">([^<]*)</p>`)
	cardMetaRe  = lazyre.New(`(?s)<p class="meta">(.*?)</p>`)
	spanRe      = lazyre.New(`<span>([^<]+)</span>`)

	// pageNumRe finds the highest /japan-porn/page/N/ number in the pager,
	// used for a one-time total estimate.
	pageNumRe = lazyre.New(`/japan-porn/page/(\d+)/`)
	nextRe    = lazyre.New(`class="next page-numbers"`)
)

type listItem struct {
	id         string
	url        string
	title      string
	thumbnail  string
	duration   int
	performers []string
	categories []string
}

func (s *Scraper) run(ctx context.Context, _ string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	now := time.Now().UTC()
	firstPage := true

	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[listItem]{
		SiteID:  "japanhdv",
		Workers: 4,
		CardID:  func(it listItem) string { return it.id },
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[listItem], error) {
			// Page 1 is the bare /japan-porn/; /page/1/ redirects to it.
			pageURL := s.base + "/japan-porn/"
			if page > 1 {
				pageURL = fmt.Sprintf("%s/japan-porn/page/%d/", s.base, page)
			}
			body, err := s.fetchPage(ctx, pageURL)
			if err != nil {
				return scraper.CrawlPage[listItem]{}, err
			}
			items := parseListing(body)
			scraper.Debugf(1, "japanhdv: page %d parsed %d cards", page, len(items))

			total := 0
			if firstPage {
				firstPage = false
				total = maxPageNum(body) * len(items)
			}
			raw := len(cardRe.FindAllIndex(body, -1))
			return scraper.CrawlPage[listItem]{
				Cards: items,
				Raw:   raw,
				Total: total,
				// A card-less page is never Done, so ExpectScenes can flag a changed theme.
				Done:         raw > 0 && !nextRe.Match(body),
				ExpectScenes: true,
			}, nil
		},
		Detail: func(ctx context.Context, it listItem) (models.Scene, error) {
			body, err := s.fetchPage(ctx, it.url)
			if err != nil {
				return toScene(it, detailData{}, now), err
			}
			d := parseDetail(body)
			sc := toScene(it, d, now)
			if d.dateErr != nil {
				return sc, scraper.NonFatal(d.dateErr)
			}
			return sc, nil
		},
	})
}

func parseListing(body []byte) []listItem {
	cards := cardRe.FindAll(body, -1)
	items := make([]listItem, 0, len(cards))
	seen := make(map[string]bool)
	for _, card := range cards {
		if it, ok := parseCard(card); ok && !seen[it.id] {
			seen[it.id] = true
			items = append(items, it)
		}
	}
	return items
}

func parseCard(card []byte) (listItem, bool) {
	m := cardLinkRe.FindSubmatch(card)
	t := cardTitleRe.FindSubmatch(card)
	if m == nil || t == nil {
		return listItem{}, false
	}
	it := listItem{
		title: cleanText(string(t[1])),
		url:   string(m[1]),
		id:    string(m[2]),
	}
	if mt := cardThumbRe.FindSubmatch(card); mt != nil {
		it.thumbnail = absURL(string(mt[1]))
	}
	if md := cardDurRe.FindSubmatch(card); md != nil {
		it.duration = parseutil.ParseDurationColon(string(md[1]))
	}
	if mw := cardWhoRe.FindSubmatch(card); mw != nil {
		if name := cleanText(string(mw[1])); name != "" {
			it.performers = []string{name}
		}
	}
	if mm := cardMetaRe.FindSubmatch(card); mm != nil {
		for _, sm := range spanRe.FindAllSubmatch(mm[1], -1) {
			if c := cleanText(string(sm[1])); c != "" {
				it.categories = append(it.categories, c)
			}
		}
	}
	return it, true
}

func maxPageNum(body []byte) int {
	maxPage := 1
	for _, m := range pageNumRe.FindAllSubmatch(body, -1) {
		if n, err := strconv.Atoi(string(m[1])); err == nil && n > maxPage {
			maxPage = n
		}
	}
	return maxPage
}

type detailData struct {
	description string
	performers  []string
	categories  []string
	series      string
	date        time.Time
	dateErr     error
}

var (
	// descRe takes the full text; og:description on this theme is truncated.
	descRe       = lazyre.New(`(?s)<div class="desc">(.*?)(?:<p class="tags">|</div>)`)
	tagsBlockRe  = lazyre.New(`(?s)<p class="tags">(.*?)</p>`)
	tagLinkRe    = lazyre.New(`<a href="https?://[^"]*"[^>]*>([^<]+)</a>`)
	chipPerfRe   = lazyre.New(`<li class="g"><a href="[^"]*/model/[^"]*">([^<]+)</a>`)
	chipSeriesRe = lazyre.New(`<li class="s"><a href="[^"]*/series/[^"]*">([^<]+)</a>`)
	uploadDateRe = lazyre.New(`"uploadDate":"([^"]+)"`)
)

func parseDetail(body []byte) detailData {
	var d detailData

	if m := descRe.FindSubmatch(body); m != nil {
		d.description = cleanText(string(m[1]))
	}
	if d.description == "" {
		d.description = cleanText(parseutil.OpenGraph(body)["og:description"])
	}
	for _, pm := range chipPerfRe.FindAllSubmatch(body, -1) {
		if name := cleanText(string(pm[1])); name != "" {
			d.performers = append(d.performers, name)
		}
	}
	if m := chipSeriesRe.FindSubmatch(body); m != nil {
		d.series = cleanText(string(m[1]))
	}
	if m := tagsBlockRe.FindSubmatch(body); m != nil {
		seen := make(map[string]bool)
		for _, tm := range tagLinkRe.FindAllSubmatch(m[1], -1) {
			tag := cleanText(string(tm[1]))
			if tag != "" && !seen[tag] {
				seen[tag] = true
				d.categories = append(d.categories, tag)
			}
		}
	}
	if m := uploadDateRe.FindSubmatch(body); m != nil {
		t, err := time.Parse(time.RFC3339, string(m[1]))
		if err != nil {
			d.dateErr = fmt.Errorf("japanhdv: bad uploadDate %q: %w", m[1], err)
		} else {
			d.date = t.UTC()
		}
	}
	return d
}

func toScene(it listItem, d detailData, now time.Time) models.Scene {
	performers := it.performers
	if len(d.performers) > len(performers) {
		performers = d.performers
	}
	categories := d.categories
	if len(categories) == 0 {
		categories = it.categories
	}
	return models.Scene{
		ID:          it.id,
		SiteID:      "japanhdv",
		StudioURL:   "https://japanhdv.com",
		Studio:      studioName,
		Title:       it.title,
		URL:         it.url,
		Description: d.description,
		Thumbnail:   it.thumbnail,
		Duration:    it.duration,
		Date:        d.date,
		Series:      d.series,
		Performers:  performers,
		Categories:  categories,
		Tags:        categories,
		ScrapedAt:   now,
	}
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

func cleanText(s string) string {
	return html.UnescapeString(strings.TrimSpace(s))
}

// absURL upgrades protocol-relative (//host/...) thumbnail URLs to https.
func absURL(u string) string {
	if strings.HasPrefix(u, "//") {
		return "https:" + u
	}
	return u
}
