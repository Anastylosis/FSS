package javdatabase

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

// maxPages bounds the listing walk. The largest studio on the site is a few
// hundred pages; this is well above that and exists only so a misbehaving
// origin cannot spin.
const maxPages = 2000

const siteID = "javdatabase"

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
		"javdatabase.com/studios/{slug}",
		"javdatabase.com/movies/",
		"javdatabase.com/uncensored/",
		"javdatabase.com/genres/{slug}",
		"javdatabase.com/series/{slug}",
		"javdatabase.com/idols/{slug}",
	}
}

var matchRe = lazyre.New(`^https?://(?:www\.)?javdatabase\.com/(?:studios|movies|uncensored|genres|series|idols)/`)

func (s *Scraper) MatchesURL(u string) bool {
	return matchRe.MatchString(u)
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

// ---- runner ----

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[listingItem]{
		SiteID:   siteID,
		Workers:  4,
		MaxPages: maxPages,
		// The origin may clamp `/page/N/` back to page 1.
		ClampsPastEnd: true,
		CardID:        func(it listingItem) string { return it.id },
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[listingItem], error) {
			body, err := s.fetchPage(ctx, buildPageURL(studioURL, page))
			if err != nil {
				return scraper.CrawlPage[listingItem]{}, err
			}
			items, raw := parseListing(body)
			last := parseLastPage(body)
			return scraper.CrawlPage[listingItem]{
				Cards: items,
				Raw:   raw,
				Total: parseTotal(body),
				// An empty page is never "the last page" for the page-1 check below.
				Done: raw > 0 && ((page == 1 && !hasPagination(body)) || (last > 0 && page >= last)),
			}, nil
		},
		Detail: func(ctx context.Context, item listingItem) (models.Scene, error) {
			return s.fetchDetail(ctx, item, studioURL)
		},
	})
}

// ---- URL helpers ----

func buildPageURL(studioURL string, page int) string {
	base := strings.TrimRight(studioURL, "/")
	if page <= 1 {
		return base + "/"
	}
	return base + "/page/" + strconv.Itoa(page) + "/"
}

var slugRe = lazyre.New(`/(?:movies|uncensored)/([^/]+)`)

func extractSlug(u string) string {
	if m := slugRe.FindStringSubmatch(u); m != nil {
		return m[1]
	}
	return ""
}

// ---- HTTP ----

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

// ---- listing parsing ----

type listingItem struct {
	id         string
	title      string
	url        string
	date       string
	thumb      string
	studio     string
	uncensored bool
}

var (
	pcardRe         = lazyre.New(`(?s)<p class="display-6 pcard">\s*<a\s+href="([^"]+)"[^>]*>(.*?)</a>`)
	cardThumbRe     = lazyre.New(`(?s)movie-cover-thumb.*?<img[^>]+src="([^"]+)"`)
	cardTitleDateRe = lazyre.New(`(?s)mt-auto[^>]*>.*?<a[^>]*>\s*(.*?)\s*</a>\s*(\d{4}-\d{2}-\d{2})`)
	cardStudioRe    = lazyre.New(`(?s)btn-primary btn-sm[^>]*>\s*<a[^>]+>\s*([^<]+?)\s*</a>`)
	lastPageRe      = lazyre.New(`href="[^"]*?/page/(\d+)/?"[^>]*aria-label="Last Page"`)
	totalRe         = lazyre.New(`name="twitter:data1"\s+content="([\d,]+)"`)
	paginationRe    = lazyre.New(`aria-label="Last Page"`)
)

func parseListingPage(body []byte) []listingItem {
	items, _ := parseListing(body)
	return items
}

// parseListing also reports the raw card count, which ends the walk; the
// parsed items leave out sponsored cards.
func parseListing(body []byte) (items []listingItem, raw int) {
	locs := pcardRe.FindAllSubmatchIndex(body, -1)
	raw = len(locs)

	for i, loc := range locs {
		url := string(body[loc[2]:loc[3]])
		label := string(body[loc[4]:loc[5]])

		if !strings.Contains(url, "/movies/") && !strings.Contains(url, "/uncensored/") {
			continue
		}

		end := len(body)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		chunk := body[loc[1]:end]

		item := parseCard(url, label, chunk)
		if item.id != "" {
			items = append(items, item)
		}
	}
	return items, raw
}

