package missaxutil

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"regexp"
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
	client  *http.Client
	base    string
	matchRe *regexp.Regexp
}

func New(cfg SiteConfig) *Scraper {
	return &Scraper{
		cfg:     cfg,
		client:  httpx.NewClient(30 * time.Second),
		base:    "https://www." + cfg.Domain,
		matchRe: regexp.MustCompile(`^https?://(?:www\.)?` + regexp.QuoteMeta(cfg.Domain) + `(?:/|$)`),
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string { return s.cfg.SiteID }

func (s *Scraper) Patterns() []string {
	return []string{
		s.cfg.Domain,
		s.cfg.Domain + "/tour/models/{name}.html",
	}
}

func (s *Scraper) MatchesURL(u string) bool {
	return s.matchRe.MatchString(u)
}

var modelRe = lazyre.New(`/tour/models/`)

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

type listEntry struct {
	id         string
	title      string
	url        string
	thumbnail  string
	performers []string
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	model := modelRe.MatchString(studioURL)
	if model {
		scraper.Debugf(1, "%s: detected model page", s.cfg.SiteID)
	}

	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[listEntry]{
		SiteID:  s.cfg.SiteID,
		Workers: 3,
		CardID:  func(e listEntry) string { return e.id },
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[listEntry], error) {
			if model {
				entries, raw, err := s.fetchURL(ctx, studioURL)
				if err != nil {
					return scraper.CrawlPage[listEntry]{}, err
				}
				scraper.Debugf(1, "%s: found %d scenes on model page", s.cfg.SiteID, len(entries))
				return scraper.CrawlPage[listEntry]{Cards: entries, Raw: raw, Total: len(entries), Done: true}, nil
			}
			entries, raw, err := s.fetchPage(ctx, page)
			if err != nil {
				return scraper.CrawlPage[listEntry]{}, err
			}
			// A model page can be empty; the whole catalogue cannot.
			return scraper.CrawlPage[listEntry]{Cards: entries, Raw: raw, ExpectScenes: true}, nil
		},
		Detail: func(ctx context.Context, e listEntry) (models.Scene, error) {
			return s.fetchDetail(ctx, studioURL, e)
		},
	})
}

var (
	sceneBlockRe = lazyre.New(`(?s)photo-thumb video-thumb">(.*?)<!-- end photo-thumb -->`)
	sceneLinkRe  = lazyre.New(`href="(https?://[^"]*?/tour/trailers/[^"]+\.html)"`)
	sceneTitleRe = lazyre.New(`title="([^"]+)"`)
	sceneIDRe    = lazyre.New(`contentthumbs/\d+/\d+/(\d+)-`)
	thumbRe      = lazyre.New(`src0_1x="([^"]+)"`)
	performersRe = lazyre.New(`(?s)class="model-name">\s*(.*?)\s*</p>`)
	performerRe  = lazyre.New(`>([^<]+)</a>`)
)

func (s *Scraper) fetchURL(ctx context.Context, pageURL string) ([]listEntry, int, error) {
	body, err := s.fetchBody(ctx, pageURL)
	if err != nil {
		return nil, 0, err
	}
	entries, raw := parseCards(body)
	return entries, raw, nil
}

func (s *Scraper) fetchPage(ctx context.Context, page int) ([]listEntry, int, error) {
	return s.fetchURL(ctx, fmt.Sprintf("%s/tour/categories/movies_%d_d.html", s.base, page))
}

func parsePage(body []byte) []listEntry {
	entries, _ := parseCards(body)
	return entries
}

