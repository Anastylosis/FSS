package cmd

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
)

// restoreClock is when the restores in these tests run: never equal to a
// seeded run's start.
var restoreClock = forgetClock.Add(time.Hour + 400*time.Millisecond)

// importTarget is fss import of a JSON file of the target with a new scene and
// a retitled one, which records no run.
func importTarget(t *testing.T, path string) {
	t.Helper()
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	later := forgetClock.AddDate(0, 0, 5)
	sf := models.StudioFile{SchemaVersion: models.StoreSchemaVersion, StudioURL: targetURL, ScrapedAt: later, Scenes: []models.Scene{
		{ID: "imp-only", SiteID: forgetMarker, Title: "Only in the import", URL: "u3", ScrapedAt: later},
		{ID: forgetMarker + "-1", SiteID: forgetMarker, Title: "Marker one RETITLED", URL: "https://target.example.com/v/1", ScrapedAt: later},
	}}
	if _, err := importStudioFile(context.Background(), db, sf, "x.json", false, false, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func titlesOf(t *testing.T, path string) map[string]string {
	t.Helper()
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	scenes, err := db.Load(store.KeyFor(targetURL))
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]string{}
	for _, s := range scenes {
		m[s.ID] = s.Title
	}
	return m
}

func wantSkippedAsPresent(t *testing.T, res forgetResult, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("restore: %v (%+v)", err, res.Restore)
	}
	if r := res.Restore.Studios[0]; r.Status != forgetSkipped || !strings.Contains(r.Reason, "already in the store") {
		t.Errorf("restore over a studio stored since: %+v", r)
	}
}

// Finding 1 (a): an import after a killed restore is kept.
func TestForgetRestoreKilledThenImportedIsKept(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	forgetApply(t, path, targetURL)
	forgetNow = func() time.Time { return restoreClock }
	killRestore(t, forgetOpts{db: &path})
	importTarget(t, path)
	before := snapshot(t, path, targetURL)
	res, err := doRestore(t, forgetOpts{db: &path})
	wantSkippedAsPresent(t, res, err)
	if got := snapshot(t, path, targetURL); got != before {
		t.Errorf("the imported studio changed:\n%s\nwant\n%s", got, before)
	}
}

