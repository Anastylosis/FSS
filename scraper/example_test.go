package scraper_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// listing is a one-site scraper: it implements the four StudioScraper methods
// and walks a JSON listing with Go and Paginate.
type listing struct{ base string }

func (s *listing) ID() string               { return "example" }
func (s *listing) Patterns() []string       { return []string{"example.test/{studio}"} }
func (s *listing) MatchesURL(u string) bool { return strings.HasPrefix(u, "https://example.test/") }
func (s *listing) fetch(ctx context.Context, page int) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+"?page="+strconv.Itoa(page), nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var titles []string
	return titles, json.NewDecoder(resp.Body).Decode(&titles)
}

func (s *listing) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	scraper.Go(ctx, out, func() {
		scraper.Paginate(ctx, opts, s.ID(), out, func(ctx context.Context, page int) (scraper.PageResult, error) {
			titles, err := s.fetch(ctx, page)
			if err != nil {
				return scraper.PageResult{}, scraper.TransportError(s.base, err)
			}
			var scenes []models.Scene
			for i, t := range titles {
				scenes = append(scenes, models.Scene{
					ID: fmt.Sprintf("%d-%d", page, i), SiteID: s.ID(), StudioURL: studioURL,
					Title: t, URL: s.base + "/" + strconv.Itoa(page) + "/" + strconv.Itoa(i),
					ScrapedAt: time.Now().UTC(),
				})
			}
			return scraper.PageResult{Scenes: scenes, Done: page >= 2}, nil
		})
	})
	return out, nil
}

// Implement StudioScraper, serve it from a test server, and range over the
// result channel the way a caller of any registered scraper does.
func ExampleStudioScraper() {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages := map[string][]string{
			"1": {"First Scene", "Second Scene"},
			"2": {"Third Scene"},
		}
		_ = json.NewEncoder(w).Encode(pages[r.URL.Query().Get("page")])
	}))
	defer srv.Close()

	var s scraper.StudioScraper = &listing{base: srv.URL}
	ch, err := s.ListScenes(context.Background(), "https://example.test/studio", scraper.ListOpts{})
	if err != nil {
		fmt.Println(err)
		return
	}
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			fmt.Println(r.Scene.Title)
		case scraper.KindError:
			fmt.Println("error:", r.Err)
		}
	}
	// Output:
	// First Scene
	// Second Scene
	// Third Scene
}

// Paginate does not know the site: the callback fetches one page. Here the
// pages are in memory, and the second page is the last.
func ExamplePaginate() {
	pages := [][]string{{"a", "b"}, {"c"}}
	out := make(chan scraper.SceneResult)
	go func() {
		defer close(out)
		scraper.Paginate(context.Background(), scraper.ListOpts{}, "example", out,
			func(_ context.Context, page int) (scraper.PageResult, error) {
				var scenes []models.Scene
				for _, id := range pages[page-1] {
					scenes = append(scenes, models.Scene{ID: id, SiteID: "example", Title: "Scene " + id})
				}
				return scraper.PageResult{Scenes: scenes, Total: 3, Done: page == len(pages)}, nil
			})
	}()
	for r := range out {
		switch r.Kind {
		case scraper.KindTotal:
			fmt.Println("total:", r.Total)
		case scraper.KindScene:
			fmt.Println(r.Scene.Title)
		}
	}
	// Output:
	// total: 3
	// Scene a
	// Scene b
	// Scene c
}

// Crawl walks the listing and feeds each card to a detail pool. Scenes arrive
// as their detail fetch completes, so a caller must not rely on their order.
func ExampleCrawl() {
	type card struct{ id string }
	listingPages := [][]card{{{"1"}, {"2"}}, {{"3"}}}

	out := make(chan scraper.SceneResult)
	ctx := context.Background()
	scraper.Go(ctx, out, func() {
		scraper.Crawl(ctx, scraper.ListOpts{}, out, scraper.CrawlConfig[card]{
			SiteID:  "example",
			Workers: 2,
			CardID:  func(c card) string { return c.id },
			ListPage: func(_ context.Context, page int) (scraper.CrawlPage[card], error) {
				cards := listingPages[page-1]
				return scraper.CrawlPage[card]{Cards: cards, Raw: len(cards), Done: page == len(listingPages)}, nil
			},
			Detail: func(_ context.Context, c card) (models.Scene, error) {
				return models.Scene{ID: c.id, SiteID: "example", Title: "Scene " + c.id}, nil
			},
		})
	})

	var titles []string
	for r := range out {
		if r.Kind == scraper.KindScene {
			titles = append(titles, r.Scene.Title)
		}
	}
	sort.Strings(titles)
	fmt.Println(titles)
	// Output: [Scene 1 Scene 2 Scene 3]
}

// A KindError result is non-fatal, but only some of them mean scenes went
// missing. Absence is opt-in: a status code never decides it.
func ExampleClassify() {
	cause := errors.New("connection reset")
	errs := []error{
		scraper.TransportError("https://example.test/page/2", cause),
		scraper.ParseError("https://example.test/page/2", cause),
		scraper.AbsentError("https://example.test/extras", cause),
		cause,
	}
	for _, err := range errs {
		k := scraper.Classify(err)
		fmt.Println(k, k.MissingData())
	}
	// Output:
	// transport true
	// parse true
	// absent false
	// unknown true
}

// Go turns a panic in the scraper goroutine into an error result and closes
// the channel, so one bad page cannot end the process.
func ExampleGo() {
	out := make(chan scraper.SceneResult)
	scraper.Go(context.Background(), out, func() { panic("bad markup") })
	for r := range out {
		fmt.Println(r.Kind == scraper.KindError, scraper.Classify(r.Err))
	}
	// Output: true unknown
}

// market is listing with a creator directory: its root URL lists two creators.
type market struct{ listing }

func (m *market) MatchesRootURL(u string) bool {
	return strings.TrimSuffix(u, "/") == "https://example.test"
}
func (m *market) SuggestedDelay() time.Duration { return 2 * time.Second }
func (m *market) ListCreators(ctx context.Context, _ scraper.DirectoryOpts) (<-chan scraper.CreatorResult, error) {
	out := make(chan scraper.CreatorResult)
	go func() {
		defer close(out)
		for _, slug := range []string{"alice", "bob"} {
			select {
			case out <- scraper.CreatorResult{URL: "https://example.test/" + slug}:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// A CreatorDirectory, as scraper.DirectoryForURL returns for a marketplace's
// root URL, streams creator URLs that its own MatchesURL accepts. Each is then
// an ordinary studio for ListScenes. An Err result means the list is
// incomplete.
func ExampleCreatorDirectory() {
	var d scraper.CreatorDirectory = &market{}
	root := "https://example.test/"
	fmt.Println(d.MatchesRootURL(root), d.SuggestedDelay())

	ch, err := d.ListCreators(context.Background(), scraper.DirectoryOpts{})
	if err != nil {
		fmt.Println(err)
		return
	}
	for r := range ch {
		if r.Err != nil {
			fmt.Println("incomplete:", r.Err)
			continue
		}
		fmt.Println(r.URL, d.MatchesURL(r.URL))
	}
	// Output:
	// true 2s
	// https://example.test/alice true
	// https://example.test/bob true
}
