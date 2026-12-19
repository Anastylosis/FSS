package legsemporium

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/cookiejar"
	"runtime/debug"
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

const defaultBaseURL = "https://legsemporium.com"

type Scraper struct {
	base string
}

func New() *Scraper { return &Scraper{base: defaultBaseURL} }

// newWithBase is the test entrypoint: tests inject an httptest server URL
// instead of mutating package state. Production code uses [New].
func newWithBase(base string) *Scraper { return &Scraper{base: base} }

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return "legsemporium" }

func (s *Scraper) Patterns() []string {
	return []string{
		"legsemporium.com",
		"legsemporium.com/product-category/{category}",
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

var matchRe = lazyre.New(`^https?://(?:www\.)?legsemporium\.com(?:/|$)`)

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

type session struct {
	client *http.Client
	csrf   string
	base   string
	delay  time.Duration
}

// unreadableTab marks a tab whose listing held cards but none with an ID. A
// photo tab may be built that way, so only a leaf with no readable tab at all
// is an error.
type unreadableTab struct{ error }

func (u unreadableTab) Unwrap() error { return u.error }

type productEntry struct {
	id        string
	title     string
	url       string
	price     float64
	salePrice float64
	thumbnail string
	views     int
	likes     int
}

var (
	csrfRe       = lazyre.New(`this\.csrf\s*=\s*"([^"]+)"`)
	dataIDRe     = lazyre.New(`data-id="(\d+)"`)
	dataTitleRe  = lazyre.New(`data-title="([^"]*)"`)
	dataPriceRe  = lazyre.New(`data-price="([^"]*)"`)
	hrefRe       = lazyre.New(`<a\s+href="(https?://[^"]*legsemporium\.com/product/[^"]*)"`)
	imgSrcRe     = lazyre.New(`<img[^>]+class="a-img"[^>]+src="([^"]*)"`)
	viewsRe      = lazyre.New(`icon-eye[^<]*</i>\s*<span>([^<]+)</span>`)
	likesRe      = lazyre.New(`icon-clap[^<]*</i>\s*<span>([^<]+)</span>`)
	subcatURLRe  = lazyre.New(`href="(https?://[^"]*legsemporium\.com/product-category/[^"]*)"`)
	modelCardRe  = lazyre.New(`o-cat-item-models`)
	salePriceRe  = lazyre.New(`<u>\$[\d.]+</u>\s*<span[^>]*class="[^"]*u-cl-red[^"]*"[^>]*>\$([^<]+)</span>`)
	durationRe   = lazyre.New(`Duration\s+([\d:]+)`)
	tagRe        = lazyre.New(`<a\s+href="https?://[^"]*legsemporium\.com/product-tag/[^"]*"\s+class="a-tag[^"]*">([^<]+)</a>`)
	breadcrumbRe = lazyre.New(`<a[^>]+class="o-breadcrumbs-link"[^>]*>([^<]+)</a>`)
	posterRe     = lazyre.New(`poster="([^"]+)"`)
	cardStartRe  = lazyre.New(`<div class="o-cat-item[ "]`)
)

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	scraper.Debugf(1, "bootstrap: fetching CSRF token from %s", s.base)
	// The first request takes the run's first slot without waiting; every
	// later one paces.
	if p := scraper.PacerFrom(ctx); p != nil && !p.Wait(ctx) {
		return
	}
	sess, err := bootstrap(ctx, s.base)
	if err != nil {
		select {
		case out <- scraper.Error(fmt.Errorf("bootstrap: %w", err)):
		case <-ctx.Done():
		}

		return
	}
	sess.delay = opts.Delay
	scraper.Debugf(1, "bootstrap: CSRF token acquired (%d chars)", len(sess.csrf))

	slug := extractSlug(studioURL)
	scraper.Debugf(1, "slug: %q", slug)

	leaves, err := discoverLeaves(ctx, sess, slug, studioURL, map[string]bool{}, 0)
	if err != nil {
		select {
		case out <- scraper.Error(fmt.Errorf("discovering categories: %w", err)):
		case <-ctx.Done():
		}

		return
	}
	scraper.Debugf(1, "discovered %d leaf categories: %v", len(leaves), leaves)

	var entries []productEntry
	stoppedEarly, failed := false, false
	for _, leaf := range leaves {
		if ctx.Err() != nil {
			return
		}
		var unreadable error
		leafHasCards := false
		for _, tab := range []string{"video", "photo"} {
			products, stopped, err := paginateLeaf(ctx, sess, leaf, tab, opts)
			// Keep what the pages before a failure gave.
			entries = append(entries, products...)
			stoppedEarly = stoppedEarly || stopped
			leafHasCards = leafHasCards || len(products) > 0 || stopped
			var ut unreadableTab
			if errors.As(err, &ut) {
				unreadable = err
				continue
			}
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				failed = true
				select {
				case out <- scraper.Error(fmt.Errorf("paginating %s/%s: %w", leaf, tab, err)):
				case <-ctx.Done():
					return
				}
				continue
			}
			scraper.Debugf(1, "  %s/%s: %d products", leaf, tab, len(products))
		}
		if unreadable != nil && !leafHasCards {
			failed = true
			select {
			case out <- scraper.Error(fmt.Errorf("paginating %s: %w", leaf, unreadable)):
			case <-ctx.Done():
				return
			}
		}
	}

	entries = dedup(entries)
	scraper.Debugf(1, "%d entries after dedup", len(entries))

	select {
	case out <- scraper.Progress(len(entries)):
	case <-ctx.Done():
		return
	}

	workers := scraper.WorkerCount(opts, 4)
	scraper.Debugf(1, "legsemporium: fetching %d details with %d workers", len(entries), workers)

	work := make(chan productEntry)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for e := range work {
				if !scraper.Pace(ctx, opts.Delay) {
					return
				}
				scene, err := safeDetail(ctx, sess, e, studioURL)
				if ctx.Err() != nil {
					return
				}
				res := scraper.Scene(scene)
				if err != nil && (scene.ID == "" || scene.Title == "") {
					res = scraper.Error(err)
				} else if err != nil {
					// The listing already named and priced the product, so it
					// is kept, marked, with the error.
					res = scraper.SceneWithoutDetail(scene, err)
				}
				select {
				case out <- res:
				case <-ctx.Done():
					return
				}
			}
		}()
	}