// Finding 1 (b): with the trash unreadable, a restore after the import fails
// or skips, and deletes nothing.
func TestForgetRestoreKilledThenImportedSurvivesAFailedRestore(t *testing.T) {
	root := forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	forgetApply(t, path, targetURL)
	forgetNow = func() time.Time { return restoreClock }
	killRestore(t, forgetOpts{db: &path})
	importTarget(t, path)
	before := snapshot(t, path, targetURL)
	if err := os.WriteFile(trashStudioJSON(root, targetURL), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _ = doRestore(t, forgetOpts{db: &path})
	if got := snapshot(t, path, targetURL); got != before {
		t.Errorf("the imported studio changed:\n%s\nwant\n%s", got, before)
	}
	if titlesOf(t, path)["imp-only"] == "" {
		t.Error("the scene only the import had is gone")
	}
}

// Finding 1 (c): a scrape whose run starts 300 ms after the killed restore
// began is recorded in whole seconds, before it.
func TestForgetRestoreKilledThenScrapedInTheSameSecond(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	forgetApply(t, path, targetURL)
	forgetNow = func() time.Time { return restoreClock }
	killRestore(t, forgetOpts{db: &path})
	scrapeTargetAt(t, path, restoreClock.Add(300*time.Millisecond))
	before := snapshot(t, path, targetURL)
	res, err := doRestore(t, forgetOpts{db: &path})
	wantSkippedAsPresent(t, res, err)
	if got := snapshot(t, path, targetURL); got != before {
		t.Errorf("the scraped studio changed:\n%s\nwant\n%s", got, before)
	}
}

// A scrape takes its start time before it waits for the studio lock, so one
// queued behind the killed restore records a run that started before it.
func TestForgetRestoreKilledThenScrapeQueuedOnTheLock(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	forgetApply(t, path, targetURL)
	forgetNow = func() time.Time { return restoreClock }
	killRestore(t, forgetOpts{db: &path})
	scrapeTargetAt(t, path, restoreClock.Add(-2*time.Second))
	before := snapshot(t, path, targetURL)
	res, err := doRestore(t, forgetOpts{db: &path})
	wantSkippedAsPresent(t, res, err)
	if got := snapshot(t, path, targetURL); got != before {
		t.Errorf("the scraped studio changed:\n%s\nwant\n%s", got, before)
	}
}

// scrapeTargetAt saves the target the way a scrape does, with a run that
// started at started, cut to whole seconds as runrecord.go records it.
func scrapeTargetAt(t *testing.T, path string, started time.Time) {
	t.Helper()
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	key := store.KeyFor(targetURL)
	saved := started.Add(time.Second)
	if err := db.Save(key, []models.Scene{{ID: forgetMarker + "-1", SiteID: forgetMarker, Title: "SCRAPED", URL: "https://target.example.com/v/1", ScrapedAt: saved}}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertStudio(key, models.Studio{SiteID: forgetMarker, Name: "Scraped", AddedAt: saved, LastScrapedAt: &saved}); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordRun(key, store.RunRecord{Mode: "incremental", StartedAt: started.UTC().Truncate(time.Second), Status: "ok"}); err != nil {
		t.Fatal(err)
	}
}

// Finding 1 (d): a later forget removes the runs that showed the studio was
// scraped, while the first trash's restore note stays.
func TestForgetRestoreKilledScrapedForgottenAndImported(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	forgetApply(t, path, targetURL)
	forgetNow = func() time.Time { return restoreClock }
	killRestore(t, forgetOpts{db: &path})
	rescrape(t, path)
	forgetNow = func() time.Time { return forgetClock.Add(10 * 24 * time.Hour) }
	forgetApply(t, path, targetURL)
	importTarget(t, path)
	before := snapshot(t, path, targetURL)
	res, err := doRestore(t, forgetOpts{db: &path, restoreName: trashName})
	wantSkippedAsPresent(t, res, err)
	if got := snapshot(t, path, targetURL); got != before {
		t.Errorf("the imported studio changed:\n%s\nwant\n%s", got, before)
	}
}

// Finding 1 (e): restoring the first trash after the studio was forgotten
// again and restored from the second leaves the second's data alone, even
// when the first trash is unreadable.
func TestForgetRestoreOlderTrashAfterANewerRestore(t *testing.T) {
	root := forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	forgetApply(t, path, targetURL)
	forgetNow = func() time.Time { return restoreClock }
	killRestore(t, forgetOpts{db: &path})
	importTarget(t, path)
	forgetNow = func() time.Time { return forgetClock.Add(10 * 24 * time.Hour) }
	second := forgetApply(t, path, targetURL)
	if _, err := doRestore(t, forgetOpts{db: &path, restoreName: filepath.Base(second.Trash)}); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, path, targetURL)
	res, err := doRestore(t, forgetOpts{db: &path, restoreName: trashName})
	wantSkippedAsPresent(t, res, err)
	if err := os.WriteFile(trashStudioJSON(root, targetURL), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _ = doRestore(t, forgetOpts{db: &path, restoreName: trashName})
	if got := snapshot(t, path, targetURL); got != before {
		t.Errorf("the second trash's studio changed:\n%s\nwant\n%s", got, before)
	}
}

// flatForgotten saves the target into a flat store with one run, forgets it
// and returns the directory and the files as they were.
func flatForgotten(t *testing.T) (string, map[string]string) {
	t.Helper()
	dir, flat := flatStore(t)
	key := store.KeyFor(targetURL)
	if err := flat.Save(key, targetScenes()); err != nil {
		t.Fatal(err)
	}
	if err := flat.RecordRun(key, store.RunRecord{Mode: "full", StartedAt: forgetClock, Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	want := readFiles(t, dir)
	if _, err := forgetCore(context.Background(), nil, forgetOpts{urls: []string{targetURL}, db: noDB(), outDir: dir, apply: true}); err != nil {
		t.Fatal(err)
	}
	return dir, want
}

func flatRuns(t *testing.T, dir string) int {
	t.Helper()
	runs, err := store.NewFlat(dir, nil).Runs()
	if err != nil {
		t.Fatal(err)
	}
	return len(runs)
}

// A flat restore killed after its files or after its runs is redone: the files
// it left are its trashed copies, and the redo writes nothing over them.
func TestForgetFlatRestoreKilledIsRedone(t *testing.T) {
	for _, point := range []string{"files", "runs"} {
		t.Run(point, func(t *testing.T) {
			forgetEnv(t)
			dir, want := flatForgotten(t)
			forgetNow = func() time.Time { return restoreClock }
			killRestoreAt(t, forgetOpts{db: noDB(), outDir: dir}, point, nil)
			if got := readFiles(t, dir); !equalMaps(got, want) {
				t.Fatalf("the kill left %v", got)
			}
			res, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir})
			if err != nil || res.Restore.Studios[0].Status != forgetRestored {
				t.Fatalf("%+v, %v", res.Restore.Studios, err)
			}
			if got := readFiles(t, dir); !equalMaps(got, want) {
				t.Errorf("after the redo: %v", got)
			}
			if n := flatRuns(t, dir); n != 1 {
				t.Errorf("%d runs after the redo, want 1", n)
			}
		})
	}
}

func equalMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// A redo that fails keeps the files the killed restore left, and its mark, so
// the next restore redoes it again.
func TestForgetFlatRedoFailureKeepsWhatWasThere(t *testing.T) {
	root := forgetEnv(t)
	dir, want := flatForgotten(t)
	killRestoreAt(t, forgetOpts{db: noDB(), outDir: dir}, "files", nil)
	logPath := filepath.Join(dir, store.RunLogName)
	_ = os.Remove(logPath)
	if err := os.Mkdir(logPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir}); err == nil {
		t.Fatal("restore into an unwritable run log succeeded")
	}
	if got := readFiles(t, dir); !equalMaps(got, want) {
		t.Errorf("the failed redo left %v", got)
	}
	if !readRestoring(filepath.Join(root, trashName))[targetURL] {
		t.Error("the failed redo cleared the restore mark")
	}
	if err := os.Remove(logPath); err != nil {
		t.Fatal(err)
	}
	res, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir})
	if err != nil || res.Restore.Studios[0].Status != forgetRestored {
		t.Fatalf("%+v, %v", res.Restore.Studios, err)
	}
}

