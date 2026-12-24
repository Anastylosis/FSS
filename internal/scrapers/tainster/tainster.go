package tainster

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
	"sync/atomic"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const siteID = "tainster"

const defaultBase = "https://www.sinx.com"

type Scraper struct {
	Client  *http.Client
	baseURL string
}

func New() *Scraper {
	return &Scraper{
		Client:  httpx.NewClient(30 * time.Second),
		baseURL: defaultBase,
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"sinx.com/",
		"sinx.com/videos/all",
		"sinx.com/{channel}",
		"sinx.com/channel/{series}/all",
		"sinx.com/girls/{id}-{slug}",
		"sinx.com/tag/{id}-{slug}",
		"madsexparty.com/",
		"madsexparty.com/videos/all",
		"tainster.com",
		"partyhardcore.com",
		"fullyclothedsex.com",
		"pissinginaction.com",
		"slimewave.com",
	}
}

var matchRe = lazyre.New(`^https?://(?:www\.)?(?:` +
	`sinx\.com|tainster\.com|` +
	`partyhardcore\.com|swingingpornstars\.com|cumsquad\.com|` +
	`peesquad\.com|allwam\.net|fullyclothedpissing\.com|` +
	`fullyclothedsex\.com|my-fetish\.net|pissinginaction\.com|` +
	`madsexparty\.com|tyrannized\.com|slimewave\.com|` +
	`orgasmatics\.com|pornstarsathome\.com|leonyaprill\.com|` +
	`eromaxx\.net|messy-wrestling\.com|guysgocrazy\.com|` +
	`cumonjugs\.com|orgymax\.com|erostreaming\.com` +
	`)(?:/|$)`)

var (
	girlsRe      = lazyre.New(`/girls/(\d+-[\w-]+)`)
	tagRe        = lazyre.New(`/tag/(\d+-[\w-]+)`)
	videosRe     = lazyre.New(`/videos/(all|sale)`)
	channelAllRe = lazyre.New(`/channel/([\w-]+)/all`)
)

type channelInfo struct {
	slug     string
	isSeries bool
}

// subsiteDomains maps subsite domains to their sinx.com channel slug.
// Slugs verified against live sinx.com channel pages.
var subsiteDomains = map[string]channelInfo{
	"partyhardcore.com":       {"Party-Hardcore", true},
	"cumsquad.com":            {"Cumsquad", false},
	"peesquad.com":            {"Peesquad", false},
	"allwam.net":              {"Allwam", false},
	"fullyclothedpissing.com": {"Fullyclothed-Pissing", false},
	"fullyclothedsex.com":     {"Fullyclothed-Sex", false},
	"my-fetish.net":           {"My-Fetish", false},
	"pissinginaction.com":     {"Pissing-In-Action", false},
	"madsexparty.com":         {"Mad-Sex-Party", true},
	"tyrannized.com":          {"Tyrannized", false},
	"slimewave.com":           {"Slime-Wave", false},
	"orgasmatics.com":         {"Orgasmatics", false},
	"pornstarsathome.com":     {"Pornstars-At-Home", false},
	"leonyaprill.com":         {"Leony-Aprill", false},
	"messy-wrestling.com":     {"Messy-Wrestling", false},
	"guysgocrazy.com":         {"Guys-Go-Crazy", false},
}

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

type requestedKey struct{}

// paceRequest takes one pacer slot for a listing request. The run's first
// request is not delayed even without a pacer on ctx.
func paceRequest(ctx context.Context, delay time.Duration) bool {
	first := !ctx.Value(requestedKey{}).(*atomic.Bool).Swap(true)
	if p := scraper.PacerFrom(ctx); p != nil {
		return p.Wait(ctx)
	}
	if first {
		return ctx.Err() == nil
	}
	return scraper.Pace(ctx, delay)
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	ctx = context.WithValue(ctx, requestedKey{}, new(atomic.Bool))
	videoPaths, failed := s.resolveVideoPaths(ctx, studioURL, opts, out)
	if len(videoPaths) == 0 {
		return
	}

	now := time.Now().UTC()
	workers := scraper.WorkerCount(opts, 4)
	scraper.Debugf(1, "tainster: fetching details with %d workers", workers)

	work := make(chan listingItem)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range work {
				if !scraper.Pace(ctx, opts.Delay) {
					return
				}
				if !s.sendSceneSafe(ctx, item, studioURL, now, out) {
					return
				}
			}
		}()
	}

	seen := map[string]bool{}
	skipped := 0
	for _, vp := range videoPaths {
		if ctx.Err() != nil {
			break
		}
		n, ok := s.walkPath(ctx, vp, opts, out, work, seen, len(videoPaths) == 1)
		skipped += n
		failed = failed || !ok
	}
	close(work)
	wg.Wait()

	if skipped > 0 && !failed && ctx.Err() == nil {
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
		}
	}
}

