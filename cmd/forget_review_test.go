package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/output"
)

const trashName = "20260102T030405Z"

func forgetApply(t *testing.T, path string, urls ...string) forgetResult {
	t.Helper()
	o := dbOpts(path, urls...)
	o.apply = true
	res, err := forgetCore(context.Background(), nil, o)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func doRestore(t *testing.T, o forgetOpts) (forgetResult, error) {
	t.Helper()
	o.restore, o.apply = true, true
	return forgetCore(context.Background(), nil, o)
}

func idsOf(s []models.Scene) []string {
	out := []string{}
	for _, sc := range s {
		out = append(out, sc.ID)
	}
	sort.Strings(out)
	return out
}

// rescrape stands in for a scrape after the forget: a fresh, retitled scene
// set, a newer scrapedAt and a new run.
func rescrape(t *testing.T, path string) time.Time {
	t.Helper()
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	later := forgetClock.AddDate(0, 0, 5)
	key := store.KeyFor(targetURL)
	fresh := []models.Scene{{ID: forgetMarker + "-2", SiteID: forgetMarker, Title: "Marker two NEW", URL: "https://target.example.com/v/2", ScrapedAt: later}}
	if err := db.Save(key, fresh); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertStudio(key, models.Studio{SiteID: forgetMarker, Name: "Renamed Studio", AddedAt: later, LastScrapedAt: &later}); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordRun(key, store.RunRecord{Mode: "full", StartedAt: later, Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	return later
}

func TestForgetRestoreSkipsAStudioThatIsBack(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	forgetApply(t, path, targetURL)
	rescrape(t, path)
	after := snapshot(t, path, targetURL)

	dry, err := forgetCore(context.Background(), nil, forgetOpts{restore: true, db: &path})
	if err != nil {
		t.Fatal(err)
	}
	if got := dry.Restore.Studios; len(got) != 1 || got[0].Status != forgetSkipped || !strings.Contains(got[0].Reason, "fss import") {
		t.Errorf("dry run: %+v", got)
	}
	res, err := doRestore(t, forgetOpts{db: &path})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Restore.Studios; len(got) != 1 || got[0].Status != forgetSkipped || got[0].Reason == "" {
		t.Errorf("apply: %+v", got)
	}
	if got := snapshot(t, path, targetURL); got != after {
		t.Errorf("restore rolled the re-scraped studio back:\n%s\nwant\n%s", got, after)
	}
}

func TestForgetRestoreTwiceSkipsTheSecond(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	before := snapshot(t, path, targetURL)
	forgetApply(t, path, targetURL)
	for i, want := range []string{forgetRestored, forgetSkipped} {
		res, err := doRestore(t, forgetOpts{db: &path})
		if err != nil || res.Restore.Studios[0].Status != want {
			t.Fatalf("restore %d: %+v, %v", i, res.Restore.Studios, err)
		}
		if got := snapshot(t, path, targetURL); got != before {
			t.Errorf("restore %d changed the studio", i)
		}
	}
}

// A kill between two deletes leaves a manifest naming a studio that was never
// removed; restore must leave that one alone.
func TestForgetKilledMidDeleteRestoreSkipsTheUnreached(t *testing.T) {
	root := forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	target, keeper := snapshot(t, path, targetURL), snapshot(t, path, keeperURL)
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
	// target is n=0 and was deleted; keeper, n=1, never was.
	man, err := readManifest(filepath.Join(root, trashName))
	if err != nil || len(man.Studios) != 2 {
		t.Fatalf("manifest: %+v, %v", man.Studios, err)
	}
	res, err := doRestore(t, forgetOpts{db: &path})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]restoredStudio{}
	for _, r := range res.Restore.Studios {
		got[r.URL] = r
	}
	if got[targetURL].Status != forgetRestored {
		t.Errorf("the removed studio: %+v", got[targetURL])
	}
	if r := got[keeperURL]; r.Status != forgetSkipped || !strings.Contains(r.Reason, "not removed") {
		t.Errorf("the studio never removed: %+v", r)
	}
	if snapshot(t, path, targetURL) != target || snapshot(t, path, keeperURL) != keeper {
		t.Error("a studio changed")
	}
}

func flatStore(t *testing.T) (string, *store.Flat) {
	t.Helper()
	dir := t.TempDir()
	return dir, store.NewFlat(dir, nil)
}

func readFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		// The run log is checked on its own: restore appends a studio's runs.
		if e.IsDir() || strings.HasSuffix(e.Name(), ".lock") || e.Name() == store.RunLogName {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

func noDB() *string { s := ""; return &s }

// The canonical file and an older variant come back as they were: the variant
// does not overwrite the canonical one, scrapedAt is not stamped, scenes only
// the variant holds stay as the variant had them.
func TestForgetFlatRestoreIsByteForByte(t *testing.T) {
	forgetEnv(t)
	dir, flat := flatStore(t)
	key := store.KeyFor(targetURL)
	if err := flat.Save(key, []models.Scene{{ID: "x", SiteID: forgetMarker, Title: "CURRENT", URL: "u", ScrapedAt: forgetClock}}); err != nil {
		t.Fatal(err)
	}
	deleted := forgetClock.AddDate(0, 0, -3)
	vb, _ := json.Marshal(models.StudioFile{SchemaVersion: models.StoreSchemaVersion, StudioURL: "http://target.example.com/zzforget/",
		ScrapedAt: forgetClock.AddDate(-2, 0, 0),
		Scenes: []models.Scene{
			{ID: "x", SiteID: forgetMarker, Title: "STALE", URL: "u", ScrapedAt: forgetClock.AddDate(-2, 0, 0)},
			{ID: "only-variant", SiteID: forgetMarker, Title: "V", URL: "v", ScrapedAt: forgetClock.AddDate(-2, 0, 0), DeletedAt: &deleted},
		}})
	variant := filepath.Join(dir, "variant.json")
	if err := os.WriteFile(variant, vb, 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(variant, future, future); err != nil {
		t.Fatal(err)
	}
	before := readFiles(t, dir)
	canonical := filepath.Join(dir, output.Slugify(key.String())+".json")
	stat := func(p string) time.Time {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		return fi.ModTime()
	}
	mtimes := [2]time.Time{stat(canonical), stat(variant)}

	o := forgetOpts{urls: []string{targetURL}, db: noDB(), outDir: dir, apply: true}
	if _, err := forgetCore(context.Background(), nil, o); err != nil {
		t.Fatal(err)
	}
	if left := readFiles(t, dir); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
	res, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir})
	if err != nil || res.Restore.Studios[0].Status != forgetRestored {
		t.Fatalf("%+v, %v", res.Restore.Studios, err)
	}
	if after := readFiles(t, dir); !reflect.DeepEqual(after, before) {
		t.Errorf("files differ after restore:\n%v\nwant\n%v", after, before)
	}
	if got := [2]time.Time{stat(canonical), stat(variant)}; !got[0].Equal(mtimes[0]) || !got[1].Equal(mtimes[1]) {
		t.Errorf("mtimes %v, want %v", got, mtimes)
	}
	// Restoring again finds the names taken and writes nothing.
	res, err = doRestore(t, forgetOpts{db: noDB(), outDir: dir})
	if err != nil || res.Restore.Studios[0].Status != forgetSkipped {
		t.Errorf("second restore: %+v, %v", res.Restore.Studios, err)
	}
	if after := readFiles(t, dir); !reflect.DeepEqual(after, before) {
		t.Error("a skipped restore changed files")
	}
}

func TestForgetFlatRestoreSkipsAStudioWhoseNamesAreTaken(t *testing.T) {
	forgetEnv(t)
	dir, flat := flatStore(t)
	key := store.KeyFor(targetURL)
	if err := flat.Save(key, targetScenes()); err != nil {
		t.Fatal(err)
	}
	o := forgetOpts{urls: []string{targetURL}, db: noDB(), outDir: dir, apply: true}
	if _, err := forgetCore(context.Background(), nil, o); err != nil {
		t.Fatal(err)
	}
	if err := flat.Save(key, []models.Scene{{ID: "new", SiteID: forgetMarker, Title: "Rescraped", URL: "u", ScrapedAt: forgetClock}}); err != nil {
		t.Fatal(err)
	}
	now := readFiles(t, dir)
	res, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir})
	if err != nil || res.Restore.Studios[0].Status != forgetSkipped || !strings.Contains(res.Restore.Studios[0].Reason, "copy them over by hand") {
		t.Fatalf("%+v, %v", res.Restore.Studios, err)
	}
	if !reflect.DeepEqual(readFiles(t, dir), now) {
		t.Error("restore overwrote the rescraped file")
	}
}

