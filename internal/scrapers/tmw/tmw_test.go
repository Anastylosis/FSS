package tmw

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/scrapers/tmwutil"
	"github.com/Anastylosis/FSS/scraper"
)

type recordingTransport struct {
	mu   sync.Mutex
	urls []string
}

func (r *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.urls = append(r.urls, req.URL.String())
	r.mu.Unlock()
	return &http.Response{
		StatusCode: http.StatusNotFound,
		Status:     "404 Not Found",
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader("")),
		Request:    req,
	}, nil
}

// 18firstsex.com redirects to the network hub, so it must list through the hub.
func TestFirstSexScrapesThroughHub(t *testing.T) {
	var cfg *tmwutil.SiteConfig
	for i := range sites {
		if sites[i].SiteID == "tmw-18firstsex" {
			cfg = &sites[i]
		}
	}
	if cfg == nil {
		t.Fatal("tmw-18firstsex row missing")
	}
	if !cfg.Hub {
		t.Fatal("tmw-18firstsex must have Hub: true")
	}

	rt := &recordingTransport{}
	httpx.InstallTransport(t, rt)
	ch, err := tmwutil.New(*cfg).ListScenes(context.Background(),
		"https://teenmegaworld.net/categories/18firstsex", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	for range ch {
	}

	if len(rt.urls) == 0 {
		t.Fatal("no request made")
	}
	const want = "https://teenmegaworld.net/categories/18firstsex_1_d.html"
	if rt.urls[0] != want {
		t.Errorf("first request = %q, want %q", rt.urls[0], want)
	}
}