// sendSceneSafe is sendScene with a panic turned into an Error, since pool
// workers are outside scraper.Go's recovery.
func (s *Scraper) sendSceneSafe(ctx context.Context, item listingItem, studioURL string, now time.Time, out chan<- scraper.SceneResult) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			scraper.Debugf(1, "tainster: panic on %s: %v", item.id, r)
			ok = true
			select {
			case out <- scraper.Error(scraper.ParseError(item.path, fmt.Errorf("panic: %v", r))):
			case <-ctx.Done():
				ok = false
			}
		}
	}()
	return s.sendScene(ctx, item, studioURL, now, out)
}

// sendScene fetches one card's detail page and sends the scene, reporting
// false once ctx has ended. A dead detail page costs the date, runtime,
// description, tags and cast, but the card already names the scene, so it is
// kept, marked, rather than dropped for an authoritative --full Save to delete.
func (s *Scraper) sendScene(ctx context.Context, item listingItem, studioURL string, now time.Time, out chan<- scraper.SceneResult) bool {
	detail, ferr := s.fetchDetail(ctx, item.path)
	if ctx.Err() != nil {
		return false
	}
	scene := buildScene(item, detail, studioURL, now)
	res := scraper.Scene(scene)
	if ferr != nil {
		res = scraper.SceneWithoutDetail(scene, fmt.Errorf("detail %s: %w", item.id, ferr))
	}
	select {
	case out <- res:
	case <-ctx.Done():
		return false
	}
	if detail.dateErr != nil {
		select {
		case out <- scraper.Error(scraper.NonFatal(scraper.ParseError(scene.URL, detail.dateErr))):
		case <-ctx.Done():
			return false
		}
	}
	return true
}

// resolveVideoPaths returns one or more listing paths that contain video_item cards.
// For series channels (Party-Hardcore, Mad-Sex-Party), it expands sub-channels first.
func (s *Scraper) resolveVideoPaths(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) (paths []string, failed bool) {
	u, err := url.Parse(studioURL)
	if err != nil {
		return []string{"/videos/all"}, false
	}
	host := strings.TrimPrefix(u.Hostname(), "www.")

	if host == "sinx.com" || host == "tainster.com" {
		p := strings.TrimRight(u.Path, "/")

		// /channel/{slug}/all → series channel, expand sub-channels
		if m := channelAllRe.FindStringSubmatch(p); m != nil {
			scraper.Debugf(1, "tainster: expanding series channel %s", m[1])
			return s.expandSeriesChannel(ctx, m[1], opts, out)
		}

		if girlsRe.MatchString(p) || tagRe.MatchString(p) || videosRe.MatchString(p) {
			return []string{p}, false
		}
		if p != "" && p != "/" {
			return []string{p}, false
		}
		return []string{"/videos/all"}, false
	}

	if host == "madsexparty.com" {
		// Only the two advertised forms; anything else would silently scrape
		// the Mad-Sex-Party channel under the operator's filtered URL.
		switch p := strings.TrimRight(u.Path, "/"); p {
		case "/videos/all":
			return []string{p}, false
		case "":
		default:
			select {
			case out <- scraper.Error(fmt.Errorf("tainster: %q is not a supported madsexparty.com URL (use / or /videos/all)", u.Path)):
			case <-ctx.Done():
			}
			return nil, true
		}
	}

	if info, ok := subsiteDomains[host]; ok {
		scraper.Debugf(1, "tainster: mapped %s → %s (series=%v)", host, info.slug, info.isSeries)
		if info.isSeries {
			return s.expandSeriesChannel(ctx, info.slug, opts, out)
		}
		return []string{"/" + info.slug}, false
	}

	return []string{"/videos/all"}, false
}

