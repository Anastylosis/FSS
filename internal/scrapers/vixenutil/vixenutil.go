package vixenutil

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/parseutil"
	"github.com/Anastylosis/FSS/scraper"
)

type SiteConfig struct {
	SiteID     string
	Domain     string
	StudioName string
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
		s.cfg.Domain + "/videos",
		s.cfg.Domain + "/videos/{slug}",
		s.cfg.Domain + "/performers/{slug}",
	}
}

func (s *Scraper) MatchesURL(u string) bool {
	return s.matchRe.MatchString(u)
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

const perPage = 12

var (
	nextDataRe    = lazyre.New(`<script id="__NEXT_DATA__"[^>]*>(.*?)</script>`)
	performerSlug = lazyre.New(`/performers/([^/?]+)`)
)

type nextData struct {
	Props struct {
		PageProps pageProps `json:"pageProps"`
	} `json:"props"`
}

type pageProps struct {
	Edges      []edge `json:"edges"`
	Videos     []node `json:"videos"`
	TotalCount int    `json:"totalCount"`
	PageNum    int    `json:"pageNum"`
	Video      *video `json:"video"`
}

type edge struct {
	Node node `json:"node"`
}

type node struct {
	VideoID       string     `json:"videoId"`
	Title         string     `json:"title"`
	Slug          string     `json:"slug"`
	Site          string     `json:"site"`
	ReleaseDate   string     `json:"releaseDate"`
	IsUpcoming    bool       `json:"isUpcoming"`
	ModelsSlugged []modelRef `json:"modelsSlugged"`
	Images        nodeImages `json:"images"`
}

type modelRef struct {
	Name string `json:"name"`
}

type nodeImages struct {
	Listing []image `json:"listing"`
}

type image struct {
	Src    string `json:"src"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type video struct {
	VideoID            string     `json:"videoId"`
	Title              string     `json:"title"`
	Slug               string     `json:"slug"`
	Site               string     `json:"site"`
	ReleaseDate        string     `json:"releaseDate"`
	Description        string     `json:"description"`
	RunLength          string     `json:"runLength"`
	RunLengthFormatted string     `json:"runLengthFormatted"`
	ModelsSlugged      []modelRef `json:"modelsSlugged"`
	Directors          []director `json:"directors"`
	Images             nodeImages `json:"images"`
}

type director struct {
	Name string `json:"name"`
}

func extractNextData(body []byte) (*nextData, error) {
	m := nextDataRe.FindSubmatch(body)
	if m == nil {
		return nil, fmt.Errorf("__NEXT_DATA__ not found")
	}
	var nd nextData
	if err := json.Unmarshal(m[1], &nd); err != nil {
		return nil, fmt.Errorf("parse __NEXT_DATA__: %w", err)
	}
	return &nd, nil
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	if m := performerSlug.FindStringSubmatch(studioURL); m != nil {
		scraper.Debugf(1, "%s: detected performer page", s.cfg.SiteID)
		s.scrapePerformerPage(ctx, studioURL, opts, out)
		return
	}

	if slug, ok := videoPageSlug(studioURL); ok {
		scraper.Debugf(1, "%s: detected scene page", s.cfg.SiteID)
		s.scrapeVideoPage(ctx, slug, studioURL, opts, out)
		return
	}

	s.scrapeListingPages(ctx, studioURL, opts, out)
}

var videoPageRe = lazyre.New(`^/videos/([^/]+)/?$`)

// videoPageSlug returns the slug of a single scene page URL; /videos alone is the listing.
func videoPageSlug(rawURL string) (string, bool) {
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

// scrapeVideoPage emits the one scene a /videos/{slug} page describes; the
// page's own video object carries every field the listing node does.
func (s *Scraper) scrapeVideoPage(ctx context.Context, slug, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	pageURL := fmt.Sprintf("%s/videos/%s", s.base, slug)
	fail := func(err error) {
		select {
		case out <- scraper.Error(err):
		case <-ctx.Done():
		}
	}
	body, err := s.fetchPage(ctx, pageURL)
	if err != nil {
		fail(err)
		return
	}
	nd, err := extractNextData(body)
	if err != nil {
		fail(scraper.ParseError(pageURL, err))
		return
	}
	v := nd.Props.PageProps.Video
	if v == nil || v.VideoID == "" {
		fail(scraper.ParseError(pageURL, fmt.Errorf("no video in __NEXT_DATA__")))
		return
	}
	if opts.Known(s.cfg.SiteID, v.VideoID) {
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
		}
		return
	}
	scene := s.nodeToScene(node{
		VideoID: v.VideoID, Title: v.Title, Slug: v.Slug, Site: v.Site, ReleaseDate: v.ReleaseDate,
		ModelsSlugged: v.ModelsSlugged, Images: v.Images,
	}, studioURL, time.Now().UTC())
	scene.Description = v.Description
	scene.Duration = parseutil.ParseDurationColon(v.RunLength)
	if len(v.Directors) > 0 {
		scene.Director = v.Directors[0].Name
	}
	select {
	case out <- scraper.Scene(scene):
	case <-ctx.Done():
	}
}

func (s *Scraper) scrapePerformerPage(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	now := time.Now().UTC()

	body, err := s.fetchPage(ctx, studioURL)
	if err != nil {
		select {
		case out <- scraper.Error(err):
		case <-ctx.Done():
		}
		return
	}

	nd, err := extractNextData(body)
	if err != nil {
		select {
		case out <- scraper.Error(err):
		case <-ctx.Done():
		}
		return
	}

	videos := nd.Props.PageProps.Videos
	if len(videos) == 0 {
		return
	}
	scraper.Debugf(1, "%s: found %d scenes on performer page", s.cfg.SiteID, len(videos))

	select {
	case out <- scraper.Progress(len(videos)):
	case <-ctx.Done():
		return
	}

	skipped := 0
	for _, v := range videos {
		id := v.VideoID
		if id == "" || v.IsUpcoming {
			continue
		}
		if opts.Known(s.cfg.SiteID, id) {
			skipped++
			continue
		}
		select {
		case out <- scraper.Scene(s.nodeToScene(v, studioURL, now)):
		case <-ctx.Done():
			return
		}
	}
	if skipped > 0 {
		scraper.Debugf(1, "%s: skipped %d known scenes, stopping early", s.cfg.SiteID, skipped)
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
		}
	}
}

func (s *Scraper) scrapeListingPages(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	now := time.Now().UTC()
	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[node]{
		SiteID:  s.cfg.SiteID,
		Workers: 4,
		CardID:  func(n node) string { return n.VideoID },
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[node], error) {
			body, err := s.fetchPage(ctx, fmt.Sprintf("%s/videos?page=%d", s.base, page))
			if err != nil {
				return scraper.CrawlPage[node]{}, err
			}
			nd, err := extractNextData(body)
			if err != nil {
				return scraper.CrawlPage[node]{}, scraper.ParseError("", err)
			}
			pp := nd.Props.PageProps
			cards := make([]node, 0, len(pp.Edges))
			for _, e := range pp.Edges {
				if e.Node.VideoID == "" || e.Node.IsUpcoming {
					continue
				}
				cards = append(cards, e.Node)
			}
			return scraper.CrawlPage[node]{
				Cards: cards,
				Raw:   len(pp.Edges),
				Total: pp.TotalCount,
				Done:  len(pp.Edges) > 0 && len(pp.Edges) < perPage,
				// The walk is always the whole catalogue, which is never empty.
				ExpectScenes: true,
			}, nil
		},
		Detail: func(ctx context.Context, n node) (models.Scene, error) {
			return s.fetchAndBuildScene(ctx, n, studioURL, now)
		},
	})
}

// fetchAndBuildScene builds a scene from its GraphQL node and enriches it from
// the detail page. The node already carries everything a scene needs, so a
// detail failure costs the description, runtime and director rather than the
// scene — but it is returned and reported, so an authoritative --full Save
// cannot treat a half-read catalogue as complete.
func (s *Scraper) fetchAndBuildScene(ctx context.Context, n node, studioURL string, now time.Time) (models.Scene, error) {
	scene := s.nodeToScene(n, studioURL, now)

	detailURL := fmt.Sprintf("%s/videos/%s", s.base, n.Slug)
	body, err := s.fetchPage(ctx, detailURL)
	if err != nil {
		return scene, fmt.Errorf("detail %s: %w", detailURL, err)
	}

	nd, err := extractNextData(body)
	if err != nil {
		return scene, scraper.ParseError(detailURL, err)
	}
	if nd.Props.PageProps.Video == nil {
		return scene, scraper.ParseError(detailURL, fmt.Errorf("no video in __NEXT_DATA__"))
	}

	v := nd.Props.PageProps.Video
	if v.Description != "" {
		scene.Description = v.Description
	}
	if v.RunLength != "" {
		scene.Duration = parseutil.ParseDurationColon(v.RunLength)
	}
	if len(v.Directors) > 0 {
		scene.Director = v.Directors[0].Name
	}

	return scene, nil
}

func (s *Scraper) nodeToScene(n node, studioURL string, now time.Time) models.Scene {
	var performers []string
	for _, m := range n.ModelsSlugged {
		if m.Name != "" {
			performers = append(performers, m.Name)
		}
	}

	var thumb string
	for _, img := range n.Images.Listing {
		if img.Width > img.Height {
			thumb = img.Src
			break
		}
	}
	if thumb == "" && len(n.Images.Listing) > 0 {
		thumb = n.Images.Listing[0].Src
	}

	var date time.Time
	if n.ReleaseDate != "" {
		if t, err := time.Parse(time.RFC3339, n.ReleaseDate); err == nil {
			date = t.UTC()
		}
	}

	return models.Scene{
		ID:         n.VideoID,
		SiteID:     s.cfg.SiteID,
		StudioURL:  studioURL,
		Title:      n.Title,
		URL:        fmt.Sprintf("%s/videos/%s", s.base, n.Slug),
		Thumbnail:  thumb,
		Date:       date,
		Performers: performers,
		Studio:     s.cfg.StudioName,
		ScrapedAt:  now,
	}
}

func (s *Scraper) fetchPage(ctx context.Context, url string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     url,
		Headers: httpx.BrowserHeaders(httpx.UserAgentChrome),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}
