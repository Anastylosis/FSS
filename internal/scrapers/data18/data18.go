package data18

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/cookiejar"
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
	siteBase = "https://www.data18.com"
	perPage  = 30
)

type Scraper struct {
	client *http.Client
	// base is the site root. Overridable so offline tests can point the
	// listing, captcha and detail fetches at one test server — with a const
	// they could not, which is why the end-to-end test was a stub.
	base string
}

func New() *Scraper {
	jar, _ := cookiejar.New(nil)
	c := httpx.NewClient(30 * time.Second)
	c.Jar = jar
	return &Scraper{client: c, base: siteBase}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return "data18" }

func (s *Scraper) Patterns() []string {
	return []string{
		"data18.com/studios/{slug}",
		"data18.com/studios/{slug}/{sub}",
		"data18.com/name/{slug}",
		"data18.com/tags/{slug}",
	}
}

var urlMatchRe = lazyre.New(`^https?://(?:www\.)?data18\.com/(studios|name|tags)/`)

func (s *Scraper) MatchesURL(u string) bool {
	return urlMatchRe.MatchString(u)
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

type listingKind int

const (
	kindPerformer listingKind = 2
	kindStudio    listingKind = 3
	kindTag       listingKind = 4
)

type listingConfig struct {
	kind  listingKind
	slug  string
	slug2 string
}

var (
	studioSubRe  = lazyre.New(`data18\.com/studios/([^/?#]+)/([^/?#]+)`)
	studioPathRe = lazyre.New(`data18\.com/studios/([^/?#]+)`)
	namePathRe   = lazyre.New(`data18\.com/name/([^/?#]+)`)
	tagPathRe    = lazyre.New(`data18\.com/tags/([^/?#]+)`)
)

func classifyURL(rawURL string) listingConfig {
	if m := studioSubRe.FindStringSubmatch(rawURL); m != nil {
		return listingConfig{kind: kindStudio, slug: m[1], slug2: m[2]}
	}
	if m := studioPathRe.FindStringSubmatch(rawURL); m != nil {
		return listingConfig{kind: kindStudio, slug: m[1]}
	}
	if m := namePathRe.FindStringSubmatch(rawURL); m != nil {
		return listingConfig{kind: kindPerformer, slug: m[1]}
	}
	if m := tagPathRe.FindStringSubmatch(rawURL); m != nil {
		return listingConfig{kind: kindTag, slug: m[1]}
	}
	return listingConfig{kind: kindStudio}
}

func (lc listingConfig) ajaxURL(base string, page int) string {
	return fmt.Sprintf("%s/sys/page.php?t=%d&b=1&o=0&html=%s&html2=%s&total=&doquery=1&spage=%d&dopage=1",
		base, lc.kind, lc.slug, lc.slug2, page)
}

func (s *Scraper) bootstrap(ctx context.Context) error {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     s.base + "/sys/captcha",
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return fmt.Errorf("captcha bootstrap: %w", err)
	}
	_ = resp.Body.Close()
	return nil
}

type listEntry struct {
	id         string
	title      string
	url        string
	date       string
	thumbnail  string
	performers []string
	studio     string
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	lc := classifyURL(studioURL)
	maxPage := 0

	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[listEntry]{
		SiteID:  "data18",
		Workers: 3,
		CardID:  func(e listEntry) string { return e.id },
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[listEntry], error) {
			var body []byte
			var err error
			if page == 1 {
				// The studio page seeds the cookies and is page 1 itself.
				if err = s.bootstrap(ctx); err != nil {
					return scraper.CrawlPage[listEntry]{}, err
				}
				if !scraper.Pace(ctx, opts.Delay) {
					return scraper.CrawlPage[listEntry]{}, ctx.Err()
				}
				body, err = s.fetchPage(ctx, studioURL)
			} else {
				body, err = s.fetchAjax(ctx, lc.ajaxURL(s.base, page), studioURL)
			}
			if err != nil {
				return scraper.CrawlPage[listEntry]{}, err
			}

			entries := parseSceneCards(s.base, body)
			raw := len(itemDivRe.FindAllIndex(body, -1))
			total := extractTotal(body)
			if page == 1 && total > 0 {
				maxPage = (total + perPage - 1) / perPage
			}
			if mp := extractMaxPage(body); mp > 0 {
				maxPage = mp
			}
			return scraper.CrawlPage[listEntry]{
				Cards: entries,
				Raw:   raw,
				Total: total,
				Done:  raw > 0 && (maxPage > 0 && page >= maxPage || page > 1 && raw < perPage),
				// A studio's own page is its whole catalogue; a performer, tag or
				// sub-studio page may be empty.
				ExpectScenes: lc.kind == kindStudio && lc.slug2 == "",
			}, nil
		},
		Detail: func(ctx context.Context, e listEntry) (models.Scene, error) {
			return s.fetchDetail(ctx, e, studioURL)
		},
	})
}

