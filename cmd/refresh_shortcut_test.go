package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/creatoractivity"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// mdActDir is mdDir with an activity source, registered apart so that the
// plain fake, and every golden built on it, never reads one.
type mdActDir struct {
	mdDir
	src atomic.Pointer[actSource]
}

// actSource is what the fake's activity read returns. Each read makes
// `requests` requests to /videos, paced like the real one.
type actSource struct {
	newest   map[string]time.Duration // slug -> age of its newest video
	undated  []string
	entries  int
	unattr   int
	recent   int // dated within the ceiling; default every creator listed
	recentUn int // of those, naming no creator
	requests int
	err      error
	cancelAt bool // cancel the run during the read

	mu    sync.Mutex
	reads int
}

var mdActSc = &mdActDir{}

func init() { scraper.Register(mdActSc) }

func (d *mdActDir) ID() string { return "mktact" }

func (d *mdActDir) ListCreatorActivity(ctx context.Context, _ creatoractivity.Opts) (creatoractivity.Activity, int, error) {
	s, src := d.cur.Load(), d.src.Load()
	src.mu.Lock()
	src.reads++
	src.mu.Unlock()
	none := creatoractivity.Activity{}
	n := 0
	for i := 0; i < src.requests; i++ {
		if !s.pace(ctx) {
			return none, n, ctx.Err()
		}
		if err := get(s.root() + "/videos"); err != nil {
			return none, n, err
		}
		n++
	}
	if src.cancelAt {
		s.mu.Lock()
		cancel := s.cancel
		s.mu.Unlock()
		cancel()
		return none, n, ctx.Err()
	}
	if src.err != nil {
		return none, n, src.err
	}
	act := creatoractivity.Activity{Newest: map[string]time.Time{}, Entries: src.entries, Unattributed: src.unattr,
		Recent: src.recent, RecentUnattributed: src.recentUn}
	now := time.Now().UTC()
	for slug, age := range src.newest {
		act.Newest[s.root()+"/c/"+slug] = now.Add(-age)
	}
	for _, slug := range src.undated {
		act.Undated = append(act.Undated, s.root()+"/c/"+slug)
	}
	if act.Entries == 0 {
		act.Entries = len(src.newest) + len(src.undated)
	}
	if act.Recent == 0 {
		act.Recent = len(src.newest)
	}
	return act, n, nil
}

func (src *actSource) readCount() int {
	src.mu.Lock()
	defer src.mu.Unlock()
	return src.reads
}

func useActMarketplace(t *testing.T, src *actSource, creators ...string) *mdSite {
	t.Helper()
	s := useMarketplace(t, creators...)
	mdSc.cur.Store(nil)
	mdActSc.cur.Store(s)
	if src.requests == 0 {
		src.requests = 3
	}
	mdActSc.src.Store(src)
	t.Cleanup(func() {
		mdActSc.cur.Store(nil)
		mdActSc.src.Store(nil)
	})
	return s
}

const day = 24 * time.Hour

