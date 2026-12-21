// Package nakedsword scrapes nakedsword.com.
//
// NakedSword is part of the Falcon | NakedSword group, but unlike its sibling
// sites (falconstudios.com, hothouse.com, ragingstallion.com, …, all handled by
// the gamma scraper on the shared segment:falconstudios Algolia key) it runs its
// own React SPA backed by a REST API at ns-api.nakedsword.com. There is no
// server-rendered markup to parse — the page is an empty <div id="root"> — so
// this scraper talks to that API directly.
//
// The API requires an "x-ident" whitelabel header. The site mints it itself:
// the SPA fetches https://www.nakedsword.com/api/xident and sends the body
// verbatim, caching it for 162s; see ident below.
package nakedsword

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	siteID     = "nakedsword"
	studioName = "NakedSword"
	siteBase   = "https://www.nakedsword.com"

	// perPage is the largest page size the feed honours; the default is 12,
	// which would turn a full catalogue walk into ~3900 requests instead of
	// ~470.
	perPage = 100
)

// identMaxAge stays under the 162s the SPA caches a token for; a variable so
// tests can shorten it.
var identMaxAge = 150 * time.Second

var apiBase = "https://ns-api.nakedsword.com"

var (
	matchRe = lazyre.New(`^https?://(?:www\.)?nakedsword\.com(?:/|$)`)
	// /studios/{id}/{slug} — a sub-studio such as "NakedSword x Rhyheim".
	studioURLRe = lazyre.New(`/studios/(\d+)(?:/|$)`)
	// Each non-alphanumeric character maps to its own dash — runs are NOT
	// collapsed. This mirrors the site's own slugifier
	// (`replace(/[^A-Za-z0-9]/g, "-")`), so "Rio: Beau's" becomes
	// "rio--beau-s" and the generated URL is already canonical rather than
	// bouncing through a redirect.
	nonAlnumRe = lazyre.New(`[^A-Za-z0-9]`)
)

type Scraper struct {
	// base is the site root used for request headers and fetches, a field so
	// offline tests can redirect them. The scene-URL builder keeps the siteBase
	// const — that is a public address, not something a test should rewrite.
	base   string
	Client *http.Client

	identMu   sync.Mutex
	identVal  string
	identTime time.Time
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func New() *Scraper {
	return &Scraper{Client: httpx.NewClient(30 * time.Second), base: siteBase}
}

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"nakedsword.com",
		"nakedsword.com/studios/{id}/{slug}",
	}
}

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

// ident returns the x-ident header value, fetching a new one when none is
// cached, force is set or the cached one is older than identMaxAge. fetched
// reports whether a request was made. The fetch takes one pacer slot.
func (s *Scraper) ident(ctx context.Context, force bool) (val string, fetched bool, err error) {
	s.identMu.Lock()
	defer s.identMu.Unlock()
	if !force && s.identVal != "" && time.Since(s.identTime) < identMaxAge {
		return s.identVal, false, nil
	}
	if p := scraper.PacerFrom(ctx); p != nil && !p.Wait(ctx) {
		return "", false, ctx.Err()
	}
	endpoint := s.base + "/api/xident"
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{
		URL: endpoint,
		Headers: map[string]string{
			"User-Agent": httpx.UserAgentFirefox,
			"Referer":    s.base + "/",
		},
	})
	if err != nil {
		return "", true, fmt.Errorf("fetching x-ident from %s: %w", endpoint, err)
	}
	body, err := httpx.ReadBody(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return "", true, fmt.Errorf("reading x-ident from %s: %w", endpoint, err)
	}
	val = strings.TrimSpace(string(body))
	if val == "" {
		return "", true, fmt.Errorf("%s returned an empty x-ident", endpoint)
	}
	s.identVal, s.identTime = val, time.Now()
	return val, true, nil
}

