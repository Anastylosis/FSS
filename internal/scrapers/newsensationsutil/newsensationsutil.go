package newsensationsutil

import (
	"context"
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
	"github.com/Anastylosis/FSS/scraper"
)

// RecommendedDelay is the minimum delay between page fetches at which
// New Sensations' NATS tour does not rate-limit. It is **not** silently
// enforced — the operator's `opts.Delay` is always honoured — but
// `WarnDelayBelow` will surface a one-shot stderr warning when the
// configured delay is lower.
const RecommendedDelay = 500 * time.Millisecond

type SiteConfig struct {
	SiteID     string
	Domain     string
	SiteBase   string
	TourPrefix string
	StudioName string
	AltDomains []string
}

type Scraper struct {
	cfg     SiteConfig
	client  *http.Client
	matchRe *regexp.Regexp
	modelRe *regexp.Regexp
}

func New(cfg SiteConfig) *Scraper {
	pattern := regexp.QuoteMeta(cfg.Domain)
	for _, alt := range cfg.AltDomains {
		pattern += "|" + regexp.QuoteMeta(alt)
	}
	re := regexp.MustCompile(`^https?://(?:www\.)?(?:` + pattern + `)(?:/|$)`)

	// Model pages appear both prefixed (sister sites: /tour_x/models/) and
	// prefix-less (site-canonical, e.g. newsensations.com/models/jane.html,
	// live-verified). Match either so the canonical form isn't mistaken for the
	// full catalogue.
	modelRe := regexp.MustCompile(`/(?:` + regexp.QuoteMeta(cfg.TourPrefix) + `/)?models/`)

	return &Scraper{
		cfg:     cfg,
		client:  httpx.NewClient(30 * time.Second),
		matchRe: re,
		modelRe: modelRe,
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string { return s.cfg.SiteID }

func (s *Scraper) Patterns() []string {
	tp := s.cfg.TourPrefix
	return []string{
		s.cfg.Domain,
		s.cfg.Domain + "/" + tp + "/categories/movies_{page}_d.html",
		s.cfg.Domain + "/" + tp + "/models/{name}.html",
		s.cfg.Domain + "/" + tp + "/categories/{category}_{page}_d.html",
	}
}

func (s *Scraper) MatchesURL(u string) bool { return s.matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

type workItem struct {
	url        string
	id         string
	title      string
	performers []string
	thumb      string
	preview    string
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	scraper.WarnDelayBelow(s.cfg.SiteID, opts.Delay, RecommendedDelay)

	cfg := scraper.CrawlConfig[workItem]{
		SiteID:  s.cfg.SiteID,
		Workers: 4,
		CardID:  func(w workItem) string { return w.id },
		Detail: func(ctx context.Context, w workItem) (models.Scene, error) {
			return s.fetchDetail(ctx, w, studioURL)
		},
	}

	if s.modelRe.MatchString(studioURL) {
		scraper.Debugf(1, "%s: detected model page", s.cfg.SiteID)
		cfg.ListPage = func(ctx context.Context, _ int) (scraper.CrawlPage[workItem], error) {
			items, raw, err := s.parseListingPage(ctx, studioURL)
			return scraper.CrawlPage[workItem]{Cards: items, Raw: raw, Done: true}, err
		}
		scraper.Crawl(ctx, opts, out, cfg)
		return
	}

	category, sort := "movies", dateSort
	if m := catRe.FindStringSubmatch(studioURL); m != nil {
		scraper.Debugf(1, "%s: detected category filter: %s", s.cfg.SiteID, m[1])
		category, sort = m[1], m[3]
	} else {
		scraper.WarnURLFallthrough(s.cfg.SiteID, studioURL)
	}

	// A known-scene stop only means anything under a date sort; the template
	// also offers `_n` (alphabetical) and `_p` (popularity), where it would
	// truncate the catalogue at whichever stored scene sorts first. Those
	// walks drop stored cards here instead, so the walk never stops on one.
	walkAll := sort != dateSort
	if walkAll {
		scraper.Debugf(1, "%s: %q sort is not date-ordered, walking the whole listing", s.cfg.SiteID, sort)
		known := opts
		opts.KnownIDs = nil
		opts.KnownScenes = nil
		skipped := false
		cfg.ListPage = s.unorderedPages(category, sort, known, opts.Delay, &skipped)
		scraper.Crawl(ctx, opts, out, cfg)
		// Stored cards were left out, so what was sent is not the whole listing.
		if skipped && ctx.Err() == nil {
			select {
			case out <- scraper.StoppedEarly():
			case <-ctx.Done():
			}
		}
		return
	}

	cfg.ListPage = func(ctx context.Context, page int) (scraper.CrawlPage[workItem], error) {
		items, raw, err := s.parseListingPage(ctx, s.categoryURL(category, page, sort))
		// "movies" is the studio's whole catalogue; other categories may be empty.
		return scraper.CrawlPage[workItem]{Cards: items, Raw: raw, ExpectScenes: category == "movies"}, err
	}
	scraper.Crawl(ctx, opts, out, cfg)
}

func (s *Scraper) categoryURL(category string, page int, sort string) string {
	return fmt.Sprintf("%s/%s/categories/%s_%d_%s.html", s.cfg.SiteBase, s.cfg.TourPrefix, category, page, sort)
}

// unorderedPages lists a category in a sort where a stored scene ends nothing.
// A page whose cards are all stored is read through to the next one inside the
// same call, so Crawl neither stops nor counts it as an unparseable page.
func (s *Scraper) unorderedPages(category, sort string, known scraper.ListOpts, delay time.Duration, skipped *bool) func(context.Context, int) (scraper.CrawlPage[workItem], error) {
	next := 1
	sawCards := false
	seenPages := map[string]bool{}
	return func(ctx context.Context, _ int) (scraper.CrawlPage[workItem], error) {
		for first := true; ; first = false {
			if !first && !scraper.Pace(ctx, delay) {
				return scraper.CrawlPage[workItem]{}, ctx.Err()
			}
			page := next
			if page > maxUnorderedPages {
				return scraper.CrawlPage[workItem]{}, scraper.ParseError(s.categoryURL(category, page, sort),
					fmt.Errorf("no end to the listing after %d pages", maxUnorderedPages))
			}
			next++
			items, raw, err := s.parseListingPage(ctx, s.categoryURL(category, page, sort))
			if err != nil {
				return scraper.CrawlPage[workItem]{}, err
			}
			expect := category == "movies" && !sawCards
			if raw == 0 {
				return scraper.CrawlPage[workItem]{ExpectScenes: expect}, nil
			}
			sawCards = true
			ids := make([]string, len(items))
			for i, it := range items {
				ids[i] = it.id
			}
			if key := strings.Join(ids, "\x00"); key != "" {
				if seenPages[key] {
					scraper.Debugf(1, "%s: page %d repeats an earlier page, the listing's end", s.cfg.SiteID, page)
					return scraper.CrawlPage[workItem]{}, nil
				}
				seenPages[key] = true
			}
			fresh := items[:0:0]
			for _, it := range items {
				if known.Known(s.cfg.SiteID, it.id) {
					*skipped = true
					continue
				}
				fresh = append(fresh, it)
			}
			unparsed := raw - len(items)
			if len(fresh) == 0 && unparsed == 0 {
				continue
			}
			return scraper.CrawlPage[workItem]{Cards: fresh, Raw: len(fresh) + unparsed, ExpectScenes: expect}, nil
		}
	}
}

// maxUnorderedPages bounds an unordered-sort walk, whose pages Crawl never
// sees while they are all stored.
var maxUnorderedPages = 5000

// dateSort is the ElevatedX listing suffix for newest-first.
const dateSort = "d"

var (
	videoThumbRe = lazyre.New(`videothumb_(\d+)`)
	titleRe      = lazyre.New(`<h4><a\s+href="([^"]+)">([^<]+)</a></h4>`)
	performersRe = lazyre.New(`(?s)<span class="tour_update_models">(.*?)</span>`)
	performerRe  = lazyre.New(`>([^<]+)</a>`)
	thumbRe      = lazyre.New(`data-src="([^"]+)"`)
	previewRe    = lazyre.New(`src="([^"]*\.mp4[^"]*)"`)

	catRe = lazyre.New(`/categories/([A-Za-z0-9_-]+)_(\d+)_([dnopuz])\.html`)
)

func (s *Scraper) parseListingPage(ctx context.Context, pageURL string) (items []workItem, raw int, err error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     pageURL,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := httpx.ReadBody(resp.Body)
	if err != nil {
		return nil, 0, err
	}
	html := string(body)

	blocks := SplitVideoBlocks(html)

	for _, block := range blocks {
		item := s.parseVideoBlock(block)
		if item.id == "" || item.url == "" {
			continue
		}
		items = append(items, item)
	}

	return items, len(blocks), nil
}

func SplitVideoBlocks(page string) []string {
	ids := videoThumbRe.FindAllStringSubmatchIndex(page, -1)
	if len(ids) == 0 {
		return nil
	}

	var blocks []string
	for i, loc := range ids {
		start := loc[0]
		var end int
		if i+1 < len(ids) {
			end = ids[i+1][0]
		} else {
			end = len(page)
		}
		blocks = append(blocks, page[start:end])
	}
	return blocks
}

func (s *Scraper) parseVideoBlock(block string) workItem {
	var item workItem

	if m := videoThumbRe.FindStringSubmatch(block); m != nil {
		item.id = m[1]
	}

	if m := titleRe.FindStringSubmatch(block); m != nil {
		item.url = s.absoluteURL(m[1])
		item.title = html.UnescapeString(m[2])
	}

	if m := performersRe.FindStringSubmatch(block); m != nil {
		matches := performerRe.FindAllStringSubmatch(m[1], -1)
		for _, pm := range matches {
			item.performers = append(item.performers, strings.TrimSpace(pm[1]))
		}
	}

	if m := thumbRe.FindStringSubmatch(block); m != nil {
		item.thumb = m[1]
	}

	if m := previewRe.FindStringSubmatch(block); m != nil {
		item.preview = html.UnescapeString(strings.TrimSpace(m[1]))
	}

	return item
}

var (
	detailDateRe     = lazyre.New(`(?si)class="sceneDateP"><span>(\d{2}/\d{2}/\d{4}),</span>.*?(\d+)(?:\s|&nbsp;)*min`)
	detailDescRe     = lazyre.New(`(?s)Description:</span>\s*(?:<h2[^>]*>)?\s*(.*?)\s*(?:</h2>|</p>)`)
	detailKeywordsRe = lazyre.New(`<meta\s+name="keywords"\s+content="([^"]*)"`)
)

func (s *Scraper) fetchDetail(ctx context.Context, item workItem, studioURL string) (models.Scene, error) {
	// A failed detail still yields the scene the listing card gives.
	base := models.Scene{
		ID:         item.id,
		SiteID:     s.cfg.SiteID,
		StudioURL:  studioURL,
		Title:      item.title,
		URL:        item.url,
		Thumbnail:  item.thumb,
		Preview:    item.preview,
		Performers: item.performers,
		Studio:     s.cfg.StudioName,
		ScrapedAt:  time.Now().UTC(),
	}

	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     item.url,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return base, fmt.Errorf("detail %s: %w", item.url, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := httpx.ReadBody(resp.Body)
	if err != nil {
		return base, fmt.Errorf("reading detail %s: %w", item.url, err)
	}
	page := string(body)

	var date time.Time
	var duration int
	var dateErr error
	if m := detailDateRe.FindStringSubmatch(page); m != nil {
		var err error
		if date, err = time.Parse("01/02/2006", m[1]); err != nil {
			dateErr = scraper.NonFatal(scraper.ParseError(item.url, fmt.Errorf("unreadable date %q", m[1])))
		}
		duration, _ = strconv.Atoi(m[2])
		duration *= 60
	}

	var description string
	if m := detailDescRe.FindStringSubmatch(page); m != nil && m[1] != "" {
		description = html.UnescapeString(strings.TrimSpace(m[1]))
	}

	tags, series := s.extractTagsAndSeries(page)

	now := time.Now().UTC()
	return models.Scene{
		ID:          item.id,
		SiteID:      s.cfg.SiteID,
		StudioURL:   studioURL,
		Title:       item.title,
		URL:         item.url,
		Date:        date.UTC(),
		Description: description,
		Thumbnail:   item.thumb,
		Preview:     item.preview,
		Performers:  item.performers,
		Studio:      s.cfg.StudioName,
		Tags:        tags,
		Series:      series,
		Duration:    duration,
		ScrapedAt:   now,
	}, dateErr
}

func (s *Scraper) extractTagsAndSeries(page string) ([]string, string) {
	m := detailKeywordsRe.FindStringSubmatch(page)
	if m == nil {
		return nil, ""
	}

	skip := map[string]bool{
		"4K": true, "Updates": true, "Movies": true, "Photos": true,
		"Interactive Toys": true,
	}
	skip[s.cfg.StudioName] = true
	skip[s.cfg.Domain] = true
	domainUpper := strings.ToUpper(s.cfg.Domain[:1]) + s.cfg.Domain[1:]
	skip[domainUpper] = true
	if s.cfg.Domain != "newsensations.com" {
		skip["New Sensations"] = true
		skip["NewSensations.com"] = true
	}

	var tags []string
	var series string
	parts := strings.Split(m[1], ",")
	for _, p := range parts {
		tag := strings.TrimSpace(p)
		if tag == "" {
			continue
		}
		if strings.HasSuffix(tag, ".com") {
			continue
		}
		if skip[tag] {
			continue
		}
		tags = append(tags, tag)
	}

	for _, p := range parts {
		p = strings.TrimSpace(p)
		if strings.Contains(p, "#") {
			series = strings.TrimSpace(strings.Split(p, "#")[0])
			break
		}
	}

	return tags, series
}

func (s *Scraper) absoluteURL(href string) string {
	if strings.HasPrefix(href, "http") {
		return href
	}
	return s.cfg.SiteBase + "/" + strings.TrimPrefix(href, "/")
}
