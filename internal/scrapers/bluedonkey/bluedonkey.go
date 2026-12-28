// Package bluedonkey scrapes the Blue Donkey Media network of Dutch/Belgian
// amateur studios. It is an authorized open-source metadata scraper that reads
// only public listing and detail pages.
//
// The network runs two different CMSes, so the package registers two kinds of
// scraper from one table-driven config:
//
//   - Kim Holland (kimholland.com) — a custom video CMS. The listing lives at
//     /videos with ?page=N pagination, cards link to /video/{id} (the numeric
//     id is the scene ID), and each detail page carries the scene title,
//     description and a high-resolution poster in a `front-newest-item-info`
//     block (no public date/duration/performers/tags — those are behind login).
//
//   - The card grid that replaced the Sysero CMS in December 2026 — Meiden van
//     Holland (/sexfilms, paged as /pagina/N), Vurig Vlaanderen (now a section
//     of meidenvanholland.nl) and Secret Circle (one grid on its home page).
//     The scene ID is the network's video number, the only one all three print.
//     Only Meiden van Holland has public scene pages; the other two link their
//     cards to the join page, so those scenes come from the card alone.
//
// Two network sites are intentionally not covered: ashleymore.nl redirects to
// the third-party f2f.com platform, and elisevanvlaanderen.com is a Wix site
// with no scrapeable video listing.
package bluedonkey

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// cmsKind selects the listing/detail parsing strategy for a site.
type cmsKind int

const (
	cmsKimHolland cmsKind = iota // kimholland.com custom CMS
	cmsGrid                      // card grid (Meiden van Holland et al.)
)

// SiteConfig describes one Blue Donkey Media site served by this package.
type SiteConfig struct {
	SiteID     string  // stable lowercase id, e.g. "kimholland"
	Domain     string  // bare domain, e.g. "kimholland.com"
	StudioName string  // display name, e.g. "Kim Holland"
	CMS        cmsKind // which CMS the site runs
	// ListPath is the listing path advertised to users of a grid site. Unused
	// for the Kim Holland CMS.
	ListPath string
	// ListURL is where a grid site's listing is served now.
	ListURL string
}

var sites = []SiteConfig{
	{SiteID: "kimholland", Domain: "kimholland.com", StudioName: "Kim Holland", CMS: cmsKimHolland},
	{SiteID: "meidenvanholland", Domain: "meidenvanholland.nl", StudioName: "Meiden van Holland", CMS: cmsGrid, ListPath: "/sexfilms", ListURL: "https://meidenvanholland.nl/sexfilms"},
	{SiteID: "vurigvlaanderen", Domain: "vurigvlaanderen.be", StudioName: "Vurig Vlaanderen", CMS: cmsGrid, ListPath: "/sexfilms", ListURL: "https://meidenvanholland.nl/vurigvlaanderen"},
	{SiteID: "secretcircle", Domain: "secretcircle.com", StudioName: "Secret Circle", CMS: cmsGrid, ListPath: "/seksfilms", ListURL: "https://secretcircle.com/"},
}

func init() {
	for _, cfg := range sites {
		scraper.Register(New(cfg))
	}
}

// newFor builds the registered scraper for a given site id. Used by tests.
func newFor(siteID string) *Scraper {
	for _, cfg := range sites {
		if cfg.SiteID == siteID {
			return New(cfg)
		}
	}
	return nil
}

// Scraper implements scraper.StudioScraper for a single Blue Donkey site.
type Scraper struct {
	cfg     SiteConfig
	Client  *http.Client
	base    string
	listURL string
	matchRe *regexp.Regexp
}

var _ scraper.StudioScraper = (*Scraper)(nil)

// New constructs a Scraper for the given site config.
func New(cfg SiteConfig) *Scraper {
	escaped := regexp.QuoteMeta(cfg.Domain)
	base := "https://www." + cfg.Domain
	// vurigvlaanderen.be and meidenvanholland.nl serve from the bare host.
	if cfg.CMS == cmsGrid {
		base = "https://" + cfg.Domain
	}
	return &Scraper{
		cfg:     cfg,
		Client:  httpx.NewClient(30 * time.Second),
		base:    base,
		listURL: cfg.ListURL,
		matchRe: regexp.MustCompile(`^https?://(?:www\.)?` + escaped + `(?:/|$)`),
	}
}

func (s *Scraper) ID() string { return s.cfg.SiteID }

func (s *Scraper) Patterns() []string {
	if s.cfg.CMS == cmsKimHolland {
		return []string{
			s.cfg.Domain + "/videos",
			s.cfg.Domain + "/video/{id}",
		}
	}
	return []string{
		s.cfg.Domain + s.cfg.ListPath,
		s.cfg.Domain + s.cfg.ListPath + "/{slug}",
	}
}

