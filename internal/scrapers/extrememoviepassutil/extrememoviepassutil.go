// Package extrememoviepassutil scrapes the tours that moved to the YPP /
// Paysite.com Next.js platform with the Extreme Movie Pass network (now
// VidzFlix): the network's own sites, GoldwinPass and Lacey Starr.
//
// It is the template paysiteutil reads, with three differences that keep these
// sites out of it: the payload's `site` names whichever sister site owns a
// scene rather than the site being scraped, a listing without scenes has to be
// an error, and the payload's `id` cannot be the scene ID (see SiteConfig).
//
//   - /videos?page=N carries `pageProps.contents`, newest first.
//   - /models/{slug} carries the whole filmography in `pageProps.model_contents`.
//   - /dvds/{slug} (Lacey Starr) carries its scenes in `pageProps.scenes`.
//
// SmutButtXXX still runs the network's old NATS tour; nats.go reads it.
package extrememoviepassutil

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// SiteConfig describes one site.
//
// Scene IDs are the URL slug unless ThumbIDs is set. The old tours' set numbers
// are gone, and the platform's own ids run through the same range, so storing
// those would pass new scenes off as different, already stored ones.
type SiteConfig struct {
	ID       string
	SiteBase string // e.g. "https://www.sexycuckold.com" — no trailing slash
	Studio   string
	Patterns []string
	MatchRe  *regexp.Regexp
	// Hub is the origin that lists a closed site's scenes under
	// /studios/{domain}. Empty means the site serves its own tour.
	Hub string
	// ThumbIDs keys scenes on the number in the thumbnail's file name.
	ThumbIDs bool
	// OldTour marks a site still on the NATS tour.
	OldTour bool
}

type Scraper struct {
	cfg    SiteConfig
	client *http.Client
}

func New(cfg SiteConfig) *Scraper {
	return &Scraper{
		cfg:    cfg,
		client: httpx.NewClient(30 * time.Second),
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string { return s.cfg.ID }

func (s *Scraper) Patterns() []string { return slices.Clone(s.cfg.Patterns) }

func (s *Scraper) MatchesURL(u string) bool {
	return s.cfg.MatchRe.MatchString(u)
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)
	if s.cfg.OldTour {
		s.runNATS(ctx, studioURL, opts, out)
		return
	}
	now := time.Now().UTC()

	if path := singlePath(studioURL); path != "" {
		scraper.Debugf(1, "%s: scraping %s", s.cfg.ID, path)
		pageURL := s.origin() + path
		scraper.Paginate(ctx, opts, s.cfg.ID, out, func(ctx context.Context, _ int) (scraper.PageResult, error) {
			pp, err := s.fetchProps(ctx, pageURL)
			if err != nil {
				return scraper.PageResult{}, err
			}
			items := s.own(append(pp.ModelContents, pp.Scenes...))
			if len(items) == 0 {
				return scraper.PageResult{}, scraper.ParseError(pageURL, fmt.Errorf("no scenes in the page data"))
			}
			res := s.result(ctx, items, studioURL, now, out)
			res.Total, res.Done = len(items), true
			return res, nil
		})
		return
	}

	scraper.Debugf(1, "%s: scraping full catalog", s.cfg.ID)
	scraper.Paginate(ctx, opts, s.cfg.ID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		pageURL := fmt.Sprintf("%s?page=%d", s.listURL(), page)
		pp, err := s.fetchProps(ctx, pageURL)
		if err != nil {
			return scraper.PageResult{}, err
		}
		c := pp.Contents
		if len(c.Data) == 0 {
			if page == 1 || page <= c.TotalPages {
				return scraper.PageResult{}, scraper.ParseError(pageURL, fmt.Errorf("no scenes in the page data"))
			}
			return scraper.PageResult{Done: true}, nil
		}
		res := s.result(ctx, c.Data, studioURL, now, out)
		res.Total = c.Total
		res.Done = c.TotalPages > 0 && page >= c.TotalPages
		res.Continue = true
		return res, nil
	})
}

