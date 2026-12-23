package tokyohot

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestDetailPageFailureIsReportedAndSceneDropped(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/product/":
			if r.URL.Query().Get("page") == "1" {
				_, _ = fmt.Fprint(w, listingHTML)
				return
			}
			_, _ = fmt.Fprint(w, `<html><body>no products</body></html>`)
		case "/product/n1234/":
			_, _ = fmt.Fprint(w, detailHTML)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	orig := siteBase
	defer func() { siteBase = orig }()
	siteBase = ts.URL

	ch, err := New().ListScenes(context.Background(), ts.URL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	var errs []error
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			ids = append(ids, r.Scene.ID)
			if r.Err != nil || r.Scene.DetailMissing {
				t.Errorf("scene %s carries a detail failure: %v", r.Scene.ID, r.Err)
			}
		case scraper.KindError:
			errs = append(errs, r.Err)
		}
	}
	if len(ids) != 1 || ids[0] != "n1234" {
		t.Errorf("scenes = %v, want only n1234", ids)
	}
	if len(errs) != 1 {
		t.Errorf("errors = %v, want exactly one for k0567", errs)
	}
}
