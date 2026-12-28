package elxupdateutil

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func modelSite() SiteConfig {
	return SiteConfig{SiteID: "melaniehicksxxx", Domain: "melaniehicksxxx.com", StudioName: "Melanie Hicks XXX", BareHost: true, ModelPages: true}
}

func TestParseModelCards(t *testing.T) {
	items, raw := parseModelCards(readFixture(t, "model_page1.html"))
	if raw != 2 || len(items) != 2 {
		t.Fatalf("raw=%d items=%d, want 2 and 2", raw, len(items))
	}
	v, p := items[0], items[1]
	if v.id != "Texts_That_Made_Me_Do_It" || v.photo {
		t.Errorf("video card: id=%q photo=%v", v.id, v.photo)
	}
	if !strings.HasPrefix(v.title, "Texts That Made Me Do It") || v.date != "09/25/2026" || v.duration != 480 {
		t.Errorf("video card: title=%q date=%q duration=%d", v.title, v.date, v.duration)
	}
	if len(v.performers) != 1 || v.performers[0] != "Melanie Hicks" {
		t.Errorf("performers = %v", v.performers)
	}
	if !p.photo {
		t.Errorf("photo set %q not marked", p.id)
	}
}

func TestModelURLs(t *testing.T) {
	c := modelSite()
	cases := map[string]string{
		"https://melaniehicksxxx.com/models/melanie-hicks.html": "melanie-hicks",
		"https://melaniehicksxxx.com/models/models.html":        "",
		"https://melaniehicksxxx.com/categories/movies.html":    "",
	}
	for u, want := range cases {
		if got := c.model(u); got != want {
			t.Errorf("model(%q) = %q, want %q", u, got, want)
		}
	}
	c.ModelPages = false
	if c.model("https://melaniehicksxxx.com/models/melanie-hicks.html") != "" {
		t.Error("model page accepted without ModelPages")
	}
	if got := New(modelSite()).Patterns(); got[len(got)-1] != "melaniehicksxxx.com/models/{model}.html" {
		t.Errorf("Patterns() = %v", got)
	}
}

// modelServer serves the model page, sets.php page 2, an empty page 3, and
// any detail page.
func modelServer(t *testing.T) (*Scraper, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var reqs []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reqs = append(reqs, r.URL.RequestURI())
		mu.Unlock()
		rewrite := func(name string) []byte {
			return []byte(strings.ReplaceAll(string(readFixture(t, name)), "https://melaniehicksxxx.com", srv.URL))
		}
		switch {
		case r.URL.Path == "/models/melanie-hicks.html":
			_, _ = w.Write(rewrite("model_page1.html"))
		case r.URL.Path == "/sets.php" && r.URL.Query().Get("id") == "7" && r.URL.Query().Get("page") == "2":
			_, _ = w.Write(rewrite("model_page2.html"))
		case r.URL.Path == "/sets.php":
			_, _ = w.Write([]byte("<html><body></body></html>"))
		case strings.HasPrefix(r.URL.Path, "/updates/"):
			_, _ = w.Write(rewrite("detail_commented_date.html"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	s := New(modelSite())
	s.base = srv.URL
	s.client = srv.Client()
	return s, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), reqs...)
	}
}

func TestModelPageWalksSetsAndDropsPhotos(t *testing.T) {
	s, reqs := modelServer(t)
	r := drain(t, s, s.base+"/models/melanie-hicks.html", scraper.ListOpts{})
	if len(r.errs) != 0 {
		t.Fatalf("errors: %v", r.errs)
	}
	var ids []string
	for _, sc := range r.scenes {
		ids = append(ids, sc.ID)
	}
	if strings.Join(ids, ",") != "Texts_That_Made_Me_Do_It,First_Time_On_Camera" &&
		strings.Join(ids, ",") != "First_Time_On_Camera,Texts_That_Made_Me_Do_It" {
		t.Errorf("scenes = %v, want the two videos and no photo set", ids)
	}
	var walked []string
	for _, q := range reqs() {
		if !strings.HasPrefix(q, "/updates/") {
			walked = append(walked, q)
		}
	}
	want := "/models/melanie-hicks.html,/sets.php?id=7&page=2,/sets.php?id=7&page=3"
	if strings.Join(walked, ",") != want {
		t.Errorf("listing requests = %v, want %s", walked, want)
	}
}

func TestModelPageStopsAtKnownScene(t *testing.T) {
	s, reqs := modelServer(t)
	r := drain(t, s, s.base+"/models/melanie-hicks.html", scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "melaniehicksxxx", ID: "Texts_That_Made_Me_Do_It"}: true},
	})
	if len(r.scenes) != 0 || !r.stopped {
		t.Errorf("scenes=%d stopped=%v, want 0 and true", len(r.scenes), r.stopped)
	}
	for _, q := range reqs() {
		if strings.HasPrefix(q, "/sets.php") {
			t.Errorf("walked past the known scene's page: %s", q)
		}
	}
}
