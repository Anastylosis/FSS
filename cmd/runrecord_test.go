package cmd

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func TestCountFilled(t *testing.T) {
	var c store.FieldCounts
	countFilled(&c, models.Scene{Title: " ", Tags: []string{"a"}})
	full := models.Scene{Title: "T", Date: time.Now(), Performers: []string{"A"}, Tags: []string{"t"},
		Duration: 60, Thumbnail: "x", Description: "d"}
	full.AddPrice(models.PriceSnapshot{Date: time.Now(), Regular: 9.99})
	countFilled(&c, full)
	if want := (store.FieldCounts{Title: 1, Date: 1, Performers: 1, Tags: 2, Duration: 1, Thumbnail: 1, Description: 1, Price: 1}); c != want {
		t.Errorf("counts = %+v, want %+v", c, want)
	}
}

func TestScrapeRecordsRuns(t *testing.T) {
	dir := t.TempDir()
	st := store.NewFlat(dir, []string{"json"})
	url, _ := guardStudio(t, "g21flat", st, 12, retitle)

	t.Run("refused", func(t *testing.T) {
		withPrompt(t, false, "")
		if _, _, err := runScrapeCLI(t, "--refresh", "--out-dir", dir, url); exitCodeOf(err) != ExitRefused {
			t.Fatalf("want refused, got %v", err)
		}
	})
	t.Run("incremental", func(t *testing.T) {
		if _, _, err := runScrapeCLI(t, "--out-dir", dir, url); err != nil {
			t.Fatal(err)
		}
	})
	runs, err := st.Runs()
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs = %d, err %v", len(runs), err)
	}
	ref, inc := runs[0], runs[1]
	if inc.Mode != "incremental" || inc.Status != statusSaved || inc.Fresh != 12 || inc.Stored != 12 || inc.Seen != 12 ||
		inc.ExitCode != 0 || !inc.Complete || inc.Filled.Title != 12 || inc.Filled.Performers != 12 || inc.Filled.Tags != 0 ||
		inc.SiteID != "g21flat" || inc.StudioURL != url || inc.Coverage == nil || *inc.Coverage != 1 ||
		fmt.Sprint(inc.Guards) != "[field_churn]" {
		t.Errorf("incremental run: %+v", inc)
	}
	if ref.Mode != "refresh" || ref.Status != statusRefused || ref.Reason != refusalFieldChurn || ref.ExitCode != ExitRefused ||
		fmt.Sprint(ref.Guards) != "[field_churn]" || ref.SoftDeleted != 0 {
		t.Errorf("refused run: %+v", ref)
	}
}

func TestScrapeRecordsRunsInSQLite(t *testing.T) {
	db := filepath.Join(t.TempDir(), "runs.db")
	const url = "https://example.com/g21-sqlite"
	scraper.Register(&urlStampScraper{id: "g21sqlite", matchURL: url, stampURL: url, sceneID: "1", siteID: "g21site"})
	if _, _, err := runScrapeCLI(t, "--db="+db, "--out-dir", t.TempDir(), url); err != nil {
		t.Fatal(err)
	}
	s, err := store.NewSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	runs, err := s.Runs()
	if err != nil || len(runs) != 1 || runs[0].Fresh != 1 || runs[0].New != 1 || runs[0].Coverage != nil {
		t.Fatalf("runs = %+v, err %v", runs, err)
	}
}

// The history is a side record: failing to write it must not fail the scrape.
func TestScrapeRunRecordFailureOnlyWarns(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, store.RunLogName), 0o755); err != nil {
		t.Fatal(err)
	}
	const url = "https://example.com/g21-unwritable"
	scraper.Register(&urlStampScraper{id: "g21unwritable", matchURL: url, stampURL: url, sceneID: "1", siteID: "g21u"})
	var err error
	stderr := captureStderr(t, func() { _, _, err = runScrapeCLI(t, "--out-dir", dir, url) })
	if err != nil {
		t.Fatalf("scrape failed: %v", err)
	}
	if !strings.Contains(stderr, "could not record the run") {
		t.Errorf("no warning: %q", stderr)
	}
}

