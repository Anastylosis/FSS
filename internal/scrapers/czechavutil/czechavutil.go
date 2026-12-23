package czechavutil

import (
	"context"
	"encoding/xml"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/parseutil"
	"github.com/Anastylosis/FSS/scraper"
)

type SiteConfig struct {
	SiteID string
	Domain string
	Studio string
}

type Scraper struct {
	cfg     SiteConfig
	Client  *http.Client
	Base    string
	matchRe *lazyre.Regexp
}

func New(cfg SiteConfig) *Scraper {
	return &Scraper{
		cfg:     cfg,
		Client:  httpx.NewClient(30 * time.Second),
		Base:    "https://" + cfg.Domain,
		matchRe: lazyre.New(`^https?://(?:www\.)?` + regexp.QuoteMeta(cfg.Domain) + `(?:/|$)`),
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string { return s.cfg.SiteID }
func (s *Scraper) MatchesURL(u string) bool {
	return s.matchRe.MatchString(u)
}
func (s *Scraper) Patterns() []string {
	return []string{
		s.cfg.Domain,
		s.cfg.Domain + "/video/{slug}",
		s.cfg.Domain + "/pages/search/?q={name}&adult-performer",
	}
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

type sitemapURL struct {
	Loc     string       `xml:"loc"`
	LastMod string       `xml:"lastmod"`
	Video   sitemapVideo `xml:"http://www.google.com/schemas/sitemap-video/1.1 video"`
}

type sitemapVideo struct {
	Title       string  `xml:"http://www.google.com/schemas/sitemap-video/1.1 title"`
	Description string  `xml:"http://www.google.com/schemas/sitemap-video/1.1 description"`
	Thumbnail   string  `xml:"http://www.google.com/schemas/sitemap-video/1.1 thumbnail_loc"`
	Duration    float64 `xml:"http://www.google.com/schemas/sitemap-video/1.1 duration"`
	PubDate     string  `xml:"http://www.google.com/schemas/sitemap-video/1.1 publication_date"`
}

type sitemapIndex struct {
	XMLName xml.Name     `xml:"urlset"`
	URLs    []sitemapURL `xml:"url"`
}

func ParseSitemap(body []byte) []sitemapURL {
	body = sanitizeXML(body)
	var idx sitemapIndex
	if err := xml.Unmarshal(body, &idx); err != nil {
		return nil
	}
	return idx.URLs
}

func sanitizeXML(data []byte) []byte {
	clean := make([]byte, 0, len(data))
	for _, b := range data {
		if b == 0x09 || b == 0x0A || b == 0x0D || b >= 0x20 {
			clean = append(clean, b)
		}
	}
	return clean
}

func ExtractSlug(loc, domain string) string {
	for _, scheme := range []string{"https://", "http://"} {
		prefix := scheme + domain + "/sitemap.xml/video/"
		if strings.HasPrefix(loc, prefix) {
			return strings.TrimSuffix(strings.TrimPrefix(loc, prefix), "/")
		}
		prefix2 := scheme + domain + "/video/"
		if strings.HasPrefix(loc, prefix2) {
			return strings.TrimSuffix(strings.TrimPrefix(loc, prefix2), "/")
		}
	}
	return ""
}

type DetailData struct {
	Performers []string
	Tags       []string
}

var performerRe = lazyre.New(`[?&]adult-performer[^"]*"[^>]*class="[^"]*text-link[^"]*"[^>]*>([^<]+)</a>`)

func ParseDetailPage(body []byte) DetailData {
	var d DetailData

	if vo := parseutil.ExtractVideoObject(body); vo != nil {
		d.Performers = vo.Actors
		if vo.Keywords != "" {
			for _, kw := range strings.Split(vo.Keywords, ",") {
				tag := strings.TrimSpace(kw)
				if tag != "" {
					d.Tags = append(d.Tags, tag)
				}
			}
		}
	}

	if len(d.Performers) == 0 {
		for _, m := range performerRe.FindAllSubmatch(body, -1) {
			name := strings.TrimSpace(html.UnescapeString(string(m[1])))
			if name != "" {
				d.Performers = appendUnique(d.Performers, name)
			}
		}
	}

	return d
}

func appendUnique(slice []string, val string) []string {
	for _, s := range slice {
		if strings.EqualFold(s, val) {
			return slice
		}
	}
	return append(slice, val)
}

var searchPerformerRe = lazyre.New(`/pages/search/\?q=([^&#]+)&adult-performer`)
var searchVideoSlugRe = lazyre.New(`href="/video/([^/"]+)/"`)

var videoPageRe = lazyre.New(`^/video/([^/]+)/?$`)

// videoSlug returns the slug of a single scene page URL.
func videoSlug(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", false
	}
	m := videoPageRe.FindStringSubmatch(u.Path)
	if m == nil {
		return "", false
	}
	return m[1], true
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	if slug, ok := videoSlug(studioURL); ok {
		scraper.Debugf(1, "%s: detected single scene page", s.cfg.SiteID)
		s.crawl(ctx, opts, out, func(context.Context) (scraper.CrawlPage[sceneEntry], error) {
			return scraper.CrawlPage[sceneEntry]{Cards: []sceneEntry{{slug: slug}}, Total: 1, Done: true}, nil
		}, func(ctx context.Context, e sceneEntry) (models.Scene, error) {
			return s.fetchSceneBySlug(ctx, e.slug, studioURL)
		})
		return
	}

	if searchPerformerRe.MatchString(studioURL) {
		scraper.Debugf(1, "%s: detected performer search page", s.cfg.SiteID)
		s.crawl(ctx, opts, out, func(ctx context.Context) (scraper.CrawlPage[sceneEntry], error) {
			return s.performerPage(ctx, studioURL)
		}, func(ctx context.Context, e sceneEntry) (models.Scene, error) {
			return s.fetchSceneBySlug(ctx, e.slug, studioURL)
		})
		return
	}

	s.crawl(ctx, opts, out, s.sitemapPage, func(ctx context.Context, e sceneEntry) (models.Scene, error) {
		return s.fetchScene(ctx, e.slug, e.url, studioURL)
	})
}

// crawl treats the one page a mode lists as a whole walk: stored scenes are
// skipped before their detail request and the rest are still fetched, because
// neither a sitemap nor a performer page is in an order a stop could trust.
func (s *Scraper) crawl(ctx context.Context, opts scraper.ListOpts, out chan<- scraper.SceneResult,
	list func(context.Context) (scraper.CrawlPage[sceneEntry], error),
	detail func(context.Context, sceneEntry) (models.Scene, error)) {
	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[sceneEntry]{
		SiteID:  s.cfg.SiteID,
		Workers: 4,
		ListPage: func(ctx context.Context, _ int) (scraper.CrawlPage[sceneEntry], error) {
			return list(ctx)
		},
		CardID: func(e sceneEntry) string { return e.slug },
		Detail: detail,
	})
}

func (s *Scraper) performerPage(ctx context.Context, studioURL string) (scraper.CrawlPage[sceneEntry], error) {
	searchURL := studioURL
	if !strings.HasPrefix(searchURL, "http") {
		searchURL = s.Base + searchURL
	}
	body, err := s.fetchPage(ctx, searchURL)
	if err != nil {
		return scraper.CrawlPage[sceneEntry]{}, fmt.Errorf("search page: %w", err)
	}

	seen := map[string]bool{}
	var cards []sceneEntry
	for _, m := range searchVideoSlugRe.FindAllSubmatch(body, -1) {
		slug := string(m[1])
		if !seen[slug] {
			seen[slug] = true
			cards = append(cards, sceneEntry{slug: slug})
		}
	}
	scraper.Debugf(1, "%s: found %d scenes on performer page", s.cfg.SiteID, len(cards))
	return scraper.CrawlPage[sceneEntry]{Cards: cards, Total: len(cards), Done: true}, nil
}

func (s *Scraper) sitemapPage(ctx context.Context) (scraper.CrawlPage[sceneEntry], error) {
	body, err := s.fetchPage(ctx, s.Base+"/sitemap.xml")
	if err != nil {
		return scraper.CrawlPage[sceneEntry]{}, fmt.Errorf("sitemap: %w", err)
	}
	urls := ParseSitemap(body)
	if len(urls) == 0 {
		return scraper.CrawlPage[sceneEntry]{}, scraper.ParseError(s.Base+"/sitemap.xml", fmt.Errorf("no scenes in sitemap"))
	}

	var entries []sceneEntry
	for _, u := range urls {
		slug := ExtractSlug(u.Loc, s.cfg.Domain)
		if slug == "" || u.Video.Title == "" {
			continue
		}
		entries = append(entries, sceneEntry{slug: slug, url: u})
	}
	// The sitemap runs in no order (czechcasting's jumps between 2011 and
	// 2026), so sort for a newest-first stream.
	sortNewestFirst(entries)
	return scraper.CrawlPage[sceneEntry]{
		Cards:        entries,
		Raw:          len(urls),
		Total:        len(entries),
		Done:         true,
		ExpectScenes: true,
	}, nil
}

// sceneEntry pairs a sitemap URL with the slug derived from it.
type sceneEntry struct {
	slug string
	url  sitemapURL
}

// sortNewestFirst orders sitemap entries by publication date, newest first.
// Entries whose date is missing or unparseable sort ahead of everything dated,
// so the KnownIDs stop can never skip past one.
func sortNewestFirst(entries []sceneEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		di, oki := pubDate(entries[i])
		dj, okj := pubDate(entries[j])
		if oki != okj {
			return !oki
		}
		return di.After(dj)
	})
}

