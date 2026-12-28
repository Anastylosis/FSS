package petgirls

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

func page(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/main.html")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestMatchesURL(t *testing.T) {
	s := New()
	for u, want := range map[string]bool{
		"https://petgirls.com/main.php":      true,
		"https://www.petgirls.com/":          true,
		"https://petgirls.com":               true,
		"https://petgirls.com/main_jp.php":   false,
		"https://petgirls.com.evil.invalid/": false,
		"https://example.com/main.php":       false,
	} {
		if got := s.MatchesURL(u); got != want {
			t.Errorf("MatchesURL(%q) = %v, want %v", u, got, want)
		}
	}
}

func TestParsePage(t *testing.T) {
	scenes := parsePage(page(t), "https://petgirls.com/main.php", siteBase+"/main.php", time.Now())
	if len(scenes) != 21 {
		t.Fatalf("scenes = %d, want 21", len(scenes))
	}
	byID := map[string]int{}
	for i, sc := range scenes {
		byID[sc.ID] = i
	}
	for _, gone := range []string{"scarlet-catch", "sofia-mirror", "0571", "0543"} {
		if _, ok := byID[gone]; ok {
			t.Errorf("commented-out card %s was parsed", gone)
		}
	}

	f := scenes[0]
	if f.ID != "0614" || f.Title != "Anna - Germ Rag" || !slices.Equal(f.Performers, []string{"Anna"}) {
		t.Errorf("featured = %+v", f)
	}
	if f.Thumbnail != siteBase+"/previews/preview_0614.jpg" || f.Preview != siteBase+"/previews/preview_0614.mp4" {
		t.Errorf("featured media = %q %q", f.Thumbnail, f.Preview)
	}
	if !slices.Equal(f.Tags, []string{"MILF", "dtf", "fake"}) || f.Description == "" {
		t.Errorf("featured tags/desc = %v %q", f.Tags, f.Description)
	}

	c := scenes[byID["0613"]]
	if c.Title != "Tasha - Kitchen Feed" || c.Thumbnail != siteBase+"/promo/0613.jpg" || c.Preview != siteBase+"/previews/preview_0613.mp4" {
		t.Errorf("card = %+v", c)
	}
	if !slices.Equal(c.Tags, []string{"bimbo", "manhandled", "toy", "cat-rub"}) {
		t.Errorf("tags = %v", c.Tags)
	}
	if c.Description != "Dimwit and Bimbo breed Tasha is a Cow breed for the day and takes her turn at the kitchen feed..stuffing her dumb yap and filthy cunt with plastic.." {
		t.Errorf("description = %q", c.Description)
	}

	// Unclosed div, and the link goes to the join page rather than a trailer.
	h := scenes[byID["0190"]]
	if h.Preview != "" || !slices.Equal(h.Performers, []string{"Holly Kiss"}) || h.Description == "" {
		t.Errorf("hall of fame = %+v", h)
	}
	if p := scenes[byID["0468"]].Performers; !slices.Equal(p, []string{"Dani"}) {
		t.Errorf("Pet Dani performers = %v", p)
	}
	if p := scenes[byID["0001"]].Performers; !slices.Equal(p, []string{"Tigerr"}) {
		t.Errorf("Pet Tigerr performers = %v", p)
	}
	if tags := scenes[byID["0603"]].Tags; !slices.Equal(tags, []string{"MILF", "cage", "feed"}) {
		t.Errorf("spaced hashtag = %v", tags)
	}
}

func TestListScenes(t *testing.T) {
	body := page(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The site's cookie test: no cookie, empty page.
		if r.URL.Path != "/main.php" || r.Header.Get("Cookie") != cookieTest {
			return
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	old := siteBase
	siteBase = srv.URL
	defer func() { siteBase = old }()

	ch, err := New().ListScenes(context.Background(), "https://petgirls.com/main.php", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			n++
			if r.Scene.URL != srv.URL+"/main.php" || r.Scene.StudioURL != "https://petgirls.com/main.php" {
				t.Errorf("urls = %q %q", r.Scene.URL, r.Scene.StudioURL)
			}
		case scraper.KindError:
			t.Errorf("error: %v", r.Err)
		}
	}
	if n != 21 {
		t.Errorf("scenes = %d", n)
	}
}

func TestListScenesEmptyPageIsAParseError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	old := siteBase
	siteBase = srv.URL
	defer func() { siteBase = old }()

	ch, _ := New().ListScenes(context.Background(), "https://petgirls.com/", scraper.ListOpts{})
	var errs int
	for r := range ch {
		if r.Kind == scraper.KindScene {
			t.Errorf("unexpected scene %s", r.Scene.ID)
		}
		if r.Kind == scraper.KindError {
			errs++
			if scraper.Classify(r.Err) != scraper.FailureParse {
				t.Errorf("error kind = %v", scraper.Classify(r.Err))
			}
		}
	}
	if errs != 1 {
		t.Errorf("errors = %d", errs)
	}
}
