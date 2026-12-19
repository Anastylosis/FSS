package julesjordanutil

import (
	"context"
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
	"github.com/Anastylosis/FSS/scraper"
)

// RecommendedDelay is the minimum delay between page fetches at which
// Jules Jordan Network's NATS infrastructure does not rate-limit. It is
// **not** silently enforced — the operator's `opts.Delay` is always
// honoured — but `WarnDelayBelow` will surface a one-shot stderr
// warning when the configured delay is lower.
const RecommendedDelay = 500 * time.Millisecond

// maxListingPages bounds the scene and DVD listing walks. The largest site on
// the network is a few thousand scenes at ~24 per page; this is a backstop
// against a pager that clamps past-the-end instead of ending.
const maxListingPages = 500

const defaultWorkers = 4

type TemplateType int

const (
	TemplateJJ      TemplateType = iota // julesjordan.com — new theme
	TemplateClassic                     // manuelferrara.com, girlgirl.com, spermswallowers.com
	TemplateModern                      // theassfactory.com
)

type SiteConfig struct {
	SiteID     string
	Domain     string
	StudioName string
	Template   TemplateType
	// BasePath is the URL path prefix under which the tour lives. Most Jules
	// Jordan Network sites serve the tour from "/trial" (the default when this
	// is empty). Sister-template sites that serve it from the document root
	// (e.g. swallowsalon.com) set BasePath to "/".
	BasePath string
}

type Scraper struct {
	client     *http.Client
	base       string
	pathPrefix string
	cfg        SiteConfig
}

func New(cfg SiteConfig) *Scraper {
	prefix := cfg.BasePath
	if prefix == "" {
		prefix = "/trial"
	}
	// "/" means the tour lives at the document root — collapse it to "" so the
	// path joins below don't produce a double slash.
	prefix = strings.TrimSuffix(prefix, "/")
	return &Scraper{
		client:     httpx.NewClient(30 * time.Second),
		base:       "https://www." + cfg.Domain + prefix,
		pathPrefix: prefix,
		cfg:        cfg,
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string { return s.cfg.SiteID }

func (s *Scraper) Patterns() []string {
	d := s.cfg.Domain + s.pathPrefix
	return []string{
		d + "/",
		d + "/categories/movies.html",
		d + "/categories/movies_{page}_d.html",
		d + "/categories/{slug}.html",
		d + "/models/{slug}.html",
		d + "/dvds/dvds.html",
	}
}

func (s *Scraper) MatchesURL(u string) bool {
	return scraper.HostMatches(u, s.cfg.Domain)
}

type workItem struct {
	url        string
	slug       string
	title      string
	performers []string
	date       time.Time
	thumb      string
	series     string
}

type dvdEntry struct {
	url  string
	name string
}

type detailData struct {
	title       string
	description string
	tags        []string
	performers  []string
	date        time.Time
	series      string
}

// --- runner ---

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	scraper.WarnDelayBelow(s.cfg.SiteID, opts.Delay, RecommendedDelay)

	switch {
	case strings.Contains(studioURL, "/models/"):
		scraper.Debugf(1, "%s: detected model page", s.cfg.SiteID)
		s.crawl(ctx, studioURL, opts, out, "")
	case strings.Contains(studioURL, "/dvds/"):
		scraper.Debugf(1, "%s: detected DVD listing", s.cfg.SiteID)
		s.runDVDs(ctx, studioURL, opts, out)
	default:
		s.crawl(ctx, studioURL, opts, out, categoryName(studioURL))
	}
}

// --- listing pages ---

// crawl walks a category listing, or a model page when category is empty.
// The CMS clamps an out-of-range page back to the last real one; Crawl's
// repeat guard and maxListingPages end such a walk.
func (s *Scraper) crawl(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult, category string) {
	model := category == ""
	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[workItem]{
		SiteID:   s.cfg.SiteID,
		Workers:  defaultWorkers,
		MaxPages: maxListingPages,
		// The JJ and Modern pagers clamp; Classic ends on "Page N of M".
		ClampsPastEnd: s.cfg.Template != TemplateClassic,
		CardID:        func(it workItem) string { return it.slug },
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[workItem], error) {
			pageURL := studioURL
			if !model {
				pageURL = fmt.Sprintf("%s/categories/%s_%d_d.html", s.base, category, page)
			}
			body, err := s.fetchPage(ctx, pageURL)
			if err != nil {
				return scraper.CrawlPage[workItem]{}, err
			}
			items := s.parseListingCards(body)
			raw := s.rawCardCount(body)
			res := scraper.CrawlPage[workItem]{
				Cards: items,
				Raw:   raw,
				// The movies category is the whole catalogue; other categories may be empty.
				ExpectScenes: category == "movies",
			}
			if raw > 0 {
				maxPage := s.extractMaxPage(body)
				if page == 1 {
					// Estimate: the model page is one listing, a category is pages * cards.
					if model {
						res.Total = len(items)
					} else if maxPage > 0 {
						res.Total = maxPage * len(items)
					}
				}
				res.Done = model || (maxPage > 0 && page >= maxPage && s.cfg.Template == TemplateClassic)
			}
			return res, nil
		},
		Detail: func(ctx context.Context, it workItem) (models.Scene, error) {
			return s.fetchDetail(ctx, it, studioURL)
		},
	})
}

