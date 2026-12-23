// Package colbyknox scrapes Colby Knox (colbyknox.com), a Symfony-driven gay
// studio. The /videos listing is paginated via an XHR endpoint: requesting
// ?page=N with the X-Requested-With: XMLHttpRequest header returns a JSON
// envelope {"html": "<escaped cards>"}. Each card carries the scene slug,
// title, duration and thumbnail; the detail page adds the synopsis and
// performers. There is no publish date. Pagination walks until a page yields
// no cards.
package colbyknox

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/cookiejar"
	"net/url"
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
	siteID        = "colbyknox"
	studioName    = "Colby Knox"
	detailWorkers = 4
)

var siteBase = "https://www.colbyknox.com"

type Scraper struct {
	Client *http.Client

	gateMu sync.Mutex
	gateOK bool
}

func New() *Scraper {
	c := httpx.NewClient(30 * time.Second)
	c.Jar, _ = cookiejar.New(nil)
	return &Scraper{Client: c}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"colbyknox.com/videos",
		"colbyknox.com/video/{slug}",
	}
}

var matchRe = lazyre.New(`^https?://(?:www\.)?colbyknox\.com(?:/|$)`)

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

var (
	// Listing card: the anchor carries the slug; the h3 the title; the
	// icon-clock span the duration; the img alt+src the thumbnail.
	cardRe     = lazyre.New(`(?s)<a href="/videos?/([^"]+)" class="card card--video[^"]*">(.*?)</a>`)
	titleRe    = lazyre.New(`<h3 class="h6[^"]*">([^<]+)</h3>`)
	durationRe = lazyre.New(`icon-clock[^>]*></i>\s*<span>([0-9:]+)</span>`)
	thumbRe    = lazyre.New(`(?s)<img[^>]*\bsrc="([^"]+)"`)

	descRe       = lazyre.New(`<meta name="description" content="([^"]*)"`)
	modelBlockRe = lazyre.New(`(?s)class="video-model[^"]*"[^>]*>.*?<img[^>]*\balt="([^"]+)"`)

	tagStripRe = lazyre.New(`<[^>]+>`)
	tokenRe    = lazyre.New(`name="_token" value="([^"]+)"`)
)

// passAgeGate accepts the /adult-entry disclaimer once per run; every page
// redirects there until the session cookie says it was accepted.
func (s *Scraper) passAgeGate(ctx context.Context) error {
	s.gateMu.Lock()
	defer s.gateMu.Unlock()
	if s.gateOK {
		return nil
	}
	if s.Client.Jar == nil {
		s.Client.Jar, _ = cookiejar.New(nil)
	}
	body, err := s.get(ctx, siteBase+"/adult-entry")
	if err != nil {
		return fmt.Errorf("age gate: %w", err)
	}
	m := tokenRe.FindSubmatch(body)
	if m == nil {
		s.gateOK = true
		return nil
	}
	form := url.Values{"_token": {html.UnescapeString(string(m[1]))}, "decision": {"confirmed"}}
	h := httpx.BrowserHeaders(httpx.UserAgentFirefox)
	h["Content-Type"] = "application/x-www-form-urlencoded"
	h["Origin"] = siteBase
	h["Referer"] = siteBase + "/adult-entry"
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{
		Method: http.MethodPost, URL: siteBase + "/adult-entry", Body: []byte(form.Encode()),
		Headers: h, Idempotent: true,
	})
	if err != nil {
		return fmt.Errorf("age gate: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = httpx.ReadBody(resp.Body)
	scraper.Debugf(1, "colbyknox: passed the age gate")
	s.gateOK = true
	return nil
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	if err := s.passAgeGate(ctx); err != nil {
		select {
		case out <- scraper.Error(err):
		case <-ctx.Done():
		}
		return
	}

	now := time.Now().UTC()
	seen := make(map[string]bool)
	scraper.Paginate(ctx, opts, siteID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		items, err := s.fetchListing(ctx, page)
		if err != nil {
			return scraper.PageResult{}, err
		}
		fresh := items[:0]
		for _, it := range items {
			if !seen[it.slug] {
				seen[it.slug] = true
				fresh = append(fresh, it)
			}
		}
		if len(fresh) == 0 {
			return scraper.PageResult{Done: true}, nil
		}
		scenes, detailErrs := s.enrich(ctx, scraper.WorkerCount(opts, detailWorkers), studioURL, fresh, now, opts.Delay)
		return scraper.PageResult{Scenes: scenes, DetailErrors: detailErrs}, nil
	})
}

