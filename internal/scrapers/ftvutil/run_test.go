package ftvutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

const listingHTML = `<div class="ModelContainer">
<div class="ModelName"><h2>Cara</h2></div>
<div class="UpdateDate"><h3>Mar 10, 2026</h3></div>
<div class="VideoTime"><h3>30 mins</h3></div>
<div class="Tags"><img src="updatesCategories/a.png" title="Tag A - x" /></div>
<div class="Model"><a href="/update/cara-3.html"><img class="ModelPhotoWide" src="https://cdn.test/cara.jpg" /></a>
<div class="Bio"><p>Cara bio.</p></div></div>
</div><!-- ModelContainer -->`

const detailHTML = `<title>%s on FTVGirls.com Released Jan 2, 2026!</title>`

type ftvServer struct {
	mu   sync.Mutex
	hits map[string]int
}

func newFTV(t *testing.T, detail func(path string, w http.ResponseWriter)) (*Scraper, *ftvServer) {
	t.Helper()
	fs := &ftvServer{hits: map[string]int{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fs.mu.Lock()
		fs.hits[r.URL.Path]++
		fs.mu.Unlock()
		if r.URL.Path == "/updates.html" {
			_, _ = w.Write([]byte(listingHTML))
			return
		}
		detail(r.URL.Path, w)
	}))
	t.Cleanup(srv.Close)
	s := New(SiteConfig{SiteID: "ftvgirls", Domain: "ftvgirls.com", Studio: "FTV Girls"})
	s.Base = srv.URL
	return s, fs
}

func collect(t *testing.T, s *Scraper, opts scraper.ListOpts) []scraper.SceneResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ch, err := s.ListScenes(ctx, s.Base+"/updates.html", opts)
	if err != nil {
		t.Fatal(err)
	}
	var all []scraper.SceneResult
	for r := range ch {
		all = append(all, r)
	}
	return all
}

func okDetail(path string, w http.ResponseWriter) {
	var id int
	_, _ = fmt.Sscanf(path, "/update/x-%d.html", &id)
	_, _ = fmt.Fprintf(w, detailHTML, fmt.Sprintf("Girl%d", id))
}

func TestRun_KnownScenesStopWithoutDetailRequest(t *testing.T) {
	s, fs := newFTV(t, okDetail)
	opts := scraper.ListOpts{
		Workers: 1,
		KnownScenes: map[scraper.SceneKey]bool{
			{SiteID: "ftvgirls", ID: "2"}: true,
		},
	}
	var scenes int
	var stopped bool
	for _, r := range collect(t, s, opts) {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	if scenes != 1 || !stopped {
		t.Errorf("scenes=%d stopped=%v, want 1 scene and StoppedEarly", scenes, stopped)
	}
	for _, p := range []string{"/update/x-2.html", "/update/x-1.html"} {
		if fs.hits[p] != 0 {
			t.Errorf("%s requested %d times, want 0", p, fs.hits[p])
		}
	}
}

func TestRun_FailedDetailKeepsListingScene(t *testing.T) {
	s, _ := newFTV(t, func(path string, w http.ResponseWriter) {
		if path == "/update/x-3.html" {
			_, _ = w.Write([]byte("<html></html>"))
			return
		}
		okDetail(path, w)
	})
	opts := scraper.ListOpts{
		Workers:     1,
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "ftvgirls", ID: "2"}: true},
	}
	var got *scraper.SceneResult
	for _, r := range collect(t, s, opts) {
		if r.Kind == scraper.KindScene {
			got = &r
		}
	}
	if got == nil {
		t.Fatal("no scene for the card whose detail failed")
	}
	sc := got.Scene
	if got.Err == nil || !sc.DetailMissing {
		t.Errorf("err=%v detailMissing=%v, want both set", got.Err, sc.DetailMissing)
	}
	if sc.Title != "Cara" || sc.Duration != 1800 || sc.Thumbnail != "https://cdn.test/cara.jpg" ||
		sc.Description != "Cara bio." || len(sc.Tags) != 1 || sc.Date.IsZero() {
		t.Errorf("listing fields lost: %+v", sc)
	}
}

func TestRun_FailedDetailOutsideListingIsErrorOnly(t *testing.T) {
	s, _ := newFTV(t, func(path string, w http.ResponseWriter) {
		if path == "/update/x-2.html" {
			http.NotFound(w, nil)
			return
		}
		okDetail(path, w)
	})
	opts := scraper.ListOpts{
		Workers:     1,
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "ftvgirls", ID: "1"}: true},
	}
	var scenes, errs int
	for _, r := range collect(t, s, opts) {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			errs++
		}
	}
	if scenes != 1 || errs != 1 {
		t.Errorf("scenes=%d errors=%d, want 1 and 1", scenes, errs)
	}
}
