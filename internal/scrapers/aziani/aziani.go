// Package aziani scrapes the Aziani network sites that run on the NATS CMS
// (azianistudios.com). The four sub-sites (aziani.com, 2poles1hole.com,
// creampiled.com, popuporgies.com) share a single content pool of ~3300
// scenes; each site has its own cms-area-id but the API returns the full
// catalogue regardless of which site's UUID is used.
//
// The NATS CMS pattern is identical to the marsmedia package (My Gay Cash
// NATS CMS) — only the API host, scene URL format, and studio name differ.
package aziani

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"regexp"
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
	natsAPIBase = "https://azianistudios.com/tour_api.php"
	studioName  = "Aziani"
)

type SiteConfig struct {
	ID        string
	SiteBase  string
	SiteName  string
	CMSAreaID string
	Patterns  []string
	MatchRe   *regexp.Regexp
}

type Scraper struct {
	cfg    SiteConfig
	client *http.Client
	// apiBase is the NATS tour_api endpoint used for *fetches*, a field so
	// offline tests can drive the whole walk. Output fields keep cfg.SiteBase.
	apiBase string
}

func New(cfg SiteConfig) *Scraper {
	return &Scraper{
		cfg:     cfg,
		client:  httpx.NewClient(30 * time.Second),
		apiBase: natsAPIBase,
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string         { return s.cfg.ID }
func (s *Scraper) Patterns() []string { return s.cfg.Patterns }
func (s *Scraper) MatchesURL(u string) bool {
	return s.cfg.MatchRe.MatchString(u)
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

// ---- NATS API types ----

type pageResponse struct {
	Slug    string      `json:"slug"`
	Name    string      `json:"name"`
	Blocks  []pageBlock `json:"blocks"`
	Success bool        `json:"success"`
	Error   string      `json:"error,omitempty"`
}

type pageBlock struct {
	CMSBlockID string       `json:"cms_block_id"`
	Settings   blockSetting `json:"settings"`
}

type blockSetting struct {
	Type string `json:"type"`
}

type setsResponse struct {
	TotalCount stringOrInt `json:"total_count"`
	Sets       []setEntry  `json:"sets"`
	Success    bool        `json:"success"`
	Error      string      `json:"error,omitempty"`
}

type serversResponse struct {
	Servers []serverEntry `json:"servers"`
	Success bool          `json:"success"`
	Error   string        `json:"error,omitempty"`
}

type serverEntry struct {
	CMSContentServerID string         `json:"cms_content_server_id"`
	Settings           serverSettings `json:"settings"`
}

type serverSettings struct {
	URL string `json:"url"`
}

type stringOrInt int

func (s *stringOrInt) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || string(b) == "null" {
		*s = 0
		return nil
	}
	str := string(b)
	if len(str) >= 2 && str[0] == '"' && str[len(str)-1] == '"' {
		str = str[1 : len(str)-1]
	}
	if str == "" {
		*s = 0
		return nil
	}
	n, err := strconv.Atoi(str)
	if err != nil {
		*s = 0
		return nil //nolint:nilerr // intentional leniency
	}
	*s = stringOrInt(n)
	return nil
}

type setEntry struct {
	CMSSetID    string      `json:"cms_set_id"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Slug        string      `json:"slug"`
	AddedNice   string      `json:"added_nice"`
	MemberViews stringOrInt `json:"member_views"`
	Preview     previewBlob `json:"preview_formatted"`
}

type previewBlob struct {
	Thumb map[string][]previewItem `json:"thumb"`
}

type previewItem struct {
	CMSContentServerID string `json:"cms_content_server_id"`
	FileURI            string `json:"fileuri"`
	Signature          string `json:"signature"`
}

// ---- Discovery + fetch ----

func (s *Scraper) fetchPageConfig(ctx context.Context) (*pageResponse, error) {
	u := s.apiBase + "/content/page?slug=/"
	body, err := s.fetchAPI(ctx, u)
	if err != nil {
		return nil, err
	}
	var resp pageResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode page config: %w", err)
	}
	if !resp.Success && resp.Error != "" {
		return nil, fmt.Errorf("page config: %s", resp.Error)
	}
	return &resp, nil
}

func findSetListBlockID(page *pageResponse) string {
	for _, b := range page.Blocks {
		if b.Settings.Type == "set_list" {
			return b.CMSBlockID
		}
	}
	return ""
}

func (s *Scraper) fetchSets(ctx context.Context, blockID string) (*setsResponse, error) {
	u := s.apiBase + "/content/sets?cms_block_id=" + blockID
	body, err := s.fetchAPI(ctx, u)
	if err != nil {
		return nil, err
	}
	var resp setsResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode sets: %w", err)
	}
	if !resp.Success && resp.Error != "" {
		return nil, fmt.Errorf("sets: %s", resp.Error)
	}
	return &resp, nil
}

func (s *Scraper) fetchServers(ctx context.Context) (map[string]string, error) {
	body, err := s.fetchAPI(ctx, s.apiBase+"/content/servers")
	if err != nil {
		return nil, err
	}
	var resp serversResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode servers: %w", err)
	}
	if !resp.Success && resp.Error != "" {
		return nil, fmt.Errorf("servers: %s", resp.Error)
	}
	m := make(map[string]string, len(resp.Servers))
	for _, sv := range resp.Servers {
		m[sv.CMSContentServerID] = strings.TrimRight(sv.Settings.URL, "/")
	}
	return m, nil
}

func (s *Scraper) fetchAPI(ctx context.Context, url string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL: url,
		Headers: map[string]string{
			"Accept":             "application/json",
			"User-Agent":         httpx.UserAgentFirefox,
			"X-NATS-cms-area-id": s.cfg.CMSAreaID,
			"Referer":            s.cfg.SiteBase + "/",
			"Origin":             s.cfg.SiteBase,
		},
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

// ---- run loop ----

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)
	scraper.Debugf(1, "aziani/%s: discovering set_list block via NATS CMS", s.cfg.ID)

	page, err := s.fetchPageConfig(ctx)
	if err != nil {
		select {
		case out <- scraper.Error(fmt.Errorf("page config: %w", err)):
		case <-ctx.Done():
		}
		return
	}
	blockID := findSetListBlockID(page)
	if blockID == "" {
		select {
		case out <- scraper.Error(fmt.Errorf("no set_list block on homepage for %s", s.cfg.ID)):
		case <-ctx.Done():
		}
		return
	}
	scraper.Debugf(1, "aziani/%s: set_list block_id=%s", s.cfg.ID, blockID)

	servers, err := s.fetchServers(ctx)
	if err != nil {
		scraper.Debugf(1, "aziani/%s: servers fetch failed (%v) — thumbnails omitted", s.cfg.ID, err)
		servers = nil
	} else {
		scraper.Debugf(1, "aziani/%s: %d CDN server(s)", s.cfg.ID, len(servers))
	}

	sets, err := s.fetchSets(ctx, blockID)
	if err != nil {
		select {
		case out <- scraper.Error(fmt.Errorf("fetch sets: %w", err)):
		case <-ctx.Done():
		}
		return
	}

	total := int(sets.TotalCount)
	if total == 0 {
		total = len(sets.Sets)
	}
	scraper.Debugf(1, "aziani/%s: %d total scenes", s.cfg.ID, total)
	if total > 0 {
		select {
		case out <- scraper.Progress(total):
		case <-ctx.Done():
			return
		}
	}

	now := time.Now().UTC()
	skipped := false
	for _, entry := range sets.Sets {
		if opts.Known(s.cfg.ID, entry.CMSSetID) {
			skipped = true
			continue
		}
		scene := s.toScene(entry, studioURL, servers, now)
		select {
		case out <- scraper.Scene(scene):
		case <-ctx.Done():
			return
		}
		if _, ok := parseAdded(entry.AddedNice); !ok && strings.ContainsAny(entry.AddedNice, "0123456789") {
			err := scraper.NonFatal(scraper.ParseError(scene.URL, fmt.Errorf("unreadable date %q", strings.TrimSpace(entry.AddedNice))))
			select {
			case out <- scraper.Error(err):
			case <-ctx.Done():
				return
			}
		}
	}
	if skipped {
		scraper.Debugf(1, "%s/%s: known scenes skipped, stopping early", "aziani", s.cfg.ID)
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
		}
	}
}

// ---- Scene materialisation ----

func (s *Scraper) toScene(e setEntry, studioURL string, servers map[string]string, now time.Time) models.Scene {
	scene := models.Scene{
		ID:          e.CMSSetID,
		SiteID:      s.cfg.ID,
		StudioURL:   studioURL,
		Title:       cleanHTML(e.Name),
		Description: cleanHTML(e.Description),
		URL:         fmt.Sprintf("%s/video/%s", s.cfg.SiteBase, e.Slug),
		Studio:      studioName,
		Series:      s.cfg.SiteName,
		ScrapedAt:   now,
		Views:       int(e.MemberViews),
	}
	if d, ok := parseAdded(e.AddedNice); ok {
		scene.Date = d
	}
	scene.Thumbnail = pickThumbnail(e.Preview, servers)
	return scene
}

// parseAdded reports ok for an empty value: a missing date is not an error.
func parseAdded(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, true
	}
	d, err := parseutil.TryParseDate(raw, "2006-01-02", "2006-01-02 15:04:05", time.RFC3339)
	return d.UTC(), err == nil
}

func pickThumbnail(p previewBlob, servers map[string]string) string {
	if servers == nil {
		return ""
	}
	var bestKey string
	var bestArea int
	for k := range p.Thumb {
		w, h, ok := parseRatio(k)
		if !ok {
			continue
		}
		if a := w * h; a > bestArea {
			bestArea = a
			bestKey = k
		}
	}
	if bestKey == "" {
		return ""
	}
	for _, it := range p.Thumb[bestKey] {
		base, ok := servers[it.CMSContentServerID]
		if !ok || base == "" || it.FileURI == "" {
			continue
		}
		url := base + it.FileURI
		if it.Signature != "" {
			url += "?" + it.Signature
		}
		return url
	}
	return ""
}

func parseRatio(s string) (w, h int, ok bool) {
	i := strings.IndexByte(s, '-')
	if i < 0 {
		return 0, 0, false
	}
	var err1, err2 error
	w, err1 = strconv.Atoi(s[:i])
	h, err2 = strconv.Atoi(s[i+1:])
	return w, h, err1 == nil && err2 == nil
}

// ---- Helpers ----

var (
	htmlTagRe = lazyre.New(`<[^>]+>`)
	wsRe      = lazyre.New(`\s+`)
)

func cleanHTML(s string) string {
	if s == "" {
		return ""
	}
	s = htmlTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, " ", " ")
	s = wsRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}
