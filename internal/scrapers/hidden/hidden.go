// Package hidden scrapes creator stores on Hidden (hidden.com). The Next.js
// front end reads a public JSON API under /api: the profile lookup gives the
// creator's ID, and the creator's feed filtered to store posts is the clip
// catalogue, with everything a scene needs, so there is no detail request.
package hidden

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	siteID      = "hidden"
	defaultBase = "https://hidden.com"
	// The site's own Store tab asks for 100 a page.
	defaultPageSize = 100
	maxTitleLen     = 80
)

type Scraper struct {
	Client   *http.Client
	base     string
	pageSize int
}

func New() *Scraper {
	return &Scraper{
		Client:   httpx.NewClient(30 * time.Second),
		base:     defaultBase,
		pageSize: defaultPageSize,
	}
}

var (
	_ scraper.StudioScraper          = (*Scraper)(nil)
	_ scraper.StudioURLCanonicalizer = (*Scraper)(nil)
)

func init() { scraper.Register(New()) }

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"hidden.com/{username}",
		"hidden.com/profile/{username}",
	}
}

var profileRe = lazyre.New(`^https?://(?:www\.)?hidden\.com/(?:profile/)?([A-Za-z0-9_](?:[A-Za-z0-9_.-]*[A-Za-z0-9_])?)/?(?:[?#].*)?$`)

// reservedPaths are the site's own top-level pages (its Next.js build
// manifest and static folders), which share the bare-username namespace.
var reservedPaths = map[string]bool{
	"affiliate-program": true, "api": true, "auth": true, "calendar": true,
	"complaints-policy": true, "content-removal-policy": true, "cookies-policy": true,
	"creator-rewards": true, "day-schedule": true, "dev": true, "dmca": true,
	"email-verification-expired": true, "explore": true, "flags": true, "fonts": true,
	"go": true, "help-support": true, "icons": true, "images": true, "ingest": true,
	"leaderboards": true, "lists": true, "messages": true, "model": true,
	"notification": true, "payment": true, "preview": true, "privacy-policy": true,
	"profile": true, "ref": true, "ref2": true, "referral": true, "release-forms": true,
	"s2257": true, "schedule": true, "screenshots": true, "sfw": true, "splashs": true,
	"statements": true, "statistics": true, "u": true, "user": true, "vault": true,
	"_next": true, "_error": true, "_version": true, "_app": true,
}

func username(u string) (string, bool) {
	m := profileRe.FindStringSubmatch(u)
	if m == nil {
		return "", false
	}
	name := strings.ToLower(m[1])
	if reservedPaths[name] || strings.Contains(name, "..") || looksLikeFile(name) {
		return "", false
	}
	return name, true
}

func looksLikeFile(name string) bool {
	i := strings.LastIndexByte(name, '.')
	if i < 0 {
		return false
	}
	switch name[i+1:] {
	case "ico", "png", "svg", "json", "js", "txt", "xml", "html", "jpg", "jpeg", "webp", "css":
		return true
	}
	return false
}

func (s *Scraper) MatchesURL(u string) bool {
	_, ok := username(u)
	return ok
}

// PreferredStudioURL implements scraper.StudioURLCanonicalizer: usernames are
// case-insensitive, and /profile/{username} redirects to /{username}.
func (s *Scraper) PreferredStudioURL(studioURL string) string {
	name, ok := username(studioURL)
	if !ok {
		return ""
	}
	return defaultBase + "/" + name
}

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	name, ok := username(studioURL)
	if !ok {
		return nil, fmt.Errorf("%s: not a creator URL: %s", siteID, studioURL)
	}
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, name, opts, out) })
	return out, nil
}

