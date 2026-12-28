// Package fanseven scrapes creator profiles on fanseven (fanseven.com). The
// Next.js front end reads a public REST API at api.fanseven.com; its content
// listing filtered by creator handle carries everything a scene needs, so there
// is no detail request.
package fanseven

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	siteID          = "fanseven"
	defaultSiteBase = "https://fanseven.com"
	defaultAPIBase  = "https://api.fanseven.com"
	// The API serves a whole 513-video profile in one response; 500 keeps a
	// typical profile to one or two requests.
	defaultPageSize = 500
	// defaultLanguage: see docs/scrapers.md before changing it.
	defaultLanguage = "en"
)

var supportedLanguages = []string{defaultLanguage, "de"}

type Scraper struct {
	Client   *http.Client
	siteBase string
	apiBase  string
	pageSize int
}

func New() *Scraper {
	return &Scraper{
		Client:   httpx.NewClient(30 * time.Second),
		siteBase: defaultSiteBase,
		apiBase:  defaultAPIBase,
		pageSize: defaultPageSize,
	}
}

var (
	_ scraper.StudioScraper          = (*Scraper)(nil)
	_ scraper.MultiLingual           = (*Scraper)(nil)
	_ scraper.StudioURLCanonicalizer = (*Scraper)(nil)
)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"fanseven.com/creator/{handle}",
		"fanseven.com/{lang}/creator/{handle}",
	}
}

// Languages implements scraper.MultiLingual.
func (s *Scraper) Languages() []string { return supportedLanguages }

var creatorRe = lazyre.New(`^https?://(?:www\.)?fanseven\.com/(?:[a-z]{2}/)?creator/([A-Za-z0-9_.-]+)/?(?:[?#].*)?$`)

func (s *Scraper) MatchesURL(u string) bool { return creatorRe.MatchString(u) }

// PreferredStudioURL implements scraper.StudioURLCanonicalizer: the locale
// prefix and www. are spellings of one profile.
func (s *Scraper) PreferredStudioURL(studioURL string) string {
	handle, ok := creatorHandle(studioURL)
	if !ok {
		return ""
	}
	return defaultSiteBase + "/en/creator/" + handle
}

// creatorHandle lowercases because the API's creator filter is case-sensitive
// and handles are lowercase.
func creatorHandle(u string) (string, bool) {
	m := creatorRe.FindStringSubmatch(u)
	if m == nil {
		return "", false
	}
	return strings.ToLower(m[1]), true
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	handle, ok := creatorHandle(studioURL)
	if !ok {
		return nil, fmt.Errorf("%s: not a creator URL: %s", siteID, studioURL)
	}
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, handle, opts, out) })
	return out, nil
}

func (s *Scraper) run(ctx context.Context, studioURL, handle string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	language := opts.Language
	if language == "" {
		language = defaultLanguage
	}
	scraper.Debugf(1, "%s: creator %s, language %s", siteID, handle, language)

	now := time.Now().UTC()
	scraper.Paginate(ctx, opts, siteID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		offset := (page - 1) * s.pageSize
		pageURL := s.listURL(handle, offset)
		resp, err := s.fetch(ctx, pageURL, language)
		if err != nil {
			return scraper.PageResult{}, err
		}
		scenes := make([]models.Scene, 0, len(resp.Items))
		var detailErrs map[string]error
		for _, item := range resp.Items {
			// An unknown filter is ignored and returns the whole site, so a
			// foreign item means the creator filter stopped working.
			if !strings.EqualFold(item.Creator.Handle, handle) {
				return scraper.PageResult{}, scraper.ParseError(pageURL,
					fmt.Errorf("item %s belongs to %q, not %q: creator filter ignored", item.ID, item.Creator.Handle, handle))
			}
			sc := s.toScene(studioURL, language, item, now)
			scenes = append(scenes, sc)
			if item.PublishedAt != "" && sc.Date.IsZero() {
				if detailErrs == nil {
					detailErrs = map[string]error{}
				}
				detailErrs[sc.ID] = scraper.NonFatal(scraper.ParseError(sc.URL, fmt.Errorf("unreadable date %q", item.PublishedAt)))
			}
		}
		return scraper.PageResult{
			Scenes:       scenes,
			Total:        resp.Total,
			Done:         len(resp.Items) < s.pageSize || offset+len(resp.Items) >= resp.Total,
			DetailErrors: detailErrs,
		}, nil
	})
}

func (s *Scraper) listURL(handle string, offset int) string {
	q := url.Values{}
	q.Set("limit", strconv.Itoa(s.pageSize))
	q.Set("offset", strconv.Itoa(offset))
	q.Set("creator", handle)
	q.Set("mediaFormat", "video")
	return s.apiBase + "/content?" + q.Encode()
}

type listResponse struct {
	Items []item `json:"items"`
	Total int    `json:"total"`
}

type item struct {
	ID              string   `json:"id"`
	Slug            string   `json:"slug"`
	Title           string   `json:"title"`
	Description     string   `json:"description"`
	Type            string   `json:"type"`
	Price           float64  `json:"price"`
	ThumbnailURL    string   `json:"thumbnailUrl"`
	Tags            []string `json:"tags"`
	ViewCount       int      `json:"viewCount"`
	LikesCount      int      `json:"likesCount"`
	CommentsCount   int      `json:"commentsCount"`
	DurationSeconds int      `json:"durationSeconds"`
	PublishedAt     string   `json:"publishedAt"`
	Creator         struct {
		Handle      string `json:"handle"`
		DisplayName string `json:"displayName"`
	} `json:"creator"`
}

// fetch sets Accept-Language explicitly: it selects the translation, and the
// default httpx header would otherwise pick English silently.
func (s *Scraper) fetch(ctx context.Context, pageURL, language string) (listResponse, error) {
	h := httpx.XHRHeaders(httpx.UserAgentFirefox, s.siteBase)
	h["Accept-Language"] = language
	var lr listResponse
	err := httpx.DoJSON(ctx, s.Client, httpx.Request{URL: pageURL, Headers: h}, &lr)
	return lr, err
}

func (s *Scraper) toScene(studioURL, language string, it item, now time.Time) models.Scene {
	sc := models.Scene{
		ID:          it.ID,
		SiteID:      siteID,
		StudioURL:   studioURL,
		Title:       strings.TrimSpace(it.Title),
		URL:         s.siteBase + "/" + language + "/content/" + url.PathEscape(it.Slug),
		Description: strings.TrimSpace(it.Description),
		Studio:      it.Creator.DisplayName,
		Tags:        it.Tags,
		Duration:    it.DurationSeconds,
		Views:       it.ViewCount,
		Likes:       it.LikesCount,
		Comments:    it.CommentsCount,
		ScrapedAt:   now,
	}
	if it.Creator.DisplayName != "" {
		sc.Performers = []string{it.Creator.DisplayName}
	}
	if t, err := time.Parse(time.RFC3339, it.PublishedAt); err == nil {
		sc.Date = t.UTC()
	}
	if it.ThumbnailURL != "" {
		if strings.HasPrefix(it.ThumbnailURL, "http") {
			sc.Thumbnail = it.ThumbnailURL
		} else {
			sc.Thumbnail = s.siteBase + "/" + strings.TrimPrefix(it.ThumbnailURL, "/")
		}
	}
	// "feed" posts are for subscribers and report price 0; that is not free.
	switch it.Type {
	case "ppv":
		sc.AddPrice(models.PriceSnapshot{Date: now, Regular: it.Price, Currency: "EUR"})
	case "free":
		sc.AddPrice(models.PriceSnapshot{Date: now, IsFree: true, Currency: "EUR"})
	}
	return sc
}
