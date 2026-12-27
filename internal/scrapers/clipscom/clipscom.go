// Package clipscom scrapes creator stores on Clips.com (not Clips4Sale). The
// store page is server-rendered by Next.js and carries the whole listing
// (clips, prices, categories, keywords, pagination) in its flight payload, so
// there is no detail request.
package clipscom

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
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
	siteID          = "clipscom"
	defaultSiteBase = "https://www.clips.com"
)

type Scraper struct {
	client   *http.Client
	siteBase string
}

func New() *Scraper {
	return &Scraper{client: httpx.NewClient(45 * time.Second), siteBase: defaultSiteBase}
}

var (
	_ scraper.StudioScraper          = (*Scraper)(nil)
	_ scraper.StudioURLCanonicalizer = (*Scraper)(nil)
)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"clips.com/{store}",
		"clips.com/{store}?categories={category}",
	}
}

var storeRe = lazyre.New(`^https?://(?:www\.)?clips\.com/([A-Za-z0-9_-]+)/?(?:[?#].*)?$`)

// reserved lists the site's own top-level paths, each seen in its sitemap,
// robots.txt or navigation; every other single segment is a store handle.
var reserved = map[string]bool{
	"2257-exemption-notice": true, "about-us": true, "acceptable-use-policy": true,
	"affiliate-program": true, "age-verification-policy": true, "anti-trafficking-policy": true,
	"appeals-policy": true, "california-residents-privacy-policy": true, "cart": true,
	"categories": true, "checkout": true, "clips": true, "complaint-policy": true,
	"content-prescreening-and-monitoring-policy": true, "content-removal": true,
	"cookie-policy": true, "copyright-policy": true, "creator-agreement": true,
	"csam-policy": true, "customs": true, "feed": true, "help": true,
	"law-enforcement-policy": true, "loops": true, "new-clips": true, "newsroom": true,
	"non-consensual-content-policy": true, "performers": true, "platform-business-terms": true,
	"privacy-policy": true, "r": true, "sitemaps": true, "start-earning": true, "stores": true,
	"take-it-down-policy": true, "terms-of-service": true, "top-rated": true, "wishlist": true,
}

func (s *Scraper) MatchesURL(u string) bool {
	_, ok := parseStoreURL(u)
	return ok
}

// PreferredStudioURL stores a store under one spelling: handles are
// case-insensitive on the site, and www. and a trailing slash change nothing.
func (s *Scraper) PreferredStudioURL(studioURL string) string {
	t, ok := parseStoreURL(studioURL)
	if !ok {
		return ""
	}
	u := defaultSiteBase + "/" + strings.ToLower(t.handle)
	if len(t.categories) > 0 {
		u += "?" + url.Values{"categories": t.categories}.Encode()
	}
	return u
}

type target struct {
	handle     string
	categories []string
}

func parseStoreURL(u string) (target, bool) {
	m := storeRe.FindStringSubmatch(u)
	if m == nil || reserved[strings.ToLower(m[1])] {
		return target{}, false
	}
	t := target{handle: m[1]}
	if pu, err := url.Parse(u); err == nil {
		t.categories = pu.Query()["categories"]
	}
	return t, true
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	t, ok := parseStoreURL(studioURL)
	if !ok {
		return nil, fmt.Errorf("%s: not a store URL: %s", siteID, studioURL)
	}
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, t, opts, out) })
	return out, nil
}

func (s *Scraper) run(ctx context.Context, studioURL string, t target, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	scraper.Debugf(1, "%s: store %s, categories %v", siteID, t.handle, t.categories)
	now := time.Now().UTC()
	scraper.Paginate(ctx, opts, siteID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		pageURL := s.pageURL(t, page)
		body, err := s.fetch(ctx, pageURL)
		if err != nil {
			return scraper.PageResult{}, err
		}
		data, err := parseListing(body)
		if err != nil {
			return scraper.PageResult{}, scraper.ParseError(pageURL, err)
		}
		scenes := make([]models.Scene, 0, len(data.Clips))
		var detailErrs map[string]error
		for _, c := range data.Clips {
			sc := s.toScene(studioURL, c, now)
			if sc.ID == "" || sc.Title == "" {
				continue
			}
			scenes = append(scenes, sc)
			if c.PublishedAt != "" && sc.Date.IsZero() {
				if detailErrs == nil {
					detailErrs = map[string]error{}
				}
				detailErrs[sc.ID] = scraper.NonFatal(scraper.ParseError(sc.URL, fmt.Errorf("unreadable date %q", c.PublishedAt)))
			}
		}
		return scraper.PageResult{
			Scenes:       scenes,
			DetailErrors: detailErrs,
			Total:        data.Pagination.Total,
			Done:         len(data.Clips) == 0 || data.Pagination.CurrentPage >= data.Pagination.LastPage,
			Continue:     len(scenes) == 0 && len(data.Clips) > 0,
			// A store's own page cannot legitimately be empty unless it lists no clips.
			ExpectScenes: data.Pagination.Total > 0,
		}, nil
	})
}

func (s *Scraper) pageURL(t target, page int) string {
	q := url.Values{}
	q.Set("order_by", "newest")
	for _, c := range t.categories {
		q.Add("categories", c)
	}
	if page > 1 {
		q.Set("page", strconv.Itoa(page))
	}
	return s.siteBase + "/" + t.handle + "?" + q.Encode()
}

