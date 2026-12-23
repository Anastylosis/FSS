package caribbeancom

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestDetailPageFailureIsReportedAndSceneDropped(t *testing.T) {
	orig := siteBase
	defer func() { siteBase = orig }()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/listpages/all1.htm"):
			_, _ = w.Write(eucjp(t, listingHTML()))
		case strings.Contains(r.URL.Path, "/moviepages/052226-001/"):
			_, _ = w.Write(eucjp(t, detailHTML()))
		case strings.HasPrefix(r.URL.Path, "/moviepages/"):
			http.NotFound(w, r)
		default:
			_, _ = w.Write(eucjp(t, "<html><body>nothing</body></html>"))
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
	var errs []error
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			ids = append(ids, r.Scene.ID)
		case scraper.KindError:
			errs = append(errs, r.Err)
		}
	}
	if len(ids) != 1 || ids[0] != "052226-001" {
		t.Errorf("scenes = %v, want only 052226-001", ids)
	}
	if len(errs) != 1 {
		t.Errorf("errors = %v, want exactly one for 052326-001", errs)
	}
}
