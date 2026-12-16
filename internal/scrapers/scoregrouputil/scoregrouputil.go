package scoregrouputil

import (
	"context"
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

type SiteConfig struct {
	SiteID     string
	SiteBase   string
	StudioName string
	VideosPath string // e.g. "/xxx-milf-videos/"
	ModelsPath string // e.g. "/xxx-milf-models/"
}

type Scraper struct {
	Client *http.Client
	cfg    SiteConfig
}

func New(cfg SiteConfig) *Scraper {
	return &Scraper{Client: httpx.NewClient(30 * time.Second), cfg: cfg}
}
func (s *Scraper) Run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)
	singlePage := s.isModelURL(studioURL)
	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[listingScene]{
		SiteID:  s.cfg.SiteID,
		Workers: 4,
		CardID:  func(ls listingScene) string { return ls.id },
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[listingScene], error) {
			url := fmt.Sprintf("%s%s?page=%d", s.cfg.SiteBase, s.cfg.VideosPath, page)
			if singlePage {
				url = stripNATS(studioURL)
			}
			body, err := s.fetchPage(ctx, url)
			if err != nil {
				return scraper.CrawlPage[listingScene]{}, err
			}
			scenes := parseListingPage(body, s.cfg.SiteBase)
			total := len(scenes)
			if !singlePage {
				total *= extractMaxPage(body)
			}
			raw := len(sceneStartRe.FindAllIndex(body, -1))
			return scraper.CrawlPage[listingScene]{
				Cards: scenes,
				Raw:   raw,
				Total: total,
				// A card-less page is never Done, so ExpectScenes can flag a changed layout.
				Done:         singlePage || (raw > 0 && !hasNextPage(body, page)),
				ExpectScenes: !singlePage,
			}, nil
		},
		Detail: func(ctx context.Context, ls listingScene) (models.Scene, error) {
			return s.fetchDetail(ctx, studioURL, ls, 0)
		},
	})
}

func (s *Scraper) isModelURL(u string) bool {
	if s.cfg.ModelsPath != "" && strings.Contains(u, s.cfg.ModelsPath) {
		return true
	}
	return false
}

func stripNATS(u string) string {
	if idx := strings.Index(u, "?nats="); idx > 0 {
		return u[:idx]
	}
	if idx := strings.Index(u, "&nats="); idx > 0 {
		return u[:idx]
	}
	return u
}

type listingScene struct {
	id         string
	url        string
	title      string
	performers []string
	duration   int
	thumb      string
}

var (
	// The card's class list is a set of utility classes in no fixed order, and
	// the CMS keeps adding to it — Scoreland's cards became
	// `li-item compact h-100 video`, which an alternation of whole class lists
	// could not match, so 36 of the network's 93 sites parsed to zero scenes.
	// Match a li-item whose classes *contain* the card marker instead. The
	// `\b` keeps `videos` and `video-player` out while still matching
	// `video-wide`, whose hyphen is a word boundary.
	sceneStartRe = lazyre.New(`class="li-item[^"]*\b(?:video|movie)\b[^"]*"`)
	sceneLinkRe  = lazyre.New(`href="(https?://[^"]*?/(\d+)/?(?:\?[^"]*)?)"`)
	// Scoreland's template emits a stray quote after the class value —
	// `class="i-title accent-text " ">` — so the tag does not end where the
	// class attribute does; every title on those sites came out empty.
	titleRe    = lazyre.New(`class="i-title[^"]*"[^>]*>\s*([^<\s][^<]*)`)
	modelRe    = lazyre.New(`class="i-model"[^>]*>([^<]+)`)
	durationRe = lazyre.New(`class="time-ol[^"]*"[^>]*>(\d+):(\d+)\s*mins?`)
	thumbRe    = lazyre.New(`src="((?:https?:)?//[^"]*(?:posting_\d+|scoreuniverse\.com/)[^"]*\.(?:jpg|png|webp))"`)
)

func parseListingPage(body []byte, _ string) []listingScene {
	html := string(body)
	locs := sceneStartRe.FindAllStringIndex(html, -1)
	var scenes []listingScene

	for i, loc := range locs {
		start := loc[0]
		end := len(html)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		block := html[start:end]

		linkM := sceneLinkRe.FindStringSubmatch(block)
		if linkM == nil {
			continue
		}
		rawURL := linkM[1]
		id := linkM[2]

		// Strip NATS tracking from URL
		cleanURL := rawURL
		if idx := strings.Index(rawURL, "?nats="); idx > 0 {
			cleanURL = rawURL[:idx+1]
		}
		cleanURL = strings.TrimSuffix(cleanURL, "?")
		if !strings.HasSuffix(cleanURL, "/") {
			cleanURL += "/"
		}

		titleM := titleRe.FindStringSubmatch(block)
		title := ""
		if titleM != nil {
			title = strings.TrimSpace(titleM[1])
		}

		modelM := modelRe.FindStringSubmatch(block)
		var performers []string
		if modelM != nil {
			for _, p := range strings.Split(modelM[1], ",") {
				p = strings.TrimSpace(p)
				if p != "" {
					performers = append(performers, p)
				}
			}
		}

		dur := 0
		durM := durationRe.FindStringSubmatch(block)
		if durM != nil {
			mins, _ := strconv.Atoi(durM[1])
			secs, _ := strconv.Atoi(durM[2])
			dur = mins*60 + secs
		}

		thumbM := thumbRe.FindStringSubmatch(block)
		thumb := ""
		if thumbM != nil {
			thumb = thumbM[1]
		}

		scenes = append(scenes, listingScene{
			id:         id,
			url:        cleanURL,
			title:      title,
			performers: performers,
			duration:   dur,
			thumb:      thumb,
		})
	}
	return scenes
}