func TestForgetFlatEmptyStudioFileComesBack(t *testing.T) {
	forgetEnv(t)
	dir := t.TempDir()
	key := store.KeyFor(targetURL)
	file := filepath.Join(dir, output.Slugify(key.String())+".json")
	if err := output.WriteJSON(models.StudioFile{SchemaVersion: models.StoreSchemaVersion, StudioURL: targetURL, Scenes: []models.Scene{}}, file); err != nil {
		t.Fatal(err)
	}
	want, _ := os.ReadFile(file)
	o := forgetOpts{urls: []string{targetURL}, db: noDB(), outDir: dir, apply: true}
	if _, err := forgetCore(context.Background(), nil, o); err != nil {
		t.Fatal(err)
	}
	if _, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("empty studio file after restore: %q, %v", got, err)
	}
}

// --all on SQLite: a studio that a scrape changed after the database copy is
// trashed again as JSON, and restore must not merge the stale copy into it.
func TestForgetAllRestoreOfAStudioChangedAfterTheCopy(t *testing.T) {
	root := forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	forgetTestHook = func(n int) {
		if n != 0 {
			return
		}
		db, err := store.NewSQLite(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		only := []models.Scene{{ID: "k2", SiteID: "keeper", Title: "only", URL: "u", ScrapedAt: forgetClock.Add(time.Hour)}}
		if err := db.Save(store.KeyFor(keeperURL), only); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, all: true, apply: true, yes: true}); err != nil {
		t.Fatal(err)
	}
	forgetTestHook = nil
	man, err := readManifest(filepath.Join(root, trashName))
	if err != nil || !man.Studios[0].Retrashed || man.Studios[1].Retrashed {
		t.Fatalf("manifest: %+v, %v", man.Studios, err)
	}
	if _, err := doRestore(t, forgetOpts{db: &path}); err != nil {
		t.Fatal(err)
	}
	db, _ := store.NewSQLite(path)
	defer func() { _ = db.Close() }()
	got, _ := db.Load(store.KeyFor(keeperURL))
	if !reflect.DeepEqual(idsOf(got), []string{"k2"}) {
		t.Errorf("keeper scenes after restore: %v, want only k2", idsOf(got))
	}
}

