package ftvutil

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

type SiteConfig struct {
	SiteID    string
	Domain    string
	Studio    string
	TitleSite string // e.g. "FTVGirls.com" or "FTVMilfs.com" in <title>
}

type Scraper struct {
	cfg     SiteConfig
	Client  *http.Client
	Base    string
	matchRe *regexp.Regexp
}

func New(cfg SiteConfig) *Scraper {
	return &Scraper{
		cfg:     cfg,
		Client:  httpx.NewClient(30 * time.Second),
		Base:    "https://" + cfg.Domain,
		matchRe: regexp.MustCompile(`^https?://(?:www\.)?` + regexp.QuoteMeta(cfg.Domain) + `(?:/|$)`),
	}
}

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string { return s.cfg.SiteID }
func (s *Scraper) MatchesURL(u string) bool {
	return s.matchRe.MatchString(u)
}
func (s *Scraper) Patterns() []string {
	return []string{
		s.cfg.Domain,
		s.cfg.Domain + "/updates.html",
	}
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.Run(ctx, studioURL, opts, out) })
	return out, nil
}

type ListingEntry struct {
	ID       string
	Name     string
	Date     time.Time
	Duration int
	Tags     []string
	Thumb    string
	Desc     string
}

var (
	containerRe = lazyre.New(`(?s)<div class="ModelContainer">(.*?)</div><!-- ModelContainer -->`)
	listNameRe  = lazyre.New(`class="ModelName"><h2>(.*?)</h2>`)
	listDateRe  = lazyre.New(`class="UpdateDate"><h3>(.*?)</h3>`)
	listDurRe   = lazyre.New(`(?s)class="VideoTime">.*?<h3>(\d+)\s*mins?</h3>`)
	listTagRe   = lazyre.New(`updatesCategories/\w+\.png"\s*title="([^"]*)"`)
	listBioRe   = lazyre.New(`(?s)class="Bio">\s*<p>(.*?)</p>`)
	// Two ID extraction strategies: from thumbnail filename or from link href.
	thumbIDRe = lazyre.New(`ModelPhotoWide"\s*src="([^"]*tour-(\d+)\.jpg)"`)
	hrefIDRe  = lazyre.New(`<a\s+href="/update/[^"]*?-(\d+)\.html"><img\s+class="ModelPhotoWide"\s*src="([^"]*)"`)
	thumbRe   = lazyre.New(`ModelPhotoWide"\s*src="([^"]*)"`)
)

