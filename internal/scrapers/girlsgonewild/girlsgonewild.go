// Package girlsgonewild scrapes girlsgonewild.com, today a Vendo-powered
// aggregator tube. See docs/scrapers.md.
package girlsgonewild

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/parseutil"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	siteID         = "girlsgonewild"
	defaultWorkers = 4
)

var siteBase = "https://girlsgonewild.com"

var (
	matchRe   = lazyre.New(`^https?://(?:www\.)?girlsgonewild\.com(/new-videos|/studios/[^/?#]+|/model/\d+/[^/?#]+|/genre/[^/?#]+)?(?:/\d+)?/?(?:[?#].*)?$`)
	cardRe    = lazyre.New(`(?s)<div class="card-scene" data-content="(\d+)">(.*?)<div class="card-scene__text"><a href="([^"]+)"[^>]*>(.*?)</a>`)
	cardTime  = lazyre.New(`label--time">([^<]*)</div><div class="label label--time">(\d{4}-\d{2}-\d{2})<`)
	cardThumb = lazyre.New(`data-src="([^"]+)"`)
	hourMinRe = lazyre.New(`(?:(\d+)\s*h)?\s*(\d+)\s*min`)
	titleRe   = lazyre.New(`(?s)<h1 class="watch__title[^"]*">(.*?)(?:<span|</h1>)`)
	modelsRe  = lazyre.New(`(?s)watch__featuring_models.*?</span>`)
	anchorRe  = lazyre.New(`(?s)<a [^>]*>(.*?)</a>`)
	studioRe  = lazyre.New(`(?s)Studio:&nbsp;</span><a [^>]*>(.*?)</a>`)
	dateRe    = lazyre.New(`bi-calendar3[^>]*>\s*(\d{4}-\d{2}-\d{2})`)
	clockRe   = lazyre.New(`bi-clock[^>]*>\s*([\d:]+)`)
	tagsRe    = lazyre.New(`(?s)Tags:</div><div class="genres-list[^"]*">(.*?)</div>`)
	descRe    = lazyre.New(`(?s)Description:</div><div class="text-mob-more[^"]*">(.*?)</div>`)
	stripRe   = lazyre.New(`<[^>]+>`)
)

type Scraper struct {
	Client *http.Client
}

func New() *Scraper { return &Scraper{Client: httpx.NewClient(45 * time.Second)} }

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"girlsgonewild.com",
		"girlsgonewild.com/new-videos",
		"girlsgonewild.com/studios/{slug}",
		"girlsgonewild.com/model/{id}/{slug}",
		"girlsgonewild.com/genre/{slug}",
	}
}

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

type card struct {
	id, url, title, thumb string
	date                  time.Time
	badDate               string
	duration              int
}

func listPath(studioURL string) string {
	m := matchRe.FindStringSubmatch(studioURL)
	if m == nil || m[1] == "" {
		return "/new-videos"
	}
	return m[1]
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)
	now := time.Now().UTC()
	path := listPath(studioURL)
	workers := scraper.WorkerCount(opts, defaultWorkers)
	scraper.Debugf(1, "%s: listing %s, %d detail workers", siteID, path, workers)

	scraper.Paginate(ctx, opts, siteID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		u := siteBase + path
		if page > 1 {
			u = fmt.Sprintf("%s/%d", u, page)
		}
		body, err := s.get(ctx, u)
		if err != nil {
			return scraper.PageResult{}, err
		}
		cards := parseCards(string(body))
		last := lastPage(string(body), path)
		scenes := make([]models.Scene, len(cards))
		errs := make([]error, len(cards))
		badDates := make([]string, len(cards))

		var wg sync.WaitGroup
		sem := make(chan struct{}, workers)
		for i, c := range cards {
			if opts.Known(siteID, c.id) {
				scenes[i] = models.Scene{ID: c.id, SiteID: siteID}
				continue
			}
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				if !scraper.Pace(ctx, opts.Delay) {
					errs[i] = ctx.Err()
					return
				}
				detail, err := s.get(ctx, c.url)
				if err != nil {
					errs[i] = err
					if ctx.Err() == nil {
						// Only this card's page failed: keep the page, and the card's own data.
						scenes[i], badDates[i] = toSceneRaw(c, "", studioURL, now)
					}
					return
				}
				scenes[i], badDates[i] = toSceneRaw(c, string(detail), studioURL, now)
			}()
		}
		wg.Wait()
		if err := ctx.Err(); err != nil {
			return scraper.PageResult{}, err
		}
		res := scraper.PageResult{Done: page >= last}
		kept := scenes[:0]
		for i, derr := range errs {
			if derr == nil {
				kept = append(kept, scenes[i])
				continue
			}
			derr = fmt.Errorf("detail %s: %w", cards[i].url, derr)
			if cards[i].title == "" {
				select {
				case out <- scraper.Error(derr):
				case <-ctx.Done():
					return scraper.PageResult{}, ctx.Err()
				}
				continue
			}
			if res.DetailErrors == nil {
				res.DetailErrors = map[string]error{}
			}
			res.DetailErrors[cards[i].id] = derr
			badDates[i] = ""
			kept = append(kept, scenes[i])
		}
		res.Scenes = kept
		for i, raw := range badDates {
			if raw != "" && errs[i] == nil {
				if res.DetailErrors == nil {
					res.DetailErrors = map[string]error{}
				}
				res.DetailErrors[scenes[i].ID] = scraper.NonFatal(scraper.ParseError(cards[i].url, fmt.Errorf("unreadable date %q", raw)))
			}
		}
		return res, nil
	})
}