var categoryPathRe = lazyre.New(`/categories/([^/?#]+?)(?:_\d+_d)?\.html`)

// categoryName returns the category slug a studio URL points at, defaulting
// to the full "movies" catalogue.
func categoryName(studioURL string) string {
	if m := categoryPathRe.FindStringSubmatch(studioURL); m != nil {
		return m[1]
	}
	return "movies"
}

// --- DVD pages ---

// runDVDs walks the DVD listing. It does not use Crawl: a DVD reissues scenes
// from earlier discs, so a stored scene must not end the walk.
func (s *Scraper) runDVDs(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	workers := scraper.WorkerCount(opts, defaultWorkers)
	scraper.Debugf(1, "%s: fetching detail pages with %d workers", s.cfg.SiteID, workers)

	work := make(chan workItem)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range work {
				if !s.sendDetail(ctx, opts, studioURL, item, out) {
					return
				}
			}
		}()
	}

	s.enqueueDVDPages(ctx, opts, out, work)
	close(work)
	wg.Wait()
}

// sendDetail fetches one scene and sends it, reporting false once ctx ended.
func (s *Scraper) sendDetail(ctx context.Context, opts scraper.ListOpts, studioURL string, item workItem, out chan<- scraper.SceneResult) bool {
	if !scraper.Pace(ctx, opts.Delay) {
		return false
	}
	scene, err := s.safeDetail(ctx, item, studioURL)
	if ctx.Err() != nil {
		return false
	}
	res := scraper.Scene(scene)
	switch {
	case err != nil && scene.ID == "":
		res = scraper.Error(err)
	case err != nil:
		res = scraper.SceneWithoutDetail(scene, err)
	}
	select {
	case out <- res:
		return true
	case <-ctx.Done():
		return false
	}
}

// safeDetail keeps a panic in the parsers from killing a pool goroutine.
func (s *Scraper) safeDetail(ctx context.Context, item workItem, studioURL string) (scene models.Scene, err error) {
	defer func() {
		if r := recover(); r != nil {
			scene, err = s.withoutDetail(s.listingScene(item, studioURL)), fmt.Errorf("detail %s: panic: %v", item.slug, r)
		}
	}()
	return s.fetchDetail(ctx, item, studioURL)
}

