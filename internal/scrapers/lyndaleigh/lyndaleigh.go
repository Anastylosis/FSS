// Package lyndaleigh scrapes lyndaleigh.com, a single-performer site on
// Joomla with the K2 component. See docs/scrapers.md.
package lyndaleigh

import (
	"context"
	"fmt"
	"html"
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
	siteID     = "lyndaleigh"
	studioName = "Lynda Leigh"
	performer  = "Lynda Leigh"

	// feedCap is the most items K2's JSON feed returns for one request; a
	// month that fills it may have been cut short.
	feedCap = 100
	// addedWindow is how far the hand-typed ADDED date may sit from K2's
	// created date before it is taken for a typo (a wrong year, mostly).
	addedWindow = 120 * 24 * time.Hour
)

// firstMonth is the month of the site's first K2 item; the walk ends there.
var firstMonth = time.Date(2014, time.November, 1, 0, 0, 0, 0, time.UTC)

var (
	matchRe = lazyre.New(`^https?://(?:www\.)?lyndaleigh\.com(?:/|$)`)

	commentRe = lazyre.New(`(?s)<!--.*?-->`)
	// Close tags are matched loosely: one entry opens <strong> and closes
	// </h5>, its </strong> lost inside a comment.
	titleRe    = lazyre.New(`(?s)<(?:strong|h2|h5)\b[^>]*>(.*?)</(?:strong|h[1-6])>`)
	badgeRe    = lazyre.New(`<span[^>]*class="uk-badge"[^>]*>([^<]+)</span>`)
	imgRe      = lazyre.New(`<img\b[^>]*\bsrc="([^"]+)"`)
	headingRe  = lazyre.New(`(?s)<h[1-6]\b[^>]*>.*?</h[1-6]>`)
	anchorRe   = lazyre.New(`(?s)<a\b[^>]*>.*?</a>`)
	tagStripRe = lazyre.New(`<[^>]+>`)
	durationRe = lazyre.New(`DURATION:\s*(?:(\d+)\s*h\w*\s*)?(\d+)\s*m\w*\s*(\d+)\s*s`)
	addedRe    = lazyre.New(`ADDED:\s*(\d{1,2})\s*-\s*([A-Za-z]+|\d{1,2})\s*-\s*(\d{2})\b`)
)

var months = map[string]time.Month{
	"JAN": time.January, "FEB": time.February, "MAR": time.March, "APR": time.April,
	"MAY": time.May, "JUN": time.June, "JUL": time.July, "AUG": time.August,
	"SEP": time.September, "OCT": time.October, "NOV": time.November, "DEC": time.December,
}

// Scraper implements scraper.StudioScraper for lyndaleigh.com.
type Scraper struct {
	client *http.Client
	base   string
	now    func() time.Time
}

// New builds the Lynda Leigh scraper.
func New() *Scraper {
	return &Scraper{client: httpx.NewClient(30 * time.Second), base: "https://lyndaleigh.com", now: time.Now}
}

func init() { scraper.Register(New()) }

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"lyndaleigh.com",
		"lyndaleigh.com/tour",
	}
}

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, opts, out) })
	return out, nil
}

type feed struct {
	Items *[]feedItem `json:"items"`
}

