// Package pinupfiles scrapes pinupfiles.com, a big-bust glamour site running
// a NATS/MJEdge ElevatedX-style tour CMS. It reads the public, paginated tour
// listings (videos only) and enriches each scene from its detail page.
package pinupfiles

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/parseutil"
	"github.com/Anastylosis/FSS/scraper"
)

func init() { scraper.Register(New()) }

const (
	siteID  = "pinupfiles"
	studio  = "Pinup Files"
	baseURL = "https://www.pinupfiles.com"
)

// Scraper implements scraper.StudioScraper for pinupfiles.com.
type Scraper struct {
	Client *http.Client
	base   string
}

// New constructs a Pinup Files scraper.
func New() *Scraper {
	return &Scraper{
		Client: httpx.NewClient(30 * time.Second),
		base:   baseURL,
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"pinupfiles.com",
		"pinupfiles.com/categories/movies/{N}/latest/",
		"pinupfiles.com/models/{slug}.html",
	}
}

var matchRe = lazyre.New(`(?i)^https?://(?:www\.)?pinupfiles\.com(?:/|$)`)

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

var modelPageRe = lazyre.New(`(?i)/models/[^/]+\.html`)

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	if modelPageRe.MatchString(studioURL) {
		scraper.Debugf(1, "pinupfiles: detected model page")
		s.scrapeSinglePage(ctx, studioURL, opts, out)
		return
	}

	scraper.Debugf(1, "pinupfiles: scraping movies listing")
	s.scrapePaginated(ctx, opts, out)
}

// scrapePaginated walks the path-numbered movies listing (newest first).
func (s *Scraper) scrapePaginated(ctx context.Context, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	now := time.Now().UTC()
	skipped, failed, unparsed := 0, false, 0
	seen := map[string]bool{}
	scraper.Paginate(ctx, opts, siteID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		pageURL := fmt.Sprintf("%s/categories/movies/%d/latest/", s.base, page)
		body, err := s.fetchPage(ctx, pageURL)
		if err != nil {
			failed = true
			return scraper.PageResult{}, err
		}

		if len(cardRe.FindAll(body, -1)) == 0 {
			return scraper.PageResult{Done: true, ExpectScenes: page == 1}, nil
		}
		items := parseListingPage(body)
		if len(items) == 0 {
			if unparsed++; unparsed >= 3 {
				failed = true
				return scraper.PageResult{}, scraper.ParseError(pageURL, errors.New("pages in a row held cards but none could be parsed"))
			}
			return scraper.PageResult{Continue: true, Done: !hasNextPage(body)}, nil
		}
		unparsed = 0

		total := 0
		if page == 1 {
			total = maxPageNum(body) * len(items)
		}

		fresh, known := s.splitKnown(items, opts, seen)
		skipped += known
		// A listing that echoes a page carries a next link forever; a page
		// adding no card the walk has not met ends it.
		if len(fresh) == 0 && known == 0 {
			scraper.Debugf(1, "pinupfiles: page %d added no new card, stopping", page)
			return scraper.PageResult{Done: true}, nil
		}
		scenes, detailErrs := s.fetchDetails(ctx, fresh, opts, now, out)
		return scraper.PageResult{
			Scenes:       scenes,
			Total:        total,
			DetailErrors: detailErrs,
			Done:         known > 0 || !hasNextPage(body),
			Continue:     len(scenes) == 0 && known == 0,
		}, nil
	})
	if skipped > 0 && !failed && ctx.Err() == nil {
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
		}
	}
}

// splitKnown drops cards seen earlier in the walk and known stored scenes, so
// no detail request goes out for either.
func (s *Scraper) splitKnown(items []listItem, opts scraper.ListOpts, seen map[string]bool) (fresh []listItem, known int) {
	for _, it := range items {
		if seen[it.id] {
			continue
		}
		seen[it.id] = true
		if opts.Known(siteID, it.id) {
			known++
			continue
		}
		fresh = append(fresh, it)
	}
	return fresh, known
}

// scrapeSinglePage handles a model page: one page of mixed cards, videos only.
func (s *Scraper) scrapeSinglePage(ctx context.Context, pageURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	body, err := s.fetchPage(ctx, pageURL)
	if err != nil {
		select {
		case out <- scraper.Error(err):
		case <-ctx.Done():
		}
		return
	}

	items := parseListingPage(body)
	if len(items) == 0 {
		return
	}

	scraper.Debugf(1, "pinupfiles: found %d videos on model page", len(items))
	select {
	case out <- scraper.Progress(len(items)):
	case <-ctx.Done():
		return
	}

	now := time.Now().UTC()
	fresh, known := s.splitKnown(items, opts, map[string]bool{})
	scenes, detailErrs := s.fetchDetails(ctx, fresh, opts, now, out)
	for _, sc := range scenes {
		res := scraper.Scene(sc)
		if derr, ok := detailErrs[sc.ID]; ok {
			res = scraper.SceneWithoutDetail(sc, derr)
		}
		select {
		case out <- res:
		case <-ctx.Done():
			return
		}
	}
	if known > 0 && ctx.Err() == nil {
		scraper.Debugf(1, "pinupfiles: hit known ID, stopping early")
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
		}
	}
}