// expandSeriesChannel walks /channel/{slug}/all pages to collect sub-channel slugs,
// returning a path per sub-channel for video collection.
func (s *Scraper) expandSeriesChannel(ctx context.Context, seriesSlug string, opts scraper.ListOpts, out chan<- scraper.SceneResult) (paths []string, failed bool) {
	page := 1
	for {
		if ctx.Err() != nil {
			return paths, true
		}
		if !paceRequest(ctx, opts.Delay) {
			return paths, true
		}
		pageURL := fmt.Sprintf("%s/channel/%s/all?sort=newest&page=%d", s.baseURL, seriesSlug, page)
		slugs, lastPage, err := s.fetchSubChannels(ctx, pageURL)
		if err != nil {
			var se *httpx.StatusError
			if page > 1 && errors.As(err, &se) && se.StatusCode == http.StatusNotFound {
				scraper.Debugf(1, "tainster: sub-channels page %d: 404, stopping", page)
				break
			}
			select {
			case out <- scraper.Error(fmt.Errorf("sub-channels page %d: %w", page, err)):
			case <-ctx.Done():
			}
			return paths, true
		}
		for _, slug := range slugs {
			paths = append(paths, "/"+slug)
		}
		scraper.Debugf(1, "tainster: series %s page %d: %d sub-channels", seriesSlug, page, len(slugs))

		if len(slugs) == 0 || (lastPage > 0 && page >= lastPage) {
			break
		}
		page++
	}
	scraper.Debugf(1, "tainster: series %s: %d total sub-channels", seriesSlug, len(paths))
	return paths, false
}

// walkPath walks one listing path and feeds its unknown cards to the pool. A
// page holding a known card is finished and is the path's last. It returns how
// many known cards it skipped and false if the walk ended on an error.
func (s *Scraper) walkPath(ctx context.Context, basePath string, opts scraper.ListOpts, out chan<- scraper.SceneResult, work chan<- listingItem, seen map[string]bool, estimate bool) (skipped int, ok bool) {
	prevKey := ""
	empty, pagerLast := 0, 0
	for page := 1; ; page++ {
		if ctx.Err() != nil {
			return skipped, false
		}
		if !paceRequest(ctx, opts.Delay) {
			return skipped, false
		}
		pageURL := fmt.Sprintf("%s%s?sort=newest&page=%d", s.baseURL, basePath, page)
		lp, err := s.fetchListingPage(ctx, pageURL)
		if err != nil {
			var se *httpx.StatusError
			if page > 1 && errors.As(err, &se) && se.StatusCode == http.StatusNotFound {
				if pagerLast >= page {
					err = fmt.Errorf("the pager promised %d pages: %w", pagerLast, err)
				} else {
					scraper.Debugf(1, "tainster: listing %s page %d: 404, stopping pagination", basePath, page)
					return skipped, true
				}
			}
			select {
			case out <- scraper.Error(fmt.Errorf("listing %s page %d: %w", basePath, page, err)):
			case <-ctx.Done():
			}
			return skipped, false
		}
		if lp.raw == 0 {
			return skipped, true
		}
		pagerLast = max(pagerLast, lp.lastPage)

		// Cards that all fail to parse leave no IDs for the repeat guard.
		if len(lp.items) == 0 {
			empty++
			if empty >= 3 {
				select {
				case out <- scraper.Error(scraper.ParseError(pageURL, fmt.Errorf("%d pages in a row held cards but none could be parsed", empty))):
				case <-ctx.Done():
				}
				return skipped, false
			}
		} else {
			empty = 0
		}

		// Several paths would need a first page each; one path's pager is enough.
		if page == 1 && estimate && lp.lastPage > 0 {
			select {
			case out <- scraper.Progress(lp.lastPage * len(lp.items)):
			case <-ctx.Done():
				return skipped, false
			}
		}

		// A site that answers a page past its end with the previous page.
		ids := make([]string, len(lp.items))
		for i, it := range lp.items {
			ids[i] = it.id
		}
		key := strings.Join(ids, ",")
		if key != "" && key == prevKey {
			scraper.Debugf(1, "tainster: listing %s page %d repeats the previous page, stopping", basePath, page)
			return skipped, true
		}
		prevKey = key

		known := 0
		for _, it := range lp.items {
			if seen[it.id] {
				// Listed in another sub-channel already: still a stored scene
				// ending this path's walk.
				if opts.Known("tainster", it.id) {
					known++
				}
				continue
			}
			seen[it.id] = true
			if opts.Known("tainster", it.id) {
				known++
				continue
			}
			select {
			case work <- it:
			case <-ctx.Done():
				return skipped, false
			}
		}
		skipped += known
		if known > 0 {
			scraper.Debugf(1, "tainster: %s page %d reached stored scenes, stopping", basePath, page)
			return skipped, true
		}

		if lp.lastPage > 0 && page >= lp.lastPage {
			return skipped, true
		}
	}
}

