package lucasentertainment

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
	"github.com/Anastylosis/FSS/parseutil"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	apiPath         = "/wp-json/wp/v2/posts"
	sceneCategoryID = 10
	perPage         = 100
)

type siteConfig struct {
	siteID     string
	domain     string
	studioName string
}

var sites = []siteConfig{
	{"lucasentertainment", "lucasentertainment.com", "Lucas Entertainment"},
	{"lucasraunch", "lucasraunch.com", "Lucas Raunch"},
}

type Scraper struct {
	cfg     siteConfig
	client  *http.Client
	base    string
	matchRe *regexp.Regexp
}

func init() {
	for _, cfg := range sites {
		escaped := strings.ReplaceAll(cfg.domain, ".", `\.`)
		s := &Scraper{
			cfg:     cfg,
			client:  httpx.NewClient(30 * time.Second),
			base:    "https://www." + cfg.domain,
			matchRe: regexp.MustCompile(fmt.Sprintf(`^https?://(?:www\.)?%s(?:/|$)`, escaped)),
		}
		scraper.Register(s)
	}
}

func (s *Scraper) ID() string { return s.cfg.siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		s.cfg.domain,
		s.cfg.domain + "/tag/{slug}",
	}
}

var tagRe = lazyre.New(`/tag/([^/]+)`)

func (s *Scraper) MatchesURL(u string) bool {
	return s.matchRe.MatchString(u)
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

type wpPost struct {
	ID      int    `json:"id"`
	DateGMT string `json:"date_gmt"`
	Slug    string `json:"slug"`
	Link    string `json:"link"`
	Title   struct {
		Rendered string `json:"rendered"`
	} `json:"title"`
	Content struct {
		Rendered string `json:"rendered"`
	} `json:"content"`
	FeaturedMedia int    `json:"featured_media"`
	YoastHead     string `json:"yoast_head"`
	Embedded      struct {
		Media []struct {
			SourceURL string `json:"source_url"`
		} `json:"wp:featuredmedia"`
		Terms [][]struct {
			Name     string `json:"name"`
			Taxonomy string `json:"taxonomy"`
		} `json:"wp:term"`
	} `json:"_embedded"`
}

type wpTag struct {
	ID int `json:"id"`
}

func jsonHeaders() map[string]string {
	h := httpx.BrowserHeaders(httpx.UserAgentFirefox)
	h["Accept"] = "application/json"
	return h
}

func (s *Scraper) resolveTag(ctx context.Context, slug string) (int, error) {
	u := fmt.Sprintf("%s/wp-json/wp/v2/tags?slug=%s", s.base, slug)
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     u,
		Headers: jsonHeaders(),
	})
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	var tags []wpTag
	if err := httpx.DecodeJSON(resp.Body, &tags); err != nil {
		return 0, fmt.Errorf("decoding tags: %w", err)
	}
	if len(tags) == 0 {
		return 0, fmt.Errorf("tag not found: %s", slug)
	}
	return tags[0].ID, nil
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	var tagFilter string
	if m := tagRe.FindStringSubmatch(studioURL); m != nil {
		tagID, err := s.resolveTag(ctx, m[1])
		if err != nil {
			send(ctx, out, scraper.Error(fmt.Errorf("resolving tag: %w", err)))
			return
		}
		tagFilter = fmt.Sprintf("&tags=%d", tagID)
	}

	now := time.Now().UTC()
	scraper.Paginate(ctx, opts, s.cfg.siteID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		posts, total, err := s.fetchPage(ctx, page, tagFilter)
		if err != nil {
			return scraper.PageResult{}, err
		}

		scenes := make([]models.Scene, len(posts))
		for i, p := range posts {
			scenes[i] = s.toScene(studioURL, p, now)
		}

		totalPages := (total + perPage - 1) / perPage
		return scraper.PageResult{
			Scenes: scenes,
			Total:  total,
			Done:   page >= totalPages,
		}, nil
	})
}