// fss-runs.jsonl lives in out_dir beside the studio files and is not one.
func TestRunLogIsNotAStudioFile(t *testing.T) {
	dir := t.TempDir()
	const url = "https://example.com/g21-loader"
	writeScenesFile(t, dir, "s.json", url, []models.Scene{{ID: "1", SiteID: "x", StudioURL: url, Title: "T", URL: "u"}})
	if err := store.NewFlat(dir, nil).RecordRun(store.KeyFor(url), store.RunRecord{Mode: "full", Status: "saved", Fresh: 1}); err != nil {
		t.Fatal(err)
	}
	scenes, err := match.LoadJSONDir(dir)
	if err != nil || len(scenes) != 1 {
		t.Errorf("LoadJSONDir: %d scenes, err %v", len(scenes), err)
	}
	inv, broken, err := flatInventory(dir)
	if err != nil || len(inv) != 1 || len(broken) != 0 {
		t.Errorf("flatInventory: %v, broken %v, err %v", inv, broken, err)
	}
	if got, err := store.NewFlat(dir, nil).Load(store.KeyFor(url)); err != nil || len(got) != 1 {
		t.Errorf("Load: %d, %v", len(got), err)
	}
}

func run(url, status string, fresh int, filled store.FieldCounts) store.RunRecord {
	return store.RunRecord{StudioURL: url, Status: status, Fresh: fresh, Complete: status != statusPartial, Filled: filled}
}

func TestFillRateDrops(t *testing.T) {
	good := store.FieldCounts{Title: 10, Tags: 10}
	cases := []struct {
		name string
		runs []store.RunRecord
		want int
	}{
		{"drop over 30 points", []store.RunRecord{run("a", "saved", 10, good), run("a", "saved", 10, store.FieldCounts{Title: 10, Tags: 6})}, 1},
		{"exactly 30 points is not over", []store.RunRecord{run("a", "saved", 10, good), run("a", "saved", 10, store.FieldCounts{Title: 10, Tags: 7})}, 0},
		{"too small a recent sample", []store.RunRecord{run("a", "saved", 10, good), run("a", "saved", 9, store.FieldCounts{Title: 9})}, 0},
		{"no baseline", []store.RunRecord{run("a", "saved", 40, store.FieldCounts{})}, 0},
		{"small runs pool", []store.RunRecord{
			run("a", "saved", 20, store.FieldCounts{Title: 20, Tags: 20}),
			run("a", "saved", 3, store.FieldCounts{Title: 3}), run("a", "saved", 3, store.FieldCounts{Title: 3}),
			run("a", "saved", 2, store.FieldCounts{Title: 2}), run("a", "saved", 2, store.FieldCounts{Title: 2}),
		}, 1},
		{"studios are separate", []store.RunRecord{run("a", "saved", 10, good), run("b", "saved", 10, store.FieldCounts{})}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := fillRateDrops(c.runs); len(got) != c.want {
				t.Errorf("flags = %v, want %d", got, c.want)
			}
		})
	}
}

func TestShrinkingCounts(t *testing.T) {
	walk := func(n int) store.RunRecord { return run("a", "saved", n, store.FieldCounts{}) }
	early := walk(3)
	early.StoppedEarly = true
	cases := []struct {
		name string
		runs []store.RunRecord
		want int
	}{
		{"under half the median", []store.RunRecord{walk(400), walk(410), walk(405), walk(199)}, 1},
		{"exactly half", []store.RunRecord{walk(400), walk(400), walk(200)}, 0},
		{"early stops are not walks", []store.RunRecord{walk(400), early}, 0},
		{"incomplete runs are not walks", []store.RunRecord{walk(400), run("a", statusPartial, 5, store.FieldCounts{})}, 0},
		{"small catalogue", []store.RunRecord{walk(9), walk(1)}, 0},
		{"one run", []store.RunRecord{walk(400)}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := shrinkingCounts(c.runs); len(got) != c.want {
				t.Errorf("flags = %v, want %d", got, c.want)
			}
		})
	}
}

func TestFailingStreaks(t *testing.T) {
	r := func(status string) store.RunRecord { return run("a", status, 1, store.FieldCounts{}) }
	cases := []struct {
		name string
		runs []store.RunRecord
		want int
	}{
		{"three in a row", []store.RunRecord{r(statusSaved), r(statusPartial), r(statusRefused), r(statusFailed)}, 1},
		{"two in a row", []store.RunRecord{r(statusPartial), r(statusSaved), r(statusRefused), r(statusFailed)}, 0},
		{"interrupts are skipped", []store.RunRecord{r(statusRefused), r(statusInterrupted), r(statusRefused), r(statusRefused)}, 1},
		{"recovered", []store.RunRecord{r(statusRefused), r(statusRefused), r(statusRefused), r(statusSaved)}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := failingStreaks(c.runs); len(got) != c.want {
				t.Errorf("flags = %v, want %d", got, c.want)
			}
		})
	}
}

func historyDoctor(t *testing.T, c *config.Config) doctorResult {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // keep the network checks offline
	return doctorCore(ctx, c, doctorOpts{w: io.Discard})
}

func historySection(res doctorResult) []doctorCheck {
	var out []doctorCheck
	for _, c := range res.Checks {
		if c.Section == "Scrape history" {
			out = append(out, c)
		}
	}
	return out
}