func parseCard(rawURL, label string, chunk []byte) listingItem {
	uncensored := strings.Contains(rawURL, "/uncensored/")

	item := listingItem{
		url:        rawURL,
		uncensored: uncensored,
	}

	if uncensored {
		item.id = extractSlug(rawURL)
	} else {
		item.id = strings.ToUpper(normalizeSpace(html.UnescapeString(stripTags(label))))
	}

	if m := cardThumbRe.FindSubmatch(chunk); m != nil {
		item.thumb = string(m[1])
	}

	if m := cardTitleDateRe.FindSubmatch(chunk); m != nil {
		item.title = normalizeSpace(html.UnescapeString(string(m[1])))
		item.date = string(m[2])
	}

	if m := cardStudioRe.FindSubmatch(chunk); m != nil {
		item.studio = normalizeSpace(html.UnescapeString(string(m[1])))
	}

	return item
}

func parseLastPage(body []byte) int {
	if m := lastPageRe.FindSubmatch(body); m != nil {
		n, _ := strconv.Atoi(string(m[1]))
		return n
	}
	return 0
}

func parseTotal(body []byte) int {
	if m := totalRe.FindSubmatch(body); m != nil {
		s := strings.ReplaceAll(string(m[1]), ",", "")
		n, _ := strconv.Atoi(s)
		return n
	}
	return 0
}

func hasPagination(body []byte) bool {
	return paginationRe.Match(body)
}

// ---- detail parsing ----

type detailInfo struct {
	title      string
	date       string
	duration   int
	performers []string
	tags       []string
	studio     string
	director   string
	series     string
}

var (
	detailFieldRe = lazyre.New(`(?s)<p class="mb-1"><b>([^<]+?):\s*</b>\s*(.*?)</p>`)
	tableRowRe    = lazyre.New(`(?s)<td class="tablelabel"><b>([^<]+?):?\s*</b></td>\s*<td class="tablevalue"[^>]*>(.*?)</td>`)
	linkTextRe    = lazyre.New(`>\s*([^<]+?)\s*</a>`)
	runtimeRe     = lazyre.New(`(\d+)\s*min`)
	idolLinkRe    = lazyre.New(`href="/idols/[^"]+/?"[^>]*>\s*([^<]+?)\s*</a>`)
	tagRe         = lazyre.New(`<[^>]+>`)
)

// fetchDetail returns the listing-only scene with the error when the detail
// page cannot be fetched, and a complete scene beside a NonFatal error when a
// date does not parse. A card with no title is not worth keeping without its
// detail page.
func (s *Scraper) fetchDetail(ctx context.Context, item listingItem, studioURL string) (models.Scene, error) {
	scene := models.Scene{
		ID:        item.id,
		SiteID:    siteID,
		StudioURL: studioURL,
		URL:       item.url,
		Thumbnail: item.thumb,
		Title:     item.title,
		Studio:    item.studio,
		ScrapedAt: time.Now().UTC(),
	}
	scene.AddPrice(models.PriceSnapshot{Date: scene.ScrapedAt, IsFree: true})
	dateErr := setDate(&scene, item.date)

	body, err := s.fetchPage(ctx, item.url)
	if err != nil {
		err = fmt.Errorf("detail %s: %w", item.id, err)
		if scene.Title == "" {
			return models.Scene{}, err
		}
		return scene, err
	}

	var info detailInfo
	if item.uncensored {
		info = parseUncensoredDetail(body)
	} else {
		info = parseCensoredDetail(body)
	}

	scene.Performers = info.performers
	scene.Tags = info.tags
	scene.Duration = info.duration
	scene.Director = info.director
	scene.Series = info.series
	if info.title != "" {
		scene.Title = info.title
	}
	if info.studio != "" {
		scene.Studio = info.studio
	}
	if hasDigit(info.date) {
		if err := setDate(&scene, info.date); err != nil {
			dateErr = err
		} else {
			dateErr = nil
		}
	}
	if scene.Title == "" {
		scene.Title = item.id
	}
	return scene, scraper.NonFatal(dateErr)
}

