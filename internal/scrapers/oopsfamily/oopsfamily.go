package oopsfamily

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const siteBase = "https://oopsfamily.com"

// maxListingPages is far above any real catalogue; reaching it means the site
// never ends its listing, which is reported rather than walked forever.
const maxListingPages = 5000

type Scraper struct {
	client *http.Client
	base   string
}

func New() *Scraper {
	return &Scraper{client: httpx.NewClient(30 * time.Second), base: siteBase}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return "oopsfamily" }

func (s *Scraper) Patterns() []string {
	return []string{
		"oopsfamily.com",
		"oopsfamily.com/model/{slug}",
		"oopsfamily.com/tag/{slug}",
	}
}

var matchRe = lazyre.New(`^https?://(?:www\.)?oopsfamily\.com(/|$)`)

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

// ---- URL routing ----

var (
	modelPathRe = lazyre.New(`/model/([\w-]+)`)
	tagPathRe   = lazyre.New(`/tag/([\w-]+)`)
)

func (s *Scraper) resolveListingBase(studioURL string) string {
	if m := modelPathRe.FindStringSubmatch(studioURL); m != nil {
		return s.base + "/model/" + m[1]
	}
	if m := tagPathRe.FindStringSubmatch(studioURL); m != nil {
		return s.base + "/tag/" + m[1]
	}
	return s.base + "/video"
}

// ---- runner ----

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	base := s.resolveListingBase(studioURL)

	var collected []listingCard
	stoppedEarly := false

	prevKey := ""
	for page := 1; ; page++ {
		if ctx.Err() != nil {
			return
		}
		if page > maxListingPages {
			select {
			case out <- scraper.Error(fmt.Errorf("oopsfamily: listing still going after %d pages, stopping", maxListingPages)):
			case <-ctx.Done():
			}
			break
		}
		if page > 1 && !scraper.Pace(ctx, opts.Delay) {
			return
		}
		scraper.Debugf(1, "oopsfamily: fetching page %d", page)

		cards, hasNext, err := s.fetchListingPage(ctx, base, page)
		if err != nil {
			select {
			case out <- scraper.Error(fmt.Errorf("page %d: %w", page, err)):
			case <-ctx.Done():
			}
			return
		}
		if len(cards) == 0 {
			break
		}
		// A site that answers past its end with its last page again.
		ids := make([]string, len(cards))
		for i, c := range cards {
			ids[i] = c.id
		}
		key := strings.Join(ids, ",")
		if key == prevKey {
			break
		}
		prevKey = key

		for _, c := range cards {
			if opts.Known("oopsfamily", c.id) {
				stoppedEarly = true
				continue
			}
			collected = append(collected, c)
		}

		if stoppedEarly || !hasNext {
			break
		}
	}

	if len(collected) == 0 {
		if stoppedEarly {
			scraper.Debugf(1, "oopsfamily: hit known ID, stopping early")
			select {
			case out <- scraper.StoppedEarly():
			case <-ctx.Done():
			}
		}
		return
	}

	workers := opts.Workers
	if workers <= 0 {
		workers = 4
	}
	details := s.fetchDetails(ctx, collected, opts.Delay, workers, out)

	now := time.Now().UTC()
	for _, c := range collected {
		scene := buildScene(studioURL, c, details[c.url], now)
		select {
		case out <- scraper.Scene(scene):
		case <-ctx.Done():
			return
		}
	}

	if stoppedEarly {
		scraper.Debugf(1, "oopsfamily: hit known ID, stopping early")
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
		}
	}
}

// ---- listing parsing ----

type listingCard struct {
	id         string
	url        string
	title      string
	thumbnail  string
	duration   int
	performers []string
}

var (
	cardBlockRe  = lazyre.New(`(?s)<div class="video-card__item"[^>]*>(.*?)<div class="video-card__icons">`)
	cardURLRe    = lazyre.New(`href="([^"]+/video/[^"]+)" class="video-card__title"`)
	cardTitleRe  = lazyre.New(`(?s)class="video-card__title">\s*(.+?)\s*</a>`)
	cardThumbRe  = lazyre.New(`class="image-container"[^>]*>\s*<img src="([^"]+)"`)
	cardDurRe    = lazyre.New(`video-card__quality">\s*(?:<img[^>]*>)?\s*(\d+):(\d+)`)
	cardPerfsRe  = lazyre.New(`(?s)video-card__actors[^>]*>(.*?)</div>`)
	cardPerfRe   = lazyre.New(`(?s)<a[^>]*>\s*(.+?)\s*</a>`)
	nextActiveRe = lazyre.New(`pagination__next icon-right-arr"`)
)

var sceneIDRe = lazyre.New(`/video/[\w-]+-(\w+)$`)

func extractID(rawURL string) string {
	if m := sceneIDRe.FindStringSubmatch(rawURL); m != nil {
		return m[1]
	}
	return ""
}

