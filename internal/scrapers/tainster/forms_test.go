package tainster

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

// Every advertised sinx.com / madsexparty.com form must make its own first
// request; none may fall through to the whole catalogue.
func TestAdvertisedFormsRequestTheirOwnFirstPage(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		switch {
		case strings.HasPrefix(r.URL.Path, "/channel/"):
			_, _ = fmt.Fprint(w, subChannelHTML)
		case strings.Contains(r.URL.Path, "/movie/"):
			_, _ = fmt.Fprint(w, detailHTML)
		default:
			_, _ = fmt.Fprint(w, listingHTML)
		}
	}))
	defer ts.Close()

	forms := []struct{ url, first string }{
		{"https://www.sinx.com/", "/videos/all"},
		{"https://www.sinx.com/videos/all", "/videos/all"},
		{"https://www.sinx.com/Backstage-Bangers", "/Backstage-Bangers"},
		{"https://www.sinx.com/channel/Backstage-Bangers/all", "/channel/Backstage-Bangers/all"},
		{"https://www.sinx.com/girls/40-Jane-Doe", "/girls/40-Jane-Doe"},
		{"https://www.sinx.com/tag/1-party", "/tag/1-party"},
		{"https://www.madsexparty.com/", "/channel/Mad-Sex-Party/all"},
		{"https://madsexparty.com", "/channel/Mad-Sex-Party/all"},
		{"https://www.madsexparty.com/videos/all", "/videos/all"},
	}
	s := New()
	if !s.MatchesURL("https://www.madsexparty.com/") {
		t.Fatal("madsexparty.com not matched")
	}
	for _, f := range forms {
		mu.Lock()
		paths = nil
		mu.Unlock()
		res := scrapeURL(t, ts, f.url, scraper.ListOpts{})
		mu.Lock()
		got := append([]string(nil), paths...)
		mu.Unlock()
		if len(got) == 0 || got[0] != f.first {
			t.Errorf("%s: first request %v, want %s", f.url, got, f.first)
		}
		if kinds(res, scraper.KindScene) == 0 || kinds(res, scraper.KindError) != 0 {
			t.Errorf("%s: scenes=%d errors=%d", f.url, kinds(res, scraper.KindScene), kinds(res, scraper.KindError))
		}
	}
}

func TestMadSexPartyUnadvertisedPathIsAnErrorWithoutRequests(t *testing.T) {
	var n int
	var mu sync.Mutex
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		mu.Unlock()
	}))
	defer ts.Close()
	res := scrapeURL(t, ts, "https://www.madsexparty.com/girls/40-Jane-Doe", scraper.ListOpts{})
	mu.Lock()
	defer mu.Unlock()
	if n != 0 || kinds(res, scraper.KindScene) != 0 || kinds(res, scraper.KindError) != 1 {
		t.Errorf("requests=%d results=%+v", n, res)
	}
}

func TestPatternsListEverySinxAndMadSexPartyForm(t *testing.T) {
	have := map[string]bool{}
	for _, p := range New().Patterns() {
		have[p] = true
	}
	for _, p := range []string{
		"sinx.com/", "sinx.com/videos/all", "sinx.com/{channel}",
		"sinx.com/channel/{series}/all", "sinx.com/girls/{id}-{slug}",
		"sinx.com/tag/{id}-{slug}", "madsexparty.com/", "madsexparty.com/videos/all",
	} {
		if !have[p] {
			t.Errorf("Patterns() lacks %q", p)
		}
	}
}
