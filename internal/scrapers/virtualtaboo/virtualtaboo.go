package virtualtaboo

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

type siteConfig struct {
	siteID     string
	domain     string
	studioName string
	listPath   string
}

var sites = []siteConfig{
	{"darkroomvr", "darkroomvr.com", "Dark Room VR", "/video"},
	{"onlytarts", "onlytarts.com", "OnlyTarts", "/video"},
	{"virtualtaboo", "virtualtaboo.com", "Virtual Taboo", "/videos"},
}

type Scraper struct {
	cfg          siteConfig
	client       *http.Client
	baseOverride string
	matchRe      *regexp.Regexp
}

func init() {
	for _, cfg := range sites {
		escaped := strings.ReplaceAll(cfg.domain, ".", `\.`)
		s := &Scraper{
			cfg:     cfg,
			client:  httpx.NewClient(30 * time.Second),
			matchRe: regexp.MustCompile(fmt.Sprintf(`^https?://(?:www\.)?%s(?:/|$)`, escaped)),
		}
		scraper.Register(s)
	}
}

func (s *Scraper) ID() string { return s.cfg.siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		s.cfg.domain + s.cfg.listPath,
		s.cfg.domain + "/pornstars/{slug}",
	}
}

func (s *Scraper) MatchesURL(u string) bool { return s.matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

func (s *Scraper) base() string {
	if s.baseOverride != "" {
		return s.baseOverride
	}
	return "https://" + s.cfg.domain
}

type listEntry struct {
	slug       string
	url        string
	title      string
	performers []string
	thumbnail  string
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	// The live site uses /pornstars/{slug} for performer pages; /model/ is kept
	// for backward compatibility with older stored URLs.
	model := strings.Contains(studioURL, "/pornstars/") || strings.Contains(studioURL, "/model/")
	if model {
		scraper.Debugf(1, "%s: scraping performer page", s.cfg.siteID)
	} else {
		scraper.WarnURLFallthrough(s.cfg.siteID, studioURL)
	}

	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[listEntry]{
		SiteID:  s.cfg.siteID,
		Workers: 3,
		CardID:  func(e listEntry) string { return e.slug },
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[listEntry], error) {
			if model {
				body, err := s.fetchHTML(ctx, studioURL)
				if err != nil {
					return scraper.CrawlPage[listEntry]{}, err
				}
				entries, raw := s.parseListing(body)
				return scraper.CrawlPage[listEntry]{Cards: entries, Raw: raw, Total: len(entries), Done: true}, nil
			}
			body, err := s.fetchHTML(ctx, fmt.Sprintf("%s%s?page=%d", s.base(), s.cfg.listPath, page))
			if err != nil {
				return scraper.CrawlPage[listEntry]{}, err
			}
			entries, raw := s.parseListing(body)
			total := 0
			if page == 1 {
				total = parseMaxPage(body) * len(entries)
			}
			return scraper.CrawlPage[listEntry]{Cards: entries, Raw: raw, Total: total, Done: raw > 0 && !hasNextPage(body, page)}, nil
		},
		Detail: func(ctx context.Context, e listEntry) (models.Scene, error) {
			return s.fetchDetail(ctx, e, studioURL)
		},
	})
}

var (
	cardRe      = lazyre.New(`(?s)video-card__item[^>]*>\s*<a class="image-container" href="([^"]+)"`)
	cardTitleRe = lazyre.New(`(?s)<div class="video-card__title">\s*(.*?)\s*</div>`)
	cardActorRe = lazyre.New(`<a href="[^"]*/(?:model|pornstars)/[^"]*">([^<]+)</a>`)
	cardThumbRe = lazyre.New(`<img src="([^"]+)"`)
	pageRe      = lazyre.New(`[?&]page=(\d+)`)
)

func (s *Scraper) parseListingEntries(body []byte) []listEntry {
	entries, _ := s.parseListing(body)
	return entries
}

// parseListing also reports how many cards the page held before dropping
// duplicates and non-scene links; that raw count ends the walk.
func (s *Scraper) parseListing(body []byte) (entries []listEntry, raw int) {
	page := string(body)
	seen := make(map[string]bool)
	base := s.base()

	parts := strings.Split(page, `video-card__item`)
	for _, part := range parts[1:] {
		m := cardRe.FindStringSubmatch("video-card__item" + part)
		if m == nil {
			continue
		}
		raw++

		videoURL := m[1]
		slug := extractSlug(videoURL)
		if slug == "" || slug == "best" || seen[slug] {
			continue
		}
		seen[slug] = true

		if !strings.HasPrefix(videoURL, "http") {
			videoURL = base + videoURL
		}

		e := listEntry{
			slug: slug,
			url:  videoURL,
		}

		if tm := cardTitleRe.FindStringSubmatch(part); tm != nil {
			e.title = strings.TrimSpace(html.UnescapeString(tm[1]))
		}

		for _, am := range cardActorRe.FindAllStringSubmatch(part, -1) {
			name := strings.TrimSpace(html.UnescapeString(am[1]))
			if name != "" {
				e.performers = append(e.performers, name)
			}
		}

		if tm := cardThumbRe.FindStringSubmatch(part); tm != nil {
			e.thumbnail = html.UnescapeString(tm[1])
		}

		entries = append(entries, e)
	}

	return entries, raw
}