func (s *Scraper) enqueueDVDPages(ctx context.Context, opts scraper.ListOpts, out chan<- scraper.SceneResult, work chan<- workItem) {
	delay := opts.Delay
	seen := map[string]bool{}
	seenDVDs := map[string]bool{}
	skipped := 0
	// The walk has several exits; report the skip once, wherever it ends.
	defer func() {
		if skipped == 0 || ctx.Err() != nil {
			return
		}
		scraper.Debugf(1, "%s: skipped %d already-stored DVD scene(s)", s.cfg.SiteID, skipped)
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
		}
	}()

	for page := 1; page <= maxListingPages; page++ {
		scraper.Debugf(1, "%s: fetching DVD page %d", s.cfg.SiteID, page)
		if ctx.Err() != nil {
			return
		}
		// The run's first request takes its slot without waiting.
		if page == 1 {
			if p := scraper.PacerFrom(ctx); p != nil && !p.Wait(ctx) {
				return
			}
		} else if !scraper.Pace(ctx, delay) {
			return
		}

		var pageURL string
		if page == 1 {
			pageURL = s.base + "/dvds/dvds.html"
		} else {
			pageURL = fmt.Sprintf("%s/dvds/dvds_page_%d.html?s=d", s.base, page)
		}

		body, err := s.fetchPage(ctx, pageURL)
		if err != nil {
			select {
			case out <- scraper.Error(fmt.Errorf("dvd page %d: %w", page, err)):
			case <-ctx.Done():
			}
			return
		}

		dvds := s.parseDVDListing(body)
		if len(dvds) == 0 {
			return
		}
		// The DVD pager clamps past-the-end back to a real page, so a page
		// listing no DVD the walk has not already visited ends it.
		fresh := 0
		for _, dvd := range dvds {
			if !seenDVDs[dvd.url] {
				seenDVDs[dvd.url] = true
				fresh++
			}
		}
		if fresh == 0 {
			scraper.Debugf(1, "%s: DVD page %d repeated DVDs already seen, stopping", s.cfg.SiteID, page)
			return
		}

		for _, dvd := range dvds {
			if ctx.Err() != nil {
				return
			}
			if !scraper.Pace(ctx, delay) {
				return
			}

			dvdURL := dvd.url
			if strings.HasPrefix(dvdURL, "/") {
				dvdURL = s.base + dvdURL
			}

			dvdBody, err := s.fetchPage(ctx, dvdURL)
			if err != nil {
				select {
				case out <- scraper.Error(fmt.Errorf("dvd %s: %w", dvd.name, err)):
				case <-ctx.Done():
				}
				continue
			}

			for _, rawURL := range extractDVDSceneURLs(dvdBody) {
				sceneURL := rawURL
				if strings.HasPrefix(sceneURL, "/") {
					sceneURL = s.base + sceneURL
				}
				sm := slugRe.FindStringSubmatch(sceneURL)
				if sm == nil {
					continue
				}
				slug := sm[1]

				if seen[slug] {
					continue
				}
				seen[slug] = true

				if opts.Known(s.cfg.SiteID, slug) {
					skipped++
					continue
				}

				select {
				case work <- workItem{url: sceneURL, slug: slug, series: dvd.name}:
				case <-ctx.Done():
					return
				}
			}
		}
	}
}

// --- shared regexes ---

var (
	sceneURLRe  = lazyre.New(`href="([^"]*scenes/[^"]*_vids\.html)"`)
	slugRe      = lazyre.New(`/scenes/([^/]+?)_vids\.html`)
	performerRe = lazyre.New(`href="[^"]*models/[^"]*">([^<]+)</a>`)
	thumbRe     = lazyre.New(`<img[^>]*id="set-target-\d+"[^>]*src(?:0_1x)?="([^"]+)"`)
)

// --- template dispatch ---

func (s *Scraper) parseListingCards(body []byte) []workItem {
	switch s.cfg.Template {
	case TemplateClassic:
		return parseListingClassic(body, s.base)
	case TemplateModern:
		return parseListingModern(body, s.base)
	default:
		return parseListingJJ(body, s.base)
	}
}

func (s *Scraper) parseDetail(body []byte) detailData {
	switch s.cfg.Template {
	case TemplateClassic:
		return parseDetailClassic(body)
	case TemplateModern:
		return parseDetailModern(body)
	default:
		return parseDetailJJ(body)
	}
}

func (s *Scraper) extractMaxPage(body []byte) int {
	switch s.cfg.Template {
	case TemplateClassic:
		return extractMaxPageClassic(body)
	case TemplateModern:
		return 0
	default:
		return extractMaxPageJJ(body)
	}
}