// A mark that outlived its restore redoes nothing unless every file is still
// the trashed copy and no other file names the studio.
func TestForgetFlatStaleRestoreMarkIsSafe(t *testing.T) {
	for _, how := range []string{"rewritten", "another file"} {
		t.Run(how, func(t *testing.T) {
			root := forgetEnv(t)
			dir, _ := flatForgotten(t)
			if _, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir}); err != nil {
				t.Fatal(err)
			}
			if err := markRestoring(filepath.Join(root, trashName), targetURL, restoreClock); err != nil {
				t.Fatal(err)
			}
			switch how {
			case "rewritten":
				writeInventoryFile(t, dir, store.Slugify(targetURL)+".json", targetURL, 1)
			case "another file":
				writeInventoryFile(t, dir, "variant.json", targetURL, 1)
			}
			before := readFiles(t, dir)
			res, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir})
			wantSkippedAsPresent(t, res, err)
			if got := readFiles(t, dir); !equalMaps(got, before) {
				t.Errorf("files changed: %v", got)
			}
		})
	}
}

// Finding 4: a restore mark that cannot be cleared is a warning, in JSON and
// text, and the restore still succeeds.
func TestForgetFlatRestoreMarkFailureIsAWarning(t *testing.T) {
	root := forgetEnv(t)
	dir, _ := flatForgotten(t)
	logPath := filepath.Join(root, trashName, trashRestoringName)
	restoreTestHook = func(point, _ string) {
		if point == "runs" {
			_ = os.Remove(logPath)
			_ = os.Mkdir(logPath, 0o700)
		}
	}
	t.Cleanup(func() { restoreTestHook = nil })
	res, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	r := res.Restore.Studios[0]
	if r.Status != forgetRestored || !strings.Contains(r.Warning, trashRestoringName) {
		t.Errorf("%+v", r)
	}
	var sb strings.Builder
	renderForget(&sb, res)
	if !strings.Contains(sb.String(), "    warning: restored, but "+trashRestoringName) {
		t.Errorf("text output:\n%s", sb.String())
	}
}

