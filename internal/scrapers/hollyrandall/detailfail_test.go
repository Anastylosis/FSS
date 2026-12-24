package hollyrandall

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

// A scene whose own page fails has neither ID nor title: one error, no scene,
// and the other scene still arrives.
func TestDetailFailureIsReported(t *testing.T) {
	orig := siteBase
	defer func() { siteBase = orig }()
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "updates_1_p.html"):
			_, _ = fmt.Fprint(w, listingHTML(ts.URL))
		case strings.Contains(r.URL.Path, "built-for-speed"):
			_, _ = fmt.Fprint(w, detailHTML("8514", "Built for Speed", "Angela.", "AngelaWhite", "Angela White"))
		case strings.Contains(r.URL.Path, "festival-vibes"):
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = fmt.Fprint(w, `<html><body></body></html>`)
		}
	}))
	defer ts.Close()
	siteBase = ts.URL

	s := &Scraper{Client: ts.Client()}
	ch, err := s.ListScenes(context.Background(), "studioURL", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	errs := 0
	for r := range ch {
		if r.Err != nil {
			errs++
		}
		if r.Kind == scraper.KindScene {
			ids = append(ids, r.Scene.ID)
		}
	}
	if len(ids) != 1 || ids[0] != "8514" {
		t.Errorf("scenes = %v, want [8514]", ids)
	}
	if errs != 1 {
		t.Errorf("errors = %d, want 1", errs)
	}
}

// A page whose every detail fails must not end the walk: page 2 is fetched.
func TestAllDetailsFailingPageDoesNotEndWalk(t *testing.T) {
	orig := siteBase
	defer func() { siteBase = orig }()
	card := func(base, id, slug string) string {
		return fmt.Sprintf(`<div class="latestUpdateB" data-setid="%s"><a href="%s/scenes/%s_vids.html"></a>{"TSU":"2025-10-06 11:39:44"}</div>`, id, base, slug)
	}
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "updates_1_p.html"):
			_, _ = fmt.Fprint(w, card(ts.URL, "1", "bad-one")+card(ts.URL, "2", "bad-two"))
		case strings.Contains(r.URL.Path, "updates_2_p.html"):
			_, _ = fmt.Fprint(w, card(ts.URL, "3", "good-one")+card(ts.URL, "4", "good-two"))
		case strings.Contains(r.URL.Path, "bad-"):
			w.WriteHeader(http.StatusNotFound)
		case strings.Contains(r.URL.Path, "good-one"):
			_, _ = fmt.Fprint(w, detailHTML("9001", "Good One", "d", "A", "A"))
		case strings.Contains(r.URL.Path, "good-two"):
			_, _ = fmt.Fprint(w, detailHTML("9002", "Good Two", "d", "B", "B"))
		default:
			_, _ = fmt.Fprint(w, `<html><body></body></html>`)
		}
	}))
	defer ts.Close()
	siteBase = ts.URL

	s := &Scraper{Client: ts.Client()}
	ch, err := s.ListScenes(context.Background(), "studioURL", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	errs := 0
	for r := range ch {
		if r.Err != nil {
			errs++
		}
		if r.Kind == scraper.KindScene {
			ids = append(ids, r.Scene.ID)
		}
	}
	if len(ids) != 2 || ids[0] != "9001" || ids[1] != "9002" {
		t.Errorf("scenes = %v, want [9001 9002]", ids)
	}
	if errs != 2 {
		t.Errorf("errors = %d, want 2", errs)
	}
}
