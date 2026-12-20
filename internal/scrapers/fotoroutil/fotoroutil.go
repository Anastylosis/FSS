// Package fotoroutil scrapes WordPress studios that expose the standard,
// unauthenticated REST API with scenes as plain `post` objects (the Fotoro
// fetish network — Chastity Babes, Metal Bondage, HuCows, etc. — plus other
// vanilla-WordPress paysites). Content categories come from the post's
// categories. Post tags become performers by default (Fotoro tags scenes with
// model names) or Scene.Tags when TagsAsTags is set. There is no duration
// field anywhere in the WP REST payload.
package fotoroutil

import (
	"context"
	"errors"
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

type SiteConfig struct {
	ID       string
	Studio   string
	SiteBase string // e.g. "https://www.hucows.com" — no trailing slash; may include a /blog subpath
	// TagsAsTags routes WP post tags to Scene.Tags instead of Scene.Performers.
	// Fotoro sites tag scenes with performer names (default false); generic
	// WordPress studios tag with keywords, so they set this true.
	TagsAsTags bool
	Patterns   []string
	MatchRe    *regexp.Regexp
	// Timeout overrides the HTTP client timeout. Sites with large catalogues
	// can take well past the default on a 100-post page — Brutal Master's
	// first page is ~4 MB and needs ~40s. Zero means defaultTimeout.
	Timeout time.Duration
}

type Scraper struct {
	cfg    SiteConfig
	Client *http.Client
}

// defaultTimeout is the HTTP client timeout for sites that do not override it.
const defaultTimeout = 30 * time.Second

func New(cfg SiteConfig) *Scraper {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	return &Scraper{
		cfg:    cfg,
		Client: httpx.NewClient(timeout),
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string { return s.cfg.ID }
func (s *Scraper) Patterns() []string {
	return append(s.cfg.Patterns, strings.TrimPrefix(s.cfg.SiteBase, "https://")+"/tag/{slug}")
}
func (s *Scraper) MatchesURL(u string) bool { return s.cfg.MatchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

// ---- API types ----

type wpPost struct {
	ID         int        `json:"id"`
	Date       string     `json:"date"`
	Link       string     `json:"link"`
	Title      wpRendered `json:"title"`
	Excerpt    wpRendered `json:"excerpt"`
	Content    wpRendered `json:"content"`
	Tags       []int      `json:"tags"`
	Categories []int      `json:"categories"`
	JetpackImg string     `json:"jetpack_featured_media_url"`
}

type wpRendered struct {
	Rendered string `json:"rendered"`
}

type wpTerm struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// ---- runner ----

var tagSlugRe = lazyre.New(`/tag/([^/?#]+)`)

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	// Each request before the walk takes a pacer slot; the first goes out at once.
	requested := false
	pace := func() bool {
		first := !requested
		requested = true
		if p := scraper.PacerFrom(ctx); p != nil {
			return p.Wait(ctx)
		}
		if first {
			return ctx.Err() == nil
		}
		return scraper.Pace(ctx, opts.Delay)
	}

	scraper.Debugf(1, "%s: fetching tags + categories", s.cfg.ID)
	tagMap, err := s.fetchTerms(ctx, "tags", pace)
	if err != nil {
		if ctx.Err() == nil {
			s.sendErr(ctx, out, fmt.Errorf("tags: %w", err))
		}
		return
	}
	catMap, err := s.fetchTerms(ctx, "categories", pace)
	if err != nil {
		if ctx.Err() == nil {
			s.sendErr(ctx, out, fmt.Errorf("categories: %w", err))
		}
		return
	}

	var tagFilter int
	if m := tagSlugRe.FindStringSubmatch(studioURL); m != nil {
		slug := strings.TrimRight(m[1], "/")
		scraper.Debugf(1, "%s: detected tag page: %s", s.cfg.ID, slug)
		if !pace() {
			return
		}
		tagFilter, err = s.resolveTagID(ctx, slug)
		if err != nil {
			if ctx.Err() == nil {
				s.sendErr(ctx, out, fmt.Errorf("resolve tag %q: %w", slug, err))
			}
			return
		}
		scraper.Debugf(1, "%s: resolved tag %q to ID %d", s.cfg.ID, slug, tagFilter)
	}

	// Paginate spaces page 1 itself only when a pacer is on the context.
	if scraper.PacerFrom(ctx) == nil && !scraper.Pace(ctx, opts.Delay) {
		return
	}
	now := time.Now().UTC()
	knowsPages := false
	scraper.Paginate(ctx, opts, s.cfg.ID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		posts, total, totalPages, err := s.fetchPosts(ctx, page, tagFilter, page > 1 && !knowsPages)
		if err != nil {
			return scraper.PageResult{}, err
		}
		if totalPages > 0 {
			knowsPages = true
		}
		scenes := make([]models.Scene, len(posts))
		for i, p := range posts {
			scenes[i] = s.postToScene(studioURL, p, tagMap, catMap, now)
		}
		return scraper.PageResult{Scenes: scenes, Total: total, Done: len(posts) < 100 || (totalPages > 0 && page >= totalPages)}, nil
	})
}

func (s *Scraper) sendErr(ctx context.Context, out chan<- scraper.SceneResult, err error) {
	select {
	case out <- scraper.Error(err):
	case <-ctx.Done():
	}
}

// ---- term fetching ----

func (s *Scraper) fetchTerms(ctx context.Context, kind string, pace func() bool) (map[int]string, error) {
	terms := make(map[int]string)
	knowsPages := false
	for page := 1; ; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !pace() {
			return nil, ctx.Err()
		}
		u := fmt.Sprintf("%s/wp-json/wp/v2/%s?per_page=100&page=%d&_fields=id,name", s.cfg.SiteBase, kind, page)
		resp, err := httpx.Do(ctx, s.Client, httpx.Request{
			URL:     u,
			Headers: httpx.BrowserHeaders(httpx.UserAgentChrome),
		})
		if err != nil {
			// WP answers 400 past the last page, but a 400 is the end only when
			// the pager headers never said how many pages there are.
			var se *httpx.StatusError
			if page > 1 && !knowsPages && errors.As(err, &se) && se.StatusCode == http.StatusBadRequest {
				break
			}
			return nil, fmt.Errorf("%s page %d: %w", kind, page, err)
		}
		totalPages, _ := strconv.Atoi(resp.Header.Get("X-WP-TotalPages"))
		if totalPages > 0 {
			knowsPages = true
		}
		var batch []wpTerm
		err = func() error {
			defer func() { _ = resp.Body.Close() }()
			return httpx.DecodeJSON(resp.Body, &batch)
		}()
		if err != nil {
			return nil, fmt.Errorf("%s decode: %w", kind, err)
		}
		for _, t := range batch {
			terms[t.ID] = html.UnescapeString(t.Name)
		}
		if len(batch) < 100 || (totalPages > 0 && page >= totalPages) {
			break
		}
	}
	return terms, nil
}

func (s *Scraper) resolveTagID(ctx context.Context, slug string) (int, error) {
	u := fmt.Sprintf("%s/wp-json/wp/v2/tags?slug=%s&_fields=id", s.cfg.SiteBase, slug)
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{
		URL:     u,
		Headers: httpx.BrowserHeaders(httpx.UserAgentChrome),
	})
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	var tags []wpTerm
	if err := httpx.DecodeJSON(resp.Body, &tags); err != nil {
		return 0, err
	}
	if len(tags) == 0 {
		return 0, fmt.Errorf("tag %q not found", slug)
	}
	return tags[0].ID, nil
}

