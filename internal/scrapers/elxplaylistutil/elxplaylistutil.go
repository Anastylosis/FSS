// Package elxplaylistutil scrapes Elevated X tours whose listing cards are
// `div.mpp-playlist-item` blocks (Only 3x VR, Only 3x Lost):
//
//	<div class="mpp-playlist-item" data-thumb='<img alt="only3xlost_bella_modele_0035" src="…/4-large.jpg" />'
//	     data-hover-path='/trailers/mh/68.mp4' data-link="/updates/slug.html"
//	     data-title="…" data-models='<div class="starring">Starring</div><a href="/models/x.html">Name</a>'>
//
// Pages are `/categories/movies_{N}_d.html`; the walk ends on an empty page.
// The card's `alt` is the only stable id — the slug follows the title.
// A site either has a usable detail page (date, duration, description, tags)
// or is ListingOnly (a card whose detail page 404s keeps its card data): Only 3x VR's detail pages die in a PHP fatal error.
// See docs/scrapers.md.
package elxplaylistutil

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// SiteConfig describes one site served by this template.
type SiteConfig struct {
	SiteID     string
	Domain     string
	StudioName string
	// ListingOnly skips the detail fetch; the card alone makes the scene.
	ListingOnly bool
}

type Scraper struct {
	cfg     SiteConfig
	client  *http.Client
	base    string
	matchRe *regexp.Regexp
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func New(cfg SiteConfig) *Scraper {
	return &Scraper{
		cfg:     cfg,
		client:  httpx.NewClient(30 * time.Second),
		base:    "https://" + cfg.Domain,
		matchRe: regexp.MustCompile(`^https?://(?:www\.)?` + regexp.QuoteMeta(cfg.Domain) + `(?:/|$)`),
	}
}

func (s *Scraper) ID() string { return s.cfg.SiteID }

func (s *Scraper) Patterns() []string {
	return []string{s.cfg.Domain, s.cfg.Domain + "/categories/{category}.html"}
}

func (s *Scraper) MatchesURL(u string) bool { return s.matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

var (
	categoryRe = lazyre.New(`/categories/([^/?#]+?)(?:_\d+_[a-z])?\.html`)

	cardRe    = lazyre.New(`<div class="mpp-playlist-item"`)
	linkRe    = lazyre.New(`data-link="([^"]+)"`)
	titleRe   = lazyre.New(`data-title="([^"]*)"`)
	thumbRe   = lazyre.New(`(?s)data-thumb='(.*?)'\s`)
	imgSrcRe  = lazyre.New(`\ssrc="([^"]+)"`)
	imgAltRe  = lazyre.New(`\salt="([^"]+)"`)
	hoverRe   = lazyre.New(`data-hover-path='([^']+)'`)
	modelsRe  = lazyre.New(`(?s)data-models='(.*?)'>`)
	anchorRe  = lazyre.New(`(?s)<a[^>]*>(.*?)</a>`)
	spanRe    = lazyre.New(`(?s)<span>(.*?)</span>`)
	dateRe    = lazyre.New(`<span>since</span>\s*(\d{2}/\d{2}/\d{4})`)
	minutesRe = lazyre.New(`icon-time"></i>\s*(\d+)(?:&nbsp;|\s)*min`)
	descRe    = lazyre.New(`(?s)<div class="set-desc">(.*?)</div>`)
	tagsRe    = lazyre.New(`(?s)<div class="content tag">(.*?)</div>`)
	tagStrip  = lazyre.New(`<[^>]*>`)
	slugRe    = lazyre.New(`/([^/]+)\.html`)
)

func category(u string) string {
	if m := categoryRe.FindStringSubmatch(u); m != nil {
		return m[1]
	}
	return "movies"
}

// maxFilteredPages ends a walk that keeps meeting pages whose cards all fail to
// parse, which a clamping tour would otherwise repeat forever.
const maxFilteredPages = 3

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	cat := category(studioURL)
	scraper.Debugf(1, "%s: scraping category %q", s.cfg.SiteID, cat)
	now := time.Now().UTC()
	filtered := 0

	scraper.Paginate(ctx, opts, s.cfg.SiteID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		pageURL := fmt.Sprintf("%s/categories/%s_%d_d.html", s.base, cat, page)
		body, err := s.fetch(ctx, pageURL)
		if err != nil {
			return scraper.PageResult{}, err
		}
		scenes, raw := s.parseListingRaw(string(body), studioURL, now)
		// The end is a page with no cards at all; cards that fail to parse
		// are not the end.
		if raw == 0 {
			return scraper.PageResult{ExpectScenes: cat == "movies"}, nil
		}
		if len(scenes) == 0 {
			if filtered++; filtered >= maxFilteredPages {
				return scraper.PageResult{}, scraper.ParseError(pageURL, fmt.Errorf("%d pages in a row with cards but none usable", filtered))
			}
			return scraper.PageResult{Continue: true}, nil
		}
		filtered = 0
		var detailErrs map[string]error
		if !s.cfg.ListingOnly {
			detailErrs = s.enrich(ctx, scenes, opts)
			if ctx.Err() != nil {
				return scraper.PageResult{}, nil
			}
		}
		return scraper.PageResult{Scenes: scenes, DetailErrors: detailErrs}, nil
	})
}