// --- listing page ---

type listingItem struct {
	id        string
	path      string
	title     string
	thumbnail string
	channel   string
}

var (
	cardRe      = lazyre.New(`(?s)<figure\s+class="\s*video_item\s*"[^>]*>.*?<!-- video block end -->`)
	cardLinkRe  = lazyre.New(`<a\s+href="(/[^"]+/movie/(\d+)/[^"]*)"`)
	cardTitleRe = lazyre.New(`<h3\s+class="title--5"[^>]*>\s*([^<]+?)\s*</h3>`)
	cardThumbRe = lazyre.New(`data-title-image="([^"]+)"`)
	cardChanRe  = lazyre.New(`(?s)video_item--channel-link.*?<a[^>]+href="[^"]*"[^>]*class="link"[^>]*>\s*([^<]+?)\s*</a>`)
	lastPageRe  = lazyre.New(`<li\s+class="last-page">\s*<a\s+href="[^"]*">(\d+)</a>`)
)

type listingPage struct {
	items    []listingItem
	raw      int // cards on the page before any was dropped
	lastPage int
}

func (s *Scraper) fetchListing(ctx context.Context, rawURL string) ([]listingItem, int, error) {
	lp, err := s.fetchListingPage(ctx, rawURL)
	return lp.items, lp.lastPage, err
}

func (s *Scraper) fetchListingPage(ctx context.Context, rawURL string) (listingPage, error) {
	body, err := s.fetchPage(ctx, rawURL)
	if err != nil {
		return listingPage{}, err
	}

	cards := cardRe.FindAll(body, -1)
	items := make([]listingItem, 0, len(cards))
	for _, card := range cards {
		item := listingItem{}
		if m := cardLinkRe.FindSubmatch(card); m != nil {
			item.path = string(m[1])
			item.id = string(m[2])
		} else {
			continue
		}
		if m := cardTitleRe.FindSubmatch(card); m != nil {
			item.title = html.UnescapeString(strings.TrimSpace(string(m[1])))
		}
		if m := cardThumbRe.FindSubmatch(card); m != nil {
			item.thumbnail = string(m[1])
		}
		if m := cardChanRe.FindSubmatch(card); m != nil {
			item.channel = strings.TrimSpace(string(m[1]))
		}
		items = append(items, item)
	}

	lastPage := 0
	if m := lastPageRe.FindSubmatch(body); m != nil {
		lastPage, _ = strconv.Atoi(string(m[1]))
	}

	return listingPage{items: items, raw: len(cards), lastPage: lastPage}, nil
}

// --- sub-channel listing ---

var subChanLinkRe = lazyre.New(`<a\s+href="/([\w][\w-]*)"[^>]*class="item--link"`)

func (s *Scraper) fetchSubChannels(ctx context.Context, rawURL string) ([]string, int, error) {
	body, err := s.fetchPage(ctx, rawURL)
	if err != nil {
		return nil, 0, err
	}

	var slugs []string
	for _, m := range subChanLinkRe.FindAllSubmatch(body, -1) {
		slugs = append(slugs, string(m[1]))
	}

	lastPage := 0
	if m := lastPageRe.FindSubmatch(body); m != nil {
		lastPage, _ = strconv.Atoi(string(m[1]))
	}

	return slugs, lastPage, nil
}

// --- HTTP helper ---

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

// --- detail pages ---