func runCount(t *testing.T, path, url string) int {
	t.Helper()
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	runs, err := db.StudioRuns(store.KeyFor(url))
	if err != nil {
		t.Fatal(err)
	}
	return len(runs)
}

// A run recorded after the trash was written is part of the studio and must be
// in the trash, not deleted with nothing to restore it from.
func TestForgetTrashesARunRecordedDuringTheForget(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	forgetTestHook = func(int) {
		db, err := store.NewSQLite(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		if err := db.RecordRun(store.KeyFor(targetURL), store.RunRecord{Mode: "full", StartedAt: forgetClock.Add(time.Hour), Status: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	res := forgetApply(t, path, targetURL)
	forgetTestHook = nil
	if res.Studios[0].Runs != 2 {
		t.Errorf("reported %d runs, want 2", res.Studios[0].Runs)
	}
	if _, err := doRestore(t, forgetOpts{db: &path}); err != nil {
		t.Fatal(err)
	}
	if n := runCount(t, path, targetURL); n != 2 {
		t.Errorf("runs after restore = %d, want 2", n)
	}
}

// A run that lands after the delete (an orphan row) neither blocks the restore
// nor loses the trashed history; runs end up ordered by StartedAt.
func TestForgetRestoreMergesRunsByStartedAt(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	forgetApply(t, path, targetURL)
	db, _ := store.NewSQLite(path)
	later := forgetClock.Add(48 * time.Hour)
	if err := db.RecordRun(store.KeyFor(targetURL), store.RunRecord{Mode: "full", StartedAt: later, Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	res, err := doRestore(t, forgetOpts{db: &path})
	if err != nil || res.Restore.Studios[0].Status != forgetRestored || res.Restore.Studios[0].Runs != 1 {
		t.Fatalf("%+v, %v", res.Restore.Studios, err)
	}
	db, _ = store.NewSQLite(path)
	defer func() { _ = db.Close() }()
	runs, _ := db.StudioRuns(store.KeyFor(targetURL))
	if len(runs) != 2 || !runs[0].StartedAt.Equal(forgetClock) || !runs[1].StartedAt.Equal(later) {
		t.Errorf("runs = %+v", runs)
	}
	// And again: nothing is added twice.
	if _, err := doRestore(t, forgetOpts{db: &path}); err != nil {
		t.Fatal(err)
	}
	if n := runCount(t, path, targetURL); n != 2 {
		t.Errorf("runs after a second restore = %d", n)
	}
}

func TestForgetFlatTrashesARunRecordedDuringTheForget(t *testing.T) {
	forgetEnv(t)
	dir, flat := flatStore(t)
	key := store.KeyFor(targetURL)
	if err := flat.Save(key, targetScenes()); err != nil {
		t.Fatal(err)
	}
	if err := flat.RecordRun(key, store.RunRecord{Mode: "full", StartedAt: forgetClock, Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	forgetTestHook = func(int) {
		if err := store.NewFlat(dir, nil).RecordRun(key, store.RunRecord{Mode: "full", StartedAt: forgetClock.Add(time.Hour), Status: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	o := forgetOpts{urls: []string{targetURL}, db: noDB(), outDir: dir, apply: true}
	res, err := forgetCore(context.Background(), nil, o)
	forgetTestHook = nil
	if err != nil || res.Studios[0].Runs != 2 {
		t.Fatalf("%+v, %v", res.Studios, err)
	}
	if _, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir}); err != nil {
		t.Fatal(err)
	}
	runs, _ := store.NewFlat(dir, nil).Runs()
	if len(runs) != 2 || !runs[0].StartedAt.Before(runs[1].StartedAt) {
		t.Errorf("runs after restore = %+v", runs)
	}
}

func exportsFor(t *testing.T, path, out string, urls ...string) {
	t.Helper()
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, u := range urls {
		for _, f := range []string{"json", "csv"} {
			if err := db.Export(f, filepath.Join(out, output.Slugify(u)+"."+f), store.KeyFor(u)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// --all --files on SQLite copies the exports in phase 1 like everything else,
// and a studio whose database rows did not change is not trashed again.
func TestForgetAllFilesTrashesExportsBeforeTheFirstDelete(t *testing.T) {
	root := forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	out := t.TempDir()
	exportsFor(t, path, out, targetURL, keeperURL)
	inTrash := func() []string {
		m, _ := filepath.Glob(filepath.Join(root, trashName, "files", "*"))
		return m
	}
	var atFirstDelete []string
	forgetTestHook = func(n int) {
		if n == 0 {
			atFirstDelete = inTrash()
		}
	}
	res, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, outDir: out, files: true, all: true, apply: true, yes: true})
	forgetTestHook = nil
	if err != nil {
		t.Fatal(err)
	}
	if len(atFirstDelete) != 4 {
		t.Errorf("exports in the trash before the first delete: %v", atFirstDelete)
	}
	man, err := readManifest(filepath.Join(root, trashName))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range man.Studios {
		if e.Retrashed || len(e.Files) != 0 || len(e.Exports) != 2 {
			t.Errorf("entry %+v: re-trashed or without its exports", e)
		}
	}
	if res.Totals.Exports != 4 {
		t.Errorf("exports = %d", res.Totals.Exports)
	}
	for _, s := range res.Studios {
		if len(s.TrashFiles) != 3 || !strings.HasSuffix(s.TrashFiles[0], trashDatabaseName) {
			t.Errorf("trashFiles of %s = %v, want the database copy and both exports", s.URL, s.TrashFiles)
		}
	}
	for _, ext := range []string{"json", "csv"} {
		if left, _ := filepath.Glob(filepath.Join(out, "*."+ext)); len(left) != 0 {
			t.Errorf("exports left: %v", left)
		}
	}
}

func TestForgetAllFilesRecopiesAnExportThatChanged(t *testing.T) {
	root := forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	out := t.TempDir()
	exportsFor(t, path, out, targetURL, keeperURL)
	changed := filepath.Join(out, output.Slugify(keeperURL)+".csv")
	forgetTestHook = func(n int) {
		if n == 0 {
			_ = os.WriteFile(changed, []byte("edited by hand\n"), 0o600)
		}
	}
	res, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, outDir: out, files: true, all: true, apply: true, yes: true})
	if err != nil {
		t.Fatal(err)
	}
	forgetTestHook = nil
	b, err := os.ReadFile(filepath.Join(root, trashName, "files", filepath.Base(changed)))
	if err != nil || string(b) != "edited by hand\n" {
		t.Errorf("trash holds %q, %v", b, err)
	}
	man, _ := readManifest(filepath.Join(root, trashName))
	for _, e := range man.Studios {
		if e.Retrashed {
			t.Errorf("a changed export re-trashed the studio rows: %+v", e)
		}
	}
	for _, s := range res.Studios {
		if s.Runs != 1 || s.Scenes == 0 {
			t.Errorf("%s reports %d runs, %d scenes after an export-only refresh", s.URL, s.Runs, s.Scenes)
		}
	}
}

func TestForgetStudioGoneAtTheDeleteIsNotFound(t *testing.T) {
	root := forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	gone := func(url string) func(int) {
		return func(int) {
			db, err := store.NewSQLite(path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			if err := db.Forget(store.KeyFor(url)); err != nil {
				t.Fatal(err)
			}
		}
	}
	// One of two vanishes: the other is removed, the first reported not_found.
	forgetTestHook = func(n int) {
		if n == 0 {
			gone(keeperURL)(0)
		}
	}
	o := dbOpts(path, targetURL, keeperURL)
	o.apply = true
	res, err := forgetCore(context.Background(), nil, o)
	forgetTestHook = nil
	if err != nil {
		t.Fatal(err)
	}
	st := map[string]forgetStudio{}
	for _, s := range res.Studios {
		st[s.URL] = s
	}
	if st[keeperURL].Status != forgetNotFound || st[keeperURL].Scenes != 0 || st[targetURL].Status != forgetRemoved {
		t.Errorf("studios = %+v", res.Studios)
	}
	if res.Totals.Studios != 1 || res.Totals.NotFound != 1 {
		t.Errorf("totals = %+v", res.Totals)
	}
	man, _ := readManifest(filepath.Join(root, trashName))
	if len(man.Studios) != 1 || man.Studios[0].URL != targetURL {
		t.Errorf("manifest lists %+v", man.Studios)
	}

	// Every studio vanishing is the same "nothing to forget" as at the start.
	seedForgetDB(t, path)
	forgetTestHook = gone(targetURL)
	o = dbOpts(path, targetURL)
	o.apply = true
	res, err = forgetCore(context.Background(), nil, o)
	forgetTestHook = nil
	var ce *codedError
	if !errors.As(err, &ce) || ce.code != codeInvalidArgs || res.Studios[0].Status != forgetNotFound || res.Trash != "" {
		t.Errorf("all gone: %+v, %v", res, err)
	}
}

func TestForgetSweepsBeforeTheSpaceCheck(t *testing.T) {
	root := forgetEnv(t)
	old := forgetClock.Add(-forgetTrashMaxAge - time.Hour).Format(trashLayout)
	oldDir := filepath.Join(root, old)
	if err := os.MkdirAll(oldDir, 0o700); err != nil {
		t.Fatal(err)
	}
	oldFree := forgetFree
	t.Cleanup(func() { forgetFree = oldFree })
	// The old trash is what fills the disk.
	forgetFree = func(string) (uint64, bool) {
		if _, err := os.Stat(oldDir); err == nil {
			return 1, true
		}
		return 1 << 40, true
	}
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	res, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, all: true, apply: true, yes: true})
	if err != nil {
		t.Fatalf("refused although sweeping frees the space: %v", err)
	}
	if !reflect.DeepEqual(res.Swept, []string{old}) {
		t.Errorf("swept %v", res.Swept)
	}
}

func TestForgetAllRefusedForSpace(t *testing.T) {
	root := forgetEnv(t)
	oldFree := forgetFree
	t.Cleanup(func() { forgetFree = oldFree })
	forgetFree = func(string) (uint64, bool) { return 1, true }
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	before := snapshot(t, path, targetURL)
	res, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, all: true, apply: true, yes: true})
	var ce *codedError
	if exitCodeOf(err) != ExitRefused || !errors.As(err, &ce) || ce.reason != refusalNoSpace {
		t.Fatalf("err = %v", err)
	}
	if snapshot(t, path, targetURL) != before {
		t.Error("a refused forget changed the store")
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 || res.Trash != "" {
		t.Errorf("trash created for a refused forget: %v %q", entries, res.Trash)
	}
}

func TestForgetFlatAllLeavesAndReportsWhatIsNotAStudio(t *testing.T) {
	forgetEnv(t)
	dir, flat := flatStore(t)
	for url, sc := range map[string][]models.Scene{targetURL: targetScenes(), keeperURL: keeperScenes()} {
		if err := flat.Save(store.KeyFor(url), sc); err != nil {
			t.Fatal(err)
		}
	}
	notes := filepath.Join(dir, "notes.json")
	broken := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(notes, []byte(`{"schemaVersion":1,"scenes":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(broken, []byte(`not json`), 0o600); err != nil {
		t.Fatal(err)
	}
	before := readFiles(t, dir)
	res, err := forgetCore(context.Background(), nil, forgetOpts{db: noDB(), outDir: dir, all: true, apply: true, yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Totals.Studios != 2 {
		t.Errorf("totals = %+v", res.Totals)
	}
	if !reflect.DeepEqual(res.Skipped, []string{broken, notes}) {
		t.Errorf("skipped = %v", res.Skipped)
	}
	left := readFiles(t, dir)
	if len(left) != 2 || left["notes.json"] == "" || left["broken.json"] == "" {
		t.Errorf("left = %v", left)
	}
	if _, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir}); err != nil {
		t.Fatal(err)
	}
	if after := readFiles(t, dir); !reflect.DeepEqual(after, before) {
		t.Errorf("restore after --all is not exact:\n%v\nwant\n%v", after, before)
	}
}

func TestForgetFlatFilesMovesExportsOnlyWhenAsked(t *testing.T) {
	root := forgetEnv(t)
	dir, flat := flatStore(t)
	key := store.KeyFor(targetURL)
	if err := flat.Save(key, targetScenes()); err != nil {
		t.Fatal(err)
	}
	csv := filepath.Join(dir, output.Slugify(key.String())+".csv")
	if err := os.WriteFile(csv, []byte("id,title\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	o := forgetOpts{urls: []string{targetURL}, db: noDB(), outDir: dir}
	res, err := forgetCore(context.Background(), nil, o)
	if err != nil || len(res.Studios[0].Exports) != 0 {
		t.Fatalf("without --files: %+v, %v", res.Studios[0], err)
	}
	o.files, o.apply = true, true
	res, err = forgetCore(context.Background(), nil, o)
	if err != nil || len(res.Studios[0].Exports) != 1 || res.Totals.Exports != 1 {
		t.Fatalf("with --files: %+v, %v", res.Studios[0], err)
	}
	if _, err := os.Stat(csv); !os.IsNotExist(err) {
		t.Error("the CSV was not removed")
	}
	if b, err := os.ReadFile(filepath.Join(root, trashName, "files", filepath.Base(csv))); err != nil || string(b) != "id,title\n" {
		t.Errorf("the CSV is not in the trash: %q %v", b, err)
	}
}

func TestForgetRestoreRefusesAnIncompleteTrash(t *testing.T) {
	root := forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	forgetApply(t, path, targetURL)
	// A newer folder that never got its manifest.
	partial := forgetClock.Add(time.Hour).Format(trashLayout)
	if err := os.MkdirAll(filepath.Join(root, partial, "studios"), 0o700); err != nil {
		t.Fatal(err)
	}
	var ce *codedError
	_, err := doRestore(t, forgetOpts{db: &path, restoreName: partial})
	if !errors.As(err, &ce) || ce.code != codeInvalidArgs || !strings.Contains(err.Error(), "incomplete") {
		t.Errorf("naming the incomplete folder: %v", err)
	}
	// Unnamed, restore skips it and takes the newest complete one.
	res, err := doRestore(t, forgetOpts{db: &path})
	if err != nil || res.Restore.Chosen != trashName {
		t.Errorf("chosen %q, %v", res.Restore.Chosen, err)
	}
}

func TestForgetRestoreRefusesAUnsafeManifest(t *testing.T) {
	root := forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	forgetApply(t, path, targetURL)
	manPath := filepath.Join(root, trashName, trashManifestName)
	absent := snapshot(t, path, targetURL)
	orig, err := os.ReadFile(manPath)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.json")
	_ = os.WriteFile(outside, []byte(`{"studioUrl":"`+targetURL+`","scenes":[]}`), 0o600)
	for name, edit := range map[string]func(*trashManifest){
		"newer version": func(m *trashManifest) { m.Version = trashManifestVersion + 1 },
		"dotdot":        func(m *trashManifest) { m.Studios[0].Files = []string{"../../outside.json"} },
		"absolute":      func(m *trashManifest) { m.Studios[0].Files = []string{outside} },
		"export":        func(m *trashManifest) { m.Studios[0].Exports = []string{"../x.csv"} },
		"database":      func(m *trashManifest) { m.Database = "../fss.db" },
	} {
		var m trashManifest
		if err := json.Unmarshal(orig, &m); err != nil {
			t.Fatal(err)
		}
		edit(&m)
		if err := writeManifest(filepath.Join(root, trashName), m); err != nil {
			t.Fatal(err)
		}
		var ce *codedError
		_, err := doRestore(t, forgetOpts{db: &path})
		if !errors.As(err, &ce) || ce.code != codeInvalidArgs {
			t.Errorf("%s: err = %v", name, err)
		}
		if snapshot(t, path, targetURL) != absent || runCount(t, path, targetURL) != 0 {
			t.Errorf("%s: restore wrote something", name)
		}
	}
}

// Restore takes the studio's lock before it looks at or writes anything, and
// holds it throughout.
func TestForgetRestoreWaitsForTheStudioLock(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	forgetApply(t, path, targetURL)
	other, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	held, err := other.Lock(store.KeyFor(targetURL))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := doRestore(t, forgetOpts{db: &path})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("restore finished while the studio was locked: %v", err)
	case <-time.After(400 * time.Millisecond):
	}
	if fp, err := other.Footprint(store.KeyFor(targetURL)); err != nil || fp.Present() {
		t.Fatalf("restore wrote under a held lock: %+v %v", fp, err)
	}
	_ = held.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("restore did not finish after the lock was released")
	}
}

func TestForgetBareDBFlagWithAPathIsRefused(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "other.db")
	seedForgetDB(t, path)
	before := snapshot(t, path, targetURL)
	for _, args := range [][]string{
		{"forget", "--db", path, targetURL, "--apply"},
		{"forget", "--db", path, "--all", "--apply", "--yes"},
		// Not a URL, and not an existing path either.
		{"forget", "--db", "mylib", "https://target.example.com/zzforget", "--apply"},
		{"forget", "--db", "data/lib", "--apply", "https://target.example.com/zzforget"},
	} {
		for _, mode := range []string{"text", "json"} {
			a := args
			if mode == "json" {
				a = append(append([]string(nil), args...), "--format", "json")
			}
			out, err := runGolden(t, a...)
			var ce *codedError
			want := "--db=" + path
			if a[2] != path {
				want = "--db=" + a[2]
			}
			if !errors.As(err, &ce) || ce.code != codeInvalidArgs || !strings.Contains(err.Error(), want) {
				t.Errorf("%v: err = %v", a, err)
			}
			if mode == "json" && !strings.Contains(out, `"ok":false`) {
				t.Errorf("%v: json = %s", a, out)
			}
		}
	}
	if snapshot(t, path, targetURL) != before {
		t.Error("the refused command changed the database")
	}
	// A trash folder name after --restore is not mistaken for a path.
	if _, err := runGolden(t, "forget", "--db", "--restore", "20260102T030405Z"); err == nil || strings.Contains(err.Error(), "database path") {
		t.Errorf("--restore NAME with a bare --db: %v", err)
	}
	// A bare --db with a URL is still fine, and so is --db=PATH.
	if _, err := runGolden(t, "forget", "--db="+path, targetURL); err != nil {
		t.Errorf("--db=PATH: %v", err)
	}
}

func TestForgetAllReclaimsSpace(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	var bulk []models.Scene
	for i := 0; i < 1500; i++ {
		bulk = append(bulk, models.Scene{ID: fmt.Sprintf("b%d", i), SiteID: "bulk",
			Title: "Bulk", URL: fmt.Sprintf("https://bulk.example.com/%d", i), Description: strings.Repeat("filler ", 300), ScrapedAt: forgetClock})
	}
	if err := db.Save(store.KeyFor("https://bulk.example.com"), bulk); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	res, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, all: true, apply: true, yes: true})
	if err != nil {
		t.Fatal(err)
	}
	d := res.Database
	if d == nil || !d.Reclaimed || d.BytesAfter <= 0 || d.BytesAfter >= d.Bytes/4 {
		t.Fatalf("database = %+v", d)
	}
	var sb strings.Builder
	renderForget(&sb, res)
	if !strings.Contains(sb.String(), "Space reclaimed") {
		t.Errorf("text output:\n%s", sb.String())
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Size() >= d.Bytes/4 {
		t.Errorf("the file is still %d bytes (was %d): %v", fi.Size(), d.Bytes, err)
	}
}

func TestForgetAllVacuumFailureIsOnlyAWarning(t *testing.T) {
	forgetEnv(t)
	oldVac := forgetVacuum
	t.Cleanup(func() { forgetVacuum = oldVac })
	forgetVacuum = func(context.Context, *store.SQLite) error { return errors.New("database is locked") }
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	res, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, all: true, apply: true, yes: true})
	if err != nil {
		t.Fatalf("a failed vacuum failed the forget: %v", err)
	}
	if res.Database.Reclaimed || res.Database.ReclaimError == "" || res.Totals.Studios != 2 {
		t.Errorf("result = %+v", res)
	}
	var sb strings.Builder
	renderForget(&sb, res)
	if !strings.Contains(sb.String(), "warning: the forget is done") {
		t.Errorf("text output:\n%s", sb.String())
	}
	if left := markerRows(t, path); len(left) != 0 {
		t.Errorf("rows remain: %v", left)
	}
}

func TestForgetVacuumOnlyAfterACleanAll(t *testing.T) {
	forgetEnv(t)
	calls := 0
	oldVac := forgetVacuum
	t.Cleanup(func() { forgetVacuum = oldVac })
	forgetVacuum = func(context.Context, *store.SQLite) error { calls++; return nil }
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	// Not --all.
	forgetApply(t, path, targetURL)
	// --all, interrupted after the first delete.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	forgetTestHook = func(n int) {
		if n == 0 {
			cancel()
		}
	}
	_, err := forgetCore(ctx, nil, forgetOpts{db: &path, all: true, apply: true, yes: true})
	forgetTestHook = nil
	if exitCodeOf(err) != ExitInterrupted || calls != 0 {
		t.Errorf("vacuumed after a failed forget: err=%v calls=%d", err, calls)
	}
}

func TestBavailBytes(t *testing.T) {
	if got, ok := bavailBytes(-5, 4096); !ok || got != 0 {
		t.Errorf("negative Bavail = %d, %v; want 0", got, ok)
	}
	if got, _ := bavailBytes(10, 4096); got != 40960 {
		t.Errorf("got %d", got)
	}
}

// A no-studioUrl file sitting at the canonical name of a studio that exists
// only as run history is trashed and removed with it, so it is not "left alone".
func TestForgetFlatAllReportsOnlyWhatIsReallyLeft(t *testing.T) {
	forgetEnv(t)
	dir, flat := flatStore(t)
	runsOnly := store.KeyFor(keeperURL)
	if err := flat.RecordRun(runsOnly, store.RunRecord{Mode: "full", StartedAt: forgetClock, Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	owned := filepath.Join(dir, output.Slugify(runsOnly.String())+".json")
	other := filepath.Join(dir, "other.json")
	for _, p := range []string{owned, other} {
		if err := os.WriteFile(p, []byte(`{"schemaVersion":1,"scenes":[]}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	res, err := forgetCore(context.Background(), nil, forgetOpts{db: noDB(), outDir: dir, all: true, apply: true, yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Skipped, []string{other}) {
		t.Errorf("skipped = %v, want only %s", res.Skipped, other)
	}
	if _, err := os.Stat(owned); !os.IsNotExist(err) {
		t.Error("the file at the studio's own name survived")
	}
}