func ParseDate(raw string) time.Time {
	raw = strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if t, err := time.Parse("Jan 2, 2006", raw); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

func ParseListingPage(body []byte) []ListingEntry {
	matches := containerRe.FindAllSubmatch(body, -1)
	entries := make([]ListingEntry, 0, len(matches))

	for _, m := range matches {
		block := string(m[1])
		var e ListingEntry

		if nm := listNameRe.FindStringSubmatch(block); nm != nil {
			e.Name = strings.TrimSpace(html.UnescapeString(nm[1]))
		}
		if dm := listDateRe.FindStringSubmatch(block); dm != nil {
			e.Date = ParseDate(dm[1])
		}
		if dur := listDurRe.FindStringSubmatch(block); dur != nil {
			mins, _ := strconv.Atoi(dur[1])
			e.Duration = mins * 60
		}
		for _, tm := range listTagRe.FindAllStringSubmatch(block, -1) {
			parts := strings.SplitN(tm[1], " - ", 2)
			tag := strings.TrimSpace(parts[0])
			if tag != "" {
				e.Tags = append(e.Tags, tag)
			}
		}
		if bio := listBioRe.FindStringSubmatch(block); bio != nil {
			e.Desc = strings.TrimSpace(html.UnescapeString(bio[1]))
		}

		// Try href-based ID extraction first (ftvgirls), then thumbnail-based (ftvmilfs).
		if hm := hrefIDRe.FindStringSubmatch(block); hm != nil {
			e.ID = hm[1]
			e.Thumb = hm[2]
		} else if th := thumbIDRe.FindStringSubmatch(block); th != nil {
			e.Thumb = th[1]
			e.ID = th[2]
		} else if th := thumbRe.FindStringSubmatch(block); th != nil {
			e.Thumb = th[1]
		}

		if e.ID == "" || e.Name == "" {
			continue
		}
		entries = append(entries, e)
	}
	return entries
}

type DetailData struct {
	Name   string
	Age    int
	Height string
	Figure string
	Date   time.Time
	Desc   string
	Thumb  string
}

var (
	dataTitleRe = lazyre.New(`data-title="[^"]*<span>([^<]*)</span>[^"]*Age:[^"]*<span>(\d+)</span>[^"]*Figure:[^"]*<span>([^<]*)</span>[^"]*Release date:[^"]*<span>([^<]*)</span>"`)
	detTitleRe  = lazyre.New(`<title>(.*?) on FTV\w+\.com Released (.*?)!`)
	detBioRe    = lazyre.New(`(?s)id="Bio">\s*<p>(.*?)</p>`)
	detThumbRe  = lazyre.New(`id="Magazine"\s*src="([^"]*)"`)
	detHeightRe = lazyre.New(`Height:</b>\s*([^<]+)`)
)

func ParseDetailPage(body []byte) DetailData {
	var d DetailData
	page := string(body)

	if m := dataTitleRe.FindStringSubmatch(page); m != nil {
		d.Name = strings.TrimSpace(m[1])
		d.Age, _ = strconv.Atoi(m[2])
		d.Figure = strings.TrimSpace(m[3])
		d.Date = ParseDate(m[4])
	} else if m := detTitleRe.FindStringSubmatch(page); m != nil {
		d.Name = strings.TrimSpace(m[1])
		d.Date = ParseDate(m[2])
	}

	if m := detHeightRe.FindStringSubmatch(page); m != nil {
		d.Height = strings.TrimSpace(html.UnescapeString(m[1]))
	}
	if m := detBioRe.FindStringSubmatch(page); m != nil {
		d.Desc = strings.TrimSpace(html.UnescapeString(m[1]))
	}
	if m := detThumbRe.FindStringSubmatch(page); m != nil {
		d.Thumb = m[1]
	}

	return d
}

// Run walks the listing's newest ID down to 1, fetching each update page. It
// does not close out; ListScenes launches it through scraper.Go.
func (s *Scraper) Run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	send := func(r scraper.SceneResult) bool {
		select {
		case out <- r:
			return true
		case <-ctx.Done():
			return false
		}
	}

	if !scraper.Pace(ctx, opts.Delay) {
		return
	}
	scraper.Debugf(1, "%s: fetching listing page", s.cfg.SiteID)
	body, err := s.FetchPage(ctx, s.Base+"/updates.html")
	if err != nil {
		send(scraper.Error(fmt.Errorf("listing: %w", err)))
		return
	}

	entries := ParseListingPage(body)
	if len(entries) == 0 {
		send(scraper.Error(fmt.Errorf("no scenes found on listing page")))
		return
	}

	enrichment := make(map[string]ListingEntry, len(entries))
	for _, e := range entries {
		enrichment[e.ID] = e
	}

	latestID, _ := strconv.Atoi(entries[0].ID)
	if latestID <= 0 {
		send(scraper.Error(fmt.Errorf("listing: unusable newest ID %q", entries[0].ID)))
		return
	}

	scraper.Debugf(1, "%s: %d total scenes", s.cfg.SiteID, latestID)
	if !send(scraper.Progress(latestID)) {
		return
	}

	workers := scraper.WorkerCount(opts, 4)
	work := make(chan int)
	var wg sync.WaitGroup
	scraper.Debugf(1, "%s: fetching %d detail pages with %d workers", s.cfg.SiteID, latestID, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for id := range work {
				scene, err := s.fetchScene(ctx, id, studioURL, enrichment, opts.Delay)
				if ctx.Err() != nil {
					return
				}
				res := scraper.Scene(scene)
				if err != nil {
					res = scraper.Error(err)
					if scene.ID != "" {
						res = scraper.SceneWithoutDetail(scene, err)
					}
				}
				if !send(res) {
					return
				}
			}
		}()
	}

	stopped := false
	// Newest first, so the first stored ID means every older one is stored.
	for id := latestID; id >= 1; id-- {
		if opts.Known(s.cfg.SiteID, strconv.Itoa(id)) {
			scraper.Debugf(1, "%s: hit known ID, stopping early", s.cfg.SiteID)
			stopped = true
			break
		}
		select {
		case work <- id:
			continue
		case <-ctx.Done():
		}
		break
	}
	close(work)
	wg.Wait()
	if stopped && ctx.Err() == nil {
		send(scraper.StoppedEarly())
	}
}

// fetchScene returns the finished scene, or on failure the error together with
// the scene the listing alone gives (zero if the ID is not in the listing).
func (s *Scraper) fetchScene(ctx context.Context, id int, studioURL string, enrichment map[string]ListingEntry, delay time.Duration) (scene models.Scene, err error) {
	defer func() {
		if r := recover(); r != nil {
			scene, err = models.Scene{}, fmt.Errorf("detail %d: scraper panicked: %v", id, r)
		}
	}()
	if !scraper.Pace(ctx, delay) {
		return models.Scene{}, ctx.Err()
	}

	idStr := strconv.Itoa(id)
	url := fmt.Sprintf("%s/update/x-%d.html", s.Base, id)

	scene = models.Scene{
		ID:        idStr,
		SiteID:    s.cfg.SiteID,
		StudioURL: studioURL,
		URL:       url,
		Studio:    s.cfg.Studio,
		ScrapedAt: time.Now().UTC(),
	}
	le, inListing := enrichment[idStr]
	if inListing {
		scene.Title = le.Name
		scene.Performers = []string{le.Name}
		scene.Date = le.Date
		scene.Description = le.Desc
		scene.Thumbnail = le.Thumb
		scene.Duration = le.Duration
		scene.Tags = le.Tags
	}
	// Without a listing entry there is nothing to keep, so no scene comes back.
	failed := func(err error) (models.Scene, error) {
		if !inListing {
			return models.Scene{}, err
		}
		return scene, err
	}

	body, err := s.FetchPage(ctx, url)
	if err != nil {
		return failed(fmt.Errorf("detail %d: %w", id, err))
	}

	detail := ParseDetailPage(body)
	if detail.Name == "" {
		return failed(fmt.Errorf("detail %d: empty page", id))
	}

	scene.Title = detail.Name
	scene.Performers = []string{detail.Name}
	scene.Date = detail.Date
	scene.Description = detail.Desc
	if detail.Thumb != "" {
		scene.Thumbnail = detail.Thumb
	}
	return scene, nil
}

func (s *Scraper) FetchPage(ctx context.Context, url string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.Client, httpx.Request{
		URL:     url,
		Headers: httpx.BrowserHeaders(httpx.UserAgentChrome),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}