func (s *Scraper) parseDVDListing(body []byte) []dvdEntry {
	switch s.cfg.Template {
	case TemplateClassic, TemplateModern:
		return parseDVDListingGeneric(body)
	default:
		return parseDVDListingJJ(body)
	}
}

// absoluteURL resolves a host-relative path against the site origin.
func (s *Scraper) absoluteURL(p string) string {
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") {
		return p
	}
	u, err := url.Parse(s.base)
	if err != nil {
		return p
	}
	return u.Scheme + "://" + u.Host + p
}

// --- fetchDetail ---

// listingScene is the scene a card gives without its detail page.
func (s *Scraper) listingScene(item workItem, studioURL string) models.Scene {
	return models.Scene{
		ID:         item.slug,
		SiteID:     s.cfg.SiteID,
		StudioURL:  studioURL,
		URL:        item.url,
		Title:      item.title,
		Date:       item.date,
		Performers: item.performers,
		Thumbnail:  s.absoluteURL(item.thumb),
		Studio:     s.cfg.StudioName,
		Series:     item.series,
		ScrapedAt:  time.Now().UTC(),
	}
}

// withoutDetail is the scene kept when the detail page fails: the listing's,
// or nothing when the listing gave no title (the DVD walk), so only the error
// is sent.
func (s *Scraper) withoutDetail(scene models.Scene) models.Scene {
	if scene.Title == "" {
		return models.Scene{}
	}
	return scene
}

// fetchDetail returns the listing scene with the error when the page fails.
func (s *Scraper) fetchDetail(ctx context.Context, item workItem, studioURL string) (models.Scene, error) {
	scene := s.listingScene(item, studioURL)

	body, err := s.fetchPage(ctx, item.url)
	if err != nil {
		return s.withoutDetail(scene), fmt.Errorf("detail %s: %w", item.slug, err)
	}

	detail := s.parseDetail(body)
	if detail.title != "" {
		scene.Title = detail.title
	}
	scene.Description = detail.description
	scene.Tags = detail.tags
	if len(detail.performers) > 0 {
		scene.Performers = detail.performers
	}
	if !detail.date.IsZero() {
		scene.Date = detail.date
	}
	if detail.series != "" {
		scene.Series = detail.series
	}

	return scene, nil
}

// rawCardCount is how many cards the page holds before parsing drops any.
func (s *Scraper) rawCardCount(body []byte) int {
	switch s.cfg.Template {
	case TemplateClassic:
		return len(classicCardRe.FindAllIndex(body, -1))
	case TemplateModern:
		return len(modernCardRe.FindAllIndex(body, -1))
	default:
		return len(jjCardRe.FindAllIndex(body, -1))
	}
}

// ========== JJ Template ==========

var (
	jjCardRe    = lazyre.New(`class="jj-content-card"`)
	jjTitleRe   = lazyre.New(`class="jj-card-title"[^>]*>([^<]+)<`)
	jjDateRe    = lazyre.New(`class="jj-card-date"[^>]*>Released:\s*([^<]+)<`)
	jjThumbRe   = lazyre.New(`class="jj-thumb-img[^"]*"[^>]*src="([^"]+)"`)
	jjMaxPageRe = lazyre.New(`movies_(\d+)_d\.html`)
)

func parseListingJJ(body []byte, base string) []workItem {
	page := string(body)
	locs := jjCardRe.FindAllStringIndex(page, -1)
	items := make([]workItem, 0, len(locs))

	for i, loc := range locs {
		start := loc[0]
		end := len(page)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		block := page[start:end]

		urlMatch := sceneURLRe.FindStringSubmatch(block)
		if urlMatch == nil {
			continue
		}
		sceneURL := urlMatch[1]
		if strings.HasPrefix(sceneURL, "/") {
			sceneURL = base + sceneURL
		}
		sm := slugRe.FindStringSubmatch(sceneURL)
		if sm == nil {
			continue
		}

		item := workItem{url: sceneURL, slug: sm[1]}

		if m := jjTitleRe.FindStringSubmatch(block); m != nil {
			item.title = strings.TrimSpace(html.UnescapeString(m[1]))
		}
		for _, m := range performerRe.FindAllStringSubmatch(block, -1) {
			name := strings.TrimSpace(html.UnescapeString(m[1]))
			if name != "" {
				item.performers = append(item.performers, name)
			}
		}
		if m := jjDateRe.FindStringSubmatch(block); m != nil {
			if t, err := time.Parse("January 2, 2006", strings.TrimSpace(m[1])); err == nil {
				item.date = t.UTC()
			}
		}
		if m := jjThumbRe.FindStringSubmatch(block); m != nil {
			item.thumb = m[1]
		}

		items = append(items, item)
	}
	return items
}

