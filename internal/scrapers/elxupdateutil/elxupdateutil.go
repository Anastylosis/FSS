// Package elxupdateutil scrapes sites running the Elevated X tour theme whose
// listing cards are `<div class="updateItem">` blocks:
//
//	<div class="updateItem">
//	  <a href="…/updates/PAWG-Poses-for-Prick.html">
//	    <img class="stdimage " src="content/256pawg/1.jpg" src0_4x="content/256pawg/1-4x.jpg" />
//	  </a>
//	  <div class="updateDetails">
//	    <h4><a href="…">PAWG Poses for Prick</a></h4>
//	    <p><span class="tour_update_models"><a href="…">Scarlett Shadows</a></span>
//	       <span>08/28/2026</span></p>
//	  </div>
//	</div>
//
// The detail page adds the description (`latest_update_description`), the tag
// list (`update_tags`) and a trailer mp4 loaded through `tload('…')`.
//
// Sites differ in two ways only, both config: the path prefix the tour is
// mounted under (`/tour` on PervyPass, none on Broken Latina Whores) and the
// slug of the catalogue-wide listing (`movies` vs `updates`).
//
// **Past its last page the tour clamps and then repeats forever** — page 12 of
// pawged's 11-page catalogue returns eight cards and pages 13, 14, … return
// the same eight. The pager is no help either: page 1 advertises 11 pages and
// page 12 advertises 13, a sliding window. So the walk ends when a page
// repeats the previous one, not on a page count.
//
// Some tours (ModelPages) also serve model pages in another card shape; see
// docs/scrapers.md, Melanie Hicks XXX.
package elxupdateutil

