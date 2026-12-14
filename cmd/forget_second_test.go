package cmd

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/output"
)

func footprintOf(t *testing.T, path, url string) store.Footprint {
	t.Helper()
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	fp, err := db.Footprint(store.KeyFor(url))
	if err != nil {
		t.Fatal(err)
	}
	return fp
}

func trashStudioJSON(root, url string) string {
	return filepath.Join(root, trashName, trashStudiosDir, output.Slugify(url)+".json")
}

// restoredContent is a studio's scenes and studios row, without its runs.
func restoredContent(t *testing.T, path, url string) string {
	t.Helper()
	var v struct {
		Scenes []models.Scene
		Studio *models.Studio
	}
	if err := json.Unmarshal([]byte(snapshot(t, path, url)), &v); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func forgottenRecord(t *testing.T, path, url string) (store.ForgottenRecord, bool) {
	t.Helper()
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	m, err := db.Forgotten()
	if err != nil {
		t.Fatal(err)
	}
	rec, ok := m[url]
	return rec, ok
}

// A restore that fails part-way writes nothing, keeps the forgotten record,
// reports no counts, and the retry restores the studio as it was.
func TestForgetRestoreFailureDoesNotStrandTheStudio(t *testing.T) {
	root := forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	want := restoredContent(t, path, targetURL)
	forgetApply(t, path, targetURL)
	rec, _ := forgottenRecord(t, path, targetURL)
	// A run recorded since the forget is not the restore's to remove.
	db, _ := store.NewSQLite(path)
	later := forgetClock.Add(48 * time.Hour)
	if err := db.RecordRun(store.KeyFor(targetURL), store.RunRecord{Mode: "full", StartedAt: later, Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	jf := trashStudioJSON(root, targetURL)
	good, err := os.ReadFile(jf)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jf, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := doRestore(t, forgetOpts{db: &path})
	if r := res.Restore.Studios[0]; err == nil || r.Status != forgetFailed || r.Scenes != 0 || r.Runs != 0 {
		t.Fatalf("restore of a broken file: %+v, %v", res.Restore.Studios, err)
	}
	if fp := footprintOf(t, path, targetURL); fp.Studio != nil || fp.Scenes != 0 || fp.Runs != 1 {
		t.Fatalf("the failed restore left %+v", fp)
	}
	if got, ok := forgottenRecord(t, path, targetURL); !ok || !reflect.DeepEqual(got, rec) {
		t.Errorf("forgotten record after the failure: %+v, want %+v", got, rec)
	}
	if _, err := os.Stat(filepath.Join(root, trashName, trashRestoringName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a database restore wrote %s: %v", trashRestoringName, err)
	}

	if err := os.WriteFile(jf, good, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = doRestore(t, forgetOpts{db: &path})
	if err != nil || res.Restore.Studios[0].Status != forgetRestored {
		t.Fatalf("retry: %+v, %v", res.Restore.Studios, err)
	}
	if fp := footprintOf(t, path, targetURL); fp.Runs != 2 {
		t.Errorf("after the retry: %+v", fp)
	}
	if got := restoredContent(t, path, targetURL); got != want {
		t.Errorf("restored:\n%s\nwant\n%s", got, want)
	}
}

func killRestore(t *testing.T, o forgetOpts) { killRestoreAt(t, o, "", nil) }

// killRestoreAt panics out of a restore at point, or at its first point when
// point is empty, as a kill would stop it; at runs just before.
func killRestoreAt(t *testing.T, o forgetOpts, point string, at func()) {
	t.Helper()
	reached := false
	restoreTestHook = func(p, _ string) {
		if point == "" || p == point {
			reached = true
			if at != nil {
				at()
			}
			panic("killed")
		}
	}
	defer func() { restoreTestHook = nil }()
	func() {
		defer func() { _ = recover() }()
		_, _ = doRestore(t, o)
	}()
	if !reached {
		t.Fatalf("the restore never reached %q", point)
	}
}

// A restore killed at any point leaves nothing of the studio in the database,
// so the next restore finds it absent and restores it whole.
func TestForgetRestoreKilledLeavesNothing(t *testing.T) {
	for _, point := range []string{"studio", "import", "runs"} {
		t.Run(point, func(t *testing.T) {
			root := forgetEnv(t)
			path := filepath.Join(t.TempDir(), "fss.db")
			seedForgetDB(t, path)
			want := snapshot(t, path, targetURL)
			forgetApply(t, path, targetURL)
			rec, _ := forgottenRecord(t, path, targetURL)
			forgetNow = func() time.Time { return restoreClock }
			var during map[string]int
			killRestoreAt(t, forgetOpts{db: &path}, point, func() { during = markerRows(t, path) })
			if len(during) != 0 {
				t.Errorf("another connection saw %v before the kill", during)
			}
			if got := markerRows(t, path); len(got) != 0 {
				t.Fatalf("the kill left %v", got)
			}
			if got, ok := forgottenRecord(t, path, targetURL); !ok || !reflect.DeepEqual(got, rec) {
				t.Errorf("forgotten record after the kill: %+v, want %+v", got, rec)
			}
			if _, err := os.Stat(filepath.Join(root, trashName, trashRestoringName)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a database restore wrote %s: %v", trashRestoringName, err)
			}
			dry, err := forgetCore(context.Background(), nil, forgetOpts{restore: true, db: &path})
			if err != nil || dry.Restore.Studios[0].Status != forgetWouldRestore {
				t.Errorf("dry run: %+v, %v", dry.Restore.Studios, err)
			}
			res, err := doRestore(t, forgetOpts{db: &path})
			if err != nil || res.Restore.Studios[0].Status != forgetRestored {
				t.Fatalf("%+v, %v", res.Restore.Studios, err)
			}
			if got := snapshot(t, path, targetURL); got != want {
				t.Errorf("restored:\n%s\nwant\n%s", got, want)
			}
			if _, ok := forgottenRecord(t, path, targetURL); ok {
				t.Error("the forgotten record outlived the restore")
			}
		})
	}
}

// A studio scraped after the killed restore is present, not redone.
func TestForgetRestoreKilledThenScrapedIsNotRolledBack(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	forgetApply(t, path, targetURL)
	killRestore(t, forgetOpts{db: &path})
	rescrape(t, path)
	before := snapshot(t, path, targetURL)
	res, err := doRestore(t, forgetOpts{db: &path})
	if err != nil {
		t.Fatal(err)
	}
	if r := res.Restore.Studios[0]; r.Status != forgetSkipped || !strings.Contains(r.Reason, "already in the store") {
		t.Errorf("%+v", r)
	}
	if snapshot(t, path, targetURL) != before {
		t.Error("the studio changed")
	}
}

func TestForgetFlatRestoreFailureAndKill(t *testing.T) {
	forgetEnv(t)
	dir, flat := flatStore(t)
	key := store.KeyFor(targetURL)
	if err := flat.Save(key, targetScenes()); err != nil {
		t.Fatal(err)
	}
	if err := flat.RecordRun(key, store.RunRecord{Mode: "full", StartedAt: forgetClock, Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	o := forgetOpts{urls: []string{targetURL}, db: noDB(), outDir: dir, apply: true}
	if _, err := forgetCore(context.Background(), nil, o); err != nil {
		t.Fatal(err)
	}
	want := readFiles(t, dir)
	if len(want) != 0 {
		t.Fatalf("files left: %v", want)
	}

	// The run log cannot be merged into: the files that went back are removed.
	logPath := filepath.Join(dir, store.RunLogName)
	_ = os.Remove(logPath)
	if err := os.Mkdir(logPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir}); err == nil {
		t.Fatal("restore into an unwritable run log succeeded")
	}
	if got := readFiles(t, dir); len(got) != 0 {
		t.Errorf("a failed restore left %v", got)
	}
	if err := os.Remove(logPath); err != nil {
		t.Fatal(err)
	}

	// Killed after the files went back: redone.
	killRestore(t, forgetOpts{db: noDB(), outDir: dir})
	if len(readFiles(t, dir)) == 0 {
		t.Fatal("the kill left no files")
	}
	res, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir})
	if err != nil || res.Restore.Studios[0].Status != forgetRestored || res.Restore.Studios[0].Runs != 1 {
		t.Fatalf("%+v, %v", res.Restore.Studios, err)
	}

	// Killed, then the file was rewritten by a scrape: left alone.
	forgetApplyFlat(t, dir)
	killRestore(t, forgetOpts{db: noDB(), outDir: dir})
	canonical := filepath.Join(dir, store.Slugify(targetURL)+".json")
	if err := os.WriteFile(canonical, []byte(`{"studioUrl":"`+targetURL+`","scenes":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = doRestore(t, forgetOpts{db: noDB(), outDir: dir})
	if err != nil || res.Restore.Studios[0].Status != forgetSkipped {
		t.Errorf("%+v, %v", res.Restore.Studios, err)
	}
}

func forgetApplyFlat(t *testing.T, dir string) {
	t.Helper()
	o := forgetOpts{urls: []string{targetURL}, db: noDB(), outDir: dir, apply: true}
	forgetNow = func() time.Time { return forgetClock.Add(time.Hour) }
	if _, err := forgetCore(context.Background(), nil, o); err != nil {
		t.Fatal(err)
	}
}

// The merge command the skip message gives for an --all trash works as printed.
func TestForgetRestoreAllTrashMergeHintWorks(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	want := snapshot(t, path, targetURL)
	if _, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, all: true, apply: true, yes: true}); err != nil {
		t.Fatal(err)
	}
	// The studio is back by other means, so restore skips it.
	db, _ := store.NewSQLite(path)
	if err := db.Save(store.KeyFor(targetURL), []models.Scene{{ID: "new", SiteID: forgetMarker, Title: "New", URL: "u", ScrapedAt: forgetClock}}); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	res, err := doRestore(t, forgetOpts{db: &path})
	if err != nil {
		t.Fatal(err)
	}
	var reason string
	for _, r := range res.Restore.Studios {
		if r.URL == targetURL {
			reason = r.Reason
		}
	}
	_, cmdline, ok := strings.Cut(reason, "run: ")
	if !ok {
		t.Fatalf("no command in %q", reason)
	}
	merge := t.TempDir()
	for _, part := range strings.Split(cmdline, " && ") {
		args := strings.Fields(part)
		if args[0] != "fss" {
			t.Fatalf("command %q", part)
		}
		for i, a := range args {
			args[i] = strings.ReplaceAll(a, restoreMergeDir, merge)
		}
		if _, err := runGolden(t, args[1:]...); err != nil {
			t.Fatalf("%s: %v", part, err)
		}
	}
	db, _ = store.NewSQLite(path)
	defer func() { _ = db.Close() }()
	scenes, err := db.Load(store.KeyFor(targetURL))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	soft, prices := 0, 0
	for _, sc := range scenes {
		ids = append(ids, sc.ID)
		if sc.DeletedAt != nil {
			soft++
		}
		prices += len(sc.PriceHistory)
	}
	if len(scenes) != 3 || soft != 1 || prices != 2 {
		t.Errorf("merged scenes %v (soft-deleted %d, snapshots %d); before the forget:\n%s", ids, soft, prices, want)
	}
}

func TestForgetAllDryRunRestoreShowsTheRuns(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	if _, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, all: true, apply: true, yes: true}); err != nil {
		t.Fatal(err)
	}
	dry, err := forgetCore(context.Background(), nil, forgetOpts{restore: true, db: &path})
	if err != nil {
		t.Fatal(err)
	}
	applied, err := doRestore(t, forgetOpts{db: &path})
	if err != nil {
		t.Fatal(err)
	}
	if len(dry.Restore.Studios) != 2 {
		t.Fatalf("%+v", dry.Restore.Studios)
	}
	for i, d := range dry.Restore.Studios {
		if d.Runs != 1 || applied.Restore.Studios[i].Runs != d.Runs {
			t.Errorf("dry run %+v, apply %+v", d, applied.Restore.Studios[i])
		}
	}
}

// With a reader holding the database, the checkpoint after the vacuum reports
// busy at once; the output must not claim reclaimed space.
func TestForgetAllBusyCheckpointIsAWarning(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	rd, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rd.Close() }()
	tx, err := rd.Begin()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM scenes`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	res, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, all: true, apply: true, yes: true})
	_ = tx.Rollback()
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("the forget waited %v for the reader", d)
	}
	if d := res.Database; d.Reclaimed || d.ReclaimError == "" {
		t.Errorf("database = %+v", d)
	}
	var sb strings.Builder
	renderForget(&sb, res)
	if strings.Contains(sb.String(), "Space reclaimed") || !strings.Contains(sb.String(), "could not be shrunk") {
		t.Errorf("text output:\n%s", sb.String())
	}
}

func TestReclaimNeverReportsALargerFileAsSmaller(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	if err := os.WriteFile(path, make([]byte, 5000), 0o600); err != nil {
		t.Fatal(err)
	}
	old := forgetVacuum
	t.Cleanup(func() { forgetVacuum = old })
	forgetVacuum = func(context.Context, *store.SQLite) error { return nil }
	s := &forgetSession{ref: forgetStoreRef{Kind: "sqlite", Path: path}}
	res := forgetResult{Database: &forgetDatabase{Path: path, Bytes: 1000}}
	s.reclaim(context.Background(), &res)
	if res.Database.Reclaimed || !strings.Contains(res.Database.ReclaimError, "not smaller") {
		t.Errorf("database = %+v", res.Database)
	}
}

// A studio whose delete began (start line) but never finished (no done line)
// may have been deleted by nobody; restore leaves it alone.
func TestForgetRestoreSkipsAStudioMarkedButNeverDeleted(t *testing.T) {
	root := forgetEnv(t)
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
	dirA := filepath.Join(root, trashName)
	log, _ := os.ReadFile(filepath.Join(dirA, trashRemovedName))
	if !strings.Contains(string(log), removedDonePrefix+targetURL) {
		t.Fatalf("no done line for the studio that was deleted: %q", log)
	}
	// The kill landed after the start line for keeper, before its delete.
	if err := markRemoving(dirA, keeperURL); err != nil {
		t.Fatal(err)
	}
	// keeper gains data, then a later run forgets it.
	db, _ := store.NewSQLite(path)
	if err := db.RecordRun(store.KeyFor(keeperURL), store.RunRecord{Mode: "full", StartedAt: forgetClock.Add(99), Status: "later"}); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	forgetNow = func() time.Time { return forgetClock.Add(time.Hour) }
	forgetApply(t, path, keeperURL)
	res, err := doRestore(t, forgetOpts{db: &path, restoreName: trashName})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]restoredStudio{}
	for _, r := range res.Restore.Studios {
		got[r.URL] = r
	}
	if got[targetURL].Status != forgetRestored {
		t.Errorf("the studio the kill did delete: %+v", got[targetURL])
	}
	if r := got[keeperURL]; r.Status != forgetSkipped || !strings.Contains(r.Reason, "not sure it was removed") || !strings.Contains(r.Reason, "fss import") {
		t.Errorf("the studio marked but never deleted: %+v", r)
	}
	if fp := footprintOf(t, path, keeperURL); fp.Scenes != 0 || fp.Studio != nil {
		t.Errorf("keeper was restored from the older trash: %+v", fp)
	}
}

func TestForgetBareDBWithAURLUsesTheDefaultDatabase(t *testing.T) {
	forgetEnv(t)
	def := config.DefaultDBPath()
	seedForgetDB(t, def)
	t.Cleanup(func() { _ = os.Remove(def); _ = os.Remove(def + "-wal"); _ = os.Remove(def + "-shm") })
	out, err := runGolden(t, "forget", "--db", targetURL)
	if err != nil || !strings.Contains(out, "Would forget 1 studio") {
		t.Errorf("bare --db with a URL: %v\n%s", err, out)
	}
}

// Every directory the trash root needed is synced into its parent once, up
// to the first that existed.
func TestForgetSyncsEveryNewDirectoryOfTheTrashRoot(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "a", "b", "forgotten")
	var synced []string
	old := forgetSyncDir
	t.Cleanup(func() { forgetSyncDir = old })
	forgetSyncDir = func(d string) { synced = append(synced, d) }
	for i := 0; i < 2; i++ {
		if _, err := makeTrashDir(root, forgetClock); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{filepath.Join(parent, "a", "b"), filepath.Join(parent, "a"), parent}
	if !reflect.DeepEqual(synced, want) {
		t.Errorf("synced %v, want %v", synced, want)
	}
}

func TestForgetTrashesAndRestoresTheRunAck(t *testing.T) {
	forgetEnv(t)
	ack := store.RunAck{Through: forgetClock, At: forgetClock.Add(time.Hour), Flags: []string{"fill rate dropped"}}
	key := store.KeyFor(targetURL)

	t.Run("sqlite", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fss.db")
		seedForgetDB(t, path)
		db, _ := store.NewSQLite(path)
		if err := db.AckRuns(key, ack); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
		forgetApply(t, path, targetURL)
		db, _ = store.NewSQLite(path)
		if acks, _ := db.RunAcks(); len(acks) != 0 {
			t.Errorf("the ack outlived the forget: %+v", acks)
		}
		_ = db.Close()
		if _, err := doRestore(t, forgetOpts{db: &path}); err != nil {
			t.Fatal(err)
		}
		db, _ = store.NewSQLite(path)
		defer func() { _ = db.Close() }()
		acks, _ := db.RunAcks()
		if len(acks) != 1 || acks[0].StudioURL != targetURL || len(acks[0].Flags) != 1 || !acks[0].Through.Equal(ack.Through) {
			t.Errorf("acks after restore: %+v", acks)
		}
	})

	t.Run("sqlite all", func(t *testing.T) {
		_ = os.RemoveAll(forgetTrashRoot())
		path := filepath.Join(t.TempDir(), "fss.db")
		seedForgetDB(t, path)
		db, _ := store.NewSQLite(path)
		if err := db.AckRuns(key, ack); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
		if _, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, all: true, apply: true, yes: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := doRestore(t, forgetOpts{db: &path}); err != nil {
			t.Fatal(err)
		}
		db, _ = store.NewSQLite(path)
		defer func() { _ = db.Close() }()
		if acks, _ := db.RunAcks(); len(acks) != 1 || acks[0].StudioURL != targetURL {
			t.Errorf("acks after restore: %+v", acks)
		}
	})

	t.Run("an ack made since is kept", func(t *testing.T) {
		_ = os.RemoveAll(forgetTrashRoot())
		path := filepath.Join(t.TempDir(), "fss.db")
		seedForgetDB(t, path)
		db, _ := store.NewSQLite(path)
		_ = db.AckRuns(key, ack)
		_ = db.Close()
		forgetApply(t, path, targetURL)
		db, _ = store.NewSQLite(path)
		newer := store.RunAck{Through: forgetClock.Add(24 * time.Hour), At: forgetClock.Add(25 * time.Hour), Flags: []string{"newer"}}
		_ = db.AckRuns(key, newer)
		_ = db.Close()
		if _, err := doRestore(t, forgetOpts{db: &path}); err != nil {
			t.Fatal(err)
		}
		db, _ = store.NewSQLite(path)
		defer func() { _ = db.Close() }()
		if acks, _ := db.RunAcks(); len(acks) != 1 || acks[0].Flags[0] != "newer" {
			t.Errorf("acks after restore: %+v", acks)
		}
	})

	t.Run("flat", func(t *testing.T) {
		_ = os.RemoveAll(forgetTrashRoot())
		dir, flat := flatStore(t)
		if err := flat.Save(key, targetScenes()); err != nil {
			t.Fatal(err)
		}
		if err := flat.AckRuns(key, ack); err != nil {
			t.Fatal(err)
		}
		o := forgetOpts{urls: []string{targetURL}, db: noDB(), outDir: dir, apply: true}
		if _, err := forgetCore(context.Background(), nil, o); err != nil {
			t.Fatal(err)
		}
		if acks, _ := store.NewFlat(dir, nil).RunAcks(); len(acks) != 0 {
			t.Errorf("the ack outlived the forget: %+v", acks)
		}
		if _, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir}); err != nil {
			t.Fatal(err)
		}
		if acks, _ := store.NewFlat(dir, nil).RunAcks(); len(acks) != 1 || acks[0].StudioURL != targetURL {
			t.Errorf("acks after restore: %+v", acks)
		}
	})
}