func TestDoctorRunHistory(t *testing.T) {
	dir := t.TempDir()
	c := &config.Config{OutDir: dir}
	if got := historySection(historyDoctor(t, c)); len(got) != 0 {
		t.Fatalf("no history must mean no section: %+v", got)
	}

	f := store.NewFlat(dir, nil)
	key := store.KeyFor("https://doctor.example")
	full := store.FieldCounts{Title: 100, Date: 100, Tags: 100}
	for _, r := range []store.RunRecord{
		{Mode: "refresh", Status: statusSaved, Complete: true, Fresh: 100, Filled: full},
		{Mode: "refresh", Status: statusSaved, Complete: true, Fresh: 100, Filled: full},
		{Mode: "refresh", Status: statusPartial, Fresh: 30, Filled: store.FieldCounts{Title: 30, Date: 30}},
		{Mode: "refresh", Status: statusRefused, Reason: refusalCoverageCollapse, Complete: true, Fresh: 30, Filled: store.FieldCounts{Title: 30, Date: 30}},
		{Mode: "refresh", Status: statusRefused, Reason: refusalCoverageCollapse, Complete: true, Fresh: 30, Filled: store.FieldCounts{Title: 30, Date: 30}},
	} {
		if err := f.RecordRun(key, r); err != nil {
			t.Fatal(err)
		}
	}
	res := historyDoctor(t, c)
	got := historySection(res)
	if len(got) != 3 {
		t.Fatalf("checks = %+v", got)
	}
	for _, chk := range got {
		if chk.OK || !strings.Contains(chk.Detail, "https://doctor.example") {
			t.Errorf("%s should flag the studio: %+v", chk.Name, chk)
		}
	}
	if res.AllOK {
		t.Error("a flagged history must fail doctor")
	}
	b, _ := json.MarshalIndent(got, "", "  ")
	checkGolden(t, "doctor_history.json.golden", string(b)+"\n")
	var text strings.Builder
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	doctorCore(ctx, c, doctorOpts{w: &text})
	checkGolden(t, "doctor_history.text.golden", scrubRunLog(sectionText(text.String(), "Scrape history:"), dir))
}

func dropTable(t *testing.T, path, table string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec("DROP TABLE " + table); err != nil {
		t.Fatal(err)
	}
}

func sectionText(s, header string) string {
	i := strings.Index(s, header)
	if i < 0 {
		return ""
	}
	s = s[i:]
	if j := strings.Index(s, "\n\n"); j >= 0 {
		s = s[:j+1]
	}
	return s
}

func TestDoctorFlagsMissingRunTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "doc.db")
	s, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordRun(store.KeyFor("https://x.example"), store.RunRecord{Mode: "full", Status: statusSaved}); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	c := &config.Config{OutDir: t.TempDir(), DB: &path}
	if res := historyDoctor(t, c); len(historySection(res)) != 3 {
		t.Fatalf("the database's history should be read: %+v", res.Checks)
	}

	dropTable(t, path, "scrape_runs")
	for _, chk := range historyDoctor(t, c).Checks {
		if chk.Name == "SQLite" && (chk.OK || !strings.Contains(chk.Detail, "missing table(s): scrape_runs")) {
			t.Errorf("SQLite check: %+v", chk)
		}
	}
}

// lockProbe reports whether the studio lock was free when a run was recorded.
type lockProbe struct {
	store.Store
	free bool
}

func (p *lockProbe) RecordRun(key store.StudioKey, r store.RunRecord) error {
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if l, err := p.LockContext(ctx, key); err == nil {
		p.free = true
		_ = l.Close()
	}
	return p.Store.RecordRun(key, r)
}

// fss forget deletes a studio under its lock; a run recorded after the lock
// was released would land on a studio that is already gone.
func TestScrapeRecordsTheRunBeforeReleasingTheStudioLock(t *testing.T) {
	// SQLite's lock is not re-entrant, so a free lock is observable.
	db, err := store.NewSQLite(filepath.Join(t.TempDir(), "fss.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	url, _ := guardStudio(t, "g23lock", db, 3, retitle)
	probe := &lockProbe{Store: db}
	r := scrapeRun{outDir: t.TempDir(), formats: []string{"json"}, workers: 1, preserve: true}
	if err := r.all(context.Background(), probe, []scrapeTarget{{url: url}}, newScrapeReporter(scrapeOpts{})); err != nil {
		t.Fatal(err)
	}
	if probe.free {
		t.Error("the run was recorded after the studio lock was released")
	}
	if runs, _ := db.Runs(); len(runs) != 1 {
		t.Errorf("runs = %d, want 1", len(runs))
	}
}
