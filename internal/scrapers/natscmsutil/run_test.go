package natscmsutil

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func runServer(t *testing.T, sets string) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/content/page"):
			_, _ = w.Write([]byte(`{"success":true,"blocks":[{"cms_block_id":"9","settings":{"type":"set_list"}}]}`))
		case strings.HasSuffix(r.URL.Path, "/content/servers"):
			_, _ = w.Write([]byte(`{"success":true,"servers":[]}`))
		default:
			_, _ = w.Write([]byte(sets))
		}
	}))
	t.Cleanup(ts.Close)
	return ts
}

func collect(t *testing.T, url string, opts scraper.ListOpts) (ids []string, errs []error, stopped bool) {
	t.Helper()
	s := New(SiteConfig{ID: "nats-x", SiteBase: "https://x.test", NatsAPIBase: url, MatchRe: regexp.MustCompile(`x`)})
	ch, err := s.ListScenes(context.Background(), "https://x.test/", opts)
	if err != nil {
		t.Fatal(err)
	}
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			ids = append(ids, r.Scene.ID)
		case scraper.KindError:
			errs = append(errs, r.Err)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	return
}

const threeSets = `{"success":true,"total_count":"3","sets":[` +
	`{"cms_set_id":"1","name":"a","slug":"a"},{"cms_set_id":"2","name":"b","slug":"b"},{"cms_set_id":"3","name":"c","slug":"c"}]}`

// A known scene in the middle must not hide the scenes after it.
func TestKnownSceneSkippedNotStopped(t *testing.T) {
	ts := runServer(t, threeSets)
	opts := scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: "nats-x", ID: "2"}: true}}
	ids, errs, stopped := collect(t, ts.URL, opts)
	if len(errs) != 0 || !stopped {
		t.Fatalf("errs=%v stopped=%v", errs, stopped)
	}
	if strings.Join(ids, ",") != "1,3" {
		t.Errorf("ids = %v, want [1 3]", ids)
	}
}

func TestEmptyCatalogueIsParseError(t *testing.T) {
	ts := runServer(t, `{"success":true,"total_count":"0","sets":[]}`)
	ids, errs, _ := collect(t, ts.URL, scraper.ListOpts{})
	if len(ids) != 0 || len(errs) != 1 {
		t.Fatalf("ids=%v errs=%v", ids, errs)
	}
}