type listItem struct {
	slug      string
	title     string
	duration  int
	thumbnail string
}

func (s *Scraper) fetchListing(ctx context.Context, page int) ([]listItem, error) {
	pageURL := fmt.Sprintf("%s/videos?page=%d", siteBase, page)
	headers := httpx.BrowserHeaders(httpx.UserAgentFirefox)
	headers["X-Requested-With"] = "XMLHttpRequest"
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{URL: pageURL, Headers: headers})
	if err != nil {
		return nil, err
	}
	var env struct {
		HTML string `json:"html"`
	}
	err = func() error {
		defer func() { _ = resp.Body.Close() }()
		return httpx.DecodeJSON(resp.Body, &env)
	}()
	if err != nil {
		return nil, err
	}
	items := parseCards(env.HTML)
	scraper.Debugf(1, "colbyknox: listing page %d -> %d cards", page, len(items))
	return items, nil
}

func parseCards(htmlBody string) []listItem {
	var items []listItem
	seen := make(map[string]bool)
	for _, m := range cardRe.FindAllStringSubmatch(htmlBody, -1) {
		slug, inner := m[1], m[2]
		if slug == "" || seen[slug] {
			continue
		}
		seen[slug] = true
		it := listItem{slug: slug}
		if t := titleRe.FindStringSubmatch(inner); t != nil {
			it.title = html.UnescapeString(strings.TrimSpace(t[1]))
		}
		if d := durationRe.FindStringSubmatch(inner); d != nil {
			it.duration = parseutil.ParseDurationColon(d[1])
		}
		if th := thumbRe.FindStringSubmatch(inner); th != nil {
			it.thumbnail = html.UnescapeString(strings.TrimSpace(th[1]))
		}
		items = append(items, it)
	}
	return items
}

func (s *Scraper) enrich(ctx context.Context, workers int, studioURL string, items []listItem, now time.Time, delay time.Duration) ([]models.Scene, map[string]error) {
	scenes := make([]models.Scene, len(items))
	errs := make([]error, len(items))
	scraper.Debugf(1, "colbyknox: fetching %d details with %d workers", len(items), workers)
	var wg sync.WaitGroup
	sem := make(chan struct{}, workers)
	for i, it := range items {
		wg.Add(1)
		go func(i int, it listItem) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			if !scraper.Pace(ctx, delay) {
				return
			}
			scenes[i], errs[i] = s.fetchScene(ctx, studioURL, it, now)
		}(i, it)
	}
	wg.Wait()
	out := scenes[:0]
	var detailErrs map[string]error
	for i, sc := range scenes {
		if sc.ID == "" {
			continue
		}
		out = append(out, sc)
		if errs[i] != nil {
			if detailErrs == nil {
				detailErrs = map[string]error{}
			}
			detailErrs[sc.ID] = errs[i]
		}
	}
	return out, detailErrs
}

// toScene is fetchScene without the detail error.
func (s *Scraper) toScene(ctx context.Context, studioURL string, it listItem, now time.Time) models.Scene {
	sc, _ := s.fetchScene(ctx, studioURL, it, now)
	return sc
}

func (s *Scraper) fetchScene(ctx context.Context, studioURL string, it listItem, now time.Time) (models.Scene, error) {
	scene := models.Scene{
		ID:        it.slug,
		SiteID:    siteID,
		StudioURL: studioURL,
		Title:     it.title,
		URL:       siteBase + "/video/" + it.slug,
		Duration:  it.duration,
		Thumbnail: it.thumbnail,
		Studio:    studioName,
		ScrapedAt: now,
	}

	body, err := s.get(ctx, scene.URL)
	if err != nil {
		if ctx.Err() != nil {
			return scene, nil
		}
		return scene, err
	}
	detail := string(body)

	if m := descRe.FindStringSubmatch(detail); m != nil {
		scene.Description = cleanText(m[1])
	}

	var performers []string
	seen := make(map[string]bool)
	for _, p := range modelBlockRe.FindAllStringSubmatch(detail, -1) {
		name := html.UnescapeString(strings.TrimSpace(p[1]))
		if name != "" && !seen[name] {
			seen[name] = true
			performers = append(performers, name)
		}
	}
	scene.Performers = performers

	return scene, nil
}

func (s *Scraper) get(ctx context.Context, u string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{URL: u, Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox)})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

func cleanText(s string) string {
	s = tagStripRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
}
