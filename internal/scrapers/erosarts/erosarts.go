package erosarts

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

type SiteConfig struct {
	ID       string
	SiteBase string
	SiteName string
	Patterns []string
	MatchRe  *regexp.Regexp
}

type Scraper struct {
	cfg    SiteConfig
	client *http.Client
}

func New(cfg SiteConfig) *Scraper {
	c := httpx.NewClient(30 * time.Second)
	c.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &Scraper{cfg: cfg, client: c}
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

func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	defer close(out)

	baseURL := buildBaseURL(s.cfg.SiteBase, studioURL)
	scraper.Debugf(1, "%s: listing base %s", s.cfg.ID, baseURL)

	now := time.Now().UTC()
	scraper.Paginate(ctx, opts, s.cfg.ID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		body, err := s.fetchPage(ctx, baseURL, page)
		if err != nil {
			return scraper.PageResult{}, err
		}

		p := parseListingPage(body, s.cfg.SiteBase)
		cards := p.cards
		pageURL := pageURL(baseURL, page)
		if len(cards) == 0 {
			if ageCheckRe.Match(body) {
				return scraper.PageResult{}, errAgeCheck
			}
			if len(p.noID) == 0 && (p.blocks > 0 || page > 1 || !resultsRe.Match(body)) {
				return scraper.PageResult{}, scraper.ParseError(pageURL, fmt.Errorf("no readable videos (%d cards)", p.blocks))
			}
		}
		if len(p.noID) > 0 {
			err := scraper.ParseError(pageURL, fmt.Errorf("%d videos skipped, the site shows no ID for them: %s",
				len(p.noID), strings.Join(p.noID, "; ")))
			select {
			case out <- scraper.Error(err):
			case <-ctx.Done():
				return scraper.PageResult{}, ctx.Err()
			}
		}

		scenes := make([]models.Scene, len(cards))
		for i, c := range cards {
			scenes[i] = c.toScene(s.cfg, studioURL, now)
		}
		return scraper.PageResult{
			Scenes:       scenes,
			Total:        p.total,
			Done:         !p.more(page),
			Continue:     len(p.noID) > 0,
			ExpectScenes: !strings.Contains(baseURL, "?"),
		}, nil
	})
}

func buildBaseURL(siteBase, studioURL string) string {
	u, err := url.Parse(studioURL)
	if err != nil || u.RawQuery == "" {
		return siteBase + "/tour.php"
	}
	q := u.Query()
	q.Del("p")
	base := siteBase + "/tour.php"
	if encoded := q.Encode(); encoded != "" {
		base += "?" + encoded
	}
	return base
}

func pageURL(baseURL string, page int) string {
	sep := "?"
	if strings.Contains(baseURL, "?") {
		sep = "&"
	}
	return baseURL + sep + "p=" + strconv.Itoa(page)
}

// errAgeCheck: in some regions the site demands an ID check (iDenfy) before
// it shows any listing.
var errAgeCheck = errors.New("the site withholds its listing behind an ID-based age verification in this region")

func (s *Scraper) fetchPage(ctx context.Context, baseURL string, page int) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL: pageURL(baseURL, page),
		Headers: map[string]string{
			"User-Agent": httpx.UserAgentFirefox,
			"Cookie":     "free_adult=dark_mode",
		},
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

type listingCard struct {
	id          string
	url         string
	title       string
	description string
	thumbnail   string
	date        time.Time
	performers  []string
	tags        []string
	duration    int
}

func (c listingCard) toScene(cfg SiteConfig, studioURL string, now time.Time) models.Scene {
	return models.Scene{
		ID:          c.id,
		SiteID:      cfg.ID,
		StudioURL:   studioURL,
		Title:       c.title,
		Description: c.description,
		URL:         c.url,
		Thumbnail:   c.thumbnail,
		Date:        c.date,
		Duration:    c.duration,
		Performers:  c.performers,
		Tags:        c.tags,
		Studio:      cfg.SiteName,
		ScrapedAt:   now,
	}
}

