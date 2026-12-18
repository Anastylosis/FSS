package gammautil

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	AlgoliaAppID = "TSMKFA364Q"
	AlgoliaHost  = "https://TSMKFA364Q-dsn.algolia.net"
	IndexName    = "all_scenes_latest_desc"
	ImageCDN     = "https://transform.gammacdn.com/movies"
	HitsPerPage  = 100
)

// SiteConfig holds the site-specific constants for a Gamma Entertainment site.
type SiteConfig struct {
	SiteID          string // e.g. "puretaboo", "tabooheat"
	SiteBase        string // e.g. "https://www.puretaboo.com"
	StudioName      string // e.g. "Pure Taboo"
	SiteName        string // e.g. "puretaboo" — used in Algolia filter and URL path
	RefererBase     string // override Referer for API key bootstrap (e.g. Dogfart subsites use network domain)
	BootstrapPage   string // override API key bootstrap page path (default: "/en/videos")
	ScenePathPrefix string // override scene URL path segment (default: "video"; e.g. "episode" for Playboy TV)
	AlgoliaHost     string // override for testing
}

type Scraper struct {
	Client      *http.Client
	cfg         SiteConfig
	AlgoliaHost string
}

func New(cfg SiteConfig) *Scraper {
	host := AlgoliaHost
	if cfg.AlgoliaHost != "" {
		host = cfg.AlgoliaHost
	}
	return &Scraper{
		Client:      httpx.NewClient(30 * time.Second),
		cfg:         cfg,
		AlgoliaHost: host,
	}
}

var apiKeyRe = lazyre.New(`"algolia"\s*:\s*\{[^}]*"apiKey"\s*:\s*"([^"]+)"`)
var actorURLRe = lazyre.New(`/(?:pornstar|model)/view/[^/]+/(\d+)`)
var serieURLRe = lazyre.New(`/en/serie/(\d+)/`)

// A brand is addressed two ways. `/en/channel/{slug}` and `/en/studio/{slug}`
// are aliases for the same marketing page (byte-identical responses), and
// `/en/videos/sites/{slug}` is the sub-site listing the network hubs link to.
var (
	channelURLRe = lazyre.New(`/(?:[a-z]{2}/)?(?:channel|studio)/([A-Za-z0-9._-]+)`)
	siteURLRe    = lazyre.New(`/(?:[a-z]{2}/)?videos/sites/([A-Za-z0-9._-]+)`)
)

func (s *Scraper) refererBase() string {
	if s.cfg.RefererBase != "" {
		return s.cfg.RefererBase
	}
	return s.cfg.SiteBase
}

func (s *Scraper) bootstrapPage() string {
	if s.cfg.BootstrapPage != "" {
		return s.cfg.BootstrapPage
	}
	return "/en/videos"
}

