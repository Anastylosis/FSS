// Package aromaplanning scrapes aroma-p.com, the Japanese fetish AV label's
// own catalogue. See docs/scrapers.md.
package aromaplanning

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	siteID     = "aromaplanning"
	studioName = "Aroma Planning"
	// catalogPath is the CSV every page of the site renders itself from.
	catalogPath = "/read-csv-all.php"
)

var (
	matchRe     = lazyre.New(`^https?://(?:www\.)?aroma-p\.com(?:/|$)`)
	oldFilterRe = lazyre.New(`^/works/list/(label|genre)/(\d+)(?:/|$)`)
	oldDateRe   = lazyre.New(`^/works/list/date/(\d{8})(?:/|$)`)
	listSplitRe = lazyre.New(`[,、\s]+`)
)

// Scraper implements scraper.StudioScraper for aroma-p.com.
type Scraper struct {
	client *http.Client
	base   string
}

// New builds the Aroma Planning scraper.
func New() *Scraper {
	return &Scraper{client: httpx.NewClient(45 * time.Second), base: "https://www.aroma-p.com"}
}

func init() { scraper.Register(New()) }

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ID() string { return siteID }

func (s *Scraper) Patterns() []string {
	return []string{
		"aroma-p.com",
		"aroma-p.com/result?label={name}",
		"aroma-p.com/result?genre={name}",
		"aroma-p.com/result?series={name}",
		"aroma-p.com/result?actress={name}",
		"aroma-p.com/result?release={date}",
		"aroma-p.com/works/list/label/{id}/",
		"aroma-p.com/works/list/genre/{id}/",
		"aroma-p.com/works/list/date/{YYYYMMDD}/",
	}
}

func (s *Scraper) MatchesURL(u string) bool { return matchRe.MatchString(u) }

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	f, err := resolveFilter(studioURL)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", siteID, err)
	}
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() { s.run(ctx, studioURL, f, opts, out) })
	return out, nil
}

// filter is what a URL selects; the zero value is the whole catalogue.
type filter struct {
	field string // CSV column
	value string
}

func resolveFilter(studioURL string) (filter, error) {
	u, err := url.Parse(studioURL)
	if err != nil {
		return filter{}, err
	}
	if m := oldDateRe.FindStringSubmatch(u.Path); m != nil {
		d, err := time.Parse("20060102", m[1])
		if err != nil {
			return filter{}, err
		}
		return filter{"release", d.Format("2006/1/2")}, nil
	}
	if m := oldFilterRe.FindStringSubmatch(u.Path); m != nil {
		names := oldLabels
		if m[1] == "genre" {
			names = oldGenres
		}
		id, _ := strconv.Atoi(m[2])
		if name := names[id]; name != "" {
			return filter{m[1], name}, nil
		}
		return filter{}, fmt.Errorf("the site no longer numbers its %ss and %s is not a known old ID; use %s instead",
			m[1], m[2], "https://www.aroma-p.com/result?"+m[1]+"={name}")
	}
	if p := strings.TrimSuffix(u.Path, "/"); p == "/result" || p == "/result.html" {
		q := u.Query()
		for _, field := range []string{"label", "genre", "series", "actress", "release"} {
			if v := strings.TrimSpace(q.Get(field)); v != "" {
				return filter{field, v}, nil
			}
		}
		return filter{}, fmt.Errorf("%q is not a label, genre, series, actress or release listing", studioURL)
	}
	return filter{}, nil
}

// matches follows the site's own result page: labels and series compare whole,
// genre and cast by entry, and a release value may be a month or a day.
func (f filter) matches(p product) bool {
	switch f.field {
	case "":
		return true
	case "label":
		return strings.EqualFold(p.label, f.value)
	case "series":
		return strings.EqualFold(p.series, f.value)
	case "genre":
		return containsFold(p.genre, f.value)
	case "actress":
		return containsFold(p.actress, f.value)
	case "release":
		if d, err := time.Parse("2006/1/2", f.value); err == nil {
			return p.release.Equal(d)
		}
		m, err := time.Parse("2006/1", f.value)
		return err == nil && p.release.Year() == m.Year() && p.release.Month() == m.Month()
	}
	return false
}

func containsFold(list, want string) bool {
	return slices.ContainsFunc(splitList(list), func(v string) bool { return strings.EqualFold(v, want) })
}