func extractMaxPageJJ(body []byte) int {
	var maxPage int
	for _, m := range jjMaxPageRe.FindAllSubmatch(body, -1) {
		if n, _ := strconv.Atoi(string(m[1])); n > maxPage {
			maxPage = n
		}
	}
	return maxPage
}

var (
	jjDetailTitleRe   = lazyre.New(`class="scene-title"[^>]*>([^<]+)<`)
	jjDetailDescRe    = lazyre.New(`(?s)class="scene-desc"[^>]*>(.*?)</div>`)
	jjCatTagRe        = lazyre.New(`class="cat-tag"[^>]*>([^<]+)</a>`)
	jjStarringBlockRe = lazyre.New(`(?s)"lbl">Starring</div>\s*<div class="val"[^>]*>(.*?)</div>`)
	jjDetailDateRe    = lazyre.New(`(?s)"lbl">Released</div>\s*<div class="val"[^>]*>([^<]+)<`)
)

func parseDetailJJ(body []byte) detailData {
	var d detailData
	page := string(body)

	if m := jjDetailTitleRe.FindStringSubmatch(page); m != nil {
		d.title = strings.TrimSpace(html.UnescapeString(m[1]))
	}
	if m := jjDetailDescRe.FindStringSubmatch(page); m != nil {
		d.description = strings.TrimSpace(html.UnescapeString(tagStripRe.ReplaceAllString(m[1], "")))
	}
	for _, m := range jjCatTagRe.FindAllStringSubmatch(page, -1) {
		tag := strings.TrimSpace(html.UnescapeString(m[1]))
		if tag != "" {
			d.tags = append(d.tags, tag)
		}
	}
	if m := jjStarringBlockRe.FindStringSubmatch(page); m != nil {
		for _, pm := range performerRe.FindAllStringSubmatch(m[1], -1) {
			name := strings.TrimSpace(html.UnescapeString(pm[1]))
			if name != "" {
				d.performers = append(d.performers, name)
			}
		}
	}
	if m := jjDetailDateRe.FindStringSubmatch(page); m != nil {
		if t, err := time.Parse("January 2, 2006", strings.TrimSpace(m[1])); err == nil {
			d.date = t.UTC()
		}
	}
	return d
}

// ========== Classic Template (manuelferrara, girlgirl, spermswallowers) ==========

var (
	classicCardRe    = lazyre.New(`class="update_details"`)
	classicTitleRe   = lazyre.New(`(?s)<a[^>]*href="[^"]*scenes/[^"]*_vids\.html"[^>]*>\s*([^<]+?)\s*</a>`)
	classicDateRe    = lazyre.New(`class="[^"]*update_date[^"]*"[^>]*>[^<]*?(\d{2}/\d{2}/\d{4})`)
	classicMaxPageRe = lazyre.New(`Page \d+ of (\d+)`)
	// classicPagerRe is the listing's own pager, which a widget's "Page 1 of 1"
	// elsewhere on the page must not shadow.
	classicPagerRe = lazyre.New(`class="page_totals"[^>]*>\s*Page \d+ of (\d+)`)
)