func (s *Scraper) FetchAPIKey(ctx context.Context) (string, error) {
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{
		URL:     s.refererBase() + s.bootstrapPage(),
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return "", fmt.Errorf("fetching API key: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := httpx.ReadBody(resp.Body)
	if err != nil {
		return "", fmt.Errorf("reading page for API key: %w", err)
	}

	m := apiKeyRe.FindSubmatch(body)
	if m == nil {
		return "", fmt.Errorf("algolia API key not found in page source")
	}
	return string(m[1]), nil
}

func (s *Scraper) Run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	apiKey, err := s.FetchAPIKey(ctx)
	if err != nil {
		select {
		case out <- scraper.Error(err):
		case <-ctx.Done():
		}
		return
	}

	extraFilter, err := s.FilterForURL(ctx, apiKey, studioURL)
	if err != nil {
		select {
		case out <- scraper.Error(err):
		case <-ctx.Done():
		}
		return
	}

	for page := 0; ; page++ {
		if ctx.Err() != nil {
			return
		}

		if page > 0 && !scraper.Pace(ctx, opts.Delay) {
			return
		}
		scraper.Debugf(1, "%s: fetching page %d", s.cfg.SiteID, page)

		hits, total, err := s.FetchPage(ctx, apiKey, page, extraFilter)
		if err != nil {
			select {
			case out <- scraper.Error(fmt.Errorf("page %d: %w", page, err)):
			case <-ctx.Done():
			}
			return
		}

		if len(hits) == 0 {
			return
		}

		if page == 0 && total > 0 {
			scraper.Debugf(1, "%s: %d total scenes", s.cfg.SiteID, total)
			select {
			case out <- scraper.Progress(total):
			case <-ctx.Done():
				return
			}
		}

		now := time.Now().UTC()
		hitKnown := false
		for _, hit := range hits {
			id := strconv.Itoa(hit.ClipID)
			if opts.Known(s.cfg.SiteID, id) {
				hitKnown = true
				continue
			}

			scene := ToScene(s.cfg, studioURL, hit, now)
			select {
			case out <- scraper.Scene(scene):
			case <-ctx.Done():
				return
			}
		}
		// A known scene ends the walk at the end of the page, never mid-page.
		if hitKnown {
			scraper.Debugf(1, "%s: page %d reached stored scenes, stopping", s.cfg.SiteID, page)
			select {
			case out <- scraper.StoppedEarly():
			case <-ctx.Done():
			}
			return
		}

		if (page+1)*HitsPerPage >= total {
			return
		}
	}
}

// FilterForURL turns a filtered studio URL into the Algolia filter that scopes
// the index to it, or "" for the site's whole catalogue.
//
// A URL naming a channel, studio or sub-site used to produce no filter at all,
// so the scrape returned the segment's entire catalogue — up to 70,051 scenes
// on Adult Time — and stored it under that URL's key. The two ways a Gamma
// index names a brand were checked live across four segments: `channels.id` is
// the channel grouping (`/en/channel/girlsway` → 2,502) and `availableOnSite`
// is what the brand's own tour serves (`/en/videos/sites/strokethatdick` → 78,
// and identical to the `sitename` facet everywhere it was compared). Neither is
// universal — ASGMAX indexes no `channels.id` at all, Adult Time indexes both —
// so the form the URL used decides which to try first and the other is the
// fallback.
//
// **A slug that matches neither is an error, never an unfiltered walk.** That is
// the whole point: silently widening a filtered URL to its segment is what made
// this worth fixing, and a 0-hit facet is indistinguishable from a typo.
func (s *Scraper) FilterForURL(ctx context.Context, apiKey, studioURL string) (string, error) {
	if m := actorURLRe.FindStringSubmatch(studioURL); m != nil {
		return "actors.actor_id:" + m[1], nil
	}
	if m := serieURLRe.FindStringSubmatch(studioURL); m != nil {
		return "serie_id:" + m[1], nil
	}

	var slug string
	var order [2]string
	switch {
	case siteURLRe.MatchString(studioURL):
		slug = siteURLRe.FindStringSubmatch(studioURL)[1]
		order = [2]string{"availableOnSite", "channels.id"}
	case channelURLRe.MatchString(studioURL):
		slug = channelURLRe.FindStringSubmatch(studioURL)[1]
		order = [2]string{"channels.id", "availableOnSite"}
	default:
		return "", nil
	}

	for _, facet := range order {
		filter := facet + ":" + slug
		n, err := s.CountHits(ctx, apiKey, filter)
		if err != nil {
			return "", fmt.Errorf("resolving %q: %w", slug, err)
		}
		if n > 0 {
			scraper.Debugf(1, "%s: %s matches %d scenes", s.cfg.SiteID, filter, n)
			return filter, nil
		}
	}
	return "", scraper.ParseError(studioURL, fmt.Errorf(
		"no scenes are indexed under %q as either %s or %s; refusing to fall back to the "+
			"whole catalogue, which is not what this URL names", slug, order[0], order[1]))
}

// CountHits reports how many scenes a filter matches, without fetching any. An
// empty filter counts the site's whole catalogue — joining it in would produce a
// trailing "AND" that Algolia rejects.
func (s *Scraper) CountHits(ctx context.Context, apiKey, filter string) (int, error) {
	parts := s.baseFilters()
	if filter != "" {
		parts = append(parts, filter)
	}
	_, total, err := s.fetchQuery(ctx, apiKey, AlgoliaQuery{
		Query: "", HitsPerPage: 0, Page: 0,
		Filters: strings.Join(parts, " AND "),
	})
	return total, err
}

func (s *Scraper) baseFilters() []string {
	if s.cfg.SiteName != "" {
		return []string{fmt.Sprintf("availableOnSite:%s AND upcoming:0", s.cfg.SiteName)}
	}
	return []string{"upcoming:0"}
}

func (s *Scraper) FetchPage(ctx context.Context, apiKey string, page int, extraFilters ...string) ([]AlgoliaHit, int, error) {
	var parts []string
	parts = append(parts, s.baseFilters()...)
	for _, f := range extraFilters {
		if f != "" {
			parts = append(parts, f)
		}
	}
	return s.fetchQuery(ctx, apiKey, AlgoliaQuery{
		Query:       "",
		HitsPerPage: HitsPerPage,
		Page:        page,
		Filters:     strings.Join(parts, " AND "),
	})
}

func (s *Scraper) fetchQuery(ctx context.Context, apiKey string, query AlgoliaQuery) ([]AlgoliaHit, int, error) {
	body, err := json.Marshal(query)
	if err != nil {
		return nil, 0, err
	}

	resp, err := httpx.Do(ctx, s.Client, httpx.Request{
		URL:        fmt.Sprintf("%s/1/indexes/%s/query", s.AlgoliaHost, IndexName),
		Body:       body,
		Idempotent: true,
		Headers: map[string]string{
			"x-algolia-application-id": AlgoliaAppID,
			"x-algolia-api-key":        apiKey,
			"Referer":                  s.refererBase() + "/",
			"Content-Type":             "application/json",
		},
	})
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	var result AlgoliaResponse
	if err := httpx.DecodeJSON(resp.Body, &result); err != nil {
		return nil, 0, fmt.Errorf("decoding algolia response: %w", err)
	}
	return result.Hits, result.NbHits, nil
}

func ToScene(cfg SiteConfig, studioURL string, hit AlgoliaHit, now time.Time) models.Scene {
	performers := make([]string, len(hit.Actors))
	for i, a := range hit.Actors {
		performers[i] = a.Name
	}

	tags := make([]string, 0, len(hit.Categories))
	for _, c := range hit.Categories {
		tags = append(tags, c.Name)
	}

	var directors []string
	for _, d := range hit.Directors {
		directors = append(directors, d.Name)
	}
	director := strings.Join(directors, ", ")

	width, height, resolution := BestResolution(hit.VideoFormats, hit.MasterCategories)
	thumbnail := ThumbnailURL(hit.Pictures)
	preview := BestTrailer(hit.VideoFormats)

	desc := hit.Description
	desc = strings.ReplaceAll(desc, "</br>", "\n")
	desc = strings.ReplaceAll(desc, "<br>", "\n")
	desc = strings.ReplaceAll(desc, "<br/>", "\n")
	desc = strings.ReplaceAll(desc, "<br />", "\n")
	desc = html.UnescapeString(desc)

	siteName := cfg.SiteName
	if siteName == "" {
		siteName = hit.SiteName
	}
	pathPrefix := cfg.ScenePathPrefix
	if pathPrefix == "" {
		pathPrefix = "video"
	}
	sceneURL := fmt.Sprintf("%s/en/%s/%s/%s/%d", cfg.SiteBase, pathPrefix, siteName, hit.URLTitle, hit.ClipID)

	studio := cfg.StudioName
	if studio == "" {
		studio = hit.SiteNamePretty
	}

	return models.Scene{
		ID:          strconv.Itoa(hit.ClipID),
		SiteID:      cfg.SiteID,
		StudioURL:   studioURL,
		Title:       hit.Title,
		URL:         sceneURL,
		Date:        ParseDate(hit.ReleaseDate),
		Description: desc,
		Thumbnail:   thumbnail,
		Preview:     preview,
		Performers:  performers,
		Director:    director,
		Studio:      studio,
		Tags:        tags,
		Series:      hit.SerieName,
		Duration:    hit.Length,
		Resolution:  resolution,
		Width:       width,
		Height:      height,
		Likes:       hit.RatingsUp,
		ScrapedAt:   now,
	}
}

func ParseDate(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func BestResolution(formats []VideoFormat, masterCats []string) (width, height int, resolution string) {
	for _, mc := range masterCats {
		if mc == "4k" {
			return 3840, 2160, "2160p"
		}
	}
	best := 0
	for _, f := range formats {
		h := parseFormatHeight(f.Format)
		if h > best {
			best = h
		}
	}
	if best == 0 {
		return 0, 0, ""
	}
	height = best
	resolution = fmt.Sprintf("%dp", best)
	switch best {
	case 2160:
		width = 3840
	case 1080:
		width = 1920
	case 720:
		width = 1280
	case 576:
		width = 1024
	case 432:
		width = 768
	case 288:
		width = 512
	}
	return width, height, resolution
}

func parseFormatHeight(s string) int {
	s = strings.TrimSuffix(s, "p")
	n, _ := strconv.Atoi(s)
	return n
}

func ThumbnailURL(pics Pictures) string {
	if pics.Full1920 != "" {
		return ImageCDN + pics.Full1920
	}
	if pics.NSFW.Top.Full1920 != "" {
		return ImageCDN + pics.NSFW.Top.Full1920
	}
	if pics.Res638 != "" {
		return ImageCDN + pics.Res638
	}
	return ""
}

func BestTrailer(formats []VideoFormat) string {
	best := 0
	var url string
	for _, f := range formats {
		h := parseFormatHeight(f.Format)
		if h > best && f.TrailerURL != "" {
			best = h
			url = f.TrailerURL
		}
	}
	return url
}

// ---- Algolia API types ----

type AlgoliaQuery struct {
	Query       string `json:"query"`
	HitsPerPage int    `json:"hitsPerPage"`
	Page        int    `json:"page"`
	Filters     string `json:"filters"`
}

type AlgoliaResponse struct {
	Hits    []AlgoliaHit `json:"hits"`
	NbHits  int          `json:"nbHits"`
	NbPages int          `json:"nbPages"`
}

type AlgoliaHit struct {
	ClipID           int           `json:"clip_id"`
	Title            string        `json:"title"`
	Description      string        `json:"description"`
	ClipLength       string        `json:"clip_length"`
	Length           int           `json:"length"`
	ReleaseDate      string        `json:"release_date"`
	SiteName         string        `json:"sitename"`
	SiteNamePretty   string        `json:"sitename_pretty"`
	StudioName       string        `json:"studio_name"`
	SerieName        string        `json:"serie_name"`
	URLTitle         string        `json:"url_title"`
	Actors           []Actor       `json:"actors"`
	Directors        []Director    `json:"directors"`
	Categories       []Category    `json:"categories"`
	VideoFormats     []VideoFormat `json:"video_formats"`
	Pictures         Pictures      `json:"pictures"`
	MasterCategories []string      `json:"master_categories"`
	RatingsUp        int           `json:"ratings_up"`
	RatingsDown      int           `json:"ratings_down"`
	ObjectID         string        `json:"objectID"`
}

type Actor struct {
	ActorID string `json:"actor_id"`
	Name    string `json:"name"`
	Gender  string `json:"gender"`
	URLName string `json:"url_name"`
}

type Director struct {
	Name    string `json:"name"`
	URLName string `json:"url_name"`
}

type Category struct {
	CategoryID string `json:"category_id"`
	Name       string `json:"name"`
	URLName    string `json:"url_name"`
}

type VideoFormat struct {
	Codec      string `json:"codec"`
	Format     string `json:"format"`
	Size       string `json:"size"`
	Slug       string `json:"slug"`
	TrailerURL string `json:"trailer_url"`
}

type Pictures struct {
	Full1920 string `json:"1920x1080"`
	Res638   string `json:"638x360"`
	NSFW     struct {
		Top struct {
			Full1920 string `json:"1920x1080"`
		} `json:"top"`
	} `json:"nsfw"`
	SFW struct {
		Top struct {
			Full1920 string `json:"1920x1080"`
		} `json:"top"`
	} `json:"sfw"`
}