func pubDate(e sceneEntry) (time.Time, bool) {
	t, err := time.Parse("2006-01-02", strings.TrimSpace(e.url.Video.PubDate))
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func (s *Scraper) fetchSceneBySlug(ctx context.Context, slug, studioURL string) (models.Scene, error) {
	sceneURL := s.Base + "/video/" + slug + "/"
	detailBody, err := s.fetchPage(ctx, sceneURL)
	if err != nil {
		// The search page gives no title, so a failed detail stores nothing.
		return models.Scene{}, fmt.Errorf("detail %s: %w", slug, err)
	}

	detail := ParseDetailPage(detailBody)
	now := time.Now().UTC()

	sc := models.Scene{
		ID:         slug,
		SiteID:     s.cfg.SiteID,
		StudioURL:  studioURL,
		URL:        sceneURL,
		Performers: detail.Performers,
		Tags:       detail.Tags,
		Studio:     s.cfg.Studio,
		ScrapedAt:  now,
	}

	if vo := parseutil.ExtractVideoObject(detailBody); vo != nil {
		sc.Title = vo.Name
		sc.Description = vo.Description
		sc.Thumbnail = vo.ThumbnailURL
		sc.Duration = parseutil.ParseDurationISO(vo.Duration)
		if vo.UploadDate != "" {
			if t, err := time.Parse("2006-01-02", vo.UploadDate); err == nil {
				sc.Date = t.UTC()
			}
		}
	}

	return sc, nil
}

func (s *Scraper) fetchScene(ctx context.Context, slug string, u sitemapURL, studioURL string) (models.Scene, error) {
	sceneURL := s.Base + "/video/" + slug + "/"

	var date time.Time
	if u.Video.PubDate != "" {
		if t, err := time.Parse("2006-01-02", u.Video.PubDate); err == nil {
			date = t.UTC()
		}
	} else if u.LastMod != "" {
		if t, err := time.Parse("2006-01-02", u.LastMod); err == nil {
			date = t.UTC()
		}
	}

	sc := models.Scene{
		ID:          slug,
		SiteID:      s.cfg.SiteID,
		StudioURL:   studioURL,
		URL:         sceneURL,
		Title:       strings.TrimSpace(u.Video.Title),
		Description: strings.TrimSpace(u.Video.Description),
		Thumbnail:   u.Video.Thumbnail,
		Duration:    int(u.Video.Duration),
		Date:        date,
		Studio:      s.cfg.Studio,
		ScrapedAt:   time.Now().UTC(),
	}

	detailBody, err := s.fetchPage(ctx, sceneURL)
	if err != nil {
		return sc, fmt.Errorf("detail %s: %w", slug, err)
	}
	detail := ParseDetailPage(detailBody)
	sc.Performers = detail.Performers
	sc.Tags = detail.Tags
	return sc, nil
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