func (s *Scraper) fetchPage(ctx context.Context, page int, filter string) ([]wpPost, int, error) {
	u := fmt.Sprintf("%s%s?categories=%d&per_page=%d&page=%d&orderby=date&order=desc&_embed%s", s.base, apiPath, sceneCategoryID, perPage, page, filter)
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     u,
		Headers: jsonHeaders(),
	})
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	total, _ := strconv.Atoi(resp.Header.Get("X-WP-Total"))

	var posts []wpPost
	if err := httpx.DecodeJSON(resp.Body, &posts); err != nil {
		return nil, 0, fmt.Errorf("decoding response: %w", err)
	}
	return posts, total, nil
}

var (
	htmlTagRe = lazyre.New(`<[^>]+>`)
)

func (s *Scraper) toScene(studioURL string, p wpPost, now time.Time) models.Scene {
	title := html.UnescapeString(p.Title.Rendered)

	desc := htmlTagRe.ReplaceAllString(p.Content.Rendered, "")
	desc = html.UnescapeString(strings.TrimSpace(desc))

	sc := models.Scene{
		ID:          strconv.Itoa(p.ID),
		SiteID:      s.cfg.siteID,
		StudioURL:   studioURL,
		Title:       title,
		URL:         p.Link,
		Description: desc,
		Studio:      s.cfg.studioName,
		Performers:  extractPerformers(title),
		ScrapedAt:   now,
	}

	if p.DateGMT != "" {
		if t, err := time.Parse("2006-01-02T15:04:05", p.DateGMT); err == nil {
			sc.Date = t.UTC()
		}
	}

	if len(p.Embedded.Media) > 0 && p.Embedded.Media[0].SourceURL != "" {
		sc.Thumbnail = p.Embedded.Media[0].SourceURL
	}
	if sc.Thumbnail == "" {
		if v := parseutil.OpenGraph([]byte(p.YoastHead))["og:image"]; v != "" {
			sc.Thumbnail = v
		}
	}

	for _, group := range p.Embedded.Terms {
		for _, term := range group {
			if term.Taxonomy == "post_tag" && term.Name != "" {
				sc.Tags = append(sc.Tags, term.Name)
			}
		}
	}

	return sc
}

var splitWords = map[string]bool{
	"tops": true, "bottoms": true, "fucks": true, "rides": true,
	"pounds": true, "breeds": true, "sucks": true, "services": true,
	"drills": true, "dominates": true, "owns": true, "destroys": true,
	"wrecks": true, "slams": true, "takes": true, "gets": true,
	"goes": true, "has": true, "and": true, "gives": true,
	"barebacks": true, "raw-fucks": true, "flip-fucks": true,
	"service": true, "his": true, "her": true, "their": true,
	"with": true, "in": true, "on": true, "at": true, "the": true,
	"a": true, "an": true, "to": true, "for": true, "from": true,
	"is": true, "are": true, "by": true, "of": true, "or": true,
	"big": true, "huge": true, "deep": true, "raw": true, "hard": true,
	"balls": true, "cock": true, "ass": true, "hole": true, "dick": true,
	"uncut": true, "inch": true, "double": true, "bareback": true,
}

func extractPerformers(title string) []string {
	words := strings.Fields(title)
	var names []string
	var current []string

	flush := func() {
		if len(current) >= 1 {
			names = append(names, strings.Join(current, " "))
		}
		current = nil
	}

	for _, w := range words {
		lower := strings.ToLower(w)
		lower = strings.TrimSuffix(lower, "'s")
		lower = strings.TrimSuffix(lower, "’s")
		if splitWords[lower] {
			flush()
			continue
		}
		if strings.ContainsAny(w, "0123456789-") {
			flush()
			continue
		}
		if isNameWord(w) {
			current = append(current, w)
		} else {
			flush()
		}
	}
	flush()

	var result []string
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n != "" && len(strings.Fields(n)) <= 4 {
			result = append(result, n)
		}
	}
	return result
}

func isNameWord(w string) bool {
	if len(w) == 0 {
		return false
	}
	r := rune(w[0])
	return r >= 'A' && r <= 'Z'
}

func send(ctx context.Context, ch chan<- scraper.SceneResult, r scraper.SceneResult) bool {
	select {
	case ch <- r:
		return true
	case <-ctx.Done():
		return false
	}
}