// ---- URLs ----

var (
	modelSlugRe = lazyre.New(`(?i)^/(?:(?:tour/)?models/|granny/model-)([^/]+?)(?:\.html|\.php)?/?$`)
	dvdSlugRe   = lazyre.New(`(?i)^/dvds/([^/]+)/?$`)
)

func pathMatch(re *lazyre.Regexp, studioURL string) string {
	u, err := url.Parse(studioURL)
	if err != nil {
		return ""
	}
	if m := re.FindStringSubmatch(u.EscapedPath()); m != nil {
		return m[1]
	}
	return ""
}

func modelSlug(studioURL string) string { return pathMatch(modelSlugRe, studioURL) }

// singlePath maps a model or DVD URL, in its old or new form, to the page that
// carries it. The new site's slugs are lower case and it 404s on anything else.
func singlePath(studioURL string) string {
	if slug := modelSlug(studioURL); slug != "" {
		return "/models/" + strings.ToLower(slug)
	}
	if slug := pathMatch(dvdSlugRe, studioURL); slug != "" {
		return "/dvds/" + strings.ToLower(slug)
	}
	return ""
}

func (s *Scraper) origin() string {
	if s.cfg.Hub != "" {
		return s.cfg.Hub
	}
	return s.cfg.SiteBase
}

func (s *Scraper) listURL() string {
	if s.cfg.Hub != "" {
		return s.cfg.Hub + "/studios/" + s.domain()
	}
	return s.cfg.SiteBase + "/videos"
}

func (s *Scraper) domain() string {
	_, host, _ := strings.Cut(s.cfg.SiteBase, "://")
	return strings.TrimPrefix(host, "www.")
}

// ---- page data ----

type nextData struct {
	Props struct {
		PageProps pageProps `json:"pageProps"`
	} `json:"props"`
}

type pageProps struct {
	Contents struct {
		Total      int    `json:"total"`
		TotalPages int    `json:"total_pages"`
		Data       []item `json:"data"`
	} `json:"contents"`
	ModelContents []item `json:"model_contents"`
	Scenes        []item `json:"scenes"`
}

type item struct {
	ID              int      `json:"id"`
	Title           string   `json:"title"`
	Slug            string   `json:"slug"`
	SiteDomains     []string `json:"site_domains"`
	PublishDate     string   `json:"publish_date"`
	SecondsDuration int      `json:"seconds_duration"`
	Thumb           string   `json:"thumb"`
	ExtraThumbnails []string `json:"extra_thumbnails"`
	Models          []string `json:"models"`
	Tags            []string `json:"tags"`
	Views           int      `json:"views"`
	Description     string   `json:"description"`
}

var (
	nextDataRe = lazyre.New(`(?s)<script id="__NEXT_DATA__"[^>]*>(.*?)</script>`)
	thumbIDRe  = lazyre.New(`/(\d+)(?:-\dx)?\.jpg$`)
	promoRe    = lazyre.New(`(?i)\s*click (?:her|here) for free trailer\W*$`)
)

func (s *Scraper) fetchProps(ctx context.Context, pageURL string) (pageProps, error) {
	body, err := s.fetchPage(ctx, pageURL)
	if err != nil {
		return pageProps{}, err
	}
	m := nextDataRe.FindSubmatch(body)
	if m == nil {
		return pageProps{}, scraper.ParseError(pageURL, fmt.Errorf("__NEXT_DATA__ not found"))
	}
	var nd nextData
	if err := json.Unmarshal(m[1], &nd); err != nil {
		return pageProps{}, scraper.ParseError(pageURL, fmt.Errorf("decoding __NEXT_DATA__: %w", err))
	}
	return nd.Props.PageProps, nil
}

