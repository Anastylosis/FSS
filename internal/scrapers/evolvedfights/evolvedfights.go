// Package evolvedfights scrapes ElevatedX tour sites that use the "latestUpdateB"
// card template (data-setid cards, /scenes/{slug}_vids.html detail URLs, a
// videoInfo block carrying the date and runtime). Evolved Fights and Candy
// Glitter share this exact template. (Evolved Fights Lez uses the older
// updateItem template and is handled by darkreachupdateitemutil instead.)
package evolvedfights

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

type siteConfig struct {
	SiteID  string
	Studio  string
	Base    string // e.g. https://evolvedfights.com (no trailing slash)
	Listing string // listing stem: "updates" or "movies"
	Sort    string // sort suffix: "p" (popular) or "d" (date)
}

var sites = []siteConfig{
	{"evolvedfights", "Evolved Fights", "https://evolvedfights.com", "updates", "p"},
	{"candyglitter", "Candy Glitter", "https://candyglitterclips.com", "movies", "d"},
}

const detailWorkers = 6

type Scraper struct {
	cfg     siteConfig
	client  *http.Client
	matchRe *regexp.Regexp
	base    string // overridable for tests
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func newScraper(cfg siteConfig) *Scraper {
	host := strings.TrimPrefix(strings.TrimPrefix(cfg.Base, "https://"), "http://")
	escaped := strings.ReplaceAll(host, ".", `\.`)
	return &Scraper{
		cfg:     cfg,
		client:  httpx.NewClient(30 * time.Second),
		matchRe: regexp.MustCompile(`^https?://(?:www\.)?` + escaped + `(?:/|$)`),
		base:    cfg.Base,
	}
}

func init() {
	for _, cfg := range sites {
		scraper.Register(newScraper(cfg))
	}
}

func (s *Scraper) ID() string { return s.cfg.SiteID }

func (s *Scraper) Patterns() []string {
	host := strings.TrimPrefix(strings.TrimPrefix(s.cfg.Base, "https://"), "http://")
	return []string{host, host + "/categories/" + s.cfg.Listing + "_{N}_" + s.cfg.Sort + ".html"}
}

func (s *Scraper) MatchesURL(u string) bool { return s.matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, _ string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	s.run(ctx, opts, out)
	return out, nil
}

// run starts the walk in its own goroutine, which closes out.
func (s *Scraper) run(ctx context.Context, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	scraper.Go(ctx, out, func() { s.crawl(ctx, opts, out) })
}

func (s *Scraper) crawl(ctx context.Context, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	now := time.Now().UTC()
	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[card]{
		SiteID:  s.cfg.SiteID,
		Workers: detailWorkers,
		// The popularity sort mixes stored and new scenes on every page, so
		// only a page of nothing but stored scenes ends the walk.
		EndOnAllKnownPage: s.cfg.Sort == "p",
		CardID:            func(c card) string { return c.id },
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[card], error) {
			scraper.Debugf(1, "%s: fetching listing page %d", s.cfg.SiteID, page)
			body, err := s.get(ctx, s.listingURL(page))
			if err != nil {
				return scraper.CrawlPage[card]{}, err
			}
			return scraper.CrawlPage[card]{
				Cards:        parseListing(body),
				Raw:          len(cardSplitRe.FindAllIndex(body, -1)),
				ExpectScenes: true,
			}, nil
		},
		Detail: func(ctx context.Context, c card) (models.Scene, error) {
			sc, bad, err := s.toScene(ctx, c, now)
			if err == nil && bad != "" {
				err = scraper.NonFatal(scraper.ParseError(c.url, fmt.Errorf("unparsable release date %q", bad)))
			}
			return sc, err
		},
	})
}

func (s *Scraper) listingURL(page int) string {
	return fmt.Sprintf("%s/categories/%s_%d_%s.html", s.base, s.cfg.Listing, page, s.cfg.Sort)
}

// toScene returns the listing-only scene together with the error when the
// detail page cannot be fetched, and the date text when one was present but
// would not parse.
func (s *Scraper) toScene(ctx context.Context, c card, now time.Time) (sc models.Scene, badDate string, err error) {
	sc = models.Scene{
		ID:         c.id,
		SiteID:     s.cfg.SiteID,
		StudioURL:  s.cfg.Base,
		Title:      c.title,
		URL:        c.url,
		Studio:     s.cfg.Studio,
		Thumbnail:  s.absURL(c.thumb),
		Performers: c.performers,
		ScrapedAt:  now,
	}
	body, err := s.get(ctx, s.rebase(c.url))
	if err != nil {
		return sc, "", fmt.Errorf("detail %s: %w", c.url, err)
	}
	if d := parseDetailDate(body); !d.IsZero() {
		sc.Date = d
	} else {
		badDate = unparsableDate(body)
	}
	sc.Duration = parseDetailDuration(body)
	sc.Description = parseDetailDescription(body)
	return sc, badDate, nil
}

