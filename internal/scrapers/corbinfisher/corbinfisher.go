// Package corbinfisher scrapes the Corbin Fisher tour (corbinfisher.com), a gay
// studio running the ElevatedX "tour" CMS. It walks the public tour listings
// (paginated category pages) and enriches each scene from its /tour/trailers/
// detail page. Authorized open-source metadata scraper (public tour listings).
package corbinfisher

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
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

func init() { scraper.Register(New()) }

const (
	studioName = "Corbin Fisher"
	siteID     = "corbinfisher"
)

// Scraper implements scraper.StudioScraper for corbinfisher.com.
type Scraper struct {
	client *http.Client
	base   string
}

// New returns a Corbin Fisher scraper.
func New() *Scraper {
	return &Scraper{
		client: httpx.NewClient(30 * time.Second),
		base:   "https://www.corbinfisher.com",
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string { return "corbinfisher" }

func (s *Scraper) Patterns() []string {
	return []string{
		"corbinfisher.com",
		"corbinfisher.com/tour/categories/guys/{N}/latest/",
		"corbinfisher.com/tour/models/{Name}.html",
	}
}

var matchRe = lazyre.New(`(?i)^https?://(?:www\.)?corbinfisher\.com(?:/|$)`)

func (s *Scraper) MatchesURL(u string) bool {
	return matchRe.MatchString(u)
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

var (
	// cardStart marks each listing card on a tour listing/model page. Cards are
	// split on it rather than matched to a closing tag: the hover-preview
	// thumbnail nests enough empty divs to end any non-greedy match early.
	cardStart = []byte(`<div class="item item-update">`)
	// cardHrefRe captures the trailer URL inside a card.
	cardHrefRe = lazyre.New(`href="[^"]*?/tour/trailers/([^"]+)\.html"[^>]*?title="([^"]*)"`)
	// cardThumbRe captures the card thumbnail (token-signed CDN URL).
	cardThumbRe = lazyre.New(`class="update_thumb thumbs stdimage"[^>]*?src0_1x="([^"]+)"`)
	// cardPlaceholderRe captures the poster of a hover-preview card.
	cardPlaceholderRe = lazyre.New(`<img src="([^"]+)"[^>]*?class="video_placeholder"`)
	// nextPageRe captures the target of each pagination "next" link.
	nextPageRe = lazyre.New(`href="[^"]*?/tour/categories/guys/(\d+)/latest/" class="next-page"`)
	// cardTimeRe captures "MM:SS Minutes" from the item-meta block.
	cardTimeRe = lazyre.New(`<div class="time">\s*(\d+:\d{2})`)

	// detailTitleRe captures the scene title from the memberInfo header.
	detailTitleRe = lazyre.New(`(?s)<div class="blogSpace memberInfo">\s*<h2>([^<]+)</h2>`)
	// detailDateRe captures the "Added:" date.
	detailDateRe = lazyre.New(`<span>Added:</span>\s*([^|<]+?)\s*\|`)
	// detailDurRe captures "Video Length: MM:SS".
	detailDurRe = lazyre.New(`<span>Video Length:</span>\s*(\d+:\d{2})`)
	// detailFeatBlockRe isolates the "Featuring:" model list.
	detailFeatBlockRe = lazyre.New(`(?s)<div class="modelFeaturing">(.*?)</div>`)
	// detailModelRe captures each model name from the featuring block.
	detailModelRe = lazyre.New(`<a href="[^"]*?/tour/models/[^"]+\.html">([^<]+)</a>`)
	// detailDescRe captures the description paragraph.
	detailDescRe = lazyre.New(`(?s)<div class="description">\s*<h4>[^<]*</h4>\s*<p>(.*?)</p>`)

	// modelPageRe detects a model scenes page (/tour/models/{Name}.html).
	modelPageRe = lazyre.New(`(?i)/tour/models/[^/]+\.html$`)
)

type listItem struct {
	id        string // trailer slug (also the scene ID)
	slug      string
	title     string
	thumbnail string
	duration  int
}

type detailData struct {
	title       string
	date        time.Time
	badDate     string
	duration    int
	performers  []string
	description string
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	if modelPageRe.MatchString(studioURL) {
		scraper.Debugf(1, "corbinfisher: detected model page")
		s.scrapeSinglePage(ctx, studioURL, opts, out)
		return
	}

	s.scrapePaginated(ctx, opts, out)
}

// scrapePaginated walks the main category listing newest-first.
func (s *Scraper) scrapePaginated(ctx context.Context, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	now := time.Now().UTC()
	scraper.Paginate(ctx, opts, "corbinfisher", out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		pageURL := fmt.Sprintf("%s/tour/categories/guys/%d/latest/", s.base, page)
		body, err := s.fetchPage(ctx, pageURL)
		if err != nil {
			return scraper.PageResult{}, err
		}

		items := parseListingPage(body)
		more := hasNextPage(body, page)
		if len(items) == 0 {
			if page == 1 || more {
				return scraper.PageResult{}, scraper.ParseError(pageURL, errNoCards)
			}
			return scraper.PageResult{}, nil
		}

		unknown := s.unknownItems(items, opts)
		fetched := make(map[string]models.Scene, len(unknown))
		details, detailErrs, dateErrs := s.fetchDetails(ctx, unknown, opts, now)
		for id, derr := range dateErrs {
			if detailErrs == nil {
				detailErrs = map[string]error{}
			}
			detailErrs[id] = scraper.NonFatal(derr)
		}
		for _, sc := range details {
			fetched[sc.ID] = sc
		}
		// Stored cards go back as stubs for Paginate to drop and stop on.
		scenes := make([]models.Scene, 0, len(items))
		for _, it := range items {
			if sc, ok := fetched[it.id]; ok {
				scenes = append(scenes, sc)
			} else if opts.Known(siteID, it.id) {
				scenes = append(scenes, models.Scene{ID: it.id, SiteID: siteID})
			}
		}
		return scraper.PageResult{
			Scenes:       scenes,
			Done:         !more,
			DetailErrors: detailErrs,
		}, nil
	})
}

var errNoCards = errors.New("no scene cards found on listing page")

// hasNextPage reports whether the pagination links on page point at page+1.
func hasNextPage(body []byte, page int) bool {
	for _, m := range nextPageRe.FindAllSubmatch(body, -1) {
		if string(m[1]) == strconv.Itoa(page+1) {
			return true
		}
	}
	return false
}

// scrapeSinglePage handles a model page (single page of that model's scenes).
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
		select {
		case out <- scraper.Error(scraper.ParseError(pageURL, errNoCards)):
		case <-ctx.Done():
		}
		return
	}

	scraper.Debugf(1, "corbinfisher: found %d scenes on model page", len(items))
	select {
	case out <- scraper.Progress(len(items)):
	case <-ctx.Done():
		return
	}

	now := time.Now().UTC()
	unknown := s.unknownItems(items, opts)
	scenes, detailErrs, dateErrs := s.fetchDetails(ctx, unknown, opts, now)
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
		if derr, ok := dateErrs[sc.ID]; ok {
			select {
			case out <- scraper.Error(derr):
			case <-ctx.Done():
				return
			}
		}
	}
	if len(unknown) < len(items) && ctx.Err() == nil {
		scraper.Debugf(1, "corbinfisher: known scenes skipped, stopping early")
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
		}
	}
}

