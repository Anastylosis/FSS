// Package westcoastproductions scrapes the West Coast Productions catalogue
// (westcoastproductions.com and its Black Massive Cocks mirror), an Adult
// Empire / Ravana "hybrid-core" VOD site. Both hosts serve the same catalogue.
package westcoastproductions

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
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
	siteID        = "westcoastproductions"
	defaultStudio = "West Coast Productions"
	defaultHost   = "westcoastproductions.com"
	detailWorkers = 4
)

// siteHosts maps each served host to its browse path. Tests add their
// httptest host here.
var siteHosts = map[string]string{
	"westcoastproductions.com": "/watch-newest-west-coast-productions-clips-and-scenes.html",
	"blackmassivecocks.com":    "/watch-newest-black-massive-cocks-clips-and-scenes.html",
}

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
		"westcoastproductions.com/",
		"westcoastproductions.com/watch-newest-west-coast-productions-clips-and-scenes.html?studio={id}",
		"blackmassivecocks.com/",
		"blackmassivecocks.com/watch-newest-black-massive-cocks-clips-and-scenes.html?studio={id}",
	}
}

var matchRe = lazyre.New(`^https?://(?:www\.)?(?:westcoastproductions|blackmassivecocks)\.com(?:/|$)`)

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

// PreferredStudioURL stores a blackmassivecocks.com URL under the matching
// westcoastproductions.com one: both hosts serve the same scene ids, so
// scraping each would otherwise keep the catalogue twice under two studios.
func (s *Scraper) PreferredStudioURL(studioURL string) string {
	u, err := url.Parse(studioURL)
	if err != nil || strings.TrimPrefix(strings.ToLower(u.Host), "www.") == defaultHost {
		return ""
	}
	if !s.MatchesURL(studioURL) {
		return ""
	}
	out := "https://" + defaultHost
	if f := u.Query().Get("studio"); f != "" {
		out += siteHosts[defaultHost] + "?studio=" + url.QueryEscape(f)
	}
	return out
}

var _ scraper.StudioURLCanonicalizer = (*Scraper)(nil)

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

type target struct {
	base         string
	browsePath   string
	studioFilter string
}

func resolveTarget(studioURL string) target {
	t := target{base: "https://" + defaultHost, browsePath: siteHosts[defaultHost]}
	u, err := url.Parse(studioURL)
	if err != nil || u.Host == "" {
		return t
	}
	t.studioFilter = u.Query().Get("studio")
	host := strings.TrimPrefix(strings.ToLower(u.Host), "www.")
	if path, ok := siteHosts[host]; ok {
		t.browsePath = path
		t.base = u.Scheme + "://" + host
	}
	return t
}

func (t target) browseURL(page int) string {
	v := url.Values{}
	v.Set("page", strconv.Itoa(page))
	if t.studioFilter != "" {
		v.Set("studio", t.studioFilter)
	}
	return t.base + t.browsePath + "?" + v.Encode()
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	now := time.Now().UTC()
	tg := resolveTarget(studioURL)
	scraper.Debugf(1, "%s: scraping %s (studio filter=%q)", siteID, tg.base, tg.studioFilter)

	seen := make(map[string]bool)
	scraper.Paginate(ctx, opts, siteID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		items, err := s.fetchListing(ctx, tg, tg.browseURL(page))
		if err != nil {
			return scraper.PageResult{}, err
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
		scenes, failed := s.enrich(ctx, scraper.WorkerCount(opts, detailWorkers), studioURL, fresh, now, opts.Delay)
		kept := scenes[:0]
		for _, sc := range scenes {
			// Paginate would store an untitled scene as a marked stub; send the error alone.
			var ud *unreadableDate
			if err, bad := failed[sc.ID]; bad && sc.Title == "" && !errors.As(err, &ud) {
				select {
				case out <- scraper.Error(err):
				case <-ctx.Done():
					return scraper.PageResult{}, ctx.Err()
				}
				delete(failed, sc.ID)
				continue
			}
			kept = append(kept, sc)
		}
		return scraper.PageResult{Scenes: kept, DetailErrors: failed}, nil
	})
}

type listItem struct {
	id         string
	url        string
	title      string
	performers []string
	thumb      string
	duration   int
}

var (
	cardSplitRe  = lazyre.New(`<div class="grid-item" id="ascene_\d+">`)
	cardTitleRe  = lazyre.New(`(?s)<h6[^>]*>(.*?)</h6>`)
	cardLinkRe   = lazyre.New(`<a class="scene-title"\s+href="([^"]+)"`)
	cardPerfRe   = lazyre.New(`(?s)<p class="scene-performer-names">(.*?)</p>`)
	cardLenRe    = lazyre.New(`(?s)<p class="scene-length">\s*(\d+)\s*min`)
	cardThumbRe  = lazyre.New(`data-srcset="([^ "]+)`)
	tagStripRe   = lazyre.New(`<[^>]+>`)
	perfSplitRe  = lazyre.New(`\s*(?:&amp;|&|,)\s*`)
	anchorTextRe = lazyre.New(`(?s)<a [^>]*>(.*?)</a>`)
)

func (s *Scraper) fetchListing(ctx context.Context, tg target, pageURL string) ([]listItem, error) {
	body, err := s.get(ctx, pageURL)
	if err != nil {
		return nil, err
	}
	blocks := cardSplitRe.Split(string(body), -1)
	items := make([]listItem, 0, len(blocks))
	for _, b := range blocks[1:] {
		if it, ok := parseCard(tg.base, b); ok {
			items = append(items, it)
		}
	}
	return items, nil
}

