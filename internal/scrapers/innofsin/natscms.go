package innofsin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// The Richard Mann sites left WordPress for the NATS tour CMS (the platform
// natscmsutil covers). That util requests neither cast nor duration and builds
// /tour/trailer/ URLs these sites do not have, so the sets call is made here.
const natsAPIBase = "https://nats.innofsincash.com/tour_api.php"

// natsIDPrefix keeps CMS set numbers, which start at 1, apart from the
// WordPress post IDs already stored under the same site ID.
const natsIDPrefix = "cms-"

type natsStatus struct {
	Success bool   `json:"success"`
	Error   string `json:"error"`
}

type natsPage struct {
	Blocks []struct {
		ID       string `json:"cms_block_id"`
		Settings struct {
			Type string `json:"type"`
		} `json:"settings"`
	} `json:"blocks"`
}

type natsServers struct {
	Servers []struct {
		ID       string `json:"cms_content_server_id"`
		Settings struct {
			URL string `json:"url"`
		} `json:"settings"`
	} `json:"servers"`
}

type natsSets struct {
	TotalCount json.RawMessage `json:"total_count"`
	Sets       []natsSet       `json:"sets"`
}

type natsSet struct {
	ID          string `json:"cms_set_id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Slug        string `json:"slug"`
	Added       string `json:"added_nice"`
	DataTypes   []struct {
		Shortname string `json:"shortname"`
		Values    []struct {
			Name string `json:"name"`
		} `json:"data_values"`
	} `json:"data_types"`
	// The API writes an empty PHP array ([]) where an object has no entries.
	Lengths json.RawMessage `json:"lengths"`
	Preview json.RawMessage `json:"preview_formatted"`
}

type natsFile struct {
	ServerID  string `json:"cms_content_server_id"`
	URI       string `json:"fileuri"`
	Signature string `json:"signature"`
}

func (s *siteScraper) runNATS(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	send := func(r scraper.SceneResult) bool {
		select {
		case out <- r:
			return true
		case <-ctx.Done():
			return false
		}
	}

	if p := scraper.PacerFrom(ctx); p != nil && !p.Wait(ctx) {
		return
	}
	var page natsPage
	if err := s.natsGet(ctx, "/content/page?slug=/", &page); err != nil {
		send(scraper.Error(fmt.Errorf("home page: %w", err)))
		return
	}
	blockID := ""
	for _, b := range page.Blocks {
		if b.Settings.Type == "set_list" {
			blockID = b.ID
			break
		}
	}
	if blockID == "" {
		send(scraper.Error(scraper.ParseError(s.natsBase, errors.New("no set_list block on the home page"))))
		return
	}

	if !scraper.Pace(ctx, opts.Delay) {
		return
	}
	servers := map[string]string{}
	var sv natsServers
	if err := s.natsGet(ctx, "/content/servers", &sv); err != nil {
		if ctx.Err() != nil {
			return
		}
		if !send(scraper.Error(scraper.NonFatal(fmt.Errorf("content servers, thumbnails left out: %w", err)))) {
			return
		}
	}
	for _, x := range sv.Servers {
		servers[x.ID] = strings.TrimRight(x.Settings.URL, "/")
	}

	if !scraper.Pace(ctx, opts.Delay) {
		return
	}
	var sets natsSets
	if err := s.natsGet(ctx, "/content/sets?cms_block_id="+blockID+"&data_types=1&content_count=1", &sets); err != nil {
		send(scraper.Error(fmt.Errorf("sets: %w", err)))
		return
	}
	if len(sets.Sets) == 0 {
		send(scraper.Error(scraper.ParseError(s.natsBase, errors.New("the sets endpoint returned no scenes"))))
		return
	}
	total, _ := strconv.Atoi(strings.Trim(string(sets.TotalCount), `"`))
	total = max(total, len(sets.Sets))
	scraper.Debugf(1, "%s: %d sets in block %s", s.cfg.id, total, blockID)
	if !send(scraper.Progress(total)) {
		return
	}

	now := time.Now().UTC()
	known := 0
	for _, e := range sets.Sets {
		if e.ID == "" {
			continue
		}
		if opts.Known(s.cfg.id, natsIDPrefix+e.ID) {
			known++
			continue
		}
		scene := s.natsScene(e, studioURL, servers, now)
		if !send(scraper.Scene(scene)) {
			return
		}
		if e.Added != "" && scene.Date.IsZero() {
			if !send(scraper.Error(scraper.NonFatal(scraper.ParseError(scene.URL, fmt.Errorf("unreadable date %q", e.Added))))) {
				return
			}
		}
	}
	if total > len(sets.Sets) {
		send(scraper.Error(scraper.ParseError(s.natsBase, fmt.Errorf("the sets endpoint returned %d of %d scenes", len(sets.Sets), total))))
		return
	}
	if known > 0 {
		scraper.Debugf(1, "%s: skipped %d stored scenes", s.cfg.id, known)
		send(scraper.StoppedEarly())
	}
}

