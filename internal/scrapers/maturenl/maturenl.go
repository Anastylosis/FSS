package maturenl

import (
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

// siteBase is a var (not const) so tests can point it at a local httptest server.
var siteBase = "https://www.mature.nl"

const siteID = "maturenl"

type Scraper struct {
	client *http.Client
}

func New() *Scraper {
	return &Scraper{
		client: httpx.NewClient(30 * time.Second),
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() {
	scraper.Register(New())
}

func (s *Scraper) ID() string { return "maturenl" }

func (s *Scraper) Patterns() []string {
	return []string{
		"mature.nl/en/updates",
		"mature.nl/en/model/{id}",
		"mature.nl/en/niche/{id}/{page}/{slug}",
	}
}

var matchRe = lazyre.New(`^https?://(?:www\.)?mature\.nl/en/(updates|model/\d+|niche/\d+)`)

func (s *Scraper) MatchesURL(u string) bool {
	return matchRe.MatchString(u)
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

type urlKind int

const (
	kindUpdates urlKind = iota
	kindModel
	kindNiche
)

var (
	modelURLRe = lazyre.New(`/en/model/(\d+)`)
	nicheURLRe = lazyre.New(`/en/niche/(\d+)`)
	// updatesURLRe is the whole-catalogue listing, the one mode that cannot be empty.
	updatesURLRe = lazyre.New(`^https?://[^/]+/en/updates(?:/|$|\?)`)
)

func classifyURL(u string) (urlKind, string) {
	if m := modelURLRe.FindStringSubmatch(u); m != nil {
		return kindModel, m[1]
	}
	if m := nicheURLRe.FindStringSubmatch(u); m != nil {
		return kindNiche, m[1]
	}
	return kindUpdates, ""
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	kind, id := classifyURL(studioURL)

	switch kind {
	case kindModel:
		s.runModel(ctx, studioURL, id, opts, out)
	case kindNiche:
		s.runPaginated(ctx, studioURL, opts, out, func(page int) string {
			return fmt.Sprintf("%s/en/niche/%s/%d", siteBase, id, page)
		})
	default:
		s.runPaginated(ctx, studioURL, opts, out, func(page int) string {
			return fmt.Sprintf("%s/en/updates/%d", siteBase, page)
		})
	}
}

// paceListing takes one pacer slot for a listing request. The run's first
// request (page 1) is not delayed but still claims a slot, so the next waits.
func paceListing(ctx context.Context, page int, delay time.Duration) bool {
	if page > 1 {
		return scraper.Pace(ctx, delay)
	}
	if p := scraper.PacerFrom(ctx); p != nil {
		return p.Wait(ctx)
	}
	return ctx.Err() == nil
}

func (s *Scraper) runPaginated(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult, pageURL func(int) string) {
	now := time.Now().UTC()
	skipped := 0
	seen := map[string]bool{}

	for page := 1; ; page++ {
		if ctx.Err() != nil {
			return
		}
		if !paceListing(ctx, page, opts.Delay) {
			return
		}
		scraper.Debugf(1, "maturenl: fetching page %d", page)

		body, err := s.fetch(ctx, pageURL(page))
		if err != nil {
			// Past the last page the listing 404s (live-verified: /en/updates/162
			// is the last, 163 is a 404), so every full run reported a failure
			// and was demoted to non-authoritative. Only past page 1 — a 404 on
			// page 1 is a bad niche or model slug and must stay loud.
			if page > 1 && isNotFound(err) {
				scraper.Debugf(1, "maturenl: page %d is past the last page (404) — done", page)
				break
			}
			select {
			case out <- scraper.Error(fmt.Errorf("page %d: %w", page, err)):
			case <-ctx.Done():
			}
			return
		}

		cards := parseListingCards(body)
		if len(cards) == 0 {
			raw := len(gridItemRe.FindAllIndex(body, -1))
			var perr error
			switch {
			case raw > 0:
				perr = errors.New("grid items without an update link")
			case page == 1 && updatesURLRe.MatchString(studioURL):
				perr = errors.New("the catalogue listing returned no updates; the site's markup may have changed")
			}
			if perr != nil {
				select {
				case out <- scraper.Error(fmt.Errorf("page %d: %w", page, scraper.ParseError(pageURL(page), perr))):
				case <-ctx.Done():
					return
				}
			}
			break
		}

		if page == 1 {
			total := estimateTotal(body, len(cards))
			if total > 0 {
				scraper.Debugf(1, "maturenl: %d total scenes", total)
				select {
				case out <- scraper.Progress(total):
				case <-ctx.Done():
					return
				}
			}
		}

		known, fresh := 0, 0
		for _, c := range cards {
			if seen[c.id] {
				continue
			}
			seen[c.id] = true
			fresh++
			if opts.Known(siteID, c.id) {
				known++
				continue
			}

			res := scraper.Scene(cardToScene(c, studioURL, now))
			if c.title == "" {
				scraper.Debugf(1, "maturenl: card %s has no title, fetching detail page", c.id)
				if !scraper.Pace(ctx, opts.Delay) {
					return
				}
				scene, err := s.fetchDetailScene(ctx, studioURL, c.id)
				if ctx.Err() != nil {
					return
				}
				if err != nil {
					// The card has no title, so there is nothing worth storing.
					res = scraper.Error(err)
				} else {
					res = scraper.Scene(scene)
				}
			}
			select {
			case out <- res:
			case <-ctx.Done():
				return
			}
		}
		skipped += known

		if known > 0 {
			scraper.Debugf(1, "maturenl: page %d reached stored scenes, stopping", page)
			break
		}
		if fresh == 0 {
			scraper.Debugf(1, "maturenl: page %d repeats earlier pages, stopping", page)
			return
		}
	}
	if skipped > 0 {
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
		}
	}
}

// runModel extracts update URLs from a model page (sparse cards), then
// fetches each detail page via a worker pool.
func (s *Scraper) runModel(ctx context.Context, studioURL string, modelID string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	if !paceListing(ctx, 1, opts.Delay) {
		return
	}
	body, err := s.fetch(ctx, fmt.Sprintf("%s/en/model/%s", siteBase, modelID))
	if err != nil {
		select {
		case out <- scraper.Error(err):
		case <-ctx.Done():
		}
		return
	}

	ids := parseModelUpdateIDs(body)
	if len(ids) == 0 {
		return
	}

	fresh := ids[:0:0]
	for _, id := range ids {
		if !opts.Known(siteID, id) {
			fresh = append(fresh, id)
		}
	}
	if len(fresh) > 0 {
		select {
		case out <- scraper.Progress(len(fresh)):
		case <-ctx.Done():
			return
		}
	}
	if len(fresh) < len(ids) {
		defer func() {
			if ctx.Err() == nil {
				select {
				case out <- scraper.StoppedEarly():
				case <-ctx.Done():
				}
			}
		}()
	}

	workers := scraper.WorkerCount(opts, 3)
	work := make(chan string)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for updateID := range work {
				if !scraper.Pace(ctx, opts.Delay) {
					return
				}
				scene, ferr := s.fetchDetailScene(ctx, studioURL, updateID)
				if ctx.Err() != nil {
					return
				}
				res := scraper.Scene(scene)
				if ferr != nil {
					// The model page lists no titles, so only the error is sent.
					res = scraper.Error(ferr)
				}
				select {
				case out <- res:
				case <-ctx.Done():
					return
				}
			}
		}()
	}

enqueue:
	for _, uid := range fresh {
		select {
		case work <- uid:
		case <-ctx.Done():
			break enqueue
		}
	}

	close(work)
	wg.Wait()
}

// isNotFound reports whether err is the listing answering 404.
func isNotFound(err error) bool {
	var se *httpx.StatusError
	return errors.As(err, &se) && se.StatusCode == http.StatusNotFound
}

func (s *Scraper) fetch(ctx context.Context, url string) ([]byte, error) {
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

func (s *Scraper) fetchDetailScene(ctx context.Context, studioURL string, updateID string) (models.Scene, error) {
	now := time.Now().UTC()
	url := fmt.Sprintf("%s/en/update/%s", siteBase, updateID)

	body, err := s.fetch(ctx, url)
	if err != nil {
		return models.Scene{}, fmt.Errorf("update %s: %w", updateID, err)
	}

	d := parseDetailPage(body)

	scene := models.Scene{
		ID:          updateID,
		SiteID:      siteID,
		StudioURL:   studioURL,
		Title:       d.title,
		URL:         url,
		Thumbnail:   d.thumbnail,
		Preview:     d.preview,
		Description: d.description,
		Performers:  d.performers,
		Tags:        d.tags,
		Duration:    d.duration,
		Date:        d.date,
		Studio:      d.producer,
		ScrapedAt:   now,
	}
	return scene, nil
}

// --- Listing card parsing (niche/updates pages) ---

type card struct {
	id         string
	title      string
	url        string
	thumbnail  string
	performers []string
	tags       []string
	producer   string
	date       time.Time
}

var (
	gridItemRe  = lazyre.New(`(?s)<div class="grid-item">`)
	updateIDRe  = lazyre.New(`/en/update/(\d+)`)
	cardTitleRe = lazyre.New(`(?s)card-title">\s*<a[^>]*>([^<]+)</a>`)
	thumbRe     = lazyre.New(`data-src="(https?://[^"]*?/cs_en\.jpg[^"]*)"`)
	subtitleRe  = lazyre.New(`(?s)card-subtitle">(.*?)</div>`)
	perfLinkRe  = lazyre.New(`<a\s+href="/en/model/\d+[^"]*">([^<]+)</a>`)
	tagAreaRe   = lazyre.New(`(?s)card-text">\s*<div class="overflow">(.*?)</div>`)
	tagLinkRe   = lazyre.New(`<a\s+href="/en/niche/[^"]*">([^<]+)</a>`)
	metaAreaRe  = lazyre.New(`(?s)card-text fs-small">\s*<div class="overflow">(.*?)</div>`)
	dateRe      = lazyre.New(`(\d{1,2}-\d{1,2}-\d{4})`)
	pageNavRe   = lazyre.New(`(?s)<div class="page-nav">(.*?)</div>`)
	lastPageRe  = lazyre.New(`href="[^"]*?/(\d+)[^"]*"[^>]*>\s*<span[^>]*>&#xE5DD;`)
	stripTagsRe = lazyre.New(`<[^>]+>`)
)

func parseListingCards(body []byte) []card {
	locs := gridItemRe.FindAllIndex(body, -1)
	cards := make([]card, 0, len(locs))

	for i, loc := range locs {
		start := loc[0]
		end := len(body)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		content := body[start:end]
		c := card{}

		if m := updateIDRe.FindSubmatch(content); m != nil {
			c.id = string(m[1])
			c.url = siteBase + "/en/update/" + c.id
		}
		if c.id == "" {
			continue
		}

		if m := cardTitleRe.FindSubmatch(content); m != nil {
			c.title = strings.TrimSpace(html.UnescapeString(string(m[1])))
		}
		if m := thumbRe.FindSubmatch(content); m != nil {
			c.thumbnail = string(m[1])
		}

		if m := subtitleRe.FindSubmatch(content); m != nil {
			for _, pm := range perfLinkRe.FindAllSubmatch(m[1], -1) {
				name := strings.TrimSpace(html.UnescapeString(string(pm[1])))
				if name != "" {
					c.performers = append(c.performers, name)
				}
			}
		}

		tagAreas := tagAreaRe.FindAllSubmatch(content, -1)
		if len(tagAreas) > 0 {
			for _, tm := range tagLinkRe.FindAllSubmatch(tagAreas[0][1], -1) {
				tag := strings.TrimSpace(html.UnescapeString(string(tm[1])))
				if tag != "" {
					c.tags = append(c.tags, tag)
				}
			}
		}

		if m := metaAreaRe.FindSubmatch(content); m != nil {
			meta := stripTagsRe.ReplaceAllString(string(m[1]), "")
			meta = html.UnescapeString(meta)
			meta = strings.TrimSpace(meta)

			if parts := strings.SplitN(meta, "•", 2); len(parts) == 2 {
				c.producer = strings.TrimSpace(parts[0])
				c.date = parseDate(strings.TrimSpace(parts[1]))
			} else if dm := dateRe.FindString(meta); dm != "" {
				c.date = parseDate(dm)
				c.producer = strings.TrimSpace(strings.Replace(meta, dm, "", 1))
				c.producer = strings.TrimRight(c.producer, " •")
			}
		}

		cards = append(cards, c)
	}

	return cards
}

func estimateTotal(body []byte, firstPageCount int) int {
	nav := pageNavRe.FindSubmatch(body)
	if nav == nil {
		return firstPageCount
	}
	if m := lastPageRe.FindSubmatch(nav[1]); m != nil {
		lastPage, _ := strconv.Atoi(string(m[1]))
		if lastPage > 0 {
			return lastPage * firstPageCount
		}
	}
	return firstPageCount
}

func cardToScene(c card, studioURL string, now time.Time) models.Scene {
	scene := models.Scene{
		ID:         c.id,
		SiteID:     siteID,
		StudioURL:  studioURL,
		Title:      c.title,
		URL:        c.url,
		Thumbnail:  c.thumbnail,
		Performers: c.performers,
		Tags:       c.tags,
		Date:       c.date,
		Studio:     c.producer,
		ScrapedAt:  now,
	}
	return scene
}

// --- Detail page parsing (for model URL mode) ---

type detailPage struct {
	title       string
	thumbnail   string
	preview     string
	description string
	performers  []string
	tags        []string
	producer    string
	date        time.Time
	duration    int
}

var (
	detailTitleRe   = lazyre.New(`<h1[^>]*>([^<]+)</h1>`)
	detailThumbRe   = lazyre.New(`poster="(https?://[^"]*?/cs_wide\.jpg[^"]*)"`)
	detailTrailerRe = lazyre.New(`<source\s+src="(https?://[^"]*?trailer[^"]*\.mp4[^"]*)"`)
	detailDateRe    = lazyre.New(`title="Release date">[^<]*</span>\s*<span class="val-m">([^<]+)</span>`)
	detailDurRe     = lazyre.New(`title="Video length">[^<]*</span>\s*<span class="val-m">([^<]+)</span>`)
	detailStarRe    = lazyre.New(`(?s)col-accent">Starring:</span>\s*(.+?)(?:<br|</div)`)
	detailSynRe     = lazyre.New(`(?s)col-accent">Synopsis:</span>\s*(.+?)(?:</div|<br)`)
	detailTagRe     = lazyre.New(`<a[^>]*class="tag"[^>]*>([^<]+)</a>`)
	detailProdRe    = lazyre.New(`(?s)col-accent">Producer:</span>\s*([^<]+)`)
	ageParenRe      = lazyre.New(`\s*\(\d+\)\s*$`)
)

func parseDetailPage(body []byte) detailPage {
	d := detailPage{}

	if m := detailTitleRe.FindSubmatch(body); m != nil {
		d.title = strings.TrimSpace(html.UnescapeString(string(m[1])))
	}
	if m := detailThumbRe.FindSubmatch(body); m != nil {
		d.thumbnail = string(m[1])
	}
	if m := detailTrailerRe.FindSubmatch(body); m != nil {
		d.preview = string(m[1])
	}
	if m := detailDateRe.FindSubmatch(body); m != nil {
		d.date = parseDate(strings.TrimSpace(string(m[1])))
	}
	if m := detailDurRe.FindSubmatch(body); m != nil {
		d.duration = parseutil.ParseDurationColon(strings.TrimSpace(string(m[1])))
	}
	if m := detailStarRe.FindSubmatch(body); m != nil {
		raw := stripTagsRe.ReplaceAllString(string(m[1]), "")
		raw = html.UnescapeString(raw)
		raw = strings.ReplaceAll(raw, "&", ",")
		for _, p := range strings.Split(raw, ",") {
			name := strings.TrimSpace(p)
			name = ageParenRe.ReplaceAllString(name, "")
			if name != "" {
				d.performers = append(d.performers, name)
			}
		}
	}
	if m := detailSynRe.FindSubmatch(body); m != nil {
		d.description = strings.TrimSpace(html.UnescapeString(string(m[1])))
	}
	for _, m := range detailTagRe.FindAllSubmatch(body, -1) {
		tag := strings.TrimSpace(html.UnescapeString(string(m[1])))
		if tag != "" {
			d.tags = append(d.tags, tag)
		}
	}
	if m := detailProdRe.FindSubmatch(body); m != nil {
		d.producer = strings.TrimSpace(html.UnescapeString(string(m[1])))
	}

	return d
}

// --- Model page parsing ---

var modelUpdateRe = lazyre.New(`/en/update/(\d+)`)

func parseModelUpdateIDs(body []byte) []string {
	matches := modelUpdateRe.FindAllSubmatch(body, -1)
	seen := make(map[string]bool, len(matches))
	ids := make([]string, 0, len(matches))
	for _, m := range matches {
		id := string(m[1])
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

// --- Helpers ---

func parseDate(s string) time.Time {
	s = strings.TrimSpace(s)
	t, err := time.Parse("2-1-2006", s)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}
