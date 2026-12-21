package nakedsword

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func TestMatchesURL(t *testing.T) {
	t.Parallel()
	s := New()

	match := []string{
		"https://www.nakedsword.com",
		"https://www.nakedsword.com/",
		"https://nakedsword.com/",
		"http://nakedsword.com/studios/23749/nakedsword-x-rhyheim",
		"https://www.nakedsword.com/movies/286031/x/scene/1",
	}
	for _, u := range match {
		if !s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = false, want true", u)
		}
	}

	noMatch := []string{
		"https://www.falconstudios.com/",  // sibling site, handled by gamma
		"https://www.ragingstallion.com/", // ditto
		"https://nakedswordcash.com/",     // affiliate domain, not the catalogue
		"https://example.com/nakedsword.com",
	}
	for _, u := range noMatch {
		if s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = true, want false", u)
		}
	}
}

func TestParseStudioID(t *testing.T) {
	t.Parallel()
	tests := []struct{ url, want string }{
		{"https://www.nakedsword.com/studios/23749/nakedsword-x-rhyheim", "23749"},
		{"https://nakedsword.com/studios/16352/amateur-straight-guys", "16352"},
		{"https://www.nakedsword.com/studios/16352", "16352"},
		// Main catalogue — no studio filter.
		{"https://www.nakedsword.com/", ""},
		{"https://www.nakedsword.com/just-added", ""},
		// A studios *index* carries no id and must not be treated as one.
		{"https://www.nakedsword.com/studios", ""},
	}
	for _, tt := range tests {
		if got := parseStudioID(tt.url); got != tt.want {
			t.Errorf("parseStudioID(%q) = %q, want %q", tt.url, got, tt.want)
		}
	}
}

// The slug mirrors the site's own replace(/[^A-Za-z0-9]/g,"-"): every
// non-alphanumeric becomes its own dash, so runs are not collapsed. Getting
// this wrong still resolves (the server redirects) but costs a redirect on
// every scene URL.
func TestSceneURL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		movieID int
		title   string
		index   int
		want    string
	}{
		{286031, "Blame It On Rio: Beau's First Gangbang", 1,
			siteBase + "/movies/286031/blame-it-on-rio--beau-s-first-gangbang/scene/1"},
		{3445, "Das Butt", 2, siteBase + "/movies/3445/das-butt/scene/2"},
		{1, "A  B", 1, siteBase + "/movies/1/a--b/scene/1"},
		// No movie id means no canonical page.
		{0, "Whatever", 1, ""},
		{7, "", 3, siteBase + "/movies/7/movie/scene/3"},
	}
	for _, tt := range tests {
		if got := sceneURL(tt.movieID, tt.title, tt.index); got != tt.want {
			t.Errorf("sceneURL(%d, %q, %d) = %q, want %q", tt.movieID, tt.title, tt.index, got, tt.want)
		}
	}
}

func TestToScene(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 22, 0, 0, 0, 0, time.UTC)

	sc := apiScene{
		ID:               1200476,
		Index:            2,
		StartTimeSeconds: 100,
		EndTimeSeconds:   3048,
		SampleVideo:      "https://cdn.example.com/Samples/Scene/1200476.mp4",
		PublishStart:     "2022-12-09T08:01:00.000000Z",
		CoverImages:      []apiImage{{URL: "https://cdn.example.com/a.jpg"}, {URL: "https://cdn.example.com/b.jpg"}},
		Stars:            []apiStar{{ID: 1, Name: "Gael"}, {ID: 2, Name: " Blessed Boy "}, {ID: 3, Name: "  "}},
		Movie: &apiMovie{
			MovieID:     286031,
			Title:       "Generic Title",
			TitleNs:     "Blame It On Rio",
			Description: "generic copy",
		},
	}

	got := toScene(sc, "https://www.nakedsword.com/", "NakedSword", now)

	if got.ID != "1200476" {
		t.Errorf("ID = %q", got.ID)
	}
	if got.SiteID != siteID {
		t.Errorf("SiteID = %q", got.SiteID)
	}
	// The NakedSword-specific title wins over the generic one.
	if got.Title != "Blame It On Rio" {
		t.Errorf("Title = %q, want the titleNs value", got.Title)
	}
	// descriptionNs is absent here, so it falls back to description.
	if got.Description != "generic copy" {
		t.Errorf("Description = %q", got.Description)
	}
	if want := siteBase + "/movies/286031/blame-it-on-rio/scene/2"; got.URL != want {
		t.Errorf("URL = %q, want %q", got.URL, want)
	}
	// Duration is the segment length, not the whole movie's runtime.
	if got.Duration != 2948 {
		t.Errorf("Duration = %d, want 2948 (end - start)", got.Duration)
	}
	if want := time.Date(2022, 12, 9, 8, 1, 0, 0, time.UTC); !got.Date.Equal(want) {
		t.Errorf("Date = %v, want %v", got.Date, want)
	}
	if got.Thumbnail != "https://cdn.example.com/a.jpg" {
		t.Errorf("Thumbnail = %q, want the first cover image", got.Thumbnail)
	}
	if got.Preview != sc.SampleVideo {
		t.Errorf("Preview = %q", got.Preview)
	}
	// Blank star names are dropped, surrounding whitespace trimmed.
	want := []string{"Gael", "Blessed Boy"}
	if len(got.Performers) != len(want) {
		t.Fatalf("Performers = %v, want %v", got.Performers, want)
	}
	for i := range want {
		if got.Performers[i] != want[i] {
			t.Errorf("Performers[%d] = %q, want %q", i, got.Performers[i], want[i])
		}
	}
}

