package grandparentsx

import (
	"context"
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

type Scraper struct {
	client *http.Client
}

func New() *Scraper {
	return &Scraper{client: httpx.NewClient(30 * time.Second)}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return "grandparentsx" }

func (s *Scraper) Patterns() []string {
	return []string{
		"grandparentsx.com",
	}
}

var matchRe = lazyre.New(`^https?://(?:www\.)?grandparentsx\.com(?:/|$)`)

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.run(ctx, studioURL, opts, out)
	return out, nil
}

// ---- runner ----

const siteID = "grandparentsx"

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	body, err := s.fetchPage(ctx, studioURL)
	if err != nil {
		select {
		case out <- scraper.Error(fmt.Errorf("homepage: %w", err)):
		case <-ctx.Done():
		}
		return
	}

	items := parseScenes(body)
	if len(items) == 0 {
		return
	}

	select {
	case out <- scraper.Progress(len(items)):
	case <-ctx.Done():
		return
	}

	skipped := false
	for _, item := range items {
		if opts.Known(siteID, item.id) {
			skipped = true
			continue
		}
		scene := item.toScene(studioURL)
		select {
		case out <- scraper.Scene(scene):
		case <-ctx.Done():
			return
		}
	}
	if skipped {
		scraper.Debugf(1, "grandparentsx: skipped stored scenes, stopping early")
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
		}
	}
}

// ---- parsing ----

type sceneItem struct {
	id       string
	title    string
	thumb    string
	date     string
	duration int
	sceneURL string
}

var (
	blockRe    = lazyre.New(`(?s)<div class='video-wrapper[^']*'>(.*?)</div>\s*</div>\s*</div>`)
	galleryRe  = lazyre.New(`galleryId=(\d+)`)
	titleRe    = lazyre.New(`<span class="featuring">([^<]+)</span>`)
	thumbRe    = lazyre.New(`data-image="([^"]+)"`)
	dateRe     = lazyre.New(`<div class="featuring2">([^<]+)</div>`)
	durationRe = lazyre.New(`fa-clock-o"></i>\s*(\d+)\s*min`)
)

func parseScenes(body []byte) []sceneItem {
	blocks := blockRe.FindAllSubmatch(body, -1)
	seen := map[string]bool{}
	var items []sceneItem

	for _, b := range blocks {
		block := b[1]

		gm := galleryRe.FindSubmatch(block)
		if gm == nil {
			continue
		}
		id := string(gm[1])
		if seen[id] {
			continue
		}
		seen[id] = true

		item := sceneItem{
			id:       id,
			sceneURL: "https://grandparentsx.com/#" + id,
		}

		if m := titleRe.FindSubmatch(block); m != nil {
			item.title = strings.TrimSpace(string(m[1]))
		}

		if m := thumbRe.FindSubmatch(block); m != nil {
			item.thumb = string(m[1])
		}

		if m := dateRe.FindSubmatch(block); m != nil {
			item.date = strings.TrimSpace(string(m[1]))
		}

		if m := durationRe.FindSubmatch(block); m != nil {
			mins, _ := strconv.Atoi(string(m[1]))
			item.duration = mins * 60
		}

		items = append(items, item)
	}
	return items
}

func (item sceneItem) toScene(studioURL string) models.Scene {
	scene := models.Scene{
		ID:        item.id,
		SiteID:    siteID,
		StudioURL: studioURL,
		URL:       item.sceneURL,
		Title:     item.title,
		Thumbnail: item.thumb,
		Duration:  item.duration,
		Studio:    "GrandparentsX",
		ScrapedAt: time.Now().UTC(),
	}

	if item.date != "" {
		// "2" rather than "02": Go's padded-day verb rejects an unpadded day, and
		// the site writes "March 9, 2026" for the first nine days of every month.
		// A third of the catalogue therefore parsed to a zero Date — which nothing
		// downstream validates, so it stored silently. The unpadded verb accepts
		// both spellings.
		if t, err := time.Parse("January 2, 2006", item.date); err == nil {
			scene.Date = t.UTC()
		}
	}

	return scene
}

// ---- HTTP ----

func (s *Scraper) fetchPage(ctx context.Context, rawURL string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     rawURL,
		Headers: httpx.BrowserHeaders(httpx.UserAgentChrome),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}