// Finding 7: a file naming the studio written while the restore waits for its
// lock counts as present.
func TestForgetFlatRestoreSeesAFileWrittenBeforeTheLock(t *testing.T) {
	forgetEnv(t)
	dir, _ := flatForgotten(t)
	lock, err := store.NewFlat(dir, nil).Lock(store.KeyFor(targetURL))
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		res forgetResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir})
		done <- result{res, err}
	}()
	time.Sleep(500 * time.Millisecond)
	writeInventoryFile(t, dir, "variant.json", targetURL, 1)
	before := readFiles(t, dir)
	_ = lock.Close()
	r := <-done
	wantSkippedAsPresent(t, r.res, r.err)
	if got := readFiles(t, dir); !equalMaps(got, before) {
		t.Errorf("files changed: %v", got)
	}
}

// unfinishDelete turns a finished forget into one killed after its delete and
// before the done line.
func unfinishDelete(t *testing.T, root, url string) {
	t.Helper()
	dir := filepath.Join(root, trashName)
	man, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := range man.Studios {
		man.Studios[i].Removed = false
	}
	if err := writeManifest(dir, man); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, trashRemovedName), []byte(url+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// On a database, a studio whose delete has no done line is restored when the
// forgotten record shows this trash's forget deleted it.
func TestForgetRestoreUnfinishedDeleteProvenByTheRecord(t *testing.T) {
	root := forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	want := snapshot(t, path, targetURL)
	forgetApply(t, path, targetURL)
	unfinishDelete(t, root, targetURL)
	dry, err := forgetCore(context.Background(), nil, forgetOpts{restore: true, db: &path})
	if err != nil || dry.Restore.Studios[0].Status != forgetWouldRestore {
		t.Fatalf("dry run: %+v, %v", dry.Restore.Studios, err)
	}
	res, err := doRestore(t, forgetOpts{db: &path})
	if err != nil || res.Restore.Studios[0].Status != forgetRestored {
		t.Fatalf("%+v, %v", res.Restore.Studios, err)
	}
	if got := snapshot(t, path, targetURL); got != want {
		t.Errorf("restored:\n%s\nwant\n%s", got, want)
	}
}

// Without that record (stored and forgotten again since, or the flat store),
// the studio is skipped.
func TestForgetRestoreUnfinishedDeleteWithoutProof(t *testing.T) {
	t.Run("record names another trash", func(t *testing.T) {
		root := forgetEnv(t)
		path := filepath.Join(t.TempDir(), "fss.db")
		seedForgetDB(t, path)
		forgetApply(t, path, targetURL)
		unfinishDelete(t, root, targetURL)
		rescrape(t, path)
		forgetNow = func() time.Time { return forgetClock.Add(time.Hour) }
		forgetApply(t, path, targetURL)
		res, err := doRestore(t, forgetOpts{db: &path, restoreName: trashName})
		if r := res.Restore.Studios[0]; err != nil || r.Status != forgetSkipped || !strings.Contains(r.Reason, "not sure it was removed") {
			t.Errorf("%+v, %v", r, err)
		}
		if fp := footprintOf(t, path, targetURL); fp.Studio != nil || fp.Scenes != 0 {
			t.Errorf("restored from the older trash: %+v", fp)
		}
	})
	t.Run("flat", func(t *testing.T) {
		root := forgetEnv(t)
		dir, _ := flatForgotten(t)
		unfinishDelete(t, root, targetURL)
		res, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir})
		if r := res.Restore.Studios[0]; err != nil || r.Status != forgetSkipped || !strings.Contains(r.Reason, "not sure it was removed") {
			t.Errorf("%+v, %v", r, err)
		}
	})
}

// A studio with a done line in a forget killed later is restored by dry run
// and apply alike, whatever the forgotten record names now.
func TestForgetRestoreDoneLineNeedsNoRecord(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	forgetTestHook = func(n int) {
		if n == 1 {
			panic("killed")
		}
	}
	func() {
		defer func() { _ = recover() }()
		o := dbOpts(path, targetURL, keeperURL)
		o.apply = true
		_, _ = forgetCore(context.Background(), nil, o)
	}()
	forgetTestHook = nil
	rescrape(t, path)
	forgetNow = func() time.Time { return forgetClock.Add(time.Hour) }
	forgetApply(t, path, targetURL)
	dry, err := forgetCore(context.Background(), nil, forgetOpts{restore: true, db: &path, restoreName: trashName})
	if err != nil {
		t.Fatal(err)
	}
	res, err := doRestore(t, forgetOpts{db: &path, restoreName: trashName})
	if err != nil {
		t.Fatal(err)
	}
	for i, d := range dry.Restore.Studios {
		if d.URL != targetURL {
			continue
		}
		if d.Status != forgetWouldRestore || res.Restore.Studios[i].Status != forgetRestored {
			t.Errorf("dry run %+v, apply %+v", d, res.Restore.Studios[i])
		}
	}
}

