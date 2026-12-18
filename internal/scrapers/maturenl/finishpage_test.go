package maturenl

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func TestKnownCardFirstOnPageStillFinishesPage(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, listingHTML)
	}))
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	s := &Scraper{client: ts.Client()}
	out := make(chan scraper.SceneResult)
	opts := scraper.ListOpts{KnownIDs: map[string]bool{"14672": true}}
	go func() {
		defer close(out)
		s.runPaginated(ctx, ts.URL+"/en/updates", opts, out, func(page int) string {
			return fmt.Sprintf("%s/en/updates/%d", ts.URL, page)
		})
	}()

	scenes, stopped := testutil.CollectScenesWithStop(t, out)
	if len(scenes) != 1 || scenes[0].ID != "14500" {
		t.Fatalf("got %d scenes, want the unknown 14500 after the known card", len(scenes))
	}
	if !stopped {
		t.Error("expected StoppedEarly")
	}
}

func TestFailedDetailKeepsTitlelessCard(t *testing.T) {
	list := strings.Replace(listingHTML, `<a href="/en/update/14672/a-pussy-licking-affair">A pussy licking affair</a>`, "", 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/en/update/"):
			w.WriteHeader(http.StatusInternalServerError)
		case r.URL.Path == "/en/updates/1":
			_, _ = fmt.Fprint(w, list)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()
	old := siteBase
	siteBase = ts.URL
	defer func() { siteBase = old }()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s := &Scraper{client: ts.Client()}
	out := make(chan scraper.SceneResult)
	go func() {
		defer close(out)
		s.runPaginated(ctx, ts.URL+"/en/updates", scraper.ListOpts{}, out, func(page int) string {
			return fmt.Sprintf("%s/en/updates/%d", ts.URL, page)
		})
	}()

	var marked, plain int
	for res := range out {
		if res.Kind != scraper.KindScene {
			continue
		}
		if res.Scene.DetailMissing && res.Err != nil && res.Scene.ID == "14672" {
			marked++
		} else if res.Err == nil {
			plain++
		}
	}
	if marked != 1 || plain != 1 {
		t.Errorf("marked = %d, plain = %d, want 1 and 1", marked, plain)
	}
}

func TestModelKnownScenesAreSkippedNotStoppedAt(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/en/model/") {
			_, _ = fmt.Fprint(w, `<a href="/en/update/1/a"></a><a href="/en/update/2/b"></a><a href="/en/update/3/c"></a>`)
			return
		}
		_, _ = fmt.Fprintf(w, `<h1>Title %s</h1>`, strings.TrimPrefix(r.URL.Path, "/en/update/"))
	}))
	defer ts.Close()
	old := siteBase
	siteBase = ts.URL
	defer func() { siteBase = old }()

	s := &Scraper{client: ts.Client()}
	out := make(chan scraper.SceneResult)
	opts := scraper.ListOpts{Workers: 1, KnownIDs: map[string]bool{"1": true}}
	go func() {
		defer close(out)
		s.runModel(context.Background(), ts.URL+"/en/model/9", "9", opts, out)
	}()
	scenes, stopped := testutil.CollectScenesWithStop(t, out)
	if len(scenes) != 2 || !stopped {
		t.Errorf("got %d scenes, stopped=%v, want 2 and true", len(scenes), stopped)
	}
}
