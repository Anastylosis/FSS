package cmd

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func mdTargets(root string, slugs ...string) []scrapeTarget {
	out := make([]scrapeTarget, len(slugs))
	for i, s := range slugs {
		out[i] = scrapeTarget{url: root + "/c/" + s}
	}
	return out
}

func mdSlugs(root string, ts []scrapeTarget) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = strings.TrimPrefix(t.url, root+"/c/")
	}
	return out
}

// Cut-off creators first (whatever their stamp), then never scraped and never
// tried, then never scraped but tried, oldest attempt first, then oldest
// first; listing order within a group; recent ones left out.
func TestMarketQueueOrder(t *testing.T) {
	root := "https://m.example"
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	days := func(n int) time.Time { return now.Add(-time.Duration(n) * 24 * time.Hour) }
	last := map[string]time.Time{}
	for slug, at := range map[string]time.Time{"a": days(50), "d": days(40), "e": days(1), "f": days(2), "h": days(60), "i": days(40)} {
		last[root+"/c/"+slug] = at
	}
	marked := map[string]bool{root + "/c/e": true, root + "/c/b": true, root + "/c/other": true}
	attempted := map[string]time.Time{root + "/c/g": days(3), root + "/c/j": days(1), root + "/c/k": days(9), root + "/c/b": days(1)}
	q := queueState{last: last, marked: marked, attempted: attempted}
	due, upToDate, repairs := marketQueue(mdTargets(root, "a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"), q, 30*24*time.Hour, now)
	want := []string{"b", "e", "c", "k", "g", "j", "h", "a", "d", "i"}
	if got := mdSlugs(root, due); !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
	if upToDate != 1 || repairs != 2 {
		t.Errorf("upToDate %d, repairs %d", upToDate, repairs)
	}
}

func seedStudio(t *testing.T, st *store.SQLite, u string, at *time.Time, mark bool) {
	t.Helper()
	added := time.Now().UTC().Add(-100 * 24 * time.Hour)
	if err := st.UpsertStudio(store.KeyFor(u), models.Studio{URL: u, SiteID: "mktdir", AddedAt: added, LastScrapedAt: at}); err != nil {
		t.Fatal(err)
	}
	if mark {
		if _, err := st.MarkInFlight(store.KeyFor(u), added); err != nil {
			t.Fatal(err)
		}
	}
}

// The run follows the order, --limit cuts after it, and the warning names the
// creators it repairs first.
func TestMarketplaceRunOrderAndRepairList(t *testing.T) {
	s := useMarketplace(t, "a", "b", "c", "d", "e")
	dir := t.TempDir()
	st, err := store.NewSQLite(filepath.Join(dir, "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-90 * 24 * time.Hour)
	older := old.Add(-24 * time.Hour)
	recent := time.Now().UTC().Add(-time.Hour)
	seedStudio(t, st, s.root()+"/c/a", &old, false)
	seedStudio(t, st, s.root()+"/c/b", &older, false)
	seedStudio(t, st, s.root()+"/c/d", &recent, true)
	seedStudio(t, st, s.root()+"/c/e", nil, true)
	_ = st.Close()

	r := mdRun(t, s, dir, true, "yes\n", func(o *scrapeOpts) { n := 4; o.limit = &n })
	if r.err != nil {
		t.Fatal(r.err)
	}
	if want := []string{"d", "e", "c", "b"}; !reflect.DeepEqual(s.order, want) {
		t.Errorf("scraped %v, want %v", s.order, want)
	}
	for _, want := range []string{
		"creators found:   5 (5 to scrape, 0 already up to date); --limit 4 scrapes the first 4\n" +
			"       repaired first:   2 creators cut off mid-scrape by an earlier run, re-scraped in full:\n" +
			"                             " + s.root() + "/c/d\n" +
			"                             " + s.root() + "/c/e\n" +
			"       suggested delay:",
	} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("missing %q in:\n%s", want, r.stderr)
		}
	}
	if !strings.Contains(r.stdout, "[1 / 4] Incremental scrape: "+s.root()+"/c/d\n") ||
		!strings.Contains(r.stdout, "[4 / 4] Incremental scrape: "+s.root()+"/c/b\n") {
		t.Errorf("no progress header:\n%s", r.stdout)
	}
}