// A file created after the absence check is the studio being present: the
// restore must not replace it, and must undo what it had written.
func TestForgetFlatRestoreNeverReplacesAFileCreatedMeanwhile(t *testing.T) {
	forgetEnv(t)
	dir, _ := flatForgotten(t)
	var raced string
	beforeRestoreWrite = func(dst string) {
		if raced == "" {
			raced = dst
			_ = os.WriteFile(dst, []byte(`{"mine":true}`), 0o600)
		}
	}
	t.Cleanup(func() { beforeRestoreWrite = nil })
	res, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if r := res.Restore.Studios[0]; r.Status != forgetSkipped {
		t.Errorf("status %q, want skipped: %+v", r.Status, r)
	}
	if raced == "" {
		t.Fatal("the hook never ran")
	}
	if b, _ := os.ReadFile(raced); string(b) != `{"mine":true}` {
		t.Errorf("the file created meanwhile was replaced: %q", b)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".fss-tmp-") {
			t.Errorf("temp file left: %s", e.Name())
		}
	}
}

func TestWriteDurableNewDoesNotReplace(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.json")
	if err := writeDurableNew(p, []byte("one"), time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := writeDurableNew(p, []byte("two"), time.Time{}); !errors.Is(err, fs.ErrExist) {
		t.Errorf("err = %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "one" {
		t.Errorf("content %q", b)
	}
}

func noHardLinks(t *testing.T) {
	t.Helper()
	old := osLink
	osLink = func(string, string) error { return errors.New("links not supported") }
	t.Cleanup(func() { osLink = old })
}

func tempsIn(t *testing.T, dir string) (n int) {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".fss-tmp-") {
			n++
		}
	}
	return n
}

// Where hard links are unavailable the name is never left partial.
func TestWriteDurableNewWithoutHardLinks(t *testing.T) {
	noHardLinks(t)
	dir := t.TempDir()
	p := filepath.Join(dir, "a.json")
	if err := writeDurableNew(p, []byte("copy"), time.Time{}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "copy" {
		t.Errorf("content %q", b)
	}
	if err := writeDurableNew(p, []byte("two"), time.Time{}); !errors.Is(err, fs.ErrExist) {
		t.Errorf("over an existing file: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "copy" {
		t.Errorf("existing file changed: %q", b)
	}
	if n := tempsIn(t, dir); n != 0 {
		t.Errorf("%d temp files left", n)
	}
	// A failure after the placeholder was made leaves no file.
	q := filepath.Join(dir, "b.json")
	if err := linkNew(filepath.Join(dir, "missing"), q); err == nil {
		t.Error("expected an error for a missing temp file")
	}
	if _, err := os.Lstat(q); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("placeholder left behind: %v", err)
	}
}

// A zero-length file under a studio's name carries no data: the studio is
// absent and a restore brings it back.
func TestForgetFlatRestoreTreatsAnEmptyFileAsAbsent(t *testing.T) {
	forgetEnv(t)
	dir, want := flatForgotten(t)
	empty := filepath.Join(dir, store.Slugify(targetURL)+".json")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir})
	if err != nil || res.Restore.Studios[0].Status != forgetRestored {
		t.Fatalf("%+v, %v", res.Restore.Studios, err)
	}
	if got := readFiles(t, dir); !equalMaps(got, want) {
		t.Errorf("after the restore: %v, want %v", got, want)
	}
}

