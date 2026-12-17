package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// redactScraper reports a fetch error carrying a secret query string, either
// mid-walk (listErr nil, walkErr set) or by failing outright (listErr set).
type redactScraper struct {
	id, url string
	walkErr error
	listErr error
}

func (f *redactScraper) ID() string               { return f.id }
func (f *redactScraper) Patterns() []string       { return nil }
func (f *redactScraper) MatchesURL(s string) bool { return s == f.url }
func (f *redactScraper) ListScenes(_ context.Context, u string, _ scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	ch := make(chan scraper.SceneResult, 2)
	ch <- scraper.Error(f.walkErr)
	ch <- scraper.Scene(models.Scene{ID: "1", SiteID: f.id, StudioURL: u, Title: "t", URL: u + "/s", ScrapedAt: time.Now().UTC()})
	close(ch)
	return ch, nil
}

func secretURLError() error {
	return &url.Error{Op: "Get", URL: "https://cdn.example.net/api/list?token=SECRET&x=1", Err: context.DeadlineExceeded}
}

// captureOSStderr redirects os.Stderr, where text mode writes its warnings.
func captureOSStderr(t *testing.T) func() string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = f
	t.Cleanup(func() { os.Stderr = old; _ = f.Close() })
	return func() string {
		b, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}

// Query strings can hold tokens, so the stderr lines that print a fetch error
// go through httpx.RedactError. Text mode writes to os.Stderr; JSON mode sends
// the same prose to opts.stderr and the warning text to the event stream.
func TestScrapeStderrRedactsQueryStrings(t *testing.T) {
	cases := []struct {
		name string
		mid  bool
		want string
	}{
		{"warning", true, "warning:"},
		{"error", false, "error scraping"},
	}
	for _, c := range cases {
		for _, machine := range []bool{false, true} {
			mode := map[bool]string{false: "text", true: "json"}[machine]
			t.Run(c.name+"/"+mode, func(t *testing.T) {
				u := "https://example.com/redact-" + c.name + "-" + mode
				sc := &redactScraper{id: "redact" + c.name + mode, url: u}
				if c.mid {
					sc.walkErr = secretURLError()
				} else {
					sc.listErr = secretURLError()
				}
				scraper.Register(sc)
				o, sink := pkgbOpts(t, t.TempDir(), u)
				var errBuf bytes.Buffer
				o.stderr = &errBuf
				o.machine = machine
				o.progress = machine
				osErr := captureOSStderr(t)
				_, _ = scrapeCore(context.Background(), pkgbCfg(), o)

				got := errBuf.String()
				if !machine {
					got = osErr()
				}
				if !strings.Contains(got, c.want) || !strings.Contains(got, "cdn.example.net/api/list") {
					t.Errorf("stderr should keep %q, host and path:\n%s", c.want, got)
				}
				if strings.Contains(got, "SECRET") {
					t.Errorf("secret in stderr:\n%s", got)
				}
				for _, ev := range sink.ev {
					if b, _ := json.Marshal(ev.result); strings.Contains(string(b), "SECRET") {
						t.Errorf("secret in %s event: %s", ev.typ, b)
					}
				}
			})
		}
	}
}