func (s *Scraper) run(ctx context.Context, studioURL, name string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	if p := scraper.PacerFrom(ctx); p != nil && !p.Wait(ctx) {
		return
	}
	prof, err := s.profile(ctx, name)
	if err != nil {
		// Not an AbsentError: the missing thing is the whole catalogue.
		var se *httpx.StatusError
		if errors.As(err, &se) && se.StatusCode == http.StatusNotFound {
			err = fmt.Errorf("%s: no creator profile for %q (the page answers for any name): %w", siteID, name, err)
		} else {
			err = fmt.Errorf("%s: profile lookup for %q: %w", siteID, name, err)
		}
		sendErr(ctx, out, err)
		return
	}
	if prof.ID == "" {
		sendErr(ctx, out, scraper.ParseError(s.profileURL(name), fmt.Errorf("profile has no _id")))
		return
	}
	scraper.Debugf(1, "%s: creator %s (%s)", siteID, name, prof.ID)

	names := map[string]string{name: strings.TrimSpace(prof.Name)}
	now := time.Now().UTC()
	scraper.Paginate(ctx, opts, siteID, out, func(ctx context.Context, page int) (scraper.PageResult, error) {
		pageURL := s.listURL(prof.ID, page)
		var resp listResponse
		if err := s.getJSON(ctx, pageURL, &resp); err != nil {
			return scraper.PageResult{}, err
		}
		scenes := make([]models.Scene, 0, len(resp.Data))
		var detailErrs map[string]error
		for _, p := range resp.Data {
			// A filter the API stopped honouring would otherwise store someone
			// else's posts, or the creator's whole feed, as this store.
			if p.Performer.ID != prof.ID || p.ContentType != "store" {
				return scraper.PageResult{}, scraper.ParseError(pageURL,
					fmt.Errorf("post %s is %q by %s, want a store post by %s: listing filter ignored",
						p.ID, p.ContentType, p.Performer.ID, prof.ID))
			}
			if !p.hasVideo() {
				continue
			}
			if !opts.Known(siteID, p.ID) {
				if !s.resolveNames(ctx, opts, names, p.MentionedUsernames) {
					return scraper.PageResult{}, ctx.Err()
				}
			}
			sc := s.toScene(studioURL, name, p, names, now)
			scenes = append(scenes, sc)
			if p.CreatedAt != "" && sc.Date.IsZero() {
				if detailErrs == nil {
					detailErrs = map[string]error{}
				}
				detailErrs[sc.ID] = scraper.NonFatal(scraper.ParseError(sc.URL, fmt.Errorf("unreadable date %q", p.CreatedAt)))
			}
		}
		return scraper.PageResult{
			Scenes:       scenes,
			Total:        resp.Count,
			Done:         len(resp.Data) < s.pageSize || page*s.pageSize >= resp.Count,
			DetailErrors: detailErrs,
		}, nil
	})
}

// resolveNames looks up the display name of each co-performer not yet seen,
// one pacer slot per lookup. A failed lookup credits the username instead.
func (s *Scraper) resolveNames(ctx context.Context, opts scraper.ListOpts, names map[string]string, usernames []string) bool {
	for _, u := range usernames {
		u = strings.ToLower(strings.TrimSpace(u))
		if u == "" {
			continue
		}
		if _, ok := names[u]; ok {
			continue
		}
		if !scraper.Pace(ctx, opts.Delay) {
			return false
		}
		prof, err := s.profile(ctx, u)
		if err != nil {
			if ctx.Err() != nil {
				return false
			}
			scraper.Debugf(1, "%s: co-performer %s: %v", siteID, u, err)
			names[u] = ""
			continue
		}
		names[u] = strings.TrimSpace(prof.Name)
	}
	return true
}

func (s *Scraper) profileURL(name string) string {
	return s.base + "/api/performers/" + url.PathEscape(name)
}

func (s *Scraper) listURL(performerID string, page int) string {
	q := url.Values{}
	q.Set("contentType", "store")
	q.Set("limit", strconv.Itoa(s.pageSize))
	q.Set("pageNo", strconv.Itoa(page))
	q.Set("subFilter", "newest")
	return s.base + "/api/feed/performer/" + url.PathEscape(performerID) + "?" + q.Encode()
}

func (s *Scraper) getJSON(ctx context.Context, u string, v any) error {
	return httpx.DoJSON(ctx, s.Client, httpx.Request{URL: u, Headers: httpx.XHRHeaders(httpx.UserAgentFirefox, s.base)}, v)
}

func (s *Scraper) profile(ctx context.Context, name string) (profile, error) {
	var r struct {
		Data profile `json:"data"`
	}
	err := s.getJSON(ctx, s.profileURL(name), &r)
	return r.Data, err
}

func sendErr(ctx context.Context, out chan<- scraper.SceneResult, err error) {
	select {
	case out <- scraper.Error(err):
	case <-ctx.Done():
	}
}

type profile struct {
	ID       string `json:"_id"`
	Name     string `json:"name"`
	Username string `json:"username"`
}

type listResponse struct {
	Data  []post `json:"data"`
	Count int    `json:"count"`
}

type post struct {
	ID                 string   `json:"_id"`
	CreatedAt          string   `json:"createdAt"`
	Text               string   `json:"text"`
	ContentType        string   `json:"contentType"`
	Price              float64  `json:"price"`
	Tags               []string `json:"tags"`
	Category           []string `json:"category"`
	TotalLike          int      `json:"totalLike"`
	TotalComment       int      `json:"totalComment"`
	MentionedUsernames []string `json:"mentionedUsernames"`
	Files              []file   `json:"files"`
	Performer          struct {
		ID       string `json:"_id"`
		Name     string `json:"name"`
		Username string `json:"username"`
	} `json:"performer"`
}

