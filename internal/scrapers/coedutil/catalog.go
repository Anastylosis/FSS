package coedutil

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// The rebuilt tours are script-driven pages over one public JSON API,
// /cms-api.php ("cms.public-catalog.v1"). It lists every release with an ID,
// title, description and date, newest first; 48 is its largest page size.
const (
	catalogContract = "cms.public-catalog.v1"
	catalogPageSize = 48
	creditWorkers   = 2
	// The still endpoint wants 16 hex digits as a cache-buster and serves the
	// same image for any value.
	stillNonce = "0000000000000000"
)

type catalogPage struct {
	Contract string `json:"contract"`
	Site     struct {
		Key string `json:"key"`
	} `json:"site"`
	Catalog struct {
		Total int          `json:"total"`
		Sets  []catalogSet `json:"sets"`
	} `json:"catalog"`
	Pagination struct {
		Page     int  `json:"page"`
		NextPage *int `json:"next_page"`
	} `json:"pagination"`
}

type catalogSet struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Published   string `json:"published_at_utc"`
}

func (s *Scraper) runCatalog(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	now := time.Now().UTC()
	seen := make(map[string]bool)
	scraper.Paginate(ctx, opts, s.cfg.ID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		pageURL := fmt.Sprintf("%s/cms-api.php?limit=%d&page=%d", s.cfg.SiteBase, catalogPageSize, page)
		var resp catalogPage
		if err := s.getJSON(ctx, pageURL, &resp); err != nil {
			return scraper.PageResult{}, err
		}
		if resp.Contract != catalogContract || resp.Site.Key != s.cfg.ID {
			return scraper.PageResult{}, scraper.ParseError(pageURL, fmt.Errorf("unexpected catalogue %q for site %q", resp.Contract, resp.Site.Key))
		}
		if len(resp.Catalog.Sets) == 0 {
			return scraper.PageResult{}, scraper.ParseError(pageURL, errors.New("catalogue page has no releases"))
		}

		res := scraper.PageResult{
			Total: resp.Catalog.Total,
			Done:  resp.Pagination.NextPage == nil,
			// A release added mid-walk shifts the pages, so one can repeat.
			Continue:     true,
			DetailErrors: map[string]error{},
		}
		for _, set := range resp.Catalog.Sets {
			if set.ID == "" || seen[set.ID] {
				continue
			}
			seen[set.ID] = true
			sc, err := s.catalogScene(studioURL, set, now)
			if err != nil {
				res.DetailErrors[sc.ID] = scraper.NonFatal(scraper.ParseError(sc.URL, err))
			}
			res.Scenes = append(res.Scenes, sc)
		}
		if s.cfg.Credits {
			s.addCredits(ctx, res.Scenes, res.DetailErrors, opts)
		}
		return res, nil
	})
}

func (s *Scraper) catalogScene(studioURL string, set catalogSet, now time.Time) (models.Scene, error) {
	path := s.cfg.ScenePath
	if path == "" {
		path = "/catalog/"
	}
	sc := models.Scene{
		ID:          set.ID,
		SiteID:      s.cfg.ID,
		StudioURL:   studioURL,
		Title:       cleanText(set.Title),
		URL:         s.cfg.SiteBase + path + set.ID,
		Description: cleanText(set.Description),
		Thumbnail:   s.cfg.SiteBase + "/cms-still.php?id=" + url.QueryEscape(set.ID) + "&n=" + stillNonce,
		Studio:      s.cfg.Studio,
		ScrapedAt:   now,
	}
	t, err := time.Parse(time.RFC3339, set.Published)
	if err != nil {
		return sc, fmt.Errorf("unreadable date %q", set.Published)
	}
	// Releases are stamped at midnight US Mountain time; the site shows the day.
	sc.Date = t.UTC().Truncate(24 * time.Hour)
	return sc, nil
}

// addCredits fills in the cast, which has one small file per release. A 404
// means the release has no credits.
func (s *Scraper) addCredits(ctx context.Context, scenes []models.Scene, failed map[string]error, opts scraper.ListOpts) {
	var wg sync.WaitGroup
	var mu sync.Mutex
	sem := make(chan struct{}, scraper.WorkerCount(opts, creditWorkers))
	for i := range scenes {
		if opts.Known(s.cfg.ID, scenes[i].ID) {
			continue
		}
		wg.Add(1)
		go func(sc *models.Scene) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			if !scraper.Pace(ctx, opts.Delay) {
				return
			}
			var credits struct {
				Models []struct {
					Name string `json:"name"`
				} `json:"models"`
			}
			err := s.getJSON(ctx, s.cfg.SiteBase+"/performer-credits/"+url.PathEscape(sc.ID)+".json", &credits)
			var se *httpx.StatusError
			if errors.As(err, &se) && se.StatusCode == http.StatusNotFound {
				return
			}
			if err != nil {
				mu.Lock()
				failed[sc.ID] = fmt.Errorf("credits: %w", err)
				mu.Unlock()
				return
			}
			for _, m := range credits.Models {
				if name := strings.TrimSpace(m.Name); name != "" {
					sc.Performers = append(sc.Performers, name)
				}
			}
		}(&scenes[i])
	}
	wg.Wait()
}

func (s *Scraper) getJSON(ctx context.Context, u string, into any) error {
	err := httpx.DoJSON(ctx, s.Client, httpx.Request{
		URL:     u,
		Headers: httpx.XHRHeaders(httpx.UserAgentFirefox, s.cfg.SiteBase),
	}, into)
	var se *httpx.StatusError
	if err != nil && !errors.As(err, &se) && ctx.Err() == nil {
		return fmt.Errorf("%s: %w", u, err)
	}
	return err
}
