// Package cumperfection scrapes Cum Perfection (cumperfection.com), an ElevatedX
// "Classic" template site. Every scene's metadata (title, performers, duration,
// date, thumbnail) is published on the listing cards, but the cards themselves
// link to /join/ — there is no public per-scene detail page. The scene's URL is
// therefore synthesised from the featured performer's model page (the only real,
// reachable per-scene-ish URL the public tour exposes); scenes with no performer
// fall back to the studio root.
package cumperfection

import (
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"net/http"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	siteID     = "cumperfection"
	studioName = "Cum Perfection"
	siteBase   = "https://www.cumperfection.com"
	perPage    = 28
)

var matchRe = lazyre.New(`^https?://(?:www\.)?cumperfection\.com(?:/|$)`)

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
		"cumperfection.com",
		"cumperfection.com/categories/movies.html",
		"cumperfection.com/models/{slug}.html",
	}
}

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	// Model page: a single page of the same card format, no pagination.
	if strings.Contains(studioURL, "/models/") {
		scraper.Debugf(1, "cumperfection: scraping model page %s", studioURL)
		body, err := s.fetchPage(ctx, studioURL)
		if err != nil {
			select {
			case out <- scraper.Error(err):
			case <-ctx.Done():
			}
			return
		}
		scenes, badDates := parseCards(body, studioURL)
		select {
		case out <- scraper.Progress(len(scenes)):
		case <-ctx.Done():
			return
		}
		skipped := false
		for _, sc := range scenes {
			if opts.Known(sc.SiteID, sc.ID) {
				skipped = true
				continue
			}
			select {
			case out <- scraper.Scene(sc):
			case <-ctx.Done():
				return
			}
			if raw, ok := badDates[sc.ID]; ok {
				select {
				case out <- scraper.Error(scraper.NonFatal(scraper.ParseError(sc.URL, fmt.Errorf("unreadable date %q", raw)))):
				case <-ctx.Done():
					return
				}
			}
		}
		if skipped {
			select {
			case out <- scraper.StoppedEarly():
			case <-ctx.Done():
			}
		}
		return
	}

	scraper.Paginate(ctx, opts, siteID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		pageURL := fmt.Sprintf("%s/categories/movies_%d_d.html", siteBase, page)
		body, err := s.fetchPage(ctx, pageURL)
		if err != nil {
			return scraper.PageResult{}, err
		}
		scenes, badDates := parseCards(body, studioURL)
		var dateErrs map[string]error
		for _, sc := range scenes {
			if raw, ok := badDates[sc.ID]; ok {
				if dateErrs == nil {
					dateErrs = map[string]error{}
				}
				dateErrs[sc.ID] = scraper.NonFatal(scraper.ParseError(sc.URL, fmt.Errorf("unreadable date %q", raw)))
			}
		}
		// Count raw blocks: a card without a title is dropped from scenes, and
		// that must not read as a short last page.
		raw := len(blockRe.FindAllIndex(body, -1))
		var total int
		if page == 1 {
			total = estimateTotal(body)
		}
		return scraper.PageResult{
			Scenes:       scenes,
			DetailErrors: dateErrs,
			Total:        total,
			Done:         raw < perPage,
			// Every card of a full page can be untitled; the walk still goes on.
			Continue: len(scenes) == 0 && raw >= perPage,
		}, nil
	})
}

var (
	blockRe       = lazyre.New(`class="update_details" data-setid="(\d+)"`)
	titleRe       = lazyre.New(`(?s)<!-- Title -->\s*<a[^>]*>\s*(.*?)\s*</a>`)
	modelRe       = lazyre.New(`href="([^"]*/models/[^"]+\.html)"[^>]*>([^<]+)</a>`)
	durationRe    = lazyre.New(`(\d+)\s*(?:&nbsp;)*\s*minute`)
	dateBlockRe   = lazyre.New(`(?s)class="[^"]*update_date[^"]*">(.*?)</div>`)
	dateValRe     = lazyre.New(`[A-Z][a-z]+ \d{1,2}, \d{4}`)
	htmlCommentRe = lazyre.New(`(?s)<!--.*?-->`)
	thumbRe       = lazyre.New(`data-src0_1x="([^"]+)"`)
	pageOfRe      = lazyre.New(`Page \d+ of (\d+)`)
)

// parseListing extracts every scene card from a listing/model page.
func parseListing(body []byte, studioURL string) []models.Scene {
	scenes, _ := parseCards(body, studioURL)
	return scenes
}

// parseCards also returns, by scene ID, the date text of a card whose date
// is printed but not readable.
func parseCards(body []byte, studioURL string) ([]models.Scene, map[string]string) {
	badDates := map[string]string{}
	page := string(body)
	locs := blockRe.FindAllStringSubmatchIndex(page, -1)
	scenes := make([]models.Scene, 0, len(locs))
	now := time.Now().UTC()

	for i, loc := range locs {
		id := page[loc[2]:loc[3]]
		start := loc[0]
		end := len(page)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		block := page[start:end]

		scene := models.Scene{
			ID:        id,
			SiteID:    siteID,
			StudioURL: studioURL,
			Studio:    studioName,
			ScrapedAt: now,
		}

		if m := titleRe.FindStringSubmatch(block); m != nil {
			scene.Title = strings.TrimSpace(html.UnescapeString(m[1]))
		}

		var firstModelURL string
		for _, m := range modelRe.FindAllStringSubmatch(block, -1) {
			modelURL, name := m[1], strings.TrimSpace(html.UnescapeString(m[2]))
			if name == "" {
				continue
			}
			scene.Performers = append(scene.Performers, name)
			if firstModelURL == "" {
				firstModelURL = absURL(modelURL)
			}
		}

		// No public per-scene page — point URL at the featured model page,
		// else the studio root.
		if firstModelURL != "" {
			scene.URL = firstModelURL
		} else {
			scene.URL = siteBase + "/"
		}

		if m := durationRe.FindStringSubmatch(block); m != nil {
			mins, _ := strconv.Atoi(m[1])
			scene.Duration = mins * 60
		}

		if m := dateBlockRe.FindStringSubmatch(block); m != nil {
			dm := dateValRe.FindString(m[1])
			if dm == "" {
				dm = strings.TrimSpace(htmlCommentRe.ReplaceAllString(m[1], ""))
			}
			if t, err := time.Parse("January 2, 2006", dm); err == nil {
				scene.Date = t.UTC()
			} else if strings.ContainsAny(dm, "0123456789") {
				badDates[id] = dm
			}
		}

		if m := thumbRe.FindStringSubmatch(block); m != nil {
			scene.Thumbnail = absURL(m[1])
		}

		if scene.Title == "" {
			continue
		}
		scenes = append(scenes, scene)
	}
	return scenes, badDates
}

func estimateTotal(body []byte) int {
	if m := pageOfRe.FindSubmatch(body); m != nil {
		if n, _ := strconv.Atoi(string(m[1])); n > 0 {
			return n * perPage
		}
	}
	return 0
}

func absURL(u string) string {
	if strings.HasPrefix(u, "/") {
		return siteBase + u
	}
	return u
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
