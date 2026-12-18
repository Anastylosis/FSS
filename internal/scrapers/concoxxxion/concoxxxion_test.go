package concoxxxion

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("reading fixture %s: %v", name, err)
	}
	return b
}

func TestMatchesURL(t *testing.T) {
	s := New()
	cases := []struct {
		url   string
		match bool
	}{
		{"https://hornyhousehold.com/", true},
		{"https://hornyhousehold.com/watch-newest-clips-and-scenes.html?page=2", true},
		{"https://www.conorcoxxx.com/conor-coxxx-clips.html", true},
		{"https://conorcoxxx.com/horny-household-clips.html", true},
		{"https://spankmonster.com/", false},
		{"https://hornyhousehold.com.evil.net/", false},
		{"", false},
	}
	for _, c := range cases {
		if got := s.MatchesURL(c.url); got != c.match {
			t.Errorf("MatchesURL(%q) = %v, want %v", c.url, got, c.match)
		}
	}
}

func TestResolveTarget(t *testing.T) {
	const perf = "/scenes/648930/conor-coxxx-streaming-pornstar-videos.html"
	cases := []struct {
		in, base, path string
		mode           mode
	}{
		{"https://hornyhousehold.com/", "https://hornyhousehold.com", newestPath, modeClips},
		{"https://hornyhousehold.com/watch-newest-clips-and-scenes.html", "https://hornyhousehold.com", newestPath, modeClips},
		{"https://www.conorcoxxx.com", "https://www.conorcoxxx.com", "/conor-coxxx-clips.html", modeClips},
		{"https://www.conorcoxxx.com/horny-household-clips.html?page=3", "https://www.conorcoxxx.com", "/horny-household-clips.html", modeClips},
		{"https://conorcoxxx.com/watch-newest-clips-and-scenes.html", "https://conorcoxxx.com", newestPath, modeClips},
		{"https://www.conorcoxxx.com/watch-newest-concoxxxion-movies.html", "https://www.conorcoxxx.com", moviesPath, modeMovies},
		{"https://hornyhousehold.com/watch-newest-concoxxxion-movies.html", moviesOrigin, moviesPath, modeMovies},
		{"https://www.conorcoxxx.com/648930/conor-coxxx-streaming-pornstar-videos.html", "https://www.conorcoxxx.com", perf, modePerformer},
		{"https://www.conorcoxxx.com" + perf + "?page=2", "https://www.conorcoxxx.com", perf, modePerformer},
		{"https://hornyhousehold.com/scenes/655579/melanie-hicks-streaming-pornstar-videos.html", "https://hornyhousehold.com", "/scenes/655579/melanie-hicks-streaming-pornstar-videos.html", modePerformer},
	}
	for _, c := range cases {
		got := resolveTarget(c.in)
		if got.base != c.base || got.path != c.path || got.mode != c.mode {
			t.Errorf("resolveTarget(%q) = %+v; want %q, %q, %d", c.in, got, c.base, c.path, c.mode)
		}
	}
}

func TestPageURL(t *testing.T) {
	movies := target{base: "https://x", path: moviesPath, mode: modeMovies}
	if got := movies.pageURL(2); got != "https://x"+moviesPath+"?studio=95763&page=2" {
		t.Errorf("movies page URL = %q", got)
	}
	clips := target{base: "https://x", path: newestPath}
	if got := clips.pageURL(1); got != "https://x"+newestPath+"?page=1" {
		t.Errorf("clips page URL = %q", got)
	}
}

func TestPatternsCoverModes(t *testing.T) {
	s := New()
	for _, u := range []string{
		"https://www.conorcoxxx.com/watch-newest-concoxxxion-movies.html",
		"https://www.conorcoxxx.com/648930/conor-coxxx-streaming-pornstar-videos.html",
		"https://hornyhousehold.com/scenes/655579/melanie-hicks-streaming-pornstar-videos.html",
	} {
		if !s.MatchesURL(u) || scraper.URLLooksUnhandled(s, u) {
			t.Errorf("%s not advertised", u)
		}
	}
}