// dropIdent forgets val unless another caller already replaced it.
func (s *Scraper) dropIdent(val string) {
	s.identMu.Lock()
	defer s.identMu.Unlock()
	if s.identVal == val {
		s.identVal = ""
	}
}

// ---- API types ----

type apiStar struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type apiImage struct {
	URL string `json:"url"`
}

type apiMovie struct {
	MovieID     int    `json:"movieId"`
	Title       string `json:"title"`
	TitleNs     string `json:"titleNs"`
	Description string `json:"description"`
	// DescriptionNs is the NakedSword-specific copy, preferred when present.
	DescriptionNs string `json:"descriptionNs"`
}

type apiScene struct {
	ID               int        `json:"id"`
	Index            int        `json:"index"`
	StartTimeSeconds int        `json:"startTimeSeconds"`
	EndTimeSeconds   int        `json:"endTimeSeconds"`
	SampleVideo      string     `json:"sample_video"`
	PublishStart     string     `json:"publish_start"`
	CoverImages      []apiImage `json:"cover_images"`
	Stars            []apiStar  `json:"stars"`
	Movie            *apiMovie  `json:"movie"`
}

type apiPagination struct {
	CurrentPage int `json:"current_page"`
	LastPage    int `json:"last_page"`
	Total       int `json:"total"`
}

type feedResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    struct {
		Scenes     []apiScene    `json:"scenes"`
		Pagination apiPagination `json:"pagination"`
	} `json:"data"`
}

type studioDetailsResponse struct {
	Success bool `json:"success"`
	Data    struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	} `json:"data"`
}

// ---- scraping ----

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	studioID := parseStudioID(studioURL)
	name := studioName

	// Fetched here, not lazily in page 1, so the token request has its own slot.
	if _, fetched, err := s.ident(ctx, false); err != nil {
		select {
		case out <- scraper.Error(err):
		case <-ctx.Done():
		}
		return
	} else if fetched && scraper.PacerFrom(ctx) == nil && !scraper.Pace(ctx, opts.Delay) {
		return
	}
	if studioID != "" {
		scraper.Debugf(1, "%s: scraping studio %s", siteID, studioID)
		if p := scraper.PacerFrom(ctx); p != nil && !p.Wait(ctx) {
			return
		}
		if n, err := s.fetchStudioName(ctx, studioID); err != nil {
			// Not fatal: the scenes are still scrapeable, they just carry the
			// parent studio name.
			scraper.Debugf(1, "%s: studio %s details failed: %v", siteID, studioID, err)
		} else if n != "" {
			name = n
		}
	}

	// Paginate spaces page 1 itself only when a pacer is on the context.
	if studioID != "" && scraper.PacerFrom(ctx) == nil && !scraper.Pace(ctx, opts.Delay) {
		return
	}
	now := time.Now().UTC()
	scraper.Paginate(ctx, opts, siteID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		resp, err := s.fetchFeed(ctx, studioID, page)
		if err != nil {
			return scraper.PageResult{}, err
		}

		scenes := make([]models.Scene, 0, len(resp.Data.Scenes))
		for _, sc := range resp.Data.Scenes {
			scenes = append(scenes, toScene(sc, studioURL, name, now))
		}

		res := scraper.PageResult{Scenes: scenes}
		if page == 1 {
			res.Total = resp.Data.Pagination.Total
		}
		if last := resp.Data.Pagination.LastPage; last > 0 && page >= last {
			res.Done = true
		}
		return res, nil
	})
}

// parseStudioID returns the numeric studio id from a /studios/{id}/{slug} URL,
// or "" for the main catalogue.
func parseStudioID(studioURL string) string {
	if m := studioURLRe.FindStringSubmatch(studioURL); m != nil {
		return m[1]
	}
	return ""
}

func (s *Scraper) fetchStudioName(ctx context.Context, studioID string) (string, error) {
	var out studioDetailsResponse
	if err := s.getJSON(ctx, apiBase+"/frontend/studios/"+studioID+"/details", &out); err != nil {
		return "", err
	}
	return out.Data.Name, nil
}

