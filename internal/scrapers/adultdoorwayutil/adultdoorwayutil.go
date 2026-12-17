// Package adultdoorwayutil scrapes sites on the Adult Doorway / FacialAbuse
// network. They run a variant of the Elevated X CMS — same "Modern" template
// family as Cherry Pimps but with three structural differences:
//
//  1. Every path is rooted at `/tour/` (e.g. `/tour/categories/movies_1_d.html`).
//  2. Trailer URLs are bare-slug (`/tour/trailers/{slug}.html`), with no
//     numeric scene ID. We use the slug itself as the stable scene ID.
//  3. The listing page omits the air date. Each scene needs a detail fetch to
//     pick up `Added: <date>`, runtime, description, and tags — done via a
//     bounded worker pool.
//
// Card markup (listing):
//
//	<div class="item-update no-overlay col-...">
//	  <div class="item-thumb [item-thumb-videothumb]">
//	    <a href=".../tour/trailers/{slug}.html" title="…">…</a>
//	    <img src="..." class="stdimage update_thumb thumbs" />     (plain)
//	     OR data-videoposter="..." on the wrapper div          (videothumb)
//	  </div>
//	  <div class="item-footer">
//	    <div class="item-title"><a title="…">Title</a></div>
//	    <div class="item-date">Runtime: 01:02:47 | 991 Photos</div>
//	  </div>
//	</div><!--//item-update-->
//
// Detail markup:
//
//	<div class="update-info-block">
//	  <h1 class="highlight">Title</h1>
//	  <div class="update-info-row text-gray"><strong>Added:</strong> May 26, 2026 | Runtime: 01:02:47 | 991 Photos</div>
//	  <div class="update-info-block">Description text…</div>
//	  <div class="update-info-block">
//	    <ul class="tags">
//	      <li><a href=".../tour/categories/Anal_1_d.html">Anal</a></li>
//	      …
//	    </ul>
//	  </div>
//	</div>
package adultdoorwayutil

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/parseutil"
	"github.com/Anastylosis/FSS/scraper"
)

// SiteConfig describes one Adult Doorway sister site. SiteBase is the canonical
// `https://<host>` URL; the util internally rewrites all listing/detail paths
// under `/tour/`.
type SiteConfig struct {
	ID       string
	SiteBase string
	Studio   string
	Patterns []string
	MatchRe  *regexp.Regexp
}

// maxListingPages bounds the listing walk. The largest tour on this platform
// is a few hundred pages; this is well above that and exists only so a
// misbehaving origin cannot spin.
const maxListingPages = 1000

type Scraper struct {
	cfg    SiteConfig
	client *http.Client
}

