package faleno

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const siteID = "faleno"

var matchRe = lazyre.New(
	`^https?://(?:www\.)?(falenogroup\.com|dahlia-av\.jp)(?:/|$)`)

type Scraper struct {
	client       *http.Client
	baseOverride string // test server
}

func New() *Scraper {
	return &Scraper{client: httpx.NewClient(30 * time.Second)}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"falenogroup.com/",
		"falenogroup.com/work/",
		"falenogroup.com/makers/{slug}/",
		"dahlia-av.jp/",
		"dahlia-av.jp/work/",
		"dahlia-av.jp/actress/{name}/",
	}
}

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

var (
	makerRe   = lazyre.New(`/(?:makers/([^/]+)|botan|noskn)/?$`)
	actressRe = lazyre.New(`/actress/[^/]+/?$`)
)

func (s *Scraper) siteBase(studioURL string) string {
	if s.baseOverride != "" {
		return s.baseOverride
	}
	return siteBase(studioURL)
}

func siteBase(studioURL string) string {
	if strings.Contains(studioURL, "dahlia-av.jp") {
		return "https://dahlia-av.jp"
	}
	return "https://falenogroup.com"
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	base := s.siteBase(studioURL)

	if makerRe.MatchString(studioURL) || actressRe.MatchString(studioURL) {
		scraper.Debugf(1, "%s: scraping single page %s", siteID, studioURL)
		s.scrapeSinglePage(ctx, studioURL, base, opts, out)
	} else {
		scraper.Debugf(1, "%s: scraping paginated listing at %s", siteID, base)
		s.scrapeListing(ctx, studioURL, base, opts, out)
	}
}

func (s *Scraper) scrapeSinglePage(ctx context.Context, studioURL, base string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	pageURL := studioURL
	if !strings.HasPrefix(pageURL, "http") {
		pageURL = base + pageURL
	}

	if !paceFirst(ctx, opts) {
		return
	}
	body, err := s.fetchPage(ctx, pageURL)
	if err != nil {
		sendResult(ctx, out, scraper.Error(err))
		return
	}

	urls := parseWorkURLs(body, base)
	if len(urls) == 0 {
		return
	}

	scraper.Debugf(1, "%s: found %d works, fetching details", siteID, len(urls))
	sendResult(ctx, out, scraper.Progress(len(urls)))

	s.fetchDetails(ctx, studioURL, opts, out, func(emit func(string) bool) bool {
		for _, u := range urls {
			if !emit(u) {
				break
			}
		}
		return false
	})
}

// paceFirst takes the scrape's first request slot when a shared pacer exists;
// the first request of a library caller is not delayed.
func paceFirst(ctx context.Context, opts scraper.ListOpts) bool {
	if scraper.PacerFrom(ctx) == nil {
		return ctx.Err() == nil
	}
	return scraper.Pace(ctx, opts.Delay)
}

// scrapeListing streams the works of each /work/ page into the detail pool as
// the page arrives, so a listing failure part-way keeps what was fetched.
func (s *Scraper) scrapeListing(ctx context.Context, studioURL, base string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	s.fetchDetails(ctx, studioURL, opts, out, func(emit func(string) bool) bool {
		seen := map[string]bool{}
		totalPages := 0

		// feed emits the page's works not seen on an earlier page and reports
		// how many were new; false ends the scrape.
		feed := func(urls []string) (fresh int, ok bool) {
			for _, u := range urls {
				if seen[u] {
					continue
				}
				seen[u] = true
				fresh++
				if !emit(u) {
					return fresh, false
				}
			}
			return fresh, true
		}

		for page := 1; ; page++ {
			if ctx.Err() != nil {
				return true
			}
			if page == 1 && !paceFirst(ctx, opts) || page > 1 && !scraper.Pace(ctx, opts.Delay) {
				return true
			}

			pageURL := base + "/work/"
			if page > 1 {
				pageURL += fmt.Sprintf("page/%d/", page)
			}
			scraper.Debugf(1, "%s: fetching listing page %d", siteID, page)

			body, err := s.fetchPage(ctx, pageURL)
			if err != nil {
				// A sister site can intermittently return a WordPress 500 on its
				// /work/ listing while the rest of the site is up (observed on
				// dahlia-av.jp). Fall back to the work links on the homepage so
				// the scrape degrades gracefully instead of returning nothing.
				if page == 1 && scraper.Pace(ctx, opts.Delay) {
					if home, herr := s.fetchPage(ctx, base+"/"); herr == nil {
						if urls := parseWorkURLs(home, base); len(urls) > 0 {
							scraper.Debugf(1, "%s: /work/ listing failed (%v); using %d works from homepage", siteID, err, len(urls))
							// The homepage holds only part of the catalogue.
							if !sendResult(ctx, out, scraper.Error(fmt.Errorf("listing page 1 failed, only the homepage's works were scraped: %w", err))) {
								return true
							}
							_, ok := feed(urls)
							return !ok
						}
					}
				}
				sendResult(ctx, out, scraper.Error(fmt.Errorf("listing page %d: %w", page, err)))
				return true
			}

			urls := parseWorkURLs(body, base)
			if len(urls) == 0 {
				if page == 1 {
					sendResult(ctx, out, scraper.Error(scraper.ParseError(pageURL, errors.New("the /work/ listing held no works; the site's markup may have changed"))))
					return true
				}
				return false
			}

			if page == 1 {
				totalPages = parseLastPage(body)
				if totalPages > 0 {
					total := totalPages * len(urls)
					scraper.Debugf(1, "%s: ~%d total works (%d pages)", siteID, total, totalPages)
					sendResult(ctx, out, scraper.Progress(total))
				}
			}

			fresh, ok := feed(urls)
			if !ok {
				return true
			}
			// A page past the end that answers with an earlier page again.
			if fresh == 0 || totalPages > 0 && page >= totalPages {
				return false
			}
		}
	})
}