import (
	"context"
	"errors"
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

// SiteConfig describes one site served by this template.
type SiteConfig struct {
	SiteID     string
	Domain     string
	StudioName string
	// Aliases are extra domains that redirect to Domain. Requests still go to
	// Domain; these only widen URL matching.
	Aliases []string
	// TourPrefix is the path the tour is mounted under, with a leading slash
	// and no trailing one ("/tour"). Empty means the site root.
	TourPrefix string
	// ListSlug is the catalogue-wide listing's category slug. Empty means
	// "movies"; Broken Latina Whores calls it "updates".
	ListSlug string
	// BareHost serves the site from the apex rather than www.
	BareHost bool
	// UpdatesPaging selects the other pagination shape this template ships
	// with: `/updates/page_{N}.html` instead of
	// `/categories/{slug}_{N}_d.html`. The cards are identical.
	UpdatesPaging bool
	// ListingOnly is for tours whose card links all point at the join page,
	// so there is no detail page to fetch. Scenes come from the card alone
	// and link to the listing page they appeared on.
	ListingOnly bool
	// ModelPages accepts `/models/{slug}.html`: the model's sets, card shape
	// `model_update_block`, paginated as `sets.php?id={id}&page={N}` with the
	// id read from the first page's pager. Photo sets are dropped.
	ModelPages bool
}

func (c SiteConfig) listSlug() string {
	if c.ListSlug == "" {
		return "movies"
	}
	return c.ListSlug
}

type Scraper struct {
	cfg     SiteConfig
	client  *http.Client
	base    string
	matchRe *regexp.Regexp
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func New(cfg SiteConfig) *Scraper {
	domains := append([]string{cfg.Domain}, cfg.Aliases...)
	for i, d := range domains {
		domains[i] = regexp.QuoteMeta(d)
	}
	host := "https://www." + cfg.Domain
	if cfg.BareHost {
		host = "https://" + cfg.Domain
	}
	return &Scraper{
		cfg:     cfg,
		client:  httpx.NewClient(30 * time.Second),
		base:    host,
		matchRe: regexp.MustCompile(fmt.Sprintf(`^https?://(?:www\.)?(?:%s)(?:/|$)`, strings.Join(domains, "|"))),
	}
}

func (s *Scraper) ID() string { return s.cfg.SiteID }

func (s *Scraper) Patterns() []string {
	p := []string{s.cfg.Domain}
	// listingURL ignores the category on an UpdatesPaging tour.
	if !s.cfg.UpdatesPaging {
		p = append(p, s.cfg.Domain+s.cfg.TourPrefix+"/categories/{category}.html")
	}
	if s.cfg.ModelPages {
		p = append(p, s.cfg.Domain+s.cfg.TourPrefix+"/models/{model}.html")
	}
	return append(p, s.cfg.Aliases...)
}

func (s *Scraper) MatchesURL(u string) bool { return s.matchRe.MatchString(u) }

// categoryRe strips the `_{page}_{sort}` suffix the tour appends to a listing
// slug; the slug itself is what identifies the view.
var categoryRe = lazyre.New(`/categories/([^/?#]+?)(?:_\d+_[a-z])?\.html`)

// category returns the category a studio URL selects, or "" for the whole
// catalogue — which the tour itself files under a category slug.
func (c SiteConfig) category(u string) string {
	m := categoryRe.FindStringSubmatch(u)
	if m == nil || strings.EqualFold(m[1], c.listSlug()) {
		return ""
	}
	return m[1]
}

var modelRe = lazyre.New(`/models/([^/?#]+)\.html`)

// model returns the model slug a studio URL selects, or "" when it is not a
// model page this site handles. models.html is the index, not a model.
func (c SiteConfig) model(u string) string {
	if !c.ModelPages {
		return ""
	}
	m := modelRe.FindStringSubmatch(u)
	if m == nil || strings.EqualFold(m[1], "models") {
		return ""
	}
	return m[1]
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

var errEmptyFirstPage = errors.New("listing returned no scenes, but this listing is never empty; the site's markup may have changed")

// maxFilteredPages ends a walk that keeps meeting pages whose cards all fail to
// parse, which a clamping tour would otherwise repeat forever.
const maxFilteredPages = 3

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	var w walk
	expectScenes := false
	if slug := s.cfg.model(studioURL); slug != "" {
		scraper.Debugf(1, "%s: scraping model page %q", s.cfg.SiteID, slug)
		w = s.modelWalk(studioURL)
	} else {
		cat := s.cfg.category(studioURL)
		if cat == "" {
			cat = s.cfg.listSlug()
			expectScenes = true
			scraper.Debugf(1, "%s: scraping full catalogue", s.cfg.SiteID)
		} else {
			scraper.Debugf(1, "%s: scraping category %q", s.cfg.SiteID, cat)
		}
		w = walk{
			url:   func(page int) string { return s.listingURL(cat, page) },
			parse: func(b []byte) ([]listItem, int) { return parseListingRaw(b, s.cfg.ListingOnly) },
		}
	}

	l := s.collectListing(ctx, w, expectScenes, opts, out)
	if ctx.Err() != nil {
		return
	}
	if s.cfg.ListingOnly {
		s.emitListing(ctx, studioURL, l.items, out)
	} else {
		s.fetchDetails(ctx, studioURL, l.items, opts, out)
	}
	if l.stopped && ctx.Err() == nil {
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
		}
	}
}

func (s *Scraper) emitListing(ctx context.Context, studioURL string, items []listItem, out chan<- scraper.SceneResult) {
	if len(items) == 0 {
		return
	}
	select {
	case out <- scraper.Progress(len(items)):
	case <-ctx.Done():
		return
	}
	now := time.Now().UTC()
	for _, item := range items {
		select {
		case out <- scraper.Scene(s.toScene(item, studioURL, now)):
		case <-ctx.Done():
			return
		}
	}
}

func (s *Scraper) listingURL(cat string, page int) string {
	if s.cfg.UpdatesPaging {
		return fmt.Sprintf("%s%s/updates/page_%d.html", s.base, s.cfg.TourPrefix, page)
	}
	return fmt.Sprintf("%s%s/categories/%s_%d_d.html", s.base, s.cfg.TourPrefix, cat, page)
}

// walk is one listing shape: the URL of each page ("" ends the walk), how a
// page's cards parse, and an optional look at page 1 before page 2 is asked
// for.
type walk struct {
	url        func(page int) string
	parse      func(body []byte) ([]listItem, int)
	afterFirst func(body []byte)
}

var setsIDRe = lazyre.New(`sets\.php\?id=(\d+)`)

// modelWalk starts at the model page itself; its pager links later pages
// through sets.php under the model's numeric id. No pager means one page.
func (s *Scraper) modelWalk(modelURL string) walk {
	var id string
	return walk{
		url: func(page int) string {
			switch {
			case page == 1:
				return modelURL
			case id == "":
				return ""
			}
			return fmt.Sprintf("%s%s/sets.php?id=%s&page=%d", s.base, s.cfg.TourPrefix, id, page)
		},
		parse: parseModelCards,
		afterFirst: func(body []byte) {
			if m := setsIDRe.FindSubmatch(body); m != nil {
				id = string(m[1])
			}
		},
	}
}

// listing is what the walk gathered: the cards still to fetch, whether it met
// a stored scene, and nothing else; a failed page was already reported.
type listing struct {
	items   []listItem
	stopped bool
}

func (s *Scraper) collectListing(ctx context.Context, w walk, expectScenes bool, opts scraper.ListOpts, out chan<- scraper.SceneResult) listing {
	var l listing
	seen := make(map[string]bool)
	filtered := 0

	for page := 1; ; page++ {
		if ctx.Err() != nil {
			return l
		}
		pageURL := w.url(page)
		if pageURL == "" {
			return l
		}
		if page > 1 && !scraper.Pace(ctx, opts.Delay) {
			return l
		}

		scraper.Debugf(1, "%s: fetching listing page %d (%s)", s.cfg.SiteID, page, pageURL)
		body, err := s.fetchPage(ctx, pageURL)
		if err != nil {
			select {
			case out <- scraper.Error(fmt.Errorf("page %d: %w", page, err)):
			case <-ctx.Done():
			}
			return l
		}

		if page == 1 && w.afterFirst != nil {
			w.afterFirst(body)
		}
		parsed, raw := w.parse(body)
		if s.cfg.ListingOnly {
			for i := range parsed {
				parsed[i].url = pageURL
			}
		}
		if raw == 0 {
			if page == 1 && expectScenes {
				select {
				case out <- scraper.Error(fmt.Errorf("page 1: %w", scraper.ParseError(pageURL, errEmptyFirstPage))):
				case <-ctx.Done():
				}
			}
			return l
		}
		if len(parsed) == 0 {
			if filtered++; filtered >= maxFilteredPages {
				scraper.Debugf(1, "%s: %d pages in a row with no usable card, stopping", s.cfg.SiteID, filtered)
				return l
			}
			continue
		}
		filtered = 0

		// Past the last page the tour clamps and then repeats that page, and
		// its pager is a sliding window, so a page of cards already seen is the
		// only reliable end signal.
		fresh := false
		for _, item := range parsed {
			if !seen[item.id] {
				fresh = true
				break
			}
		}
		if !fresh {
			scraper.Debugf(1, "%s: page %d repeats earlier pages, stopping", s.cfg.SiteID, page)
			return l
		}

		for _, item := range parsed {
			if seen[item.id] {
				continue
			}
			seen[item.id] = true
			if item.photo {
				continue
			}
			if opts.Known(s.cfg.SiteID, item.id) {
				l.stopped = true
				continue
			}
			l.items = append(l.items, item)
		}
		if l.stopped {
			scraper.Debugf(1, "%s: page %d reached stored scenes, stopping", s.cfg.SiteID, page)
			return l
		}
	}
}

func (s *Scraper) fetchDetails(ctx context.Context, studioURL string, items []listItem, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	if len(items) == 0 {
		return
	}
	select {
	case out <- scraper.Progress(len(items)):
	case <-ctx.Done():
		return
	}

	workers := scraper.WorkerCount(opts, 4)
	scraper.Debugf(1, "%s: fetching %d details with %d workers", s.cfg.SiteID, len(items), workers)

	work := make(chan listItem, workers)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer close(work)

	now := time.Now().UTC()
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					select {
					case out <- scraper.Error(fmt.Errorf("scraper panicked: %v", r)):
					case <-ctx.Done():
					}
				}
			}()
			for item := range work {
				if !scraper.Pace(ctx, opts.Delay) {
					return
				}
				body, err := s.fetchPage(ctx, s.absURL(item.url))
				if ctx.Err() != nil {
					return
				}
				var res scraper.SceneResult
				if err != nil {
					// The card names the scene already; a detail page that
					// will not load costs the description, tags and trailer.
					res = scraper.SceneWithoutDetail(s.toScene(item, studioURL, now), fmt.Errorf("detail %s: %w", item.url, err))
				} else {
					enrichFromDetail(body, &item)
					res = scraper.Scene(s.toScene(item, studioURL, now))
				}
				select {
				case out <- res:
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	for _, item := range items {
		select {
		case work <- item:
		case <-ctx.Done():
			return
		}
	}
}

func (s *Scraper) fetchPage(ctx context.Context, pageURL string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     pageURL,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

// ---- parsing ----

type listItem struct {
	id          string
	title       string
	url         string
	thumbnail   string
	preview     string
	performers  []string
	date        string
	description string
	tags        []string
	duration    int
	// photo marks a photo set on a model page: it still counts for the
	// walk's repeat check but is never emitted.
	photo bool
}

var (
	cardStartRe  = lazyre.New(`<div class="updateItem">`)
	cardURLRe    = lazyre.New(`<a\s+href="([^"]*/updates/[^"]+\.html)"`)
	cardAnyURLRe = lazyre.New(`<a\s+href="([^"]+)"`)
	cardTitleRe  = lazyre.New(`(?s)<h4>\s*<a[^>]*>(.*?)</a>`)
	plainTitleRe = lazyre.New(`(?s)<h4>\s*([^<]+?)\s*</h4>`)
	modelsRe     = lazyre.New(`(?s)<span class="tour_update_models">(.*?)</span>`)
	dateRe       = lazyre.New(`<span(?: class="(?:availdate|update_date)")?>\s*(?:<!--\s*)?(\d{2}/\d{2}/\d{4})\s*(?:-->\s*)?</span>`)
	// The card offers the same still at four widths; 4x first, then down.
	thumbRes = []*regexp.Regexp{
		regexp.MustCompile(`src0_4x="([^"]+)"`),
		regexp.MustCompile(`src0_3x="([^"]+)"`),
		regexp.MustCompile(`src0_2x="([^"]+)"`),
		regexp.MustCompile(`src0_1x="([^"]+)"`),
		regexp.MustCompile(`<img[^>]+src="([^"]+)"`),
		regexp.MustCompile(`poster_4x="([^"]+)"`),
		regexp.MustCompile(`poster_1x="([^"]+)"`),
	}
	// setDirRe pulls the content directory out of a thumbnail path. It is the
	// site's own set identifier and the only stable id on the card — the
	// update slug is a title and changes with one. The directory may be
	// nested ("content/newmount/292_Anabell/1-4x.jpg"), so everything between
	// `content/` and the file name is the id; capturing only the first
	// segment collapsed a whole catalogue onto one id.
	setDirRe = lazyre.New(`content/(.+?)/[^/"]*\.(?:jpe?g|png|webp|gif)`)

	availDateRe  = lazyre.New(`(?s)<span class="(?:availdate|update_date)">\s*(?:<!--\s*)?(\d{2}/\d{2}/\d{4})`)
	descRe       = lazyre.New(`(?s)<span class="latest_update_description">(.*?)</span>`)
	tagBlockRe   = lazyre.New(`(?s)<span class="(?:tour_)?update_tags">(.*?)</span>`)
	trailerRe    = lazyre.New(`tload\('([^']+\.mp4)'\)`)
	ownTrailerRe = lazyre.New(`<a\s+href="([^"]+)"[^>]*\btload\('([^']+\.mp4)'\)`)
	runtimeRe    = lazyre.New(`(\d+)(?:&nbsp;|\s)+min(?:&nbsp;|\s)+of(?:&nbsp;|\s)+video`)
	anchorRe     = lazyre.New(`(?s)<a[^>]*>(.*?)</a>`)
	tagStripRe   = lazyre.New(`<[^>]*>`)
	// popularRe marks the "Most Popular Updates" strip some tours append
	// below the pager. It repeats the same cards on every page, so cards
	// after it are not part of the listing.
	popularRe = lazyre.New(`<h2 class="title">\s*Most Popular Updates`)
)

var (
	modelCardRe  = lazyre.New(`<div class="model_update_block[ "]`)
	modelTitleRe = lazyre.New(`(?s)<span class="update_title">(.*?)</span>`)
	photoCountRe = lazyre.New(`\d+(?:&nbsp;|\s)+Photos`)
)

// parseModelCards reads a model page. A card with a photo count and no
// runtime is a photo set.
func parseModelCards(body []byte) (items []listItem, raw int) {
	locs := modelCardRe.FindAllIndex(body, -1)
	for i, loc := range locs {
		end := len(body)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		block := body[loc[0]:end]
		var item listItem
		if m := cardURLRe.FindSubmatch(block); m != nil {
			item.url = html.UnescapeString(string(m[1]))
		}
		if m := modelTitleRe.FindSubmatch(block); m != nil {
			item.title = cleanText(string(m[1]))
		}
		for _, re := range thumbRes {
			if tm := re.FindSubmatch(block); tm != nil {
				item.thumbnail = html.UnescapeString(string(tm[1]))
				break
			}
		}
		item.id = setID(item.thumbnail, item.url)
		if item.url == "" || item.id == "" || item.title == "" {
			continue
		}
		if mm := modelsRe.FindSubmatch(block); mm != nil {
			item.performers = anchorNames(mm[1])
		}
		if dm := dateRe.FindSubmatch(block); dm != nil {
			item.date = string(dm[1])
		}
		if m := runtimeRe.FindSubmatch(block); m != nil {
			if n, err := strconv.Atoi(string(m[1])); err == nil {
				item.duration = n * 60
			}
		} else if photoCountRe.Match(block) {
			item.photo = true
		}
		items = append(items, item)
	}
	return items, len(locs)
}

func parseListing(body []byte, anyLink bool) []listItem {
	items, _ := parseListingRaw(body, anyLink)
	return items
}

// parseListingRaw also returns how many cards the page held before the ones
// without a usable link, title or id were dropped; the walk ends on that
// count, not on the parsed one.
func parseListingRaw(body []byte, anyLink bool) (items []listItem, raw int) {
	if loc := popularRe.FindIndex(body); loc != nil {
		body = body[:loc[0]]
	}
	locs := cardStartRe.FindAllIndex(body, -1)
	items = make([]listItem, 0, len(locs))
	for i, loc := range locs {
		end := len(body)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		block := body[loc[0]:end]

		var item listItem
		m := cardURLRe.FindSubmatch(block)
		if m == nil && anyLink {
			m = cardAnyURLRe.FindSubmatch(block)
		}
		if m == nil && !anyLink {
			continue
		}
		if m != nil {
			item.url = html.UnescapeString(string(m[1]))
		}
		if t := cardTitleRe.FindSubmatch(block); t != nil {
			item.title = cleanText(string(t[1]))
		} else if t := plainTitleRe.FindSubmatch(block); t != nil && anyLink {
			item.title = cleanText(string(t[1]))
		}
		for _, re := range thumbRes {
			if tm := re.FindSubmatch(block); tm != nil {
				item.thumbnail = html.UnescapeString(string(tm[1]))
				break
			}
		}
		item.id = setID(item.thumbnail, item.url)
		if item.id == "" || item.title == "" {
			continue
		}
		if mm := modelsRe.FindSubmatch(block); mm != nil {
			item.performers = anchorNames(mm[1])
			if len(item.performers) == 0 && anyLink {
				item.performers = splitNames(string(mm[1]))
			}
		}
		if dm := dateRe.FindSubmatch(block); dm != nil {
			item.date = string(dm[1])
		}
		items = append(items, item)
	}
	return items, len(locs)
}

// setID prefers the content directory ("256pawg"); a card whose thumbnail is
// missing falls back to the update slug so the scene is still collected.
func setID(thumb, updateURL string) string {
	if m := setDirRe.FindStringSubmatch(thumb); m != nil {
		return m[1]
	}
	slug := strings.TrimSuffix(updateURL, ".html")
	if i := strings.LastIndex(slug, "/"); i >= 0 {
		slug = slug[i+1:]
	}
	return slug
}

func enrichFromDetail(body []byte, item *listItem) {
	if m := descRe.FindSubmatch(body); m != nil {
		item.description = cleanText(tagStripRe.ReplaceAllString(string(m[1]), " "))
	}
	if m := tagBlockRe.FindSubmatch(body); m != nil {
		item.tags = anchorNames(m[1])
	}
	item.preview = ownTrailer(body, item.url)
	if m := runtimeRe.FindSubmatch(body); m != nil {
		if n, err := strconv.Atoi(string(m[1])); err == nil {
			item.duration = n * 60
		}
	}
	if item.date == "" {
		if m := availDateRe.FindSubmatch(body); m != nil {
			item.date = string(m[1])
		}
	}
}

// ownTrailer prefers the trailer on the anchor linking to the scene itself:
// some tours keep a commented-out slider of other scenes' trailers above it.
func ownTrailer(body []byte, sceneURL string) string {
	if sceneURL != "" {
		for _, m := range ownTrailerRe.FindAllSubmatch(body, -1) {
			if html.UnescapeString(string(m[1])) == sceneURL {
				return html.UnescapeString(string(m[2]))
			}
		}
	}
	if m := trailerRe.FindSubmatch(body); m != nil {
		return html.UnescapeString(string(m[1]))
	}
	return ""
}

func anchorNames(block []byte) []string {
	var names []string
	seen := make(map[string]bool)
	for _, m := range anchorRe.FindAllSubmatch(block, -1) {
		n := cleanText(string(m[1]))
		if n == "" || seen[strings.ToLower(n)] {
			continue
		}
		seen[strings.ToLower(n)] = true
		names = append(names, n)
	}
	return names
}

func splitNames(s string) []string {
	var names []string
	for _, n := range strings.Split(tagStripRe.ReplaceAllString(s, ""), ",") {
		if n = cleanText(n); n != "" {
			names = append(names, n)
		}
	}
	return names
}

func cleanText(s string) string {
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, " ", " ")
	return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
}

func (s *Scraper) toScene(item listItem, studioURL string, now time.Time) models.Scene {
	cfg := s.cfg
	sc := models.Scene{
		ID:          item.id,
		SiteID:      cfg.SiteID,
		StudioURL:   studioURL,
		Title:       item.title,
		URL:         s.absURL(item.url),
		Description: item.description,
		Thumbnail:   s.absURL(item.thumbnail),
		Preview:     s.absURL(item.preview),
		Performers:  item.performers,
		Tags:        item.tags,
		Studio:      cfg.StudioName,
		Duration:    item.duration,
		ScrapedAt:   now,
	}
	if d, err := parseutil.TryParseDate(item.date, "01/02/2006"); err == nil {
		sc.Date = d
	}
	return sc
}

// absURL resolves a tour-relative path. The tour sets <base href="…/tour/">,
// so a bare "content/…" path is relative to the tour prefix, not to the site
// root.
func (s *Scraper) absURL(u string) string {
	switch {
	case u == "", strings.HasPrefix(u, "http"):
		return u
	case strings.HasPrefix(u, "/"):
		return s.base + u
	default:
		return s.base + s.cfg.TourPrefix + "/" + u
	}
}