func parseListingClassic(body []byte, base string) []workItem {
	page := string(body)
	locs := classicCardRe.FindAllStringIndex(page, -1)
	items := make([]workItem, 0, len(locs))

	for i, loc := range locs {
		start := loc[0]
		end := len(page)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		block := page[start:end]

		urlMatch := sceneURLRe.FindStringSubmatch(block)
		if urlMatch == nil {
			continue
		}
		sceneURL := urlMatch[1]
		if strings.HasPrefix(sceneURL, "/") {
			sceneURL = base + sceneURL
		}
		sm := slugRe.FindStringSubmatch(sceneURL)
		if sm == nil {
			continue
		}

		item := workItem{url: sceneURL, slug: sm[1]}

		if m := classicTitleRe.FindStringSubmatch(block); m != nil {
			item.title = strings.TrimSpace(html.UnescapeString(m[1]))
		}
		for _, m := range performerRe.FindAllStringSubmatch(block, -1) {
			name := strings.TrimSpace(html.UnescapeString(m[1]))
			if name != "" {
				item.performers = append(item.performers, name)
			}
		}
		if m := classicDateRe.FindStringSubmatch(block); m != nil {
			if t, err := time.Parse("01/02/2006", m[1]); err == nil {
				item.date = t.UTC()
			}
		}
		if m := thumbRe.FindStringSubmatch(block); m != nil {
			item.thumb = m[1]
		}

		items = append(items, item)
	}
	return items
}

func extractMaxPageClassic(body []byte) int {
	m := classicPagerRe.FindSubmatch(body)
	if m == nil {
		// The pager sits below the cards, so the last match is the listing's.
		all := classicMaxPageRe.FindAllSubmatch(body, -1)
		if len(all) == 0 {
			return 0
		}
		m = all[len(all)-1]
	}
	n, _ := strconv.Atoi(string(m[1]))
	return n
}

var (
	classicDetailTitleRe = lazyre.New(`(?s)class="title_bar_hilite"[^>]*>(.*?)</span>`)
	classicDetailDescRe  = lazyre.New(`(?s)class="update_description"[^>]*>(.*?)</span>`)
	classicTagRe         = lazyre.New(`<a[^>]*href="[^"]*categories/[^"]*"[^>]*>([^<]+)</a>`)
	classicSeriesRe      = lazyre.New(`(?s)class="update_dvds"[^>]*>.*?<a[^>]*>([^<]+)</a>`)
	modelsBlockRe        = lazyre.New(`(?s)<span class="update_models">(.*?)</span>`)
	tagStripRe           = lazyre.New(`<[^>]+>`)
)

func parseDetailClassic(body []byte) detailData {
	var d detailData
	page := string(body)

	if m := classicDetailTitleRe.FindStringSubmatch(page); m != nil {
		raw := tagStripRe.ReplaceAllString(m[1], "")
		d.title = strings.TrimSpace(html.UnescapeString(raw))
	}
	if m := classicDetailDescRe.FindStringSubmatch(page); m != nil {
		d.description = strings.TrimSpace(html.UnescapeString(tagStripRe.ReplaceAllString(m[1], "")))
	}
	for _, m := range classicTagRe.FindAllStringSubmatch(page, -1) {
		tag := strings.TrimSpace(html.UnescapeString(m[1]))
		if tag != "" {
			d.tags = append(d.tags, tag)
		}
	}
	d.performers = extractScopedPerformers(page)
	if m := classicDateRe.FindStringSubmatch(page); m != nil {
		if t, err := time.Parse("01/02/2006", m[1]); err == nil {
			d.date = t.UTC()
		}
	}
	if m := classicSeriesRe.FindStringSubmatch(page); m != nil {
		d.series = strings.TrimSpace(html.UnescapeString(m[1]))
	}
	return d
}

// ========== Modern Template (theassfactory) ==========

var (
	modernCardRe        = lazyre.New(`class="grid-item"`)
	modernImgAltRe      = lazyre.New(`<img[^>]*id="set-target-\d+"[^>]*alt="([^"]+)"`)
	modernDetailTitleRe = lazyre.New(`class="movie_title"[^>]*>([^<]+)<`)
	modernDescRe        = lazyre.New(`(?s)>Description:</span>\s*(.*?)</div>`)
	modernDateRe        = lazyre.New(`>Date:</span>\s*(\d{4}-\d{2}-\d{2})`)
)