type file struct {
	Type       string   `json:"type"`
	Duration   float64  `json:"duration"`
	Thumbnails []string `json:"thumbnails"`
}

func (p post) hasVideo() bool {
	for _, f := range p.Files {
		if f.Type == "feed-video" {
			return true
		}
	}
	return false
}

func (s *Scraper) toScene(studioURL, name string, p post, names map[string]string, now time.Time) models.Scene {
	desc := strings.TrimSpace(p.Text)
	sc := models.Scene{
		ID:          p.ID,
		SiteID:      siteID,
		StudioURL:   studioURL,
		Title:       titleFromCaption(desc, p.ID),
		URL:         defaultBase + "/" + name + "/" + url.PathEscape(p.ID),
		Description: desc,
		Studio:      names[name],
		Tags:        cleanList(p.Tags),
		Categories:  cleanList(p.Category),
		Likes:       p.TotalLike,
		Comments:    p.TotalComment,
		ScrapedAt:   now,
	}
	if sc.Studio == "" {
		sc.Studio = strings.TrimSpace(p.Performer.Name)
	}
	if sc.Studio != "" {
		sc.Performers = []string{sc.Studio}
	}
	for _, u := range p.MentionedUsernames {
		u = strings.ToLower(strings.TrimSpace(u))
		if u == "" || u == name {
			continue
		}
		credit := names[u]
		if credit == "" {
			credit = u
		}
		sc.Performers = appendUnique(sc.Performers, credit)
	}
	if t, err := time.Parse(time.RFC3339, p.CreatedAt); err == nil {
		sc.Date = t.UTC()
	}
	for _, f := range p.Files {
		if f.Type != "feed-video" {
			continue
		}
		// The teaser and the locked full video are both listed; the longest
		// is the scene.
		if d := int(f.Duration + 0.5); d > sc.Duration {
			sc.Duration = d
		}
		if sc.Thumbnail == "" && len(f.Thumbnails) > 0 {
			sc.Thumbnail = stripQuery(f.Thumbnails[0])
		}
	}
	if p.Price > 0 {
		sc.AddPrice(models.PriceSnapshot{Date: now, Regular: p.Price, Currency: "USD"})
	}
	return sc
}

// stripQuery drops the CDN's expiring token: the bare URL serves the same
// image and does not change on every run.
func stripQuery(u string) string {
	if i := strings.IndexByte(u, '?'); i >= 0 {
		return u[:i]
	}
	return u
}

func cleanList(in []string) []string {
	var out []string
	for _, t := range in {
		t = strings.TrimSpace(t)
		if t != "" {
			out = appendUnique(out, t)
		}
	}
	return out
}

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if strings.EqualFold(x, v) {
			return list
		}
	}
	return append(list, v)
}

// titleFromCaption makes a title from a store post's caption, which is all the
// site has: its first line, cut at the first sentence end, without emoji,
// clamped to maxTitleLen on a word boundary. An empty caption gives "Scene {id}".
func titleFromCaption(caption, id string) string {
	line := caption
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	line = cleanTitle(line)
	if line == "" {
		line = cleanTitle(caption)
	}
	if line == "" {
		return "Scene " + id
	}
	if i := sentenceEnd(line); i > 0 {
		line = line[:i]
	}
	if len(line) > maxTitleLen {
		cut := line[:maxTitleLen]
		for !utf8.ValidString(cut) {
			cut = cut[:len(cut)-1]
		}
		if sp := strings.LastIndexByte(cut, ' '); sp > maxTitleLen/2 {
			cut = cut[:sp]
		}
		line = strings.TrimSpace(cut) + "…"
	}
	return line
}

// sentenceEnd returns the length of the first sentence when it ends before
// the text does: '.', '!' or '?' followed by a space. An ellipsis does not end
// a sentence.
func sentenceEnd(s string) int {
	for i := 0; i+1 < len(s); i++ {
		c := s[i]
		if (c == '.' || c == '!' || c == '?') && s[i+1] == ' ' {
			if c == '.' && i > 0 && s[i-1] == '.' {
				continue
			}
			return i + 1
		}
	}
	return 0
}

func cleanTitle(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\u200d' || (r >= 0xfe00 && r <= 0xfe0f) || (r >= 0x1f3fb && r <= 0x1f3ff):
			continue
		case unicode.Is(unicode.So, r) || unicode.Is(unicode.Sk, r) || unicode.Is(unicode.Cs, r):
			continue
		case unicode.IsSpace(r):
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}
