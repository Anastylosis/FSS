package cmd

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// These tests pin what an existing user sees when a release changes what a
// scraper returns for a stored studio: (a) the same scene IDs under a new
// SiteID, (b) a catalogue URL that now yields one scene, (c) a complete run
// that reports NonFatal errors.

var rekeyCounter atomic.Int32

type rekeyKind struct {
	name   string
	sqlite bool
}

var rekeyKinds = []rekeyKind{{"flat", false}, {"sqlite", true}}

type rekeyEnv struct {
	t    *testing.T
	kind rekeyKind
	dir  string
	url  string
}

func (e *rekeyEnv) dbPath() string { return filepath.Join(e.dir, "rk.db") }

func (e *rekeyEnv) open() (store.Store, func()) {
	e.t.Helper()
	if !e.kind.sqlite {
		return store.NewFlat(e.dir, []string{"json"}), func() {}
	}
	st, err := store.NewSQLite(e.dbPath())
	if err != nil {
		e.t.Fatal(err)
	}
	return st, func() { _ = st.Close() }
}

// rekeyFixture seeds n live "old" scenes (IDs 0..n-1) and registers a scraper
// that returns fresh(seed) plus errs.
func rekeyFixture(t *testing.T, k rekeyKind, n int, fresh func([]models.Scene) []models.Scene, errs ...error) *rekeyEnv {
	t.Helper()
	id := fmt.Sprintf("rk%d", rekeyCounter.Add(1))
	e := &rekeyEnv{t: t, kind: k, dir: t.TempDir(), url: "https://" + id + ".example.com"}
	day := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	now := time.Now().UTC().Truncate(time.Second)
	var seed []models.Scene
	for i := 0; i < n; i++ {
		seed = append(seed, models.Scene{ID: fmt.Sprint(i), SiteID: "old", StudioURL: e.url,
			Title: fmt.Sprintf("Scene %d", i), URL: fmt.Sprintf("https://example.com/v/%d", i),
			Date: day.AddDate(0, 0, i), Performers: []string{"Ann"}, ScrapedAt: now})
	}
	st, closeSt := e.open()
	if err := st.Save(store.KeyFor(e.url), seed); err != nil {
		t.Fatal(err)
	}
	closeSt()
	scraper.Register(&fakePartialErr{fakePartial{id: id, url: e.url, scenes: fresh(seed)}, errs})
	return e
}

func rekeyed(seed []models.Scene) []models.Scene {
	out := make([]models.Scene, len(seed))
	copy(out, seed)
	for i := range out {
		out[i].SiteID = "new"
	}
	return out
}

func firstOnly(seed []models.Scene) []models.Scene { return seed[:1] }

// bySite counts live stored scenes per SiteID.
func (e *rekeyEnv) bySite() map[string]int {
	e.t.Helper()
	st, closeSt := e.open()
	defer closeSt()
	got, err := st.Load(store.KeyFor(e.url))
	if err != nil {
		e.t.Fatal(err)
	}
	m := map[string]int{}
	for _, s := range got {
		if s.DeletedAt == nil {
			m[s.SiteID]++
		}
	}
	return m
}

func (e *rekeyEnv) text(full, force, terminal bool, answer string) (string, int) {
	e.t.Helper()
	withPrompt(e.t, terminal, answer)
	st, closeSt := e.open()
	defer closeSt()
	var err error
	stderr := captureStderr(e.t, func() {
		err = scrapeOne(context.Background(), st, scrapeTarget{url: e.url}, "", "", e.dir, []string{"json"},
			full, false, force, true, 1, siteSettings{}, sceneOverrides{})
	})
	return stderr, codeOf(err)
}

func codeOf(err error) int {
	if err == nil {
		return 0
	}
	return exitCodeOf(err)
}

type rekeyJSON struct {
	target, summary map[string]any
	result          map[string]any
	stderr          string
	code            int
	promptRead      bool
}

