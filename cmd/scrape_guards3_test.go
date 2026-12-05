package cmd

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func TestChurnedFieldsBoundaries(t *testing.T) {
	cases := []struct {
		name string
		cov  coverage
		want int
	}{
		{"half is not more than half", coverage{seen: 10, churn: fieldChurn{title: 5}}, 0},
		{"one over half fires", coverage{seen: 10, churn: fieldChurn{title: 6}}, 1},
		{"each field counts on its own", coverage{seen: 10, churn: fieldChurn{title: 6, date: 10, performers: 5}}, 2},
		{"too few re-collected", coverage{seen: 9, churn: fieldChurn{title: 9, date: 9, performers: 9}}, 0},
		{"incomplete traversal is exempt", coverage{seen: 40, churn: fieldChurn{title: 40}, traversal: traversal{incomplete: true}}, 0},
		{"nothing re-collected", coverage{stored: 400}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.cov.churnedFields(); len(got) != c.want {
				t.Errorf("churnedFields() = %v, want %d field(s)", got, c.want)
			}
		})
	}
}

func TestChurnBlocks(t *testing.T) {
	cases := []struct {
		name string
		cov  coverage
		want bool
	}{
		{"titles ask", coverage{seen: 10, churn: fieldChurn{title: 6}}, true},
		{"performers ask", coverage{seen: 10, churn: fieldChurn{performers: 6}}, true},
		{"dates only report", coverage{seen: 10, churn: fieldChurn{date: 10}}, false},
		{"half is not more than half", coverage{seen: 10, churn: fieldChurn{title: 5, performers: 5}}, false},
		{"too few", coverage{seen: 9, churn: fieldChurn{title: 9}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.cov.churnBlocks(); got != c.want {
				t.Errorf("churnBlocks() = %v, want %v", got, c.want)
			}
		})
	}
}

// Relative dates ("3 days ago" against the scrape time) move on every run of
// a working scraper, so date churn is reported and never refuses a save.
func TestDateChurnOnlyReports(t *testing.T) {
	st := store.NewFlat(t.TempDir(), []string{"json"})
	url, _ := guardStudio(t, "datechurn", st, 12, func(i int, s models.Scene) (models.Scene, bool) {
		s.Date = s.Date.AddDate(0, 0, 30)
		return s, true
	})
	withPrompt(t, false, "")
	stderr, err := runGuarded(t, st, url, false, true, false)
	if err != nil {
		t.Fatalf("date churn refused the save: %v", err)
	}
	if !strings.Contains(stderr, "changed date in 12 of 12 (100%)") || !strings.Contains(stderr, "dates are reported, not asked about") ||
		strings.Contains(stderr, "not a terminal") {
		t.Errorf("stderr: %q", stderr)
	}
	got, _ := st.Load(store.KeyFor(url))
	if got[0].Date.Year() != 2025 || got[0].Date.Month() != time.January || got[0].Date.Day() != 31 {
		t.Errorf("date not saved: %v", got[0].Date)
	}
}

func TestAllNewBoundaries(t *testing.T) {
	cases := []struct {
		name string
		cov  coverage
		want bool
	}{
		{"half the catalogue, all new", coverage{stored: 10, fresh: 5, newScenes: 5}, true},
		{"whole catalogue under new IDs", coverage{stored: 412, fresh: 412, newScenes: 412}, true},
		{"under half is a collapse, not drift", coverage{stored: 10, fresh: 4, newScenes: 4}, false},
		{"one known scene breaks it", coverage{stored: 10, fresh: 10, newScenes: 9, seen: 1}, false},
		{"small studio", coverage{stored: 9, fresh: 9, newScenes: 9}, false},
		{"first scrape", coverage{fresh: 50, newScenes: 50}, false},
		{"nothing collected", coverage{stored: 40}, false},
		{"incomplete", coverage{stored: 40, fresh: 40, newScenes: 40, traversal: traversal{incomplete: true}}, false},
		{"early stop", coverage{stored: 40, fresh: 40, newScenes: 40, traversal: traversal{stoppedEarly: true}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.cov.allNew(); got != c.want {
				t.Errorf("allNew() = %v, want %v", got, c.want)
			}
		})
	}
}

