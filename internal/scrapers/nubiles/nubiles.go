package nubiles

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/parseutil"
	"github.com/Anastylosis/FSS/scraper"
)

const siteID = "nubiles"

type Scraper struct {
	client *http.Client
}

func New() *Scraper {
	return &Scraper{client: httpx.NewClient(30 * time.Second)}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() {
	scraper.Register(New())
}

func (s *Scraper) ID() string { return "nubiles" }

func (s *Scraper) Patterns() []string {
	return []string{
		"nubiles-porn.com",
		"nubiles-porn.com/model/profile/{id}/{slug}",
		"nubiles-porn.com/video/category/{id}/{slug}",
		"nubiles.net",
		"momsteachsex.com",
		"stepsiblingscaught.com",
		"myfamilypies.com",
		"princesscum.com",
		"badteenspunished.com",
		"nubileset.com",
		"petitehdporn.com",
		"cumswappingsis.com",
		"familyswap.xxx",
		"caughtmycoach.com",
		"detentiongirls.com",
		"realitysis.com",
		"shesbreedingmaterial.com",
		"youngermommy.com",
		"petiteballerinasfucked.com",
		"nubiles-casting.com",
		"anilos.com",
		"brattymilf.com",
		"brattysis.com",
		"daddyslilangel.com",
		"datingmystepson.com",
		"girlsonlyporn.com",
		"hotcrazymess.com",
		"imnotyourmommy.com",
		"momlover.com",
		"momsboytoy.com",
		"momsfamilysecrets.com",
		"momstight.com",
		"momswapped.com",
		"momwantscreampie.com",
		"momwantstobreed.com",
		"nfbusty.com",
		"nubilefilms.com",
		"teacherfucksteens.com",
		"thatsitcomshow.com",
		"bountyhunterporn.com",
		"cheatingmommy.com",
		"cheatingsis.com",
		"deeplush.com",
		"doublepies.com",
		"driverxxx.com",
		"glowingdesire.com",
		"lilsis.com",
		"milfcoach.com",
		"nubilesunscripted.com",
		"smashed.xxx",
		"thepovgod.com",
	}
}

var matchRe = lazyre.New(`^https?://(?:www\.)?(?:` +
	`nubiles-porn\.com|nubiles\.net|nubiles-casting\.com|` +
	`momsteachsex\.com|stepsiblingscaught\.com|myfamilypies\.com|` +
	`princesscum\.com|badteenspunished\.com|nubileset\.com|` +
	`petitehdporn\.com|cumswappingsis\.com|familyswap\.xxx|` +
	`caughtmycoach\.com|detentiongirls\.com|realitysis\.com|` +
	`shesbreedingmaterial\.com|youngermommy\.com|` +
	`petiteballerinasfucked\.com|` +
	`anilos\.com|brattymilf\.com|brattysis\.com|` +
	`daddyslilangel\.com|datingmystepson\.com|girlsonlyporn\.com|` +
	`hotcrazymess\.com|imnotyourmommy\.com|momlover\.com|` +
	`momsboytoy\.com|momsfamilysecrets\.com|momstight\.com|` +
	`momswapped\.com|momwantscreampie\.com|momwantstobreed\.com|` +
	`nfbusty\.com|nubilefilms\.com|teacherfucksteens\.com|` +
	`thatsitcomshow\.com|bountyhunterporn\.com|cheatingmommy\.com|` +
	`cheatingsis\.com|deeplush\.com|doublepies\.com|driverxxx\.com|` +
	`glowingdesire\.com|lilsis\.com|milfcoach\.com|` +
	`nubilesunscripted\.com|smashed\.xxx|thepovgod\.com)(?:/|$)`)

func (s *Scraper) MatchesURL(u string) bool {
	return matchRe.MatchString(u)
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

type filterMode int

const (
	filterAll filterMode = iota
	filterModel
	filterCategory
)

type filter struct {
	mode filterMode
	id   string
	slug string
}

var (
	modelRe    = lazyre.New(`/model/profile/(\d+)/([^/?#]+)`)
	categoryRe = lazyre.New(`/video/category/(\d+)/([^/?#]+)`)
)

func parseFilter(rawURL string) filter {
	if m := modelRe.FindStringSubmatch(rawURL); m != nil {
		return filter{mode: filterModel, id: m[1], slug: m[2]}
	}
	if m := categoryRe.FindStringSubmatch(rawURL); m != nil {
		return filter{mode: filterCategory, id: m[1], slug: m[2]}
	}
	return filter{mode: filterAll}
}

var baseURLRe = lazyre.New(`^(https?://[^/]+)`)

func baseURL(rawURL string) string {
	m := baseURLRe.FindString(rawURL)
	if m == "" {
		return rawURL
	}
	return m
}

func modelProfileURL(base string, f filter) string {
	return fmt.Sprintf("%s/model/profile/%s/%s", base, f.id, f.slug)
}

func listingURL(base string, f filter, offset int) string {
	switch f.mode {
	case filterCategory:
		if offset == 0 {
			return fmt.Sprintf("%s/video/category/%s/%s", base, f.id, f.slug)
		}
		return fmt.Sprintf("%s/video/category/%s/%s/%d", base, f.id, f.slug, offset)
	default:
		if offset == 0 {
			return fmt.Sprintf("%s/video/gallery", base)
		}
		return fmt.Sprintf("%s/video/gallery/%d", base, offset)
	}
}

type listEntry struct {
	id         string
	title      string
	url        string
	thumbnail  string
	preview    string
	performers []string
	subSite    string
	date       string
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	f := parseFilter(studioURL)
	base := baseURL(studioURL)

	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[listEntry]{
		SiteID:  siteID,
		Workers: 3,
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[listEntry], error) {
			if f.mode == filterModel {
				entries, _, err := s.fetchListing(ctx, modelProfileURL(base, f))
				return scraper.CrawlPage[listEntry]{Cards: entries, Raw: len(entries), Total: len(entries), Done: true}, err
			}
			entries, totalPages, err := s.fetchListing(ctx, listingURL(base, f, (page-1)*12))
			res := scraper.CrawlPage[listEntry]{Cards: entries, Raw: len(entries), Done: page >= totalPages, ExpectScenes: true}
			if page == 1 {
				res.Total = totalPages * 12
			}
			return res, err
		},
		CardID: func(e listEntry) string { return e.id },
		Detail: func(ctx context.Context, e listEntry) (models.Scene, error) {
			return s.fetchDetail(ctx, studioURL, e)
		},
	})
}