func (s *siteScraper) natsGet(ctx context.Context, path string, into any) error {
	base := "https://" + s.cfg.domain
	u := s.natsBase + path
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL: u,
		Headers: map[string]string{
			"Accept":             "application/json",
			"User-Agent":         httpx.UserAgentFirefox,
			"X-NATS-cms-area-id": s.cfg.cmsAreaID,
			"Referer":            base + "/",
			"Origin":             base,
		},
	})
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := httpx.ReadBody(resp.Body)
	if err != nil {
		return err
	}
	var st natsStatus
	if err := json.Unmarshal(body, &st); err != nil {
		return scraper.ParseError(u, err)
	}
	if !st.Success {
		return scraper.ParseError(u, fmt.Errorf("API refused the request: %q", st.Error))
	}
	if err := json.Unmarshal(body, into); err != nil {
		return scraper.ParseError(u, err)
	}
	return nil
}

func (s *siteScraper) natsScene(e natsSet, studioURL string, servers map[string]string, now time.Time) models.Scene {
	sc := models.Scene{
		ID:          natsIDPrefix + e.ID,
		SiteID:      s.cfg.id,
		StudioURL:   studioURL,
		Title:       strings.TrimSpace(html.UnescapeString(e.Name)),
		URL:         "https://" + s.cfg.domain + "/video/" + e.Slug,
		Description: stripHTML(e.Description),
		Studio:      s.cfg.studio,
		ScrapedAt:   now,
	}
	if d, err := time.Parse("2006-01-02", strings.TrimSpace(e.Added)); err == nil {
		sc.Date = d.UTC()
	}
	for _, dt := range e.DataTypes {
		for _, v := range dt.Values {
			name := strings.TrimSpace(html.UnescapeString(v.Name))
			switch {
			case name == "":
			case dt.Shortname == "models":
				sc.Performers = append(sc.Performers, name)
			case dt.Shortname == "category" || dt.Shortname == "tags":
				sc.Tags = append(sc.Tags, name)
			}
		}
	}
	var lengths struct {
		Total string `json:"total"`
	}
	if json.Unmarshal(e.Lengths, &lengths) == nil {
		sc.Duration, _ = strconv.Atoi(lengths.Total)
	}
	var preview struct {
		Thumb map[string][]natsFile `json:"thumb"`
	}
	if json.Unmarshal(e.Preview, &preview) == nil {
		sc.Thumbnail = largestThumb(preview.Thumb, servers)
	}
	return sc
}

// largestThumb picks from a map keyed by size ("700-467").
func largestThumb(thumbs map[string][]natsFile, servers map[string]string) string {
	best, bestArea := "", 0
	for size, files := range thumbs {
		w, h, _ := strings.Cut(size, "-")
		wi, _ := strconv.Atoi(w)
		hi, _ := strconv.Atoi(h)
		if wi*hi <= bestArea {
			continue
		}
		for _, f := range files {
			if servers[f.ServerID] == "" || f.URI == "" {
				continue
			}
			best, bestArea = servers[f.ServerID]+f.URI, wi*hi
			if f.Signature != "" {
				best += "?" + f.Signature
			}
			break
		}
	}
	return best
}
