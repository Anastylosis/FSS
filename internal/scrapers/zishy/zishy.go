// Package zishy scrapes Zishy (zishy.com), a Ruby on Rails site.
//
// Zishy publishes photo albums rather than video scenes, so what a "scene"
// means here is an album: it has a title, a date, a description and a model,
// but **no duration** — the site has no video section at all. Six preview
// images per album are public; the rest of the gallery is behind `/login`.
// Metadata is public either way.
//
// Enumeration walks `/albums?page=N`, 24 albums per page over ~116 pages. There
// is no sitemap (`/sitemap.xml` 404s) and no JSON API.
//
// **The site cannot be reached with a default Go client**: its TLS stack offers
// only DHE and static-RSA key exchange, neither of which Go's default cipher
// list will negotiate, so requests go through httpx.NewLegacyTLSClient.
//
// The album ID is the card's `data-album-id`. For albums up to 2807 it equals
// the number the old `/albums/{id}-{slug}` links carried; albums added since
// the autumn 2026 redesign have slug-only links and numbers from 1000000000 up.
package zishy

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	siteID        = "zishy"
	studioName    = "Zishy"
	detailWorkers = 4
)

var siteBase = "https://www.zishy.com"

// Scraper implements scraper.StudioScraper for Zishy.
type Scraper struct {
	Client *http.Client
}

// New constructs a Zishy scraper.
func New() *Scraper {
	// Before its December 2026 move the site offered only DHE and static-RSA
	// key exchange, which a default client cannot negotiate. It now speaks TLS
	// 1.3, which this client negotiates too.
	return &Scraper{Client: httpx.NewLegacyTLSClient(30 * time.Second)}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"zishy.com",
		"zishy.com/albums?page={N}",
		"zishy.com/albums/{id}-{slug}",
		"zishy.com/albums/{slug}",
		"zishy.com/albums?tag_id={id}",
	}
}

var matchRe = lazyre.New(`^https?://(?:www\.)?zishy\.com(?:/|$)`)

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

// ---- runner ----

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	now := time.Now().UTC()
	seen := make(map[string]bool)
	scraper.Paginate(ctx, opts, siteID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		body, err := s.fetchPage(ctx, fmt.Sprintf("%s/albums?page=%d", siteBase, page))
		if err != nil {
			return scraper.PageResult{}, err
		}

		items := parseListing(body)
		fresh := items[:0]
		for _, it := range items {
			if !seen[it.id] {
				seen[it.id] = true
				fresh = append(fresh, it)
			}
		}
		if len(fresh) == 0 {
			return scraper.PageResult{Done: true, ExpectScenes: true}, nil
		}
		return scraper.PageResult{Scenes: s.enrich(ctx, scraper.WorkerCount(opts, detailWorkers), studioURL, fresh, now, opts.Delay)}, nil
	})
}

// ---- listing ----

var (
	cardRe  = lazyre.New(`<article data-album-id="(\d+)"`)
	linkRe  = lazyre.New(`href="(/albums/[^"?#]+)"`)
	thumbRe = lazyre.New(`<img[^>]*\ssrc="([^"]+)"`)
	titleRe = lazyre.New(`(?s)<h3[^>]*>(.*?)</h3>`)
	dateRe  = lazyre.New(`<time datetime="(\d{4}-\d{2}-\d{2})`)
)

type listItem struct {
	id, url, title, thumb string
	date                  time.Time
}

func parseListing(body []byte) []listItem {
	page := string(body)
	starts := cardRe.FindAllStringSubmatchIndex(page, -1)
	items := make([]listItem, 0, len(starts))

	for i, loc := range starts {
		end := len(page)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		card := page[loc[0]:end]

		m := linkRe.FindStringSubmatch(card)
		if m == nil {
			continue
		}
		it := listItem{id: page[loc[2]:loc[3]], url: siteBase + m[1]}
		if tm := titleRe.FindStringSubmatch(card); tm != nil {
			it.title = cleanText(tagStripRe.ReplaceAllString(tm[1], " "))
		}
		if th := thumbRe.FindStringSubmatch(card); th != nil {
			it.thumb = normalizeURL(html.UnescapeString(th[1]))
		}
		it.date = parseDate(card)

		items = append(items, it)
	}
	return items
}