func TestMergeRunCountsChurn(t *testing.T) {
	day := time.Date(2025, 4, 5, 6, 7, 8, 0, time.UTC)
	gone := day
	stored := []models.Scene{
		{ID: "same", SiteID: "s", Title: "A Title", Date: day, Performers: []string{"Ann", "Bea"}},
		{ID: "case", SiteID: "s", Title: "a  title", Date: day, Performers: []string{"bea", "ANN", "ann"}},
		{ID: "blank", SiteID: "s", Title: "Kept", Date: day, Performers: []string{"Ann"}},
		{ID: "changed", SiteID: "s", Title: "Old", Date: day, Performers: []string{"Ann"}},
		{ID: "deleted", SiteID: "s", Title: "Old", Date: day, DeletedAt: &gone},
		{ID: "brand", SiteID: "s", Title: "T", Studio: "Shop", Performers: []string{"Shop"}},
	}
	fresh := []models.Scene{
		{ID: "same", SiteID: "s", Title: "A Title", Date: day.Add(5 * time.Hour), Performers: []string{"Bea", "Ann"}},
		{ID: "case", SiteID: "s", Title: "A Title", Date: day, Performers: []string{"Ann", "Bea"}},
		{ID: "blank", SiteID: "s"},
		{ID: "changed", SiteID: "s", Title: "New", Date: day.AddDate(0, 0, 1), Performers: []string{"Cat"}},
		{ID: "deleted", SiteID: "s", Title: "New", Date: day.AddDate(0, 0, 1)},
		{ID: "brand", SiteID: "s", Title: "T", Studio: "Shop", Performers: []string{"Jane"}},
	}
	canon := func(studio string, names []string) []string {
		if len(names) == 1 && names[0] == studio {
			return []string{"Jane"}
		}
		return names
	}
	out := mergeRun(stored, fresh, traversal{}, absentKeep, true, day, churnRules{canon: canon})
	if want := (fieldChurn{title: 1, date: 1, performers: 1}); out.cov.churn != want {
		t.Errorf("churn = %+v, want %+v", out.cov.churn, want)
	}
	if out.cov.newScenes != 0 {
		t.Errorf("newScenes = %d", out.cov.newScenes)
	}
	out = mergeRun(stored, fresh, traversal{}, absentKeep, true, day, churnRules{})
	if out.cov.churn.performers != 2 {
		t.Errorf("without canon: performers churn = %d, want 2", out.cov.churn.performers)
	}
	out = mergeRun(stored, fresh, traversal{}, absentKeep, true, day, churnRules{skipPerformers: true})
	if out.cov.churn.performers != 0 {
		t.Errorf("--performer: performers churn = %d, want 0", out.cov.churn.performers)
	}
}

// guardStudio seeds n live scenes and registers a scraper emitting emit(i) for
// each, so a test controls exactly what comes back.
func guardStudio(t *testing.T, id string, st store.Store, n int, emit func(i int, s models.Scene) (models.Scene, bool)) (string, []models.Scene) {
	t.Helper()
	url := "https://example.com/g22-" + id
	day := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	now := time.Now().UTC().Truncate(time.Second)
	var seed, out []models.Scene
	for i := 0; i < n; i++ {
		s := models.Scene{ID: fmt.Sprint(i), SiteID: id, StudioURL: url, Title: fmt.Sprintf("Scene %d", i),
			URL: fmt.Sprintf("https://example.com/v/%d", i), Date: day.AddDate(0, 0, i),
			Performers: []string{"Ann"}, ScrapedAt: now}
		seed = append(seed, s)
		if e, ok := emit(i, s); ok {
			out = append(out, e)
		}
	}
	if err := st.Save(store.KeyFor(url), seed); err != nil {
		t.Fatal(err)
	}
	scraper.Register(&fakePartial{id: id, url: url, scenes: out})
	return url, seed
}