var (
	gridItemRe   = lazyre.New(`(?s)<figure\b[^>]*>.*?</figcaption>\s*</figure>`)
	watchLinkRe  = lazyre.New(`/video/watch/(\d+)/([^"]+)`)
	imgSrcsetRe  = lazyre.New(`data-srcset="([^"]+)"`)
	imgSrcRe     = lazyre.New(`data-src="([^"]+)"`)
	previewSrcRe = lazyre.New(`data-preview-src="([^"]+)"`)
	titleRe      = lazyre.New(`(?s)<span class="title">\s*<a[^>]*>\s*(.*?)\s*</a>`)
	modelLinkRe  = lazyre.New(`class="model"[^>]*>([^<]+)</a>`)
	siteLinkRe   = lazyre.New(`class="site-link"[^>]*>([^<]+)</a>`)
	dateRe       = lazyre.New(`class="date">([^<]+)</span>`)
	paginationRe = lazyre.New(`(\d+)\s+of\s+(\d+)`)
)

func (s *Scraper) fetchListing(ctx context.Context, pageURL string) ([]listEntry, int, error) {
	body, err := s.fetchHTML(ctx, pageURL)
	if err != nil {
		return nil, 0, err
	}

	totalPages := 0
	for _, m := range paginationRe.FindAllSubmatch(body, -1) {
		if n, _ := strconv.Atoi(string(m[2])); n > totalPages {
			totalPages = n
		}
	}

	figures := gridItemRe.FindAll(body, -1)
	entries := make([]listEntry, 0, len(figures))
	seen := make(map[string]bool)

	for _, fig := range figures {
		wm := watchLinkRe.FindSubmatch(fig)
		if wm == nil {
			continue
		}
		id := string(wm[1])
		if seen[id] {
			continue
		}
		seen[id] = true

		e := listEntry{id: id}

		e.url = fmt.Sprintf("/video/watch/%s/%s", id, string(wm[2]))

		if m := titleRe.FindSubmatch(fig); m != nil {
			e.title = strings.TrimSpace(html.UnescapeString(string(m[1])))
		}

		if m := imgSrcsetRe.FindSubmatch(fig); m != nil {
			e.thumbnail = bestSrcset(html.UnescapeString(string(m[1])))
		} else if m := imgSrcRe.FindSubmatch(fig); m != nil {
			e.thumbnail = html.UnescapeString(string(m[1]))
		}

		if m := previewSrcRe.FindSubmatch(fig); m != nil {
			e.preview = html.UnescapeString(string(m[1]))
		}

		for _, m := range modelLinkRe.FindAllSubmatch(fig, -1) {
			e.performers = append(e.performers, strings.TrimSpace(html.UnescapeString(string(m[1]))))
		}

		if m := siteLinkRe.FindSubmatch(fig); m != nil {
			e.subSite = strings.TrimSpace(html.UnescapeString(string(m[1])))
		}

		if m := dateRe.FindSubmatch(fig); m != nil {
			e.date = strings.TrimSpace(string(m[1]))
		}

		entries = append(entries, e)
	}

	if len(entries) == 0 && watchLinkRe.Match(body) {
		return nil, 0, scraper.ParseError(pageURL, errors.New("page links to videos but no video card matched; markup changed"))
	}

	return entries, totalPages, nil
}

