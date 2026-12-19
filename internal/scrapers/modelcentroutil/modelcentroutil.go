package modelcentroutil

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const PerPage = 100

type SiteConfig struct {
	SiteID     string
	SiteBase   string
	StudioName string
	Performers []string // hardcoded performers (solo-performer sites)
}

type Scraper struct {
	cfg    SiteConfig
	Client *http.Client
}

func jsonHeaders() map[string]string {
	h := httpx.BrowserHeaders(httpx.UserAgentChrome)
	h["Accept"] = "application/json"
	return h
}

func New(cfg SiteConfig) *Scraper {
	return &Scraper{
		cfg:    cfg,
		Client: httpx.NewClient(30 * time.Second),
	}
}
func (s *Scraper) ID() string         { return s.cfg.SiteID }
func (s *Scraper) Patterns() []string { return []string{domainFromBase(s.cfg.SiteBase) + "/videos"} }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[APIScene]{
		SiteID:  s.cfg.SiteID,
		Workers: 1,
		CardID:  func(item APIScene) string { return strconv.Itoa(item.ID) },
		ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[APIScene], error) {
			offset := (page - 1) * PerPage
			listing, total, stated, err := s.fetchListing(ctx, offset)
			if err != nil {
				return scraper.CrawlPage[APIScene]{}, err
			}
			// Without a stated total the walk runs until an empty page; a
			// stated total of zero is the site saying the catalogue is empty.
			return scraper.CrawlPage[APIScene]{
				Cards:        listing,
				Total:        total,
				Done:         total > 0 && offset+len(listing) >= total,
				ExpectScenes: !stated || total > 0,
			}, nil
		},
		// The listing already carries id, title, duration and date; a detail
		// that will not load costs only the description and tags, so the
		// scene is kept with the error (Crawl marks it detailMissing).
		Detail: func(ctx context.Context, item APIScene) (models.Scene, error) {
			now := time.Now().UTC()
			detail, err := s.FetchDetail(ctx, item.ID)
			if err != nil {
				return ToScene(s.cfg, item, nil, studioURL, now), err
			}
			return ToScene(s.cfg, item, detail, studioURL, now), nil
		},
	})
}

// API types.

type APIResponse struct {
	Status   bool       `json:"status"`
	Response APIPayload `json:"response"`
}

type APIPayload struct {
	Collection []APIScene `json:"collection"`
	Meta       APIMeta    `json:"meta"`
}

type APIMeta struct {
	TotalCount int `json:"totalCount"`
	// TotalStated tells a totalCount of 0 from one the response left out.
	TotalStated bool `json:"-"`
}

func (m *APIMeta) UnmarshalJSON(b []byte) error {
	var aux struct {
		TotalCount *int `json:"totalCount"`
	}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	*m = APIMeta{}
	if aux.TotalCount != nil {
		m.TotalCount, m.TotalStated = *aux.TotalCount, true
	}
	return nil
}

type APIScene struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
	Len   int    `json:"length"`
	Sites struct {
		Collection map[string]APISiteEntry `json:"collection"`
	} `json:"sites"`
	Description string          `json:"description"`
	Tags        json.RawMessage `json:"tags"`
	Resources   json.RawMessage `json:"_resources"`
}

// ResourcesKey unlocks the `_resources` field of content.load: the front end
// sends it as transitParameters[v1], and without it the API silently omits
// every image whatever the field list asks for.
const ResourcesKey = "QmIZ9uZMnL"

type apiResources struct {
	Primary []struct {
		URL string `json:"url"`
	} `json:"primary"`
}

type APISiteEntry struct {
	PublishDate string `json:"publishDate"`
}

type apiTagEntry struct {
	Alias string `json:"alias"`
}

func (s *Scraper) FetchListing(ctx context.Context, offset int) ([]APIScene, int, error) {
	scenes, total, _, err := s.fetchListing(ctx, offset)
	return scenes, total, err
}

func (s *Scraper) fetchListing(ctx context.Context, offset int) (scenes []APIScene, total int, stated bool, err error) {
	u := fmt.Sprintf("%s/api/content.load?_method=content.load&tz=2"+
		"&fields[0]=id&fields[1]=title&fields[2]=length&fields[3]=sites.publishDate"+
		"&fields[4]=_resources.primary.url"+
		"&limit=%d&offset=%d"+
		"&metaFields[totalCount]=1"+
		"&transitParameters[preset]=videos"+
		"&transitParameters[v1]=%s",
		s.cfg.SiteBase, PerPage, offset, ResourcesKey)

	resp, err := httpx.Do(ctx, s.Client, httpx.Request{
		URL:     u,
		Headers: jsonHeaders(),
	})
	if err != nil {
		return nil, 0, false, fmt.Errorf("fetch listing offset %d: %w", offset, err)
	}
	defer func() { _ = resp.Body.Close() }()

	var ar APIResponse
	if err := httpx.DecodeJSON(resp.Body, &ar); err != nil {
		return nil, 0, false, fmt.Errorf("parse listing: %w", err)
	}

	return ar.Response.Collection, ar.Response.Meta.TotalCount, ar.Response.Meta.TotalStated, nil
}