// A scene whose movie is missing must not panic; it just has no title or URL.
func TestToSceneWithoutMovie(t *testing.T) {
	t.Parallel()
	got := toScene(apiScene{ID: 5}, "https://www.nakedsword.com/", "NakedSword", time.Now())
	if got.ID != "5" {
		t.Errorf("ID = %q", got.ID)
	}
	if got.Title != "" || got.URL != "" {
		t.Errorf("Title = %q, URL = %q; want both empty", got.Title, got.URL)
	}
}

// ---- end-to-end against a stub API ----

type stubAPI struct {
	*httptest.Server
	pages       int
	perPageSeen []string
	sortSeen    []string
	studioSeen  []string

	mu        sync.Mutex
	tokenReq  int      // /api/xident requests
	apiReq    int      // API requests, accepted or not
	identSeen []string // x-ident of every API request
	served    string
	accept    string  // when set, the only x-ident the API takes
	tokenCode int     // non-zero: /api/xident answers this status
	tokenBody *string // non-nil: /api/xident body override
}

func newStubAPI(t *testing.T, pages int) *stubAPI {
	t.Helper()
	s := &stubAPI{pages: pages}

	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		if r.URL.Path == "/api/xident" {
			s.tokenReq++
			code, body := s.tokenCode, s.tokenBody
			s.served = fmt.Sprintf("tok-%d", s.tokenReq)
			tok := s.served
			s.mu.Unlock()
			if code != 0 {
				w.WriteHeader(code)
				return
			}
			if body != nil {
				_, _ = fmt.Fprint(w, *body)
				return
			}
			_, _ = fmt.Fprint(w, tok+"\n")
			return
		}
		got := r.Header.Get("x-ident")
		s.apiReq++
		s.identSeen = append(s.identSeen, got)
		want := s.served
		if s.accept != "" {
			want = s.accept
		}
		s.mu.Unlock()
		if got == "" || got != want {
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"error":"Bad Whitelabel Identification","code":403}`)
			return
		}

		if strings.HasSuffix(r.URL.Path, "/details") {
			_, _ = fmt.Fprint(w, `{"success":true,"data":{"id":23749,"name":"NakedSword X Rhyheim"}}`)
			return
		}

		q := r.URL.Query()
		s.perPageSeen = append(s.perPageSeen, q.Get("per_page"))
		s.sortSeen = append(s.sortSeen, q.Get("sort"))
		s.studioSeen = append(s.studioSeen, q.Get("studios_id"))

		page := 1
		_, _ = fmt.Sscanf(q.Get("page"), "%d", &page)

		var scenes []string
		for i := range 2 {
			id := page*10 + i
			scenes = append(scenes, fmt.Sprintf(`{
				"id": %d, "index": 1,
				"startTimeSeconds": 0, "endTimeSeconds": 60,
				"publish_start": "2024-0%d-01T00:00:00.000000Z",
				"cover_images": [{"url":"https://cdn.example.com/%d.jpg"}],
				"stars": [{"id":1,"name":"Star %d"}],
				"movie": {"movieId": %d, "title": "Movie %d", "description": "d"}
			}`, id, page, id, id, id, id))
		}

		_, _ = fmt.Fprintf(w, `{"success":true,"message":"Success","data":{"scenes":[%s],
			"pagination":{"current_page":%d,"last_page":%d,"total":%d}}}`,
			strings.Join(scenes, ","), page, s.pages, s.pages*2)
	}))

	origAPI := apiBase
	apiBase = s.URL
	t.Cleanup(func() {
		apiBase = origAPI
		s.Close()
	})
	return s
}

func collect(t *testing.T, ch <-chan scraper.SceneResult) ([]models.Scene, []error, int) {
	t.Helper()
	var scenes []models.Scene
	var errs []error
	total := 0
	for res := range ch {
		switch res.Kind {
		case scraper.KindScene:
			scenes = append(scenes, res.Scene)
		case scraper.KindError:
			errs = append(errs, res.Err)
		case scraper.KindTotal:
			total = res.Total
		}
	}
	return scenes, errs, total
}

func TestRunWalksAllPages(t *testing.T) {
	api := newStubAPI(t, 3)

	s := New()
	s.Client = api.Client()
	s.base = api.URL
	ch, err := s.ListScenes(context.Background(), "https://www.nakedsword.com/", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs, total := collect(t, ch)

	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(scenes) != 6 {
		t.Errorf("got %d scenes, want 6 (3 pages x 2)", len(scenes))
	}
	if total != 6 {
		t.Errorf("progress total = %d, want 6", total)
	}
	// Newest-first is what makes the KnownIDs early-stop valid, and the large
	// page size is what keeps a full walk to ~470 requests instead of ~3900.
	for i, v := range api.sortSeen {
		if v != "newest" {
			t.Errorf("request %d used sort=%q, want newest", i, v)
		}
	}
	for i, v := range api.perPageSeen {
		if v != "100" {
			t.Errorf("request %d used per_page=%q, want 100", i, v)
		}
	}
	// Main catalogue must not send a studio filter.
	for i, v := range api.studioSeen {
		if v != "" {
			t.Errorf("request %d sent studios_id=%q on the main catalogue", i, v)
		}
	}
}

func TestRunStudioPageFiltersAndNamesStudio(t *testing.T) {
	api := newStubAPI(t, 1)

	s := New()
	s.Client = api.Client()
	s.base = api.URL
	ch, err := s.ListScenes(context.Background(),
		"https://www.nakedsword.com/studios/23749/nakedsword-x-rhyheim", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs, _ := collect(t, ch)

	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(scenes) == 0 {
		t.Fatal("no scenes")
	}
	for i, v := range api.studioSeen {
		if v != "23749" {
			t.Errorf("request %d sent studios_id=%q, want 23749", i, v)
		}
	}
	// The sub-studio name comes from /studios/{id}/details, not the parent.
	for _, sc := range scenes {
		if sc.Studio != "NakedSword X Rhyheim" {
			t.Errorf("Studio = %q, want the sub-studio name", sc.Studio)
		}
	}
}

func TestRunStopsEarlyOnKnownID(t *testing.T) {
	api := newStubAPI(t, 5)

	s := New()
	s.Client = api.Client()
	s.base = api.URL
	ch, err := s.ListScenes(context.Background(), "https://www.nakedsword.com/",
		scraper.ListOpts{KnownIDs: map[string]bool{"20": true}})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs, _ := collect(t, ch)

	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	// Page 1 yields ids 10,11; page 2 starts with the known id 20, which is
	// skipped while the rest of page 2 is still emitted.
	if len(scenes) != 3 {
		t.Errorf("got %d scenes, want 3 — page 2 is finished before the stop", len(scenes))
	}
	for _, sc := range scenes {
		if sc.ID == "20" {
			t.Error("the known scene must not be emitted")
		}
	}
}

// A 403 that survives the fresh-token retry means the whitelabel header is
// rejected. It must surface as an error, not an empty success, or a --full run
// would wipe the stored scenes.
func TestRunReportsWhitelabelRejection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/xident" {
			_, _ = fmt.Fprint(w, "tok")
			return
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprint(w, `{"error":"Bad Whitelabel Identification","code":403}`)
	}))
	defer srv.Close()

	orig := apiBase
	apiBase = srv.URL
	defer func() { apiBase = orig }()

	s := New()
	s.Client = srv.Client()
	s.base = srv.URL
	ch, err := s.ListScenes(context.Background(), "https://www.nakedsword.com/", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs, _ := collect(t, ch)

	if len(errs) == 0 {
		t.Error("a 403 produced no error; an empty success would let --full wipe the store")
	}
	if len(scenes) != 0 {
		t.Errorf("got %d scenes on a rejected request", len(scenes))
	}
}

// success:false with an empty scene list must not read as a clean empty scrape.
func TestRunReportsAPIFailureEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/xident" {
			_, _ = fmt.Fprint(w, "tok")
			return
		}
		_, _ = fmt.Fprint(w, `{"success":false,"message":"nope","data":{"scenes":[],"pagination":{}}}`)
	}))
	defer srv.Close()

	orig := apiBase
	apiBase = srv.URL
	defer func() { apiBase = orig }()

	s := New()
	s.Client = srv.Client()
	s.base = srv.URL
	ch, err := s.ListScenes(context.Background(), "https://www.nakedsword.com/", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs, _ := collect(t, ch)

	if len(errs) == 0 {
		t.Error("success:false produced no error")
	}
	if len(scenes) != 0 {
		t.Errorf("got %d scenes", len(scenes))
	}
}

func walkOnce(t *testing.T, s *Scraper) ([]models.Scene, []error) {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), "https://www.nakedsword.com/", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs, _ := collect(t, ch)
	return scenes, errs
}

func newTestScraper(api *stubAPI) *Scraper {
	s := New()
	s.Client = api.Client()
	s.base = api.URL
	return s
}

// One token serves the whole walk, and the API gets it verbatim (trimmed).
func TestIdentFetchedOncePerWalk(t *testing.T) {
	api := newStubAPI(t, 3)
	scenes, errs := walkOnce(t, newTestScraper(api))
	if len(errs) != 0 || len(scenes) != 6 {
		t.Fatalf("scenes=%d errs=%v", len(scenes), errs)
	}
	if api.tokenReq != 1 {
		t.Errorf("token requested %d times, want 1", api.tokenReq)
	}
	if len(api.identSeen) != 3 {
		t.Fatalf("%d API requests, want 3", len(api.identSeen))
	}
	for i, v := range api.identSeen {
		if v != "tok-1" {
			t.Errorf("request %d sent x-ident %q, want the served token", i, v)
		}
	}
}

func TestIdentRefetchedWhenExpired(t *testing.T) {
	orig := identMaxAge
	identMaxAge = 30 * time.Millisecond
	defer func() { identMaxAge = orig }()

	api := newStubAPI(t, 1)
	s := newTestScraper(api)
	if _, errs := walkOnce(t, s); len(errs) != 0 {
		t.Fatal(errs)
	}
	time.Sleep(60 * time.Millisecond)
	if _, errs := walkOnce(t, s); len(errs) != 0 {
		t.Fatal(errs)
	}
	if api.tokenReq != 2 {
		t.Errorf("token requested %d times, want 2", api.tokenReq)
	}
	if got := api.identSeen[len(api.identSeen)-1]; got != "tok-2" {
		t.Errorf("second walk sent %q, want tok-2", got)
	}
}

func TestIdentCachedAcrossWalks(t *testing.T) {
	api := newStubAPI(t, 1)
	s := newTestScraper(api)
	walkOnce(t, s)
	walkOnce(t, s)
	if api.tokenReq != 1 {
		t.Errorf("token requested %d times across two walks, want 1", api.tokenReq)
	}
}

// A 403 drops the cached token and retries the call once with a fresh one.
func TestAPI403RefetchesAndRetriesOnce(t *testing.T) {
	api := newStubAPI(t, 1)
	api.accept = "tok-2"
	scenes, errs := walkOnce(t, newTestScraper(api))
	if len(errs) != 0 || len(scenes) != 2 {
		t.Fatalf("scenes=%d errs=%v", len(scenes), errs)
	}
	if api.tokenReq != 2 {
		t.Errorf("token requested %d times, want 2", api.tokenReq)
	}
	if api.apiReq != 2 {
		t.Errorf("%d API requests, want 2 (rejected + retry)", api.apiReq)
	}
}

// A token that is never accepted gets one retry, not a loop.
func TestAPI403RetryIsBounded(t *testing.T) {
	api := newStubAPI(t, 1)
	api.accept = "never"
	scenes, errs := walkOnce(t, newTestScraper(api))
	if len(errs) == 0 || len(scenes) != 0 {
		t.Fatalf("scenes=%d errs=%v, want an error and no scenes", len(scenes), errs)
	}
	if api.apiReq != 2 || api.tokenReq != 2 {
		t.Errorf("apiReq=%d tokenReq=%d, want 2 and 2", api.apiReq, api.tokenReq)
	}
}

func TestIdentEndpointFailureIsReported(t *testing.T) {
	empty := " \n"
	for name, set := range map[string]func(*stubAPI){
		"404":   func(a *stubAPI) { a.tokenCode = http.StatusNotFound },
		"empty": func(a *stubAPI) { a.tokenBody = &empty },
	} {
		t.Run(name, func(t *testing.T) {
			api := newStubAPI(t, 1)
			set(api)
			scenes, errs := walkOnce(t, newTestScraper(api))
			if len(scenes) != 0 {
				t.Errorf("got %d scenes", len(scenes))
			}
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), "/api/xident") {
				t.Errorf("errs = %v, want one naming /api/xident", errs)
			}
			if api.apiReq != 0 {
				t.Errorf("%d API requests without a token", api.apiReq)
			}
		})
	}
}