// ---- listing parsing ----

var (
	// cardRe captures a single video card. Photo cards use item-photo and are
	// excluded by requiring item-video in the class list.
	cardRe = lazyre.New(`(?s)<div class="item-update[^"]*\bitem-video\b[^"]*">.*?</div><!--//item-->`)

	// cardLinkRe pulls the /trailers/{slug}.html detail link and its title.
	cardLinkRe = lazyre.New(`<a href="https?://[^"]*?/trailers/([^"]+)\.html" title="([^"]*)" class="item-thumb-link"`)

	// cardThumbRe pulls the real (non-placeholder) thumbnail from src0_1x.
	cardThumbRe = lazyre.New(`class="update_thumb thumbs stdimage"[^>]*?src0_1x="([^"]+)"`)

	// cardDateDurRe pulls "MM:SS | <i ...></i> Mon D, YYYY" from item-date.
	cardDateDurRe = lazyre.New(`(?s)<div class="item-date">\s*([0-9:]+)\s*\|[^>]*></i>\s*([A-Za-z]{3,} \d{1,2}, \d{4})`)

	// cardStarsRe matches the item-stars block; filled stars are counted below.
	cardStarsRe = lazyre.New(`(?s)<div class="item-stars">(.*?)</div>`)

	// cardModelRe pulls each performer from /models/{slug}.html links in the card.
	cardModelRe = lazyre.New(`<a href="https?://[^"]*?/models/[^"]+\.html">([^<]+)</a>`)

	starRe = lazyre.New(`fa-star\b`)

	// pageNumRe finds /categories/movies/{N}/latest/ links for total estimation.
	pageNumRe = lazyre.New(`/categories/movies/(\d+)/latest/`)

	// nextPageRe detects the "next page" control in the pager.
	nextPageRe = lazyre.New(`class="next"`)
)

type listItem struct {
	id         string
	url        string
	title      string
	thumbnail  string
	performers []string
	date       time.Time
	duration   int
	likes      int
	badDate    string
}

func parseListingPage(body []byte) []listItem {
	cards := cardRe.FindAll(body, -1)
	items := make([]listItem, 0, len(cards))
	for _, card := range cards {
		if it, ok := parseCard(card); ok {
			items = append(items, it)
		}
	}
	return items
}

func parseCard(card []byte) (listItem, bool) {
	m := cardLinkRe.FindSubmatch(card)
	if m == nil {
		return listItem{}, false
	}

	it := listItem{
		id:    string(m[1]),
		url:   "/trailers/" + string(m[1]) + ".html",
		title: cleanText(string(m[2])),
	}

	if mThumb := cardThumbRe.FindSubmatch(card); mThumb != nil {
		it.thumbnail = html.UnescapeString(string(mThumb[1]))
	}

	if mDD := cardDateDurRe.FindSubmatch(card); mDD != nil {
		it.duration = parseutil.ParseDurationColon(string(mDD[1]))
		if t, err := parseutil.TryParseDate(strings.TrimSpace(string(mDD[2])), "Jan 2, 2006", "January 2, 2006"); err == nil {
			it.date = t.UTC()
		} else {
			it.badDate = string(mDD[2])
		}
	}

	if mStars := cardStarsRe.FindSubmatch(card); mStars != nil {
		it.likes = len(starRe.FindAll(mStars[1], -1))
	}

	for _, mp := range cardModelRe.FindAllSubmatch(card, -1) {
		name := cleanText(string(mp[1]))
		if name != "" {
			it.performers = append(it.performers, name)
		}
	}

	return it, true
}

func maxPageNum(body []byte) int {
	maxPage := 1
	for _, m := range pageNumRe.FindAllSubmatch(body, -1) {
		n := 0
		for _, c := range m[1] {
			n = n*10 + int(c-'0')
		}
		if n > maxPage {
			maxPage = n
		}
	}
	return maxPage
}

func hasNextPage(body []byte) bool { return nextPageRe.Match(body) }

// ---- detail parsing ----

var (
	detailTitleRe = lazyre.New(`(?s)<h1>([^<]+)</h1>`)
	detailDescRe  = lazyre.New(`(?s)<h3>Description:</h3>\s*(.*?)\s*</div>`)
	detailRuntime = lazyre.New(`(?s)<strong>Runtime:</strong>\s*([0-9:]+)`)
	detailAddedRe = lazyre.New(`(?s)<strong>Added:</strong>\s*([A-Za-z]+ \d{1,2}, \d{4})`)
	detailTagsRe  = lazyre.New(`(?s)<h3>Tags:</h3>\s*<ul class="tags">(.*?)</ul>`)
	tagLinkRe     = lazyre.New(`<a href="[^"]*">([^<]+)</a>`)
	tagStripRe    = lazyre.New(`<[^>]+>`)
)