func (s *Scraper) FetchDetail(ctx context.Context, id int) (*APIScene, error) {
	u := fmt.Sprintf("%s/api/content.load?_method=content.load&tz=2"+
		"&filter[id][fields][0]=id&filter[id][values][0]=%d"+
		"&fields[0]=id&fields[1]=title&fields[2]=description"+
		"&fields[3]=tags&fields[4]=tags.alias"+
		"&fields[5]=length&fields[6]=sites.publishDate"+
		"&limit=1"+
		"&transitParameters[preset]=scene",
		s.cfg.SiteBase, id)

	resp, err := httpx.Do(ctx, s.Client, httpx.Request{
		URL:     u,
		Headers: jsonHeaders(),
	})
	if err != nil {
		return nil, fmt.Errorf("fetch detail %d: %w", id, err)
	}
	defer func() { _ = resp.Body.Close() }()

	var ar APIResponse
	if err := httpx.DecodeJSON(resp.Body, &ar); err != nil {
		return nil, fmt.Errorf("parse detail %d: %w", id, err)
	}

	if len(ar.Response.Collection) == 0 {
		return nil, fmt.Errorf("detail %d: empty response", id)
	}

	return &ar.Response.Collection[0], nil
}

func ParseTags(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}

	var wrapped struct {
		Collection map[string]apiTagEntry `json:"collection"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil && len(wrapped.Collection) > 0 {
		tags := make([]string, 0, len(wrapped.Collection))
		for _, t := range wrapped.Collection {
			if t.Alias != "" {
				tags = append(tags, t.Alias)
			}
		}
		sort.Strings(tags)
		return tags
	}

	var flat map[string]apiTagEntry
	if err := json.Unmarshal(raw, &flat); err == nil && len(flat) > 0 {
		tags := make([]string, 0, len(flat))
		for _, t := range flat {
			if t.Alias != "" {
				tags = append(tags, t.Alias)
			}
		}
		sort.Strings(tags)
		return tags
	}

	return nil
}

// ParseThumbnail returns the scene's primary image as an absolute URL. PHP
// encodes an empty `_resources` as `[]`, so a decode failure means no image
// rather than a broken listing.
func ParseThumbnail(siteBase string, raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var res apiResources
	if err := json.Unmarshal(raw, &res); err != nil {
		return ""
	}
	for _, p := range res.Primary {
		u := strings.TrimSpace(p.URL)
		switch {
		case u == "":
			continue
		case strings.HasPrefix(u, "//"):
			return "https:" + u
		case strings.HasPrefix(u, "/"):
			return strings.TrimRight(siteBase, "/") + u
		default:
			return u
		}
	}
	return ""
}

func ParsePublishDate(sc APIScene) time.Time {
	idStr := strconv.Itoa(sc.ID)
	if entry, ok := sc.Sites.Collection[idStr]; ok && entry.PublishDate != "" {
		if t, err := time.Parse("2006-01-02 15:04:05", entry.PublishDate); err == nil {
			return t
		}
	}
	for _, entry := range sc.Sites.Collection {
		if entry.PublishDate != "" {
			if t, err := time.Parse("2006-01-02 15:04:05", entry.PublishDate); err == nil {
				return t
			}
		}
	}
	return time.Time{}
}

func Slugify(title string) string {
	var sb strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(title) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			sb.WriteRune(r)
			prevDash = false
		} else if !prevDash && sb.Len() > 0 {
			sb.WriteByte('-')
			prevDash = true
		}
	}
	return strings.TrimRight(sb.String(), "-")
}

func ToScene(cfg SiteConfig, listing APIScene, detail *APIScene, studioURL string, now time.Time) models.Scene {
	id := strconv.Itoa(listing.ID)
	sceneURL := fmt.Sprintf("%s/scene/%d/%s", cfg.SiteBase, listing.ID, Slugify(listing.Title))

	sc := models.Scene{
		ID:         id,
		SiteID:     cfg.SiteID,
		StudioURL:  studioURL,
		Title:      listing.Title,
		URL:        sceneURL,
		Duration:   listing.Len,
		Date:       ParsePublishDate(listing),
		Thumbnail:  ParseThumbnail(cfg.SiteBase, listing.Resources),
		Studio:     cfg.StudioName,
		Performers: cfg.Performers,
		ScrapedAt:  now,
	}

	if detail != nil {
		sc.Description = strings.TrimSpace(detail.Description)
		sc.Tags = ParseTags(detail.Tags)
	}

	return sc
}

func domainFromBase(base string) string {
	s := strings.TrimPrefix(base, "https://")
	s = strings.TrimPrefix(s, "http://")
	return strings.TrimRight(s, "/")
}
