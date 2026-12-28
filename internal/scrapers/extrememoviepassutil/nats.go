package extrememoviepassutil

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// The network's old NATS tour, which only SmutButtXXX still runs. The card
// carries everything, so its /tour/trailers/ page is stored but not fetched.
// The scene ID is the first number of `set-target-{sceneID}-{random}`.
var (
	cardStartRe = lazyre.New(`<div class="modelfeature[^"]*"`)
	sceneIDRe   = lazyre.New(`id="set-target-(\d+)-\d+"`)
	cardLinkRe  = lazyre.New(`(?s)<h3><a href="([^"]+)"[^>]*>(.*?)</a></h3>`)
	// "2018-08-24  | 25:27" or "2017-08-20 | 78&nbsp;Photos, 32:37"
	cardMetaRe  = lazyre.New(`<p>\s*(\d{4}-\d{2}-\d{2})\s*\|([^<]*)`)
	clockRe     = lazyre.New(`(?:(\d+):)?(\d+):(\d{2})\s*$`)
	cardThumbRe = lazyre.New(`src0_1x="([^"]+)"`)
	cardModelRe = lazyre.New(`<a[^>]+href="[^"]*/tour/models/[^"]+"[^>]*>([^<]+)</a>`)
	maxPageRe   = lazyre.New(`/tour/categories/movies/(\d+)/latest/?`)
)

func (s *Scraper) parseCards(body []byte, studioURL string, now time.Time) ([]models.Scene, map[string]error) {
	page := string(body)
	starts := cardStartRe.FindAllStringIndex(page, -1)
	scenes := make([]models.Scene, 0, len(starts))
	seen := make(map[string]bool, len(starts))
	dateErrs := map[string]error{}
	for i, loc := range starts {
		end := len(page)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		block := page[loc[0]:end]

		id := sceneIDRe.FindStringSubmatch(block)
		link := cardLinkRe.FindStringSubmatch(block)
		if id == nil || link == nil || seen[id[1]] {
			continue
		}
		seen[id[1]] = true

		sc := models.Scene{
			ID:        id[1],
			SiteID:    s.cfg.ID,
			StudioURL: studioURL,
			Studio:    s.cfg.Studio,
			Title:     cleanText(link[2]),
			URL:       s.absolute(link[1]),
			ScrapedAt: now,
		}
		if m := cardThumbRe.FindStringSubmatch(block); m != nil {
			sc.Thumbnail = s.absolute(m[1])
		}
		if m := cardMetaRe.FindStringSubmatch(block); m != nil {
			d, err := time.Parse(time.DateOnly, m[1])
			if err != nil {
				dateErrs[sc.ID] = scraper.NonFatal(scraper.ParseError(sc.URL, fmt.Errorf("unreadable date %q", m[1])))
			}
			sc.Date = d
			if c := clockRe.FindStringSubmatch(m[2]); c != nil {
				hours, _ := strconv.Atoi(c[1])
				mins, _ := strconv.Atoi(c[2])
				secs, _ := strconv.Atoi(c[3])
				sc.Duration = hours*3600 + mins*60 + secs
			}
		}
		for _, m := range cardModelRe.FindAllStringSubmatch(block, -1) {
			sc.Performers = append(sc.Performers, cleanText(m[1]))
		}
		scenes = append(scenes, sc)
	}
	return scenes, dateErrs
}

func (s *Scraper) absolute(u string) string {
	if strings.HasPrefix(u, "/") {
		return s.cfg.SiteBase + u
	}
	return u
}

func estimateTotal(body []byte, perPage int) int {
	maxPage := 1
	for _, m := range maxPageRe.FindAllSubmatch(body, -1) {
		if n, _ := strconv.Atoi(string(m[1])); n > maxPage {
			maxPage = n
		}
	}
	return maxPage * perPage
}

func (s *Scraper) runNATS(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	now := time.Now().UTC()
	slug := modelSlug(studioURL)
	if slug != "" {
		scraper.Debugf(1, "%s: scraping model %s", s.cfg.ID, slug)
	} else {
		scraper.Debugf(1, "%s: scraping full catalog", s.cfg.ID)
	}
	scraper.Paginate(ctx, opts, s.cfg.ID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		pageURL := fmt.Sprintf("%s/tour/categories/movies/%d/latest/", s.cfg.SiteBase, page)
		if slug != "" {
			pageURL = fmt.Sprintf("%s/tour/models/%s.html", s.cfg.SiteBase, slug)
		}
		body, err := s.fetchPage(ctx, pageURL)
		if err != nil {
			return scraper.PageResult{}, err
		}
		scenes, dateErrs := s.parseCards(body, studioURL, now)
		if len(scenes) == 0 && page == 1 {
			return scraper.PageResult{}, scraper.ParseError(pageURL, fmt.Errorf("no scene cards"))
		}
		if slug != "" {
			return scraper.PageResult{Scenes: scenes, Total: len(scenes), Done: true, DetailErrors: dateErrs}, nil
		}
		return scraper.PageResult{Scenes: scenes, Total: estimateTotal(body, len(scenes)), DetailErrors: dateErrs}, nil
	})
}