func TestMarketplaceRepairListCapped(t *testing.T) {
	m := &marketplace{root: "https://m.example", dir: mdSc}
	var slugs []string
	for i := 0; i < 12; i++ {
		slugs = append(slugs, fmt.Sprintf("r%02d", i))
	}
	m.repairs = mdTargets(m.root, slugs...)
	w := m.warning(&marketplaceResult{CreatorsFound: 12, Due: 12, Queued: 12, Repairs: 12})
	if !strings.Contains(w, "repaired first:   12 creators cut off") ||
		!strings.Contains(w, "/c/r09\n                             and 2 more\n") || strings.Contains(w, "/c/r10") {
		t.Errorf("warning:\n%s", w)
	}
}

func mdJSON(o *scrapeOpts) { o.machine, o.yes = true, true }

func (r mdResult) summary(t *testing.T) scrapeSummaryResult {
	t.Helper()
	last := r.events[len(r.events)-1]
	if last.typ != lineSummary {
		t.Fatalf("last line %s", last.typ)
	}
	return last.result.(scrapeSummaryResult)
}

// Ctrl-C mid-creator names it, says how far the run got, and emits no line
// per creator left; the next run repairs it first.
func TestMarketplaceInterruptMidCreator(t *testing.T) {
	for _, jsonMode := range []bool{false, true} {
		t.Run(fmt.Sprintf("json=%v", jsonMode), func(t *testing.T) {
			s := useMarketplace(t, "a", "b", "c", "d")
			s.cutAt = "b"
			dir := t.TempDir()
			var mod func(*scrapeOpts)
			if jsonMode {
				mod = mdJSON
			}
			r := mdRun(t, s, dir, true, "yes\n", mod)
			if r.code != ExitInterrupted {
				t.Fatalf("exit %d: %v", r.code, r.err)
			}
			if !reflect.DeepEqual(s.order, []string{"a", "b"}) {
				t.Errorf("scraped %v", s.order)
			}
			cut := s.root() + "/c/b"
			for _, want := range []string{
				"[warn] interrupted while scraping " + cut + "\n",
				"(mktdir creator 2 of 4): it is only partly stored.",
				"1 of 4 creators finished, 3 remain. Run the same command again to continue;",
				"this creator will be re-scraped in full first.",
			} {
				if !strings.Contains(r.stderr, want) {
					t.Errorf("missing %q in:\n%s", want, r.stderr)
				}
			}
			if jsonMode {
				tg := r.targets()
				if len(tg) != 2 || tg[0].Status != statusSaved || tg[1].Status != statusInterrupted {
					t.Fatalf("targets = %+v", tg)
				}
				sum := r.summary(t)
				want := &marketStop{Reason: stopInterrupted, Finished: 1, Remaining: 3, CutOff: cut}
				if !reflect.DeepEqual(sum.Marketplace.Stopped, want) || sum.Skipped != 0 || !sum.Interrupted {
					t.Errorf("summary = %+v, stopped %+v", sum, sum.Marketplace.Stopped)
				}
				if je := r.events[len(r.events)-1].je; je == nil || je.Code != codeInterrupted {
					t.Errorf("summary error %+v", je)
				}
			}

			s.cutAt, s.order = "", nil
			r = mdRun(t, s, dir, true, "", mdJSON)
			if r.err != nil {
				t.Fatal(r.err)
			}
			if !reflect.DeepEqual(s.order, []string{"b", "c", "d"}) {
				t.Errorf("second run scraped %v, want b repaired first", s.order)
			}
			if tg := r.targets(); len(tg) != 3 || !tg[0].Repair || r.summary(t).Marketplace.Repairs != 1 {
				t.Errorf("second run targets %+v", tg)
			}
			if !strings.Contains(r.stderr, "repaired first:   1 creator cut off mid-scrape by an earlier run, re-scraped in full:\n                             "+cut+"\n") {
				t.Errorf("second run stderr:\n%s", r.stderr)
			}
		})
	}
}

