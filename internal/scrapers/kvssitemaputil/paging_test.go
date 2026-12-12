package kvssitemaputil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestSitemapPaging(t *testing.T) {
	page := func(from, to int) string {
		var sb strings.Builder
		sb.WriteString(`<urlset xmlns:video="http://www.google.com/schemas/sitemap-video/1.1">`)
		for i := from; i <= to; i++ {
			sb.WriteString(`<url><loc>https://x.test/videos/` + strconv.Itoa(i) + `/t/</loc><video:video><video:title>T</video:title></video:video></url>`)
		}
		sb.WriteString(`</urlset>`)
		return sb.String()
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("from_links_videos") {
		case "1":
			_, _ = fmt.Fprint(w, page(1, sitemapPageSize))
		case "2":
			_, _ = fmt.Fprint(w, page(sitemapPageSize+1, sitemapPageSize+3))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := testConfig(srv.URL)
	cfg.PerformerRe = regexp.MustCompile(`(?s)NOMATCH(.*?)NOMATCH`)
	cfg.TagRe = nil
	s := New(cfg)
	s.Client = srv.Client()
	want := sitemapPageSize + 3
	known := map[string]bool{}
	for i := 1; i <= want; i++ {
		known[strconv.Itoa(i)] = true
	}
	_, total := collect(t, s, srv.URL, scraper.ListOpts{KnownIDs: known})
	if total != want {
		t.Errorf("total = %d, want %d", total, want)
	}
}

func fullSitemap() string {
	var sb strings.Builder
	sb.WriteString(`<urlset xmlns:video="http://www.google.com/schemas/sitemap-video/1.1">`)
	for i := 1; i <= sitemapPageSize; i++ {
		sb.WriteString(`<url><loc>https://x.test/videos/` + strconv.Itoa(i) + `/t/</loc><video:video><video:title>T</video:title></video:video></url>`)
	}
	sb.WriteString(`</urlset>`)
	return sb.String()
}

func runPaging(t *testing.T, page2Status int, listingStatus int) (scenes, errs int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models/x/" || r.URL.Path == "/models/x/2/" {
			if r.URL.Path == "/models/x/2/" {
				w.WriteHeader(listingStatus)
				return
			}
			_, _ = fmt.Fprint(w, `<div id="list_videos_common_videos_list"><a href="https://x.test/videos/1/t/">a</a></div>`)
			return
		}
		switch r.URL.Query().Get("from_links_videos") {
		case "1":
			_, _ = fmt.Fprint(w, fullSitemap())
		default:
			w.WriteHeader(page2Status)
		}
	}))
	defer srv.Close()
	cfg := testConfig(srv.URL)
	cfg.PerformerRe = regexp.MustCompile(`(?s)NOMATCH(.*?)NOMATCH`)
	cfg.TagRe = nil
	s := New(cfg)
	s.Client = srv.Client()
	known := map[string]bool{}
	for i := 1; i <= sitemapPageSize; i++ {
		known[strconv.Itoa(i)] = true
	}
	ch, err := s.ListScenes(context.Background(), srv.URL+"/models/x/", scraper.ListOpts{KnownIDs: known})
	if err != nil {
		t.Fatal(err)
	}
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			errs++
		}
	}
	return
}

func TestSitemapPage2FailureIsReported(t *testing.T) {
	if _, errs := runPaging(t, http.StatusInternalServerError, http.StatusNotFound); errs == 0 {
		t.Error("page 2 HTTP 500 ended the walk without an error")
	}
}

func TestSitemapPage2NotFoundEndsQuietly(t *testing.T) {
	if _, errs := runPaging(t, http.StatusNotFound, http.StatusNotFound); errs != 0 {
		t.Errorf("errors = %d, want 0 for a 404 past the end", errs)
	}
}

func TestFilterPage2FailureIsReported(t *testing.T) {
	if _, errs := runPaging(t, http.StatusNotFound, http.StatusInternalServerError); errs == 0 {
		t.Error("filter page 2 HTTP 500 ended the walk without an error")
	}
}