// unknownItems drops stored cards so their detail pages are never requested.
func (s *Scraper) unknownItems(items []listItem, opts scraper.ListOpts) []listItem {
	out := make([]listItem, 0, len(items))
	for _, it := range items {
		if !opts.Known(siteID, it.id) {
			out = append(out, it)
		}
	}
	return out
}

func parseListingPage(body []byte) []listItem {
	parts := bytes.Split(body, cardStart)
	items := make([]listItem, 0, len(parts))
	seen := make(map[string]bool)
	for _, card := range parts[min(1, len(parts)):] {
		it, ok := parseCard(card)
		if !ok || seen[it.id] {
			continue
		}
		seen[it.id] = true
		items = append(items, it)
	}
	return items
}

func parseCard(card []byte) (listItem, bool) {
	m := cardHrefRe.FindSubmatch(card)
	if m == nil {
		return listItem{}, false
	}
	it := listItem{
		id:    string(m[1]),
		slug:  string(m[1]),
		title: deslugify(string(m[1])),
	}
	if t := strings.TrimSpace(html.UnescapeString(string(m[2]))); t != "" {
		it.title = t
	}
	if mt := cardThumbRe.FindSubmatch(card); mt != nil {
		it.thumbnail = html.UnescapeString(string(mt[1]))
	} else if mt := cardPlaceholderRe.FindSubmatch(card); mt != nil {
		it.thumbnail = html.UnescapeString(string(mt[1]))
	}
	if md := cardTimeRe.FindSubmatch(card); md != nil {
		it.duration = parseutil.ParseDurationColon(string(md[1]))
	}
	return it, true
}

// deslugify turns a trailer slug ("Fucking-Charlie") into a fallback title.
func deslugify(slug string) string {
	return strings.TrimSpace(strings.ReplaceAll(slug, "-", " "))
}