func normalizeURL(u string) string {
	switch {
	case strings.HasPrefix(u, "//"):
		return "https:" + u
	case strings.HasPrefix(u, "/"):
		return siteBase + u
	case strings.HasPrefix(u, "http"):
		return u
	default:
		return siteBase + "/" + u
	}
}

func parseDate(s string) time.Time {
	m := dateRe.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}
	}
	t, err := time.Parse(time.DateOnly, m[1])
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

// ---- detail enrichment ----

func (s *Scraper) enrich(ctx context.Context, workers int, studioURL string, items []listItem, now time.Time, delay time.Duration) []models.Scene {
	scenes := make([]models.Scene, len(items))
	scraper.Debugf(1, "%s: fetching %d details with %d workers", siteID, len(items), workers)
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
			scenes[i] = s.toScene(ctx, studioURL, it, now)
		}(i, it)
	}
	wg.Wait()

	kept := scenes[:0]
	for _, sc := range scenes {
		if sc.ID != "" {
			kept = append(kept, sc)
		}
	}
	return kept
}

var (
	descRe       = lazyre.New(`(?s)<div class="album-description">(.*?)</div>`)
	performerRe  = lazyre.New(`<a href="/performers/[^"]+"[^>]*>([^<]+)</a>`)
	albumTagRe   = lazyre.New(`<a href="/albums\?tag=[^"]+"[^>]*>#([^<]+)</a>`)
	detailHeadRe = lazyre.New(`(?s)<header class="album-heading">.*?</header>`)
	tagStripRe   = lazyre.New(`<[^>]+>`)
)

func (s *Scraper) toScene(ctx context.Context, studioURL string, it listItem, now time.Time) models.Scene {
	scene := models.Scene{
		ID:        it.id,
		SiteID:    siteID,
		StudioURL: studioURL,
		Title:     it.title,
		URL:       it.url,
		Date:      it.date,
		Thumbnail: it.thumb,
		Studio:    studioName,
		ScrapedAt: now,
	}

	// Only the description and model need the detail page; a failure there
	// still leaves a usable album.
	if body, err := s.fetchPage(ctx, it.url); err == nil {
		applyDetail(&scene, string(body))
	}
	return scene
}

func applyDetail(scene *models.Scene, detail string) {
	if m := descRe.FindStringSubmatch(detail); m != nil {
		scene.Description = cleanText(tagStripRe.ReplaceAllString(m[1], " "))
	}
	if scene.Date.IsZero() {
		scene.Date = parseDate(detailHeadRe.FindString(detail))
	}
	for _, m := range performerRe.FindAllStringSubmatch(detail, -1) {
		if name := displayName(cleanText(m[1]), scene.Title); name != "" && !slices.Contains(scene.Performers, name) {
			scene.Performers = append(scene.Performers, name)
		}
	}
	for _, m := range albumTagRe.FindAllStringSubmatch(detail, -1) {
		if tag := cleanText(m[1]); tag != "" && !slices.Contains(scene.Tags, tag) {
			scene.Tags = append(scene.Tags, tag)
		}
	}
}

// displayName restores the capitals of a performer name, which the site now
// writes in lower case: as spelled in the album title, else per word.
func displayName(name, title string) string {
	if i := strings.Index(strings.ToLower(title), name); i >= 0 && i+len(name) <= len(title) {
		if s := title[i : i+len(name)]; strings.EqualFold(s, name) {
			return s
		}
	}
	words := strings.Fields(name)
	for i, w := range words {
		r, n := utf8.DecodeRuneInString(w)
		words[i] = string(unicode.ToUpper(r)) + w[n:]
	}
	return strings.Join(words, " ")
}

func cleanText(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(s)), " ")
}

// ---- HTTP ----

func (s *Scraper) fetchPage(ctx context.Context, rawURL string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{
		URL:     rawURL,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}