func (s *Scraper) fetch(ctx context.Context, pageURL string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{URL: pageURL, Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox)})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

type listing struct {
	Store struct {
		Name string `json:"name"`
	} `json:"store"`
	Clips      []clip `json:"clips"`
	Pagination struct {
		CurrentPage int `json:"current_page"`
		LastPage    int `json:"last_page"`
		Total       int `json:"total"`
	} `json:"pagination"`
}

type clip struct {
	ID          int    `json:"id"`
	Slug        string `json:"slug"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Duration    int    `json:"duration"`
	Resolution  string `json:"resolution"`
	Format      string `json:"format"`
	MediaType   string `json:"media_type"`
	Purchasable bool   `json:"purchasable"`
	Pricing     struct {
		Price         float64  `json:"price"`
		DiscountPrice *float64 `json:"discount_price"`
		HasDiscount   bool     `json:"has_discount"`
		Currency      string   `json:"currency"`
	} `json:"pricing"`
	PublishedAt string `json:"published_at"`
	Cover       struct {
		Original string `json:"o"`
		Large    string `json:"lg"`
	} `json:"cover"`
	Trailer *struct {
		URL string `json:"url"`
	} `json:"trailer"`
	PrimaryCategory *struct {
		Name string `json:"name"`
	} `json:"primary_category"`
	SecondaryCategories []struct {
		Name string `json:"name"`
	} `json:"secondary_categories"`
	Keywords   []string `json:"keywords"`
	Performers []struct {
		Name string `json:"name"`
	} `json:"performers"`
	Store struct {
		Name string `json:"name"`
	} `json:"store"`
	PlayCount int `json:"play_count"`
}

var (
	pushRe   = lazyre.New(`(?s)self\.__next_f\.push\(\[1,("(?:[^"\\]|\\.)*")\]\)`)
	notFound = lazyre.New(`NEXT_HTTP_ERROR_FALLBACK;404`)
)

const initialDataKey = `"initialData":`

// parseListing joins the flight chunks, which may split a value anywhere, and
// decodes the page's initialData object from the joined stream.
func parseListing(body []byte) (listing, error) {
	var sb strings.Builder
	for _, m := range pushRe.FindAllSubmatch(body, -1) {
		var chunk string
		if err := json.Unmarshal(m[1], &chunk); err != nil {
			return listing{}, fmt.Errorf("undecodable flight chunk: %w", err)
		}
		sb.WriteString(chunk)
	}
	flight := sb.String()
	i := strings.Index(flight, initialDataKey)
	if i < 0 {
		if notFound.MatchString(flight) || notFound.Match(body) {
			return listing{}, fmt.Errorf("no such store (page not found)")
		}
		return listing{}, fmt.Errorf("no store listing in page")
	}
	var data listing
	if err := json.NewDecoder(strings.NewReader(flight[i+len(initialDataKey):])).Decode(&data); err != nil {
		return listing{}, fmt.Errorf("decode store listing: %w", err)
	}
	return data, nil
}

func (s *Scraper) toScene(studioURL string, c clip, now time.Time) models.Scene {
	sc := models.Scene{
		ID:          strconv.Itoa(c.ID),
		SiteID:      siteID,
		StudioURL:   studioURL,
		Title:       strings.TrimSpace(c.Title),
		URL:         s.siteBase + "/clips/" + c.Slug,
		Description: strings.TrimSpace(c.Description),
		Studio:      c.Store.Name,
		Tags:        c.Keywords,
		Duration:    c.Duration,
		Resolution:  c.Resolution,
		Format:      c.Format,
		Views:       c.PlayCount,
		Thumbnail:   c.Cover.Large,
		ScrapedAt:   now,
	}
	if sc.Thumbnail == "" {
		sc.Thumbnail = c.Cover.Original
	}
	if c.Trailer != nil {
		sc.Preview = c.Trailer.URL
	}
	if w, h, ok := strings.Cut(c.Resolution, "x"); ok {
		sc.Width, _ = strconv.Atoi(w)
		sc.Height, _ = strconv.Atoi(h)
	}
	for _, p := range c.Performers {
		sc.Performers = append(sc.Performers, p.Name)
	}
	if c.PrimaryCategory != nil {
		sc.Categories = append(sc.Categories, c.PrimaryCategory.Name)
	}
	for _, cat := range c.SecondaryCategories {
		sc.Categories = append(sc.Categories, cat.Name)
	}
	if t, err := time.Parse(time.RFC3339, c.PublishedAt); err == nil {
		sc.Date = t.UTC()
	}
	if c.Purchasable {
		snap := models.PriceSnapshot{Date: now, Regular: c.Pricing.Price, Currency: c.Pricing.Currency}
		if c.Pricing.Price == 0 {
			snap.IsFree = true
		}
		if c.Pricing.HasDiscount && c.Pricing.DiscountPrice != nil {
			snap.Discounted = *c.Pricing.DiscountPrice
			snap.IsOnSale = true
			if c.Pricing.Price > 0 {
				snap.DiscountPercent = int(math.Round((1 - *c.Pricing.DiscountPrice/c.Pricing.Price) * 100))
			}
		}
		sc.AddPrice(snap)
	}
	return sc
}
