package elxupdateutil

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestFilteredURLRequestsADifferentFirstPage(t *testing.T) {
	cases := []struct {
		name, url, wantFirst string
	}{
		{"main listing", "https://pawged.com/", "/tour/categories/movies_1_d.html"},
		{"category", "https://pawged.com/tour/categories/PAWG.html", "/tour/categories/PAWG_1_d.html"},
		{"category page 3", "https://pawged.com/tour/categories/PAWG_3_d.html", "/tour/categories/PAWG_1_d.html"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var mu sync.Mutex
			first := ""
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				if first == "" {
					first = r.URL.Path
				}
				mu.Unlock()
				if strings.Contains(r.URL.Path, "/tour/updates/") {
					_, _ = w.Write(serveFixture(t, "detail.html", srv.URL))
					return
				}
				_, _ = w.Write(serveFixture(t, "listing_page1.html", srv.URL))
			}))
			defer srv.Close()
			s := newFor("pawged")
			s.base = srv.URL
			drain(t, s, c.url, scraper.ListOpts{})
			if first != c.wantFirst {
				t.Errorf("first request = %q, want %q", first, c.wantFirst)
			}
		})
	}
}

func TestUpdatesPagingSiteDoesNotAdvertiseCategories(t *testing.T) {
	s := New(SiteConfig{SiteID: "emilybloom", Domain: "emilybloom.com", BareHost: true, UpdatesPaging: true})
	if got := s.Patterns(); len(got) != 1 || got[0] != "emilybloom.com" {
		t.Errorf("Patterns() = %v", got)
	}
	// Still accepted, so a studio stored under such a URL keeps working.
	if !s.MatchesURL("https://emilybloom.com/categories/Anal.html") {
		t.Error("stored category URL no longer accepted")
	}
}