func retitle(i int, s models.Scene) (models.Scene, bool) {
	s.Title = "Site Name"
	return s, true
}

func reID(i int, s models.Scene) (models.Scene, bool) {
	s.ID = "new-" + s.ID
	return s, true
}

func runGuarded(t *testing.T, st store.Store, url string, full, refresh, force bool) (string, error) {
	t.Helper()
	var err error
	stderr := captureStderr(t, func() {
		err = scrapeOne(context.Background(), st, scrapeTarget{url: url}, "", "", "", []string{"json"},
			full, refresh, force, true, 1, siteSettings{}, sceneOverrides{})
	})
	return stderr, err
}

func guardWarned(stderr string) bool {
	for _, s := range []string{"re-saw", "are new", "re-collected scenes changed"} {
		if strings.Contains(stderr, s) {
			return true
		}
	}
	return false
}

func titles(t *testing.T, st store.Store, url string) map[string]string {
	t.Helper()
	got, err := st.Load(store.KeyFor(url))
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]string{}
	for _, s := range got {
		m[s.ID] = s.Title
	}
	return m
}

func TestFieldChurnGuardModes(t *testing.T) {
	cases := []struct {
		name          string
		full, refresh bool
		force         bool
		terminal      bool
		answer        string
		wantRefused   bool
	}{
		{"refresh, not a terminal, refuses", false, true, false, false, "", true},
		{"full, not a terminal, refuses", true, false, false, false, "", true},
		{"refresh, declined at the prompt", false, true, false, true, "n\n", true},
		{"refresh, accepted at the prompt", false, true, false, true, "y\n", false},
		{"refresh, --force", false, true, true, false, "", false},
		{"incremental only reports", false, false, false, false, "", false},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := store.NewFlat(t.TempDir(), []string{"json"})
			url, _ := guardStudio(t, fmt.Sprintf("churn%d", i), st, 12, retitle)
			withPrompt(t, c.terminal, c.answer)
			stderr, err := runGuarded(t, st, url, c.full, c.refresh, c.force)
			if !strings.Contains(stderr, "re-collected scenes changed title in 12 of 12 (100%)") {
				t.Errorf("no churn warning: %q", stderr)
			}
			kept := titles(t, st, url)["0"] == "Scene 0"
			if c.wantRefused {
				if exitCodeOf(err) != ExitRefused || !kept {
					t.Errorf("want refused with titles kept, got err=%v kept=%v", err, kept)
				}
				return
			}
			if err != nil || kept {
				t.Errorf("want saved with new titles, got err=%v kept=%v", err, kept)
			}
		})
	}
}

func TestFieldChurnGuardStaysQuiet(t *testing.T) {
	cases := []struct {
		name string
		n    int
		emit func(int, models.Scene) (models.Scene, bool)
	}{
		{"small studio", 9, retitle},
		{"exactly half changed", 12, func(i int, s models.Scene) (models.Scene, bool) {
			if i%2 == 0 {
				s.Title = "Changed"
			}
			return s, true
		}},
		{"blank fields are preserveEnrichment's", 12, func(i int, s models.Scene) (models.Scene, bool) {
			s.Title, s.Performers, s.Date = "", nil, time.Time{}
			return s, true
		}},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := store.NewFlat(t.TempDir(), []string{"json"})
			url, _ := guardStudio(t, fmt.Sprintf("quiet%d", i), st, c.n, c.emit)
			withPrompt(t, false, "")
			stderr, err := runGuarded(t, st, url, false, true, false)
			if err != nil || guardWarned(stderr) {
				t.Errorf("err=%v stderr=%q", err, stderr)
			}
		})
	}
}