func TestParseMinutes(t *testing.T) {
	cases := map[string]int{"44 min": 44, "\n\t1 h 3 min\n": 63, "2 hrs. 18 mins.": 138, "1 hrs.": 60, "": 0}
	for in, want := range cases {
		if got := parseMinutes(in); got != want {
			t.Errorf("parseMinutes(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestParseMovies(t *testing.T) {
	items := parseMovies(readFixture(t, "movies.html"), "https://www.conorcoxxx.com")
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}
	got := items[0]
	if got.id != "movie-5136756" {
		t.Errorf("id = %q", got.id)
	}
	if got.url != "https://www.conorcoxxx.com/5136756/step-mommys-forbidden-cravings-streaming-porn-videos.html" {
		t.Errorf("url = %q", got.url)
	}
	if got.title != "Step-Mommy's Forbidden Cravings" {
		t.Errorf("title = %q", got.title)
	}
	if got.thumb != "https://imgs4cdn.adultempire.com/movie/5094446?w=500" {
		t.Errorf("thumb = %q", got.thumb)
	}
	if items[1].id != "movie-5123672" || items[1].title != "The Seduction of Super Slut" {
		t.Errorf("second item = %+v", items[1])
	}
}

func TestApplyMovieDetail(t *testing.T) {
	scene := models.Scene{ID: "movie-5136756", Studio: defaultStudio}
	applyDetail(&scene, string(readFixture(t, "movie_detail.html")))

	clip := models.Scene{ID: "1802216"}
	applyDetail(&clip, string(readFixture(t, "movie_detail.html")))
	if !slices.Equal(clip.Performers, []string{"Adara Jordin", "Chanel Preston"}) {
		t.Errorf("clip read the scene list: %v", clip.Performers)
	}

	if scene.Title != "Step-Mommy's Forbidden Cravings" {
		t.Errorf("Title = %q", scene.Title)
	}
	if want := time.Date(2026, time.September, 18, 0, 0, 0, 0, time.UTC); !scene.Date.Equal(want) {
		t.Errorf("Date = %v, want %v", scene.Date, want)
	}
	if scene.Duration != 138*60 {
		t.Errorf("Duration = %d", scene.Duration)
	}
	if scene.Director != "Conor Coxxx" || scene.Studio != "Concoxxxion" {
		t.Errorf("Director = %q, Studio = %q", scene.Director, scene.Studio)
	}
	if !strings.HasPrefix(scene.Description, "Conor becomes the object") {
		t.Errorf("Description = %q", scene.Description)
	}
	if want := []string{"Adara Jordin", "Chanel Preston", "Conor Coxxx"}; !slices.Equal(scene.Performers, want) {
		t.Errorf("Performers = %v, want %v", scene.Performers, want)
	}
	if want := []string{"4K Ultra HD", "Big Dicks", "Cougars"}; !slices.Equal(scene.Tags, want) {
		t.Errorf("Tags = %v, want %v", scene.Tags, want)
	}
}

func TestParsePerformerPage(t *testing.T) {
	items := parseListing(readFixture(t, "performer.html"), "https://www.conorcoxxx.com")
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}
	if items[0].id != "1797580" || items[0].minutes != 44 || !slices.Equal(items[0].performers, []string{"Lucy Foxx"}) {
		t.Errorf("first = %+v", items[0])
	}
	if items[1].minutes != 63 || !slices.Equal(items[1].performers, []string{"Selena Lust", "Conor Coxxx"}) {
		t.Errorf("second = %+v", items[1])
	}
}

func TestParseListing(t *testing.T) {
	items := parseListing(readFixture(t, "listing_hh.html"), "https://hornyhousehold.com")
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3", len(items))
	}
	got := items[0]
	if got.id != "1804879" {
		t.Errorf("id = %q", got.id)
	}
	if got.url != "https://hornyhousehold.com/1804879/horny-household-swinger-stepsister-secret-takes-her-stepbrothers-huge-cock-streaming-scene-video.html" {
		t.Errorf("url = %q", got.url)
	}
	if got.title != "Swinger Stepsister Secret Takes Her StepBrother's Huge Cock" {
		t.Errorf("title = %q", got.title)
	}
	if !slices.Equal(got.performers, []string{"Nickey Huntsman"}) {
		t.Errorf("performers = %v", got.performers)
	}
	if got.minutes != 44 {
		t.Errorf("minutes = %d", got.minutes)
	}
	if got.thumb != "https://imgs4cdn.adultempire.com/frame/5136199?w=700&tc=1120" {
		t.Errorf("thumb = %q", got.thumb)
	}

	cc := parseListing(readFixture(t, "listing_cc.html"), "https://www.conorcoxxx.com")
	if len(cc) != 3 || cc[0].id != "1802241" || !strings.Contains(cc[0].url, "/concoxxxion-") {
		t.Errorf("conor listing parsed wrong: %+v", cc)
	}
}