func (s *Scraper) get(ctx context.Context, u string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     u,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

type card struct {
	id         string
	title      string
	url        string
	thumb      string
	performers []string
}

var (
	cardSplitRe = lazyre.New(`class="latestUpdateB"`)
	setIDRe     = lazyre.New(`data-setid="(\d+)"`)
	titleRe     = lazyre.New(`(?s)<h4 class="link_bright">\s*<a[^>]*href="([^"]+)"[^>]*>(.*?)</a>`)
	thumbRe     = lazyre.New(`src0_1x="([^"]+)"`)
	infoLinkRe  = lazyre.New(`<a class="link_bright infolink"[^>]*>([^<]+)</a>`)
	vidsURLRe   = lazyre.New(`/scenes/[^"]+_vids\.html`)
)

func parseListing(body []byte) []card {
	html := string(body)
	idxs := cardSplitRe.FindAllStringIndex(html, -1)
	var cards []card
	seen := map[string]bool{}
	for i, loc := range idxs {
		end := len(html)
		if i+1 < len(idxs) {
			end = idxs[i+1][0]
		}
		block := html[loc[0]:end]
		c, ok := parseCard(block)
		if !ok || seen[c.id] {
			continue
		}
		seen[c.id] = true
		cards = append(cards, c)
	}
	return cards
}

func parseCard(block string) (card, bool) {
	tm := titleRe.FindStringSubmatch(block)
	if tm == nil {
		return card{}, false
	}
	url := htmlText(tm[1])
	if !vidsURLRe.MatchString(url) {
		return card{}, false // skip DVD/photo/cart cards
	}
	c := card{
		url:   url,
		title: htmlText(tm[2]),
	}
	if m := setIDRe.FindStringSubmatch(block); m != nil {
		c.id = m[1]
	} else {
		c.id = slugFromVids(url)
	}
	if m := thumbRe.FindStringSubmatch(block); m != nil {
		c.thumb = m[1] // resolved against the site base in toScene
	}
	for _, m := range infoLinkRe.FindAllStringSubmatch(block, -1) {
		name := htmlText(m[1])
		if name != "" {
			c.performers = append(c.performers, name)
		}
	}
	return c, true
}

var (
	videoInfoRe = lazyre.New(`(?s)<ul class="videoInfo">(.*?)</ul>`)
	dateRe      = lazyre.New(`(\d{2}/\d{2}/\d{4})`)
	durationRe  = lazyre.New(`(\d+)\s*min`)
	descRe      = lazyre.New(`(?s)<div class="updateInfo">(.*?)</div>`)
	tagStripRe  = lazyre.New(`<[^>]+>`)
)

func parseDetailDate(body []byte) time.Time {
	info := videoInfoBlock(body)
	if m := dateRe.FindStringSubmatch(info); m != nil {
		if d, err := time.Parse("01/02/2006", m[1]); err == nil {
			return d.UTC()
		}
	}
	return time.Time{}
}

// unparsableDate returns the date text the detail page carries when it does
// not parse; a page with no date at all is not an error.
func unparsableDate(body []byte) string {
	if m := dateRe.FindStringSubmatch(videoInfoBlock(body)); m != nil {
		return m[1]
	}
	return ""
}

func parseDetailDuration(body []byte) int {
	info := videoInfoBlock(body)
	if m := durationRe.FindStringSubmatch(info); m != nil {
		if mins, err := strconv.Atoi(m[1]); err == nil {
			return mins * 60
		}
	}
	return 0
}

func videoInfoBlock(body []byte) string {
	if m := videoInfoRe.FindSubmatch(body); m != nil {
		return string(m[1])
	}
	return ""
}

func parseDetailDescription(body []byte) string {
	if m := descRe.FindSubmatch(body); m != nil {
		return htmlText(tagStripRe.ReplaceAllString(string(m[1]), " "))
	}
	return ""
}

func htmlText(s string) string {
	return strings.TrimSpace(html.UnescapeString(tagStripRe.ReplaceAllString(s, "")))
}

func slugFromVids(u string) string {
	i := strings.LastIndex(u, "/scenes/")
	if i < 0 {
		return u
	}
	s := u[i+len("/scenes/"):]
	return strings.TrimSuffix(s, "_vids.html")
}

// rebase rewrites an absolute scene URL's scheme+host onto s.base so the
// detail fetch hits the configured (or test) origin, not the hardcoded domain.
func (s *Scraper) rebase(u string) string {
	if i := strings.Index(u, "://"); i >= 0 {
		if slash := strings.IndexByte(u[i+3:], '/'); slash >= 0 {
			return s.base + u[i+3+slash:]
		}
	}
	return u
}

func (s *Scraper) absURL(p string) string {
	if p == "" || strings.HasPrefix(p, "http") {
		return p
	}
	return s.cfg.Base + ensureSlash(p)
}

func ensureSlash(p string) string {
	if strings.HasPrefix(p, "/") {
		return p
	}
	return "/" + p
}