func New(cfg SiteConfig) *Scraper {
	return &Scraper{
		cfg:    cfg,
		client: httpx.NewClient(30 * time.Second),
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string         { return s.cfg.ID }
func (s *Scraper) Patterns() []string { return s.cfg.Patterns }
func (s *Scraper) MatchesURL(u string) bool {
	return s.cfg.MatchRe.MatchString(u)
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

// Listing parser regexes. The card wrapper is `item-update`; we don't require
// the `item-video` subclass (Cherry Pimps does) because some Adult Doorway
// sites use the plain-thumbnail variant `item-thumb` without `videothumb`.
var (
	// Not "item-updates", the container around the cards.
	cardStartRe = lazyre.New(`<div class="item-update(?:\s[^"]*)?"`)
	titleRe     = lazyre.New(`(?s)<div class="item-title">\s*<a[^>]+title="([^"]+)"`)
	sceneURLRe  = lazyre.New(`(?s)<div class="item-title">\s*<a\s+href="([^"]+)"`)
	posterRe    = lazyre.New(`data-videoposter="([^"]+)"`)
	imgThumbRe  = lazyre.New(`<img[^>]+class="[^"]*stdimage[^"]*"[^>]+src="([^"]+)"`)
	imgThumbAlt = lazyre.New(`<img[^>]+src="([^"]+)"[^>]+class="[^"]*stdimage[^"]*"`)
	durationRe  = lazyre.New(`Runtime:\s*([0-9:]+)`)
	// Not every site on this template labels the runtime. himeros.tv writes the
	// item-date row as "August 17, 2026 | 22:44 | 1,780 views", so a bare
	// HH:MM(:SS) between pipes is the fallback — only consulted when the
	// labelled form is absent, so the labelled sites are unaffected.
	itemDateRowRe = lazyre.New(`(?s)<div class="item-date">(.*?)</div>`)
	bareRuntimeRe = lazyre.New(`(?:^|\|)\s*(\d{1,2}:\d{2}(?::\d{2})?)\s*(?:\||$)`)
	// Case-insensitive: Adult Doorway's own sites slug in lowercase, but the
	// same template is used with mixed-case slugs (himeros.tv publishes
	// `/tour/trailers/The-Good-Boys.html`), and a lowercase-only pattern
	// matched none of them — the listing parsed to zero scenes.
	slugFromURL  = lazyre.New(`/trailers/([A-Za-z0-9][A-Za-z0-9-]*)\.html`)
	categorySlug = lazyre.New(`/categories/([^_/.]+)`)
	maxPageRe    = lazyre.New(`movies_(\d+)_d\.html`)
)

const cardEnd = "<!--//item-update-->"

// Detail-page regexes.
var (
	detailTitleRe = lazyre.New(`<h1 class="highlight"[^>]*>([^<]+)</h1>`)
	detailMetaRe  = lazyre.New(`<strong>Added:</strong>\s*([A-Z][a-z]+ \d{1,2}, \d{4})(?:\s*\|\s*Runtime:\s*([0-9:]+))?`)
	infoBlockRe   = lazyre.New(`(?s)<div class="update-info-block"[^>]*>(.*?)</div>`)
	tagListRe     = lazyre.New(`(?s)<ul class="tags">(.*?)</ul>`)
	tagItemRe     = lazyre.New(`<a[^>]+href="[^"]*/categories/[^"]+"[^>]*>([^<]+)</a>`)
)

type sceneItem struct {
	id    string // slug from /tour/trailers/{slug}.html
	title string
	url   string
	thumb string
	// Filled in by detail fetch:
	date        time.Time
	duration    int
	description string
	tags        []string
}

// parseListing extracts scene cards from one paginated listing page. The
// returned items have ID / Title / URL / Thumb populated; date, runtime,
// description, and tags require a detail fetch.
func parseListing(body []byte) []sceneItem {
	items, _ := parseCards(body)
	return items
}

// parseCards is parseListing plus the raw card count, which ends the walk:
// cards that fail to parse must not read as the end of the catalogue.
func parseCards(body []byte) ([]sceneItem, int) {
	page := string(body)
	starts := cardStartRe.FindAllStringIndex(page, -1)
	items := make([]sceneItem, 0, len(starts))

	seen := make(map[string]bool, len(starts))
	for _, loc := range starts {
		rest := page[loc[0]:]
		endIdx := strings.Index(rest, cardEnd)
		if endIdx < 0 {
			continue
		}
		block := rest[:endIdx]

		var item sceneItem

		// Scene URL is the canonical anchor for both ID and link.
		if sm := sceneURLRe.FindStringSubmatch(block); sm != nil {
			item.url = sm[1]
			if slug := slugFromURL.FindStringSubmatch(item.url); slug != nil {
				item.id = slug[1]
			}
		}
		if item.id == "" || seen[item.id] {
			// "More Updates" carousels at the bottom of detail pages re-emit
			// cards; dedupe by slug.
			continue
		}
		seen[item.id] = true

		if sm := titleRe.FindStringSubmatch(block); sm != nil {
			item.title = html.UnescapeString(strings.TrimSpace(sm[1]))
		}

		// Thumbnail — try the videothumb poster first, then the plain image.
		if sm := posterRe.FindStringSubmatch(block); sm != nil {
			item.thumb = sm[1]
		} else if sm := imgThumbRe.FindStringSubmatch(block); sm != nil {
			item.thumb = sm[1]
		} else if sm := imgThumbAlt.FindStringSubmatch(block); sm != nil {
			item.thumb = sm[1]
		}

		// Listing-side runtime if available; detail fetch may overwrite.
		if sm := durationRe.FindStringSubmatch(block); sm != nil {
			item.duration = parseutil.ParseDurationColon(sm[1])
		} else if row := itemDateRowRe.FindStringSubmatch(block); row != nil {
			if sm := bareRuntimeRe.FindStringSubmatch(row[1]); sm != nil {
				item.duration = parseutil.ParseDurationColon(sm[1])
			}
		}

		items = append(items, item)
	}
	return items, len(starts)
}

// estimateTotal reads the pagination block on a listing page and returns
// max-page * items-on-this-page, giving a rough scene-count hint.
func estimateTotal(body []byte, perPage int) int {
	maxPage := 1
	for _, m := range maxPageRe.FindAllSubmatch(body, -1) {
		n, _ := strconv.Atoi(string(m[1]))
		if n > maxPage {
			maxPage = n
		}
	}
	return maxPage * perPage
}

func enrichFromDetail(body []byte, item *sceneItem) {
	if sm := detailTitleRe.FindStringSubmatch(string(body)); sm != nil {
		t := html.UnescapeString(strings.TrimSpace(sm[1]))
		if t != "" {
			item.title = t
		}
	}
	if sm := detailMetaRe.FindStringSubmatch(string(body)); sm != nil {
		if d, err := time.Parse("January 2, 2006", sm[1]); err == nil {
			item.date = d.UTC()
		}
		if sm[2] != "" {
			item.duration = parseutil.ParseDurationColon(sm[2])
		}
	}
	// Description: the second `update-info-block` is the prose. The first
	// contains the <h1>, the third is the tag <ul>. Pick the first block whose
	// content is plain text (no nested <div> or <ul>).
	for _, m := range infoBlockRe.FindAllSubmatch(body, -1) {
		inner := strings.TrimSpace(string(m[1]))
		if inner == "" {
			continue
		}
		if strings.Contains(inner, "<h1") || strings.Contains(inner, "<ul") || strings.Contains(inner, "<div") {
			continue
		}
		item.description = html.UnescapeString(inner)
		break
	}
	if sm := tagListRe.FindSubmatch(body); sm != nil {
		for _, tm := range tagItemRe.FindAllSubmatch(sm[1], -1) {
			name := html.UnescapeString(strings.TrimSpace(string(tm[1])))
			if name == "" {
				continue
			}
			item.tags = append(item.tags, name)
		}
	}
}

// URL-mode plumbing — what kind of listing did the user point us at?

type listMode int

const (
	modeFullCatalog listMode = iota
	modeCategory
)

type listConfig struct {
	mode listMode
	slug string
}

func parseStudioURL(studioURL string) listConfig {
	if m := categorySlug.FindStringSubmatch(studioURL); m != nil {
		slug := m[1]
		// `/categories/movies.html` is the full catalog under a different name.
		if slug != "movies" && slug != "" {
			return listConfig{mode: modeCategory, slug: slug}
		}
	}
	return listConfig{mode: modeFullCatalog}
}

func (lc listConfig) pageURL(base string, page int) string {
	switch lc.mode {
	case modeCategory:
		return fmt.Sprintf("%s/tour/categories/%s_%d_d.html", base, lc.slug, page)
	default:
		return fmt.Sprintf("%s/tour/categories/movies_%d_d.html", base, page)
	}
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	lc := parseStudioURL(studioURL)
	if lc.mode == modeCategory {
		scraper.Debugf(1, "%s: scraping category %q", s.cfg.ID, lc.slug)
	} else {
		scraper.Debugf(1, "%s: scraping full catalog", s.cfg.ID)
	}

	now := time.Now().UTC()
	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[sceneItem]{
		SiteID:        s.cfg.ID,
		Workers:       4,
		MaxPages:      maxListingPages,
		ClampsPastEnd: true,
		CardID:        func(it sceneItem) string { return it.id },
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[sceneItem], error) {
			pageURL := lc.pageURL(s.cfg.SiteBase, page)
			scraper.Debugf(1, "%s: fetching listing page %d (%s)", s.cfg.ID, page, pageURL)
			body, err := s.fetchPage(ctx, pageURL)
			if err != nil {
				return scraper.CrawlPage[sceneItem]{}, err
			}
			items, raw := parseCards(body)
			return scraper.CrawlPage[sceneItem]{
				Cards: items,
				Raw:   raw,
				Total: estimateTotal(body, len(items)),
				// A category can be empty; the whole catalogue cannot.
				ExpectScenes: lc.mode == modeFullCatalog,
			}, nil
		},
		Detail: func(ctx context.Context, item sceneItem) (models.Scene, error) {
			body, err := s.fetchPage(ctx, item.url)
			if err != nil {
				return item.toScene(s.cfg.ID, s.cfg.SiteBase, studioURL, s.cfg.Studio, now), fmt.Errorf("detail %s: %w", item.url, err)
			}
			enrichFromDetail(body, &item)
			return item.toScene(s.cfg.ID, s.cfg.SiteBase, studioURL, s.cfg.Studio, now), nil
		},
	})
}

func (item sceneItem) toScene(siteID, siteBase, studioURL, studio string, now time.Time) models.Scene {
	url := item.url
	if strings.HasPrefix(url, "/") {
		url = siteBase + url
	}
	return models.Scene{
		ID:          item.id,
		SiteID:      siteID,
		StudioURL:   studioURL,
		Title:       item.title,
		URL:         url,
		Thumbnail:   item.thumb,
		Date:        item.date,
		Duration:    item.duration,
		Description: item.description,
		Tags:        item.tags,
		Studio:      studio,
		ScrapedAt:   now,
	}
}

func (s *Scraper) fetchPage(ctx context.Context, url string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     url,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := httpx.ReadBody(resp.Body)
	if err != nil {
		return nil, err
	}
	if err := checkCMSError(body); err != nil {
		return nil, fmt.Errorf("%s: %w", url, err)
	}
	return body, nil
}

// dbErrorRe matches the error page this CMS serves when its database is
// unreachable. It comes back as HTTP 200 with a short body, so without this
// check a site-side outage reads as a page with no scenes on it — every
// listing parses to zero results and the run looks like an empty catalogue
// rather than a failure.
var dbErrorRe = lazyre.New(`(?i)Error</B></span> connecting to database server|PDO Error Message`)

func checkCMSError(body []byte) error {
	if dbErrorRe.Match(body) {
		return errors.New("site database is unreachable (CMS returned its DB-error page with HTTP 200)")
	}
	return nil
}