type feedItem struct {
	ID        string `json:"id"`
	Link      string `json:"link"`
	Introtext string `json:"introtext"`
	Created   string `json:"created"`
}

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	now := s.now().UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	scraper.Debugf(1, "%s: walking the monthly feed from %s back to %s", siteID, start.Format("2006-01"), firstMonth.Format("2006-01"))

	videos := 0
	var untitled []error
	// A stored scene ends the walk one month later than Paginate would: an
	// item is filed under its created month but may go live days after, once
	// the next month already holds stored scenes. See docs/scrapers.md.
	lastPage, finished := 0, false
	scraper.Paginate(ctx, opts, siteID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		month := start.AddDate(0, -(page - 1), 0)
		done := !month.After(firstMonth)
		feedURL := s.monthURL(month)
		items, err := s.fetchMonth(ctx, feedURL)
		if err != nil {
			return scraper.PageResult{}, err
		}
		var scenes []models.Scene
		var dateErrs map[string]error
		for _, it := range items {
			v, ok := parseItem(it.Introtext)
			if !ok {
				continue
			}
			videos++
			if opts.Known(siteID, it.ID) {
				if lastPage == 0 {
					lastPage = page + 1
				}
				continue
			}
			sceneURL := s.base + it.Link
			if v.title == "" {
				untitled = append(untitled, scraper.ParseError(sceneURL, fmt.Errorf("video entry without a title")))
				continue
			}
			sc := s.toScene(it, v, studioURL, now)
			if sc.Date.IsZero() {
				if dateErrs == nil {
					dateErrs = map[string]error{}
				}
				dateErrs[sc.ID] = scraper.NonFatal(scraper.ParseError(sceneURL, fmt.Errorf("unreadable date (added %q, created %q)", v.added, it.Created)))
			}
			scenes = append(scenes, sc)
		}
		if done && videos == 0 {
			return scraper.PageResult{}, scraper.ParseError(feedURL, fmt.Errorf("no video entries in the whole feed"))
		}
		if lastPage != 0 && page >= lastPage {
			scraper.Debugf(1, "%s: read one month past the first stored scene, stopping", siteID)
			done = true
		}
		finished = done
		return scraper.PageResult{Scenes: scenes, DetailErrors: dateErrs, Continue: true, Done: done}, nil
	})
	if finished && lastPage != 0 && ctx.Err() == nil {
		select {
		case out <- scraper.StoppedEarly():
		case <-ctx.Done():
			return
		}
	}
	for _, err := range untitled {
		select {
		case out <- scraper.Error(err):
		case <-ctx.Done():
			return
		}
	}
}

func (s *Scraper) monthURL(month time.Time) string {
	return fmt.Sprintf("%s/tour/index.php?option=com_k2&view=itemlist&format=json&task=date&year=%d&month=%d",
		s.base, month.Year(), int(month.Month()))
}

func (s *Scraper) fetchMonth(ctx context.Context, feedURL string) ([]feedItem, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     feedURL,
		Headers: httpx.XHRHeaders(httpx.UserAgentFirefox, s.base),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var f feed
	if err := httpx.DecodeJSON(resp.Body, &f); err != nil {
		return nil, scraper.ParseError(feedURL, err)
	}
	if f.Items == nil {
		return nil, scraper.ParseError(feedURL, fmt.Errorf("response has no items list"))
	}
	if len(*f.Items) >= feedCap {
		return nil, scraper.ParseError(feedURL, fmt.Errorf("month returned %d items, the feed's limit, so some may be missing", len(*f.Items)))
	}
	return *f.Items, nil
}

type video struct {
	title       string
	duration    int
	added       string
	addedDate   time.Time
	tags        []string
	description string
	poster      string
}

// parseItem reads one item's introtext, the hand-written HTML the site shows
// on its tour. ok is false for anything but a video update.
func parseItem(introtext string) (video, bool) {
	h := commentRe.ReplaceAllString(introtext, "")
	text := cleanText(h)
	if !strings.Contains(text, "DURATION:") {
		return video{}, false
	}
	var v video
	for _, m := range titleRe.FindAllStringSubmatch(h, -1) {
		if t := cleanText(m[1]); t != "" {
			v.title = t
			break
		}
	}
	if m := durationRe.FindStringSubmatch(text); m != nil {
		hrs, _ := strconv.Atoi(m[1])
		mins, _ := strconv.Atoi(m[2])
		secs, _ := strconv.Atoi(m[3])
		v.duration = hrs*3600 + mins*60 + secs
	}
	if m := addedRe.FindStringSubmatch(text); m != nil {
		v.added = m[0]
		v.addedDate = parseAdded(m[1], m[2], m[3])
	}
	for _, m := range badgeRe.FindAllStringSubmatch(h, -1) {
		if t := cleanText(m[1]); t != "" {
			v.tags = append(v.tags, t)
		}
	}
	for _, m := range imgRe.FindAllStringSubmatch(h, -1) {
		src := html.UnescapeString(m[1])
		if !strings.Contains(src, "artwork/") && !strings.HasSuffix(strings.ToLower(src), ".gif") {
			v.poster = src
			break
		}
	}
	v.description = description(h)
	return v, true
}