func TestParseListingEmpty(t *testing.T) {
	if items := parseListing([]byte(`<html></html>`), "x"); len(items) != 0 {
		t.Errorf("got %d items, want 0", len(items))
	}
}

func TestApplyDetail(t *testing.T) {
	scene := models.Scene{Studio: defaultStudio}
	applyDetail(&scene, string(readFixture(t, "detail.html")))

	if scene.Title != "Swinger Stepsister Secret Takes Her StepBrother's Huge Cock" {
		t.Errorf("Title = %q", scene.Title)
	}
	if want := time.Date(2026, time.October, 12, 0, 0, 0, 0, time.UTC); !scene.Date.Equal(want) {
		t.Errorf("Date = %v, want %v", scene.Date, want)
	}
	if scene.Duration != 44*60 {
		t.Errorf("Duration = %d", scene.Duration)
	}
	if scene.Director != "Conor Coxxx" {
		t.Errorf("Director = %q", scene.Director)
	}
	if scene.Studio != "Horny Household" {
		t.Errorf("Studio = %q", scene.Studio)
	}
	if !strings.HasPrefix(scene.Description, "The scene opens with Nickey naked") {
		t.Errorf("Description = %q", scene.Description)
	}
	if !slices.Equal(scene.Performers, []string{"Nickey Huntsman"}) {
		t.Errorf("Performers = %v", scene.Performers)
	}
	if !slices.Contains(scene.Tags, "Big Boobs") || !slices.Contains(scene.Tags, "Rimming") {
		t.Errorf("Tags = %v", scene.Tags)
	}
}

func TestCleanText(t *testing.T) {
	cases := map[string]string{
		"\n\t\t\tNickey Huntsman\n\t": "Nickey Huntsman",
		"A &amp; B":                   "A & B",
		"":                            "",
	}
	for in, want := range cases {
		if got := cleanText(in); got != want {
			t.Errorf("cleanText(%q) = %q, want %q", in, got, want)
		}
	}
}

// ---- end-to-end ----

func serve(t *testing.T, listing string, paths *[]string) *httptest.Server {
	t.Helper()
	list := readFixture(t, listing)
	detail := readFixture(t, "detail.html")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("ageConfirmed"); err != nil || c.Value != "true" {
			http.Redirect(w, r, "/AgeConfirmation", http.StatusFound)
			return
		}
		if strings.HasSuffix(r.URL.Path, "-streaming-scene-video.html") {
			_, _ = w.Write(detail)
			return
		}
		if paths != nil {
			*paths = append(*paths, r.URL.Path)
		}
		if r.URL.Query().Get("page") == "1" {
			_, _ = w.Write(list)
			return
		}
		_, _ = fmt.Fprint(w, `<html><body></body></html>`)
	}))
	t.Cleanup(srv.Close)
	orig := siteBase
	siteBase = srv.URL
	t.Cleanup(func() { siteBase = orig })
	return srv
}

