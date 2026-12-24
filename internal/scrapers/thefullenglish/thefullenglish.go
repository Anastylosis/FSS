// Package thefullenglish scrapes The Full English (thefullenglish.net), a
// custom gay-male tour. The /updates listing mixes videos and photosets; only
// cards carrying the video icon are scenes. Cast is not on the update pages,
// so it is derived from the model pages, which list their updates. See
// docs/scrapers.md.
package thefullenglish

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/parseutil"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	siteID     = "thefullenglish"
	studioName = "The Full English"
)

var siteBase = "https://www.thefullenglish.net"

var (
	matchRe = lazyre.New(`^https?://(?:www\.)?thefullenglish\.net(?:/|$)`)

	articleRe   = lazyre.New(`(?s)<article id="post-(\d+)".*?</article>`)
	cardLinkRe  = lazyre.New(`<a href="([^"]*/updates/[^"]+)" title="([^"]*)"`)
	cardDateRe  = lazyre.New(`</strong>\s*([A-Z][a-z]+ \d{1,2}, \d{4})`)
	cardImageRe = lazyre.New(`class="entry-featured-image" src="([^"]+)"`)
	cardTextRe  = lazyre.New(`(?s)class="entry-content">(.*?)<hr`)
	detailRe    = lazyre.New(`(?s)class="update_view_content">.*?<h1[^>]*>(.*?)</h1>(.*?)<div class="call-to-action-button"`)
	modelLinkRe = lazyre.New(`href="[^"]*/models/([^"/]+)">\s*<img[^>]*>\s*<span>([^<]*)</span>`)
	nextRe      = lazyre.New(`rel="next"`)
	tagRe       = lazyre.New(`<[^>]+>`)
)

const videoIcon = `icon-facetime-video"`

type Scraper struct {
	Client *http.Client
}

func New() *Scraper { return &Scraper{Client: httpx.NewClient(30 * time.Second)} }

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{"thefullenglish.net", "thefullenglish.net/updates"}
}

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

type card struct {
	id, url, title, date, thumb, excerpt string
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	now := time.Now().UTC()
	var cast map[string][]string
	seen := map[string]bool{}
	skipped, failed := 0, false
	var castErr error
	marked := 0
	report := func(err error) {
		select {
		case out <- scraper.Error(err):
		case <-ctx.Done():
		}
	}

	scraper.Paginate(ctx, opts, siteID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		body, err := s.fetch(ctx, fmt.Sprintf("%s/updates?page=%d", siteBase, page))
		if err != nil {
			failed = true
			return scraper.PageResult{}, err
		}
		cards, hasNext := parseListing(body)
		// Raw articles, photosets included: a page that adds none is the CMS
		// repeating its last page.
		fresh := 0
		raw := articleRe.FindAllSubmatch(body, -1)
		for _, m := range raw {
			if id := string(m[1]); !seen[id] {
				seen[id] = true
				fresh++
			}
		}
		if len(raw) == 0 {
			return scraper.PageResult{ExpectScenes: true}, nil
		}
		if fresh == 0 {
			return scraper.PageResult{Done: true}, nil
		}

		var scenes []models.Scene
		detailErrs := map[string]error{}
		known := 0
		for _, c := range cards {
			if opts.Known(siteID, c.id) {
				known++
				continue
			}
			if cast == nil {
				scraper.Debugf(1, "%s: loading model pages for cast", siteID)
				cast, castErr = s.fetchCast(ctx, opts)
				if ctx.Err() != nil {
					castErr = nil
				}
			}
			if !scraper.Pace(ctx, opts.Delay) {
				return scraper.PageResult{Done: true}, nil
			}
			sc, dateErr := toScene(c, studioURL, now)
			if dateErr != nil {
				report(scraper.NonFatal(scraper.ParseError(c.url, dateErr)))
			}
			if err := s.enrich(ctx, &sc, onSiteBase(c.url)); err != nil {
				detailErrs[sc.ID] = err
			}
			sc.Performers = cast[c.id]
			// A failed model page may be any scene's missing performer (the
			// listing names no models), so every scene of the run is marked.
			if castErr != nil {
				marked++
				if _, ok := detailErrs[sc.ID]; !ok {
					detailErrs[sc.ID] = castErr
				}
			}
			scenes = append(scenes, sc)
		}
		if ctx.Err() != nil {
			return scraper.PageResult{Done: true}, nil
		}
		skipped += known
		// A page of photosets alone is still a page, so only the listing's own
		// "next" link ends the walk.
		return scraper.PageResult{Scenes: scenes, DetailErrors: detailErrs, Done: !hasNext || known > 0, Continue: hasNext && known == 0}, nil
	})
	if castErr != nil && marked == 0 {
		report(castErr)
	}
	if skipped > 0 && !failed && ctx.Err() == nil {
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
		}
	}
}