func (s *Scraper) fetchFeed(ctx context.Context, studioID string, page int) (*feedResponse, error) {
	q := url.Values{
		// Newest-first is what makes the KnownIDs early-stop in Paginate valid.
		"sort":     {"newest"},
		"per_page": {strconv.Itoa(perPage)},
		"page":     {strconv.Itoa(page)},
	}
	if studioID != "" {
		q.Set("studios_id", studioID)
	}

	var out feedResponse
	if err := s.getJSON(ctx, apiBase+"/frontend/scenes/feed?"+q.Encode(), &out); err != nil {
		return nil, err
	}
	if !out.Success {
		return nil, fmt.Errorf("api reported failure: %s", out.Message)
	}
	return &out, nil
}

func (s *Scraper) getJSON(ctx context.Context, rawURL string, v any) error {
	ident, _, err := s.ident(ctx, false)
	if err != nil {
		return err
	}
	err = s.getJSONWith(ctx, rawURL, ident, v)
	var se *httpx.StatusError
	if !errors.As(err, &se) || se.StatusCode != http.StatusForbidden {
		return err
	}
	// The token may have been revoked early: retry once with a fresh one.
	s.dropIdent(ident)
	if ident, _, err = s.ident(ctx, false); err != nil {
		return err
	}
	if p := scraper.PacerFrom(ctx); p != nil && !p.Wait(ctx) {
		return ctx.Err()
	}
	return s.getJSONWith(ctx, rawURL, ident, v)
}

func (s *Scraper) getJSONWith(ctx context.Context, rawURL, ident string, v any) error {
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{
		URL: rawURL,
		Headers: map[string]string{
			"User-Agent": httpx.UserAgentFirefox,
			"Accept":     "application/json",
			"x-ident":    ident,
			"Origin":     s.base,
			"Referer":    s.base + "/",
		},
	})
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.DecodeJSON(resp.Body, v)
}

func toScene(sc apiScene, studioURL, studio string, now time.Time) models.Scene {
	scene := models.Scene{
		ID:        strconv.Itoa(sc.ID),
		SiteID:    siteID,
		StudioURL: studioURL,
		Studio:    studio,
		Preview:   sc.SampleVideo,
		ScrapedAt: now,
	}

	// A "scene" here is a segment of a movie, so its title, description and
	// canonical URL all derive from the parent movie. The *Ns fields are the
	// NakedSword-specific copy and win when present.
	if m := sc.Movie; m != nil {
		scene.Title = firstNonEmpty(m.TitleNs, m.Title)
		scene.Description = firstNonEmpty(m.DescriptionNs, m.Description)
		scene.URL = sceneURL(m.MovieID, scene.Title, sc.Index)
	}

	if d := sc.EndTimeSeconds - sc.StartTimeSeconds; d > 0 {
		scene.Duration = d
	}
	if t, err := time.Parse(time.RFC3339, sc.PublishStart); err == nil {
		scene.Date = t.UTC()
	}
	if len(sc.CoverImages) > 0 {
		scene.Thumbnail = sc.CoverImages[0].URL
	}
	for _, st := range sc.Stars {
		if n := strings.TrimSpace(st.Name); n != "" {
			scene.Performers = append(scene.Performers, n)
		}
	}
	return scene
}

// sceneURL builds the canonical scene page URL:
// /movies/{movieId}/{slug}/scene/{index}. The server redirects any slug to the
// canonical lowercase one, so the slug is cosmetic.
func sceneURL(movieID int, title string, index int) string {
	if movieID == 0 {
		return ""
	}
	slug := nonAlnumRe.ReplaceAllString(strings.ToLower(title), "-")
	if slug == "" {
		slug = "movie"
	}
	return fmt.Sprintf("%s/movies/%d/%s/scene/%d", siteBase, movieID, slug, index)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