func (s *Scraper) MatchesURL(u string) bool { return s.matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, _ string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, opts, out)
	return out, nil
}

func (s *Scraper) run(ctx context.Context, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)
	if s.cfg.CMS == cmsKimHolland {
		s.runKimHolland(ctx, opts, out)
		return
	}
	s.runGrid(ctx, opts, out)
}

// listItem is a parsed listing card before detail enrichment.
type listItem struct {
	id         string
	url        string
	title      string
	thumbnail  string
	preview    string
	duration   int
	performers []string
	tags       []string
	desc       string
	date       time.Time
	badDate    string
	noPage     bool // the card is all the site publishes
}

func (s *Scraper) toScene(it listItem, now time.Time) models.Scene {
	return models.Scene{
		ID:          it.id,
		SiteID:      s.cfg.SiteID,
		StudioURL:   s.base,
		Studio:      s.cfg.StudioName,
		Title:       it.title,
		URL:         it.url,
		Thumbnail:   it.thumbnail,
		Preview:     it.preview,
		Description: it.desc,
		Duration:    it.duration,
		Performers:  it.performers,
		Tags:        it.tags,
		Date:        it.date,
		ScrapedAt:   now,
	}
}

func (s *Scraper) fetchPage(ctx context.Context, pageURL string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{
		URL:     pageURL,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

// fetchDetails enriches each listing item from its detail page using a worker
// pool, preserving order so KnownIDs early-stop works. A failed fetch keeps the
// listing data already collected and is returned by item ID.
func (s *Scraper) fetchDetails(ctx context.Context, items []listItem, opts scraper.ListOpts, enrich func(body []byte, it *listItem) error) map[string]error {
	workers := opts.Workers
	if workers <= 0 {
		workers = 4
	}
	scraper.Debugf(1, "%s: fetching %d details with %d workers", s.cfg.SiteID, len(items), workers)

	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		failed = map[string]error{}
	)
	sem := make(chan struct{}, workers)
	for i := range items {
		if ctx.Err() != nil {
			break
		}
		if items[i].noPage || opts.Known(s.cfg.SiteID, items[i].id) {
			continue // skip detail fetch; Paginate will stop on this ID
		}
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if !scraper.Pace(ctx, opts.Delay) {
				return
			}
			body, err := s.fetchPage(ctx, items[idx].url)
			if err == nil {
				err = enrich(body, &items[idx])
			}
			if err != nil {
				scraper.Debugf(1, "%s: detail %s failed: %v (keeping listing data)", s.cfg.SiteID, items[idx].id, err)
				if ctx.Err() == nil {
					mu.Lock()
					failed[items[idx].id] = err
					mu.Unlock()
				}
			}
		}(i)
	}
	wg.Wait()
	return failed
}

// buildScenes turns enriched items into scenes. A scene whose detail failed
// keeps its listing data, marked through DetailErrors; one with no title is
// not worth storing, so only the error is sent.
func (s *Scraper) buildScenes(ctx context.Context, out chan<- scraper.SceneResult, items []listItem, failed map[string]error, now time.Time) ([]models.Scene, map[string]error) {
	scenes := make([]models.Scene, 0, len(items))
	var detailErrs map[string]error
	for _, it := range items {
		if err := failed[it.id]; err != nil {
			err = fmt.Errorf("%s: %w", it.url, err)
			if it.title == "" {
				select {
				case out <- scraper.Error(err):
				case <-ctx.Done():
				}
				continue
			}
			if detailErrs == nil {
				detailErrs = map[string]error{}
			}
			detailErrs[it.id] = err
		}
		scenes = append(scenes, s.toScene(it, now))
	}
	return scenes, detailErrs
}

func cleanText(s string) string {
	return strings.TrimSpace(html.UnescapeString(s))
}

