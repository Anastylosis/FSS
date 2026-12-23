package puremediautil

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

// recordingServer wraps the standard fixture server and records the first request path.
func recordingServer(t *testing.T) (*httptest.Server, func() string) {
	t.Helper()
	inner := newTestServer(t)
	t.Cleanup(inner.Close)
	var mu sync.Mutex
	first := ""
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if first == "" {
			first = r.URL.Path
		}
		mu.Unlock()
		resp, err := http.Get(inner.URL + r.URL.RequestURI())
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		w.WriteHeader(resp.StatusCode)
		buf := make([]byte, 64<<10)
		for {
			n, err := resp.Body.Read(buf)
			_, _ = w.Write(buf[:n])
			if err != nil {
				return
			}
		}
	}))
	t.Cleanup(ts.Close)
	return ts, func() string { mu.Lock(); defer mu.Unlock(); return first }
}

func TestFilteredURLRequestsADifferentFirstPage(t *testing.T) {
	cases := []struct {
		name, path, wantFirst string
		wantScenes            int
	}{
		{"main listing", "", "/tour/models/models.html", 3},
		{"model index", "/tour/models/models.html", "/tour/models/models.html", 3},
		{"model page", "/tour/models/Jane-Doe.html", "/tour/models/Jane-Doe.html", 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ts, first := recordingServer(t)
			s := New(testConfig(ts.URL))
			w := drain(t, s, ts.URL+c.path, scraper.ListOpts{})
			if len(w.errs) != 0 {
				t.Fatalf("errors: %v", w.errs)
			}
			if got := first(); got != c.wantFirst {
				t.Errorf("first request = %q, want %q", got, c.wantFirst)
			}
			if len(w.scenes) != c.wantScenes {
				t.Errorf("scenes = %d, want %d", len(w.scenes), c.wantScenes)
			}
			for _, sc := range w.scenes {
				if sc.StudioURL != ts.URL+c.path {
					t.Errorf("StudioURL = %q", sc.StudioURL)
				}
			}
		})
	}
}

func TestModelPageOnlyHasThatModelsPerformer(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()
	w := drain(t, New(testConfig(ts.URL)), ts.URL+"/tour/models/Amy-Lee.html", scraper.ListOpts{})
	if len(w.errs) != 0 || len(w.scenes) == 0 {
		t.Fatalf("scenes=%d errs=%v", len(w.scenes), w.errs)
	}
	for _, sc := range w.scenes {
		found := false
		for _, p := range sc.Performers {
			found = found || p == "Amy Lee"
		}
		if !found {
			t.Errorf("scene %s performers = %v, want Amy Lee", sc.ID, sc.Performers)
		}
	}
}

func TestModelPageWithoutTrailersIsQuiet(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "<html></html>")
	}))
	defer ts.Close()
	w := drain(t, New(testConfig(ts.URL)), ts.URL+"/tour/models/Nobody.html", scraper.ListOpts{})
	if len(w.errs) != 0 || len(w.scenes) != 0 {
		t.Errorf("scenes=%d errs=%v", len(w.scenes), w.errs)
	}
}

func TestModelPageName(t *testing.T) {
	for u, want := range map[string]string{
		"https://pure-ts.com/tour/models/Jane-Doe.html": "Jane-Doe",
		"https://pure-ts.com/tour/models/models.html":   "",
		"https://pure-ts.com/":                          "",
		"https://pure-ts.com/tour/trailers/x.html":      "",
	} {
		if got, _ := modelPageName(u); got != want {
			t.Errorf("modelPageName(%q) = %q, want %q", u, got, want)
		}
	}
}