var (
	detailTitleRe  = lazyre.New(`<h1\s+class="title--3">([^<]+)</h1>`)
	detailDateRe   = lazyre.New(`<ul\s+class="video_info-list">\s*<li>(\d{1,2}\s+\w+\s+\d{4})</li>`)
	detailDurRe    = lazyre.New(`<strong>(\d+)\s+minutes</strong>`)
	detailDescRe   = lazyre.New(`(?s)<h5\s+class="title--5 mb10">Description</h5>\s*<p>(.+?)</p>`)
	detailTagRe    = lazyre.New(`(?s)video-page--tag.*?tags-wrap(.*?)</div>\s*</div>`)
	tagLinkRe      = lazyre.New(`<span[^>]*>#?([^<]+)</span>`)
	detailPriceRe  = lazyre.New(`price-format">(\d+)\.<sup>(\d+)</sup>`)
	detailPerfRe   = lazyre.New(`(?s)<figure\s+class="girls-item">.*?<h4[^>]*>([^<]+)</h4>`)
	detailSeriesRe = lazyre.New(`(?s)<ul\s+class="video_info-list">.*?<a[^>]+href="[^"]*"[^>]*>[^<]*<span>([^<]+)</span></a>`)
)

type sceneDetail struct {
	title       string
	date        time.Time
	duration    int
	description string
	tags        []string
	performers  []string
	price       float64
	series      string
	dateErr     error
}

func (s *Scraper) fetchDetail(ctx context.Context, path string) (sceneDetail, error) {
	body, err := s.fetchPage(ctx, s.baseURL+path)
	if err != nil {
		return sceneDetail{}, err
	}
	return parseDetail(body), nil
}

func parseDetail(body []byte) sceneDetail {
	d := sceneDetail{}

	if m := detailTitleRe.FindSubmatch(body); m != nil {
		d.title = html.UnescapeString(strings.TrimSpace(string(m[1])))
	}

	if m := detailDateRe.FindSubmatch(body); m != nil {
		t, err := time.Parse("2 Jan 2006", string(m[1]))
		if err != nil {
			t, err = time.Parse("2 January 2006", string(m[1]))
		}
		if err != nil {
			d.dateErr = fmt.Errorf("date %q: %w", m[1], err)
		} else {
			d.date = t.UTC()
		}
	}

	if m := detailDurRe.FindSubmatch(body); m != nil {
		mins, _ := strconv.Atoi(string(m[1]))
		d.duration = mins * 60
	}

	if m := detailDescRe.FindSubmatch(body); m != nil {
		d.description = html.UnescapeString(strings.TrimSpace(string(m[1])))
	}

	if m := detailTagRe.FindSubmatch(body); m != nil {
		for _, tm := range tagLinkRe.FindAllSubmatch(m[1], -1) {
			tag := strings.TrimSpace(html.UnescapeString(string(tm[1])))
			if tag != "" {
				d.tags = append(d.tags, tag)
			}
		}
	}

	for _, m := range detailPerfRe.FindAllSubmatch(body, -1) {
		name := strings.TrimSpace(html.UnescapeString(string(m[1])))
		if name != "" {
			d.performers = append(d.performers, name)
		}
	}

	matches := detailPriceRe.FindAllSubmatch(body, -1)
	if len(matches) > 0 {
		last := matches[len(matches)-1]
		whole, _ := strconv.Atoi(string(last[1]))
		cents, _ := strconv.Atoi(string(last[2]))
		d.price = float64(whole) + float64(cents)/100.0
	}

	if m := detailSeriesRe.FindSubmatch(body); m != nil {
		d.series = strings.TrimSpace(html.UnescapeString(string(m[1])))
	}

	return d
}

func buildScene(item listingItem, d sceneDetail, studioURL string, now time.Time) models.Scene {
	title := d.title
	if title == "" {
		title = item.title
	}
	scene := models.Scene{
		ID:          item.id,
		SiteID:      siteID,
		StudioURL:   studioURL,
		Title:       title,
		URL:         defaultBase + item.path,
		Thumbnail:   item.thumbnail,
		Duration:    d.duration,
		Date:        d.date,
		Description: d.description,
		Tags:        d.tags,
		Performers:  d.performers,
		Series:      d.series,
		ScrapedAt:   now,
	}
	if item.channel != "" {
		scene.Studio = item.channel
		if d.series == "" {
			scene.Series = item.channel
		}
	}
	if d.price > 0 {
		scene.AddPrice(models.PriceSnapshot{
			Date:    now,
			Regular: d.price,
		})
	}
	return scene
}