// stampCreators writes a database where each slug was last scraped age ago;
// a negative age leaves the studio unstamped, and marked slugs are cut off.
func stampCreators(t *testing.T, s *mdSite, ages map[string]time.Duration, marked ...string) string {
	t.Helper()
	db := filepath.Join(t.TempDir(), "m.db")
	st, err := store.NewSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for slug, age := range ages {
		u := s.root() + "/c/" + slug
		at := now.Add(-age)
		studio := models.Studio{URL: u, SiteID: "mktact", AddedAt: at, LastScrapedAt: &at}
		if age < 0 {
			studio.LastScrapedAt = nil
		}
		if err := st.UpsertStudio(store.KeyFor(u), studio); err != nil {
			t.Fatal(err)
		}
	}
	for _, slug := range marked {
		if _, err := st.MarkInFlight(store.KeyFor(s.root()+"/c/"+slug), now); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	return db
}

func dueOf(t *testing.T, s *mdSite, db string, shortcut bool) (dueQueue, []string, error) {
	t.Helper()
	d, err := scraper.DirectoryForURL(s.root())
	if err != nil {
		t.Fatal(err)
	}
	m := &marketplace{root: s.root(), dir: d, dbPath: db, window: defaultMarketWindow, shortcut: shortcut}
	m.resolveDelay(false, siteSettings{})
	var ts []scrapeTarget
	for _, c := range s.creators {
		ts = append(ts, scrapeTarget{url: s.root() + "/c/" + c})
	}
	s.mu.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.mu.Unlock()
	defer cancel()
	dq, err := m.dueFrom(ctx, ts)
	return dq, slugs(s, strings.Join(func() []string {
		var u []string
		for _, t := range dq.due {
			u = append(u, t.url)
		}
		return u
	}(), "\n")), err
}

// The rule: skipped only when stamped, not cut off, past the window, under
// the ceiling, listed in the sitemap with a date, and its newest video older
// than the stamp by more than the margin.
var ruleCreators = []string{"new", "fresh", "idle", "newer", "inmargin", "marked", "absent", "undated", "ceiling", "idle2"}

func ruleSite(t *testing.T, src *actSource) (*mdSite, string) {
	t.Helper()
	s := useActMarketplace(t, src, ruleCreators...)
	db := stampCreators(t, s, map[string]time.Duration{
		"fresh":    time.Hour,
		"idle":     40 * day,
		"idle2":    35 * day,
		"newer":    40 * day,
		"inmargin": 40 * day,
		"marked":   40 * day,
		"absent":   40 * day,
		"undated":  40 * day,
		"ceiling":  100 * day,
	}, "marked")
	return s, db
}

func ruleSource() *actSource {
	return &actSource{newest: map[string]time.Duration{
		"new":      day,
		"fresh":    2 * day,
		"idle":     60 * day,
		"idle2":    35*day + shortcutMargin + time.Hour,
		"newer":    10 * day,
		"inmargin": 43 * day,
		"marked":   60 * day,
		"ceiling":  200 * day,
	}, undated: []string{"undated"}}
}

func TestRefreshShortcutRule(t *testing.T) {
	src := ruleSource()
	s, db := ruleSite(t, src)
	dq, due, err := dueOf(t, s, db, true)
	if err != nil {
		t.Fatal(err)
	}
	if dq.shortcut == nil || !dq.shortcut.Used || dq.shortcut.Requests != 3 {
		t.Fatalf("shortcut = %+v", dq.shortcut)
	}
	if dq.unchanged != 2 || dq.upToDate != 1 || dq.repairs != 1 {
		t.Errorf("unchanged %d, up to date %d, repairs %d", dq.unchanged, dq.upToDate, dq.repairs)
	}
	// marked first, then never scraped, then oldest stamp first.
	want := []string{"marked", "new", "ceiling", "newer", "inmargin", "absent", "undated"}
	if !slices.Equal(due, want) {
		t.Errorf("due = %v, want %v", due, want)
	}
	if got := dq.unchanged + dq.upToDate + len(dq.due); got != len(ruleCreators) {
		t.Errorf("unchanged + up to date + due = %d, want %d", got, len(ruleCreators))
	}

	// Without the flag: no read, every past-window creator due.
	dq, due, err = dueOf(t, s, db, false)
	if err != nil || dq.shortcut != nil || dq.unchanged != 0 || len(due) != 9 || src.readCount() != 1 {
		t.Errorf("without --refresh-shortcut: %+v, due %v, reads %d, %v", dq.shortcut, due, src.readCount(), err)
	}
}

// Every way the source can be wrong leaves it unused: nobody is skipped.
func TestRefreshShortcutFallsBack(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		set          func(*actSource)
	}{
		{"read failed", shortcutFailed, func(a *actSource) {
			a.err = scraper.ParseError("http://x/sitemap-videos-3.xml", errors.New("truncated"))
		}},
		{"too few creators", shortcutImplausible, func(a *actSource) {
			a.newest = map[string]time.Duration{"new": day, "idle": 60 * day}
		}},
		{"too many unattributed", shortcutImplausible, func(a *actSource) { a.entries, a.unattr = 100, 11 }},
		{"recent entries name no creator", shortcutUnattributed, func(a *actSource) { a.recent, a.recentUn = 1000, 11 }},
		{"stale", shortcutStale, func(a *actSource) {
			for k := range a.newest {
				a.newest[k] += 4 * day
			}
		}},
		{"no readable date", shortcutImplausible, func(a *actSource) {
			for k := range a.newest {
				a.undated = append(a.undated, k)
			}
			a.newest = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := ruleSource()
			tc.set(src)
			s, db := ruleSite(t, src)
			dq, due, err := dueOf(t, s, db, true)
			if err != nil {
				t.Fatal(err)
			}
			if dq.shortcut == nil || dq.shortcut.Used || dq.shortcut.Reason != tc.reason || dq.shortcut.Detail == "" {
				t.Fatalf("shortcut = %+v", dq.shortcut)
			}
			if dq.unchanged != 0 || len(due) != len(ruleCreators)-1 {
				t.Errorf("unchanged %d, due %v", dq.unchanged, due)
			}
		})
	}
}