func parseListingPage(body []byte) ([]listingCard, bool) {
	blocks := cardBlockRe.FindAllSubmatch(body, -1)
	cards := make([]listingCard, 0, len(blocks))

	for _, bm := range blocks {
		block := bm[1]
		c := listingCard{}

		if m := cardURLRe.FindSubmatch(block); m != nil {
			c.url = string(m[1])
			c.id = extractID(c.url)
		}
		if c.id == "" {
			continue
		}

		if m := cardTitleRe.FindSubmatch(block); m != nil {
			c.title = html.UnescapeString(strings.TrimSpace(string(m[1])))
		}
		if m := cardThumbRe.FindSubmatch(block); m != nil {
			c.thumbnail = string(m[1])
		}
		if m := cardDurRe.FindSubmatch(block); m != nil {
			mins := atoi(string(m[1]))
			secs := atoi(string(m[2]))
			c.duration = mins*60 + secs
		}
		if m := cardPerfsRe.FindSubmatch(block); m != nil {
			for _, pm := range cardPerfRe.FindAllSubmatch(m[1], -1) {
				name := strings.TrimSpace(string(pm[1]))
				if name != "" {
					c.performers = append(c.performers, name)
				}
			}
		}

		cards = append(cards, c)
	}

	hasNext := nextActiveRe.Match(body)
	return cards, hasNext
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		if c >= '0' && c <= '9' {
			n = n*10 + int(c-'0')
		}
	}
	return n
}

func (s *Scraper) fetchListingPage(ctx context.Context, base string, page int) ([]listingCard, bool, error) {
	u := fmt.Sprintf("%s?page=%d", base, page)
	body, err := s.fetchHTML(ctx, u)
	if err != nil {
		return nil, false, err
	}
	cards, hasNext := parseListingPage(body)
	return cards, hasNext, nil
}

// ---- detail page parsing ----

type detailData struct {
	date time.Time
	tags []string
}

type jsonLD struct {
	UploadDate string `json:"uploadDate"`
	Genre      any    `json:"genre"`
}

var jsonLDRe = lazyre.New(`(?s)<script type="application/ld\+json">\s*(\{.*?})\s*</script>`)

func parseDetailPage(body []byte) detailData {
	d := detailData{}
	m := jsonLDRe.FindSubmatch(body)
	if m == nil {
		return d
	}

	var ld jsonLD
	if err := json.Unmarshal(m[1], &ld); err != nil {
		return d
	}

	if ld.UploadDate != "" {
		if t, err := time.Parse(time.RFC3339, ld.UploadDate); err == nil {
			d.date = t.UTC()
		}
	}

	switch v := ld.Genre.(type) {
	case []any:
		for _, g := range v {
			if s, ok := g.(string); ok && s != "Pornography" {
				d.tags = append(d.tags, s)
			}
		}
	}

	return d
}

// fetchDetails reads each card's detail page. A failure is reported rather than
// swallowed: the listing card already names the scene, so the scene survives,
// but its date comes only from the detail and a run that lost it must not look
// like a clean one.
func (s *Scraper) fetchDetails(ctx context.Context, cards []listingCard, delay time.Duration, workers int, out chan<- scraper.SceneResult) map[string]detailData {
	results := make(map[string]detailData, len(cards))
	var mu sync.Mutex

	work := make(chan listingCard, len(cards))
	for _, c := range cards {
		work <- c
	}
	close(work)

	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := range work {
				if ctx.Err() != nil {
					return
				}
				if !scraper.Pace(ctx, delay) {
					return
				}
				body, err := s.fetchHTML(ctx, c.url)
				if err != nil {
					select {
					case out <- scraper.Error(fmt.Errorf("detail %s: %w", c.url, err)):
					case <-ctx.Done():
						return
					}
					continue
				}
				d := parseDetailPage(body)
				mu.Lock()
				results[c.url] = d
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	return results
}

// ---- scene builder ----

func buildScene(studioURL string, c listingCard, d detailData, now time.Time) models.Scene {
	// The date comes only from the detail page, and an unreleased scene answers
	// it with a 403. It used to fall back to the scrape time, which stored
	// today as the release date of a scene that has not been released — wrong
	// data that `preserveEnrichment` cannot undo, since the field is not empty.
	// An unknown date is left unknown.
	return models.Scene{
		ID:         c.id,
		SiteID:     "oopsfamily",
		StudioURL:  studioURL,
		Title:      c.title,
		URL:        c.url,
		Thumbnail:  c.thumbnail,
		Duration:   c.duration,
		Performers: c.performers,
		Date:       d.date,
		Tags:       d.tags,
		Studio:     "OopsFamily",
		Width:      3840,
		Height:     2160,
		Resolution: "2160p",
		ScrapedAt:  now,
	}
}

// ---- HTTP ----

func (s *Scraper) fetchHTML(ctx context.Context, rawURL string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL: rawURL,
		Headers: func() map[string]string {
			h := httpx.BrowserHeaders(httpx.UserAgentFirefox)
			h["Accept"] = "text/html"
			h["Cookie"] = "adult=1"
			return h
		}(),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}