func (s *Scraper) get(ctx context.Context, u string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{URL: u, Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox)})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

// lastPage is the highest page number the pagination links mention; a
// listing with none (a studio or model page) is a single page.
func lastPage(page, path string) int {
	last := 1
	re := regexp.MustCompile(`href="[^"]*` + regexp.QuoteMeta(path) + `/(\d+)"`)
	for _, m := range re.FindAllStringSubmatch(page, -1) {
		if n, _ := strconv.Atoi(m[1]); n > last && n < 100000 {
			last = n
		}
	}
	return last
}

func parseCards(page string) []card {
	var cards []card
	seen := map[string]bool{}
	for _, m := range cardRe.FindAllStringSubmatch(page, -1) {
		if seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		c := card{id: m[1], url: html.UnescapeString(m[3]), title: clean(m[4])}
		if t := cardTime.FindStringSubmatch(m[2]); t != nil {
			c.duration = cardDuration(t[1])
			var err error
			if c.date, err = time.Parse("2006-01-02", t[2]); err != nil {
				c.badDate = t[2]
			}
		}
		if th := cardThumb.FindStringSubmatch(m[2]); th != nil {
			c.thumb = html.UnescapeString(th[1])
		}
		cards = append(cards, c)
	}
	return cards
}

func cardDuration(s string) int {
	m := hourMinRe.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	h, _ := strconv.Atoi(m[1])
	mi, _ := strconv.Atoi(m[2])
	return h*3600 + mi*60
}

func toScene(c card, page, studioURL string, now time.Time) models.Scene {
	sc, _ := toSceneRaw(c, page, studioURL, now)
	return sc
}

// toSceneRaw also returns the raw date text when the scene ended up with no
// date because the text could not be read.
func toSceneRaw(c card, page, studioURL string, now time.Time) (models.Scene, string) {
	badRaw := c.badDate
	sc := models.Scene{
		ID:        c.id,
		SiteID:    siteID,
		StudioURL: studioURL,
		Title:     c.title,
		URL:       c.url,
		Date:      c.date,
		Duration:  c.duration,
		Thumbnail: c.thumb,
		ScrapedAt: now,
	}
	if m := titleRe.FindStringSubmatch(page); m != nil {
		if t := clean(m[1]); t != "" {
			sc.Title = t
		}
	}
	if m := modelsRe.FindString(page); m != "" {
		for _, a := range anchorRe.FindAllStringSubmatch(m, -1) {
			if name := clean(a[1]); name != "" {
				sc.Performers = append(sc.Performers, name)
			}
		}
	}
	if m := studioRe.FindStringSubmatch(page); m != nil {
		sc.Studio = clean(m[1])
	}
	if m := dateRe.FindStringSubmatch(page); m != nil {
		if t, err := time.Parse("2006-01-02", m[1]); err == nil {
			sc.Date = t
		} else {
			badRaw = m[1]
		}
	}
	if m := clockRe.FindStringSubmatch(page); m != nil {
		if d := parseutil.ParseDurationColon(m[1]); d > 0 {
			sc.Duration = d
		}
	}
	if m := tagsRe.FindStringSubmatch(page); m != nil {
		for _, a := range anchorRe.FindAllStringSubmatch(m[1], -1) {
			if tag := clean(a[1]); tag != "" {
				sc.Tags = append(sc.Tags, tag)
			}
		}
	}
	if m := descRe.FindStringSubmatch(page); m != nil {
		sc.Description = clean(m[1])
	}
	if !sc.Date.IsZero() {
		badRaw = ""
	}
	return sc, badRaw
}

func clean(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(html.UnescapeString(stripRe.ReplaceAllString(s, " ")), " ", " ")), " ")
}