// A restore killed between a placeholder and its rename leaves an empty file
// beside a complete one; the redo restores the studio instead of skipping it.
func TestForgetFlatRedoReplacesAnEmptyPlaceholder(t *testing.T) {
	root := forgetEnv(t)
	dir, flat := flatStore(t)
	if err := flat.Save(store.KeyFor(targetURL), targetScenes()); err != nil {
		t.Fatal(err)
	}
	writeInventoryFile(t, dir, "variant.json", targetURL, 1)
	want := readFiles(t, dir)
	if _, err := forgetCore(context.Background(), nil, forgetOpts{urls: []string{targetURL}, db: noDB(), outDir: dir, apply: true}); err != nil {
		t.Fatal(err)
	}
	forgetNow = func() time.Time { return restoreClock }
	noHardLinks(t)
	n := 0
	beforeRestoreWrite = func(dst string) {
		if n++; n == 2 {
			_ = os.WriteFile(dst, nil, 0o600)
			panic("killed")
		}
	}
	t.Cleanup(func() { beforeRestoreWrite = nil })
	func() {
		defer func() { _ = recover() }()
		_, _ = doRestore(t, forgetOpts{db: noDB(), outDir: dir})
	}()
	beforeRestoreWrite = nil
	if !readRestoring(filepath.Join(root, trashName))[targetURL] {
		t.Fatal("the killed restore left no mark")
	}
	if got := readFiles(t, dir); len(got) != len(want) || equalMaps(got, want) {
		t.Fatalf("setup: want one empty file, got %v", got)
	}
	res, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir})
	if err != nil || res.Restore.Studios[0].Status != forgetRestored {
		t.Fatalf("%+v, %v", res.Restore.Studios, err)
	}
	if got := readFiles(t, dir); !equalMaps(got, want) {
		t.Errorf("after the redo: %v, want %v", got, want)
	}
}

// flatForgottenMarked is a flat studio of two files, cut off mid-scrape
// (marked), then forgotten.
func flatForgottenMarked(t *testing.T) (string, *store.Flat) {
	t.Helper()
	dir, flat := flatStore(t)
	key := store.KeyFor(targetURL)
	if err := flat.Save(key, targetScenes()); err != nil {
		t.Fatal(err)
	}
	writeInventoryFile(t, dir, "variant.json", targetURL, 1)
	if _, err := flat.MarkInFlight(key, forgetClock); err != nil {
		t.Fatal(err)
	}
	if _, err := forgetCore(context.Background(), nil, forgetOpts{urls: []string{targetURL}, db: noDB(), outDir: dir, apply: true}); err != nil {
		t.Fatal(err)
	}
	if m, _ := flat.InFlight(key); m {
		t.Fatal("setup: the forget left the mark")
	}
	return dir, flat
}

// A flat restore killed once its files are back, before it finished, leaves
// the studio marked: an ordinary scrape in between is then still a repair.
func TestForgetFlatRestoreKilledKeepsTheMark(t *testing.T) {
	for _, point := range []string{"before the files", "after the files"} {
		t.Run(point, func(t *testing.T) {
			forgetEnv(t)
			dir, flat := flatForgottenMarked(t)
			kill := func() { panic("killed") }
			if point == "after the files" {
				restoreTestHook = func(p, _ string) {
					if p == "files" {
						kill()
					}
				}
			} else {
				beforeRestoreWrite = func(string) { kill() }
			}
			t.Cleanup(func() { restoreTestHook, beforeRestoreWrite = nil, nil })
			func() {
				defer func() { _ = recover() }()
				_, _ = doRestore(t, forgetOpts{db: noDB(), outDir: dir})
			}()
			restoreTestHook, beforeRestoreWrite = nil, nil
			if m, err := flat.InFlight(store.KeyFor(targetURL)); err != nil || !m {
				t.Errorf("killed %s: marked %v, %v", point, m, err)
			}
		})
	}
}

// A flat restore that fails and removes what it wrote leaves no mark on the
// studio it could not bring back.
func TestForgetFlatRestoreFailureLeavesNoMark(t *testing.T) {
	root := forgetEnv(t)
	dir, flat := flatForgottenMarked(t)
	studios := filepath.Join(root, trashName, trashStudiosDir)
	beforeRestoreWrite = func(dst string) {
		// The second file's trashed copy goes missing mid-restore.
		entries, _ := os.ReadDir(studios)
		for _, e := range entries {
			if e.Name() != filepath.Base(dst) {
				_ = os.Remove(filepath.Join(studios, e.Name()))
			}
		}
	}
	t.Cleanup(func() { beforeRestoreWrite = nil })
	res, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir})
	if err == nil || res.Restore.Studios[0].Status != forgetFailed {
		t.Fatalf("%+v, %v", res.Restore.Studios, err)
	}
	if m, err := flat.InFlight(store.KeyFor(targetURL)); err != nil || m {
		t.Errorf("marked %v, %v", m, err)
	}
	if got := readFiles(t, dir); len(got) != 0 {
		t.Errorf("files left: %v", got)
	}
}
