package cmd

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// paceFake makes one request per target, taking its slot the way a real
// scraper's first request does: from the pacer on ctx only.
type paceFake struct {
	id, prefix string
	log        *paceLog
}

type paceLog struct {
	mu     sync.Mutex
	at     map[string]time.Time
	delays map[string]time.Duration
	pacers map[string]*scraper.Pacer
}

func (l *paceLog) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.at, l.delays, l.pacers = map[string]time.Time{}, map[string]time.Duration{}, map[string]*scraper.Pacer{}
}

func (l *paceLog) when(u string) time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.at[u]
}

var (
	paceLogs  = &paceLog{}
	paceFakeA = &paceFake{id: "pacefakea", prefix: "https://pace-a.example/", log: paceLogs}
	paceFakeB = &paceFake{id: "pacefakeb", prefix: "https://pace-b.example/", log: paceLogs}
	// paceFakeC is another scraper on paceFakeA's host, as the adultprime-*
	// rows share adultprime.com.
	paceFakeC = &paceFake{id: "pacefakec", prefix: "https://www.PACE-A.example/c/", log: paceLogs}
)

func init() {
	scraper.Register(paceFakeA)
	scraper.Register(paceFakeB)
	scraper.Register(paceFakeC)
}

func (f *paceFake) ID() string                { return f.id }
func (f *paceFake) Patterns() []string        { return nil }
func (f *paceFake) RecognizesURL(string) bool { return true }
func (f *paceFake) MatchesURL(u string) bool  { return strings.HasPrefix(u, f.prefix) }

func (f *paceFake) ListScenes(ctx context.Context, u string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	ch := make(chan scraper.SceneResult, 1)
	go func() {
		defer close(ch)
		p := scraper.PacerFrom(ctx)
		if p != nil && !p.Wait(ctx) {
			return
		}
		f.log.mu.Lock()
		f.log.at[u], f.log.delays[u], f.log.pacers[u] = time.Now(), opts.Delay, p
		f.log.mu.Unlock()
		ch <- scraper.Scene(models.Scene{ID: "1", SiteID: f.id, StudioURL: u, Studio: "S", Title: "t", URL: u + "/1", ScrapedAt: time.Now().UTC()})
	}()
	return ch, nil
}

// Targets of one run on the same site share its schedule, so the second
// target's first request waits for the first's; another site's does not.
func TestOrdinaryRunPacesEachSiteAcrossTargets(t *testing.T) {
	const delay = 200 * time.Millisecond
	paceLogs.reset()
	a1, a2, b1 := paceFakeA.prefix+"one", paceFakeA.prefix+"two", paceFakeB.prefix+"one"
	o, _ := pkgbOpts(t, t.TempDir(), a1, a2, b1)
	ms := int(delay / time.Millisecond)
	o.delayMS = &ms
	start := time.Now()
	if _, err := scrapeCore(context.Background(), pkgbCfg(), o); err != nil {
		t.Fatal(err)
	}
	if at := paceLogs.when(a2).Sub(start); at < delay*9/10 {
		t.Errorf("the second target on %s went out %v after the start, want at least %v", paceFakeA.id, at, delay)
	}
	paceLogs.mu.Lock()
	defer paceLogs.mu.Unlock()
	if pa, pb := paceLogs.pacers[a1], paceLogs.pacers[b1]; pa == nil || pa != paceLogs.pacers[a2] || pb == nil || pb == pa {
		t.Errorf("pacers a1 %p, a2 %p, b1 %p: want one per site", pa, paceLogs.pacers[a2], pb)
	}
}

// A target that resolved its own delay is still handed it; its first request
// keeps the spacing the site's previous request asked for.
func TestOrdinaryRunPacingAcrossTargetDelays(t *testing.T) {
	paceLogs.reset()
	slow, fast := 300*time.Millisecond, 150*time.Millisecond
	a1, a2, a3 := paceFakeA.prefix+"one", paceFakeA.prefix+"two", paceFakeA.prefix+"three"
	st := store.NewFlat(t.TempDir(), []string{"json"})
	r := scrapeRun{outDir: t.TempDir(), formats: []string{"json"}, workers: 1, preserve: true,
		sites: siteSettings{defaultDelay: fast}, pacers: map[string]*sitePacer{}}
	targets := []scrapeTarget{{url: a1}, {url: a2, delay: &slow}, {url: a3}}
	start := time.Now()
	if err := r.all(context.Background(), st, targets, newScrapeReporter(scrapeOpts{})); err != nil {
		t.Fatal(err)
	}
	paceLogs.mu.Lock()
	defer paceLogs.mu.Unlock()
	if paceLogs.delays[a2] != slow || paceLogs.delays[a1] != fast {
		t.Errorf("delays handed over = %v", paceLogs.delays)
	}
	if at := paceLogs.at[a2].Sub(start); at < fast*9/10 {
		t.Errorf("a2 went out %v after the start, want at least %v", at, fast)
	}
	if at := paceLogs.at[a3].Sub(start); at < (fast+slow)*9/10 {
		t.Errorf("a3 went out %v after the start, want at least a1's and a2's delays (%v)", at, fast+slow)
	}
}

// The schedule belongs to the host, not the scraper: two scrapers on one host
// share it (case and a leading www. aside), two hosts do not.
func TestOrdinaryRunPacesEachHostAcrossScrapers(t *testing.T) {
	const delay = 200 * time.Millisecond
	paceLogs.reset()
	a1, c1, b1 := paceFakeA.prefix+"one", paceFakeC.prefix+"one", paceFakeB.prefix+"one"
	o, _ := pkgbOpts(t, t.TempDir(), a1, c1, b1)
	ms := int(delay / time.Millisecond)
	o.delayMS = &ms
	start := time.Now()
	if _, err := scrapeCore(context.Background(), pkgbCfg(), o); err != nil {
		t.Fatal(err)
	}
	paceLogs.mu.Lock()
	defer paceLogs.mu.Unlock()
	if at := paceLogs.at[c1].Sub(start); at < delay*9/10 {
		t.Errorf("%s went out %v after the start, behind %s on the same host, want at least %v", c1, at, a1, delay)
	}
	if pa, pc, pb := paceLogs.pacers[a1], paceLogs.pacers[c1], paceLogs.pacers[b1]; pa == nil || pa != pc || pb == nil || pb == pa {
		t.Errorf("pacers a1 %p, c1 %p, b1 %p: want one per host", pa, pc, pb)
	}
}