func (s *Scraper) fetch(ctx context.Context, u string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{URL: u, Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox)})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

func parseListing(body []byte) (cards []card, hasNext bool) {
	for _, m := range articleRe.FindAllSubmatch(body, -1) {
		block := m[0]
		if !strings.Contains(string(block), videoIcon) {
			continue
		}
		l := cardLinkRe.FindSubmatch(block)
		if l == nil {
			continue
		}
		c := card{id: string(m[1]), url: html.UnescapeString(string(l[1])), title: clean(string(l[2]))}
		if d := cardDateRe.FindSubmatch(block); d != nil {
			c.date = string(d[1])
		}
		if i := cardImageRe.FindSubmatch(block); i != nil {
			c.thumb = html.UnescapeString(string(i[1]))
		}
		if t := cardTextRe.FindSubmatch(block); t != nil {
			c.excerpt = clean(string(t[1]))
		}
		cards = append(cards, c)
	}
	return cards, nextRe.Match(body)
}

func (s *Scraper) enrich(ctx context.Context, sc *models.Scene, u string) error {
	body, err := s.fetch(ctx, u)
	if err != nil {
		return fmt.Errorf("detail %s: %w", u, err)
	}
	if d := parseDetail(body); d != "" {
		sc.Description = d
	}
	return nil
}

func parseDetail(body []byte) string {
	m := detailRe.FindSubmatch(body)
	if m == nil {
		return ""
	}
	text := strings.ReplaceAll(string(m[2]), "</p>", "\n")
	return clean(text)
}

// fetchCast maps update post ID to the models whose pages list it. A failed
// model page costs only that model's cast; the first failure is returned with
// what was collected.
func (s *Scraper) fetchCast(ctx context.Context, opts scraper.ListOpts) (map[string][]string, error) {
	cast := map[string][]string{}
	var firstErr error
	if !scraper.Pace(ctx, opts.Delay) {
		return cast, nil
	}
	body, err := s.fetch(ctx, siteBase+"/models")
	if err != nil {
		return cast, fmt.Errorf("model list: %w", err)
	}
	for _, m := range modelLinkRe.FindAllSubmatch(body, -1) {
		name := clean(string(m[2]))
		for page := 1; ; page++ {
			if !scraper.Pace(ctx, opts.Delay) {
				return cast, firstErr
			}
			u := fmt.Sprintf("%s/models/%s", siteBase, m[1])
			if page > 1 {
				u += fmt.Sprintf("?page=%d", page)
			}
			pb, err := s.fetch(ctx, u)
			if err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("model %s: %w", m[1], err)
				}
				break
			}
			for _, a := range articleRe.FindAllSubmatch(pb, -1) {
				id := string(a[1])
				cast[id] = append(cast[id], name)
			}
			if !nextRe.Match(pb) {
				break
			}
		}
	}
	return cast, firstErr
}

func toScene(c card, studioURL string, now time.Time) (models.Scene, error) {
	sc := models.Scene{
		ID:          c.id,
		SiteID:      siteID,
		StudioURL:   studioURL,
		Title:       c.title,
		URL:         c.url,
		Description: c.excerpt,
		Thumbnail:   c.thumb,
		Studio:      studioName,
		ScrapedAt:   now,
	}
	var dateErr error
	if d, err := parseutil.TryParseDate(c.date, "January 2, 2006"); err == nil {
		sc.Date = d.UTC()
	} else if c.date != "" {
		dateErr = err
	}
	return sc, dateErr
}

func clean(s string) string {
	s = html.UnescapeString(tagRe.ReplaceAllString(s, " "))
	lines := strings.Split(s, "\n")
	out := lines[:0]
	for _, l := range lines {
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// onSiteBase re-roots an absolute listing link on siteBase, so detail fetches
// follow the base the walk uses.
func onSiteBase(u string) string {
	p, err := url.Parse(u)
	if err != nil || p.Path == "" {
		return u
	}
	return siteBase + p.EscapedPath()
}
