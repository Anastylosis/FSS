package kink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/parseutil"
	"github.com/Anastylosis/FSS/scraper"
)

type Scraper struct {
	client *http.Client
}

func New() *Scraper {
	return &Scraper{client: httpx.NewClient(30 * time.Second)}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() {
	scraper.Register(New())
}

func (s *Scraper) ID() string { return "kink" }

func (s *Scraper) Patterns() []string {
	return []string{
		"kink.com",
		"kink.com/channel/{slug}",
		"kink.com/model/{id}/{slug}",
		"kink.com/tag/{slug}",
		"kink.com/series/{slug}",
		"kink.com/shoots?channelIds={slug}",
		"kink.com/shoots?performerIds={id}",
		"kinkmen.com",
		"kinkmen.com/channel/{slug}",
		"kinkmen.com/model/{id}/{slug}",
		"kinkmen.com/tag/{slug}",
		"kinkmen.com/series/{slug}",
	}
}

var matchRe = lazyre.New(`^https?://(?:www\.)?kink(?:men)?\.com(?:/|$)`)

func (s *Scraper) MatchesURL(u string) bool {
	return matchRe.MatchString(u)
}

var kinkmenHostRe = lazyre.New(`(?i)(?:^https?://(?:www\.)?|://)kinkmen\.com(?:/|$)`)

func resolveSiteID(rawURL string) string {
	if kinkmenHostRe.MatchString(rawURL) {
		return "kinkmen"
	}
	return "kink"
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	if opts.Workers <= 0 {
		opts.Workers = 3
	}
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

type listEntry struct {
	id         string
	title      string
	url        string
	thumbnail  string
	preview    string
	performers []string
	channel    string
	date       string
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	siteID := resolveSiteID(studioURL)

	lc := resolveListingConfig(studioURL)
	if lc.mode == modeSeries {
		s.runSeries(ctx, lc, siteID, studioURL, opts, out)
		return
	}

	work := make(chan listEntry, opts.Workers)
	var wg sync.WaitGroup

	for i := 0; i < opts.Workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for entry := range work {
				if !scraper.Pace(ctx, opts.Delay) {
					return
				}
				scene, err := s.fetchDetail(ctx, entry, siteID, studioURL)
				if err != nil {
					select {
					case out <- scraper.Error(err):
					case <-ctx.Done():
						return
					}
					continue
				}
				select {
				case out <- scraper.Scene(scene):
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	sentTotal := false
	hitKnown := false
	for page := 1; ; page++ {
		if ctx.Err() != nil {
			break
		}
		if page > 1 && !scraper.Pace(ctx, opts.Delay) {
			break
		}
		scraper.Debugf(1, "kink: fetching page %d", page)

		pageURL := lc.pageURL(page)
		entries, totalPages, err := s.fetchListing(ctx, pageURL, lc.baseURL)
		if err != nil {
			select {
			case out <- scraper.Error(fmt.Errorf("page %d: %w", page, err)):
			case <-ctx.Done():
			}
			break
		}

		if len(entries) == 0 {
			if page == 1 && lc.unfiltered() {
				select {
				case out <- scraper.Error(scraper.ParseError(pageURL, errors.New("page 1 of the full catalogue listing has no shoots"))):
				case <-ctx.Done():
				}
			}
			break
		}

		if !sentTotal && totalPages > 0 {
			sentTotal = true
			select {
			case out <- scraper.Progress(totalPages * 24):
			case <-ctx.Done():
			}
		}

		cancelled := false
		for _, e := range entries {
			if opts.Known(siteID, e.id) {
				hitKnown = true
				continue
			}
			select {
			case work <- e:
			case <-ctx.Done():
				cancelled = true
			}
			if cancelled {
				break
			}
		}
		if cancelled || hitKnown {
			break
		}

		if page >= totalPages {
			break
		}
	}

	close(work)
	wg.Wait()
	if hitKnown && ctx.Err() == nil {
		scraper.Debugf(1, "kink: known scene, stopping early")
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
		}
	}
}

var seriesShootIDRe = lazyre.New(`imagedb/(\d+)/`)

func (s *Scraper) runSeries(ctx context.Context, lc listingConfig, siteID, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	body, err := s.fetchHTML(ctx, lc.baseURL)
	if err != nil {
		select {
		case out <- scraper.Error(fmt.Errorf("series page: %w", err)):
		case <-ctx.Done():
		}
		return
	}

	base := "https://www.kink.com"
	if m := baseHostRe.FindString(lc.baseURL); m != "" {
		base = m
	}

	seen := make(map[string]bool)
	var ids []string
	for _, m := range seriesShootIDRe.FindAllSubmatch(body, -1) {
		id := string(m[1])
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}

	if len(ids) == 0 {
		select {
		case out <- scraper.Error(scraper.ParseError(lc.baseURL, errors.New("series page has no shoots"))):
		case <-ctx.Done():
		}
		return
	}
	select {
	case out <- scraper.Progress(len(ids)):
	case <-ctx.Done():
		return
	}

	skipped := false
	fetched := 0
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		if opts.Known(siteID, id) {
			skipped = true
			continue
		}
		if fetched > 0 && !scraper.Pace(ctx, opts.Delay) {
			return
		}
		fetched++
		entry := listEntry{
			id:  id,
			url: fmt.Sprintf("%s/shoot/%s", base, id),
		}
		scene, fetchErr := s.fetchDetail(ctx, entry, siteID, studioURL)
		if fetchErr != nil {
			select {
			case out <- scraper.Error(fetchErr):
			case <-ctx.Done():
				return
			}
			continue
		}
		select {
		case out <- scraper.Scene(scene):
		case <-ctx.Done():
			return
		}
	}
	if skipped {
		scraper.Debugf(1, "kink: known scene, stopping early")
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
		}
	}
}

var (
	channelPathRe = lazyre.New(`/channel/([^/?#]+)`)
	modelPathRe   = lazyre.New(`/model/(\d+)`)
	tagPathRe     = lazyre.New(`/tag/([^/?#]+)`)
	seriesPathRe  = lazyre.New(`/series/([^/?#]+)`)
	baseHostRe    = lazyre.New(`^(https?://[^/]+)`)
)

type listingMode int

const (
	modeShootsAPI  listingMode = iota // /shoots?...&page=N
	modeDirectPage                    // /tag/{slug}?page=N or /channel/{slug}?page=N
	modeSeries                        // /series/{slug} — extract IDs from single page
)

type listingConfig struct {
	mode    listingMode
	baseURL string // full URL without page param
}

func resolveListingConfig(rawURL string) listingConfig {
	base := "https://www.kink.com"
	if m := baseHostRe.FindString(rawURL); m != "" {
		base = m
	}
	if m := seriesPathRe.FindStringSubmatch(rawURL); m != nil {
		return listingConfig{mode: modeSeries, baseURL: base + "/series/" + m[1]}
	}
	if m := tagPathRe.FindStringSubmatch(rawURL); m != nil {
		return listingConfig{mode: modeDirectPage, baseURL: base + "/tag/" + m[1]}
	}
	if m := channelPathRe.FindStringSubmatch(rawURL); m != nil {
		slug := strings.ReplaceAll(m[1], "-", "")
		return listingConfig{mode: modeShootsAPI, baseURL: base + "/shoots?channelIds=" + slug + "&sort=published"}
	}
	if m := modelPathRe.FindStringSubmatch(rawURL); m != nil {
		return listingConfig{mode: modeShootsAPI, baseURL: base + "/shoots?performerIds=" + m[1] + "&sort=published"}
	}
	if strings.Contains(rawURL, "channelIds=") || strings.Contains(rawURL, "performerIds=") || strings.Contains(rawURL, "tagIds=") {
		u := rawURL
		if !strings.Contains(u, "sort=") {
			u += "&sort=published"
		}
		return listingConfig{mode: modeShootsAPI, baseURL: u}
	}
	return listingConfig{mode: modeShootsAPI, baseURL: base + "/shoots?sort=published"}
}

// unfiltered reports the plain /shoots catalogue, the only listing that is
// never legitimately empty; channel, model and tag pages can be.
func (lc listingConfig) unfiltered() bool {
	return lc.mode == modeShootsAPI && strings.HasSuffix(lc.baseURL, "/shoots?sort=published")
}

func (lc listingConfig) pageURL(page int) string {
	switch lc.mode {
	case modeDirectPage:
		if strings.Contains(lc.baseURL, "?") {
			return fmt.Sprintf("%s&page=%d", lc.baseURL, page)
		}
		return fmt.Sprintf("%s?page=%d", lc.baseURL, page)
	default:
		return fmt.Sprintf("%s&page=%d", lc.baseURL, page)
	}
}

var (
	shootCardRe = lazyre.New(`(?s)<div\b[^>]*\bshoot-thumbnail[\s"][^>]*>.*?</div>\s*</div>\s*</div>`)
	shootLinkRe = lazyre.New(`href="/shoot/(\d+)"`)
	titleAttrRe = lazyre.New(`href="/shoot/\d+" title="([^"]+)"`)
	imgSrcRe    = lazyre.New(`<img\b[^>]*\bsrc="(https://[^"]+/(?:imagedb|shoots)/[^"]+)"`)
	trailerRe   = lazyre.New(`data-trailer-url="([^"]+)"`)
	modelLnkRe  = lazyre.New(`href="/model/\d+/[^"]*"[^>]*>([^<]+)</a>`)
	channelRe   = lazyre.New(`href="/channel/[^"]+"[^>]*>\s*<small>\s*([^<]+?)\s*</small>`)
	dateSpanRe  = lazyre.New(`<span[^>]*>([A-Z][a-z]{2} \d{1,2}, \d{4})</span>`)
	pagerRe     = lazyre.New(`data-page="(\d+)"`)
)

func (s *Scraper) fetchListing(ctx context.Context, pageURL, listBase string) ([]listEntry, int, error) {
	base := "https://www.kink.com"
	if m := baseHostRe.FindString(listBase); m != "" {
		base = m
	}
	body, err := s.fetchHTML(ctx, pageURL)
	if err != nil {
		return nil, 0, err
	}

	totalPages := 0
	for _, m := range pagerRe.FindAllSubmatch(body, -1) {
		if n, _ := strconv.Atoi(string(m[1])); n > totalPages {
			totalPages = n
		}
	}

	cards := shootCardRe.FindAll(body, -1)
	entries := make([]listEntry, 0, len(cards))
	seen := make(map[string]bool)

	for _, card := range cards {
		sm := shootLinkRe.FindSubmatch(card)
		if sm == nil {
			continue
		}
		id := string(sm[1])
		if seen[id] {
			continue
		}
		seen[id] = true

		e := listEntry{
			id:  id,
			url: fmt.Sprintf("%s/shoot/%s", base, id),
		}

		if m := titleAttrRe.FindSubmatch(card); m != nil {
			e.title = html.UnescapeString(string(m[1]))
		}

		if m := imgSrcRe.FindSubmatch(card); m != nil {
			e.thumbnail = html.UnescapeString(string(m[1]))
		}

		if m := trailerRe.FindSubmatch(card); m != nil {
			e.preview = html.UnescapeString(string(m[1]))
		}

		for _, m := range modelLnkRe.FindAllSubmatch(card, -1) {
			e.performers = append(e.performers, strings.TrimSpace(html.UnescapeString(string(m[1]))))
		}

		if m := channelRe.FindSubmatch(card); m != nil {
			e.channel = strings.TrimSpace(html.UnescapeString(string(m[1])))
		}

		if m := dateSpanRe.FindSubmatch(card); m != nil {
			e.date = string(m[1])
		}

		entries = append(entries, e)
	}

	if len(entries) == 0 && shootLinkRe.Match(body) {
		return nil, 0, scraper.ParseError(pageURL, errors.New("page links to shoots but no shoot card matched; markup changed"))
	}

	return entries, totalPages, nil
}

type dataSetup struct {
	Duration    int             `json:"duration"`
	ChannelName string          `json:"channelName"`
	Resolutions map[string]bool `json:"resolutions"`
	Tracking    trackingData    `json:"trackingData"`
}

type trackingData struct {
	TagIDs     []string `json:"tagIds"`
	ModelNames []string `json:"modelNames"`
}

var dataSetupRe = lazyre.New(`data-setup="([^"]+)"`)

// The December 2026 shoot page has no data-setup; it prints the same values.
var (
	detailMetaRe = lazyre.New(`(?s)\bclock">\s*([\d:]+)\s*</span>(.*?)<h1\b`)
	detail4KRe   = lazyre.New(`>\s*4K\s*<`)
	detailTagRe  = lazyre.New(`<a data-testid="index-macros-link-[\d-]+"[^>]*\bhref="/tag/[^"]*"[^>]*>([^<]+)</a>`)
)

func (s *Scraper) fetchDetail(ctx context.Context, entry listEntry, siteID, studioURL string) (models.Scene, error) {
	body, err := s.fetchHTML(ctx, entry.url)
	if err != nil {
		return models.Scene{}, fmt.Errorf("detail %s: %w", entry.id, err)
	}

	now := time.Now().UTC()
	scene := models.Scene{
		ID:         entry.id,
		SiteID:     siteID,
		StudioURL:  studioURL,
		Title:      entry.title,
		URL:        entry.url,
		Thumbnail:  entry.thumbnail,
		Preview:    entry.preview,
		Performers: entry.performers,
		Studio:     entry.channel,
		ScrapedAt:  now,
	}

	if entry.date != "" {
		if t, err := time.Parse("Jan 2, 2006", entry.date); err == nil {
			scene.Date = t.UTC()
		}
	}

	if vo := parseutil.ExtractVideoObject(body); vo != nil {
		// Series mode reaches a shoot with nothing but its id — the series
		// page lists no cards — so the JSON-LD is the only source for the
		// title and the date there. In the other modes the card already
		// carried both, so the block only fills what is missing.
		if scene.Title == "" {
			scene.Title = vo.Name
		}
		if scene.Date.IsZero() {
			if t, err := parseutil.TryParseDate(firstNonEmpty(vo.UploadDate, vo.DatePublished),
				time.RFC3339, "2006-01-02T15:04:05.000Z", "2006-01-02"); err == nil {
				scene.Date = t.UTC()
			}
		}
		if vo.Description != "" {
			scene.Description = vo.Description
		}
		if vo.ThumbnailURL != "" {
			scene.Thumbnail = vo.ThumbnailURL
		}
		if vo.ContentURL != "" && scene.Preview == "" {
			scene.Preview = vo.ContentURL
		}
		if len(scene.Performers) == 0 {
			scene.Performers = vo.Actors
		}
	}

	if m := dataSetupRe.FindSubmatch(body); m != nil {
		decoded := html.UnescapeString(string(m[1]))
		var ds dataSetup
		if err := json.Unmarshal([]byte(decoded), &ds); err == nil {
			if ds.Duration > 0 {
				scene.Duration = ds.Duration / 1000
			}
			for _, tag := range ds.Tracking.TagIDs {
				tag = strings.ReplaceAll(tag, "-", " ")
				if tag != "" {
					scene.Tags = append(scene.Tags, tag)
				}
			}
			if len(scene.Performers) == 0 {
				scene.Performers = ds.Tracking.ModelNames
			}
			if ds.Resolutions["2160p"] {
				scene.Tags = appendIfMissing(scene.Tags, "4K")
			}
		}
	} else {
		for _, m := range detailTagRe.FindAllSubmatch(body, -1) {
			tag := strings.ToLower(strings.Trim(html.UnescapeString(string(m[1])), ", \t\r\n"))
			if tag != "" {
				scene.Tags = appendIfMissing(scene.Tags, tag)
			}
		}
		if m := detailMetaRe.FindSubmatch(body); m != nil {
			scene.Duration = parseutil.ParseDurationColon(string(m[1]))
			if detail4KRe.Match(m[2]) {
				scene.Tags = appendIfMissing(scene.Tags, "4K")
			}
		}
	}

	return scene, nil
}

func (s *Scraper) fetchHTML(ctx context.Context, rawURL string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL: rawURL,
		Headers: func() map[string]string {
			h := httpx.BrowserHeaders(httpx.UserAgentFirefox)
			h["Cookie"] = "age_gate_accepted=1"
			return h
		}(),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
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
