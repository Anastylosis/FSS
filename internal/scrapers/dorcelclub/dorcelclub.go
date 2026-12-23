package dorcelclub

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/cookiejar"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	siteBase   = "https://www.dorcelclub.com"
	siteID     = "dorcelclub"
	studioName = "Dorcel Club"
)

var matchRe = lazyre.New(`^https?://(?:www\.)?dorcelclub\.com(?:/|$)`)

type Scraper struct {
	client *http.Client
	// base is the site root used for *fetches* (session bootstrap and the AJAX
	// listing), a field so offline tests can redirect them. parseSceneCards
	// keeps the siteBase const: it builds Scene.URL, a public address that must
	// not become a 127.0.0.1 URL just because a test fetched it from there.
	base string
}

func New() *Scraper {
	jar, _ := cookiejar.New(nil)
	c := httpx.NewClient(30 * time.Second)
	c.Jar = jar
	return &Scraper{client: c, base: siteBase}
}

var (
	_ scraper.StudioScraper = (*Scraper)(nil)
	_ scraper.MultiLingual  = (*Scraper)(nil)
)

func init() { scraper.Register(New()) }

// supportedLanguages is what the site's own locale switch offers, default
// first; every other value is served as French. See docs/scrapers.md.
var supportedLanguages = []string{"en", "fr", "de"}

// Languages implements scraper.MultiLingual.
func (s *Scraper) Languages() []string { return supportedLanguages }

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"dorcelclub.com",
		"dorcelclub.com/en/pornstar/{slug}",
		"dorcelclub.com/en/collection/{slug}",
		"dorcelclub.com/en/fantasmes/{slug}",
		"dorcelclub.com/en/porn-movie/{slug}",
	}
}

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

type workItem struct {
	url        string
	id         string
	title      string
	performers []string
	thumb      string
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	delay := opts.Delay
	workers := opts.Workers
	if workers <= 0 {
		workers = 4
	}

	if err := s.initSession(ctx, opts.Language); err != nil {
		select {
		case out <- scraper.Error(fmt.Errorf("session init: %w", err)):
		case <-ctx.Done():
		}
		return
	}

	work := make(chan workItem)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range work {
				scene, badDate, err := s.fetchDetail(ctx, item, studioURL, delay, opts.Language)
				if err != nil {
					select {
					case out <- scraper.Error(err):
					case <-ctx.Done():
						return
					}
					continue
				}
				select {
				case out <- scraper.Scene(scene):
				case <-ctx.Done():
					return
				}
				if badDate != "" {
					select {
					case out <- scraper.Error(scraper.NonFatal(scraper.ParseError(item.url, fmt.Errorf("unreadable date %q", badDate)))):
					case <-ctx.Done():
						return
					}
				}
			}
		}()
	}

	s.produceListing(ctx, studioURL, opts, out, work, delay)
	close(work)
	wg.Wait()
}

func (s *Scraper) initSession(ctx context.Context, language string) error {
	scraper.Debugf(1, "dorcelclub: session language %s", langOrDefault(language))
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     s.base + "/" + langOrDefault(language) + "/",
		Headers: pageHeaders(language),
	})
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	return nil
}

func langOrDefault(language string) string {
	if language == "" {
		return supportedLanguages[0]
	}
	return language
}

// pageHeaders states the language on every request, not just the session
// bootstrap: the site redirects a locale path whose language the header
// contradicts, so `/de/` fetched with an English Accept-Language lands on
// `/en/` and the whole run comes back in English. See docs/scrapers.md.
func pageHeaders(language string) map[string]string {
	h := httpx.BrowserHeaders(httpx.UserAgentFirefox)
	if l := langOrDefault(language); l != supportedLanguages[0] {
		h["Accept-Language"] = l + ",en;q=0.5"
	}
	return h
}

func ajaxHeaders(language string) map[string]string {
	h := pageHeaders(language)
	h["X-Requested-With"] = "XMLHttpRequest"
	return h
}

var (
	pornstarRe   = lazyre.New(`/en/pornstar(?:-men)?/([a-zA-Z0-9-]+)`)
	collectionRe = lazyre.New(`/en/collection/([a-zA-Z0-9-]+)`)
	fantasmeRe   = lazyre.New(`/en/fantasmes/([a-zA-Z0-9-]+)`)
	movieRe      = lazyre.New(`/en/porn-movie/([a-zA-Z0-9-]+)`)
)

func (s *Scraper) produceListing(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult, work chan<- workItem, delay time.Duration) {
	if pornstarRe.MatchString(studioURL) || movieRe.MatchString(studioURL) {
		s.scrapeHTMLPage(ctx, studioURL, opts, out, work)
		return
	}
	if m := collectionRe.FindStringSubmatch(studioURL); m != nil {
		s.paginateAJAX(ctx, fmt.Sprintf("/collection/%s/more", m[1]), "new", opts, out, work, delay)
		return
	}
	if m := fantasmeRe.FindStringSubmatch(studioURL); m != nil {
		s.paginateAJAX(ctx, fmt.Sprintf("/fantasmes/%s/more", m[1]), "new", opts, out, work, delay)
		return
	}
	s.paginateAJAX(ctx, "/scene/list/more/", "new", opts, out, work, delay)
}