// Listing page parsing.
var (
	totalRe   = lazyre.New(`<b>([\d,]+)\s+Scenes?</b>`)
	maxPageRe = lazyre.New(`class="spagemanual"[^>]*\bmax="(\d+)"`)
	itemDivRe = lazyre.New(`<div\s+id="item\d+"`)

	sceneURLRe       = lazyre.New(`href="(?:https?://(?:www\.)?data18\.com)?/scenes/(\d+)`)
	sceneTitleRe     = lazyre.New(`class="gen12[^"]*bold[^"]*"[^>]*>\s*([^<]+?)\s*</a>`)
	dateTextRe       = lazyre.New(`((?:Jan(?:uary)?|Feb(?:ruary)?|Mar(?:ch)?|Apr(?:il)?|May|Jun(?:e)?|Jul(?:y)?|Aug(?:ust)?|Sep(?:tember)?|Oct(?:ober)?|Nov(?:ember)?|Dec(?:ember)?)\s+\d{1,2},?\s+\d{4})`)
	thumbDataSrcRe   = lazyre.New(`data-src="(https?://cdn\.dt18\.com/[^"]+)"`)
	thumbSrcRe       = lazyre.New(`src="(https?://cdn\.dt18\.com/media/[^"]+)"`)
	performerLinkRe  = lazyre.New(`<a\s+href="(?:https?://(?:www\.)?data18\.com)?/name/[^"]*"[^>]*>([^<]+)</a>`)
	listStudioLinkRe = lazyre.New(`(?:Webserie|Site):\s*<a\s+href="(?:https?://(?:www\.)?data18\.com)?/studios/[^"]*"[^>]*>([^<]+)</a>`)
)

func parseSceneCards(base string, body []byte) []listEntry {
	s := string(body)
	locs := itemDivRe.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return nil
	}

	entries := make([]listEntry, 0, len(locs))
	seen := make(map[string]bool)

	for i, loc := range locs {
		start := loc[0]
		end := len(s)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		block := s[start:end]

		idMatch := sceneURLRe.FindStringSubmatch(block)
		if idMatch == nil {
			continue
		}
		id := idMatch[1]
		if seen[id] {
			continue
		}
		seen[id] = true

		e := listEntry{
			id:  id,
			url: fmt.Sprintf("%s/scenes/%s", base, id),
		}

		if m := sceneTitleRe.FindStringSubmatch(block); m != nil {
			e.title = strings.TrimSpace(html.UnescapeString(m[1]))
		}

		if m := dateTextRe.FindStringSubmatch(block); m != nil {
			e.date = m[1]
		}

		if m := thumbDataSrcRe.FindStringSubmatch(block); m != nil {
			e.thumbnail = m[1]
		} else if m := thumbSrcRe.FindStringSubmatch(block); m != nil {
			e.thumbnail = m[1]
		}

		perfSeen := map[string]bool{}
		for _, m := range performerLinkRe.FindAllStringSubmatch(block, -1) {
			name := normalizeName(m[1])
			if name != "" && !perfSeen[name] {
				perfSeen[name] = true
				e.performers = append(e.performers, name)
			}
		}

		if m := listStudioLinkRe.FindStringSubmatch(block); m != nil {
			e.studio = normalizeName(m[1])
		}

		entries = append(entries, e)
	}

	return entries
}

func extractTotal(body []byte) int {
	m := totalRe.FindSubmatch(body)
	if m == nil {
		return 0
	}
	s := strings.ReplaceAll(string(m[1]), ",", "")
	n, _ := strconv.Atoi(s)
	return n
}

func extractMaxPage(body []byte) int {
	m := maxPageRe.FindSubmatch(body)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(string(m[1]))
	return n
}

// Detail page parsing.
var (
	detailDurationRe  = lazyre.New(`Duration:\s*<b>\s*(\d+)\s*min(?:,?\s*(\d+)\s*sec)?`)
	detailDescRe      = lazyre.New(`(?s)class="[^"]*boxdesc[^"]*">\s*(.*?)\s*</div>`)
	detailTagRe       = lazyre.New(`<a\s+href="(?:https?://(?:www\.)?data18\.com)?/tags/[^"]*"[^>]*>([^<]+)</a>`)
	detailPerformerRe = lazyre.New(`<a\s+href="(?:https?://(?:www\.)?data18\.com)?/name/[^"]*"[^>]*class="[^"]*bold[^"]*"[^>]*>([^<]+)</a>`)
	detailStudioRe    = lazyre.New(`<b>Studio</b>:\s*<a[^>]*>([^<]+)</a>`)
	detailDateFullRe  = lazyre.New(`Release date</b>:\s*((?:January|February|March|April|May|June|July|August|September|October|November|December)\s+\d{1,2},?\s+\d{4})`)
	detailDateMonthRe = lazyre.New(`Release date</b>:\s*((?:January|February|March|April|May|June|July|August|September|October|November|December),?\s+\d{4})`)
	stripTagsRe       = lazyre.New(`<[^>]+>`)
)