// parseCards also returns how many card blocks the page held, linked or not.
func parseCards(body []byte) ([]listEntry, int) {
	blocks := sceneBlockRe.FindAllSubmatch(body, -1)
	entries := make([]listEntry, 0, len(blocks))

	for _, block := range blocks {
		content := block[1]

		linkM := sceneLinkRe.FindSubmatch(content)
		if linkM == nil {
			continue
		}

		entry := listEntry{
			url: string(linkM[1]),
		}

		if m := sceneTitleRe.FindSubmatch(content); m != nil {
			entry.title = html.UnescapeString(string(m[1]))
		}
		if m := sceneIDRe.FindSubmatch(content); m != nil {
			entry.id = string(m[1])
		}
		if m := thumbRe.FindSubmatch(content); m != nil {
			entry.thumbnail = string(m[1])
		}
		if m := performersRe.FindSubmatch(content); m != nil {
			for _, pm := range performerRe.FindAllSubmatch(m[1], -1) {
				entry.performers = append(entry.performers, strings.TrimSpace(string(pm[1])))
			}
		}

		if entry.id == "" {
			entry.id = slugFromURL(entry.url)
		}

		entries = append(entries, entry)
	}

	return entries, len(blocks)
}

var (
	runtimeRe     = lazyre.New(`Runtime:\s*(\d+:\d+(?::\d+)?)`)
	addedRe       = lazyre.New(`Added:\s*(\d{2}/\d{2}/\d{4})`)
	categoriesRe  = lazyre.New(`(?s)Categories:\s*(.*?)</p>`)
	categoryRe    = lazyre.New(`>([^<]+)</a>`)
	videoSrcRe    = lazyre.New(`<video\s+src="([^"]+)"`)
	descriptionRe = lazyre.New(`(?s)Video Description:\s*</p>\s*<p[^>]*>\s*(.*?)\s*</p>`)
	htmlTagRe     = lazyre.New(`<[^>]+>`)
)

func (s *Scraper) fetchDetail(ctx context.Context, studioURL string, entry listEntry) (models.Scene, error) {
	now := time.Now().UTC()

	scene := models.Scene{
		ID:         entry.id,
		SiteID:     s.cfg.SiteID,
		StudioURL:  studioURL,
		Title:      entry.title,
		URL:        entry.url,
		Thumbnail:  entry.thumbnail,
		Performers: entry.performers,
		Studio:     s.cfg.Studio,
		ScrapedAt:  now,
	}

	body, err := s.fetchBody(ctx, entry.url)
	if err != nil {
		return scene, fmt.Errorf("detail %s: %w", entry.url, err)
	}

	if m := runtimeRe.FindSubmatch(body); m != nil {
		scene.Duration = parseutil.ParseDurationColon(string(m[1]))
	}

	if m := addedRe.FindSubmatch(body); m != nil {
		scene.Date = parseDate(string(m[1]))
	}

	if m := categoriesRe.FindSubmatch(body); m != nil {
		for _, cm := range categoryRe.FindAllSubmatch(m[1], -1) {
			scene.Tags = append(scene.Tags, strings.TrimSpace(string(cm[1])))
		}
	}

	if m := descriptionRe.FindSubmatch(body); m != nil {
		desc := htmlTagRe.ReplaceAll(m[1], []byte("\n"))
		desc = []byte(html.UnescapeString(string(desc)))
		desc = []byte(strings.TrimSpace(string(desc)))
		scene.Description = collapseWhitespace(string(desc))
	}

	if m := videoSrcRe.FindSubmatch(body); m != nil {
		src := string(m[1])
		if !strings.HasPrefix(src, "http") {
			src = s.base + src
		}
		scene.Preview = src
	}

	if v := parseutil.OpenGraph(body)["og:image"]; v != "" {
		scene.Thumbnail = v
	}

	return scene, nil
}

func (s *Scraper) fetchBody(ctx context.Context, u string) ([]byte, error) {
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

func parseDate(s string) time.Time {
	t, err := time.Parse("01/02/2006", s)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func slugFromURL(u string) string {
	u = strings.TrimSuffix(u, ".html")
	if idx := strings.LastIndex(u, "/"); idx >= 0 {
		u = u[idx+1:]
	}
	return u
}

var multiNewlineRe = lazyre.New(`\n{3,}`)

func collapseWhitespace(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(l)
	}
	s = strings.Join(lines, "\n")
	return multiNewlineRe.ReplaceAllString(s, "\n\n")
}