// A broken page mid-run is the incomplete case: no guard decides on it.
func TestFieldChurnGuardSkipsIncompleteTraversal(t *testing.T) {
	st := store.NewFlat(t.TempDir(), []string{"json"})
	const url = "https://example.com/g22-churn-incomplete"
	var seed []models.Scene
	now := time.Now().UTC()
	for i := 0; i < 12; i++ {
		seed = append(seed, models.Scene{ID: fmt.Sprint(i), SiteID: "ci", StudioURL: url, Title: "Old", URL: "u", ScrapedAt: now})
	}
	if err := st.Save(store.KeyFor(url), seed); err != nil {
		t.Fatal(err)
	}
	fresh := make([]models.Scene, len(seed))
	copy(fresh, seed)
	for i := range fresh {
		fresh[i].Title = "New"
	}
	scraper.Register(&fakePartialErr{fakePartial{id: "g22churnincomplete", url: url, scenes: fresh}, []error{fmt.Errorf("page 2 failed")}})
	withPrompt(t, false, "")
	stderr, err := runGuarded(t, st, url, false, true, false)
	if err != nil || strings.Contains(stderr, "re-collected scenes changed") {
		t.Errorf("err=%v stderr=%q", err, stderr)
	}
}

func TestAllNewGuardModes(t *testing.T) {
	cases := []struct {
		name          string
		full, refresh bool
		force         bool
		wantRefused   bool
	}{
		{"full refuses unattended", true, false, false, true},
		{"refresh refuses unattended", false, true, false, true},
		{"--force proceeds", true, false, true, false},
		{"incremental only reports", false, false, false, false},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := store.NewFlat(t.TempDir(), []string{"json"})
			url, _ := guardStudio(t, fmt.Sprintf("allnew%d", i), st, 12, reID)
			withPrompt(t, false, "")
			stderr, err := runGuarded(t, st, url, c.full, c.refresh, c.force)
			if !strings.Contains(stderr, "all 12 scenes this scrape collected are new, and none of the 12 stored scenes came back") {
				t.Errorf("no all-new warning: %q", stderr)
			}
			n := len(titles(t, st, url))
			switch {
			case c.wantRefused:
				if exitCodeOf(err) != ExitRefused || n != 12 {
					t.Errorf("want refused with 12 stored, got err=%v n=%d", err, n)
				}
			case !c.full && !c.refresh:
				if err != nil || n != 24 || strings.Contains(stderr, "nothing is lost") {
					t.Errorf("incremental: err=%v n=%d stderr=%q", err, n, stderr)
				}
			default:
				if err != nil {
					t.Errorf("err = %v", err)
				}
			}
		})
	}
}

func TestAllNewGuardStaysQuiet(t *testing.T) {
	// A first scrape of a studio is all new by definition.
	st := store.NewFlat(t.TempDir(), []string{"json"})
	const url = "https://example.com/g22-first"
	var fresh []models.Scene
	for i := 0; i < 30; i++ {
		fresh = append(fresh, models.Scene{ID: fmt.Sprint(i), SiteID: "first", StudioURL: url, Title: "T", URL: "u"})
	}
	scraper.Register(&fakePartial{id: "g22first", url: url, scenes: fresh})
	withPrompt(t, false, "")
	for _, full := range []bool{false, true} {
		if stderr, err := runGuarded(t, st, url, full, false, false); err != nil || guardWarned(stderr) {
			t.Errorf("first scrape (full=%v): err=%v stderr=%q", full, err, stderr)
		}
		st = store.NewFlat(t.TempDir(), []string{"json"})
	}

	// Under half the catalogue is the coverage guard's, not drift.
	st = store.NewFlat(t.TempDir(), []string{"json"})
	url2, _ := guardStudio(t, "allnewfew", st, 12, func(i int, s models.Scene) (models.Scene, bool) {
		s.ID = "new-" + s.ID
		return s, i < 5
	})
	stderr, err := runGuarded(t, st, url2, true, false, false)
	if exitCodeOf(err) != ExitRefused || strings.Contains(stderr, "are new") || !strings.Contains(stderr, "re-saw 0 of 12") {
		t.Errorf("err=%v stderr=%q", err, stderr)
	}
}