func (s *Scraper) fetchDetail(ctx context.Context, entry listEntry, studioURL string) (models.Scene, error) {
	now := time.Now().UTC()
	scene := models.Scene{
		ID:         entry.id,
		SiteID:     "data18",
		StudioURL:  studioURL,
		Title:      entry.title,
		URL:        entry.url,
		Thumbnail:  entry.thumbnail,
		Performers: entry.performers,
		Studio:     entry.studio,
		ScrapedAt:  now,
	}

	badDate := ""
	if entry.date != "" {
		scene.Date = parseDate(entry.date)
		if scene.Date.IsZero() {
			badDate = entry.date
		}
	}

	body, err := s.fetchPage(ctx, entry.url)
	if err != nil {
		return scene, fmt.Errorf("detail %s: %w", entry.id, err)
	}

	if m := detailDurationRe.FindSubmatch(body); m != nil {
		mins, _ := strconv.Atoi(string(m[1]))
		secs := 0
		if len(m) > 2 && len(m[2]) > 0 {
			secs, _ = strconv.Atoi(string(m[2]))
		}
		scene.Duration = mins*60 + secs
	}

	if m := detailDescRe.FindSubmatch(body); m != nil {
		desc := stripTagsRe.ReplaceAll(m[1], []byte(" "))
		scene.Description = strings.Join(strings.Fields(html.UnescapeString(string(desc))), " ")
	}

	if idx := strings.Index(string(body), "Categories:"); idx >= 0 {
		section := string(body[idx:])
		if endIdx := strings.Index(section, "</div>"); endIdx > 0 {
			section = section[:endIdx]
		}
		tagSeen := map[string]bool{}
		for _, m := range detailTagRe.FindAllStringSubmatch(section, -1) {
			tag := normalizeName(m[1])
			if tag != "" && !tagSeen[tag] {
				tagSeen[tag] = true
				scene.Tags = append(scene.Tags, tag)
			}
		}
	}

	if detailPerfs := parseDetailPerformers(body); len(detailPerfs) > 0 {
		scene.Performers = detailPerfs
	}

	if scene.Studio == "" {
		if m := detailStudioRe.FindSubmatch(body); m != nil {
			scene.Studio = strings.TrimSpace(html.UnescapeString(string(m[1])))
		}
	}

	if scene.Date.IsZero() {
		if m := detailDateFullRe.FindSubmatch(body); m != nil {
			scene.Date = parseDate(string(m[1]))
			if scene.Date.IsZero() {
				badDate = string(m[1])
			}
		} else if m := detailDateMonthRe.FindSubmatch(body); m != nil {
			scene.Date = parseMonthYear(string(m[1]))
			if scene.Date.IsZero() {
				badDate = string(m[1])
			}
		}
	}

	if scene.Date.IsZero() && badDate != "" {
		return scene, scraper.NonFatal(scraper.ParseError(entry.url, fmt.Errorf("unreadable date %q", badDate)))
	}
	return scene, nil
}

func parseDetailPerformers(body []byte) []string {
	var performers []string
	seen := map[string]bool{}
	for _, m := range detailPerformerRe.FindAllSubmatch(body, -1) {
		name := normalizeName(string(m[1]))
		if name != "" && !seen[name] {
			seen[name] = true
			performers = append(performers, name)
		}
	}
	return performers
}

func normalizeName(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(html.UnescapeString(s))), " ")
}

func parseDate(s string) time.Time {
	t, _ := parseutil.TryParseDate(strings.TrimSpace(s), "January 2, 2006", "January 2 2006", "Jan 2, 2006", "Jan 2 2006")
	return t
}

func parseMonthYear(s string) time.Time {
	t, _ := parseutil.TryParseDate(strings.TrimSpace(s), "January, 2006", "January 2006", "Jan, 2006", "Jan 2006")
	return t
}

func (s *Scraper) fetchPage(ctx context.Context, url string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     url,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

func (s *Scraper) fetchAjax(ctx context.Context, url, referer string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL: url,
		Headers: func() map[string]string {
			h := httpx.BrowserHeaders(httpx.UserAgentFirefox)
			h["Accept"] = "text/html, */*; q=0.01"
			h["X-Requested-With"] = "XMLHttpRequest"
			h["Referer"] = referer
			return h
		}(),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}