func parseCard(base, b string) (listItem, bool) {
	link := cardLinkRe.FindStringSubmatch(b)
	if link == nil {
		return listItem{}, false
	}
	href := link[1]
	id, _, _ := strings.Cut(strings.TrimPrefix(href, "/"), "/")
	if id == "" {
		return listItem{}, false
	}
	it := listItem{id: id, url: absURL(base, href)}
	if m := cardTitleRe.FindStringSubmatch(b); m != nil {
		it.title = cleanText(m[1])
	}
	if m := cardThumbRe.FindStringSubmatch(b); m != nil {
		it.thumb = html.UnescapeString(m[1])
	}
	if m := cardPerfRe.FindStringSubmatch(b); m != nil {
		it.performers = parsePerformers(m[1])
	}
	if m := cardLenRe.FindStringSubmatch(b); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			it.duration = n * 60
		}
	}
	return it, true
}

func parsePerformers(block string) []string {
	var raw []string
	if links := anchorTextRe.FindAllStringSubmatch(block, -1); len(links) > 0 {
		for _, m := range links {
			raw = append(raw, m[1])
		}
	} else {
		raw = perfSplitRe.Split(block, -1)
	}
	seen := map[string]bool{}
	var out []string
	for _, r := range raw {
		name := cleanText(r)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

func (s *Scraper) enrich(ctx context.Context, workers int, studioURL string, items []listItem, now time.Time, delay time.Duration) ([]models.Scene, map[string]error) {
	scraper.Debugf(1, "%s: fetching %d scene details with %d workers", siteID, len(items), workers)
	scenes := make([]models.Scene, len(items))
	errs := make([]error, len(items))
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
			scenes[i], errs[i] = s.toScene(ctx, studioURL, it, now)
		}(i, it)
	}
	wg.Wait()
	out := scenes[:0]
	var failed map[string]error
	for i, sc := range scenes {
		if sc.ID == "" {
			continue
		}
		out = append(out, sc)
		if errs[i] != nil && ctx.Err() == nil {
			if failed == nil {
				failed = map[string]error{}
			}
			failed[sc.ID] = errs[i]
		}
	}
	return out, failed
}

type detail struct {
	date     time.Time
	badDate  string
	studio   string
	series   string
	director string
}

var (
	releasedRe = lazyre.New(`Released:</span>\s*([^<]*)`)
	studioRe   = lazyre.New(`(?s)<div class="studio"><span[^>]*>Studio:</span>\s*<span>(.*?)</span>`)
	seriesRe   = lazyre.New(`(?s)<div class="series"><span[^>]*>Series:</span>\s*<a [^>]*>(.*?)</a>`)
	directorRe = lazyre.New(`(?s)<div class="director"><span[^>]*>Director:</span>(.*?)</div>`)
)

// normalizeMonth turns "Sept. 5, 2025" and "Sep.  5, 2025" into forms the layouts read.
func normalizeMonth(raw string) string {
	raw = strings.Join(strings.Fields(strings.ReplaceAll(raw, ".", "")), " ")
	if strings.HasPrefix(raw, "Sept ") {
		raw = "Sep " + strings.TrimPrefix(raw, "Sept ")
	}
	return raw
}

// unreadableDate marks a complete scene whose release date could not be read,
// as opposed to a scene whose detail page failed.
type unreadableDate struct{ raw string }

func (e *unreadableDate) Error() string { return fmt.Sprintf("unreadable date %q", e.raw) }

func parseDetail(body string) detail {
	var d detail
	if m := releasedRe.FindStringSubmatch(body); m != nil {
		if raw := strings.TrimSpace(m[1]); raw != "" {
			if t, err := parseutil.TryParseDate(normalizeMonth(raw), "Jan 2, 2006", "Jan 2 2006", "January 2, 2006", "January 2 2006"); err == nil {
				d.date = t
			} else if strings.ContainsAny(raw, "0123456789") {
				// Text without a digit ("TBA") is the site's "no date".
				d.badDate = raw
			}
		}
	}
	if m := studioRe.FindStringSubmatch(body); m != nil {
		d.studio = cleanText(m[1])
	}
	if m := seriesRe.FindStringSubmatch(body); m != nil {
		d.series = cleanText(m[1])
	}
	if m := directorRe.FindStringSubmatch(body); m != nil {
		d.director = cleanText(m[1])
	}
	return d
}

func (s *Scraper) toScene(ctx context.Context, studioURL string, it listItem, now time.Time) (models.Scene, error) {
	scene := models.Scene{
		ID:         it.id,
		SiteID:     siteID,
		StudioURL:  studioURL,
		Title:      it.title,
		URL:        it.url,
		Thumbnail:  it.thumb,
		Performers: it.performers,
		Duration:   it.duration,
		Studio:     defaultStudio,
		ScrapedAt:  now,
	}
	body, err := s.get(ctx, it.url)
	if err != nil {
		scraper.Debugf(1, "%s: detail %s: %v", siteID, it.url, err)
		return scene, err
	}
	d := parseDetail(string(body))
	scene.Date = d.date
	scene.Series = d.series
	scene.Director = d.director
	if d.studio != "" {
		scene.Studio = d.studio
	}
	if d.badDate != "" {
		return scene, scraper.NonFatal(scraper.ParseError(it.url, &unreadableDate{d.badDate}))
	}
	return scene, nil
}

func (s *Scraper) get(ctx context.Context, u string) ([]byte, error) {
	headers := httpx.BrowserHeaders(httpx.UserAgentFirefox)
	headers["Cookie"] = "ageConfirmed=true; AgeConfirmed=True"
	resp, err := httpx.Do(ctx, s.client, httpx.Request{URL: u, Headers: headers})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

func absURL(base, href string) string {
	if strings.HasPrefix(href, "http") {
		return href
	}
	return base + "/" + strings.TrimPrefix(href, "/")
}

func cleanText(s string) string {
	s = tagStripRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
}
