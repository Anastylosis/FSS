package kmproduce

import (
	"context"
	"fmt"
	"html"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

type Scraper struct {
	client *http.Client
}

func New() *Scraper {
	return &Scraper{client: httpx.NewClient(30 * time.Second)}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return "kmproduce" }

func (s *Scraper) Patterns() []string {
	return []string{
		"km-produce.com",
		"km-produce.com/works-vr",
		"km-produce.com/works-sell",
		"km-produce.com/works/tag/{slug}",
		"km-produce.com/works/category/{name}",
		"km-produce.com/{actress_slug}",
	}
}

var matchRe = lazyre.New(
	`^https?://(?:www\.)?km-produce\.com` +
		`(?:/?$` +
		`|/works(?:-(?:vr|sell))?(?:/page/\d+)?/?$` +
		`|/works/(?:tag|category)/` +
		`|/label(?:\?|$)` +
		`|/[a-z_][a-z0-9_]*/?$` +
		`)`,
)

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

// ---- runner ----

type listingItem struct {
	code  string
	thumb string
}

// run walks each listing in turn. The lists are separate catalogues, each
// date-descending, so a stored scene ends only its own list, which is why each
// gets its own Crawl. A work already sent from an earlier list stays in the
// later list's cards, so a page of such works still counts as parsed; relay
// drops the scene its Detail stands in for.
func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	listURLs, paginated := resolveListingURLs(studioURL)
	seen := map[string]bool{}
	totalSent := false

	for _, listURL := range listURLs {
		if ctx.Err() != nil {
			return
		}
		inList := map[string]bool{}
		// Only the VR catalogue is never empty; works-sell may have no works, and a tag, label or query may too.
		unfiltered := !strings.Contains(listURL, "?") && strings.Contains(listURL, "/works-vr/")
		crawlOut, relayed := relay(ctx, out, seen)
		scraper.Crawl(ctx, opts, crawlOut, scraper.CrawlConfig[listingItem]{
			SiteID:  "kmproduce",
			Workers: 4,
			CardID:  func(it listingItem) string { return it.code },
			ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[listingItem], error) {
				pageURL := listURL
				if paginated {
					pageURL = buildPageURL(listURL, page)
				}
				body, err := s.fetchPage(ctx, pageURL)
				if err != nil {
					return scraper.CrawlPage[listingItem]{}, err
				}
				cards := parseListingItems(body)
				raw := len(cardImgRe.FindAllIndex(body, -1))
				pg := scraper.CrawlPage[listingItem]{
					Cards: cards,
					Raw:   raw,
					Done:  raw > 0 && (!paginated || !hasNextPage(body)),

					ExpectScenes: unfiltered,
				}
				if !totalSent && page == 1 {
					totalSent = true
					pg.Total = extractTotal(body)
				}
				for _, it := range cards {
					inList[it.code] = true
				}
				return pg, nil
			},
			NoRequest: func(it listingItem) bool { return seen[it.code] },
			Detail: func(ctx context.Context, it listingItem) (models.Scene, error) {
				if seen[it.code] {
					return models.Scene{ID: it.code}, nil
				}
				return s.fetchDetail(ctx, studioURL, it, buildDetailURL(studioURL, it.code))
			},
		})
		close(crawlOut)
		<-relayed
		maps.Copy(seen, inList)
	}
}

// relay forwards Crawl's results to out, dropping the bare scene Detail
// returns for a work an earlier list already sent. The channel it returns
// closes once the relay has drained.
func relay(ctx context.Context, out chan<- scraper.SceneResult, earlier map[string]bool) (chan<- scraper.SceneResult, <-chan struct{}) {
	in := make(chan scraper.SceneResult)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for r := range in {
			if r.Kind == scraper.KindScene && r.Scene.URL == "" && earlier[r.Scene.ID] {
				continue
			}
			select {
			case out <- r:
			case <-ctx.Done():
			}
		}
	}()
	return in, done
}

// ---- URL helpers ----

var pagePathRe = lazyre.New(`/page/\d+/?$`)

func normalizeListURL(rawURL string) string {
	base, query := splitQuery(rawURL)
	base = pagePathRe.ReplaceAllString(base, "/")
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	return base + query
}

func buildPageURL(baseURL string, page int) string {
	if page == 1 {
		return baseURL
	}
	base, query := splitQuery(baseURL)
	base = strings.TrimRight(base, "/")
	return base + "/page/" + strconv.Itoa(page) + "/" + query
}

func splitQuery(rawURL string) (base, query string) {
	if idx := strings.Index(rawURL, "?"); idx >= 0 {
		return rawURL[:idx], rawURL[idx:]
	}
	return rawURL, ""
}

func buildDetailURL(studioURL, code string) string {
	u, err := url.Parse(studioURL)
	if err != nil {
		return "https://www.km-produce.com/works/" + code
	}
	return u.Scheme + "://" + u.Host + "/works/" + code
}

func resolveListingURLs(studioURL string) (urls []string, paginated bool) {
	u, err := url.Parse(studioURL)
	if err != nil {
		return []string{studioURL}, true
	}
	path := strings.TrimRight(u.Path, "/")
	host := u.Scheme + "://" + u.Host

	switch {
	case path == "" || path == "/works":
		return []string{host + "/works-vr/", host + "/works-sell/"}, true
	case path == "/works-vr" || path == "/works-sell":
		return []string{normalizeListURL(studioURL)}, true
	case strings.HasPrefix(path, "/works/tag/") ||
		strings.HasPrefix(path, "/works/category/"):
		return []string{normalizeListURL(studioURL)}, true
	case path == "/label":
		return []string{normalizeListURL(studioURL)}, true
	default:
		return []string{studioURL}, false
	}
}