// A forget that finds no acknowledgement table or file creates neither.
func TestForgetDoesNotCreateAckStorage(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	forgetApply(t, path, targetURL)
	db, _ := store.NewSQLite(path)
	defer func() { _ = db.Close() }()
	if _, err := db.RunAcks(); err != nil {
		t.Fatal(err)
	}
	var n int
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if err := raw.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'run_acks'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("run_acks exists after a forget that had none: %d, %v", n, err)
	}

	dir, flat := flatStore(t)
	if err := flat.Save(store.KeyFor(targetURL), targetScenes()); err != nil {
		t.Fatal(err)
	}
	o := forgetOpts{urls: []string{targetURL}, db: noDB(), outDir: dir, apply: true}
	if _, err := forgetCore(context.Background(), nil, o); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{store.RunAckName, store.RunAckName + ".lock"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s exists: %v", name, err)
		}
	}
}

// Restoring from an --all trash only reads the database copy: its bytes are
// unchanged and no lock or sidecar file appears beside it that was not already there.
func TestForgetRestoreLeavesTheDatabaseCopyUntouched(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	res, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, all: true, apply: true, yes: true})
	if err != nil {
		t.Fatal(err)
	}
	cp := res.Database.Copy
	if entries, err := os.ReadDir(filepath.Dir(cp)); err != nil {
		t.Fatal(err)
	} else {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".lock") || strings.HasSuffix(e.Name(), "-wal") || strings.HasSuffix(e.Name(), "-shm") {
				t.Errorf("trash holds %s", e.Name())
			}
		}
	}
	before, err := os.ReadFile(cp)
	if err != nil {
		t.Fatal(err)
	}
	names := func() string {
		entries, _ := os.ReadDir(filepath.Dir(cp))
		var s []string
		for _, e := range entries {
			s = append(s, e.Name())
		}
		return strings.Join(s, ",")
	}
	listBefore := names()
	if _, err := doRestore(t, forgetOpts{db: &path, apply: true}); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(cp)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("restore modified the database copy")
	}
	if listAfter := names(); listAfter != listBefore {
		t.Errorf("trash directory changed from %s to %s", listBefore, listAfter)
	}
}

// A trash written before a schema change must still restore, and its copy must
// stay as it was.
func TestForgetRestoreReadsAnOlderDatabaseCopy(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	res, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, all: true, apply: true, yes: true})
	if err != nil {
		t.Fatal(err)
	}
	cp := res.Database.Copy
	raw, err := sql.Open("sqlite", cp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`UPDATE schema_version SET version = version - 1`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.OpenSQLiteImmutable(cp); !errors.Is(err, store.ErrSchemaOlder) {
		t.Fatalf("copy should read as older, got %v", err)
	}
	before, err := os.ReadFile(cp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := doRestore(t, forgetOpts{db: &path, apply: true}); err != nil {
		t.Fatalf("restore from an older copy: %v", err)
	}
	after, err := os.ReadFile(cp)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("restore modified the older database copy")
	}
}