func (s *Scraper) scrapeHTMLPage(ctx context.Context, pageURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult, work chan<- workItem) {
	body, err := s.fetchPage(ctx, pageURL, opts.Language)
	if err != nil {
		select {
		case out <- scraper.Error(err):
		case <-ctx.Done():
		}
		return
	}

	items := parseSceneCards(body)
	if len(items) > 0 {
		select {
		case out <- scraper.Progress(len(items)):
		case <-ctx.Done():
			return
		}
	}

	s.queuePage(ctx, items, opts, out, work)
}

// queuePage skips stored cards, queues the rest and reports whether the page
// held any stored card; StoppedEarly is sent once after the whole page is queued.
func (s *Scraper) queuePage(ctx context.Context, items []workItem, opts scraper.ListOpts, out chan<- scraper.SceneResult, work chan<- workItem) (known, ok bool) {
	for _, item := range items {
		if opts.Known(siteID, item.id) {
			known = true
			continue
		}
		select {
		case work <- item:
		case <-ctx.Done():
			return known, false
		}
	}
	if known {
		scraper.Debugf(1, "dorcelclub: page held stored scenes, stopping")
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
			return known, false
		}
	}
	return known, true
}

func (s *Scraper) paginateAJAX(ctx context.Context, basePath, sorting string, opts scraper.ListOpts, out chan<- scraper.SceneResult, work chan<- workItem, delay time.Duration) {
	totalSent := false
	for page := 1; ; page++ {
		if ctx.Err() != nil {
			return
		}

		if page > 1 && !scraper.Pace(ctx, delay) {
			return
		}
		scraper.Debugf(1, "dorcelclub: fetching page %d", page)

		ajaxURL := fmt.Sprintf("%s%s?lang=%s&sorting=%s&page=%d", s.base, basePath, langOrDefault(opts.Language), sorting, page)
		body, err := s.fetchAJAX(ctx, ajaxURL, opts.Language)
		if err != nil {
			select {
			case out <- scraper.Error(fmt.Errorf("page %d: %w", page, err)):
			case <-ctx.Done():
			}
			return
		}

		items := parseSceneCards(body)
		if len(items) == 0 {
			return
		}

		hasNext := btnMoreRe.MatchString(body)
		if !totalSent {
			scraper.Debugf(1, "dorcelclub: %d total scenes", 0)
			select {
			case out <- scraper.Progress(0):
			case <-ctx.Done():
				return
			}
			totalSent = true
		}

		if known, ok := s.queuePage(ctx, items, opts, out, work); known || !ok {
			return
		}

		if !hasNext {
			return
		}
	}
}

func (s *Scraper) fetchPage(ctx context.Context, pageURL, language string) (string, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     pageURL,
		Headers: pageHeaders(language),
	})
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := httpx.ReadBody(resp.Body)
	if err != nil {
		return "", err
	}
	return string(body), nil
}

func (s *Scraper) fetchAJAX(ctx context.Context, ajaxURL, language string) (string, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:        ajaxURL,
		Headers:    ajaxHeaders(language),
		Method:     "POST",
		Idempotent: true,
	})
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := httpx.ReadBody(resp.Body)
	if err != nil {
		return "", err
	}
	return string(body), nil
}

var (
	sceneCardRe = lazyre.New(`(?s)<div class="scene thumbnail[^"]*">.*?</div>\s*</div>`)
	// The locale prefix is absent on French pages and present on every other
	// language, and the slug after the id is localised too, so both are taken
	// from the card rather than assumed.
	sceneURLRe = lazyre.New(`<a href="(/(?:[a-z]{2}/)?scene/(\d+)/[^"]+)" class="thumb">`)
	titleRe    = lazyre.New(`(?s)<a href="/(?:[a-z]{2}/)?scene/\d+/[^"]+" class="title">\s*(.*?)\s*</a>`)
	actorsRe   = lazyre.New(`(?s)<div class="actors">(.*?)</div>`)
	actorRe    = lazyre.New(`>([^<]+)</a>`)
	thumbRe    = lazyre.New(`<img[^>]+data-src="([^"]+)"[^>]+alt=`)
	btnMoreRe  = lazyre.New(`class="btn-more"`)
)