// own drops the hub's other studios, which a hub model page lists too.
func (s *Scraper) own(items []item) []item {
	if s.cfg.Hub == "" {
		return items
	}
	return slices.DeleteFunc(items, func(it item) bool {
		return !slices.Contains(it.SiteDomains, s.domain())
	})
}

func (s *Scraper) result(ctx context.Context, items []item, studioURL string, now time.Time, out chan<- scraper.SceneResult) scraper.PageResult {
	res := scraper.PageResult{Scenes: make([]models.Scene, 0, len(items)), DetailErrors: map[string]error{}}
	for _, it := range items {
		sc, err := s.toScene(it, studioURL, now)
		if err != nil {
			select {
			case out <- scraper.Error(err):
			case <-ctx.Done():
				return res
			}
			continue
		}
		if it.PublishDate != "" && sc.Date.IsZero() {
			res.DetailErrors[sc.ID] = scraper.NonFatal(scraper.ParseError(sc.URL, fmt.Errorf("unreadable date %q", it.PublishDate)))
		}
		res.Scenes = append(res.Scenes, sc)
	}
	return res
}

func (s *Scraper) toScene(it item, studioURL string, now time.Time) (models.Scene, error) {
	thumb := it.Thumb
	for i := 0; thumb == "" && i < len(it.ExtraThumbnails); i++ {
		thumb = it.ExtraThumbnails[i]
	}
	if strings.HasPrefix(thumb, "//") {
		thumb = "https:" + thumb
	}

	id := it.Slug
	if s.cfg.ThumbIDs {
		id = ""
		if m := thumbIDRe.FindStringSubmatch(thumb); m != nil {
			id = m[1]
		}
	}
	sceneURL := s.origin() + "/videos/" + it.Slug
	if id == "" || it.Slug == "" {
		return models.Scene{}, scraper.ParseError(sceneURL, fmt.Errorf("no scene ID for item %d (%q)", it.ID, it.Title))
	}

	title := cleanText(it.Title)
	return models.Scene{
		ID:          id,
		SiteID:      s.cfg.ID,
		StudioURL:   studioURL,
		Studio:      s.cfg.Studio,
		Title:       title,
		URL:         sceneURL,
		Thumbnail:   thumb,
		Date:        parseDay(it.PublishDate),
		Duration:    it.SecondsDuration,
		Description: description(it.Description, title),
		Performers:  it.Models,
		Tags:        contentTags(it.Tags),
		Views:       it.Views,
		ScrapedAt:   now,
	}, nil
}

// parseDay drops the publish hour, which the old tours did not have.
func parseDay(s string) time.Time {
	day, _, _ := strings.Cut(strings.TrimSpace(s), " ")
	t, err := time.Parse("2006/01/02", day)
	if err != nil {
		return time.Time{}
	}
	return t
}

// description keeps prose. Most of the network's descriptions repeat the title
// or hold an internal shoot code ("Sc 4k Stan005 Asya Murkovski 01").
func description(raw, title string) string {
	d := cleanText(promoRe.ReplaceAllString(raw, ""))
	if d == "" || strings.EqualFold(d, title) {
		return ""
	}
	last := d[len(d)-1]
	if strings.IndexByte(`.!?)"'`, last) >= 0 || strings.HasSuffix(d, "…") {
		return d
	}
	if len(d) > 60 && (last < '0' || last > '9') {
		return d
	}
	return ""
}

// contentTags drops the site's section names, which every scene carries.
func contentTags(tags []string) []string {
	var out []string
	for _, t := range tags {
		switch strings.ToLower(t) {
		case "movies", "photos", "updates":
			continue
		}
		out = append(out, t)
	}
	return out
}

var tagStripRe = lazyre.New(`<[^>]+>`)

func cleanText(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(tagStripRe.ReplaceAllString(s, " "))), " ")
}

func (s *Scraper) fetchPage(ctx context.Context, pageURL string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     pageURL,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}
