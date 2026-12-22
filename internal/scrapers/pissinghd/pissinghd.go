package pissinghd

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

type Scraper struct {
	client *http.Client
}

func New() *Scraper {
	return &Scraper{client: httpx.NewClient(30 * time.Second)}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return "pissinghd" }

func (s *Scraper) Patterns() []string {
	return []string{"pissinghd.com", "pissinghd.com/videos"}
}

var matchRe = lazyre.New(`^https?://(?:(?:www|tour)\.)?pissinghd\.com(?:/|$)`)

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

const tourBase = "https://tour.pissinghd.com"

var (
	cardRe     = lazyre.New(`(?s)<a class="card" href="([^"]*/view/(\d+)/[^"]*)">(.*?)</a>`)
	thumbRe    = lazyre.New(`<img src="(https?://[^"]+)"`)
	titleRe    = lazyre.New(`<h3>([^<]*)</h3>`)
	durationRe = lazyre.New(`<span class="badge">\s*(\d+:\d{2}(?::\d{2})?)\s*</span>`)
	descRe     = lazyre.New(`(?s)<div class="desc"><p>(.*?)</p></div>`)
	pagesRe    = lazyre.New(`page \d+ of (\d+)`)
	brRe       = lazyre.New(`(?i)<br\s*/?>`)
	tagClean   = lazyre.New(`<[^>]+>`)
)

type sceneItem struct {
	id          string
	url         string
	title       string
	thumbnail   string
	duration    int
	description string
}

func parseListingPage(body []byte) []sceneItem {
	cards := cardRe.FindAllSubmatch(body, -1)
	items := make([]sceneItem, 0, len(cards))
	for _, m := range cards {
		item := sceneItem{id: string(m[2]), url: string(m[1])}
		block := string(m[3])
		if t := titleRe.FindStringSubmatch(block); t != nil {
			item.title = strings.TrimSpace(html.UnescapeString(t[1]))
		}
		if t := thumbRe.FindStringSubmatch(block); t != nil {
			item.thumbnail = t[1]
		}
		if t := durationRe.FindStringSubmatch(block); t != nil {
			item.duration = parseutil.ParseDurationColon(t[1])
		}
		items = append(items, item)
	}
	return items
}

func parseDescription(body []byte) string {
	m := descRe.FindSubmatch(body)
	if m == nil {
		return ""
	}
	text := tagClean.ReplaceAllString(brRe.ReplaceAllString(string(m[1]), " "), "")
	return strings.Join(strings.Fields(html.UnescapeString(text)), " ")
}

func parsePageCount(body []byte) int {
	if m := pagesRe.FindSubmatch(body); m != nil {
		n, _ := strconv.Atoi(string(m[1]))
		return n
	}
	return 0
}

var baseURLRe = lazyre.New(`^(https?://[^/]+)`)

func resolveBase(studioURL string) string {
	if m := baseURLRe.FindString(studioURL); m != "" && !strings.Contains(m, "pissinghd.com") {
		return m
	}
	return tourBase
}

// The catalogue is a few dozen scenes in no reliable newest-first order (the
// newest ids sit on the last page), so the walk covers every page instead of
// stopping at the first known scene; known scenes only skip their detail
// fetch.
func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	base := resolveBase(studioURL)
	now := time.Now().UTC()
	seen := make(map[string]bool)

	send := func(r scraper.SceneResult) bool {
		select {
		case out <- r:
			return true
		case <-ctx.Done():
			return false
		}
	}

	skipped := false
	pages := 1
	for page := 1; page <= pages; page++ {
		if page > 1 && !scraper.Pace(ctx, opts.Delay) {
			return
		}
		pageURL := fmt.Sprintf("%s/videos?page=%d", base, page)
		body, err := s.fetchPage(ctx, pageURL)
		if err != nil {
			send(scraper.Error(fmt.Errorf("page %d: %w", page, err)))
			return
		}
		items := parseListingPage(body)
		if page == 1 {
			pages = parsePageCount(body)
			if len(items) == 0 {
				send(scraper.Error(scraper.ParseError(pageURL, fmt.Errorf("no video cards found"))))
				return
			}
		}
		for _, item := range items {
			known := opts.Known("pissinghd", item.id)
			if known {
				skipped = true
			}
			if seen[item.id] || known {
				continue
			}
			seen[item.id] = true
			if !scraper.Pace(ctx, opts.Delay) {
				return
			}
			var detailErr error
			if d, err := s.fetchPage(ctx, item.url); err != nil {
				if ctx.Err() != nil {
					return
				}
				scraper.Debugf(1, "pissinghd: detail %s: %v", item.id, err)
				detailErr = fmt.Errorf("detail %s: %w", item.url, err)
			} else {
				item.description = parseDescription(d)
			}
			sc := models.Scene{
				ID:          item.id,
				SiteID:      "pissinghd",
				StudioURL:   studioURL,
				Title:       item.title,
				Thumbnail:   item.thumbnail,
				Description: item.description,
				Duration:    item.duration,
				URL:         item.url,
				Studio:      "Pissing",
				ScrapedAt:   now,
			}
			res := scraper.Scene(sc)
			switch {
			case detailErr == nil:
			case sc.Title == "":
				res = scraper.Error(detailErr)
			default:
				res = scraper.SceneWithoutDetail(sc, detailErr)
			}
			if !send(res) {
				return
			}
		}
	}
	if skipped {
		send(scraper.StoppedEarly())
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