func hasDigit(s string) bool { return strings.ContainsAny(s, "0123456789") }

// setDate leaves scene.Date alone and returns the error for a date that does
// not parse.
func setDate(scene *models.Scene, dateStr string) error {
	if dateStr == "" {
		return nil
	}
	t, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		return scraper.NonFatal(scraper.ParseError(scene.URL, fmt.Errorf("date %q: %w", dateStr, err)))
	}
	scene.Date = t.UTC()
	return nil
}

func parseCensoredDetail(body []byte) detailInfo {
	var info detailInfo

	for _, field := range detailFieldRe.FindAllSubmatch(body, -1) {
		label := strings.TrimSpace(string(field[1]))
		value := string(field[2])

		switch {
		case label == "Title":
			info.title = normalizeSpace(html.UnescapeString(stripTags(value)))
		case label == "Release Date":
			info.date = strings.TrimSpace(stripTags(value))
		case label == "Runtime":
			if m := runtimeRe.FindStringSubmatch(value); m != nil {
				mins, _ := strconv.Atoi(m[1])
				info.duration = mins * 60
			}
		case label == "Studio":
			if texts := extractLinkTexts(value); len(texts) > 0 {
				info.studio = texts[0]
			}
		case label == "Director":
			d := normalizeSpace(html.UnescapeString(stripTags(value)))
			if d != "" {
				info.director = d
			}
		case strings.HasPrefix(label, "Genre"):
			info.tags = extractLinkTexts(value)
		case strings.Contains(label, "Idol") || strings.Contains(label, "Actress"):
			info.performers = extractLinkTexts(value)
		case strings.Contains(label, "Series"):
			if texts := extractLinkTexts(value); len(texts) > 0 {
				info.series = texts[0]
			}
		}
	}

	return info
}

func parseUncensoredDetail(body []byte) detailInfo {
	var info detailInfo

	for _, row := range tableRowRe.FindAllSubmatch(body, -1) {
		label := strings.TrimSpace(string(row[1]))
		value := string(row[2])

		switch {
		case label == "Title":
			info.title = normalizeSpace(html.UnescapeString(stripTags(value)))
		case label == "Release Date":
			info.date = strings.TrimSpace(stripTags(value))
		case label == "Runtime":
			if m := runtimeRe.FindStringSubmatch(value); m != nil {
				mins, _ := strconv.Atoi(m[1])
				info.duration = mins * 60
			}
		case label == "Studio":
			if texts := extractLinkTexts(value); len(texts) > 0 {
				info.studio = texts[0]
			}
		case strings.HasPrefix(label, "Genre"):
			info.tags = extractLinkTexts(value)
		case label == "Series":
			if texts := extractLinkTexts(value); len(texts) > 0 {
				info.series = texts[0]
			}
		}
	}

	seen := map[string]bool{}
	for _, m := range idolLinkRe.FindAllSubmatch(body, -1) {
		name := normalizeSpace(html.UnescapeString(string(m[1])))
		if name != "" && !seen[name] {
			seen[name] = true
			info.performers = append(info.performers, name)
		}
	}

	return info
}

// ---- utilities ----

func extractLinkTexts(s string) []string {
	matches := linkTextRe.FindAllStringSubmatch(s, -1)
	var result []string
	seen := map[string]bool{}
	for _, m := range matches {
		text := normalizeSpace(html.UnescapeString(m[1]))
		if text != "" && !seen[text] {
			seen[text] = true
			result = append(result, text)
		}
	}
	return result
}

func stripTags(s string) string {
	return tagRe.ReplaceAllString(s, "")
}

func normalizeSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
