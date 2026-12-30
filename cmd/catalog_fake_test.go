package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cove "github.com/Anastylosis/cove-go"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/works"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	catShop   = "https://www.shop.test/studio/77/jane-roe"
	catClips  = "https://clips.example/profile/jane"
	catNever  = "https://never.example/jane"
	catOther  = "https://www.shop.test/studio/88/mary-major"
	catSecret = "key-SECRET-catalog"
)

// catVideo is one library video, put on a Stash and on a Cove alike.
type catVideo struct {
	id         int
	title      string
	date       string
	file       string
	duration   float64
	urls       []string
	performers []string
	studio     string
	linked     bool
}

type catPerson struct {
	name    string
	aliases []string
	urls    []string
}

type catLibrary struct {
	videos  []catVideo
	people  []catPerson
	studios []string
}

// catStash is a Stash that filters by performer, studio and stash_id.
type catStash struct {
	*httptest.Server
	lib catLibrary

	mu      sync.Mutex
	queries []string
	scenes  int // scenes served
	hang    chan struct{}
	repeat  bool // the second page repeats the first
}

func indexOf(list []string, s string) int {
	return 1 + slices.IndexFunc(list, func(o string) bool { return strings.EqualFold(o, s) })
}

func (l catLibrary) names() []string {
	var out []string
	for _, p := range l.people {
		out = append(out, p.name)
	}
	return out
}