// The source is read only when some creator could be skipped.
func TestRefreshShortcutReadsOnlyWhenItCouldSkip(t *testing.T) {
	src := ruleSource()
	s := useActMarketplace(t, src, "new", "fresh", "marked", "ceiling")
	db := stampCreators(t, s, map[string]time.Duration{"fresh": time.Hour, "marked": 40 * day, "ceiling": 100 * day}, "marked")
	dq, due, err := dueOf(t, s, db, true)
	if err != nil || dq.shortcut != nil || len(due) != 3 {
		t.Fatalf("%+v, due %v: %v", dq.shortcut, due, err)
	}
	if src.readCount() != 0 || s.count("/videos") != 0 {
		t.Errorf("read %d times, %d requests", src.readCount(), s.count("/videos"))
	}
	// No database: everyone is due and nothing is read.
	if _, _, err := dueOf(t, s, filepath.Join(t.TempDir(), "none.db"), true); err != nil || src.readCount() != 0 {
		t.Errorf("no database: reads %d, %v", src.readCount(), err)
	}
}

func TestRefreshShortcutInterrupted(t *testing.T) {
	src := ruleSource()
	src.cancelAt = true
	s, db := ruleSite(t, src)
	if _, _, err := dueOf(t, s, db, true); exitCodeOf(err) != ExitInterrupted {
		t.Fatalf("exit %d: %v", exitCodeOf(err), err)
	}
}

// fss discover --due lists exactly what the scrape then scrapes, and both
// report the same counts; the sitemap requests take the run's pacer.
func TestRefreshShortcutDiscoverAndScrapeAgree(t *testing.T) {
	isolateConfig(t)
	src := ruleSource()
	s, db := ruleSite(t, src)
	s.suggested, s.paced = 5*time.Millisecond, true

	out, _, err := discoverRun(t, s.root(), "--due", "--refresh-shortcut", "--format", "json", "--db="+db)
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Result discoverResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	d := env.Result
	if d.Unchanged != 2 || d.RefreshShortcut == nil || !d.RefreshShortcut.Used || d.Due != 7 || d.Creators == nil {
		t.Fatalf("discover: %+v", d)
	}
	if !strings.Contains(out, `"unchanged":2,"refreshShortcut":{"used":true,"requests":3}`) {
		t.Errorf("JSON: %s", out)
	}
	listed := slugs(s, strings.Join(*d.Creators, "\n"))

	_, errOut, err := discoverRun(t, s.root(), "--due", "--refresh-shortcut", "--db="+db)
	if err != nil || !strings.Contains(errOut, "7 of 10 creators due; 2 unchanged per the site's video sitemap (3 requests), not listed") {
		t.Errorf("discover text stderr %q: %v", errOut, err)
	}
	if _, _, err := discoverRun(t, s.root(), "--refresh-shortcut"); err == nil || toJSONError(err).Code != codeInvalidArgs {
		t.Errorf("--refresh-shortcut without --due: %v", err)
	}

	s.mu.Lock()
	s.pacers = nil
	s.mu.Unlock()
	dir := filepath.Dir(db)
	r := mdRun(t, s, dir, true, "yes\n", func(o *scrapeOpts) { o.db, o.shortcut = &db, true })
	if r.err != nil {
		t.Fatal(r.err)
	}
	s.mu.Lock()
	order := slices.Clone(s.order)
	pacers := slices.Clone(s.pacers)
	s.mu.Unlock()
	if !slices.Equal(order, listed) {
		t.Errorf("scraped %v, discover listed %v", order, listed)
	}
	m := r.sum.Marketplace
	if m == nil || m.Unchanged != d.Unchanged || m.Due != d.Due || m.UpToDate != d.UpToDate || m.CreatorsFound != m.Empty+m.UpToDate+m.Unchanged+m.Due {
		t.Errorf("scrape summary %+v, discover %+v", m, d)
	}
	for _, want := range []string{
		"creators found:   10 (7 to scrape, 1 already up to date, 2 unchanged)",
		"refresh shortcut: the site's video sitemap (3 requests) lists no video newer than the last",
		"scrape for 2 creators past the window; they are skipped.",
		"With --refresh-shortcut a creator whose new video the site lists without naming them",
		"is not visited until its last scrape is 90 days old.",
	} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("warning lacks %q:\n%s", want, r.stderr)
		}
	}
	// listing (1) + sitemap (3) + 7 creators, every one on the listing's pacer
	if len(pacers) != 11 {
		t.Errorf("%d paced requests, want 11", len(pacers))
	}
	for i, p := range pacers {
		if p == nil || p != pacers[0] {
			t.Errorf("request %d paced by %p, want the run's pacer %p", i, p, pacers[0])
		}
	}
}

