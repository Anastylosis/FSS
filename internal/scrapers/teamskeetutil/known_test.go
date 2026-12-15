package teamskeetutil

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

// runKnown serves one page of hits (no cursor, so the walk ends there) and
// returns the "site/id" of each scene sent and whether the walk stopped early.
func runKnown(t *testing.T, hits []esScene, opts scraper.ListOpts) ([]string, bool) {
	t.Helper()
	page := fakeESResponse(hits, len(hits))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(page)
	}))
	defer ts.Close()
	s := &Scraper{
		client:    ts.Client(),
		cfg:       SiteConfig{Index: "test", SiteBase: ts.URL, Domain: "test.com", SiteID: "test"},
		esBaseURL: ts.URL,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out := make(chan scraper.SceneResult, 100)
	go s.Run(ctx, ts.URL+"/models/someone", opts, out)
	var got []string
	stopped := false
	for r := range out {
		switch r.Kind {
		case scraper.KindScene:
			got = append(got, r.Scene.SiteID+"/"+r.Scene.ID)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	return got, stopped
}

func hitOn(id int, site string) esScene {
	h := makeScene(id, "x")
	h.Site.NickName = site
	return h
}

func TestRunKnownScenesMatchOnSite(t *testing.T) {
	hits := []esScene{hitOn(6, "siteb"), hitOn(5, "siteb"), hitOn(5, "sitea"), hitOn(4, "sitea")}
	// What fss passes for a studio whose stored scenes are all on sitea.
	opts := scraper.ListOpts{
		KnownIDs:    map[string]bool{"5": true, "4": true},
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "sitea", ID: "5"}: true, {SiteID: "sitea", ID: "4"}: true},
	}
	got, stopped := runKnown(t, hits, opts)
	if len(got) != 2 || got[0] != "siteb/6" || got[1] != "siteb/5" {
		t.Errorf("scenes = %v, want siteb/6 and siteb/5 (another site's 5 is stored, not this one)", got)
	}
	if !stopped {
		t.Error("reaching a stored scene must send StoppedEarly")
	}
}

func TestRunKnownIDsAloneStillStop(t *testing.T) {
	hits := []esScene{hitOn(6, "siteb"), hitOn(5, "sitea")}
	got, stopped := runKnown(t, hits, scraper.ListOpts{KnownIDs: map[string]bool{"5": true}})
	if len(got) != 1 || got[0] != "siteb/6" || !stopped {
		t.Errorf("scenes = %v, stopped = %v; a bare KnownIDs from a library caller must still stop the walk", got, stopped)
	}
}
