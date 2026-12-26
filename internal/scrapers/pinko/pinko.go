// Package pinko scrapes Pinko TGirls and Pinko Club, which share one template;
// see docs/scrapers.md.
package pinko

import (
	"context"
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

// SiteConfig describes one Pinko network site.
type SiteConfig struct {
	SiteID     string // stable scraper identifier
	Domain     string // bare hostname for URL matching
	Base       string // scheme + host, no trailing slash
	StudioName string // human-readable studio name
}

var sites = []SiteConfig{
	{SiteID: "pinkotgirls", Domain: "pinkotgirls.com", Base: "https://www.pinkotgirls.com", StudioName: "Pinko TGirls"},
	{SiteID: "pinkoclub", Domain: "pinkoclub.com", Base: "https://www.pinkoclub.com", StudioName: "Pinko Club"},
}

func init() {
	for _, cfg := range sites {
		scraper.Register(New(cfg))
	}
}

// Scraper implements scraper.StudioScraper for one Pinko site.
type Scraper struct {
	cfg     SiteConfig
	Client  *http.Client
	matchRe *regexp.Regexp
}

// maxListingPages is far above any real catalogue; reaching it means the site
// never ends its listing, which is reported rather than walked forever.
const maxListingPages = 5000

var _ scraper.StudioScraper = (*Scraper)(nil)

// New builds a Scraper for the given site config.
func New(cfg SiteConfig) *Scraper {
	dom := regexp.QuoteMeta(cfg.Domain)
	return &Scraper{
		cfg:     cfg,
		Client:  httpx.NewClient(30 * time.Second),
		matchRe: regexp.MustCompile(`^https?://(?:www\.)?` + dom + `(?:/|$)`),
	}
}

func (s *Scraper) ID() string { return s.cfg.SiteID }

func (s *Scraper) Patterns() []string {
	return []string{
		s.cfg.Domain,
		s.cfg.Domain + "/new-video.php",
	}
}

func (s *Scraper) MatchesURL(u string) bool { return s.matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

// card is one entry parsed from a listing page.
type card struct {
	id    string
	url   string
	title string
	thumb string
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	workers := opts.Workers
	if workers <= 0 {
		workers = 4
	}

	work := make(chan card)
	var wg sync.WaitGroup
	scraper.Debugf(1, "%s: fetching detail pages with %d workers", s.cfg.SiteID, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := range work {
				scene, err := s.fetchDetail(ctx, c, studioURL, opts.Delay)
				if err != nil {
					select {
					case out <- scraper.Error(err):
					case <-ctx.Done():
						return
					}
					continue
				}
				select {
				case out <- scraper.Scene(scene):
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(work)
		s.enqueueListing(ctx, opts, out, work)
	}()

	wg.Wait()
}

func (s *Scraper) enqueueListing(ctx context.Context, opts scraper.ListOpts, out chan<- scraper.SceneResult, work chan<- card) {
	prevKey := ""
	for page := 1; ; page++ {
		if ctx.Err() != nil {
			return
		}
		if page > maxListingPages {
			select {
			case out <- scraper.Error(fmt.Errorf("%s: listing still going after %d pages, stopping", s.cfg.SiteID, maxListingPages)):
			case <-ctx.Done():
			}
			return
		}
		if page > 1 && !scraper.Pace(ctx, opts.Delay) {
			return
		}
		pageURL := s.listURL(page)
		scraper.Debugf(1, "%s: fetching listing page %d (%s)", s.cfg.SiteID, page, pageURL)
		body, err := s.fetchPage(ctx, pageURL)
		if err != nil {
			select {
			case out <- scraper.Error(fmt.Errorf("page %d: %w", page, err)):
			case <-ctx.Done():
			}
			return
		}
		cards := s.parseListing(body)
		if len(cards) == 0 && page == 1 {
			select {
			case out <- scraper.Error(scraper.ParseError(pageURL, fmt.Errorf("no listing cards found"))):
			case <-ctx.Done():
			}
			return
		}
		if len(cards) == 0 {
			scraper.Debugf(1, "%s: page %d empty, stopping", s.cfg.SiteID, page)
			return
		}
		// A site that answers past its end with its last page again.
		ids := make([]string, len(cards))
		for i, c := range cards {
			ids[i] = c.id
		}
		key := strings.Join(ids, ",")
		if key == prevKey {
			return
		}
		prevKey = key
		sawKnown := false
		for _, c := range cards {
			if opts.Known(s.cfg.SiteID, c.id) {
				sawKnown = true
				continue
			}
			select {
			case work <- c:
			case <-ctx.Done():
				return
			}
		}
		if sawKnown {
			scraper.Debugf(1, "%s: page %d held known scenes, stopping early", s.cfg.SiteID, page)
			select {
			case out <- scraper.StoppedEarly():
			case <-ctx.Done():
			}
			return
		}
	}
}

func (s *Scraper) listURL(page int) string {
	return fmt.Sprintf("%s/new-video.php?page=%d", s.cfg.Base, page)
}

var cardIDRe = lazyre.New(`^(?:/[a-z]{2})?/[a-z0-9-]+/(\d+)-`)

var modernArticleRe = lazyre.New(`(?s)<article class="card">(.*?)</article>`)

var (
	modernHrefRe  = lazyre.New(`<a href="([^"]+)"`)
	modernThumbRe = lazyre.New(`<img src="(https://img\.pinkocdn\.com/[^"]+)"`)
	modernTitleRe = lazyre.New(`<h3 class="card__title">([^<]*)</h3>`)
)

func (s *Scraper) parseListing(body []byte) []card {
	blocks := modernArticleRe.FindAllString(string(body), -1)
	cards := make([]card, 0, len(blocks))
	seen := map[string]bool{}
	for _, block := range blocks {
		hm := modernHrefRe.FindStringSubmatch(block)
		if hm == nil {
			continue
		}
		href := hm[1]
		idm := cardIDRe.FindStringSubmatch(href)
		if idm == nil {
			continue
		}
		id := idm[1]
		if seen[id] {
			continue
		}
		seen[id] = true
		c := card{id: id, url: s.absURL(href)}
		if tm := modernTitleRe.FindStringSubmatch(block); tm != nil {
			c.title = strings.TrimSpace(html.UnescapeString(tm[1]))
		}
		if thm := modernThumbRe.FindStringSubmatch(block); thm != nil {
			c.thumb = thm[1]
		}
		cards = append(cards, c)
	}
	return cards
}

type detailData struct {
	title       string
	description string
	image       string
	performers  []string
	date        time.Time
	duration    int
}

var (
	titleH1Re   = lazyre.New(`<h1 class="video-title">([^<]*)</h1>`)
	descFullRe  = lazyre.New(`(?s)<span class="video-desc__full">(.*?)</span>`)
	metaBlockRe = lazyre.New(`(?s)<div class="video-meta">(.*?)</div>`)
	dateRe      = lazyre.New(`(\d{2}/\d{2}/\d{4})`)
	durationRe  = lazyre.New(`(\d+)\s*min\b`)
	performerRe = lazyre.New(`<strong>([^<]+)</strong>\s*<a href="/pornostar/[^"]+\.php">View profile`)
	descPRe     = lazyre.New(`(?s)<p class="video-desc"[^>]*>(.*?)</p>`)
	chipRe      = lazyre.New(`(?s)class="performer-chip"[^>]*>.*?<span>([^<]+)</span>`)
)

func parseDetail(body []byte) detailData {
	og := parseutil.OpenGraph(body)
	d := detailData{
		image: strings.TrimSpace(html.UnescapeString(og["og:image"])),
	}
	if m := titleH1Re.FindSubmatch(body); m != nil {
		d.title = strings.TrimSpace(html.UnescapeString(string(m[1])))
	} else if t := strings.TrimSpace(html.UnescapeString(og["og:title"])); t != "" {
		if i := strings.LastIndex(t, " | "); i > 0 {
			t = t[:i]
		}
		d.title = t
	}
	if m := descFullRe.FindSubmatch(body); m != nil {
		d.description = strings.TrimSpace(html.UnescapeString(string(m[1])))
	}
	if d.description == "" {
		if m := descPRe.FindSubmatch(body); m != nil {
			d.description = strings.Join(strings.Fields(html.UnescapeString(string(m[1]))), " ")
		}
	}
	for _, re := range []*lazyre.Regexp{performerRe, chipRe} {
		for _, pm := range re.FindAllSubmatch(body, -1) {
			name := strings.TrimSpace(html.UnescapeString(string(pm[1])))
			if name != "" {
				d.performers = append(d.performers, name)
			}
		}
	}
	if mm := metaBlockRe.FindSubmatch(body); mm != nil {
		block := mm[1]
		if dm := dateRe.FindSubmatch(block); dm != nil {
			if t, err := parseutil.TryParseDate(string(dm[1]), "02/01/2006"); err == nil {
				d.date = t
			}
		}
		if durm := durationRe.FindSubmatch(block); durm != nil {
			if mins, err := strconv.Atoi(string(durm[1])); err == nil {
				d.duration = mins * 60
			}
		}
	}
	return d
}

func (s *Scraper) fetchDetail(ctx context.Context, c card, studioURL string, delay time.Duration) (models.Scene, error) {
	if !scraper.Pace(ctx, delay) {
		return models.Scene{}, ctx.Err()
	}

	scene := models.Scene{
		ID:        c.id,
		SiteID:    s.cfg.SiteID,
		StudioURL: studioURL,
		Title:     c.title,
		URL:       c.url,
		Thumbnail: c.thumb,
		Studio:    s.cfg.StudioName,
		ScrapedAt: time.Now().UTC(),
	}

	body, err := s.fetchPage(ctx, c.url)
	if err != nil {
		return models.Scene{}, fmt.Errorf("detail %s: %w", c.id, err)
	}
	d := parseDetail(body)
	if d.title != "" {
		scene.Title = d.title
	}
	scene.Description = d.description
	if scene.Thumbnail == "" && d.image != "" {
		scene.Thumbnail = d.image
	}
	scene.Performers = d.performers
	if !d.date.IsZero() {
		scene.Date = d.date
	}
	if d.duration > 0 {
		scene.Duration = d.duration
	}
	return scene, nil
}

func (s *Scraper) absURL(u string) string {
	if strings.HasPrefix(u, "http") {
		return u
	}
	if strings.HasPrefix(u, "/") {
		return s.cfg.Base + u
	}
	return s.cfg.Base + "/" + u
}

func (s *Scraper) fetchPage(ctx context.Context, url string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{
		URL:     url,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}