func (e *rekeyEnv) json(args ...string) rekeyJSON {
	e.t.Helper()
	prompt := &pkgbPrompt{}
	origTerm, origIn := stdinIsTerminal, promptIn
	stdinIsTerminal, promptIn = func() bool { return true }, prompt
	e.t.Cleanup(func() { stdinIsTerminal, promptIn = origTerm, origIn })
	all := []string{"--format", "json", "--out-dir", e.dir}
	if e.kind.sqlite {
		all = append(all, "--db="+e.dbPath())
	}
	all = append(all, args...)
	all = append(all, e.url)
	stdout, stderr, err := runScrapeCLI(e.t, all...)
	lines := jsonLines(e.t, stdout)
	if len(lines) != 2 {
		e.t.Fatalf("want target + summary lines, got %s", stdout)
	}
	return rekeyJSON{target: lines[0], summary: lines[1], result: lines[0]["result"].(map[string]any),
		stderr: stderr, code: codeOf(err), promptRead: prompt.read}
}

func mustContain(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(s, p) {
			t.Errorf("missing %q in:\n%s", p, s)
		}
	}
}

func mustNotContain(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if strings.Contains(s, p) {
			t.Errorf("unexpected %q in:\n%s", p, s)
		}
	}
}

func wantSites(t *testing.T, e *rekeyEnv, want map[string]int) {
	t.Helper()
	got := e.bySite()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("stored by site = %v, want %v", got, want)
	}
}

// (a) incremental: the new copies land beside the old ones. The first run sees
// one site, so there is no multi-site note yet; the second prints it. Nothing
// ever removes the old copies except a --full, which by then asks nothing.
func TestRekeyIncrementalKeepsBothCopies(t *testing.T) {
	for _, k := range rekeyKinds {
		t.Run(k.name, func(t *testing.T) {
			e := rekeyFixture(t, k, 12, rekeyed)
			stderr, code := e.text(false, false, false, "")
			if code != 0 {
				t.Fatalf("exit %d", code)
			}
			mustContain(t, stderr,
				"re-saw 0 of 12 stored scenes (0%)",
				"all 12 scenes this scrape collected are new, and none of the 12 stored scenes came back",
				"incremental adds them beside the stored scenes, so the store may now hold the catalogue twice")
			mustNotContain(t, stderr, "stored scenes span", "proceed anyway")
			wantSites(t, e, map[string]int{"new": 12, "old": 12})

			stderr, code = e.text(false, false, false, "")
			if code != 0 {
				t.Fatalf("second run exit %d", code)
			}
			mustContain(t, stderr, "note: stored scenes span 2 sites; stored scenes are matched by site and ID")
			mustNotContain(t, stderr, "re-saw", "are new", "proceed anyway")
			wantSites(t, e, map[string]int{"new": 12, "old": 12})

			// The doubled store needs no answer: the old copies are half of 24,
			// which is not under half, so no guard fires and --full just drops them.
			stderr, code = e.text(true, false, false, "")
			if code != 0 {
				t.Fatalf("--full after incremental exit %d: %s", code, stderr)
			}
			mustNotContain(t, stderr, "re-saw", "are new", "proceed anyway")
			wantSites(t, e, map[string]int{"new": 12})
		})
	}
}

func TestRekeyIncrementalSmallStudioSilent(t *testing.T) {
	for _, k := range rekeyKinds {
		t.Run(k.name, func(t *testing.T) {
			e := rekeyFixture(t, k, 5, rekeyed)
			stderr, code := e.text(false, false, false, "")
			if code != 0 || guardWarned(stderr) {
				t.Errorf("exit %d stderr %q", code, stderr)
			}
			wantSites(t, e, map[string]int{"new": 5, "old": 5})
		})
	}
}