var (
	cardBlockRe = lazyre.New(`(?s)<div class="curvy">\s*<span id="ctl">.*?</table>\s*</div>`)
	videoURLRe  = lazyre.New(`<a href="/videos/(\d+)/">`)
	// Cards no longer link their video page; the gallery link carries its ID.
	galleryRe  = lazyre.New(`<a href="/clip_galleries/[^"/]*/(\d+)"`)
	lastPageRe = lazyre.New(`<option value="(\d+)"[^>]*>\d+</option>\s*</select>`)
	nextRe     = lazyre.New(`>Next Page</a>`)
	resultsRe  = lazyre.New(`Video\(s\) Found`)
	ageCheckRe = lazyre.New(`id="ageVerify"`)
	thumbRe    = lazyre.New(`<img src="(/cover_images/[^"]+)" class="photo"`)
	titleRe    = lazyre.New(`<div class="title">([^<]+)</div>`)
	descRe     = lazyre.New(`(?s)<p>(.*?)(?:&nbsp;)?<a href="/(?:videos/\d+/|index\.php)">more</a></p>`)
	dateRe     = lazyre.New(`Date Added:\s*(\d{2}/\d{2}/\d{4})`)
	starringRe = lazyre.New(`(?s)Starring:\s*(.*?)<br>`)
	perfLinkRe = lazyre.New(`>([^<]+)</a>`)
	durationRe = lazyre.New(`Running Time:\s*(\d+)\s+mins`)
	keywordsRe = lazyre.New(`(?s)<div class="keywords">\s*(.*?)</div>`)
	kwLinkRe   = lazyre.New(`>([^<]+)</a>`)
	totalRe    = lazyre.New(`(\d+)\s+Video\(s\) Found`)
)

type listing struct {
	cards    []listingCard
	blocks   int
	noID     []string // titles of cards without a gallery link, so without an ID
	total    int
	lastPage int
	next     bool
}

func (l listing) more(page int) bool { return l.next || page < l.lastPage }

func parseListingPage(body []byte, base string) listing {
	l := listing{next: nextRe.Match(body)}
	if m := lastPageRe.FindSubmatch(body); m != nil {
		l.lastPage, _ = strconv.Atoi(string(m[1]))
	}
	if m := totalRe.FindSubmatch(body); m != nil {
		l.total, _ = strconv.Atoi(string(m[1]))
	}

	blocks := cardBlockRe.FindAll(body, -1)
	l.blocks = len(blocks)
	if l.total == 0 {
		l.total = l.lastPage * l.blocks
	}

	for _, block := range blocks {
		c := listingCard{}

		if m := videoURLRe.FindSubmatch(block); m != nil {
			c.id = string(m[1])
		} else if m := galleryRe.FindSubmatch(block); m != nil {
			c.id = string(m[1])
		}
		c.url = base + "/videos/" + c.id + "/"

		if m := thumbRe.FindSubmatch(block); m != nil {
			c.thumbnail = base + string(m[1])
		}

		if m := titleRe.FindSubmatch(block); m != nil {
			t := string(m[1])
			if !strings.Contains(t, "Video(s) Found") {
				c.title = html.UnescapeString(strings.TrimSpace(t))
			}
		}
		if c.title == "" {
			for _, tm := range titleRe.FindAllSubmatch(block, -1) {
				t := string(tm[1])
				if !strings.Contains(t, "Video(s) Found") {
					c.title = html.UnescapeString(strings.TrimSpace(t))
					break
				}
			}
		}

		if c.id == "" {
			if c.title != "" {
				l.noID = append(l.noID, c.title)
			}
			continue
		}

		if m := descRe.FindSubmatch(block); m != nil {
			c.description = html.UnescapeString(strings.TrimSpace(string(m[1])))
		}

		if m := dateRe.FindSubmatch(block); m != nil {
			if t, err := time.Parse("01/02/2006", string(m[1])); err == nil {
				c.date = t.UTC()
			}
		}

		if m := starringRe.FindSubmatch(block); m != nil {
			for _, pm := range perfLinkRe.FindAllSubmatch(m[1], -1) {
				name := strings.TrimSpace(html.UnescapeString(string(pm[1])))
				if name != "" {
					c.performers = append(c.performers, name)
				}
			}
		}

		if m := durationRe.FindSubmatch(block); m != nil {
			mins, _ := strconv.Atoi(string(m[1]))
			c.duration = mins * 60
		}

		if m := keywordsRe.FindSubmatch(block); m != nil {
			for _, km := range kwLinkRe.FindAllSubmatch(m[1], -1) {
				tag := strings.TrimSpace(html.UnescapeString(html.UnescapeString(string(km[1]))))
				if tag != "" {
					c.tags = append(c.tags, tag)
				}
			}
		}

		l.cards = append(l.cards, c)
	}

	return l
}