// Every guard that fires is reported, but the operator is asked once.
func TestGuardsPromptOnce(t *testing.T) {
	st := store.NewFlat(t.TempDir(), []string{"json"})
	url, _ := guardStudio(t, "promptonce", st, 12, reID)
	withPrompt(t, true, "y\n")
	stderr, err := runGuarded(t, st, url, true, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(stderr, "proceed anyway?"); n != 1 {
		t.Errorf("asked %d times: %q", n, stderr)
	}
	if !strings.Contains(stderr, "re-saw 0 of 12") || !strings.Contains(stderr, "are new") {
		t.Errorf("both guards should be reported: %q", stderr)
	}
}

// Comparing against what SQLite gives back must not invent churn: dates come
// back at second precision and performer lists de-duplicated.
func TestFieldChurnSQLiteRoundTripIsQuiet(t *testing.T) {
	st, err := store.NewSQLite(filepath.Join(t.TempDir(), "g22.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	url, _ := guardStudio(t, "sqlround", st, 12, func(i int, s models.Scene) (models.Scene, bool) {
		s.Date = s.Date.Add(400 * time.Millisecond)
		s.Performers = []string{"Ann", "", "Ann"}
		return s, true
	})
	withPrompt(t, false, "")
	if stderr, err := runGuarded(t, st, url, false, true, false); err != nil || guardWarned(stderr) {
		t.Errorf("err=%v stderr=%q", err, stderr)
	}
}

func TestGuardsJSON(t *testing.T) {
	dir := t.TempDir()
	st := store.NewFlat(dir, []string{"json"})
	t.Run("refresh refuses without prompting", func(t *testing.T) {
		url, _ := guardStudio(t, "jsonchurn", st, 12, retitle)
		prompt := &pkgbPrompt{}
		orig, origIn := stdinIsTerminal, promptIn
		stdinIsTerminal, promptIn = func() bool { return true }, prompt
		t.Cleanup(func() { stdinIsTerminal, promptIn = orig, origIn })

		stdout, _, err := runScrapeCLI(t, "--format", "json", "--refresh", "--out-dir", dir, url)
		if exitCodeOf(err) != ExitRefused || prompt.read {
			t.Fatalf("want a refusal without prompting, got err=%v read=%v", err, prompt.read)
		}
		tl := jsonLines(t, stdout)[0]
		res := tl["result"].(map[string]any)
		if res["refusalReason"] != refusalFieldChurn || fmt.Sprint(res["guardWarnings"]) != "[field_churn]" {
			t.Errorf("result: %v", res)
		}
		if e := tl["error"].(map[string]any); e["code"] != codeRefused || e["reason"] != refusalFieldChurn {
			t.Errorf("error: %v", e)
		}
	})
	t.Run("incremental reports", func(t *testing.T) {
		url, _ := guardStudio(t, "jsonallnew", st, 12, reID)
		stdout, _, err := runScrapeCLI(t, "--format", "json", "--out-dir", dir, url)
		if err != nil {
			t.Fatal(err)
		}
		res := jsonLines(t, stdout)[0]["result"].(map[string]any)
		if res["status"] != statusSaved || fmt.Sprint(res["guardWarnings"]) != "[coverage_collapse all_new]" {
			t.Errorf("incremental all-new: %v", res)
		}
		if _, ok := res["refusalReason"]; ok {
			t.Errorf("a reported guard is not a refusal: %v", res)
		}
	})
}

// fakePartialErr is fakePartial plus fetch errors, matching one URL only.
type fakePartialErr struct {
	fakePartial
	errs []error
}

func (f *fakePartialErr) ListScenes(_ context.Context, _ string, _ scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	ch := make(chan scraper.SceneResult, len(f.scenes)+len(f.errs))
	for _, e := range f.errs {
		ch <- scraper.Error(e)
	}
	for _, sc := range f.scenes {
		ch <- scraper.Scene(sc)
	}
	close(ch)
	return ch, nil
}