func (s *Scraper) fetchDetails(ctx context.Context, items []listItem, opts scraper.ListOpts, now time.Time) ([]models.Scene, map[string]error, map[string]error) {
	workers := scraper.WorkerCount(opts, 4)

	scraper.Debugf(1, "corbinfisher: fetching %d details with %d workers", len(items), workers)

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

			detail, err := s.fetchDetail(ctx, s.trailerURL(item.slug))
			results[idx] = enriched{item: item, detail: detail, err: err}
		}(i, it)
	}
	wg.Wait()

	scenes := make([]models.Scene, 0, len(results))
	var errs, dateErrs map[string]error
	for _, r := range results {
		if ctx.Err() != nil {
			break
		}
		if r.item.id == "" {
			continue
		}
		scenes = append(scenes, s.toScene(r.item, r.detail, now))
		if r.err != nil && ctx.Err() == nil {
			if errs == nil {
				errs = make(map[string]error)
			}
			errs[r.item.id] = fmt.Errorf("detail %s: %w", r.item.slug, r.err)
		} else if r.err == nil && r.detail.badDate != "" {
			if dateErrs == nil {
				dateErrs = make(map[string]error)
			}
			dateErrs[r.item.id] = scraper.NonFatal(scraper.ParseError(s.trailerURL(r.item.slug), fmt.Errorf("unreadable date %q", r.detail.badDate)))
		}
	}
	return scenes, errs, dateErrs
}

func (s *Scraper) trailerURL(slug string) string {
	return s.base + "/tour/trailers/" + slug + ".html"
}

func (s *Scraper) fetchDetail(ctx context.Context, rawURL string) (detailData, error) {
	body, err := s.fetchPage(ctx, rawURL)
	if err != nil {
		return detailData{}, err
	}
	return parseDetailPage(body), nil
}

func parseDetailPage(body []byte) detailData {
	var d detailData

	if m := detailTitleRe.FindSubmatch(body); m != nil {
		d.title = html.UnescapeString(strings.TrimSpace(string(m[1])))
	}
	if d.title == "" {
		// Fallback to og:title ("Corbin Fisher - {Title}").
		if og := parseutil.OpenGraph(body); og["title"] != "" {
			t := html.UnescapeString(strings.TrimSpace(og["title"]))
			t = strings.TrimPrefix(t, studioName+" - ")
			d.title = t
		}
	}

	if m := detailDateRe.FindSubmatch(body); m != nil {
		raw := parseutil.StripOrdinalSuffix(strings.TrimSpace(string(m[1])))
		if t, err := parseutil.TryParseDate(raw, "January 2, 2006", "Jan 2, 2006"); err == nil {
			d.date = t.UTC()
		} else if raw != "" {
			d.badDate = raw
		}
	}

	if m := detailDurRe.FindSubmatch(body); m != nil {
		d.duration = parseutil.ParseDurationColon(string(m[1]))
	}

	if block := detailFeatBlockRe.FindSubmatch(body); block != nil {
		seen := make(map[string]bool)
		for _, m := range detailModelRe.FindAllSubmatch(block[1], -1) {
			name := strings.TrimSpace(html.UnescapeString(string(m[1])))
			if name != "" && !seen[name] {
				seen[name] = true
				d.performers = append(d.performers, name)
			}
		}
	}

	if m := detailDescRe.FindSubmatch(body); m != nil {
		d.description = cleanDescription(string(m[1]))
	}

	return d
}

// cleanDescription strips <br> tags and collapses whitespace.
var brRe = lazyre.New(`(?i)<br\s*/?>`)

func cleanDescription(s string) string {
	s = brRe.ReplaceAllString(s, "\n")
	s = html.UnescapeString(s)
	lines := strings.Split(s, "\n")
	var out []string
	for _, ln := range lines {
		if t := strings.TrimSpace(ln); t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, "\n\n")
}

func (s *Scraper) toScene(it listItem, d detailData, now time.Time) models.Scene {
	title := it.title
	if d.title != "" {
		title = d.title
	}
	duration := d.duration
	if duration == 0 {
		duration = it.duration
	}

	return models.Scene{
		ID:          it.id,
		SiteID:      siteID,
		StudioURL:   s.base,
		Studio:      studioName,
		Title:       title,
		URL:         s.trailerURL(it.slug),
		Date:        d.date,
		Description: d.description,
		Thumbnail:   it.thumbnail,
		Performers:  d.performers,
		Duration:    duration,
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
	return httpx.ReadBody(resp.Body)
}