// deslug turns a URL slug ("daphne-laat") into a display name ("Daphne Laat").
func deslug(slug string) string {
	parts := strings.Split(slug, "-")
	for i, p := range parts {
		if p == "" {
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, " ")
}

// ---- Kim Holland CMS ----

var (
	khCardRe  = lazyre.New(`(?s)<div class="archive-scene">.*?</a>`)
	khLinkRe  = lazyre.New(`<a href="/video/(\d+)"`)
	khThumbRe = lazyre.New(`<img[^>]*class="tile__img"[^>]*src="([^"]+)"[^>]*alt="([^"]*)"`)
	khTitleRe = lazyre.New(`(?s)<div class="tile__title">\s*(.*?)\s*</div>`)

	khDetailTitleRe = lazyre.New(`<span class="front-newest-item-info-title">\s*(.*?)\s*</span>`)
	khDetailDescRe  = lazyre.New(`(?s)<p[^>]*>(.*?)</p>`)
	khDetailThumbRe = lazyre.New(`<img[^>]*src="(/images/\d+/1920x1080\.jpg)"`)
)

func (s *Scraper) runKimHolland(ctx context.Context, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	now := time.Now().UTC()
	scraper.Paginate(ctx, opts, s.cfg.SiteID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		pageURL := s.base + "/videos"
		if page > 1 {
			pageURL = fmt.Sprintf("%s/videos?page=%d", s.base, page)
		}
		body, err := s.fetchPage(ctx, pageURL)
		if err != nil {
			return scraper.PageResult{}, err
		}
		items := s.parseKHListing(body)
		if len(items) == 0 {
			return scraper.PageResult{ExpectScenes: true}, nil
		}
		failed := s.fetchDetails(ctx, items, opts, parseKHDetail)
		scenes, detailErrs := s.buildScenes(ctx, out, items, failed, now)
		return scraper.PageResult{Scenes: scenes, DetailErrors: detailErrs}, nil
	})
}

func (s *Scraper) parseKHListing(body []byte) []listItem {
	cards := khCardRe.FindAll(body, -1)
	items := make([]listItem, 0, len(cards))
	seen := make(map[string]bool)
	for _, card := range cards {
		m := khLinkRe.FindSubmatch(card)
		if m == nil {
			continue
		}
		id := string(m[1])
		if seen[id] {
			continue
		}
		seen[id] = true
		it := listItem{id: id, url: s.base + "/video/" + id}
		if mt := khTitleRe.FindSubmatch(card); mt != nil {
			it.title = cleanText(string(mt[1]))
		}
		if mh := khThumbRe.FindSubmatch(card); mh != nil {
			it.thumbnail = s.absURL(string(mh[1]))
			if it.title == "" {
				it.title = cleanText(string(mh[2]))
			}
		}
		items = append(items, it)
	}
	return items
}

func parseKHDetail(body []byte, it *listItem) error {
	if m := khDetailTitleRe.FindSubmatch(body); m != nil {
		if t := cleanText(string(m[1])); t != "" {
			it.title = t
		}
	}
	if m := khDetailDescRe.FindSubmatch(body); m != nil {
		it.desc = cleanText(string(m[1]))
	}
	if m := khDetailThumbRe.FindSubmatch(body); m != nil {
		it.thumbnail = string(m[1]) // higher-res poster, made absolute below
	}
	return nil
}

// absURL resolves a site-relative path against the scraper base.
func (s *Scraper) absURL(p string) string {
	if p == "" || strings.HasPrefix(p, "http") {
		return p
	}
	return s.base + p
}

// ---- card grid ----

var (
	gridCardRe  = lazyre.New(`(?s)<a class="(?:mvh-vcard|sc-card)" href="([^"]+)"[^>]*>(.*?)</a>`)
	gridJoinRe  = lazyre.New(`/lid-worden\?v=(\d+)`)
	gridIDRe    = lazyre.New(`/static_01/\d+/(\d+)/`)
	gridThumbRe = lazyre.New(`<img\b[^>]*\bsrc="(https://[^"]+)"`)
	gridClipRe  = lazyre.New(`<video\b[^>]*\bdata-src="(https://[^"]+)"`)
	gridTitleRe = lazyre.New(`card__title">([^<]*)<`)
	gridDurRe   = lazyre.New(`card__dur">(?:<span>)?\s*(\d+)\s*min`)
	gridDateRe  = lazyre.New(`card__date">([^<]*)<`)
	gridPagerRe = lazyre.New(`href="[^"]*/pagina/(\d+)"`)

	gridDescRe  = lazyre.New(`(?s)<p class="mvh-vdesc[^>]*>(.*?)</p>`)
	gridLinksRe = lazyre.New(`(?s)<p class="mvh-vdetail__tags[^>]*>(.*?)</p>`)
	gridModelRe = lazyre.New(`href="/modellen/([a-z0-9-]+)"`)
	gridGenreRe = lazyre.New(`href="/genres/([a-z0-9-]+)"`)
)

