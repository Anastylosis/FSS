package aventertainments

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func read(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestMatchesAndParseStudioURL(t *testing.T) {
	s := New()
	cases := map[string]string{
		"https://www.aventertainments.com/dvd/studio?lang=1&cat=29&studio=768":                       "768",
		"https://www.aventertainments.com/dvd/studio?lang=1&culture=en-US&cat=29&studio=493":         "493",
		"https://www.aventertainments.com/29/768/1/studio_products":                                  "768",
		"https://www.aventertainments.com/studio_products.aspx?StudioID=418&Dept_ID=29&languageID=1": "418",
	}
	for u, want := range cases {
		if !s.MatchesURL(u) {
			t.Errorf("no match: %s", u)
			continue
		}
		if got, _, _ := parseStudioURL(u); got != want {
			t.Errorf("%s: studio = %q, want %q", u, got, want)
		}
	}
	for _, u := range []string{
		"https://www.aventertainments.com/ppv/studio?studio=60&lang=1&culture=en-US&v=1",
		"https://www.aventertainments.com/",
		"https://example.com/dvd/studio?studio=1",
	} {
		if s.MatchesURL(u) {
			t.Errorf("unexpected match: %s", u)
		}
	}
}

func TestParseCards(t *testing.T) {
	cards := parseCards(read(t, "studio.html"))
	if len(cards) != 3 {
		t.Fatalf("cards = %d", len(cards))
	}
	if cards[0].id != "162891" || !strings.HasPrefix(cards[0].title, "CATWALK POISON GCDV 006") ||
		!strings.HasSuffix(cards[0].thumb, "dvd1gcdv-006.webp") || cards[0].price != 24.50 {
		t.Errorf("card = %+v", cards[0])
	}
}

func TestToScene(t *testing.T) {
	c := parseCards(read(t, "studio.html"))[0]
	sc := toScene(c, string(read(t, "detail.html")), "https://x/detail", "u", time.Now())
	if len(sc.Performers) != 4 || sc.Performers[0] != "Ryu Enami" || sc.Studio != "CATWALK" || sc.Series != "CATWALK POISON GCDV" {
		t.Errorf("Performers/Studio/Series = %v %q %q", sc.Performers, sc.Studio, sc.Series)
	}
	if !sc.Date.Equal(time.Date(2026, 10, 17, 0, 0, 0, 0, time.UTC)) || sc.Duration != 113*60 {
		t.Errorf("Date/Duration = %v %d", sc.Date, sc.Duration)
	}
	if len(sc.Tags) == 0 || sc.Tags[0] != "3P" || sc.LowestPrice != 24.50 {
		t.Errorf("Tags/Price = %v %v", sc.Tags, sc.LowestPrice)
	}
	for _, tag := range sc.Tags {
		if tag == "New Release" {
			t.Error("store-only tag kept")
		}
	}
}

func TestListScenesWalksPagesAndSkipsKnownDetails(t *testing.T) {
	list, detail := read(t, "studio.html"), read(t, "detail.html")
	var details atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dvd/studio":
			if r.URL.Query().Get("studio") != "768" {
				http.NotFound(w, r)
				return
			}
			if r.URL.Query().Get("page") == "1" {
				_, _ = w.Write(list)
				return
			}
			_, _ = w.Write([]byte("<html></html>"))
		case "/dvd/detail":
			details.Add(1)
			_, _ = w.Write(detail)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := siteBase
	siteBase = srv.URL
	defer func() { siteBase = old }()

	known := map[string]bool{"161710": true}
	ch, err := New().ListScenes(context.Background(), "https://www.aventertainments.com/29/768/1/studio_products", scraper.ListOpts{KnownIDs: known})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			n++
			if r.Scene.Studio != "CATWALK" {
				t.Errorf("scene = %+v", r.Scene)
			}
		case scraper.KindError:
			t.Fatal(r.Err)
		}
	}
	if n != 2 || details.Load() != 2 {
		t.Errorf("scenes = %d, detail fetches = %d (known scene must not be fetched)", n, details.Load())
	}
}

func TestKnownRoundTrip(t *testing.T) {
	list, detail := read(t, "studio.html"), read(t, "detail.html")
	var mu sync.Mutex
	details := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dvd/studio":
			if r.URL.Query().Get("page") == "1" {
				_, _ = w.Write(list)
				return
			}
			_, _ = w.Write([]byte("<html></html>"))
		case "/dvd/detail":
			mu.Lock()
			details[r.URL.Query().Get("pro")]++
			mu.Unlock()
			_, _ = w.Write(detail)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := siteBase
	siteBase = srv.URL
	defer func() { siteBase = old }()

	run := func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		mu.Lock()
		clear(details)
		mu.Unlock()
		return New().ListScenes(context.Background(), "https://www.aventertainments.com/29/768/1/studio_products", o)
	}
	first := testutil.KnownRoundTrip(t, run, scraper.ListOpts{})

	// The last run knew first[0]: its detail must not be requested, and the
	// other cards on the page must each be fetched once.
	mu.Lock()
	defer mu.Unlock()
	if details[first[0].ID] != 0 {
		t.Errorf("detail requested for known scene %s: %v", first[0].ID, details)
	}
	if len(details) != len(first)-1 {
		t.Errorf("one known: %d detail requests, want %d", len(details), len(first)-1)
	}
}

func TestBotCheckKeepsListingScenesAndStopsDetailRequests(t *testing.T) {
	list := read(t, "studio.html")
	var details atomic.Int32
	gateList := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/cart/verifybot":
			_, _ = w.Write([]byte("<h2>I am not a robot</h2>"))
		case r.URL.Path == "/dvd/detail" || gateList:
			details.Add(1)
			http.Redirect(w, r, "/cart/verifybot?lang=1", http.StatusFound)
		case r.URL.Query().Get("page") == "1":
			_, _ = w.Write([]byte(`<h2>CATWALK <small-xs class="font-italic">(590 Matches)</small-xs></h2>`))
			_, _ = w.Write(list)
		}
	}))
	defer srv.Close()
	old := siteBase
	siteBase = srv.URL
	defer func() { siteBase = old }()

	run := func() (scenes, errs int) {
		ch, err := New().ListScenes(context.Background(), "https://www.aventertainments.com/29/768/1/studio_products", scraper.ListOpts{Workers: 1})
		if err != nil {
			t.Fatal(err)
		}
		for r := range ch {
			switch r.Kind {
			case scraper.KindScene:
				scenes++
				if !r.Scene.DetailMissing || !errors.Is(r.Err, errBotCheck) || r.Scene.Studio != "CATWALK" || r.Scene.Title == "" {
					t.Errorf("scene = %+v err = %v", r.Scene, r.Err)
				}
			case scraper.KindError:
				errs++
				if !errors.Is(r.Err, errBotCheck) {
					t.Errorf("error = %v", r.Err)
				}
			}
		}
		return scenes, errs
	}
	if scenes, errs := run(); scenes != 3 || errs != 0 || details.Load() != 1 {
		t.Errorf("scenes = %d errs = %d detail requests = %d, want 3, 0 and 1", scenes, errs, details.Load())
	}
	gateList = true
	if scenes, errs := run(); scenes != 0 || errs != 1 {
		t.Errorf("gated listing: scenes = %d errs = %d", scenes, errs)
	}
}