// enrich fetches the detail page of every scene not stored yet and returns, by
// scene ID, the ones that failed; they keep their card data.
func (s *Scraper) enrich(ctx context.Context, scenes []models.Scene, opts scraper.ListOpts) map[string]error {
	workers := scraper.WorkerCount(opts, 4)
	scraper.Debugf(1, "%s: fetching %d details with %d workers", s.cfg.SiteID, len(scenes), workers)
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs = map[string]error{}
		idx  = make(chan int)
	)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range idx {
				if !scraper.Pace(ctx, opts.Delay) {
					return
				}
				if err := s.enrichOne(ctx, &scenes[i]); err != nil && ctx.Err() == nil {
					mu.Lock()
					errs[scenes[i].ID] = err
					mu.Unlock()
				}
			}
		}()
	}
loop:
	for i := range scenes {
		if opts.Known(s.cfg.SiteID, scenes[i].ID) {
			continue
		}
		select {
		case idx <- i:
		case <-ctx.Done():
			break loop
		}
	}
	close(idx)
	wg.Wait()
	return errs
}

func (s *Scraper) enrichOne(ctx context.Context, sc *models.Scene) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("detail %s: scraper panicked: %v", sc.URL, r)
		}
	}()
	body, err := s.fetch(ctx, sc.URL)
	var se *httpx.StatusError
	if errors.As(err, &se) && (se.StatusCode == http.StatusNotFound || se.StatusCode == http.StatusGone) {
		scraper.Debugf(1, "%s: card links to a missing page %s, keeping the listing data", s.cfg.SiteID, sc.URL)
		return nil
	}
	if err != nil {
		return fmt.Errorf("detail %s: %w", sc.URL, err)
	}
	applyDetail(string(body), sc)
	return nil
}

func (s *Scraper) fetch(ctx context.Context, u string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{URL: u, Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox)})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

func (s *Scraper) abs(u string) string {
	base, err := url.Parse(s.base + "/")
	if err != nil {
		return u
	}
	ref, err := url.Parse(u)
	if err != nil {
		return u
	}
	return base.ResolveReference(ref).String()
}

func (s *Scraper) parseListing(body, studioURL string, now time.Time) []models.Scene {
	scenes, _ := s.parseListingRaw(body, studioURL, now)
	return scenes
}

// parseListingRaw also returns how many cards the page held, parsed or not.
func (s *Scraper) parseListingRaw(body, studioURL string, now time.Time) (scenes []models.Scene, raw int) {
	locs := cardRe.FindAllStringIndex(body, -1)
	for i, loc := range locs {
		end := len(body)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		block := body[loc[0]:end]
		link := linkRe.FindStringSubmatch(block)
		title := titleRe.FindStringSubmatch(block)
		if link == nil || title == nil {
			continue
		}
		sc := models.Scene{
			SiteID:    s.cfg.SiteID,
			StudioURL: studioURL,
			Title:     clean(title[1]),
			URL:       s.abs(html.UnescapeString(link[1])),
			Studio:    s.cfg.StudioName,
			ScrapedAt: now,
		}
		if m := slugRe.FindStringSubmatch(link[1]); m != nil {
			sc.ID = m[1]
		}
		if t := thumbRe.FindStringSubmatch(block); t != nil {
			if m := imgSrcRe.FindStringSubmatch(t[1]); m != nil {
				sc.Thumbnail = s.abs(html.UnescapeString(m[1]))
			}
			if m := imgAltRe.FindStringSubmatch(t[1]); m != nil {
				sc.ID = html.UnescapeString(m[1])
			}
		}
		if m := hoverRe.FindStringSubmatch(block); m != nil {
			sc.Preview = s.abs(html.UnescapeString(m[1]))
		}
		if m := modelsRe.FindStringSubmatch(block); m != nil {
			sc.Performers = performers(m[1])
		}
		if sc.ID == "" || sc.Title == "" {
			continue
		}
		scenes = append(scenes, sc)
	}
	return scenes, len(locs)
}

func performers(block string) []string {
	var names []string
	for _, m := range anchorRe.FindAllStringSubmatch(block, -1) {
		if n := clean(m[1]); n != "" {
			names = append(names, n)
		}
	}
	if len(names) > 0 {
		return names
	}
	for _, m := range spanRe.FindAllStringSubmatch(block, -1) {
		for _, n := range strings.Split(clean(m[1]), " & ") {
			if n = strings.TrimSpace(n); n != "" {
				names = append(names, n)
			}
		}
	}
	return names
}

func applyDetail(body string, sc *models.Scene) {
	if m := dateRe.FindStringSubmatch(body); m != nil {
		if t, err := time.Parse("01/02/2006", m[1]); err == nil {
			sc.Date = t.UTC()
		}
	}
	if m := minutesRe.FindStringSubmatch(body); m != nil {
		n, _ := strconv.Atoi(m[1])
		sc.Duration = n * 60
	}
	if m := descRe.FindStringSubmatch(body); m != nil {
		sc.Description = clean(m[1])
	}
	if m := tagsRe.FindStringSubmatch(body); m != nil {
		for _, a := range anchorRe.FindAllStringSubmatch(m[1], -1) {
			if n := clean(a[1]); n != "" {
				sc.Tags = append(sc.Tags, n)
			}
		}
	}
}

func clean(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(tagStrip.ReplaceAllString(s, " "))), " ")
}