feed:
	for _, e := range entries {
		select {
		case work <- e:
		case <-ctx.Done():
			break feed
		}
	}
	close(work)
	wg.Wait()

	if stoppedEarly && !failed && ctx.Err() == nil {
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
		}
	}
}

func bootstrap(ctx context.Context, base string) (*session, error) {
	jar, _ := cookiejar.New(nil)
	client := httpx.NewClient(30 * time.Second)
	client.Jar = jar

	resp, err := httpx.Do(ctx, client, httpx.Request{
		URL:     base,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, fmt.Errorf("fetching homepage: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := httpx.ReadBody(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading homepage: %w", err)
	}

	m := csrfRe.FindSubmatch(body)
	if m == nil {
		return nil, fmt.Errorf("CSRF token not found")
	}

	return &session{client: client, csrf: string(m[1]), base: base}, nil
}

func extractSlug(u string) string {
	u = strings.TrimRight(u, "/")
	if i := strings.Index(u, "/product-category/"); i >= 0 {
		return strings.TrimRight(u[i+len("/product-category/"):], "/")
	}
	return ""
}

// maxCategoryDepth bounds the category walk. discoverFromPage has always had
// this cap; discoverLeaves had neither it nor a visited set, so a category
// linking back to an ancestor — which the site's own cross-links do — recursed
// until the process ran out of stack, and a subtree reachable two ways was
// fetched twice.
const maxCategoryDepth = 5

func discoverLeaves(ctx context.Context, sess *session, slug, studioURL string, visited map[string]bool, depth int) ([]string, error) {
	if depth > maxCategoryDepth {
		scraper.Debugf(1, "discover: %s is past the depth cap, treating as a leaf", slug)
		return []string{slug}, nil
	}
	if slug != "" {
		if visited[slug] {
			return nil, nil
		}
		visited[slug] = true
	}
	if slug == "" {
		scraper.Debugf(1, "discover: no slug, scanning root category page")
		return discoverFromPage(ctx, sess, sess.base+"/product-category", 0)
	}

	scraper.Debugf(1, "discover: fetching %s/product-category/%s", sess.base, slug)
	if !scraper.Pace(ctx, sess.delay) {
		return nil, ctx.Err()
	}
	body, err := fetchPage(ctx, sess, sess.base+"/product-category/"+slug)
	if err != nil {
		return nil, err
	}

	if modelCardRe.Match(body) {
		scraper.Debugf(1, "discover: %s has subcategories (model cards found)", slug)
		var leaves []string
		for _, m := range subcatURLRe.FindAllSubmatch(body, -1) {
			href := string(m[1])
			href = strings.TrimRight(href, "/")
			if href == studioURL || href == sess.base+"/product-category" {
				continue
			}
			subSlug := extractSlug(href)
			if subSlug == "" || subSlug == slug {
				continue
			}
			sub, err := discoverLeaves(ctx, sess, subSlug, studioURL, visited, depth+1)
			if err != nil {
				return nil, err
			}
			leaves = append(leaves, sub...)
			if ctx.Err() != nil {
				return leaves, ctx.Err()
			}
		}
		if len(leaves) > 0 {
			return leaves, nil
		}
	}

	return []string{slug}, nil
}

func discoverFromPage(ctx context.Context, sess *session, pageURL string, depth int) ([]string, error) {
	if depth > 5 {
		return nil, nil
	}
	if !scraper.Pace(ctx, sess.delay) {
		return nil, ctx.Err()
	}
	body, err := fetchPage(ctx, sess, pageURL)
	if err != nil {
		return nil, err
	}

	if !modelCardRe.Match(body) {
		slug := extractSlug(pageURL)
		if slug != "" {
			return []string{slug}, nil
		}
		return nil, nil
	}

	var leaves []string
	seen := map[string]bool{}
	for _, m := range subcatURLRe.FindAllSubmatch(body, -1) {
		href := strings.TrimRight(string(m[1]), "/")
		if seen[href] || href == pageURL || href == sess.base+"/product-category" {
			continue
		}
		seen[href] = true
		sub, err := discoverFromPage(ctx, sess, href, depth+1)
		if err != nil {
			return nil, err
		}
		leaves = append(leaves, sub...)
		if ctx.Err() != nil {
			return leaves, ctx.Err()
		}
	}
	return leaves, nil
}

func fetchPage(ctx context.Context, sess *session, u string) ([]byte, error) {
	resp, err := httpx.Do(ctx, sess.client, httpx.Request{
		URL:     u,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

type ajaxResponse struct {
	HTMLMod []struct {
		// El names the DOM selector the block replaces. The response carries
		// more than one block — ".products-block" and ".pagination" — so the
		// right one is selected by name rather than by position.
		El    string `json:"el"`
		Value string `json:"value"`
	} `json:"htmlMod"`
	IsLast   bool `json:"isLast"`
	NextPage int  `json:"nextPage"`
}

// productsHTML returns the block holding the product cards.
//
// Selecting by `el` rather than taking HTMLMod[0]: the server currently sends
// ".products-block" first and ".pagination" second, but nothing in the protocol
// promises that order. Reading index 0 after a reorder would parse the pagination
// markup for cards, find none, and break the paging loop — a silent empty scrape
// rather than an error. Falls back to the first block if no name matches, so an
// unexpected selector still scrapes rather than returning nothing.
func (a ajaxResponse) productsHTML() string {
	for _, m := range a.HTMLMod {
		if m.El == ".products-block" {
			return m.Value
		}
	}
	if len(a.HTMLMod) > 0 {
		return a.HTMLMod[0].Value
	}
	return ""
}

// fetchAjaxPage POSTs one paginated AJAX request and decodes the response.
// Kept as its own function so `defer resp.Body.Close()` fires per page — the
// previous inline loop leaked one connection per page on long catalogs.
func fetchAjaxPage(ctx context.Context, sess *session, body string, headers map[string]string) (ajaxResponse, error) {
	var ar ajaxResponse
	resp, err := httpx.Do(ctx, sess.client, httpx.Request{
		URL:        sess.base + "/product-category",
		Body:       []byte(body),
		Idempotent: true,
		Headers:    headers,
	})
	if err != nil {
		return ar, err
	}
	defer func() { _ = resp.Body.Close() }()
	if err := httpx.DecodeJSON(resp.Body, &ar); err != nil {
		return ar, fmt.Errorf("decode: %w", err)
	}
	return ar, nil
}

// paginateLeaf returns the unknown products of one tab. A page holding a known
// product is finished and is the last one.
func paginateLeaf(ctx context.Context, sess *session, slug, tab string, opts scraper.ListOpts) ([]productEntry, bool, error) {
	var all []productEntry
	seen := map[string]bool{}
	page := 1

	for {
		if ctx.Err() != nil {
			return all, false, ctx.Err()
		}

		if !scraper.Pace(ctx, opts.Delay) {
			return all, false, ctx.Err()
		}
		scraper.Debugf(1, "paginate: %s/%s page %d", slug, tab, page)

		body := fmt.Sprintf("page=%d&start=%d&per_page=48&slug=/product-category/%s/%s&sort=1&more=0",
			page, page, slug, tab)

		h := map[string]string{
			"User-Agent":       httpx.UserAgentFirefox,
			"X-Requested-With": "XMLHttpRequest",
			"X-CSRF-TOKEN":     sess.csrf,
			"Content-Type":     "application/x-www-form-urlencoded",
			"Referer":          sess.base + "/product-category/" + slug,
		}

		ar, err := fetchAjaxPage(ctx, sess, body, h)
		if err != nil {
			return all, false, fmt.Errorf("page %d: %w", page, err)
		}

		if len(ar.HTMLMod) == 0 {
			break
		}

		html := ar.productsHTML()
		raw := len(splitCards(html))
		entries := parseProductCards(html, sess.base)
		scraper.Debugf(1, "paginate: page %d → %d cards, isLast=%v, nextPage=%d", page, len(entries), ar.IsLast, ar.NextPage)
		if raw == 0 {
			break
		}
		if len(entries) == 0 {
			perr := scraper.ParseError(sess.base+"/product-category/"+slug, fmt.Errorf("page %d: %d cards, none readable", page, raw))
			// Only a tab that never gave a card may be built that way; a later
			// page losing its cards loses the rest of the tab.
			if len(seen) > 0 {
				return all, false, perr
			}
			return all, false, unreadableTab{perr}
		}

		fresh, stopped := 0, false
		for _, e := range entries {
			if e.id != "" {
				if seen[e.id] {
					continue
				}
				seen[e.id] = true
			}
			fresh++
			if e.id != "" && opts.Known("legsemporium", e.id) {
				stopped = true
				continue
			}
			all = append(all, e)
		}
		if stopped {
			return all, true, nil
		}
		// A listing that answers a page past its end with an earlier page.
		if fresh == 0 {
			scraper.Debugf(1, "paginate: page %d repeats earlier cards, stopping", page)
			break
		}

		if ar.IsLast || ar.NextPage <= page {
			break
		}
		page = ar.NextPage
	}

	return all, false, nil
}

// parseProductCards splits the listing into one block per card and reads each
// block on its own.
//
// It used to sweep seven regexes over the whole page and zip the results by
// index. That is only correct while every card carries every field: a card
// with no view counter, no sale price or no poster shortened one list and
// shifted every later card's price, views and likes onto its neighbour — and
// the scenes still looked complete, so nothing reported a problem.
func parseProductCards(html, base string) []productEntry {
	var entries []productEntry
	for _, block := range splitCards(html) {
		id := dataIDRe.FindStringSubmatch(block)
		if id == nil {
			continue
		}
		e := productEntry{id: id[1]}
		if m := dataTitleRe.FindStringSubmatch(block); m != nil {
			e.title = decodeHTMLEntities(m[1])
		}
		if m := dataPriceRe.FindStringSubmatch(block); m != nil {
			e.price, _ = strconv.ParseFloat(m[1], 64)
		}
		if m := hrefRe.FindStringSubmatch(block); m != nil {
			e.url = m[1]
		}
		if m := imgSrcRe.FindStringSubmatch(block); m != nil {
			src := m[1]
			if !strings.HasPrefix(src, "http") {
				src = base + src
			}
			e.thumbnail = src
		}
		if m := viewsRe.FindStringSubmatch(block); m != nil {
			e.views = parseCount(m[1])
		}
		if m := likesRe.FindStringSubmatch(block); m != nil {
			e.likes = parseCount(m[1])
		}
		if m := salePriceRe.FindStringSubmatch(block); m != nil {
			e.salePrice, _ = strconv.ParseFloat(strings.TrimSpace(m[1]), 64)
		}
		entries = append(entries, e)
	}
	return entries
}

// splitCards returns the markup of each product card. A card runs from its own
// opening div to the start of the next one, so a field can only ever be read
// from the card it sits in.
func splitCards(html string) []string {
	starts := cardStartRe.FindAllStringIndex(html, -1)
	if len(starts) == 0 {
		return nil
	}
	blocks := make([]string, len(starts))
	for i, loc := range starts {
		end := len(html)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		blocks[i] = html[loc[0]:end]
	}
	return blocks
}

// safeDetail turns a panic in a detail worker into an error beside the
// listing-only scene.
func safeDetail(ctx context.Context, sess *session, e productEntry, studioURL string) (sc models.Scene, err error) {
	defer func() {
		if r := recover(); r != nil {
			scraper.Debugf(1, "panic in legsemporium detail: %v\n%s", r, debug.Stack())
			sc, err = models.Scene{}, fmt.Errorf("detail %s: panic: %v", e.url, r)
		}
	}()
	return fetchDetail(ctx, sess, e, studioURL)
}

func fetchDetail(ctx context.Context, sess *session, e productEntry, studioURL string) (models.Scene, error) {
	scene := models.Scene{
		ID:        e.id,
		SiteID:    "legsemporium",
		StudioURL: studioURL,
		Title:     e.title,
		URL:       e.url,
		Thumbnail: e.thumbnail,
		Views:     e.views,
		Likes:     e.likes,
		ScrapedAt: time.Now().UTC(),
	}

	if e.price > 0 {
		regular := e.price
		snap := models.PriceSnapshot{
			Date:    scene.ScrapedAt,
			Regular: regular,
		}
		if e.salePrice > 0 && e.salePrice < regular {
			snap.IsOnSale = true
			snap.Discounted = e.salePrice
			pct := int(((regular - e.salePrice) / regular) * 100)
			snap.DiscountPercent = pct
		}
		scene.AddPrice(snap)
	}

	if e.url == "" {
		return scene, nil
	}

	body, err := fetchPage(ctx, sess, e.url)
	if err != nil {
		// The product listing already names the clip and its price, so the
		// scene survives — what is lost is its runtime, tags and cast. The
		// caller reports the error, which is what keeps an authoritative
		// --full Save from treating a half-read catalogue as complete.
		return scene, fmt.Errorf("detail %s: %w", e.url, err)
	}

	if m := durationRe.FindSubmatch(body); m != nil {
		scene.Duration = parseutil.ParseDurationColon(string(m[1]))
	}

	for _, m := range tagRe.FindAllSubmatch(body, -1) {
		scene.Tags = append(scene.Tags, strings.TrimSpace(string(m[1])))
	}

	crumbs := breadcrumbRe.FindAllSubmatch(body, -1)
	if len(crumbs) >= 3 {
		scene.Performers = []string{strings.TrimSpace(string(crumbs[2][1]))}
	}
	if len(crumbs) >= 2 {
		scene.Categories = []string{strings.TrimSpace(string(crumbs[1][1]))}
	}

	if scene.Thumbnail == "" {
		if m := posterRe.FindSubmatch(body); m != nil {
			src := string(m[1])
			if !strings.HasPrefix(src, "http") {
				src = sess.base + src
			}
			scene.Thumbnail = src
		}
	}

	return scene, nil
}

func dedup(entries []productEntry) []productEntry {
	seen := make(map[string]bool, len(entries))
	out := make([]productEntry, 0, len(entries))
	for _, e := range entries {
		if e.id != "" && seen[e.id] {
			continue
		}
		seen[e.id] = true
		out = append(out, e)
	}
	return out
}

func parseCount(s string) int {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, ",", "")
	multiplier := 1
	if strings.HasSuffix(s, "k") {
		s = s[:len(s)-1]
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0
		}
		return int(f * 1000)
	}
	n, _ := strconv.Atoi(s)
	return n * multiplier
}

func decodeHTMLEntities(s string) string { return html.UnescapeString(s) }
