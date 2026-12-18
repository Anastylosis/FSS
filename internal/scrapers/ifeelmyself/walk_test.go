package ifeelmyself

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

func ifmPage(ids ...string) string {
	items := make([]ifmItem, 0, len(ids))
	for _, id := range ids {
		items = append(items, ifmItem{sceneID: id, price: "0", artistID: "A", performer: "Anna"})
	}
	return buildIFMPage(items)
}

type ifmWalk struct {
	ids     []string
	errs    []error
	stopped bool
}

func runIFM(t *testing.T, handler http.HandlerFunc, path string, opts scraper.ListOpts) ifmWalk {
	t.Helper()
	srv := httptest.NewServer(handler)
	defer srv.Close()
	restore := siteBase
	siteBase = srv.URL
	defer func() { siteBase = restore }()

	s := New()
	s.client = srv.Client()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ch, err := s.ListScenes(ctx, srv.URL+path, opts)
	if err != nil {
		t.Fatal(err)
	}
	var w ifmWalk
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			w.ids = append(w.ids, r.Scene.ID)
		case scraper.KindError:
			w.errs = append(w.errs, r.Err)
		case scraper.KindStoppedEarly:
			w.stopped = true
		}
	}
	if ctx.Err() != nil {
		t.Fatal("walk did not end")
	}
	return w
}

func TestKnownSceneFinishesPage(t *testing.T) {
	w := runIFM(t, func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("offset") == "0" {
			_, _ = fmt.Fprint(rw, ifmPage("3", "2", "1"))
			return
		}
		_, _ = fmt.Fprint(rw, "<html></html>")
	}, "/", scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: "ifeelmyself", ID: "2/A"}: true}})

	if len(w.ids) != 2 || w.ids[0] != "3/A" || w.ids[1] != "1/A" || !w.stopped {
		t.Errorf("ids = %v, stopped = %v; want [3/A 1/A] and a known-scene stop", w.ids, w.stopped)
	}
}

func TestClampedListingEnds(t *testing.T) {
	page := ifmPage("1", "2", "3")
	w := runIFM(t, func(rw http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(rw, page) }, "/", scraper.ListOpts{})
	if len(w.ids) != 3 || len(w.errs) != 0 {
		t.Errorf("ids = %v, errors = %v; want the three scenes once", w.ids, w.errs)
	}
}

func TestEmptyFirstPageIsAnError(t *testing.T) {
	w := runIFM(t, func(rw http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(rw, "<html></html>") }, "/", scraper.ListOpts{})
	if len(w.errs) != 1 {
		t.Errorf("errors = %v, want one parse error", w.errs)
	}
}

func TestSearchOverlapEmitsEachSceneOnce(t *testing.T) {
	w := runIFM(t, func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("offset") {
		case "":
			_, _ = fmt.Fprint(rw, ifmPage("101", "102"))
		case "20":
			_, _ = fmt.Fprint(rw, ifmPage("102", "103"))
		default:
			_, _ = fmt.Fprint(rw, "<html></html>")
		}
	}, "/public/main.php?page=quick_search&keyword=anna", scraper.ListOpts{})
	if len(w.ids) != 3 {
		t.Errorf("ids = %v, want 101/A 102/A 103/A once each", w.ids)
	}
}

func TestSearchKnownSceneFinishesPage(t *testing.T) {
	w := runIFM(t, func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("offset") == "" {
			_, _ = fmt.Fprint(rw, ifmPage("3", "2", "1"))
			return
		}
		_, _ = fmt.Fprint(rw, "<html></html>")
	}, "/public/main.php?page=quick_search&keyword=anna", scraper.ListOpts{KnownIDs: map[string]bool{"2/A": true}})
	if len(w.ids) != 2 || !w.stopped {
		t.Errorf("ids = %v, stopped = %v; want 3/A and 1/A, stopped", w.ids, w.stopped)
	}
}

const unparsableBlock = `<div class="ThumbRec">no card here</div>`

func TestUnparsablePagesAreAnErrorAfterARun(t *testing.T) {
	w := runIFM(t, func(rw http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(rw, unparsableBlock) }, "/", scraper.ListOpts{})
	if len(w.ids) != 0 || len(w.errs) != 1 {
		t.Errorf("ids = %v, errors = %v; want one parse error after repeated unparsable pages", w.ids, w.errs)
	}
}

func TestOneUnparsablePageDoesNotEndTheWalk(t *testing.T) {
	w := runIFM(t, func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("offset") {
		case "0":
			_, _ = fmt.Fprint(rw, unparsableBlock)
		case "12":
			_, _ = fmt.Fprint(rw, ifmPage("7"))
		default:
			_, _ = fmt.Fprint(rw, "<html></html>")
		}
	}, "/", scraper.ListOpts{})
	if len(w.ids) != 1 || len(w.errs) != 0 {
		t.Errorf("ids = %v, errors = %v; want 7/A and no error", w.ids, w.errs)
	}
}