// ---- post fetching ----

// fetchPosts reads one page of posts. pastEndOK treats HTTP 400 as the end of
// the listing, which is only safe when the pager headers have not already said
// how many pages exist: WP also answers 400 for a malformed request.
func (s *Scraper) fetchPosts(ctx context.Context, page, tagID int, pastEndOK bool) ([]wpPost, int, int, error) {
	u := fmt.Sprintf("%s/wp-json/wp/v2/posts?per_page=100&page=%d&orderby=date&order=desc&_fields=id,date,link,title,excerpt,content,tags,categories,jetpack_featured_media_url",
		s.cfg.SiteBase, page)
	if tagID > 0 {
		u += fmt.Sprintf("&tags=%d", tagID)
	}
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{
		URL:     u,
		Headers: httpx.BrowserHeaders(httpx.UserAgentChrome),
	})
	if err != nil {
		var se *httpx.StatusError
		if pastEndOK && errors.As(err, &se) && se.StatusCode == http.StatusBadRequest {
			return nil, 0, 0, nil // past last page
		}
		return nil, 0, 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	total, _ := strconv.Atoi(resp.Header.Get("X-WP-Total"))
	totalPages, _ := strconv.Atoi(resp.Header.Get("X-WP-TotalPages"))

	var posts []wpPost
	if err := httpx.DecodeJSON(resp.Body, &posts); err != nil {
		return nil, 0, 0, fmt.Errorf("decode: %w", err)
	}
	return posts, total, totalPages, nil
}

// ---- scene conversion ----

var (
	imgSrcRe = lazyre.New(`<img[^>]+src="([^"]+)"`)
	tagStrip = lazyre.New(`<[^>]+>`)
)

func (s *Scraper) postToScene(studioURL string, p wpPost, tagMap, catMap map[int]string, now time.Time) models.Scene {
	var date time.Time
	if p.Date != "" {
		if t, err := time.Parse("2006-01-02T15:04:05", p.Date); err == nil {
			date = t.UTC()
		}
	}

	var tagNames []string
	for _, tid := range p.Tags {
		if name, ok := tagMap[tid]; ok {
			tagNames = append(tagNames, name)
		}
	}
	var categories []string
	for _, cid := range p.Categories {
		if name, ok := catMap[cid]; ok && !strings.EqualFold(name, "Uncategorized") {
			categories = append(categories, name)
		}
	}

	thumb := p.JetpackImg
	if thumb == "" {
		if m := imgSrcRe.FindStringSubmatch(p.Content.Rendered); m != nil {
			thumb = m[1]
		}
	}

	url := p.Link
	if !strings.HasPrefix(url, "http") {
		url = s.cfg.SiteBase + url
	}

	scene := models.Scene{
		ID:          strconv.Itoa(p.ID),
		SiteID:      s.cfg.ID,
		StudioURL:   studioURL,
		Title:       html.UnescapeString(p.Title.Rendered),
		URL:         url,
		Date:        date,
		Description: cleanText(p.Excerpt.Rendered),
		Thumbnail:   thumb,
		Categories:  categories,
		Studio:      s.cfg.Studio,
		ScrapedAt:   now,
	}
	if s.cfg.TagsAsTags {
		scene.Tags = tagNames
	} else {
		scene.Performers = tagNames
	}
	return scene
}

func cleanText(htmlStr string) string {
	s := tagStrip.ReplaceAllString(htmlStr, "")
	s = html.UnescapeString(s)
	return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
}