func TestListScenesHornyHousehold(t *testing.T) {
	var paths []string
	srv := serve(t, "listing_hh.html", &paths)
	s := New()
	s.Client = srv.Client()

	studioURL := "https://hornyhousehold.com/"
	ch, err := s.ListScenes(context.Background(), studioURL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes := testutil.CollectScenes(t, ch)
	if len(scenes) != 3 {
		t.Fatalf("got %d scenes, want 3", len(scenes))
	}
	if paths[0] != newestPath {
		t.Errorf("listing path = %q", paths[0])
	}
	sc := scenes[0]
	if sc.ID != "1804879" || sc.SiteID != siteID || sc.StudioURL != studioURL || sc.Studio != "Horny Household" {
		t.Errorf("scene = %+v", sc)
	}
	if !strings.HasPrefix(sc.URL, srv.URL+"/1804879/") {
		t.Errorf("URL = %q", sc.URL)
	}
	if sc.Date.IsZero() || sc.Duration != 44*60 || sc.Description == "" || len(sc.Tags) == 0 || sc.Thumbnail == "" || sc.ScrapedAt.IsZero() {
		t.Errorf("scene incomplete: %+v", sc)
	}
}

func TestListScenesConorChannelPaths(t *testing.T) {
	for _, path := range []string{"/conor-coxxx-clips.html", "/horny-household-clips.html", ""} {
		var paths []string
		srv := serve(t, "listing_cc.html", &paths)
		s := New()
		s.Client = srv.Client()

		studioURL := "https://www.conorcoxxx.com" + path
		ch, err := s.ListScenes(context.Background(), studioURL, scraper.ListOpts{})
		if err != nil {
			t.Fatal(err)
		}
		scenes := testutil.CollectScenes(t, ch)
		if len(scenes) != 3 || scenes[0].StudioURL != studioURL {
			t.Fatalf("%q: got %d scenes", path, len(scenes))
		}
		want := path
		if want == "" {
			want = "/conor-coxxx-clips.html"
		}
		if paths[0] != want {
			t.Errorf("%q: listing path = %q, want %q", path, paths[0], want)
		}
	}
}

func TestDetailFailureIsNotFatal(t *testing.T) {
	list := readFixture(t, "listing_hh.html")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "-streaming-scene-video.html") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("page") == "1" {
			_, _ = w.Write(list)
			return
		}
		_, _ = fmt.Fprint(w, `<html></html>`)
	}))
	defer srv.Close()
	orig := siteBase
	siteBase = srv.URL
	defer func() { siteBase = orig }()

	s := New()
	s.Client = srv.Client()
	ch, err := s.ListScenes(context.Background(), "https://hornyhousehold.com/", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var scenes []models.Scene
	errs := 0
	for r := range ch {
		if r.Err != nil {
			errs++
		}
		if r.Kind == scraper.KindScene {
			if !r.Scene.DetailMissing {
				t.Errorf("scene %s not marked detailMissing", r.Scene.ID)
			}
			scenes = append(scenes, r.Scene)
		}
	}
	if len(scenes) != 3 || errs != 3 {
		t.Fatalf("got %d scenes, %d errors, want 3 and 3", len(scenes), errs)
	}
	for _, sc := range scenes {
		if sc.Title == "" || len(sc.Performers) == 0 || sc.Duration == 0 {
			t.Errorf("scene %s lost its card data", sc.ID)
		}
	}
}

