package naughtyamerica

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const apiBase = "https://api.naughtyapi.com/tools/scenes/scenes"

type Scraper struct {
	client *http.Client
	apiURL string
}

func New() *Scraper {
	return &Scraper{
		// Browser fingerprint, not Go's: the site's AWS load balancer
		// classifies on the TLS ClientHello and returns a bare 403 to every
		// Go request, including the homepage, whatever headers it carries.
		// See httpx.NewBrowserTLSClient.
		client: httpx.NewBrowserTLSClient(30 * time.Second),
		apiURL: apiBase,
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() {
	scraper.Register(New())
}

func (s *Scraper) ID() string { return "naughtyamerica" }

func (s *Scraper) Patterns() []string {
	return []string{
		"naughtyamerica.com",
		"naughtyamerica.com/pornstar/{slug}",
		"naughtyamericavr.com",
		"myfriendshotmom.com",
		"mysistershotfriend.com",
		"tonightsgirlfriend.com",
		"thundercock.com",
	}
}

var (
	matchRe    = lazyre.New(`^https?://(?:www\.)?(?:naughtyamerica(?:vr)?|myfriendshotmom|mysistershotfriend|tonightsgirlfriend|thundercock)\.com(?:/|$)`)
	pornstarRe = lazyre.New(`/pornstar/([a-z0-9-]+)`)
)

func performerFromSlug(slug string) string {
	return strings.ReplaceAll(slug, "-", " ")
}

func (s *Scraper) MatchesURL(u string) bool {
	return matchRe.MatchString(u)
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

type apiResponse struct {
	CurrentPage int     `json:"current_page"`
	LastPage    int     `json:"last_page"`
	Total       int     `json:"total"`
	PerPage     int     `json:"per_page"`
	Data        []scene `json:"data"`
}

type scene struct {
	ID            int                 `json:"id"`
	Title         string              `json:"title"`
	Length        int                 `json:"length"`
	PublishedDate string              `json:"published_date"`
	SceneURL      string              `json:"scene_url"`
	POV           string              `json:"pov"`
	Degrees       int                 `json:"degrees"`
	Synopsis      string              `json:"synopsis"`
	Tags          []string            `json:"tags"`
	Performers    map[string][]string `json:"performers"`
	Trailers      map[string]string   `json:"trailers"`
	SiteName      string              `json:"site_name"`
	RawPromoVideo json.RawMessage     `json:"promo_video_data"`
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	var filter string
	if m := pornstarRe.FindStringSubmatch(studioURL); m != nil {
		filter = "&performer=" + strings.ReplaceAll(performerFromSlug(m[1]), " ", "+")
	}

	now := time.Now().UTC()
	scraper.Paginate(ctx, opts, "naughtyamerica", out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		resp, err := s.fetchPage(ctx, page, filter)
		if err != nil {
			return scraper.PageResult{}, err
		}
		scenes := make([]models.Scene, len(resp.Data))
		for i, item := range resp.Data {
			scenes[i] = toScene(studioURL, item, now)
		}
		return scraper.PageResult{
			Scenes: scenes,
			Total:  resp.Total,
			Done:   page >= resp.LastPage,
		}, nil
	})
}

func (s *Scraper) fetchPage(ctx context.Context, page int, filter string) (*apiResponse, error) {
	u := fmt.Sprintf("%s?page=%d%s", s.apiURL, page, filter)
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL: u,
		Headers: func() map[string]string {
			h := httpx.BrowserHeaders(httpx.UserAgentFirefox)
			h["Accept"] = "application/json"
			return h
		}(),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	var result apiResponse
	if err := httpx.DecodeJSON(resp.Body, &result); err != nil {
		return nil, fmt.Errorf("decoding response: %w", err)
	}
	return &result, nil
}

func parsePromoVideo(raw json.RawMessage) map[string]string {
	if len(raw) == 0 || raw[0] == '[' {
		return nil
	}
	var m map[string]string
	_ = json.Unmarshal(raw, &m)
	return m
}

func toScene(studioURL string, s scene, now time.Time) models.Scene {
	performers := allPerformers(s.Performers)
	promos := parsePromoVideo(s.RawPromoVideo)
	sc := models.Scene{
		ID:          strconv.Itoa(s.ID),
		SiteID:      "naughtyamerica",
		StudioURL:   studioURL,
		Title:       s.Title,
		URL:         s.SceneURL,
		Description: s.Synopsis,
		Thumbnail:   thumbnailURL(s.Trailers, promos),
		Preview:     previewURL(s.Trailers),
		Duration:    s.Length,
		Performers:  performers,
		Tags:        trimNames(s.Tags),
		Studio:      s.SiteName,
		ScrapedAt:   now,
	}
	if t, err := time.Parse("2006-01-02 15:04:05", s.PublishedDate); err == nil {
		sc.Date = t.UTC()
	}
	if s.Degrees >= 180 {
		sc.Tags = appendIfMissing(sc.Tags, "VR")
	}
	return sc
}

func allPerformers(m map[string][]string) []string {
	var out []string
	for _, names := range m {
		out = append(out, names...)
	}
	return trimNames(out)
}

// trimNames strips surrounding whitespace and drops entries that trim to
// nothing. The API really does serve padded values — a full smoke run over the
// registry found `"Cheating "` among this site's tags — and `fss stash import`
// looks tags and performers up in Stash by exact name, so an untrimmed one
// creates a duplicate rather than matching the existing entity.
//
// match.MergeScenes trims as well, which covers catalogues already on disk; this
// keeps newly written JSON clean at the source.
func trimNames(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, v := range in {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// thumbnailURL constructs image URL from trailer/promo video paths.
// Promo pattern: ".../promo/{prefix}/{slug}/{prefix}{slug}_..." → "{prefix}/{slug}"
// Trailer pattern: ".../naughtycdn.com/{prefix}/trailers/.../{prefix}{slug}trailer_..." → "{prefix}/{slug}"
//
//	or VR variant: ".../trailers/vr/{prefix}{slug}/..." → "{prefix}/{slug}"
var promoPathRe = lazyre.New(`/promo/([^/]+)/([^/]+)/`)
var trailerPrefixRe = lazyre.New(`naughtycdn\.com/(?:nonsecure/)?([^/]+)/trailers/`)
var trailerVRSlugRe = lazyre.New(`/trailers/vr/([^/]+)/`)
var trailerFileRe = lazyre.New(`/([^/]+?)(?:teaser|trailer)[^/]*$`)

func thumbnailURL(trailers, promos map[string]string) string {
	for _, u := range promos {
		if m := promoPathRe.FindStringSubmatch(u); m != nil {
			return fmt.Sprintf("https://images4.naughtycdn.com/cms/nacmscontent/v1/scenes/%s/%s/scene/horizontal/1279x852c.jpg", m[1], m[2])
		}
	}
	for _, u := range trailers {
		var prefix, slug string
		if m := trailerPrefixRe.FindStringSubmatch(u); m != nil {
			prefix = m[1]
		}
		if prefix == "" {
			continue
		}
		if m := trailerVRSlugRe.FindStringSubmatch(u); m != nil {
			slug = strings.TrimPrefix(m[1], prefix)
		} else if m := trailerFileRe.FindStringSubmatch(u); m != nil {
			slug = strings.TrimPrefix(m[1], prefix)
		}
		if slug != "" {
			return fmt.Sprintf("https://images4.naughtycdn.com/cms/nacmscontent/v1/scenes/%s/%s/scene/horizontal/1279x852c.jpg", prefix, slug)
		}
	}
	return ""
}

func previewURL(trailers map[string]string) string {
	for _, key := range []string{"trailer_720", "vrdesktophd", "vrdesktopsd", "180_sbs", "smartphonevr60", "smartphonevr30"} {
		if u, ok := trailers[key]; ok {
			return u
		}
	}
	for _, u := range trailers {
		return u
	}
	return ""
}

func appendIfMissing(slice []string, val string) []string {
	for _, s := range slice {
		if s == val {
			return slice
		}
	}
	return append(slice, val)
}