func (s *Scraper) runGrid(ctx context.Context, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	now := time.Now().UTC()
	maxPage := 1
	scraper.Paginate(ctx, opts, s.cfg.SiteID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		pageURL := s.listURL
		if page > 1 {
			pageURL = fmt.Sprintf("%s/pagina/%d", s.listURL, page)
		}
		body, err := s.fetchPage(ctx, pageURL)
		if err != nil {
			return scraper.PageResult{}, err
		}
		for _, m := range gridPagerRe.FindAllSubmatch(body, -1) {
			maxPage = max(maxPage, atoiSafe(string(m[1])))
		}
		items, raw, noID := s.parseGrid(body)
		if noID > 0 {
			err := scraper.ParseError(pageURL, fmt.Errorf("%d of %d cards without a video number", noID, raw))
			if len(items) == 0 {
				return scraper.PageResult{}, err
			}
			select {
			case out <- scraper.Error(err):
			case <-ctx.Done():
			}
		}
		for _, it := range items {
			if it.badDate != "" && !opts.Known(s.cfg.SiteID, it.id) {
				select {
				case out <- scraper.Error(scraper.NonFatal(scraper.ParseError(it.url, fmt.Errorf("unreadable date %q", it.badDate)))):
				case <-ctx.Done():
				}
			}
		}
		failed := s.fetchDetails(ctx, items, opts, parseGridDetail)
		scenes, detailErrs := s.buildScenes(ctx, out, items, failed, now)
		return scraper.PageResult{
			Scenes:       scenes,
			DetailErrors: detailErrs,
			Total:        maxPage * raw,
			Done:         page >= maxPage,
			Continue:     page > 1 && raw > 0,
			ExpectScenes: true,
		}, nil
	})
}

// parseGrid returns the page's scenes, how many cards it held, and how many of
// those had no video number. Meiden van Holland's grid mixes in films of the
// separate HollandschePassie label (/passie/…); they count as cards only.
func (s *Scraper) parseGrid(body []byte) (items []listItem, raw, noID int) {
	seen := map[string]bool{}
	for _, m := range gridCardRe.FindAllSubmatch(body, -1) {
		raw++
		href, card := cleanText(string(m[1])), m[2]
		if strings.HasPrefix(href, "/passie/") {
			continue
		}
		it := listItem{url: s.gridURL(href)}
		if j := gridJoinRe.FindStringSubmatch(href); j != nil {
			it.id, it.noPage = j[1], true
		} else if n := gridIDRe.FindSubmatch(card); n != nil {
			it.id = string(n[1])
		} else {
			noID++
			continue
		}
		if seen[it.id] {
			continue
		}
		seen[it.id] = true
		if t := gridTitleRe.FindSubmatch(card); t != nil {
			it.title = cleanText(string(t[1]))
		}
		if t := gridThumbRe.FindSubmatch(card); t != nil {
			it.thumbnail = cleanText(string(t[1]))
		}
		if c := gridClipRe.FindSubmatch(card); c != nil {
			it.preview = cleanText(string(c[1]))
		}
		if d := gridDurRe.FindSubmatch(card); d != nil {
			it.duration = atoiSafe(string(d[1])) * 60
		}
		if d := gridDateRe.FindSubmatch(card); d != nil {
			text := cleanText(string(d[1]))
			if t, err := time.Parse("02.01.2006", text); err == nil {
				it.date = t
			} else if strings.ContainsAny(text, "0123456789") {
				it.badDate = text
			}
		}
		items = append(items, it)
	}
	return items, raw, noID
}

// gridURL resolves a card's site-relative link against the listing's host.
func (s *Scraper) gridURL(href string) string {
	base, err := url.Parse(s.listURL)
	if err != nil {
		return href
	}
	u, err := base.Parse(href)
	if err != nil {
		return href
	}
	return u.String()
}

func parseGridDetail(body []byte, it *listItem) error {
	links := gridLinksRe.FindAll(body, -1)
	desc := gridDescRe.FindSubmatch(body)
	if len(links) == 0 && desc == nil {
		return scraper.ParseError(it.url, errors.New("no scene details on the page"))
	}
	if desc != nil {
		it.desc = cleanText(string(desc[1]))
	}
	block := bytes.Join(links, nil)
	it.performers = dedupSlugNames(gridModelRe.FindAllSubmatch(block, -1))
	it.tags = dedupSlugNames(gridGenreRe.FindAllSubmatch(block, -1))
	return nil
}

// dedupSlugNames converts /modellen/{slug} or /genres/{slug} matches into
// de-duplicated display names derived from the slug.
func dedupSlugNames(matches [][][]byte) []string {
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	for _, m := range matches {
		slug := string(m[1])
		if seen[slug] {
			continue
		}
		seen[slug] = true
		out = append(out, deslug(slug))
	}
	return out
}

func atoiSafe(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}