func TestRekeyIncrementalJSON(t *testing.T) {
	for _, k := range rekeyKinds {
		t.Run(k.name, func(t *testing.T) {
			e := rekeyFixture(t, k, 12, rekeyed)
			r := e.json()
			if r.code != 0 || r.target["ok"] != true || r.result["status"] != statusSaved {
				t.Fatalf("code %d target %v", r.code, r.target)
			}
			if fmt.Sprint(r.result["guardWarnings"]) != "[coverage_collapse all_new]" || r.result["scenesSaved"] != float64(24) {
				t.Errorf("result: %v", r.result)
			}
			if _, ok := r.result["refusalReason"]; ok {
				t.Errorf("reported guard is not a refusal: %v", r.result)
			}
			mustNotContain(t, r.stderr, "stored scenes span")
			wantSites(t, e, map[string]int{"new": 12, "old": 12})

			r = e.json()
			mustContain(t, r.stderr, "note: stored scenes span 2 sites")
			if r.code != 0 || r.result["guardWarnings"] != nil {
				t.Errorf("second run: code %d result %v", r.code, r.result)
			}
		})
	}
}

// guard expectations for a --full of a studio holding n scenes.
type fullCase struct {
	name          string
	n             int
	fresh         func([]models.Scene) []models.Scene
	wantMsg       []string
	notMsg        []string
	wantGuards    string
	afterAccepted map[string]int
	before        map[string]int
	asks          bool
}

func rekeyCases() []fullCase {
	return []fullCase{
		{name: "a_site_id_changed_12", n: 12, fresh: rekeyed,
			wantMsg: []string{
				"[warn] rk",
				"this scrape re-saw 0 of 12 stored scenes (0%) — the site or the scraper may have changed",
				"this is an authoritative save: --full would drop 12 stored scene(s), --refresh would mark 12 deleted",
				"all 12 scenes this scrape collected are new, and none of the 12 stored scenes came back",
				"the stored scenes would be replaced by these, losing their first-seen dates and price history",
			},
			wantGuards: "[coverage_collapse all_new]", asks: true,
			before: map[string]int{"old": 12}, afterAccepted: map[string]int{"new": 12}},
		{name: "a_site_id_changed_small_5", n: 5, fresh: rekeyed,
			wantMsg:    []string{"this scrape re-saw 0 of 5 stored scenes (0%)", "--full would drop 5 stored scene(s)"},
			notMsg:     []string{"are new"},
			wantGuards: "[coverage_collapse]", asks: true,
			before: map[string]int{"old": 5}, afterAccepted: map[string]int{"new": 5}},
		{name: "b_single_scene_12", n: 12, fresh: firstOnly,
			wantMsg:    []string{"this scrape re-saw 1 of 12 stored scenes (8%)", "--full would drop 11 stored scene(s)"},
			notMsg:     []string{"are new"},
			wantGuards: "[coverage_collapse]", asks: true,
			before: map[string]int{"old": 12}, afterAccepted: map[string]int{"old": 1}},
		{name: "b_single_scene_small_3", n: 3, fresh: firstOnly,
			wantMsg:    []string{"this scrape re-saw 1 of 3 stored scenes (33%)", "--full would drop 2 stored scene(s)"},
			wantGuards: "[coverage_collapse]", asks: true,
			before: map[string]int{"old": 3}, afterAccepted: map[string]int{"old": 1}},
		{name: "b_single_scene_tiny_2_never_asks", n: 2, fresh: firstOnly,
			wantGuards: "", asks: false,
			before: map[string]int{"old": 2}, afterAccepted: map[string]int{"old": 1}},
	}
}