// fetchDetails runs the detail pool. feed emits each work URL it finds and
// reports whether its walk failed, which withholds StoppedEarly.
func (s *Scraper) fetchDetails(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult, feed func(emit func(string) bool) (walkFailed bool)) {
	workers := scraper.WorkerCount(opts, 4)
	scraper.Debugf(1, "%s: fetching details with %d workers", siteID, workers)

	work := make(chan string)
	var wg sync.WaitGroup
	now := time.Now().UTC()

	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for detailURL := range work {
				if !scraper.Pace(ctx, opts.Delay) {
					return
				}

				res, err := s.fetchAndParseDetail(ctx, opts, detailURL, studioURL, now)
				if ctx.Err() != nil {
					return
				}
				if err != nil {
					// The listing gives a URL and no title, so there is nothing
					// worth storing under it.
					if !sendResult(ctx, out, scraper.Error(err)) {
						return
					}
					continue
				}
				if !sendResult(ctx, out, scraper.Scene(res.scene)) {
					return
				}
				if res.dateErr != nil && !sendResult(ctx, out, scraper.Error(res.dateErr)) {
					return
				}
			}
		}()
	}

	// The /work/ listing is grouped by label, not by release date — live, its
	// first four entries ran 2026/09/04, 2026/08/28, 2026/08/14, 2026/09/11 —
	// so a stop at the first stored code would abort at an arbitrary position
	// and hide the rest permanently. Every page is walked anyway, so skipping
	// known codes costs only their detail fetches.
	skipped := 0
	failed := feed(func(u string) bool {
		if opts.Known(siteID, strings.ToUpper(codeFromURL(u))) {
			skipped++
			return true
		}
		select {
		case work <- u:
			return true
		case <-ctx.Done():
			return false
		}
	})
	close(work)
	wg.Wait()

	if skipped > 0 && !failed && ctx.Err() == nil {
		scraper.Debugf(1, "%s: skipped %d already-stored work(s)", siteID, skipped)
		sendResult(ctx, out, scraper.StoppedEarly())
	}
}

type detailResult struct {
	scene   models.Scene
	dateErr error
}

// fetchAndParseDetail returns the work built from its detail page.
func (s *Scraper) fetchAndParseDetail(ctx context.Context, opts scraper.ListOpts, detailURL, studioURL string, now time.Time) (detailResult, error) {
	sc := models.Scene{
		ID:        strings.ToUpper(codeFromURL(detailURL)),
		SiteID:    siteID,
		StudioURL: studioURL,
		URL:       detailURL,
		ScrapedAt: now,
	}
	listing := detailResult{scene: sc}

	// dahlia-av.jp intermittently emits a WordPress notice that flips the
	// HTTP status to 500 while still rendering the full work page (same
	// pattern as SexMex Pro). Use DoWithStatus so the body is parsed
	// regardless of status; bail only if no title could be extracted.
	body, status, err := s.fetchPageAnyStatus(ctx, detailURL)
	if err != nil {
		return listing, fmt.Errorf("detail %s: %w", detailURL, err)
	}

	d := parseDetailPage(body)
	if d.title == "" && (status == http.StatusTooManyRequests || status >= 500) {
		// DoWithStatus does not retry, so a rate limit or an outage with no
		// page behind it gets the retrying fetch instead.
		if !scraper.Pace(ctx, opts.Delay) {
			return listing, ctx.Err()
		}
		if body, err = s.fetchPage(ctx, detailURL); err != nil {
			return listing, fmt.Errorf("detail %s: %w", detailURL, err)
		}
		d = parseDetailPage(body)
	}
	if d.title == "" {
		return listing, fmt.Errorf("detail %s: HTTP %d with no parseable content", detailURL, status)
	}

	sc.Title = d.title
	sc.Thumbnail = d.cover
	sc.Duration = d.duration
	sc.Date = d.date
	sc.Performers = d.performers
	sc.Director = d.director
	sc.Studio = d.maker
	sc.Description = d.description
	sc.Tags = d.genres

	res := detailResult{scene: sc}
	if d.date.IsZero() && d.dateRaw != "" {
		res.dateErr = scraper.NonFatal(scraper.ParseError(detailURL, fmt.Errorf("date %q is not YYYY/M/D", d.dateRaw)))
	}
	return res, nil
}