func TestKnownSceneStopsAfterPageWithoutDetail(t *testing.T) {
	list := readFixture(t, "listing_hh.html")
	var mu sync.Mutex
	var detailPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "-streaming-scene-video.html") {
			mu.Lock()
			detailPaths = append(detailPaths, r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("page") == "1" {
			_, _ = w.Write(list)
			return
		}
		t.Errorf("walk went past page 1: %s", r.URL)
	}))
	defer srv.Close()
	orig := siteBase
	siteBase = srv.URL
	defer func() { siteBase = orig }()

	items := parseListing(list, srv.URL)
	known := map[scraper.SceneKey]bool{{SiteID: siteID, ID: items[0].id}: true}
	s := New()
	s.Client = srv.Client()
	ch, err := s.ListScenes(context.Background(), "https://hornyhousehold.com/", scraper.ListOpts{KnownScenes: known})
	if err != nil {
		t.Fatal(err)
	}
	n, stopped := 0, false
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			n++
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	if n != len(items)-1 || !stopped {
		t.Errorf("scenes=%d stopped=%v, want %d and true (page finished, then stop)", n, stopped, len(items)-1)
	}
	for _, p := range detailPaths {
		if strings.Contains(p, "/"+items[0].id+"/") {
			t.Errorf("detail fetched for known scene: %s", p)
		}
	}
}

func TestContextCancellation(t *testing.T) {
	srv := serve(t, "listing_hh.html", nil)
	s := New()
	s.Client = srv.Client()

	ctx, cancel := context.WithCancel(context.Background())
	ch, err := s.ListScenes(ctx, "https://hornyhousehold.com/", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range ch {
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("channel did not close after context cancellation")
	}
}

func serveMode(t *testing.T, listing, detail, detailSuffix string, queries *[]string) *httptest.Server {
	t.Helper()
	list := readFixture(t, listing)
	det := readFixture(t, detail)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("ageConfirmed"); err != nil || c.Value != "true" {
			http.Redirect(w, r, "/AgeConfirmation", http.StatusFound)
			return
		}
		if strings.HasSuffix(r.URL.Path, detailSuffix) {
			_, _ = w.Write(det)
			return
		}
		*queries = append(*queries, r.URL.Path+"?"+r.URL.RawQuery)
		if r.URL.Query().Get("page") == "1" {
			_, _ = w.Write(list)
			return
		}
		_, _ = fmt.Fprint(w, `<html><body></body></html>`)
	}))
	t.Cleanup(srv.Close)
	orig := siteBase
	siteBase = srv.URL
	t.Cleanup(func() { siteBase = orig })
	return srv
}

func TestListScenesMovies(t *testing.T) {
	var queries []string
	srv := serveMode(t, "movies.html", "movie_detail.html", "-streaming-porn-videos.html", &queries)
	s := New()
	s.Client = srv.Client()

	studioURL := "https://www.conorcoxxx.com/watch-newest-concoxxxion-movies.html"
	ch, err := s.ListScenes(context.Background(), studioURL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes := testutil.CollectScenes(t, ch)
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2", len(scenes))
	}
	if queries[0] != moviesPath+"?studio=95763&page=1" {
		t.Errorf("first listing request = %q", queries[0])
	}
	sc := scenes[0]
	if sc.ID != "movie-5136756" || sc.StudioURL != studioURL || !strings.HasPrefix(sc.URL, srv.URL+"/5136756/") {
		t.Errorf("scene = %+v", sc)
	}
	if sc.Date.IsZero() || sc.Duration != 138*60 || len(sc.Tags) == 0 || len(sc.Performers) == 0 || sc.Thumbnail == "" {
		t.Errorf("scene incomplete: %+v", sc)
	}
}

func TestListScenesPerformer(t *testing.T) {
	var queries []string
	srv := serveMode(t, "performer.html", "detail.html", "-streaming-scene-video.html", &queries)
	s := New()
	s.Client = srv.Client()

	studioURL := "https://www.conorcoxxx.com/648930/conor-coxxx-streaming-pornstar-videos.html"
	ch, err := s.ListScenes(context.Background(), studioURL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes := testutil.CollectScenes(t, ch)
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2", len(scenes))
	}
	if queries[0] != "/scenes/648930/conor-coxxx-streaming-pornstar-videos.html?page=1" {
		t.Errorf("first listing request = %q", queries[0])
	}
	if scenes[0].ID != "1797580" || scenes[0].StudioURL != studioURL || scenes[0].Date.IsZero() {
		t.Errorf("scene = %+v", scenes[0])
	}
}