func TestRefreshShortcutWarningWhenNotUsed(t *testing.T) {
	src := ruleSource()
	src.err = errors.New("sitemap-videos-4.xml: unexpected EOF")
	s, db := ruleSite(t, src)
	r := mdRun(t, s, filepath.Dir(db), true, "yes\n", func(o *scrapeOpts) { o.db, o.shortcut = &db, true })
	if r.err != nil {
		t.Fatal(r.err)
	}
	if !strings.Contains(r.stderr, "refresh shortcut: not used (failed): sitemap-videos-4.xml: unexpected EOF;\n") ||
		!strings.Contains(r.stderr, "every creator past the window is due.") ||
		!strings.Contains(r.stderr, "creators found:   10 (9 to scrape, 1 already up to date)") {
		t.Errorf("warning:\n%s", r.stderr)
	}
	if m := r.sum.Marketplace; m.Unchanged != 0 || m.RefreshShortcut == nil || m.RefreshShortcut.Reason != shortcutFailed {
		t.Errorf("summary: %+v", m)
	}
}

// When the shortcut leaves nothing due, the run says why instead of claiming
// every creator was scraped within the window.
func TestRefreshShortcutNothingToDo(t *testing.T) {
	src := &actSource{newest: map[string]time.Duration{"a": 60 * day, "b": day}}
	s := useActMarketplace(t, src, "a", "b")
	db := stampCreators(t, s, map[string]time.Duration{"a": 40 * day, "b": time.Hour})
	r := mdRun(t, s, filepath.Dir(db), true, "", func(o *scrapeOpts) { o.db, o.shortcut = &db, true })
	if r.err != nil {
		t.Fatal(r.err)
	}
	if !strings.Contains(r.stderr, "nothing to do: of 2 creators, 1 were scraped within the last 30d and 1 have no video newer than") ||
		strings.Contains(r.stderr, "Type yes") || s.sceneHits() != 0 {
		t.Errorf("stderr:\n%s", r.stderr)
	}
	r = mdRun(t, s, filepath.Dir(db), true, "yes\n", func(o *scrapeOpts) { o.db = &db })
	if r.err != nil || s.count("/c/a") != 1 || strings.Contains(r.stderr, "refresh shortcut") || s.count("/videos") != 3 {
		t.Errorf("without --refresh-shortcut: %v, hits %v\n%s", r.err, s.hits, r.stderr)
	}
}

// The shortcut is opt-in: without the flag the sitemap is never requested and
// every creator past the window is due, on scrape and discover alike.
func TestRefreshShortcutIsOptIn(t *testing.T) {
	isolateConfig(t)
	src := ruleSource()
	s, db := ruleSite(t, src)
	out, _, err := discoverRun(t, s.root(), "--due", "--format", "json", "--db="+db)
	if err != nil || strings.Contains(out, "refreshShortcut") || strings.Contains(out, `"unchanged"`) {
		t.Errorf("discover: %v\n%s", err, out)
	}
	r := mdRun(t, s, filepath.Dir(db), true, "yes\n", func(o *scrapeOpts) { o.db = &db })
	if r.err != nil || r.sum.Marketplace.RefreshShortcut != nil || r.sum.Marketplace.Due != 9 || strings.Contains(r.stderr, "refresh shortcut") {
		t.Errorf("scrape: %v, %+v\n%s", r.err, r.sum.Marketplace, r.stderr)
	}
	if src.readCount() != 0 || s.count("/videos") != 0 {
		t.Errorf("read %d times, %d requests", src.readCount(), s.count("/videos"))
	}
}