// ---- listing page parsing ----

var cardImgRe = lazyre.New(`src="/img/title0/([^"/.]+)\.jpg"`)

func parseListingItems(body []byte) []listingItem {
	matches := cardImgRe.FindAllSubmatchIndex(body, -1)
	seen := map[string]bool{}
	var items []listingItem
	for _, loc := range matches {
		code := string(body[loc[2]:loc[3]])
		if seen[code] {
			continue
		}
		seen[code] = true
		items = append(items, listingItem{
			code:  code,
			thumb: "/img/title0/" + code + ".jpg",
		})
	}
	return items
}

var totalRe = lazyre.New(`全\s+(\d+)\s+タイトル`)

func extractTotal(body []byte) int {
	m := totalRe.FindSubmatch(body)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(string(m[1]))
	return n
}

var nextPageRe = lazyre.New(`class="next"`)

func hasNextPage(body []byte) bool {
	return nextPageRe.Match(body)
}

// ---- detail page parsing ----

var (
	titleH1Re    = lazyre.New(`<h1>([^<]+)</h1>`)
	coverRe      = lazyre.New(`id="fulljk"[^>]*>\s*<a[^>]*href="([^"]+)"`)
	descRe       = lazyre.New(`(?s)class="intro">(.*?)</p>`)
	dateRe       = lazyre.New(`発売日</dt>\s*<dd>\s*(\d{4})/(\d{1,2})/(\d{1,2})`)
	durationRe   = lazyre.New(`収録時間</dt>\s*<dd>\s*(\d+)分`)
	priceRe      = lazyre.New(`定価</dt>\s*<dd>\s*(\d+)円`)
	actressDDRe  = regexp.MustCompile(`(?s)出演女優</dt>\s*<dd[^>]*>(.*?)</dd>`)
	directorDDRe = regexp.MustCompile(`(?s)監督</dt>\s*<dd[^>]*>(.*?)</dd>`)
	genreDDRe    = regexp.MustCompile(`(?s)ジャンル</dt>\s*<dd[^>]*>(.*?)</dd>`)
	linkTextRe   = lazyre.New(`<a[^>]*>([^<]+)</a>`)
)

func (s *Scraper) fetchDetail(ctx context.Context, studioURL string, item listingItem, detailURL string) (models.Scene, error) {
	body, err := s.fetchPage(ctx, detailURL)
	if err != nil {
		// The listing gives no title, so a stub would be stored blank.
		return models.Scene{}, fmt.Errorf("detail %s: %w", item.code, err)
	}

	scene := parseDetail(body, studioURL, item, detailURL)
	if m := dateRe.FindSubmatch(body); m != nil && scene.Date.IsZero() {
		return scene, scraper.NonFatal(scraper.ParseError(detailURL, fmt.Errorf("unreadable date %q", m[0])))
	}
	return scene, nil
}

func parseDetail(body []byte, studioURL string, item listingItem, detailURL string) models.Scene {
	scene := models.Scene{
		ID:        item.code,
		SiteID:    "kmproduce",
		StudioURL: studioURL,
		URL:       detailURL,
		Studio:    "KM Produce",
		ScrapedAt: time.Now().UTC(),
	}

	if m := titleH1Re.FindSubmatch(body); m != nil {
		scene.Title = html.UnescapeString(strings.TrimSpace(string(m[1])))
	}

	if m := coverRe.FindSubmatch(body); m != nil {
		cover := string(m[1])
		if !strings.HasPrefix(cover, "http") {
			if u, err := url.Parse(detailURL); err == nil {
				cover = u.Scheme + "://" + u.Host + cover
			}
		}
		scene.Thumbnail = cover
	} else if item.thumb != "" {
		if u, err := url.Parse(detailURL); err == nil {
			scene.Thumbnail = u.Scheme + "://" + u.Host + item.thumb
		}
	}

	if m := descRe.FindSubmatch(body); m != nil {
		scene.Description = html.UnescapeString(strings.TrimSpace(string(m[1])))
	}

	if m := dateRe.FindSubmatch(body); m != nil {
		y, _ := strconv.Atoi(string(m[1]))
		mo, _ := strconv.Atoi(string(m[2]))
		d, _ := strconv.Atoi(string(m[3]))
		if t := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC); t.Day() == d && int(t.Month()) == mo {
			scene.Date = t
		}
	}

	if m := durationRe.FindSubmatch(body); m != nil {
		mins, _ := strconv.Atoi(string(m[1]))
		scene.Duration = mins * 60
	}

	scene.Performers = extractLinkTexts(actressDDRe, body)
	if dirs := extractLinkTexts(directorDDRe, body); len(dirs) > 0 {
		scene.Director = dirs[0]
	}
	scene.Tags = extractLinkTexts(genreDDRe, body)

	if m := priceRe.FindSubmatch(body); m != nil {
		price, _ := strconv.Atoi(string(m[1]))
		if price > 0 {
			scene.AddPrice(models.PriceSnapshot{
				Date:    time.Now().UTC(),
				Regular: float64(price),
			})
		}
	}

	return scene
}

func extractLinkTexts(fieldRe *regexp.Regexp, body []byte) []string {
	m := fieldRe.FindSubmatch(body)
	if m == nil {
		return nil
	}
	var names []string
	for _, lm := range linkTextRe.FindAllSubmatch(m[1], -1) {
		name := strings.TrimSpace(html.UnescapeString(string(lm[1])))
		if name != "" {
			names = append(names, name)
		}
	}
	return names
}

// ---- HTTP ----

func (s *Scraper) fetchPage(ctx context.Context, rawURL string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     rawURL,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}