func (s *Scraper) run(ctx context.Context, studioURL string, f filter, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
	scraper.Debugf(1, "%s: filter %+v", siteID, f)
	now := time.Now().UTC()
	scraper.Paginate(ctx, opts, siteID, out, func(ctx context.Context, _ int) (scraper.PageResult, error) {
		body, err := s.fetch(ctx, s.base+catalogPath)
		if err != nil {
			return scraper.PageResult{}, err
		}
		products, err := parseCatalog(body)
		if err != nil {
			return scraper.PageResult{}, scraper.ParseError(s.base+catalogPath, err)
		}
		var scenes []models.Scene
		dateErrs := map[string]error{}
		for _, p := range products {
			if f.matches(p) {
				sc := s.toScene(p, studioURL, now)
				scenes = append(scenes, sc)
				if p.dateErr != nil {
					dateErrs[p.id] = scraper.NonFatal(scraper.ParseError(sc.URL, p.dateErr))
				}
			}
		}
		if len(scenes) == 0 {
			return scraper.PageResult{}, scraper.ParseError(s.base+catalogPath, fmt.Errorf("no title has %s %q", f.field, f.value))
		}
		return scraper.PageResult{Scenes: scenes, DetailErrors: dateErrs, Total: len(scenes), Done: true}, nil
	})
}

type product struct {
	id, title, synopsis, director string
	label, series, genre, actress string
	release                       time.Time
	dateErr                       error
	minutes                       int
}

// parseCatalog reads the catalogue CSV, newest release first.
func parseCatalog(body []byte) ([]product, error) {
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(body, []byte("\ufeff"))))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	rows, err := r.ReadAll()
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errors.New("empty catalogue")
	}
	col := map[string]int{}
	for i, name := range rows[0] {
		col[strings.TrimSpace(name)] = i
	}
	for _, name := range []string{"id", "post_title", "release", "label", "genre", "series", "actress", "time"} {
		if _, ok := col[name]; !ok {
			return nil, fmt.Errorf("catalogue has no %q column", name)
		}
	}

	var products []product
	seen := map[string]bool{}
	for _, row := range rows[1:] {
		get := func(name string) string {
			if i, ok := col[name]; ok && i < len(row) {
				return cleanText(row[i])
			}
			return ""
		}
		p := product{
			id:       strings.ToUpper(get("id")),
			title:    get("post_title"),
			synopsis: get("post_content"),
			director: get("director"),
			label:    get("label"),
			series:   get("series"),
			genre:    get("genre"),
			actress:  get("actress"),
		}
		if p.id == "" || p.title == "" || seen[p.id] {
			continue
		}
		seen[p.id] = true
		if day := get("release"); day != "" {
			if p.release, err = time.Parse("2006/1/2", day); err != nil {
				p.dateErr = fmt.Errorf("unreadable release date %q", day)
			}
		}
		p.minutes, _ = strconv.Atoi(get("time"))
		products = append(products, p)
	}
	if len(products) == 0 {
		return nil, errors.New("catalogue has no titles")
	}
	slices.SortStableFunc(products, func(a, b product) int { return b.release.Compare(a.release) })
	return products, nil
}

func (s *Scraper) toScene(p product, studioURL string, now time.Time) models.Scene {
	slug := strings.ToLower(strings.ReplaceAll(p.id, "-", ""))
	sc := models.Scene{
		ID:          p.id,
		SiteID:      siteID,
		StudioURL:   studioURL,
		Studio:      studioName,
		Title:       p.title,
		URL:         s.base + "/detail?id=" + url.QueryEscape(p.id),
		Date:        p.release,
		Description: p.synopsis,
		Thumbnail:   fmt.Sprintf("%s/images/%s/%s-pm.jpg", s.base, slug, slug),
		Performers:  splitList(p.actress),
		Tags:        splitList(p.genre),
		Director:    p.director,
		Series:      p.series,
		Duration:    p.minutes * 60,
		ScrapedAt:   now,
	}
	if p.label != "" {
		sc.Categories = []string{p.label}
	}
	return sc
}

func (s *Scraper) fetch(ctx context.Context, pageURL string) ([]byte, error) {
	resp, err := httpx.Do(ctx, s.client, httpx.Request{
		URL:     pageURL,
		Headers: httpx.BrowserHeaders(httpx.UserAgentFirefox),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return httpx.ReadBody(resp.Body)
}

func splitList(s string) []string {
	var out []string
	for _, v := range listSplitRe.Split(s, -1) {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func cleanText(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(s)), " ")
}