// The pager renders its links as a bare query (`<a href="?page=3">`), while
// tag and model links carry a path in front of theirs. Reading `page=` off the
// whole page counted those too, which inflated the scene total reported to the
// progress line — `len(scenes) * totalPages` — by however many such links a
// listing happened to carry.
//
// pagerPageRe is preferred, but a page where it finds nothing falls back to the
// loose form rather than concluding there is one page: an absolute-href pager
// would otherwise end every walk after page one, and a silent single-page
// scrape is far worse than an over-counted total.
var (
	pagerPageRe = lazyre.New(`href="\?page=(\d+)"`)
	pageRe      = lazyre.New(`page=(\d+)`)
)

func pageNumbers(body []byte) [][][]byte {
	if m := pagerPageRe.FindAllSubmatch(body, -1); len(m) > 0 {
		return m
	}
	return pageRe.FindAllSubmatch(body, -1)
}

func extractMaxPage(body []byte) int {
	maxPage := 1
	for _, m := range pageNumbers(body) {
		n, _ := strconv.Atoi(string(m[1]))
		if n > maxPage {
			maxPage = n
		}
	}
	return maxPage
}

func hasNextPage(body []byte, current int) bool {
	for _, m := range pageNumbers(body) {
		n, _ := strconv.Atoi(string(m[1]))
		if n > current {
			return true
		}
	}
	return false
}

var (
	metaDateRe    = lazyre.New(`(?:itemprop="uploadDate"|name="Date")\s+content="([^"]+)"`)
	visibleDateRe = lazyre.New(`class="label">Date:\s*</span>\s*<span class="value">([^<]+)</span>`)
	tagRe         = lazyre.New(`href="[^"]*updates-tag/([^/]+)/\d+/[^"]*"[^>]*class="btn btn-ol-2[^"]*"[^>]*>\s*([^<]+)`)
)

func (s *Scraper) fetchDetail(ctx context.Context, studioURL string, ls listingScene, _ time.Duration) (models.Scene, error) {
	scene := models.Scene{
		ID:         ls.id,
		SiteID:     s.cfg.SiteID,
		StudioURL:  studioURL,
		Title:      ls.title,
		URL:        ls.url,
		Duration:   ls.duration,
		Performers: ls.performers,
		Thumbnail:  ls.thumb,
		Studio:     s.cfg.StudioName,
		ScrapedAt:  time.Now().UTC(),
	}
	body, err := s.fetchPage(ctx, ls.url)
	if err != nil {
		return scene, fmt.Errorf("detail %s: %w", ls.id, err)
	}
	if m := metaDateRe.FindSubmatch(body); m != nil {
		if t, err := time.Parse(time.RFC3339, string(m[1])); err == nil {
			scene.Date = t.UTC()
		} else if t, err := time.Parse("2006-01-02T15:04:05+00:00", string(m[1])); err == nil {
			scene.Date = t.UTC()
		}
	}
	if scene.Date.IsZero() {
		if m := visibleDateRe.FindSubmatch(body); m != nil {
			scene.Date = parseVisibleDate(string(m[1]))
		}
	}
	if v := parseutil.OpenGraph(body)["og:description"]; v != "" {
		scene.Description = strings.TrimSpace(strings.TrimSuffix(html.UnescapeString(v), "…"))
	}
	seen := map[string]bool{}
	for _, m := range tagRe.FindAllSubmatch(body, -1) {
		name := strings.TrimSpace(string(m[2]))
		if name != "" && !seen[name] {
			seen[name] = true
			scene.Tags = append(scene.Tags, name)
		}
	}
	if scene.Title == "" {
		if m := titleRe.FindSubmatch(body); m != nil {
			scene.Title = strings.TrimSpace(string(m[1]))
		}
	}
	return scene, nil
}

func parseVisibleDate(s string) time.Time {
	cleaned := parseutil.StripOrdinalSuffix(strings.TrimSpace(s))
	if t, err := time.Parse("January 2, 2006", cleaned); err == nil {
		return t.UTC()
	}
	return time.Time{}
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
