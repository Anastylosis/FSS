package empirestoreutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func crawlScraper(ts *httptest.Server) *Scraper {
	s := New(SiteConfig{SiteID: "test", Domain: "test.local", StudioName: "Test Studio",
		ListingURL: "/shop-streaming-video-by-scene.html"})
	s.Client = ts.Client()
	return s
}

func drain(out <-chan scraper.SceneResult) (scenes []scraper.SceneResult, errs int, stopped bool) {
	for r := range out {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r)
			if r.Err != nil {
				errs++
			}
		case scraper.KindError:
			errs++
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	return
}

func TestRunSkipsKnownBeforeDetail(t *testing.T) {
	var detailHits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/shop-streaming-video-by-scene.html":
			for _, id := range []string{"100", "200", "300"} {
				_, _ = fmt.Fprintf(w, itemTpl, id, id)
			}
		case strings.HasPrefix(r.URL.Path, "/200/"):
			detailHits.Add(1)
		default:
			_, _ = fmt.Fprint(w, detailTpl)
		}
	}))
	defer ts.Close()

	out := make(chan scraper.SceneResult)
	go crawlScraper(ts).Run(context.Background(), ts.URL+"/shop-streaming-video-by-scene.html", scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "test", ID: "200"}: true},
	}, out)
	scenes, _, stopped := drain(out)
	if len(scenes) != 2 || !stopped {
		t.Fatalf("scenes=%d stopped=%v, want 2 and true", len(scenes), stopped)
	}
	if detailHits.Load() != 0 {
		t.Error("detail requested for a known scene")
	}
}

func TestRunKeepsSceneWhenDetailFails(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/shop-streaming-video-by-scene.html" {
			_, _ = fmt.Fprintf(w, itemTpl, "100", "100")
			return
		}
		http.Error(w, "boom", http.StatusNotFound)
	}))
	defer ts.Close()

	out := make(chan scraper.SceneResult)
	go crawlScraper(ts).Run(context.Background(), ts.URL+"/shop-streaming-video-by-scene.html", scraper.ListOpts{}, out)
	scenes, errs, _ := drain(out)
	if len(scenes) != 1 || errs != 1 {
		t.Fatalf("scenes=%d errs=%d, want the listing-only scene and its error", len(scenes), errs)
	}
	if scenes[0].Scene.Title != "Test Title" || scenes[0].Err == nil {
		t.Errorf("scene = %+v, err = %v", scenes[0].Scene, scenes[0].Err)
	}
}

// A store that ignores the page number must not be walked forever.
func TestRunStopsOnRepeatedPage(t *testing.T) {
	var listings atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/shop-streaming-video-by-scene.html" {
			n := listings.Add(1)
			if n > 20 {
				http.Error(w, "runaway", http.StatusInternalServerError)
				return
			}
			_, _ = fmt.Fprintf(w, itemTpl, "100", "100")
			_, _ = fmt.Fprint(w, `<ul class="pagination"><a href="?page=2">2</a><a href="?page=9">9</a></ul>`)
			return
		}
		_, _ = fmt.Fprint(w, detailTpl)
	}))
	defer ts.Close()

	out := make(chan scraper.SceneResult)
	go crawlScraper(ts).Run(context.Background(), ts.URL+"/shop-streaming-video-by-scene.html", scraper.ListOpts{}, out)
	scenes, _, _ := drain(out)
	if len(scenes) != 1 || listings.Load() > 6 {
		t.Fatalf("scenes=%d listing requests=%d", len(scenes), listings.Load())
	}
}

func TestRunCancelEmitsNoScene(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/shop-streaming-video-by-scene.html" {
			_, _ = fmt.Fprintf(w, itemTpl, "100", "100")
			return
		}
		cancel()
		<-r.Context().Done()
	}))
	defer ts.Close()

	out := make(chan scraper.SceneResult)
	go crawlScraper(ts).Run(ctx, ts.URL+"/shop-streaming-video-by-scene.html", scraper.ListOpts{Workers: 1}, out)
	if scenes, _, _ := drain(out); len(scenes) != 0 {
		t.Fatalf("got %d scenes after cancel, want none", len(scenes))
	}
}