// An interrupt that leaves nothing partly stored (before the creator stored
// a scene, or after one finished) names no creator.
func TestMarketplaceInterruptBetweenCreators(t *testing.T) {
	t.Run("nothing stored", func(t *testing.T) {
		s := useMarketplace(t, "a", "b", "c", "d")
		s.cancelAt = "b"
		r := mdRun(t, s, t.TempDir(), true, "", mdJSON)
		if r.code != ExitInterrupted {
			t.Fatalf("exit %d: %v", r.code, r.err)
		}
		if !strings.Contains(r.stderr, "[warn] interrupted: 1 of 4 creators finished, 3 remain.\n       Run the same command again to continue.\n") ||
			strings.Contains(r.stderr, "it is only partly stored.") {
			t.Errorf("stderr:\n%s", r.stderr)
		}
		want := &marketStop{Reason: stopInterrupted, Finished: 1, Remaining: 3}
		if got := r.summary(t).Marketplace.Stopped; !reflect.DeepEqual(got, want) {
			t.Errorf("stopped = %+v", got)
		}
		if len(r.targets()) != 2 {
			t.Errorf("targets = %+v", r.targets())
		}
	})
	t.Run("after a creator finished", func(t *testing.T) {
		s := useMarketplace(t, "a", "b", "c")
		sink := &pkgbSink{}
		r := mdRun(t, s, t.TempDir(), true, "", func(o *scrapeOpts) {
			mdJSON(o)
			o.emit = func(typ string, ok bool, res any, je *jsonError) {
				sink.emit(typ, ok, res, je)
				if typ == lineTarget {
					s.mu.Lock()
					cancel := s.cancel
					s.mu.Unlock()
					cancel()
				}
			}
		})
		r.events = sink.ev
		if r.code != ExitInterrupted || !reflect.DeepEqual(s.order, []string{"a"}) {
			t.Fatalf("exit %d, scraped %v: %v", r.code, s.order, r.err)
		}
		want := &marketStop{Reason: stopInterrupted, Finished: 1, Remaining: 2}
		if got := r.summary(t).Marketplace.Stopped; !reflect.DeepEqual(got, want) {
			t.Errorf("stopped = %+v", got)
		}
		if len(r.targets()) != 1 {
			t.Errorf("targets = %+v", r.targets())
		}
	})
}

var (
	err403 = fmt.Errorf("page 1: %w", &httpx.StatusError{StatusCode: 403})
	err429 = fmt.Errorf("page 1: %w", errors.Join(
		fmt.Errorf("attempt 1: %w", &httpx.StatusError{StatusCode: 503}),
		fmt.Errorf("attempt 2: %w", &httpx.StatusError{StatusCode: 429})))
	err404   = fmt.Errorf("page 1: %w", &httpx.StatusError{StatusCode: 404})
	errParse = scraper.ParseError("https://m.example/x", errors.New("no cards"))
)

func TestMarketplaceBlockBreaker(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fail    map[string]error
		trip    bool
		scraped []string
	}{
		{"trips at 3", map[string]error{"a": err403, "b": err429, "c": err403}, true, []string{"a", "b", "c"}},
		{"not at 2", map[string]error{"a": err403, "b": err429}, false, []string{"a", "b", "c", "d", "e"}},
		{"a success resets", map[string]error{"a": err403, "b": err403, "d": err403, "e": err403}, false, []string{"a", "b", "c", "d", "e"}},
		// A ban that lets page 1 through and refuses page 2 saves a scene per creator.
		{"partial creators refused later trip", map[string]error{"partiala": err429, "partialb": err403, "partialc": err429}, true, []string{"partiala", "partialb", "partialc"}},
		{"a partial creator refused later counts", map[string]error{"a": err403, "b": err403, "partialc": err429}, true, []string{"a", "b", "partialc"}},
		{"a partial creator with a parse error resets", map[string]error{"a": err403, "b": err403, "partialc": errParse, "d": err403, "e": err403}, false, []string{"a", "b", "partialc", "d", "e"}},
		{"parse and 404 reset", map[string]error{"a": err403, "b": errParse, "c": err403, "d": err404, "e": err403}, false, []string{"a", "b", "c", "d", "e"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			creators := tc.scraped
			if tc.trip {
				creators = append(slices.Clone(tc.scraped), "d", "e")
			}
			s := useMarketplace(t, creators...)
			s.fail = tc.fail
			r := mdRun(t, s, t.TempDir(), true, "", mdJSON)
			if !reflect.DeepEqual(s.order, tc.scraped) {
				t.Errorf("scraped %v, want %v", s.order, tc.scraped)
			}
			if r.code != ExitFailure {
				t.Fatalf("exit %d: %v", r.code, r.err)
			}
			sum := r.summary(t)
			je := r.events[len(r.events)-1].je
			if !tc.trip {
				if sum.Marketplace.Stopped != nil || je.Reason == reasonBlocked || strings.Contains(r.stderr, "deepens") {
					t.Errorf("tripped: %+v %+v", sum.Marketplace.Stopped, je)
				}
				return
			}
			want := &marketStop{Reason: stopBlocked, Finished: 3, Remaining: 2, Blocked: 3}
			if !reflect.DeepEqual(sum.Marketplace.Stopped, want) || len(r.targets()) != 3 || sum.Interrupted {
				t.Errorf("summary %+v, stopped %+v", sum, sum.Marketplace.Stopped)
			}
			if je == nil || je.Code != codeTransport || je.Reason != reasonBlocked {
				t.Errorf("error = %+v", je)
			}
			for _, w := range []string{
				"[warn] stopped: the last 3 creators in a row were refused with HTTP 403 or 429, so mktdir is probably blocking this run.",
				"Carrying on against a ban only deepens it.",
				"3 of 5 creators finished, 2 remain; the 3 refused creators were not marked as scraped and will be retried.",
				"run the same command again to continue",
			} {
				if !strings.Contains(r.stderr, w) {
					t.Errorf("missing %q in:\n%s", w, r.stderr)
				}
			}
		})
	}
}