func bestSrcset(srcset string) string {
	var best string
	var bestW int
	for _, part := range strings.Split(srcset, ",") {
		part = strings.TrimSpace(part)
		fields := strings.Fields(part)
		if len(fields) < 2 {
			continue
		}
		url := fields[0]
		ws := strings.TrimSuffix(fields[1], "w")
		w, _ := strconv.Atoi(ws)
		if w > bestW {
			bestW = w
			best = url
		}
	}
	return best
}

var (
	metaDescRe     = lazyre.New(`<meta\s+name="description"\s+content="([^"]*)"`)
	metaKeywordsRe = lazyre.New(`<meta\s+name="keywords"\s+content="([^"]*)"`)
)

func (s *Scraper) fetchDetail(ctx context.Context, studioURL string, entry listEntry) (models.Scene, error) {
	base := baseURL(studioURL)
	detailURL := base + entry.url

	now := time.Now().UTC()
	scene := models.Scene{
		ID:         entry.id,
		SiteID:     siteID,
		StudioURL:  studioURL,
		Title:      entry.title,
		URL:        detailURL,
		Thumbnail:  entry.thumbnail,
		Preview:    entry.preview,
		Performers: entry.performers,
		Studio:     entry.subSite,
		ScrapedAt:  now,
	}

	body, err := s.fetchHTML(ctx, detailURL)
	if err != nil {
		if scene.Title == "" {
			scene = models.Scene{} // no ID: Crawl sends the error alone
		}
		return scene, fmt.Errorf("detail %s: %w", entry.id, err)
	}

	var dateErr error
	if entry.date != "" {
		if t, err := time.Parse("Jan 2, 2006", entry.date); err == nil {
			scene.Date = t.UTC()
		} else if strings.ContainsAny(entry.date, "0123456789") {
			dateErr = scraper.NonFatal(scraper.ParseError(detailURL, fmt.Errorf("unreadable date %q", entry.date)))
		}
	}

	if m := metaDescRe.FindSubmatch(body); m != nil {
		scene.Description = html.UnescapeString(string(m[1]))
	}

	if m := metaKeywordsRe.FindSubmatch(body); m != nil {
		for _, tag := range strings.Split(string(m[1]), ",") {
			tag = strings.TrimSpace(tag)
			if tag != "" {
				scene.Tags = append(scene.Tags, tag)
			}
		}
	}

	og := parseutil.OpenGraph(body)
	if v := og["og:image"]; v != "" {
		scene.Thumbnail = html.UnescapeString(v)
	}

	return scene, dateErr
}

// Nubiles' WAF 302s deep pages that send Sec-Fetch-Site: none (a browser only
// sends that for a typed URL, not a followed link) and serves a JS challenge
// instead, which parses to 0 scenes with no error. Local override rather than
// changing httpx.BrowserHeaders for all ~1,900 scrapers.
func browserHeaders() map[string]string {
	h := httpx.BrowserHeaders(httpx.UserAgentFirefox)
	h["Sec-Fetch-Site"] = "same-origin"
	return h
}

func (s *Scraper) fetchHTML(ctx context.Context, rawURL string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     rawURL,
		Headers: browserHeaders(),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	// Turnstile arrives as a redirect under HTTP 200.
	if resp.Request != nil && strings.HasPrefix(resp.Request.URL.Path, "/turnstile/") {
		return nil, scraper.TransportError(rawURL, httpx.ErrBotCheck)
	}
	return httpx.ReadBody(resp.Body)
}