// --full: what the user sees and what survives, per answer.
func TestRekeyFullPrompts(t *testing.T) {
	for _, k := range rekeyKinds {
		for _, c := range rekeyCases() {
			t.Run(k.name+"/"+c.name, func(t *testing.T) {
				answers := []struct {
					name     string
					force    bool
					terminal bool
					answer   string
					proceed  bool
					say      string
				}{
					{"no", false, true, "n\n", false, "skipping the save"},
					{"empty", false, true, "\n", false, "skipping the save"},
					{"not a terminal", false, false, "", false, "not a terminal — skipping the save (pass --force to allow it unattended)"},
					{"yes", false, true, "y\n", true, "proceed anyway? [y/N]"},
					{"force", true, false, "", true, "--force given, proceeding"},
				}
				for _, a := range answers {
					e := rekeyFixture(t, k, c.n, c.fresh)
					stderr, code := e.text(true, a.force, a.terminal, a.answer)
					if !c.asks {
						if code != 0 || guardWarned(stderr) || strings.Contains(stderr, "proceed anyway") {
							t.Errorf("%s: exit %d stderr %q", a.name, code, stderr)
						}
						wantSites(t, e, c.afterAccepted)
						continue
					}
					mustContain(t, stderr, c.wantMsg...)
					mustNotContain(t, stderr, c.notMsg...)
					mustContain(t, stderr, a.say)
					if a.proceed {
						if code != 0 {
							t.Errorf("%s: exit %d", a.name, code)
						}
						wantSites(t, e, c.afterAccepted)
					} else {
						if code != ExitRefused {
							t.Errorf("%s: exit %d, want %d", a.name, code, ExitRefused)
						}
						wantSites(t, e, c.before)
					}
					if a.name == "force" && strings.Contains(stderr, "proceed anyway") {
						t.Errorf("--force must not prompt: %q", stderr)
					}
				}
			})
		}
	}
}

// --format json never prompts: a guard that would ask refuses with exit 2.
func TestRekeyFullJSON(t *testing.T) {
	for _, k := range rekeyKinds {
		for _, c := range rekeyCases() {
			t.Run(k.name+"/"+c.name, func(t *testing.T) {
				e := rekeyFixture(t, k, c.n, c.fresh)
				r := e.json("--full")
				if r.promptRead {
					t.Error("json mode read stdin")
				}
				if !c.asks {
					if r.code != 0 || r.result["status"] != statusSaved {
						t.Errorf("code %d result %v", r.code, r.result)
					}
					wantSites(t, e, c.afterAccepted)
					return
				}
				if r.code != ExitRefused || r.target["ok"] != false || r.result["status"] != statusRefused {
					t.Fatalf("code %d target %v", r.code, r.target)
				}
				je := r.target["error"].(map[string]any)
				if je["code"] != codeRefused || je["reason"] != refusalCoverageCollapse {
					t.Errorf("error: %v", je)
				}
				if r.result["refusalReason"] != refusalCoverageCollapse || fmt.Sprint(r.result["guardWarnings"]) != c.wantGuards {
					t.Errorf("result: %v", r.result)
				}
				if r.result["scenesSaved"] != float64(0) || r.result["mode"] != "full" {
					t.Errorf("result: %v", r.result)
				}
				mustContain(t, r.stderr, c.wantMsg...)
				mustContain(t, r.stderr, "not a terminal — skipping the save (pass --force to allow it unattended)")
				wantSites(t, e, c.before)

				e2 := rekeyFixture(t, k, c.n, c.fresh)
				r = e2.json("--full", "--force")
				if r.code != 0 || r.result["status"] != statusSaved || r.result["refusalReason"] != nil {
					t.Fatalf("--force: code %d result %v", r.code, r.result)
				}
				if fmt.Sprint(r.result["guardWarnings"]) != c.wantGuards {
					t.Errorf("--force guardWarnings: %v", r.result["guardWarnings"])
				}
				wantSites(t, e2, c.afterAccepted)
			})
		}
	}
}

// (b) incremental: reports the shortfall, saves, and loses nothing.
func TestRekeySingleSceneIncrementalKeepsCatalogue(t *testing.T) {
	for _, k := range rekeyKinds {
		t.Run(k.name, func(t *testing.T) {
			e := rekeyFixture(t, k, 12, firstOnly)
			stderr, code := e.text(false, false, false, "")
			if code != 0 {
				t.Fatalf("exit %d", code)
			}
			mustContain(t, stderr, "re-saw 1 of 12 stored scenes (8%)", "incremental keeps the other 11, so nothing is lost")
			mustNotContain(t, stderr, "proceed anyway")
			wantSites(t, e, map[string]int{"old": 12})
		})
	}
}