// HTML parsing.

var (
	workURLRe  = lazyre.New(`href="(https?://[^"]+/works/[^"]+/)"`)
	lastPageRe = lazyre.New(`class="last"[^>]+href="[^"]*page/(\d+)/"`)
	pagesRe    = lazyre.New(`class='pages'>(\d+)\s*/\s*(\d+)</span>`)
)

func parseWorkURLs(body []byte, _ string) []string {
	seen := map[string]bool{}
	var urls []string
	for _, m := range workURLRe.FindAllSubmatch(body, -1) {
		u := string(m[1])
		if !seen[u] {
			seen[u] = true
			urls = append(urls, u)
		}
	}
	return urls
}

func parseLastPage(body []byte) int {
	if m := lastPageRe.FindSubmatch(body); m != nil {
		n, _ := strconv.Atoi(string(m[1]))
		return n
	}
	if m := pagesRe.FindSubmatch(body); m != nil {
		n, _ := strconv.Atoi(string(m[2]))
		return n
	}
	return 0
}

func codeFromURL(u string) string {
	u = strings.TrimSuffix(u, "/")
	if i := strings.LastIndex(u, "/"); i >= 0 {
		return u[i+1:]
	}
	return u
}

var (
	h1Re    = lazyre.New(`<h1[^>]*>(.*?)</h1>`)
	coverRe = lazyre.New(`(?s)<div class="box_works01_img">.*?<img[^>]+src="([^"]+)"`)
	descRe  = lazyre.New(`(?s)<div class="box_works01_text">\s*<p>(.*?)</p>`)
	metaRe  = lazyre.New(`(?s)<li class="clearfix"><span>([^<]+)</span>\s*<p>(.*?)</p>`)
	genreRe = lazyre.New(`href=['"][^'"]*?/genre/[^'"]+['"][^>]*>([^<]+)<`)
)

type detailData struct {
	title       string
	cover       string
	description string
	performers  []string
	duration    int
	date        time.Time
	dateRaw     string
	director    string
	maker       string
	genres      []string
}

func parseDetailPage(body []byte) detailData {
	var d detailData

	if m := h1Re.FindSubmatch(body); m != nil {
		d.title = strings.TrimSpace(html.UnescapeString(string(m[1])))
	}

	if m := coverRe.FindSubmatch(body); m != nil {
		d.cover = string(m[1])
	}

	if m := descRe.FindSubmatch(body); m != nil {
		d.description = strings.TrimSpace(html.UnescapeString(string(m[1])))
	}

	for _, m := range metaRe.FindAllSubmatch(body, -1) {
		label := string(m[1])
		value := strings.TrimSpace(html.UnescapeString(string(m[2])))
		if value == "" {
			continue
		}
		switch label {
		case "出演女優":
			d.performers = splitPerformers(value)
		case "収録時間":
			d.duration = parseDurationMin(value)
		case "監督":
			d.director = value
		case "メーカー":
			d.maker = value
		case "配信開始日", "発売日":
			if d.dateRaw == "" {
				d.dateRaw = value
			}
			if d.date.IsZero() {
				d.date = parseFalenoDate(value)
			}
		}
	}

	seen := map[string]bool{}
	for _, m := range genreRe.FindAllSubmatch(body, -1) {
		g := strings.TrimSpace(html.UnescapeString(string(m[1])))
		if g == "" || g == "GENRE" || g == "ジャンル" || seen[g] {
			continue
		}
		seen[g] = true
		d.genres = append(d.genres, g)
	}

	return d
}

func splitPerformers(s string) []string {
	var result []string
	for _, p := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '、' || r == '　'
	}) {
		if v := strings.TrimSpace(p); v != "" {
			result = append(result, v)
		}
	}
	return result
}

var durationMinRe = lazyre.New(`(\d+)分`)

func parseDurationMin(s string) int {
	if m := durationMinRe.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n * 60
	}
	return 0
}

var dateLayouts = []string{
	"2006/1/2",
	"2006/01/02",
}

func parseFalenoDate(s string) time.Time {
	s = strings.TrimSpace(s)
	for _, layout := range dateLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func sendResult(ctx context.Context, ch chan<- scraper.SceneResult, r scraper.SceneResult) bool {
	select {
	case ch <- r:
		return true
	case <-ctx.Done():
		return false
	}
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

// fetchPageAnyStatus fetches a page and returns its body and HTTP status
// without classifying non-2xx as an error. Used for dahlia-av.jp work pages,
// which render full content under a WordPress-error HTTP 500.
func (s *Scraper) fetchPageAnyStatus(ctx context.Context, url string) ([]byte, int, error) {
	resp, err := httpx.DoWithStatus(ctx, s.client, httpx.Request{
		URL:     url,
		Headers: httpx.BrowserHeaders(httpx.UserAgentChrome),
	})
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := httpx.ReadBody(resp.Body)
	return body, resp.StatusCode, err
}