var slugRe = lazyre.New(`/videos?/(.+?)(?:\?|$)`)

func extractSlug(rawURL string) string {
	m := slugRe.FindStringSubmatch(rawURL)
	if m == nil {
		return ""
	}
	return m[1]
}

func parseMaxPage(body []byte) int {
	maxPage := 0
	for _, m := range pageRe.FindAllSubmatch(body, -1) {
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

func hasNextPage(body []byte, current int) bool {
	for _, m := range pageRe.FindAllSubmatch(body, -1) {
		n := 0
		for _, c := range m[1] {
			n = n*10 + int(c-'0')
		}
		if n > current {
			return true
		}
	}
	return false
}

var (
	jsonLDRe    = lazyre.New(`(?s)<script type="application/ld\+json">(.*?)</script>`)
	jldNameRe   = lazyre.New(`"name"\s*:\s*"([^"]+)"`)
	jldDescRe   = lazyre.New(`"description"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	jldDateRe   = lazyre.New(`"uploadDate"\s*:\s*"(\d{4}-\d{2}-\d{2})`)
	jldDurRe    = lazyre.New(`"duration"\s*:\s*"T(\d+)H(\d+)M(\d+)S"|"duration"\s*:\s*"T(\d+)M(\d+)S"|"duration"\s*:\s*"T(\d+)M`)
	jldThumbRe  = lazyre.New(`"thumbnailUrl"\s*:\s*"([^"]+)"`)
	tagLinkRe   = lazyre.New(`/tag/[^"]*">([^<]+)</a>`)
	modelLinkRe = lazyre.New(`/(?:model|pornstars)/[^"]*">([^<\n]+)</a>`)
)

func (s *Scraper) fetchDetail(ctx context.Context, entry listEntry, studioURL string) (models.Scene, error) {
	body, err := s.fetchHTML(ctx, entry.url)
	if err != nil {
		return s.listingScene(entry, studioURL), fmt.Errorf("detail %s: %w", entry.slug, err)
	}

	return s.parseDetail(body, entry, studioURL), nil
}

func (s *Scraper) listingScene(entry listEntry, studioURL string) models.Scene {
	return models.Scene{
		ID:         entry.slug,
		SiteID:     s.cfg.siteID,
		StudioURL:  studioURL,
		Title:      entry.title,
		URL:        entry.url,
		Thumbnail:  entry.thumbnail,
		Performers: entry.performers,
		Studio:     s.cfg.studioName,
		ScrapedAt:  time.Now().UTC(),
	}
}

func (s *Scraper) parseDetail(body []byte, entry listEntry, studioURL string) models.Scene {
	scene := s.listingScene(entry, studioURL)

	jld := jsonLDRe.FindSubmatch(body)
	if jld != nil {
		block := string(jld[1])

		if scene.Title == "" {
			if m := jldNameRe.FindStringSubmatch(block); m != nil {
				scene.Title = html.UnescapeString(m[1])
			}
		}

		if m := jldDescRe.FindStringSubmatch(block); m != nil {
			scene.Description = strings.TrimSpace(html.UnescapeString(unescapeJSONString(m[1])))
		}

		if m := jldDateRe.FindStringSubmatch(block); m != nil {
			if t, err := time.Parse("2006-01-02", m[1]); err == nil {
				scene.Date = t.UTC()
			}
		}

		if m := jldDurRe.FindStringSubmatch(block); m != nil {
			scene.Duration = parseDuration(m)
		}

		if scene.Thumbnail == "" {
			if m := jldThumbRe.FindStringSubmatch(block); m != nil {
				scene.Thumbnail = m[1]
			}
		}
	}

	if len(scene.Performers) == 0 {
		for _, m := range modelLinkRe.FindAllSubmatch(body, -1) {
			name := strings.TrimSpace(html.UnescapeString(string(m[1])))
			if name != "" {
				scene.Performers = appendUnique(scene.Performers, name)
			}
		}
	}

	for _, m := range tagLinkRe.FindAllSubmatch(body, -1) {
		tag := strings.TrimSpace(html.UnescapeString(string(m[1])))
		if tag != "" {
			scene.Tags = append(scene.Tags, tag)
		}
	}

	return scene
}

// unescapeJSONString decodes the body of a JSON string literal (\n, \uXXXX
// and the rest), falling back to just quotes and backslashes if it is malformed.
func unescapeJSONString(raw string) string {
	var v string
	if err := json.Unmarshal([]byte(`"`+raw+`"`), &v); err == nil {
		return v
	}
	raw = strings.ReplaceAll(raw, `\"`, `"`)
	return strings.ReplaceAll(raw, `\\`, `\`)
}

func parseDuration(m []string) int {
	if m[1] != "" {
		h := atoi(m[1])
		mins := atoi(m[2])
		sec := atoi(m[3])
		return h*3600 + mins*60 + sec
	}
	if m[4] != "" {
		mins := atoi(m[4])
		sec := atoi(m[5])
		return mins*60 + sec
	}
	if m[6] != "" {
		return atoi(m[6]) * 60
	}
	return 0
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

func appendUnique(slice []string, val string) []string {
	for _, s := range slice {
		if s == val {
			return slice
		}
	}
	return append(slice, val)
}

func (s *Scraper) fetchHTML(ctx context.Context, rawURL string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     rawURL,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}