func parseListingModern(body []byte, base string) []workItem {
	page := string(body)
	locs := modernCardRe.FindAllStringIndex(page, -1)
	items := make([]workItem, 0, len(locs))

	for i, loc := range locs {
		start := loc[0]
		end := len(page)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		block := page[start:end]

		urlMatch := sceneURLRe.FindStringSubmatch(block)
		if urlMatch == nil {
			continue
		}
		sceneURL := urlMatch[1]
		if strings.HasPrefix(sceneURL, "/") {
			sceneURL = base + sceneURL
		}
		sm := slugRe.FindStringSubmatch(sceneURL)
		if sm == nil {
			continue
		}

		item := workItem{url: sceneURL, slug: sm[1]}

		if m := modernImgAltRe.FindStringSubmatch(block); m != nil {
			item.title = strings.TrimSpace(html.UnescapeString(m[1]))
		}
		for _, m := range performerRe.FindAllStringSubmatch(block, -1) {
			name := strings.TrimSpace(html.UnescapeString(m[1]))
			if name != "" {
				item.performers = append(item.performers, name)
			}
		}
		if m := thumbRe.FindStringSubmatch(block); m != nil {
			item.thumb = m[1]
		}

		items = append(items, item)
	}
	return items
}

func parseDetailModern(body []byte) detailData {
	var d detailData
	page := string(body)

	if m := modernDetailTitleRe.FindStringSubmatch(page); m != nil {
		d.title = strings.TrimSpace(html.UnescapeString(m[1]))
	}
	if m := modernDescRe.FindStringSubmatch(page); m != nil {
		d.description = strings.TrimSpace(html.UnescapeString(tagStripRe.ReplaceAllString(m[1], "")))
	}
	for _, m := range classicTagRe.FindAllStringSubmatch(page, -1) {
		tag := strings.TrimSpace(html.UnescapeString(m[1]))
		if tag != "" {
			d.tags = append(d.tags, tag)
		}
	}
	d.performers = extractScopedPerformers(page)
	if m := modernDateRe.FindStringSubmatch(page); m != nil {
		if t, err := time.Parse("2006-01-02", m[1]); err == nil {
			d.date = t.UTC()
		}
	}
	return d
}

// ========== DVD Parsing ==========

var jjDVDRe = lazyre.New(`(?s)<a href="([^"]*)"[^>]*class="dvd-listing-card"[^>]*>.*?class="dvd-listing-name"[^>]*>([^<]+)<`)

func parseDVDListingJJ(body []byte) []dvdEntry {
	var entries []dvdEntry
	for _, m := range jjDVDRe.FindAllStringSubmatch(string(body), -1) {
		entries = append(entries, dvdEntry{
			url:  m[1],
			name: strings.TrimSpace(html.UnescapeString(m[2])),
		})
	}
	return entries
}

var genericDVDRe = lazyre.New(`<a[^>]*href="([^"]*dvds/[^"]+\.html)"[^>]*>([^<]+)</a>`)

func parseDVDListingGeneric(body []byte) []dvdEntry {
	var entries []dvdEntry
	for _, m := range genericDVDRe.FindAllStringSubmatch(string(body), -1) {
		name := strings.TrimSpace(html.UnescapeString(m[2]))
		if name != "" {
			entries = append(entries, dvdEntry{url: m[1], name: name})
		}
	}
	return entries
}

func extractScopedPerformers(page string) []string {
	m := modelsBlockRe.FindStringSubmatch(page)
	if m == nil {
		return nil
	}
	var performers []string
	for _, pm := range performerRe.FindAllStringSubmatch(m[1], -1) {
		name := strings.TrimSpace(html.UnescapeString(pm[1]))
		if name != "" {
			performers = append(performers, name)
		}
	}
	return performers
}

func extractDVDSceneURLs(body []byte) []string {
	seen := map[string]bool{}
	var urls []string
	for _, m := range sceneURLRe.FindAllSubmatch(body, -1) {
		u := string(m[1])
		if !seen[u] {
			seen[u] = true
			urls = append(urls, u)
		}
	}
	return urls
}

// --- HTTP ---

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