// Blocked creators are not stamped, so the next run tries them again.
func TestMarketplaceBlockedCreatorsRetried(t *testing.T) {
	s := useMarketplace(t, "a", "b", "c", "d")
	s.fail = map[string]error{"b": err403, "c": err403, "d": err429}
	dir := t.TempDir()
	r := mdRun(t, s, dir, true, "", mdJSON)
	if r.code != ExitFailure || r.summary(t).Marketplace.Stopped == nil {
		t.Fatalf("exit %d: %v", r.code, r.err)
	}
	st, err := store.NewSQLite(filepath.Join(dir, "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"b", "c", "d"} {
		if sd, err := st.Studio(store.KeyFor(s.root() + "/c/" + slug)); err != nil || (sd != nil && sd.LastScrapedAt != nil) {
			t.Errorf("%s stamped: %+v %v", slug, sd, err)
		}
	}
	_ = st.Close()

	s.fail, s.order = map[string]error{}, nil
	r = mdRun(t, s, dir, true, "", mdJSON)
	if r.err != nil {
		t.Fatal(r.err)
	}
	if !reflect.DeepEqual(s.order, []string{"b", "c", "d"}) {
		t.Errorf("second run scraped %v", s.order)
	}
}

// The [n / total] header is for marketplace runs only.
func TestProgressHeaderMarketplaceOnly(t *testing.T) {
	s := useMarketplace(t, "a", "b")
	r := mdRun(t, s, t.TempDir(), true, "yes\n", nil)
	if r.err != nil || !strings.Contains(r.stdout, "[1 / 2] Incremental scrape: ") || !strings.Contains(r.stdout, "[2 / 2] Incremental scrape: ") {
		t.Fatalf("%v\n%s", r.err, r.stdout)
	}

	dir := t.TempDir()
	o, _ := pkgbOpts(t, dir, pkgbFast+"h1", pkgbFast+"h2")
	o.machine, o.emit = false, nil
	var err error
	out := captureStdout(t, func() { _, err = scrapeCore(t.Context(), pkgbCfg(), o) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Incremental scrape: "+pkgbFast+"h1") || strings.Contains(out, "[1 / 2]") || strings.Contains(out, " / 2] ") {
		t.Errorf("ordinary run:\n%s", out)
	}
}

// Cancelled after the yes, before the first creator: no line per creator.
func TestMarketplaceCancelledAtSetup(t *testing.T) {
	sink := &pkgbSink{}
	var errBuf strings.Builder
	rep := newScrapeReporter(scrapeOpts{machine: true, emit: sink.emit, stderr: &errBuf})
	rep.sum.Marketplace = &marketplaceResult{SiteID: "mktdir", Queued: 5}
	err := cancelledAtSetup(rep, scrapeRun{}, mdTargets("https://m.example", "a", "b", "c", "d", "e"), true)
	if exitCodeOf(err) != ExitInterrupted || len(sink.ev) != 1 || sink.ev[0].typ != lineSummary {
		t.Fatalf("exit %d, events %+v", exitCodeOf(err), sink.ev)
	}
	want := &marketStop{Reason: stopInterrupted, Remaining: 5}
	if got := rep.sum.Marketplace.Stopped; !reflect.DeepEqual(got, want) || !strings.Contains(errBuf.String(), "0 of 5 creators finished, 5 remain") {
		t.Errorf("stopped %+v, stderr %s", got, errBuf.String())
	}
}

// With --progress the way-out is one warning line about the run, after the
// last target line; an interrupt after the last creator finished has none.
func TestMarketplaceStoppedProgressLine(t *testing.T) {
	s := useMarketplace(t, "a", "b", "c")
	s.cutAt = "b"
	r := mdRun(t, s, t.TempDir(), true, "", func(o *scrapeOpts) { mdJSON(o); o.progress = true })
	n := len(r.events)
	if r.code != ExitInterrupted || n < 3 || r.events[n-3].typ != lineTarget || r.events[n-2].typ != lineWarning {
		t.Fatalf("exit %d, events %+v", r.code, r.events)
	}
	w := r.events[n-2].result.(scrapeWarningResult)
	if w.Code != "marketplace_stopped" || w.URL != "" || !strings.Contains(w.Message, "only partly stored") {
		t.Errorf("warning = %+v", w)
	}

	s = useMarketplace(t, "a", "b")
	sink, lines := &pkgbSink{}, 0
	r = mdRun(t, s, t.TempDir(), true, "", func(o *scrapeOpts) {
		mdJSON(o)
		o.emit = func(typ string, ok bool, res any, je *jsonError) {
			sink.emit(typ, ok, res, je)
			if typ == lineTarget {
				if lines++; lines == 2 {
					s.cancel()
				}
			}
		}
	})
	r.events = sink.ev
	if sum := r.summary(t); r.code != ExitInterrupted || sum.Marketplace.Stopped != nil || strings.Contains(r.stderr, "remain") {
		t.Errorf("exit %d, stopped %+v, stderr:\n%s", r.code, sum.Marketplace.Stopped, r.stderr)
	}
}

// A creator that always fails is never stamped. It must not hold the head of
// the queue: creators never tried come first, then the failed ones, oldest
// attempt first.
func TestMarketplaceFailingCreatorsDoNotHoldTheQueue(t *testing.T) {
	s := useMarketplace(t, "a", "b", "c", "d", "e", "f", "g")
	s.fail = map[string]error{"a": err403, "c": err403, "e": err403}
	dir := t.TempDir()
	mdRun(t, s, dir, true, "", mdJSON)
	if !reflect.DeepEqual(s.order, []string{"a", "b", "c", "d", "e", "f", "g"}) {
		t.Fatalf("run 1 scraped %v", s.order)
	}

	s.creators = append(s.creators, "h", "i")
	s.order = nil
	mdRun(t, s, dir, true, "", func(o *scrapeOpts) { mdJSON(o); n := 2; o.limit = &n })
	if !reflect.DeepEqual(s.order, []string{"h", "i"}) {
		t.Errorf("run 2 scraped %v, want the new creators before the failing ones", s.order)
	}

	s.creators = append(s.creators, "j")
	s.order = nil
	mdRun(t, s, dir, true, "", mdJSON)
	if !reflect.DeepEqual(s.order, []string{"j", "a", "c", "e"}) {
		t.Errorf("run 3 scraped %v, want j, then the failing ones oldest attempt first", s.order)
	}
}

// --limit with creators that always fail still makes progress.
func TestMarketplaceLimitPastFailingCreators(t *testing.T) {
	s := useMarketplace(t, "x", "y", "z", "w")
	s.fail = map[string]error{"x": err403, "y": err404}
	dir := t.TempDir()
	limit := func(o *scrapeOpts) { mdJSON(o); n := 2; o.limit = &n }
	mdRun(t, s, dir, true, "", limit)
	s.order = nil
	mdRun(t, s, dir, true, "", limit)
	if !reflect.DeepEqual(s.order, []string{"z", "w"}) {
		t.Errorf("run 2 scraped %v, want the two never tried", s.order)
	}
	s.order = nil
	mdRun(t, s, dir, true, "", limit)
	if !reflect.DeepEqual(s.order, []string{"x", "y"}) {
		t.Errorf("run 3 scraped %v, want the failing ones again", s.order)
	}
}