type detailData struct {
	title       string
	description string
	duration    int
	date        time.Time
	hasDate     bool
	badDate     string
	tags        []string
}

func parseDetailPage(body []byte) detailData {
	var d detailData

	if m := detailTitleRe.FindSubmatch(body); m != nil {
		d.title = cleanText(string(m[1]))
	}

	if m := detailDescRe.FindSubmatch(body); m != nil {
		text := tagStripRe.ReplaceAll(m[1], []byte(" "))
		d.description = cleanText(string(text))
	}

	if m := detailRuntime.FindSubmatch(body); m != nil {
		d.duration = parseutil.ParseDurationColon(string(m[1]))
	}

	if m := detailAddedRe.FindSubmatch(body); m != nil {
		if t, err := parseutil.TryParseDate(strings.TrimSpace(string(m[1])), "January 2, 2006", "Jan 2, 2006"); err == nil {
			d.date = t.UTC()
			d.hasDate = true
		} else {
			d.badDate = string(m[1])
		}
	}

	if m := detailTagsRe.FindSubmatch(body); m != nil {
		seen := make(map[string]bool)
		for _, tm := range tagLinkRe.FindAllSubmatch(m[1], -1) {
			tag := cleanText(string(tm[1]))
			if tag != "" && !seen[tag] {
				seen[tag] = true
				d.tags = append(d.tags, tag)
			}
		}
	}

	return d
}

// ---- detail fetch (worker pool) ----

func (s *Scraper) fetchDetails(ctx context.Context, items []listItem, opts scraper.ListOpts, now time.Time, out chan<- scraper.SceneResult) ([]models.Scene, map[string]error) {
	workers := scraper.WorkerCount(opts, 4)
	scraper.Debugf(1, "pinupfiles: fetching %d details with %d workers", len(items), workers)

	type enriched struct {
		item   listItem
		detail detailData
		err    error
	}

	results := make([]enriched, len(items))
	var wg sync.WaitGroup
	sem := make(chan struct{}, workers)

	for i, it := range items {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(idx int, item listItem) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			if !scraper.Pace(ctx, opts.Delay) {
				return
			}

			body, err := s.fetchPage(ctx, s.base+item.url)
			if err != nil {
				results[idx] = enriched{item: item, err: fmt.Errorf("detail %s: %w", item.id, err)}
				return
			}
			results[idx] = enriched{item: item, detail: parseDetailPage(body)}
		}(i, it)
	}
	wg.Wait()

	var scenes []models.Scene
	var detailErrs map[string]error
	for _, r := range results {
		if ctx.Err() != nil {
			break
		}
		if r.item.id == "" {
			continue
		}
		sc, dateErr := toScene(s.base, r.item, r.detail, now)
		scenes = append(scenes, sc)
		if r.err != nil {
			if detailErrs == nil {
				detailErrs = map[string]error{}
			}
			detailErrs[sc.ID] = r.err
		} else if dateErr != nil {
			select {
			case out <- scraper.Error(scraper.NonFatal(scraper.ParseError(sc.URL, dateErr))):
			case <-ctx.Done():
			}
		}
	}
	return scenes, detailErrs
}

func toScene(base string, it listItem, d detailData, now time.Time) (models.Scene, error) {
	title := it.title
	if title == "" {
		title = d.title
	}

	date := it.date
	if date.IsZero() && d.hasDate {
		date = d.date
	}

	duration := it.duration
	if duration == 0 {
		duration = d.duration
	}

	var dateErr error
	if date.IsZero() && (it.badDate != "" || d.badDate != "") {
		dateErr = fmt.Errorf("unreadable date %q", it.badDate+d.badDate)
	}

	return models.Scene{
		ID:          it.id,
		SiteID:      siteID,
		StudioURL:   base,
		Title:       title,
		URL:         base + it.url,
		Date:        date,
		Description: d.description,
		Thumbnail:   it.thumbnail,
		Performers:  it.performers,
		Tags:        d.tags,
		Duration:    duration,
		Likes:       it.likes,
		Studio:      studio,
		ScrapedAt:   now,
	}, dateErr
}

func (s *Scraper) fetchPage(ctx context.Context, raw string) ([]byte, error) {
	if _, err := url.Parse(raw); err != nil {
		return nil, err
	}
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{
		URL:     raw,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

func cleanText(s string) string {
	return strings.TrimSpace(html.UnescapeString(strings.Join(strings.Fields(s), " ")))
}
