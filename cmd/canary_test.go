package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// canaryScraper emits n scenes, every other one with tags, and one transport
// error after the first scene. A cancelled run reports the cancellation as an
// error, as many real scrapers do.
type canaryScraper struct {
	id, url string
	n       int
	failAll error
}

func (c *canaryScraper) ID() string               { return c.id }
func (c *canaryScraper) Patterns() []string       { return []string{"canary.example"} }
func (c *canaryScraper) MatchesURL(s string) bool { return s == c.url }
func (c *canaryScraper) ListScenes(ctx context.Context, _ string, _ scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	ch := make(chan scraper.SceneResult)
	go func() {
		defer close(ch)
		send := func(r scraper.SceneResult) bool {
			select {
			case ch <- r:
				return true
			case <-ctx.Done():
				return false
			}
		}
		if c.failAll != nil {
			send(scraper.Error(c.failAll))
			return
		}
		day := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
		for i := 0; i < c.n; i++ {
			s := models.Scene{ID: fmt.Sprint(i), SiteID: c.id, Title: fmt.Sprintf("Scene %d", i), URL: "u", Date: day, Duration: 60}
			if i%2 == 0 {
				s.Tags = []string{"t"}
			}
			if !send(scraper.Scene(s)) {
				ch <- scraper.Error(ctx.Err())
				return
			}
			if i == 0 && !send(scraper.Error(scraper.TransportError("https://canary.example/page/2", errors.New("503")))) {
				return
			}
		}
	}()
	return ch, nil
}

var canaryOnce sync.Once

const (
	canaryURL      = "https://canary.example"
	canaryShortURL = "https://short.canary.example"
	canaryDeadURL  = "https://dead.canary.example"
)

func registerCanaries() {
	canaryOnce.Do(func() {
		scraper.Register(&canaryScraper{id: "canarysite", url: canaryURL, n: 30})
		scraper.Register(&canaryScraper{id: "canaryshort", url: canaryShortURL, n: 3})
		scraper.Register(&canaryScraper{id: "canarydead", url: canaryDeadURL,
			failAll: scraper.ParseError(canaryDeadURL, errors.New("video grid not found"))})
	})
}

func TestCanaryCore(t *testing.T) {
	registerCanaries()
	dir := t.TempDir()
	c := &config.Config{OutDir: dir}

	res, err := canaryCore(context.Background(), c, canaryOpts{url: canaryURL, scenes: 5})
	if err != nil {
		t.Fatal(err)
	}
	cr := res.Canary
	if !res.Supported || cr == nil || cr.Scenes != 5 || !cr.LimitReached || cr.Requested != 5 {
		t.Fatalf("result: %+v / %+v", res, cr)
	}
	if cr.FillRates.Title != 1 || cr.FillRates.Tags != 0.6 || cr.FillRates.Performers != 0 {
		t.Errorf("fill rates: %+v", cr.FillRates)
	}
	if cr.Failures.Transport != 1 || cr.Failures.Unknown != 0 {
		t.Errorf("the cancellation must not count as a failure: %+v", cr.Failures)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("canary wrote to out_dir: %v", entries)
	}

	res, err = canaryCore(context.Background(), c, canaryOpts{url: canaryShortURL, scenes: 20})
	if err != nil || res.Canary.Scenes != 3 || res.Canary.LimitReached {
		t.Errorf("short listing: %+v, %v", res.Canary, err)
	}
}

func TestCanaryCoreFailures(t *testing.T) {
	registerCanaries()
	c := &config.Config{}
	cases := []struct {
		name, url string
		n         int
		code      string
	}{
		{"nothing collected", canaryDeadURL, 20, codeParse},
		{"unsupported", "https://nobody-scrapes-this.example", 20, codeUnsupportedURL},
		{"zero budget", canaryURL, 0, codeInvalidArgs},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := canaryCore(context.Background(), c, canaryOpts{url: tc.url, scenes: tc.n})
			if err == nil || exitCodeOf(err) != ExitFailure || toJSONError(err).Code != tc.code {
				t.Errorf("err = %v, code %q", err, toJSONError(err).Code)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := canaryCore(ctx, c, canaryOpts{url: canaryURL, scenes: 5}); exitCodeOf(err) != ExitInterrupted {
		t.Errorf("interrupted: %v", err)
	}
}

func TestCanaryCLI(t *testing.T) {
	registerCanaries()
	if _, err := runGolden(t, "check", "-n", "5", canaryURL); err == nil || toJSONError(err).Code != codeInvalidArgs {
		t.Errorf("-n without --canary: %v", err)
	}
	out, err := runGolden(t, "check", "--canary", canaryDeadURL, "--format", "json")
	if exitCodeOf(err) != ExitFailure {
		t.Fatalf("want exit 1, got %v", err)
	}
	var env struct {
		OK     bool        `json:"ok"`
		Result checkResult `json:"result"`
		Error  *jsonError  `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	if env.OK || env.Error.Code != codeParse || env.Result.Canary == nil || env.Result.Canary.Failures.Parse != 1 {
		t.Errorf("envelope: %s", out)
	}
}

func TestGoldenCheckCanary(t *testing.T) {
	registerCanaries()
	out, err := runGolden(t, "check", "--canary", "-n", "5", canaryURL)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "check_canary.text.golden", normalizeOut(out))
	out, err = runGolden(t, "check", "--canary", "-n", "5", canaryURL, "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "check_canary.json.golden", normalizeOut(out))
	if !strings.Contains(out, `"patterns":["canary.example"],"canary":{"requested":5,`) {
		t.Errorf("canary key order changed: %s", out)
	}
}