// One recent unattributed entry per hundred dated ones is the most the
// shortcut accepts.
func TestRefreshShortcutUnattributedBoundary(t *testing.T) {
	src := ruleSource()
	src.recent, src.recentUn = 1000, 10
	s, db := ruleSite(t, src)
	dq, _, err := dueOf(t, s, db, true)
	if err != nil || dq.shortcut == nil || !dq.shortcut.Used {
		t.Errorf("at 1%%: %+v, %v", dq.shortcut, err)
	}
	src.recentUn = 11
	dq, _, err = dueOf(t, s, db, true)
	if err != nil || dq.shortcut == nil || dq.shortcut.Used || dq.shortcut.Reason != shortcutUnattributed ||
		dq.shortcut.Detail != "11 of the 1,000 entries dated within the last 90 days name no creator, more than 1%" {
		t.Errorf("over 1%%: %+v, %v", dq.shortcut, err)
	}
}

func TestRefreshShortcutNeedsAMarketplace(t *testing.T) {
	_, err := marketplaceFor(scrapeOpts{shortcut: true}, []scrapeTarget{{url: "https://example.com/a"}})
	if err == nil || toJSONError(err).Code != codeInvalidArgs {
		t.Errorf("err = %v", err)
	}
}

func TestGoldenDiscoverShortcut(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"discover_due_shortcut.json", nil},
		{"discover_due_shortcut_failed.json", errors.New("fetching sitemap http://x.test/sitemap-videos-4.xml: unexpected EOF")},
	} {
		isolateConfig(t)
		src := ruleSource()
		src.err = tc.err
		s, db := ruleSite(t, src)
		out, _, err := discoverRun(t, s.root(), "--due", "--refresh-shortcut", "--format", "json", "--db="+db)
		if err != nil {
			t.Fatal(err)
		}
		checkGolden(t, tc.name+".golden", normalizeOut(out, filepath.Dir(db)))
	}
}

// The help text names the flag on both commands; the old opt-out is gone.
func TestRefreshShortcutFlagExists(t *testing.T) {
	for _, c := range []string{"scrape", "discover"} {
		cmd, _, err := rootCmd.Find([]string{c})
		if err != nil || cmd.Flags().Lookup("refresh-shortcut") == nil || cmd.Flags().Lookup("no-refresh-shortcut") != nil {
			t.Errorf("%s: flags wrong (%v)", c, err)
		}
	}
}

func TestGoldenScrapeMarketplaceShortcut(t *testing.T) {
	withPrompt(t, false, "")
	s, db := ruleSite(t, ruleSource())
	dir := filepath.Dir(db)
	norm := func(x string) string { return reHostPort.ReplaceAllString(normalizeOut(x, dir), "<HOST>") }
	args := []string{"scrape", s.root(), "--yes", "--refresh-shortcut", "--limit", "1", "--delay", "2000", "--creators-dir", t.TempDir(), "--out-dir", dir, "--db=" + db}
	out, _, err := runMarketGolden(t, append(args, "--format", "json")...)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "scrape_marketplace_shortcut.json.golden", norm(out))
	out, errText, err := runMarketGolden(t, args...)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "scrape_marketplace_shortcut.text.golden", norm(out+"--- stderr ---\n"+errText))
}

// The real YourVids directory gives one identity to every spelling of a
// creator, so a sitemap creator joins a studio stored under another one.
func TestRefreshShortcutJoinsSpellings(t *testing.T) {
	d, err := scraper.DirectoryForURL("https://yourvids.com/")
	if err != nil {
		t.Fatal(err)
	}
	m := &marketplace{dir: d}
	want := m.identityOf("https://yourvids.com/creators/rheasweet")
	for _, u := range []string{"https://www.yourvids.com/creators/rheasweet", "https://yourvids.com/rheasweet", "https://yourvids.com/creators/rheasweet/"} {
		if got := m.identityOf(u); got != want || got == "" {
			t.Errorf("identity of %s = %q, want %q", u, got, want)
		}
	}
	if m.identityOf("https://yourvids.com/creators/other") == want {
		t.Error("two creators share an identity")
	}
}
