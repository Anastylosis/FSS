// Package petgirls scrapes the public front page of petgirls.com.
//
// The site has no scene pages, archive or dates: main.php shows a hand-picked
// window of about 30 scenes (the newest as a featured player, then video cards),
// so a run sees only what is on that page today.
package petgirls

import (
	"context"
	"html"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	siteID     = "petgirls"
	studioName = "Petgirls"
	// Without it the site answers 200 with an empty body and a Refresh header.
	cookieTest = "test_cookie=test"
)

var siteBase = "https://petgirls.com"

type Scraper struct {
	client *http.Client
}

func New() *Scraper { return &Scraper{client: httpx.NewClient(45 * time.Second)} }

var _ scraper.StudioScraper = (*Scraper)(nil)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"petgirls.com",
		"petgirls.com/main.php",
	}
}

var matchRe = lazyre.New(`^https?://(?:www\.)?petgirls\.com(?:/(?:main\.php)?)?(?:[?#].*)?$`)

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, _ scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, out) })
	return out, nil
}

func (s *Scraper) run(ctx context.Context, studioURL string, out chan<- scraper.SceneResult) {
	pageURL := siteBase + "/main.php"
	scraper.Debugf(1, "petgirls: fetching %s", pageURL)

	h := httpx.BrowserHeaders(httpx.UserAgentFirefox)
	h["Cookie"] = cookieTest
	resp, err := httpx.Do(ctx, s.client, httpx.Request{URL: pageURL, Headers: h})
	if err != nil {
		send(ctx, out, scraper.Error(err))
		return
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := httpx.ReadBody(resp.Body)
	if err != nil {
		send(ctx, out, scraper.Error(err))
		return
	}
	scenes := parsePage(body, studioURL, pageURL, time.Now().UTC())
	scraper.Debugf(1, "petgirls: %d scenes on the page", len(scenes))
	if len(scenes) == 0 {
		send(ctx, out, scraper.Error(scraper.ParseError(pageURL, errNoCards)))
		return
	}
	if !send(ctx, out, scraper.Progress(len(scenes))) {
		return
	}
	// Stored scenes are re-emitted: the response is already fetched, and the merge picks up field changes.
	for _, sc := range scenes {
		if !send(ctx, out, scraper.Scene(sc)) {
			return
		}
	}
}

func send(ctx context.Context, out chan<- scraper.SceneResult, r scraper.SceneResult) bool {
	select {
	case out <- r:
		return true
	case <-ctx.Done():
		return false
	}
}

type noCardsError struct{}

func (noCardsError) Error() string { return "no scene cards found" }

var errNoCards = noCardsError{}

var (
	commentRe = lazyre.New(`(?s)<!--.*?-->`)
	boxSplit  = lazyre.New(`<div class="box">`)
	featureRe = lazyre.New(`(?s)<span class="title">([^<|]*?)(?:&nbsp;)?&#124;(?:&nbsp;)?<a href="(previews/[^"]+)"[^>]*>[^<]*</a>\s*</span>\s*<hr[^>]*>(.*?)<div class="tag">(.*?)</div>`)
	posterRe  = lazyre.New(`<video[^>]*\sposter="([^"]+)"`)
	titleRe   = lazyre.New(`(?s)class="movietitle">(.*?)</span>`)
	imageRe   = lazyre.New(`(?i)<a href="([^"]*)"><img src="(promo/([^"/]+)\.(?:gif|jpe?g|png))"`)
	tagRe     = lazyre.New(`<span class="tag">([^<]*)</span>`)
	descRe    = lazyre.New(`(?is)<br\s*/?>(.*?)(?:</div>|<div|</section>|$)`)
	digitsRe  = lazyre.New(`(\d{3,})`)
	markupRe  = lazyre.New(`<[^>]+>`)
)

func parsePage(body []byte, studioURL, pageURL string, now time.Time) []models.Scene {
	page := commentRe.ReplaceAllString(string(body), "")
	var out []models.Scene
	seen := map[string]bool{}
	add := func(sc models.Scene) {
		if sc.ID == "" || sc.Title == "" || seen[sc.ID] {
			return
		}
		seen[sc.ID] = true
		sc.SiteID = siteID
		sc.StudioURL = studioURL
		sc.URL = pageURL
		sc.Studio = studioName
		sc.ScrapedAt = now
		out = append(out, sc)
	}

	if m := featureRe.FindStringSubmatch(page); m != nil {
		sc := models.Scene{
			ID:          sceneID(m[2]),
			Title:       cleanTitle(m[1]),
			Preview:     siteBase + "/" + m[2],
			Description: text(m[3]),
			Tags:        tags(m[4]),
		}
		if p := posterRe.FindStringSubmatch(page); p != nil && sceneID(p[1]) == sc.ID {
			sc.Thumbnail = siteBase + "/" + p[1]
		}
		sc.Performers = performers(sc.Title)
		add(sc)
	}

	for _, blk := range boxSplit.Split(page, -1)[1:] {
		t := titleRe.FindStringSubmatch(blk)
		img := imageRe.FindStringSubmatch(blk)
		if t == nil || img == nil {
			continue
		}
		sc := models.Scene{
			ID:        sceneID(img[3]),
			Title:     cleanTitle(t[1]),
			Thumbnail: siteBase + "/" + img[2],
			Tags:      tags(blk),
		}
		// Hall of Fame cards link to the join page instead of a trailer.
		if strings.HasPrefix(img[1], "previews/") && strings.HasSuffix(img[1], ".mp4") {
			sc.Preview = siteBase + "/" + img[1]
		}
		rest := blk[strings.Index(blk, t[0])+len(t[0]):]
		if i := strings.LastIndex(rest, `class="tag"`); i >= 0 {
			rest = rest[i:]
		}
		if d := descRe.FindStringSubmatch(rest); d != nil {
			sc.Description = text(d[1])
		}
		sc.Performers = performers(sc.Title)
		add(sc)
	}
	return out
}

// sceneID is the number the site files a scene's media under (promo/0613.jpg,
// previews/preview_0613.mp4), or the file's own stem when it has none.
func sceneID(file string) string {
	stem := strings.TrimSuffix(path.Base(file), path.Ext(file))
	if m := digitsRe.FindString(stem); m != "" {
		return m
	}
	return strings.TrimSuffix(stem, "-thumb")
}

func text(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(markupRe.ReplaceAllString(s, " "))), " ")
}

// cleanTitle title-cases the featured card's all-caps heading.
func cleanTitle(s string) string {
	t := text(s)
	if strings.IndexFunc(t, unicode.IsLower) >= 0 {
		return t
	}
	words := strings.Fields(strings.ToLower(t))
	for i, w := range words {
		r := []rune(w)
		r[0] = unicode.ToUpper(r[0])
		words[i] = string(r)
	}
	return strings.Join(words, " ")
}

// performers takes the name before " - " (or a bare "Pet <name>" title),
// dropping the "Pet " prefix; cards give first names only.
func performers(title string) []string {
	name, _, ok := strings.Cut(title, " - ")
	if !ok && !strings.HasPrefix(title, "Pet ") {
		return nil
	}
	name = strings.TrimSpace(strings.TrimPrefix(name, "Pet "))
	if name == "" {
		return nil
	}
	return []string{name}
}

func tags(blk string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range tagRe.FindAllStringSubmatch(blk, -1) {
		t := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(html.UnescapeString(m[1])), "#"))
		k := strings.ToLower(t)
		if t == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, t)
	}
	return out
}
