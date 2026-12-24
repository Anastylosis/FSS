package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// These tests pin how a multi-target run treats interrupted, empty and failing
// targets, so runs over thousands of targets can build on them. The scraper
// picks its behaviour from the first path segment of the target URL.

const mktPrefix = "https://mkt.example/"

type mktScraper struct {
	onInterrupt func()
}

func (m *mktScraper) ID() string                { return "mktpins" }
func (m *mktScraper) Patterns() []string        { return nil }
func (m *mktScraper) MatchesURL(s string) bool  { return strings.HasPrefix(s, mktPrefix) }
func (m *mktScraper) RecognizesURL(string) bool { return true }

func (m *mktScraper) ListScenes(ctx context.Context, u string, _ scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	path := strings.TrimPrefix(u, mktPrefix)
	scene := func(i int) scraper.SceneResult {
		return scraper.Scene(models.Scene{ID: fmt.Sprintf("%s-%d", path, i), SiteID: "mktpins", StudioURL: u,
			Studio: "Studio " + path, Title: "t", URL: u + "/s", ScrapedAt: time.Now().UTC()})
	}
	switch {
	case strings.HasPrefix(path, "startfail"):
		return nil, errors.New("cannot start")
	case strings.HasPrefix(path, "errfail"):
		ch := make(chan scraper.SceneResult, 1)
		ch <- scraper.Error(errors.New("fetch failed"))
		close(ch)
		return ch, nil
	case strings.HasPrefix(path, "empty"):
		ch := make(chan scraper.SceneResult)
		close(ch)
		return ch, nil
	case strings.HasPrefix(path, "int"):
		ch := make(chan scraper.SceneResult)
		go func() {
			defer close(ch)
			for i := 0; i < 3; i++ {
				select {
				case ch <- scene(i):
				case <-ctx.Done():
					return
				}
			}
			m.onInterrupt()
			<-ctx.Done()
		}()
		return ch, nil
	}
	ch := make(chan scraper.SceneResult, 2)
	ch <- scene(0)
	ch <- scene(1)
	close(ch)
	return ch, nil
}

var mktSc = &mktScraper{}

func init() { scraper.Register(mktSc) }

type mktEnv struct {
	t      *testing.T
	sqlite bool
	json   bool
	dir    string
}

type mktResult struct {
	events []pkgbEvent
	sum    scrapeSummaryResult
	code   int
	err    error
	stdout string
}

func (r mktResult) targets() []scrapeTargetResult {
	var out []scrapeTargetResult
	for _, e := range r.events {
		if e.typ == lineTarget {
			out = append(out, e.result.(scrapeTargetResult))
		}
	}
	return out
}

func (e *mktEnv) dbPath() string {
	if !e.sqlite {
		return ""
	}
	return filepath.Join(e.dir, "mkt.db")
}

func (e *mktEnv) open() (store.Store, func()) {
	e.t.Helper()
	if !e.sqlite {
		return store.NewFlat(e.dir, []string{"json"}), func() {}
	}
	st, err := store.NewSQLite(e.dbPath())
	if err != nil {
		e.t.Fatal(err)
	}
	return st, func() { _ = st.Close() }
}