// (c): a complete run whose only errors are NonFatal. It is saved and
// authoritative; the error is counted under failures but does not make the
// target partial.
func TestRekeyNonFatalErrorsStayComplete(t *testing.T) {
	nonFatal := scraper.NonFatal(scraper.ParseError("https://example.com/v/3", errors.New("unreadable date")))
	drop := func(seed []models.Scene) []models.Scene {
		return append(append([]models.Scene{}, seed[:5]...), seed[6:]...)
	}
	for _, k := range rekeyKinds {
		t.Run(k.name+"/text", func(t *testing.T) {
			e := rekeyFixture(t, k, 12, drop, nonFatal)
			stderr, code := e.text(true, false, false, "")
			if code != 0 {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			mustContain(t, stderr, "warning: ", "unreadable date", "1 fetch error(s) [1 parse]")
			mustNotContain(t, stderr, "traversal incomplete", "proceed anyway")
			wantSites(t, e, map[string]int{"old": 11})
			if k.sqlite {
				if studios := listStudios(t, e); len(studios) != 1 || studios[0].LastScrapedAt == nil {
					t.Errorf("last_scraped_at not stamped: %+v", studios)
				}
			}
		})
		t.Run(k.name+"/json", func(t *testing.T) {
			e := rekeyFixture(t, k, 12, drop, nonFatal)
			r := e.json("--full")
			if r.code != 0 || r.target["ok"] != true {
				t.Fatalf("code %d target %v", r.code, r.target)
			}
			if r.target["error"] != nil {
				t.Errorf("a NonFatal error is not a target error: %v", r.target["error"])
			}
			if r.result["status"] != statusSaved || r.result["complete"] != true || r.result["scenesSaved"] != float64(11) {
				t.Errorf("result: %v", r.result)
			}
			if fmt.Sprint(r.result["failures"]) != "map[absent:0 parse:1 transport:0 unknown:0]" {
				t.Errorf("failures: %v", r.result["failures"])
			}
			if fmt.Sprint(r.result["coverage"]) != "map[dropped:1 fresh:11 seen:11 stored:12]" {
				t.Errorf("coverage: %v", r.result["coverage"])
			}
			if r.summary["ok"] != true || fmt.Sprint(r.summary["result"]) != "map[failed:0 interrupted:false refused:0 saved:1 skipped:0 targets:1]" {
				t.Errorf("summary: %v", r.summary)
			}
			wantSites(t, e, map[string]int{"old": 11})
		})
		// Contrast: an ordinary parse error is incomplete, keeps the unreached
		// scene and leaves the studio unstamped.
		t.Run(k.name+"/ordinary error contrast", func(t *testing.T) {
			e := rekeyFixture(t, k, 12, drop, scraper.ParseError("https://example.com/v/3", errors.New("broken page")))
			r := e.json("--full")
			if r.code != 0 || r.result["status"] != statusPartial || r.result["complete"] != false || r.target["ok"] != true {
				t.Fatalf("code %d target %v", r.code, r.target)
			}
			if fmt.Sprint(r.result["failures"]) != "map[absent:0 parse:1 transport:0 unknown:0]" {
				t.Errorf("failures: %v", r.result["failures"])
			}
			wantSites(t, e, map[string]int{"old": 12})
			if k.sqlite {
				if studios := listStudios(t, e); len(studios) != 1 || studios[0].LastScrapedAt != nil {
					t.Errorf("partial run must not stamp: %+v", studios)
				}
			}
		})
	}
}

func listStudios(t *testing.T, e *rekeyEnv) []models.Studio {
	t.Helper()
	st, err := store.NewSQLite(e.dbPath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	out, err := st.ListStudios()
	if err != nil {
		t.Fatal(err)
	}
	return out
}
