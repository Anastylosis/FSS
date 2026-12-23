// Package boyfun scrapes BoyFun (boyfun.com), a gay twink studio tour. The
// /videos/ listing is page-numbered (/videos/page2.html, /videos/page3.html,
// …) and each card carries the scene URL, title, thumbnail and date. The
// detail page adds the performers, a full description and a larger poster.
// Every request must carry the warningHidden=hide cookie, otherwise the site
// serves an age-warning interstitial instead of the content.
package boyfun

import (
	"context"
	"fmt"
	"html"
	"net/http"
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
	siteID        = "boyfun"
	studioName    = "BoyFun"
	detailWorkers = 4
)

var siteBase = "https://www.boyfun.com"

type Scraper struct {
	Client *http.Client
}

func New() *Scraper {
	return &Scraper{Client: httpx.NewClient(30 * time.Second)}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"boyfun.com/videos/",
		"boyfun.com/video/{slug}-{id}.html",
	}
}

var matchRe = lazyre.New(`^https?://(?:www\.)?boyfun\.com(?:/|$)`)

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

var (
	cardSplitRe = lazyre.New(`<div class="item(?: tour-content-card)?">`)
	cardHrefRe  = lazyre.New(`href="([^"]*/video/[^"]+-(\d+)\.html)"`)
	cardTitleRe = lazyre.New(`<span class="title">([^<]*)</span>`)
	cardDateRe  = lazyre.New(`<span class="date">([^<]*)</span>`)
	cardLazyRe  = lazyre.New(`<img[^>]*\sdata-src="([^"]+)"`)
	cardThumbRe = lazyre.New(`<img[^>]*\ssrc="([^"]+)"`)

	modelsRe     = lazyre.New(`(?s)<span class="models">.*?<span class="content">(.*?)</span>`)
	modelLinkRe  = lazyre.New(`<a[^>]*>([^<]+)</a>`)
	detailDateRe = lazyre.New(`(?s)<span class="date">.*?<span class="content">([^<]+)</span>`)
	descRe       = lazyre.New(`(?s)<div class="tour-detail-description-body">(.*?)</div>`)
	legacyDescRe = lazyre.New(`(?s)<div class="content-information-description">.*?<p>(.*?)</p>`)
	posterRe     = lazyre.New(`(?s)<div class="video-poster">\s*<img src="([^"]+)"`)
	tagStripRe   = lazyre.New(`<[^>]+>`)
)

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	now := time.Now().UTC()
	seen := make(map[string]bool)
	scraper.Paginate(ctx, opts, siteID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		pageURL := siteBase + "/videos/"
		if page > 1 {
			pageURL = fmt.Sprintf("%s/videos/page%d.html", siteBase, page)
		}
		items, err := s.fetchListing(ctx, pageURL)
		if err != nil {
			return scraper.PageResult{}, err
		}
		if page == 1 && len(items) == 0 {
			return scraper.PageResult{}, scraper.ParseError(pageURL,
				fmt.Errorf("no video cards on the first listing page"))
		}
		fresh := items[:0]
		for _, it := range items {
			if !seen[it.id] {
				seen[it.id] = true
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
	id        string
	url       string
	title     string
	date      string
	thumbnail string
}

func (s *Scraper) fetchListing(ctx context.Context, pageURL string) ([]listItem, error) {
	body, err := s.get(ctx, pageURL)
	if err != nil {
		return nil, err
	}
	parts := cardSplitRe.Split(string(body), -1)
	items := make([]listItem, 0, len(parts))
	seen := make(map[string]bool)
	for _, card := range parts[1:] {
		m := cardHrefRe.FindStringSubmatch(card)
		if m == nil {
			continue
		}
		id := m[2]
		if seen[id] {
			continue
		}
		seen[id] = true
		it := listItem{id: id, url: m[1]}
		if t := cardTitleRe.FindStringSubmatch(card); t != nil {
			it.title = html.UnescapeString(strings.TrimSpace(t[1]))
		}
		if d := cardDateRe.FindStringSubmatch(card); d != nil {
			it.date = strings.TrimSpace(d[1])
		}
		if th := cardLazyRe.FindStringSubmatch(card); th != nil {
			it.thumbnail = th[1]
		} else if th := cardThumbRe.FindStringSubmatch(card); th != nil {
			it.thumbnail = th[1]
		}
		items = append(items, it)
	}
	scraper.Debugf(1, "boyfun: listing %s -> %d cards", pageURL, len(items))
	return items, nil
}

func (s *Scraper) enrich(ctx context.Context, workers int, studioURL string, items []listItem, now time.Time, delay time.Duration) ([]models.Scene, map[string]error) {
	scenes := make([]models.Scene, len(items))
	errs := make([]error, len(items))
	scraper.Debugf(1, "boyfun: fetching %d details with %d workers", len(items), workers)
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
		ID:        it.id,
		SiteID:    siteID,
		StudioURL: studioURL,
		Title:     it.title,
		URL:       it.url,
		Thumbnail: it.thumbnail,
		Studio:    studioName,
		ScrapedAt: now,
	}
	// Listing date (e.g. "26 Jun 2026") as a baseline.
	if d, err := parseutil.TryParseDate(it.date, "2 Jan 2006"); err == nil {
		scene.Date = d.UTC()
	}

	body, err := s.get(ctx, it.url)
	if err != nil {
		if ctx.Err() != nil {
			return scene, nil
		}
		return scene, err
	}
	detail := string(body)

	if m := modelsRe.FindStringSubmatch(detail); m != nil {
		var performers []string
		seen := make(map[string]bool)
		for _, p := range modelLinkRe.FindAllStringSubmatch(m[1], -1) {
			name := html.UnescapeString(strings.TrimSpace(p[1]))
			if name != "" && !seen[name] {
				seen[name] = true
				performers = append(performers, name)
			}
		}
		scene.Performers = performers
	}

	if m := detailDateRe.FindStringSubmatch(detail); m != nil {
		raw := parseutil.StripOrdinalSuffix(strings.TrimSpace(m[1]))
		if d, derr := parseutil.TryParseDate(raw, "2 Jan 2006", "Jan 2, 2006"); derr == nil {
			scene.Date = d.UTC()
		}
	}

	if m := descRe.FindStringSubmatch(detail); m != nil {
		scene.Description = cleanText(m[1])
	} else if m := legacyDescRe.FindStringSubmatch(detail); m != nil {
		scene.Description = cleanText(m[1])
	}

	if m := posterRe.FindStringSubmatch(detail); m != nil {
		scene.Thumbnail = html.UnescapeString(strings.TrimSpace(m[1]))
	}

	return scene, nil
}

func (s *Scraper) get(ctx context.Context, u string) ([]byte, error) {
	headers := httpx.BrowserHeaders(httpx.UserAgentFirefox)
	headers["Cookie"] = "warningHidden=hide"
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{URL: u, Headers: headers})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

func cleanText(s string) string {
	s = strings.ReplaceAll(s, "<br>", " ")
	s = strings.ReplaceAll(s, "<br/>", " ")
	s = strings.ReplaceAll(s, "<br />", " ")
	s = tagStripRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
}