func parseSceneCards(page string) []workItem {
	cards := sceneCardRe.FindAllString(page, -1)
	seen := map[string]bool{}
	var items []workItem

	for _, card := range cards {
		m := sceneURLRe.FindStringSubmatch(card)
		if m == nil {
			continue
		}
		id := m[2]
		if seen[id] {
			continue
		}
		seen[id] = true

		item := workItem{
			id:  id,
			url: siteBase + m[1],
		}

		if tm := titleRe.FindStringSubmatch(card); tm != nil {
			item.title = html.UnescapeString(strings.TrimSpace(tm[1]))
		}

		if am := actorsRe.FindStringSubmatch(card); am != nil {
			for _, pm := range actorRe.FindAllStringSubmatch(am[1], -1) {
				item.performers = append(item.performers, strings.TrimSpace(pm[1]))
			}
		}

		if tm := thumbRe.FindStringSubmatch(card); tm != nil {
			item.thumb = tm[1]
		}

		items = append(items, item)
	}
	return items
}

var (
	detailDateRe     = lazyre.New(`class="publish_date">([^<]+)<`)
	detailDurationRe = lazyre.New(`class="duration">(\d+)m(\d+)<`)
	detailDescRe     = lazyre.New(`(?s)<span class="full">(.*?)</span>`)
	detailMovieRe    = lazyre.New(`(?s)<span class="movie">.*?<a href="/en/porn-movie/[^"]*">([^<]+)</a>`)
	detailDirectorRe = lazyre.New(`class="director">[^:]*:\s*([^<]+)<`)
	detailActressRe  = lazyre.New(`(?s)<div class="actress">(.*?)</div>`)
)

// localMonths maps the French and German month names the site prints to
// their number; the English page uses "January 2, 2006".
var localMonths = map[string]time.Month{
	"janvier": 1, "février": 2, "mars": 3, "avril": 4, "mai": 5, "juin": 6,
	"juillet": 7, "août": 8, "septembre": 9, "octobre": 10, "novembre": 11, "décembre": 12,
	"januar": 1, "februar": 2, "märz": 3, "april": 4, "juni": 6,
	"juli": 7, "august": 8, "september": 9, "oktober": 10, "dezember": 12,
}

// parseDate reads "January 2, 2006" (en) and "02 janvier 2006" (fr, de).
func parseDate(raw string) (time.Time, error) {
	if t, err := time.Parse("January 2, 2006", raw); err == nil {
		return t, nil
	}
	f := strings.Fields(strings.ToLower(raw))
	if len(f) == 3 {
		day, derr := strconv.Atoi(f[0])
		year, yerr := strconv.Atoi(f[2])
		if m, ok := localMonths[f[1]]; ok && derr == nil && yerr == nil {
			t := time.Date(year, m, day, 0, 0, 0, 0, time.UTC)
			if t.Day() == day {
				return t, nil
			}
		}
	}
	return time.Time{}, fmt.Errorf("unknown date format %q", raw)
}

func (s *Scraper) fetchDetail(ctx context.Context, item workItem, studioURL string, delay time.Duration, language string) (scene models.Scene, badDate string, err error) {
	if !scraper.Pace(ctx, delay) {
		return models.Scene{}, "", ctx.Err()
	}

	body, err := s.fetchPage(ctx, item.url, language)
	if err != nil {
		return models.Scene{}, "", fmt.Errorf("detail %s: %w", item.url, err)
	}

	var date time.Time
	if m := detailDateRe.FindStringSubmatch(body); m != nil {
		raw := strings.TrimSpace(m[1])
		var perr error
		if date, perr = parseDate(raw); perr != nil && raw != "" {
			badDate = raw
		}
	}

	var duration int
	if m := detailDurationRe.FindStringSubmatch(body); m != nil {
		mins, _ := strconv.Atoi(m[1])
		secs, _ := strconv.Atoi(m[2])
		duration = mins*60 + secs
	}

	var description string
	if m := detailDescRe.FindStringSubmatch(body); m != nil {
		description = stripTags(strings.TrimSpace(m[1]))
	}

	var series string
	if m := detailMovieRe.FindStringSubmatch(body); m != nil {
		series = strings.TrimSpace(m[1])
	}

	var director string
	if m := detailDirectorRe.FindStringSubmatch(body); m != nil {
		director = strings.TrimSpace(m[1])
	}

	if am := detailActressRe.FindStringSubmatch(body); am != nil {
		var performers []string
		for _, pm := range actorRe.FindAllStringSubmatch(am[1], -1) {
			performers = append(performers, strings.TrimSpace(pm[1]))
		}
		if len(performers) > 0 {
			item.performers = performers
		}
	}

	now := time.Now().UTC()
	return models.Scene{
		ID:          item.id,
		SiteID:      siteID,
		StudioURL:   studioURL,
		Title:       item.title,
		URL:         item.url,
		Date:        date.UTC(),
		Description: description,
		Thumbnail:   item.thumb,
		Performers:  item.performers,
		Director:    director,
		Studio:      studioName,
		Series:      series,
		Duration:    duration,
		ScrapedAt:   now,
	}, badDate, nil
}

var tagStripRe = lazyre.New(`<[^>]*>`)

func stripTags(s string) string {
	return strings.TrimSpace(tagStripRe.ReplaceAllString(s, " "))
}