func newCatStash(t *testing.T, lib catLibrary) *catStash {
	t.Helper()
	s := &catStash{lib: lib}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

func (s *catStash) serve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Query     string
		Variables struct {
			V      string `json:"v"`
			Filter struct {
				Page    int
				PerPage int `json:"per_page"`
			}
			SceneFilter struct {
				Performers *struct{ Value []string }
				Studios    *struct{ Value []string }
				StashID    *struct{ Modifier string } `json:"stash_id_endpoint"`
			} `json:"scene_filter"`
		}
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queries = append(s.queries, req.Query)
	page := func(list []map[string]any) []map[string]any {
		f := req.Variables.Filter
		n := f.Page
		if s.repeat && n == 2 {
			n = 1
		}
		start := min((n-1)*f.PerPage, len(list))
		return append([]map[string]any{}, list[start:min(start+f.PerPage, len(list))]...)
	}
	named := func(kind string, names []string) map[string]any {
		found := []map[string]any{}
		for i, n := range names {
			if strings.EqualFold(n, req.Variables.V) {
				found = append(found, map[string]any{"id": strconv.Itoa(i + 1), "name": n})
			}
		}
		return map[string]any{kind: found}
	}
	var data any = map[string]any{}
	switch {
	case strings.Contains(req.Query, "systemStatus"):
		data = map[string]any{"systemStatus": map[string]any{"status": "OK"}}
	case strings.Contains(req.Query, "findPerformers") && req.Variables.V != "":
		data = map[string]any{"findPerformers": named("performers", s.lib.names())}
	case strings.Contains(req.Query, "findStudios"):
		data = map[string]any{"findStudios": named("studios", s.lib.studios)}
	case strings.Contains(req.Query, "findPerformers"):
		list := []map[string]any{}
		for i, p := range s.lib.people {
			list = append(list, map[string]any{"id": strconv.Itoa(i + 1), "name": p.name, "alias_list": p.aliases, "urls": p.urls})
		}
		data = map[string]any{"findPerformers": map[string]any{"count": len(list), "performers": page(list)}}
	case strings.Contains(req.Query, "findScenes"):
		if s.hang != nil {
			close(s.hang)
			s.hang = nil
			s.mu.Unlock()
			<-r.Context().Done()
			s.mu.Lock()
			return
		}
		f := req.Variables.SceneFilter
		hits := []map[string]any{}
		for _, v := range s.lib.videos {
			perf := []map[string]any{}
			has := f.Performers == nil
			for _, n := range v.performers {
				id := strconv.Itoa(indexOf(s.lib.names(), n))
				has = has || slices.Contains(f.Performers.Value, id)
				perf = append(perf, map[string]any{"id": id, "name": n})
			}
			sc := map[string]any{"id": strconv.Itoa(v.id), "title": v.title, "date": v.date, "urls": v.urls, "performers": perf,
				"files": []map[string]any{{"path": "/media/" + v.file, "basename": v.file, "duration": v.duration}}}
			studio := strconv.Itoa(indexOf(s.lib.studios, v.studio))
			if v.studio != "" {
				sc["studio"] = map[string]any{"id": studio, "name": v.studio}
			}
			if v.linked {
				sc["stash_ids"] = []map[string]any{{"endpoint": "https://box.example/graphql", "stash_id": "x"}}
			}
			if !has || f.Studios != nil && !slices.Contains(f.Studios.Value, studio) ||
				f.StashID != nil && v.linked != (f.StashID.Modifier == "NOT_NULL") {
				continue
			}
			hits = append(hits, sc)
		}
		got := page(hits)
		s.scenes += len(got)
		data = map[string]any{"findScenes": map[string]any{"count": len(hits), "scenes": got}}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func newCatCove(t *testing.T, lib catLibrary) *fakeCove {
	t.Helper()
	f := newFakeCove(t)
	f.token = coveTestToken
	people, studios := map[string]int{}, map[string]int{}
	for _, p := range lib.people {
		id := f.addPerformer(p.name, "")
		f.performers[id].Aliases, f.performers[id].URLs = p.aliases, p.urls
		people[p.name] = id
	}
	for _, s := range lib.studios {
		studios[s] = f.addStudio(s)
	}
	for _, v := range lib.videos {
		f.addVideo(v.id, v.file, func(o *fakeVideo) {
			o.Files[0].Duration = v.duration
			o.URLs = append(o.URLs, v.urls...)
			if v.title != "" {
				o.Title = &v.title
			}
			if v.date != "" {
				o.Date = &v.date
			}
			for _, p := range v.performers {
				o.PerfIDs = append(o.PerfIDs, people[p])
			}
			if v.studio != "" {
				id := studios[v.studio]
				o.StudioID = &id
			}
			if v.linked {
				o.RemoteIDs = []cove.RemoteID{{Endpoint: "https://box.example", RemoteID: "x"}}
			}
		})
	}
	return f
}

// catFixture is one catalogue with the same library on both servers.
type catFixture struct {
	dir, creators string
	stash         *catStash
	cove          *fakeCove
	cfg           *config.Config
}

func day(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func catScene(store, id, title, date string, duration int) models.Scene {
	site := map[string]string{catShop: "shop", catOther: "shop", catClips: "clips"}[store]
	sc := models.Scene{ID: id, SiteID: site, StudioURL: store, Title: title, URL: store + "/" + id + "/old-slug",
		Duration: duration, Performers: []string{"Jane Roe"}, Studio: "Jane Roe Films", ScrapedAt: day("2026-06-01")}
	if store == catOther {
		sc.Performers, sc.Studio = []string{"Mary Major"}, "Major Films"
	}
	if date != "" {
		sc.Date = day(date)
	}
	return sc
}

func catCatalogue() []models.Scene {
	gone := day("2026-05-05")
	dropped := catScene(catShop, "1005", "Lost Forever", "2019-01-01", 505)
	dropped.DeletedAt = &gone
	half := catScene(catShop, "1006", "Half Gone Story", "2020-06-01", 606)
	half.DeletedAt = &gone
	sold := catScene(catShop, "1002", "Winter Walk Part 1", "2021-01-01", 702)
	sold.PriceHistory = []models.PriceSnapshot{{Date: day("2026-01-01"), Regular: 20}, {Date: day("2026-06-01"), Regular: 9.99, Currency: "EUR"}}
	audio := catScene(catShop, "1099", "Garden Party", "2021-01-01", 601)
	audio.Format = "OTHER"
	return []models.Scene{
		catScene(catShop, "1001", "You&#039;re My Garden", "2020-03-04", 601),
		sold,
		catScene(catShop, "1003", "Winter Walk Part 2", "2021-02-01", 703),
		catScene(catShop, "1004", "Renamed by the Store", "2022-02-02", 804),
		dropped, half,
		catScene(catShop, "1007", "Two Lengths", "2023-01-01", 907),
		catScene(catShop, "1008", "******* Night", "2023-02-01", 1008),
		audio,
		catScene(catClips, "9001", "You're My Garden HD", "2018-07-08", 604),
		catScene(catClips, "9006", "Half Gone Story (MP4)", "", 607),
		catScene(catOther, "5001", "You're My Garden", "2010-01-01", 603),
	}
}

func catVideos() catLibrary {
	jane := []string{"Jane Roe"}
	return catLibrary{
		people:  []catPerson{{name: "Jane Roe", aliases: []string{"Janie"}, urls: []string{"https://www.shop.test/studio/077/jane"}}, {name: "Mary Major"}},
		studios: []string{"Jane Roe Films", "Major Films"},
		videos: []catVideo{
			{id: 1, title: "Youre my garden", date: "2020-03-04", file: "a1.mp4", duration: 602, performers: jane, studio: "Jane Roe Films", linked: true},
			{id: 2, title: "Old Name", date: "2022", file: "a2.mp4", duration: 804, performers: jane, studio: "Jane Roe Films", urls: []string{catShop + "/1004/another-slug"}},
			{id: 3, title: "Two Lengths", file: "a3.mp4", duration: 1500, performers: jane, studio: "Jane Roe Films"},
			{id: 4, title: "Holiday at Home", date: "2024-01-01", file: "a4.mp4", duration: 1010, performers: jane, studio: "Jane Roe Films"},
			{id: 5, file: "2021-02-01_Jane.Roe-Winter.Walk.Part.2_720p_25.mp4", duration: 703, performers: jane, studio: "Jane Roe Films"},
			{id: 6, title: "Lost Forever", file: "a6.mp4", duration: 505, performers: []string{"Mary Major"}, studio: "Major Films"},
			{id: 7, title: "Winter Walk Part 1", date: "2021-01-02", file: "a7.mp4", duration: 702},
		},
	}
}

func newCatFixture(t *testing.T) *catFixture {
	t.Helper()
	t.Setenv("FSS_STASH_API_KEY", "")
	t.Setenv("FSS_COVE_API_TOKEN", "")
	f := &catFixture{dir: t.TempDir(), creators: t.TempDir()}
	stores := map[string][]models.Scene{}
	for _, sc := range catCatalogue() {
		stores[sc.StudioURL] = append(stores[sc.StudioURL], sc)
	}
	for u, scenes := range stores {
		writeScenesFile(t, f.dir, regexp.MustCompile(`\W+`).ReplaceAllString(u, "-")+".json", u, scenes)
	}
	body := "name: Jane Roe\nstores:\n  - url: " + catShop + "\n  - url: " + catClips + "\n  - url: " + catNever + "\n"
	if err := os.WriteFile(filepath.Join(f.creators, "jane.yaml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	f.stash, f.cove = newCatStash(t, catVideos()), newCatCove(t, catVideos())
	f.cfg = &config.Config{
		OutDir: f.dir, CreatorsDir: f.creators,
		Stash: config.StashConfig{URL: f.stash.URL, APIKey: catSecret},
		Cove:  config.CoveConfig{URL: f.cove.srv.URL, APIToken: coveTestToken},
	}
	return f
}

// file writes the fixture's configuration, with the servers named.
func (f *catFixture) file(t *testing.T, servers ...string) string {
	t.Helper()
	q := func(s string) string { return "'" + s + "'" } // keeps the backslashes of Windows
	body := fmt.Sprintf("out_dir: %s\ncreators_dir: %s\n", q(f.dir), q(f.creators))
	if slices.Contains(servers, "stash") {
		body += fmt.Sprintf("stash:\n  url: %s\n  api_key: %s\n", q(f.stash.URL), catSecret)
	}
	if slices.Contains(servers, "cove") {
		body += fmt.Sprintf("cove:\n  url: %s\n  api_token: %s\n", q(f.cove.srv.URL), coveTestToken)
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// catShopScraper stands for a marketplace that knows a store by its number.
type catShopScraper struct{}

var reCatShop = regexp.MustCompile(`^https?://(?:www\.)?shop\.test/studio/0*(\d+)`)

func (catShopScraper) ID() string               { return "catshop" }
func (catShopScraper) Patterns() []string       { return []string{"shop.test/studio/{id}"} }
func (catShopScraper) MatchesURL(u string) bool { return reCatShop.MatchString(u) }
func (catShopScraper) StudioIdentity(u string) string {
	if m := reCatShop.FindStringSubmatch(u); m != nil {
		return "catshop/" + m[1]
	}
	return ""
}

func (catShopScraper) ListScenes(context.Context, string, scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	panic("the catalog commands fetch nothing")
}

// catWideScraper takes every address of its site, as those of single studios do.
type catWideScraper struct{}

func (catWideScraper) ID() string               { return "catwide" }
func (catWideScraper) Patterns() []string       { return []string{"wide.test"} }
func (catWideScraper) MatchesURL(u string) bool { return strings.HasPrefix(u, "https://wide.test") }
func (catWideScraper) ListScenes(context.Context, string, scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	panic("the catalog commands fetch nothing")
}

func init() {
	scraper.Register(catShopScraper{})
	scraper.Register(catWideScraper{})
}

func groupOne(scenes ...models.Scene) *works.Catalogue {
	return works.Group(scenes, works.Options{OneOwner: true})
}
