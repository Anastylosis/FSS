package vintageflash

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

// statusServer answers each id with the given status (200 serves the fixture),
// defaulting to 500 as the live site does for a missing id, and records the
// ids requested.
func statusServer(t *testing.T, status map[int]int) (*Scraper, func() map[int]bool) {
	t.Helper()
	detail := readFixture(t)
	var mu sync.Mutex
	asked := map[int]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			_, _ = w.Write([]byte(`<html><head><title>Vintage Flash!</title></head></html>`))
			return
		}
		raw, _ := base64.StdEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/set_"), ".html"))
		id, _ := strconv.Atoi(string(raw))
		mu.Lock()
		asked[id] = true
		mu.Unlock()
		code, ok := status[id]
		if !ok {
			code = http.StatusInternalServerError
		}
		if code != http.StatusOK {
			w.WriteHeader(code)
			return
		}
		_, _ = w.Write(detail)
	}))
	t.Cleanup(srv.Close)
	orig := siteBase
	siteBase = srv.URL
	t.Cleanup(func() { siteBase = orig })

	s := New()
	s.Client = srv.Client()
	return s, func() map[int]bool {
		mu.Lock()
		defer mu.Unlock()
		return asked
	}
}

func walkIDs(t *testing.T, s *Scraper, opts scraper.ListOpts) (ids []string, errs []error, stopped bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ch, err := s.ListScenes(ctx, "https://vintageflash.com", opts)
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
	if ctx.Err() != nil {
		t.Fatal("walk did not end")
	}
	return ids, errs, stopped
}

// A probe that fails for a reason other than "no such id" is an error, not a
// gap, and the walk goes on past it.
func TestFailedProbeIsReportedNotAGap(t *testing.T) {
	s, _ := statusServer(t, map[int]int{1: 200, 2: 200, 3: http.StatusServiceUnavailable, 4: 200})
	ids, errs, _ := walkIDs(t, s, scraper.ListOpts{})
	if len(ids) != 3 || len(errs) != 1 {
		t.Errorf("ids = %v, errors = %v; want 1, 2, 4 and one error", ids, errs)
	}
}

func TestDeadSiteEndsWithErrors(t *testing.T) {
	status := map[int]int{}
	for id := 1; id <= maxID; id++ {
		status[id] = http.StatusServiceUnavailable
	}
	s, asked := statusServer(t, status)
	ids, errs, _ := walkIDs(t, s, scraper.ListOpts{})
	if len(ids) != 0 || len(errs) == 0 || len(asked()) >= maxID {
		t.Errorf("ids = %v, errors = %d, probed %d; want no scenes, errors, and an early end", ids, len(errs), len(asked()))
	}
}

func TestKnownIDsAreNotProbed(t *testing.T) {
	s, asked := statusServer(t, map[int]int{1: 200, 2: 200, 3: 200, 40: 200})
	ids, errs, stopped := walkIDs(t, s, scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: siteID, ID: "2"}: true},
	})
	if asked()[2] {
		t.Error("known id 2 was requested")
	}
	if len(ids) != 3 || len(errs) != 0 || !stopped {
		t.Errorf("ids = %v, errors = %v, stopped = %v; want 1, 3, 40 and a stored-scene marker", ids, errs, stopped)
	}
}