// description reads the synopsis: in the INFO modal on newer entries, and
// under the ADDED line in the caption on older ones.
func description(h string) string {
	if i := strings.Index(h, "uk-modal-dialog"); i >= 0 {
		seg := h[i:]
		if j := strings.IndexByte(seg, '>'); j >= 0 {
			seg = seg[j+1:]
		}
		seg = anchorRe.ReplaceAllString(headingRe.ReplaceAllString(seg, ""), "")
		if d := cleanText(seg); d != "" {
			return d
		}
	}
	i := strings.Index(h, "ADDED:")
	if i < 0 {
		return ""
	}
	seg := h[i:]
	if j := strings.Index(seg, "uk-overlay-area"); j >= 0 {
		if k := strings.LastIndexByte(seg[:j], '<'); k >= 0 {
			j = k
		}
		seg = seg[:j]
	}
	p := strings.Index(seg, "<p")
	if p < 0 {
		return ""
	}
	return cleanText(seg[p:])
}

// parseAdded reads the ADDED date: DD-MON-YY since 2015, DD-MM-YY before.
// Months are matched on their first three letters (JUNE, JULY).
func parseAdded(day, month, year string) time.Time {
	d, _ := strconv.Atoi(day)
	y, _ := strconv.Atoi(year)
	var mo time.Month
	if n, err := strconv.Atoi(month); err == nil {
		mo = time.Month(n)
	} else if len(month) >= 3 {
		mo = months[strings.ToUpper(month[:3])]
	}
	if mo < time.January || mo > time.December || d < 1 {
		return time.Time{}
	}
	t := time.Date(2000+y, mo, d, 0, 0, 0, 0, time.UTC)
	if t.Day() != d || t.Month() != mo {
		return time.Time{}
	}
	return t
}

// sceneDate prefers the ADDED date the site shows, unless it is so far from
// K2's created date that it must be a typo.
func sceneDate(added time.Time, created string) time.Time {
	var c time.Time
	if len(created) >= 10 {
		if t, err := time.Parse("2006-01-02", created[:10]); err == nil {
			c = t
		}
	}
	switch {
	case added.IsZero():
		return c
	case c.IsZero():
		return added
	}
	diff := added.Sub(c)
	if diff < 0 {
		diff = -diff
	}
	if diff > addedWindow {
		return c
	}
	return added
}

func (s *Scraper) toScene(it feedItem, v video, studioURL string, now time.Time) models.Scene {
	sc := models.Scene{
		ID:          it.ID,
		SiteID:      siteID,
		StudioURL:   studioURL,
		Studio:      studioName,
		Title:       v.title,
		URL:         s.base + it.Link,
		Date:        sceneDate(v.addedDate, it.Created),
		Duration:    v.duration,
		Description: v.description,
		Tags:        v.tags,
		Performers:  []string{performer},
		ScrapedAt:   now,
	}
	if v.poster != "" {
		if base, err := url.Parse(s.base + "/tour/"); err == nil {
			if ref, err := url.Parse(v.poster); err == nil {
				sc.Thumbnail = base.ResolveReference(ref).String()
			}
		}
	}
	return sc
}

func cleanText(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(tagStripRe.ReplaceAllString(s, " "))), " ")
}
