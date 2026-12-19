package maturefetish

import (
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
	"github.com/Anastylosis/FSS/parseutil"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	siteBase = "https://maturefetish.com"
	siteID   = "maturefetish"
)

type Scraper struct {
	client *http.Client
	// base is the site root. Overridable so offline tests can point every
	// fetch — listing *and* detail — at an httptest server. Without it the
	// detail fetches keep using the siteBase const and walk out of the test
	// onto the live site.
	base string
}

func New() *Scraper {
	return &Scraper{client: httpx.NewClient(30 * time.Second), base: siteBase}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() {
	scraper.Register(New())
}

func (s *Scraper) ID() string { return "maturefetish" }

func (s *Scraper) Patterns() []string {
	return []string{
		"maturefetish.com/en/updates",
		"maturefetish.com/en/model/{id}/{page}/{slug}",
		"maturefetish.com/en/niche/{id}/{page}/{slug}",
	}
}

var matchRe = lazyre.New(`^https?://(?:www\.)?maturefetish\.com/en/(updates|model/\d+|niche/\d+)`)

func (s *Scraper) MatchesURL(u string) bool {
	return matchRe.MatchString(u)
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

type urlKind int

const (
	kindUpdates urlKind = iota
	kindModel
	kindNiche
)

var (
	modelURLRe = lazyre.New(`/en/model/(\d+)`)
	nicheURLRe = lazyre.New(`/en/niche/(\d+)`)
	// updatesURLRe is the whole-catalogue listing.
	updatesURLRe = lazyre.New(`^https?://[^/]+/en/updates(?:/|$|\?)`)
)

func classifyURL(u string) (urlKind, string) {
	if m := modelURLRe.FindStringSubmatch(u); m != nil {
		return kindModel, m[1]
	}
	if m := nicheURLRe.FindStringSubmatch(u); m != nil {
		return kindNiche, m[1]
	}
	return kindUpdates, ""
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	kind, id := classifyURL(studioURL)

	switch kind {
	case kindModel:
		s.runIDList(ctx, studioURL, studioURL, opts, out)
	case kindNiche:
		s.runPaginated(ctx, studioURL, opts, out, func(page int) string {
			return fmt.Sprintf("%s/en/niche/%s/%d", s.base, id, page)
		})
	default:
		// Only the real whole-catalogue URL can never be empty.
		s.runPaginated(ctx, studioURL, opts, out, func(page int) string {
			return fmt.Sprintf("%s/en/updates/%d", s.base, page)
		})
	}
}

// runPaginated walks paginated listing pages and fetches each unknown
// update's detail page through scraper.Crawl.
func (s *Scraper) runPaginated(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult, pageURL func(int) string) {
	expect := updatesURLRe.MatchString(studioURL)
	s.crawl(ctx, studioURL, opts, out, func(ctx context.Context, page int) (scraper.CrawlPage[string], error) {
		body, err := s.fetch(ctx, pageURL(page))
		if err != nil {
			return scraper.CrawlPage[string]{}, err
		}
		ids := parseListingIDs(body)
		lastPage := parseLastPage(body)
		return scraper.CrawlPage[string]{
			Cards: ids,
			Total: estimateTotal(body, len(ids)),
			Done:  lastPage > 0 && page >= lastPage,

			ExpectScenes: expect,
		}, nil
	})
}

func (s *Scraper) crawl(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult, list func(context.Context, int) (scraper.CrawlPage[string], error)) {
	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[string]{
		SiteID:   siteID,
		Workers:  3,
		MaxPages: maxModelPages,
		ListPage: list,
		CardID:   func(id string) string { return id },
		Detail: func(ctx context.Context, id string) (models.Scene, error) {
			return s.fetchDetailScene(ctx, studioURL, id)
		},
		// The listing carries only the ID, so a failed detail has no title.
		DropOnDetailError: true,
	})
}

// modelPagePathRe splits a model URL into its id and slug. The canonical form
// carries the page number *between* them — `/en/model/{id}/{page}/{slug}` — so
// an operator's URL names page 1 and later pages have to be built, not
// followed: the page the site renders links only to itself.
var modelPagePathRe = lazyre.New(`/en/model/(\d+)(?:/(\d+))?(?:/([^/?#]+))?`)

// modelPageURL rebuilds a model URL for a given page, or returns "" when the
// URL is not a model page.
func (s *Scraper) modelPageURL(studioURL string, page int) string {
	m := modelPagePathRe.FindStringSubmatch(studioURL)
	if m == nil {
		return ""
	}
	if m[3] == "" {
		return fmt.Sprintf("%s/en/model/%s/%d", s.base, m[1], page)
	}
	return fmt.Sprintf("%s/en/model/%s/%d/%s", s.base, m[1], page, m[3])
}

// maxModelPages bounds every walk. No performer on the site is near this.
const maxModelPages = 100

// runIDList walks a model's listing pages and fetches each unknown update's
// detail page.
func (s *Scraper) runIDList(ctx context.Context, studioURL string, pageURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	s.crawl(ctx, studioURL, opts, out, func(ctx context.Context, page int) (scraper.CrawlPage[string], error) {
		u := pageURL
		if page > 1 {
			if u = s.modelPageURL(studioURL, page); u == "" {
				return scraper.CrawlPage[string]{}, nil
			}
		}
		scraper.Debugf(1, "maturefetish: fetching model page %d (%s)", page, u)
		body, err := s.fetch(ctx, u)
		if err != nil {
			// Past the last page the site answers 404 with its "Resource not
			// found" shell, which ends the listing rather than failing it.
			var se *httpx.StatusError
			if page > 1 && errors.As(err, &se) && se.StatusCode == http.StatusNotFound {
				return scraper.CrawlPage[string]{}, nil
			}
			return scraper.CrawlPage[string]{}, err
		}
		return scraper.CrawlPage[string]{Cards: parseListingIDs(body)}, nil
	})
}

func (s *Scraper) fetch(ctx context.Context, url string) ([]byte, error) {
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

func (s *Scraper) fetchDetailScene(ctx context.Context, studioURL string, updateID string) (models.Scene, error) {
	now := time.Now().UTC()
	url := fmt.Sprintf("%s/en/update/%s", s.base, updateID)

	body, err := s.fetch(ctx, url)
	if err != nil {
		return models.Scene{}, fmt.Errorf("update %s: %w", updateID, err)
	}

	d := parseDetailPage(body)

	scene := models.Scene{
		ID:          updateID,
		SiteID:      siteID,
		StudioURL:   studioURL,
		Title:       d.title,
		URL:         url,
		Thumbnail:   d.thumbnail,
		Preview:     d.preview,
		Description: d.description,
		Performers:  d.performers,
		Tags:        d.tags,
		Duration:    d.duration,
		Date:        d.date,
		ScrapedAt:   now,
	}
	return scene, nil
}

// --- Listing page parsing ---

var updateIDRe = lazyre.New(`/en/update/(\d+)`)

func parseListingIDs(body []byte) []string {
	matches := updateIDRe.FindAllSubmatch(body, -1)
	seen := make(map[string]bool, len(matches))
	ids := make([]string, 0, len(matches))
	for _, m := range matches {
		id := string(m[1])
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

var (
	updatesPageRe = regexp.MustCompile(`href="/en/updates/(\d+)"`)
	nichePageRe   = regexp.MustCompile(`href="/en/niche/\d+/(\d+)/`)
)

func parseLastPage(body []byte) int {
	maxPage := 0
	for _, re := range []*regexp.Regexp{updatesPageRe, nichePageRe} {
		for _, m := range re.FindAllSubmatch(body, -1) {
			n, _ := strconv.Atoi(string(m[1]))
			if n > maxPage {
				maxPage = n
			}
		}
	}
	return maxPage
}

func estimateTotal(body []byte, firstPageCount int) int {
	lastPage := parseLastPage(body)
	if lastPage > 0 {
		return lastPage * firstPageCount
	}
	return firstPageCount
}

// --- Detail page parsing ---

type detailPage struct {
	title       string
	thumbnail   string
	preview     string
	description string
	performers  []string
	tags        []string
	date        time.Time
	duration    int
}

var (
	titleRe   = lazyre.New(`<h1[^>]*>([^<]+)</h1>`)
	posterRe  = lazyre.New(`poster="(https?://[^"]*)"`)
	trailerRe = lazyre.New(`(https?://l\.cdn\.mature\.nl/[^"]*?trailer[^"]*\.mp4[^"]*)`)
	// The date, runtime and photo count share one info line under the title.
	// Both values are read out of that block rather than the whole page: a
	// bare d-m-Y or m:ss pattern also matches sidebar promos and the player's
	// own markup, and whichever came first would win.
	infoLineRe  = lazyre.New(`(?s)<div class="text-page-text-alt[^"]*">(.*?)</div>`)
	dateRe      = lazyre.New(`(\d{1,2}-\d{1,2}-\d{4})`)
	durationRe  = lazyre.New(`(\d{1,2}:\d{2}(?::\d{2})?)`)
	modelLinkRe = lazyre.New(`href="/en/model/\d+[^"]*">([^<]+)</a>`)
	nicheTagRe  = lazyre.New(`href="/en/niche/[^"]*"[^>]*>([^<]+)</a>`)
	metaDescRe  = lazyre.New(`<meta\s+name="description"\s+content="([^"]*)"`)
)

func parseDetailPage(body []byte) detailPage {
	d := detailPage{}

	if m := titleRe.FindSubmatch(body); m != nil {
		d.title = strings.TrimSpace(html.UnescapeString(string(m[1])))
	}
	if m := posterRe.FindSubmatch(body); m != nil {
		d.thumbnail = html.UnescapeString(string(m[1]))
	}
	if m := trailerRe.FindSubmatch(body); m != nil {
		d.preview = html.UnescapeString(string(m[1]))
	}
	if info := infoLineRe.FindSubmatch(body); info != nil {
		if m := dateRe.FindSubmatch(info[1]); m != nil {
			d.date = parseDate(string(m[1]))
		}
		if m := durationRe.FindSubmatch(info[1]); m != nil {
			d.duration = parseutil.ParseDurationColon(string(m[1]))
		}
	}

	for _, m := range modelLinkRe.FindAllSubmatch(body, -1) {
		name := strings.TrimSpace(html.UnescapeString(string(m[1])))
		if name != "" {
			d.performers = appendUnique(d.performers, name)
		}
	}

	for _, m := range nicheTagRe.FindAllSubmatch(body, -1) {
		tag := strings.TrimSpace(html.UnescapeString(string(m[1])))
		if tag != "" {
			d.tags = appendUnique(d.tags, tag)
		}
	}

	if m := metaDescRe.FindSubmatch(body); m != nil {
		d.description = strings.TrimSpace(html.UnescapeString(string(m[1])))
	}

	return d
}

// --- Helpers ---

func parseDate(s string) time.Time {
	t, err := time.Parse("2-1-2006", strings.TrimSpace(s))
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func appendUnique(slice []string, val string) []string {
	for _, s := range slice {
		if s == val {
			return slice
		}
	}
	return append(slice, val)
}