func (e *mktEnv) run(mod func(*scrapeOpts), urls ...string) mktResult {
	e.t.Helper()
	withPrompt(e.t, false, "")
	o, sink := pkgbOpts(e.t, e.dir, urls...)
	db := e.dbPath()
	o.db = &db
	o.machine = e.json
	if !e.json {
		o.emit = nil
	}
	if mod != nil {
		mod(&o)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mktSc.onInterrupt = cancel
	var res mktResult
	res.stdout = captureStdout(e.t, func() {
		_ = captureStderr(e.t, func() {
			res.sum, res.err = scrapeCore(ctx, pkgbCfg(), o)
		})
	})
	res.code = codeOf(res.err)
	res.events = sink.ev
	return res
}

func (e *mktEnv) seed(url string, n int, stamp *time.Time) {
	e.t.Helper()
	st, closeSt := e.open()
	defer closeSt()
	var scenes []models.Scene
	for i := 0; i < n; i++ {
		scenes = append(scenes, models.Scene{ID: fmt.Sprintf("seed-%d", i), SiteID: "mktpins", StudioURL: url, Title: "t",
			URL: url + "/s", ScrapedAt: time.Now().UTC().Truncate(time.Second)})
	}
	key := store.KeyFor(url)
	if err := st.Save(key, scenes); err != nil {
		e.t.Fatal(err)
	}
	if err := st.UpsertStudio(key, models.Studio{URL: url, SiteID: "mktpins", Name: "Seeded",
		AddedAt: time.Now().UTC().Truncate(time.Second), LastScrapedAt: stamp}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *mktEnv) scenes(url string) int {
	e.t.Helper()
	st, closeSt := e.open()
	defer closeSt()
	got, err := st.Load(store.KeyFor(url))
	if err != nil {
		e.t.Fatal(err)
	}
	return len(got)
}

func (e *mktEnv) studio(url string) (models.Studio, bool) {
	e.t.Helper()
	st, closeSt := e.open()
	defer closeSt()
	all, err := st.ListStudios()
	if err != nil {
		e.t.Fatal(err)
	}
	for _, s := range all {
		if store.KeyFor(s.URL) == store.KeyFor(url) {
			return s, true
		}
	}
	return models.Studio{}, false
}

func (e *mktEnv) runs(url string) []store.RunRecord {
	e.t.Helper()
	st, closeSt := e.open()
	defer closeSt()
	all, err := st.Runs()
	if err != nil {
		e.t.Fatal(err)
	}
	var out []store.RunRecord
	for _, r := range all {
		if store.KeyFor(r.StudioURL) == store.KeyFor(url) {
			out = append(out, r)
		}
	}
	return out
}

func (e *mktEnv) wantRun(url, status string, complete bool, exit int) {
	e.t.Helper()
	runs := e.runs(url)
	if len(runs) != 1 {
		e.t.Fatalf("%s: %d run records, want 1", url, len(runs))
	}
	if r := runs[0]; r.Status != status || r.Complete != complete || r.ExitCode != exit {
		e.t.Errorf("%s: run = {status %s complete %v exit %d}, want {%s %v %d}", url, r.Status, r.Complete, r.ExitCode, status, complete, exit)
	}
}

func (e *mktEnv) wantNoRun(url string) {
	e.t.Helper()
	if n := len(e.runs(url)); n != 0 {
		e.t.Errorf("%s: %d run records, want none", url, n)
	}
}

func eachMktEnv(t *testing.T, fn func(t *testing.T, e *mktEnv)) {
	for _, k := range rekeyKinds {
		for _, js := range []bool{false, true} {
			mode := "text"
			if js {
				mode = "json"
			}
			t.Run(k.name+"/"+mode, func(t *testing.T) {
				fn(t, &mktEnv{t: t, sqlite: k.sqlite, json: js, dir: t.TempDir()})
			})
		}
	}
}

func wantTarget(t *testing.T, got scrapeTargetResult, url, status string) {
	t.Helper()
	if got.URL != url || got.Status != status {
		t.Errorf("target line = {%s %s}, want {%s %s}", got.URL, got.Status, url, status)
	}
}

func wantSummary(t *testing.T, got, want scrapeSummaryResult) {
	t.Helper()
	if got != want {
		t.Errorf("summary = %+v, want %+v", got, want)
	}
}

// (a) A cancelled target keeps what it collected but is not marked scraped, so
// --stale picks it up again; the targets after it are skipped.
func TestMarketplacePins_interruptedTarget(t *testing.T) {
	eachMktEnv(t, func(t *testing.T, e *mktEnv) {
		newURL, oldURL, after := mktPrefix+"int-new", mktPrefix+"int-old", mktPrefix+"after"
		old := time.Now().UTC().Add(-72 * time.Hour).Truncate(time.Second)
		e.seed(oldURL, 0, &old)

		res := e.run(nil, newURL, after)
		if res.code != ExitInterrupted {
			t.Fatalf("exit %d, want %d", res.code, ExitInterrupted)
		}
		if n := e.scenes(newURL); n != 3 {
			t.Errorf("partial scenes saved = %d, want 3", n)
		}
		e.wantRun(newURL, statusInterrupted, false, ExitInterrupted)
		e.wantNoRun(after)
		if n := e.scenes(after); n != 0 {
			t.Errorf("skipped target saved %d scenes", n)
		}
		s, ok := e.studio(newURL)
		switch {
		case !e.sqlite && ok:
			t.Errorf("flat store reports a studio row: %+v", s)
		case e.sqlite && (!ok || s.LastScrapedAt != nil):
			t.Errorf("new studio row = %+v (found %v), want a row with no stamp", s, ok)
		}
		if _, ok := e.studio(after); ok {
			t.Error("skipped target has a studio row")
		}

		res2 := e.run(nil, oldURL)
		if res2.code != ExitInterrupted {
			t.Fatalf("existing: exit %d", res2.code)
		}
		if e.sqlite {
			if s, _ := e.studio(oldURL); s.LastScrapedAt == nil || !s.LastScrapedAt.Equal(old) {
				t.Errorf("existing stamp = %v, want it kept at %v", s.LastScrapedAt, old)
			}
		}
		e.wantRun(oldURL, statusInterrupted, false, ExitInterrupted)

		if e.json {
			tl := res.targets()
			if len(tl) != 2 {
				t.Fatalf("%d target lines, want 2", len(tl))
			}
			wantTarget(t, tl[0], newURL, statusInterrupted)
			wantTarget(t, tl[1], after, statusSkipped)
			if tl[0].ScenesSaved != 3 || tl[0].Complete == nil || *tl[0].Complete {
				t.Errorf("interrupted line: saved %d complete %v", tl[0].ScenesSaved, tl[0].Complete)
			}
			if ev := res.events[0]; ev.ok || ev.je == nil || ev.je.Code != codeInterrupted {
				t.Errorf("interrupted line ok=%v error=%+v", ev.ok, ev.je)
			}
			wantSummary(t, res.sum, scrapeSummaryResult{Targets: 2, Skipped: 1, Interrupted: true})
		} else {
			mustContain(t, res.stdout, "Partial save complete: 3 scenes")
		}
	})
}

// (b) A creator with nothing to list is a finished scrape: stamped, recorded,
// exit 0. Only a --full over stored scenes refuses an empty result.
func TestMarketplacePins_zeroScenes(t *testing.T) {
	eachMktEnv(t, func(t *testing.T, e *mktEnv) {
		url := mktPrefix + "empty-new"
		res := e.run(nil, url)
		if res.code != 0 {
			t.Fatalf("exit %d", res.code)
		}
		if s, ok := e.studio(url); e.sqlite && (!ok || s.LastScrapedAt == nil) {
			t.Errorf("studio = %+v (found %v), want a stamped row", s, ok)
		}
		if _, err := os.Stat(writtenPaths(url, e.dir, []string{"json"})[0]); !e.sqlite && err != nil {
			t.Errorf("flat file for an empty studio: %v", err)
		}
		if n := e.scenes(url); n != 0 {
			t.Errorf("%d scenes stored", n)
		}
		e.wantRun(url, statusSaved, true, 0)
		if e.json {
			tl := res.targets()
			if len(tl) != 1 || tl[0].Status != statusSaved || tl[0].ScenesSaved != 0 || tl[0].Complete == nil || !*tl[0].Complete || !res.events[0].ok {
				t.Errorf("target lines = %+v", tl)
			}
			wantSummary(t, res.sum, scrapeSummaryResult{Targets: 1, Saved: 1})
		} else {
			mustContain(t, res.stdout, "Done: 0 scenes saved")
		}
	})
}

func TestMarketplacePins_zeroScenesFullRefused(t *testing.T) {
	eachMktEnv(t, func(t *testing.T, e *mktEnv) {
		url := mktPrefix + "empty-stored"
		old := time.Now().UTC().Add(-72 * time.Hour).Truncate(time.Second)
		e.seed(url, 3, &old)

		res := e.run(func(o *scrapeOpts) { o.full = true }, url)
		if res.code != ExitRefused {
			t.Fatalf("exit %d, want %d", res.code, ExitRefused)
		}
		if n := e.scenes(url); n != 3 {
			t.Errorf("stored scenes = %d, want the 3 kept", n)
		}
		if e.sqlite {
			if s, _ := e.studio(url); s.LastScrapedAt == nil || !s.LastScrapedAt.Equal(old) {
				t.Errorf("stamp = %v, want it kept at %v", s.LastScrapedAt, old)
			}
		}
		e.wantRun(url, statusRefused, true, ExitRefused)
		if e.json {
			tl := res.targets()
			if len(tl) != 1 || tl[0].Status != statusRefused || tl[0].RefusalReason != refusalZeroScenes || res.events[0].ok {
				t.Errorf("target lines = %+v", tl)
			}
			if je := res.events[0].je; je == nil || je.Code != codeRefused {
				t.Errorf("error = %+v", je)
			}
			wantSummary(t, res.sum, scrapeSummaryResult{Targets: 1, Refused: 1})
		}
	})
}

// (c) A failing target never stops the loop; the exit code is the worst one.
func TestMarketplacePins_middleTargetFails(t *testing.T) {
	for _, bad := range []string{"startfail", "errfail"} {
		t.Run(bad, func(t *testing.T) {
			eachMktEnv(t, func(t *testing.T, e *mktEnv) {
				a, mid, b := mktPrefix+"ok-a", mktPrefix+bad, mktPrefix+"ok-b"
				res := e.run(nil, a, mid, b)
				if res.code != ExitFailure {
					t.Fatalf("exit %d, want %d", res.code, ExitFailure)
				}
				if e.scenes(a) != 2 || e.scenes(b) != 2 || e.scenes(mid) != 0 {
					t.Errorf("scenes a=%d mid=%d b=%d, want 2 0 2", e.scenes(a), e.scenes(mid), e.scenes(b))
				}
				e.wantRun(a, statusSaved, true, 0)
				e.wantRun(b, statusSaved, true, 0)
				e.wantRun(mid, statusFailed, false, ExitFailure)
				if _, ok := e.studio(mid); ok {
					t.Error("failed target has a studio row")
				}
				if e.json {
					tl := res.targets()
					if len(tl) != 3 {
						t.Fatalf("%d target lines, want 3", len(tl))
					}
					wantTarget(t, tl[0], a, statusSaved)
					wantTarget(t, tl[1], mid, statusFailed)
					wantTarget(t, tl[2], b, statusSaved)
					if res.events[1].ok || res.events[1].je == nil {
						t.Errorf("failed line ok=%v error=%+v", res.events[1].ok, res.events[1].je)
					}
					wantSummary(t, res.sum, scrapeSummaryResult{Targets: 3, Saved: 2, Failed: 1})
					if last := res.events[len(res.events)-1]; last.typ != lineSummary || last.ok {
						t.Errorf("last event = %+v", last)
					}
				}
			})
		})
	}
}

// A refusal and a failure in one run: failure outranks refusal, and the
// targets around them still run.
func TestMarketplacePins_worstExitCode(t *testing.T) {
	eachMktEnv(t, func(t *testing.T, e *mktEnv) {
		refused, bad, good := mktPrefix+"empty-stored", mktPrefix+"startfail", mktPrefix+"ok-z"
		e.seed(refused, 3, nil)
		full := func(o *scrapeOpts) { o.full = true }

		res := e.run(full, refused, good)
		if res.code != ExitRefused || e.scenes(good) != 2 {
			t.Errorf("refusal then ok: exit %d, good scenes %d", res.code, e.scenes(good))
		}
		res = e.run(full, refused, bad, good)
		if res.code != ExitFailure {
			t.Errorf("refusal and failure: exit %d, want %d", res.code, ExitFailure)
		}
		if e.json {
			wantSummary(t, res.sum, scrapeSummaryResult{Targets: 3, Saved: 1, Failed: 1, Refused: 1})
		}
	})
}

// (d) --stale selects a never-scraped studio and one whose last run was
// interrupted (no stamp), and leaves a freshly stamped one alone.
func TestMarketplacePins_staleSelection(t *testing.T) {
	for _, js := range []bool{false, true} {
		name := map[bool]string{false: "text", true: "json"}[js]
		t.Run("sqlite/"+name, func(t *testing.T) {
			e := &mktEnv{t: t, sqlite: true, json: js, dir: t.TempDir()}
			fresh, never, intr := mktPrefix+"ok-fresh", mktPrefix+"ok-never", mktPrefix+"int-stale"
			if res := e.run(nil, fresh, intr); res.code != ExitInterrupted {
				t.Fatalf("setup exit %d", res.code)
			}
			if s, _ := e.studio(intr); s.LastScrapedAt != nil {
				t.Fatalf("interrupted studio has a stamp: %v", s.LastScrapedAt)
			}
			stamp, _ := e.studio(fresh)

			res := e.run(func(o *scrapeOpts) { o.stale = "1h" }, fresh, never, intr)
			if res.code != ExitInterrupted {
				t.Fatalf("exit %d (the interrupted target is scraped again and cancels)", res.code)
			}
			if e.scenes(never) != 2 {
				t.Errorf("never-scraped studio not scraped")
			}
			if got, _ := e.studio(fresh); got.LastScrapedAt == nil || !got.LastScrapedAt.Equal(*stamp.LastScrapedAt) {
				t.Errorf("fresh stamp moved: %v -> %v", stamp.LastScrapedAt, got.LastScrapedAt)
			}
			if n := len(e.runs(fresh)); n != 1 {
				t.Errorf("fresh studio has %d runs, want only the first", n)
			}
			if js {
				tl := res.targets()
				if len(tl) != 2 {
					t.Fatalf("%d target lines, want only the 2 due", len(tl))
				}
				wantTarget(t, tl[0], never, statusSaved)
				wantTarget(t, tl[1], intr, statusInterrupted)
			}
		})
	}
	t.Run("flat refuses", func(t *testing.T) {
		e := &mktEnv{t: t, json: true, dir: t.TempDir()}
		res := e.run(func(o *scrapeOpts) { o.stale = "1h" }, mktPrefix+"ok-a")
		if res.err == nil || toJSONError(res.err).Code != codeInvalidArgs {
			t.Errorf("err = %v", res.err)
		}
	})
}

func TestMarketplacePins_staleListsDecisions(t *testing.T) {
	e := &mktEnv{t: t, sqlite: true, dir: t.TempDir()}
	fresh, never := mktPrefix+"ok-fresh", mktPrefix+"ok-never"
	e.run(nil, fresh)
	res := e.run(func(o *scrapeOpts) { o.stale = "1h" }, fresh, never)
	mustContain(t, res.stdout, "  skip  "+fresh+"  (scraped <1m ago)", "  run   "+never+"  (never scraped)", "1 of 2 studio(s) due.")
}
