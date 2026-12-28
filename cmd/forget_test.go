package cmd

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/output"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	forgetMarker = "zzforget"
	targetURL    = "https://target.example.com/zzforget"
	keeperURL    = "https://keeper.example.com/studio"
)

var forgetClock = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// forgetEnv points the trash at a fresh directory and fixes the clock.
func forgetEnv(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "forgotten")
	oldRoot, oldNow, oldHook := forgetTrashRoot, forgetNow, forgetTestHook
	forgetTrashRoot = func() string { return root }
	forgetNow = func() time.Time { return forgetClock }
	t.Cleanup(func() { forgetTrashRoot, forgetNow, forgetTestHook = oldRoot, oldNow, oldHook })
	return root
}

func withPrices(sc models.Scene, amounts ...float64) models.Scene {
	for i, a := range amounts {
		sc.AddPrice(models.PriceSnapshot{Date: forgetClock.AddDate(0, 0, -10+i), Regular: a, Currency: "USD"})
	}
	return sc
}

func targetScenes() []models.Scene {
	scraped := forgetClock.AddDate(0, 0, -1)
	first := forgetClock.AddDate(-1, 0, 0)
	deleted := forgetClock.AddDate(0, 0, -2)
	return []models.Scene{
		withPrices(models.Scene{
			ID: forgetMarker + "-1", SiteID: forgetMarker, Title: "Marker one", URL: "https://target.example.com/v/1",
			Studio: "Zzforget Films", Performers: []string{forgetMarker + " Alice", "Shared Bob"},
			Tags: []string{forgetMarker + "-tag", "shared"}, Categories: []string{forgetMarker + "-cat"},
			ExternalIDs: map[string]string{"stashdb": forgetMarker + "-ext"},
			ScrapedAt:   scraped, FirstSeenAt: first,
		}, 9.99, 4.99),
		{
			ID: forgetMarker + "-2", SiteID: forgetMarker, Title: "Marker two", URL: "https://target.example.com/v/2",
			ScrapedAt: scraped, FirstSeenAt: first, DeletedAt: &deleted,
		},
	}
}

func keeperScenes() []models.Scene {
	return []models.Scene{withPrices(models.Scene{
		ID: "k1", SiteID: "keeper", Title: "Keeper", URL: "https://keeper.example.com/v/1",
		Performers: []string{"Shared Bob"}, Tags: []string{"shared"}, ScrapedAt: forgetClock,
	}, 3)}
}

func seedForgetDB(t *testing.T, path string) {
	t.Helper()
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	last := forgetClock.AddDate(0, 0, -1)
	for _, s := range []struct {
		url    string
		scenes []models.Scene
		studio models.Studio
	}{
		{targetURL, targetScenes(), models.Studio{SiteID: forgetMarker, Name: "Zzforget Studio", AddedAt: forgetClock.AddDate(-1, 0, -3), LastScrapedAt: &last}},
		{keeperURL, keeperScenes(), models.Studio{SiteID: "keeper", Name: "Keeper", AddedAt: forgetClock}},
	} {
		key := store.KeyFor(s.url)
		if err := db.Save(key, s.scenes); err != nil {
			t.Fatal(err)
		}
		if err := db.UpsertStudio(key, s.studio); err != nil {
			t.Fatal(err)
		}
		if err := db.RecordRun(key, store.RunRecord{SiteID: s.studio.SiteID, Mode: "full", StartedAt: forgetClock, Status: "ok", Fresh: 1}); err != nil {
			t.Fatal(err)
		}
	}
}

func dbOpts(path string, urls ...string) forgetOpts {
	return forgetOpts{urls: urls, db: &path}
}

// snapshot is everything a store holds for one studio, as JSON.
func snapshot(t *testing.T, path, url string) string {
	t.Helper()
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	key := store.KeyFor(url)
	scenes, err := db.Load(key)
	if err != nil {
		t.Fatal(err)
	}
	fp, err := db.Footprint(key)
	if err != nil {
		t.Fatal(err)
	}
	runs, err := db.Runs()
	if err != nil {
		t.Fatal(err)
	}
	var mine []store.RunRecord
	for _, r := range runs {
		if r.StudioURL == key.String() {
			mine = append(mine, r)
		}
	}
	b, err := json.MarshalIndent(struct {
		Scenes []models.Scene
		Studio *models.Studio
		Runs   []store.RunRecord
	}{scenes, fp.Studio, mine}, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// markerRows counts, in every table the database has, rows with any column
// mentioning the marker, so a table added later is covered without edits,
// except the forgotten-studios record.
func markerRows(t *testing.T, path string) map[string]int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	_ = rows.Close()
	if len(tables) < 12 {
		t.Fatalf("only %d tables: %v", len(tables), tables)
	}
	out := map[string]int{}
	for _, table := range tables {
		// The doctor note naming the forgotten studio is meant to stay.
		if table == store.ForgottenTable {
			continue
		}
		crows, err := db.Query(fmt.Sprintf(`SELECT name FROM pragma_table_info(%q)`, table))
		if err != nil {
			t.Fatal(err)
		}
		var conds []string
		for crows.Next() {
			var c string
			if err := crows.Scan(&c); err != nil {
				t.Fatal(err)
			}
			conds = append(conds, fmt.Sprintf(`CAST(%q AS TEXT) LIKE '%%%s%%'`, c, forgetMarker))
		}
		_ = crows.Close()
		var n int
		if err := db.QueryRow(fmt.Sprintf(`SELECT COUNT(*) FROM %q WHERE %s`, table, strings.Join(conds, " OR "))).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			out[table] = n
		}
	}
	return out
}

func TestForgetSQLiteLeavesNothingBehind(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	before := markerRows(t, path)
	for _, table := range []string{"scenes", "studios", "price_history", "scene_performers", "scene_tags",
		"scene_categories", "scene_external_ids", "scrape_runs", "performers", "tags", "categories"} {
		if before[table] == 0 {
			t.Fatalf("the fixture puts nothing in %s, so the test would prove nothing: %v", table, before)
		}
	}
	keeper := snapshot(t, path, keeperURL)

	o := dbOpts(path, "http://TARGET.example.com/zzforget/")
	o.apply = true
	res, err := forgetCore(context.Background(), nil, o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Studios[0].Status != forgetRemoved || res.Studios[0].Scenes != 2 || res.Studios[0].SoftDeleted != 1 || res.Studios[0].PriceSnapshots != 2 || res.Studios[0].Runs != 1 {
		t.Errorf("studio = %+v", res.Studios[0])
	}
	if left := markerRows(t, path); len(left) != 0 {
		t.Errorf("rows mentioning the studio remain: %v", left)
	}
	if got := snapshot(t, path, keeperURL); got != keeper {
		t.Errorf("keeper changed:\n%s\nwant\n%s", got, keeper)
	}
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if un, err := db.UnreferencedVocabulary(); err != nil || un["performers"]+un["tags"]+un["categories"] != 0 {
		t.Errorf("unreferenced vocabulary after forget = %v, %v", un, err)
	}
	if res.Pruned["performers"] != 1 || res.Pruned["tags"] != 1 || res.Pruned["categories"] != 1 {
		t.Errorf("pruned = %v", res.Pruned)
	}
}

func TestForgetRestoreRoundTripSQLite(t *testing.T) {
	root := forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	before := snapshot(t, path, targetURL)
	exportBefore := exportJSON(t, path, targetURL)

	o := dbOpts(path, targetURL)
	o.apply = true
	if _, err := forgetCore(context.Background(), nil, o); err != nil {
		t.Fatal(err)
	}
	trash := filepath.Join(root, "20260102T030405Z")
	sf, err := readStudioFile(filepath.Join(trash, "studios", output.Slugify(targetURL)+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if !sf.ScrapedAt.Equal(forgetClock.AddDate(0, 0, -1)) || len(sf.Scenes) != 2 {
		t.Errorf("trash file: scrapedAt %v, %d scenes", sf.ScrapedAt, len(sf.Scenes))
	}

	// The studio is back after the first restore; the second finds it present
	// and leaves it alone.
	for i, want := range []string{forgetRestored, forgetSkipped} {
		r := forgetOpts{restore: true, apply: true, db: &path}
		res, err := forgetCore(context.Background(), nil, r)
		if err != nil {
			t.Fatal(err)
		}
		got := res.Restore.Studios
		if len(got) != 1 || got[0].Status != want || (want == forgetRestored && got[0].Scenes != 2) {
			t.Errorf("restore %d: %+v", i, got)
		}
		if got := snapshot(t, path, targetURL); got != before {
			t.Errorf("restore %d is not exact:\n%s\nwant\n%s", i, got, before)
		}
		if got := exportJSON(t, path, targetURL); got != exportBefore {
			t.Errorf("restore %d: export differs:\n%s\nwant\n%s", i, got, exportBefore)
		}
	}
}

var reScrapedAtLine = regexp.MustCompile(`(?m)^  "scrapedAt": ".*",$`)

// exportJSON is fss export's file for the studio, its own timestamp masked.
func exportJSON(t *testing.T, path, url string) string {
	t.Helper()
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	out := filepath.Join(t.TempDir(), "x.json")
	if err := db.Export("json", out, store.KeyFor(url)); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return reScrapedAtLine.ReplaceAllString(string(b), `  "scrapedAt": "<TS>",`)
}

func TestForgetTwiceIsNotInTheLibrary(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	o := dbOpts(path, targetURL)
	o.apply = true
	if _, err := forgetCore(context.Background(), nil, o); err != nil {
		t.Fatal(err)
	}
	res, err := forgetCore(context.Background(), nil, o)
	var ce *codedError
	if !errors.As(err, &ce) || ce.code != codeInvalidArgs || exitCodeOf(err) != ExitFailure {
		t.Fatalf("err = %v", err)
	}
	if res.Studios[0].Status != forgetNotFound || res.Trash != "" {
		t.Errorf("result = %+v", res)
	}
	// Naming one present studio and one absent one is not an error.
	o.urls = []string{keeperURL, "https://absent.example.com"}
	res, err = forgetCore(context.Background(), nil, o)
	if err != nil || res.Studios[0].Status != forgetRemoved || res.Studios[1].Status != forgetNotFound {
		t.Errorf("mixed: %+v, %v", res.Studios, err)
	}
}

func TestForgetDryRunChangesNothing(t *testing.T) {
	root := forgetEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "fss.db")
	seedForgetDB(t, path)
	before := snapshot(t, path, targetURL)
	entries, _ := os.ReadDir(dir)
	res, err := forgetCore(context.Background(), nil, dbOpts(path, targetURL))
	if err != nil || res.Studios[0].Status != forgetWouldRemove {
		t.Fatalf("%+v, %v", res, err)
	}
	if got := snapshot(t, path, targetURL); got != before {
		t.Error("dry run changed the store")
	}
	if after, _ := os.ReadDir(dir); len(after) != len(entries) {
		t.Errorf("dry run created files: %d → %d", len(entries), len(after))
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("dry run created the trash root: %v", err)
	}
	missing := filepath.Join(dir, "none.db")
	if _, err := forgetCore(context.Background(), nil, dbOpts(missing, targetURL)); err == nil {
		t.Error("a missing database is not an error")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Error("forget created a database")
	}
}

func TestForgetInterruptedBeforeAnyDelete(t *testing.T) {
	root := forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	before := snapshot(t, path, targetURL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	forgetTestHook = func(int) { cancel() }
	o := dbOpts(path, targetURL, keeperURL)
	o.apply = true
	res, err := forgetCore(ctx, nil, o)
	if exitCodeOf(err) != ExitInterrupted {
		t.Fatalf("err = %v", err)
	}
	if got := snapshot(t, path, targetURL); got != before {
		t.Error("studio changed")
	}
	if res.Trash != "" || res.Totals.Studios != 0 {
		t.Errorf("result = %+v", res)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Errorf("trash left behind for nothing removed: %v", entries)
	}
}

func TestForgetInterruptedMidway(t *testing.T) {
	root := forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	keeper := snapshot(t, path, keeperURL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	forgetTestHook = func(n int) {
		if n == 1 {
			cancel()
		}
	}
	o := dbOpts(path, targetURL, keeperURL)
	o.apply = true
	res, err := forgetCore(ctx, nil, o)
	if exitCodeOf(err) != ExitInterrupted {
		t.Fatalf("err = %v", err)
	}
	if res.Studios[0].Status != forgetRemoved || res.Studios[1].Status != forgetNotRemoved {
		t.Errorf("statuses = %s, %s", res.Studios[0].Status, res.Studios[1].Status)
	}
	if got := snapshot(t, path, keeperURL); got != keeper {
		t.Error("the studio not reached changed")
	}
	man, err := readManifest(filepath.Join(root, "20260102T030405Z"))
	if err != nil {
		t.Fatal(err)
	}
	if len(man.Studios) != 1 || man.Studios[0].URL != targetURL {
		t.Errorf("manifest = %+v", man.Studios)
	}
	files, _ := filepath.Glob(filepath.Join(root, "*", "studios", "*.json"))
	if len(files) != 1 {
		t.Errorf("trash files = %v", files)
	}
}

// A scrape that saves between the trash write and the delete must not lose
// its scenes: the studio is re-trashed under its lock first.
func TestForgetRetrashesAStudioThatChanged(t *testing.T) {
	root := forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	forgetTestHook = func(int) {
		db, err := store.NewSQLite(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		scenes := append(targetScenes(), models.Scene{ID: "late", SiteID: forgetMarker, Title: "Late", URL: "https://target.example.com/v/3", ScrapedAt: forgetClock})
		if err := db.Save(store.KeyFor(targetURL), scenes); err != nil {
			t.Fatal(err)
		}
	}
	o := dbOpts(path, targetURL)
	o.apply = true
	res, err := forgetCore(context.Background(), nil, o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Studios[0].Scenes != 3 {
		t.Errorf("reported %d scenes, want the 3 actually removed", res.Studios[0].Scenes)
	}
	sf, err := readStudioFile(filepath.Join(root, "20260102T030405Z", "studios", output.Slugify(targetURL)+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(sf.Scenes) != 3 {
		t.Errorf("trash holds %d scenes, want 3", len(sf.Scenes))
	}
}

func TestForgetWaitsForTheStudioLock(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	other, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	held, err := other.Lock(store.KeyFor(targetURL))
	if err != nil {
		t.Fatal(err)
	}
	o := dbOpts(path, targetURL)
	o.apply = true
	done := make(chan error, 1)
	go func() {
		_, err := forgetCore(context.Background(), nil, o)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("forget finished while a scrape held the lock: %v", err)
	case <-time.After(400 * time.Millisecond):
	}
	if fp, err := other.Footprint(store.KeyFor(targetURL)); err != nil || fp.Scenes != 2 {
		t.Fatalf("deleted under a held lock: %+v %v", fp, err)
	}
	_ = held.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("forget did not finish after the lock was released")
	}
}

type vanityScraper struct{}

func (vanityScraper) ID() string         { return "forgetvanity" }
func (vanityScraper) Patterns() []string { return nil }
func (vanityScraper) MatchesURL(u string) bool {
	return strings.HasPrefix(u, "https://vanity.example.com/")
}
func (vanityScraper) ListScenes(context.Context, string, scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	return nil, errors.New("not used")
}
func (vanityScraper) PreferredStudioURL(u string) string {
	slug := strings.TrimPrefix(strings.TrimPrefix(u, "https://vanity.example.com/"), "creators/")
	return "https://vanity.example.com/creators/" + slug
}

var registerVanity sync.Once

func TestForgetVanityAliasForgetsTheStoredStudio(t *testing.T) {
	registerVanity.Do(func() { scraper.Register(vanityScraper{}) })
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Save(store.KeyFor("https://vanity.example.com/creators/leina"), keeperScenes()); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	res, err := forgetCore(context.Background(), nil, dbOpts(path, "https://vanity.example.com/leina"))
	if err != nil || res.Studios[0].URL != "https://vanity.example.com/creators/leina" || res.Studios[0].Status != forgetWouldRemove {
		t.Fatalf("%+v, %v", res.Studios, err)
	}
}

func TestForgetArgumentRules(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	for name, o := range map[string]forgetOpts{
		"nothing":         {db: &path},
		"all and url":     {db: &path, all: true, urls: []string{targetURL}},
		"restore and url": {db: &path, restore: true, urls: []string{targetURL}},
		"restore files":   {db: &path, restore: true, files: true},
	} {
		_, err := forgetCore(context.Background(), nil, o)
		var ce *codedError
		if !errors.As(err, &ce) || ce.code != codeInvalidArgs {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// JSON mode never prompts, so --all --apply needs --yes.
	_, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, all: true, apply: true})
	var ce *codedError
	if exitCodeOf(err) != ExitRefused || !errors.As(err, &ce) || ce.reason != refusalNotConfirmed {
		t.Errorf("--all --apply without --yes: %v", err)
	}
	if got := snapshot(t, path, targetURL); !strings.Contains(got, forgetMarker+"-1") {
		t.Error("refusal removed data")
	}
}

func TestForgetAllSQLiteCopiesTheDatabase(t *testing.T) {
	root := forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	target, keeper := snapshot(t, path, targetURL), snapshot(t, path, keeperURL)
	res, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, all: true, apply: true, yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Totals.Studios != 2 || res.Database == nil || res.Database.Copy == "" {
		t.Fatalf("result = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(root, "20260102T030405Z", "fss.db")); err != nil {
		t.Fatal(err)
	}
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := db.StoredKeys()
	_ = db.Close()
	if err != nil || len(keys) != 0 {
		t.Fatalf("left %v, %v", keys, err)
	}
	if _, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, restore: true, apply: true}); err != nil {
		t.Fatal(err)
	}
	if snapshot(t, path, targetURL) != target || snapshot(t, path, keeperURL) != keeper {
		t.Error("restore from the database copy is not exact")
	}
}

func TestForgetFilesOnlyWhenAsked(t *testing.T) {
	forgetEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "fss.db")
	seedForgetDB(t, path)
	out := t.TempDir()
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	slug := output.Slugify(targetURL)
	for _, f := range []string{"json", "csv"} {
		if err := db.Export(f, filepath.Join(out, slug+"."+f), store.KeyFor(targetURL)); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()
	unrelated := filepath.Join(out, "notes.json")
	if err := os.WriteFile(unrelated, []byte(`{"studioUrl":""}`), 0o600); err != nil {
		t.Fatal(err)
	}

	o := dbOpts(path, targetURL)
	o.outDir, o.apply = out, true
	if _, err := forgetCore(context.Background(), nil, o); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, slug+".json")); err != nil {
		t.Fatal("an export was removed without --files")
	}

	seedForgetDB(t, path)
	o.files = true
	res, err := forgetCore(context.Background(), nil, o)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Studios[0].Exports; len(got) != 2 {
		t.Errorf("exports = %v", got)
	}
	for _, f := range []string{"json", "csv"} {
		if _, err := os.Stat(filepath.Join(out, slug+"."+f)); !os.IsNotExist(err) {
			t.Errorf("%s export still there: %v", f, err)
		}
		if _, err := os.Stat(filepath.Join(res.Trash, "files", slug+"."+f)); err != nil {
			t.Errorf("%s export not in the trash: %v", f, err)
		}
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Error("a file that names no studio was removed")
	}
}

func TestForgetFlatStore(t *testing.T) {
	forgetEnv(t)
	dir := t.TempDir()
	flat := store.NewFlat(dir, nil)
	key := store.KeyFor(targetURL)
	if err := flat.Save(key, targetScenes()); err != nil {
		t.Fatal(err)
	}
	if err := flat.Save(store.KeyFor(keeperURL), keeperScenes()); err != nil {
		t.Fatal(err)
	}
	// An older variant spelling of the same studio, which Load would promote.
	variant := filepath.Join(dir, "variant.json")
	b, _ := json.Marshal(models.StudioFile{SchemaVersion: models.StoreSchemaVersion, StudioURL: "http://target.example.com/zzforget/",
		Scenes: []models.Scene{{ID: "old", SiteID: forgetMarker, Title: "Old", URL: "https://target.example.com/v/0", ScrapedAt: forgetClock.AddDate(-2, 0, 0)}}})
	if err := os.WriteFile(variant, b, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{targetURL, keeperURL} {
		if err := flat.RecordRun(store.KeyFor(u), store.RunRecord{Mode: "full", StartedAt: forgetClock, Status: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	lock, err := flat.Lock(key)
	if err != nil {
		t.Fatal(err)
	}
	_ = lock.Close()
	sidecar := filepath.Join(dir, store.LocksDirName, output.Slugify(targetURL)+".lock")
	filesBefore := readFiles(t, dir)

	empty := ""
	o := forgetOpts{urls: []string{targetURL}, db: &empty, outDir: dir, apply: true}
	res, err := forgetCore(context.Background(), nil, o)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Studios[0].Files) != 2 || res.Studios[0].Scenes != 3 || res.Studios[0].Runs != 1 {
		t.Errorf("studio = %+v", res.Studios[0])
	}
	fresh := store.NewFlat(dir, nil)
	if got, _ := fresh.Load(key); len(got) != 0 {
		t.Errorf("Load still finds %d scenes", len(got))
	}
	if _, err := os.Stat(variant); !os.IsNotExist(err) {
		t.Error("the variant file survived")
	}
	if _, err := os.Stat(sidecar); !os.IsNotExist(err) {
		t.Error("the studio's lock file outlived the forget")
	}
	runs, _ := fresh.Runs()
	if len(runs) != 1 || runs[0].StudioURL != keeperURL {
		t.Errorf("runs = %+v", runs)
	}

	if _, err := forgetCore(context.Background(), nil, forgetOpts{db: &empty, outDir: dir, restore: true, apply: true}); err != nil {
		t.Fatal(err)
	}
	if got := readFiles(t, dir); !reflect.DeepEqual(got, filesBefore) {
		t.Errorf("restore is not byte for byte:\n%v\nwant\n%v", got, filesBefore)
	}
	runs, _ = store.NewFlat(dir, nil).Runs()
	if len(runs) != 2 {
		t.Errorf("runs after restore = %d, want 2", len(runs))
	}
}

func TestForgetSweepsOldTrash(t *testing.T) {
	root := forgetEnv(t)
	old := forgetClock.Add(-forgetTrashMaxAge - time.Hour).Format(trashLayout)
	recent := forgetClock.Add(-forgetTrashMaxAge + time.Hour).Format(trashLayout)
	for _, d := range []string{old, recent, "not-a-trash-folder"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	o := dbOpts(path, targetURL)
	if res, _ := forgetCore(context.Background(), nil, o); len(res.Swept) != 0 {
		t.Error("a dry run swept")
	}
	o.apply = true
	res, err := forgetCore(context.Background(), nil, o)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Swept, []string{old}) {
		t.Errorf("swept %v", res.Swept)
	}
	for _, d := range []string{recent, "not-a-trash-folder"} {
		if _, err := os.Stat(filepath.Join(root, d)); err != nil {
			t.Errorf("%s was swept", d)
		}
	}
}

func TestForgetRestoreRefusesAnotherStore(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	o := dbOpts(path, targetURL)
	o.apply = true
	if _, err := forgetCore(context.Background(), nil, o); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other.db")
	_, err := forgetCore(context.Background(), nil, forgetOpts{db: &other, restore: true, apply: true})
	if exitCodeOf(err) != ExitRefused {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(other); !os.IsNotExist(err) {
		t.Error("the refused restore created a database")
	}
}

func TestForgetCreatorIncludesDisabledStores(t *testing.T) {
	forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	cdir := t.TempDir()
	body := "name: Zz Forget\nstores:\n  - url: " + keeperURL + "\n  - url: " + targetURL + "\n    enabled: false\n"
	if err := os.WriteFile(filepath.Join(cdir, "zz.yaml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, creators: []string{"zzforget"}, creatorsDir: cdir})
	if err != nil {
		t.Fatal(err)
	}
	var urls []string
	for _, s := range res.Studios {
		if s.Status == forgetWouldRemove {
			urls = append(urls, s.URL)
		}
	}
	if !reflect.DeepEqual(urls, []string{keeperURL, targetURL}) {
		t.Errorf("would remove %v", urls)
	}
	if _, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, creators: []string{"nobody"}, creatorsDir: cdir}); err == nil {
		t.Error("an unknown creator is not an error")
	}
}

// A delete that began and then failed keeps its trash: here the store rows go
// but an export cannot be removed.
func TestForgetKeepsTrashWhenTheDeleteFailsPartway(t *testing.T) {
	root := forgetEnv(t)
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	out := t.TempDir()
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Export("json", filepath.Join(out, output.Slugify(targetURL)+".json"), store.KeyFor(targetURL)); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	// As a file open in another program on Windows would.
	old := forgetRemove
	forgetRemove = func(string) error { return errors.New("file in use") }
	t.Cleanup(func() { forgetRemove = old })

	o := dbOpts(path, targetURL)
	o.outDir, o.files, o.apply = out, true, true
	res, err := forgetCore(context.Background(), nil, o)
	if err == nil {
		t.Fatal("removing an export from a read-only directory succeeded")
	}
	if res.Studios[0].Status != forgetPartlyRemoved || res.Trash == "" {
		t.Errorf("result = %+v", res)
	}
	sf, err := readStudioFile(filepath.Join(root, "20260102T030405Z", "studios", output.Slugify(targetURL)+".json"))
	if err != nil || len(sf.Scenes) != 2 {
		t.Fatalf("the trash lost the studio: %v", err)
	}
	if left := markerRows(t, path); left["scenes"] != 0 {
		t.Errorf("store rows remain: %v", left)
	}
}

func TestForgetAllPromptsForDELETE(t *testing.T) {
	forgetEnv(t)
	oldTerm, oldIn := stdinIsTerminal, promptIn
	t.Cleanup(func() { stdinIsTerminal, promptIn = oldTerm, oldIn })
	stdinIsTerminal = func() bool { return true }

	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	promptIn = strings.NewReader("delete\n")
	if _, err := runGolden(t, "forget", "--db="+path, "--all", "--apply"); exitCodeOf(err) != ExitRefused {
		t.Fatalf("a wrong word: err = %v", err)
	}
	if got := snapshot(t, path, targetURL); !strings.Contains(got, forgetMarker+"-1") {
		t.Fatal("a wrong word removed data")
	}
	promptIn = strings.NewReader("DELETE\n")
	if _, err := runGolden(t, "forget", "--db="+path, "--all", "--apply"); err != nil {
		t.Fatal(err)
	}
	if left := markerRows(t, path); len(left) != 0 {
		t.Errorf("DELETE left %v", left)
	}
}

func TestDataDirHoldsTheDefaultDatabase(t *testing.T) {
	if filepath.Dir(config.DefaultDBPath()) != config.DataDir() {
		t.Errorf("DefaultDBPath %s is not in DataDir %s", config.DefaultDBPath(), config.DataDir())
	}
}

var (
	reSizeText = regexp.MustCompile(`\d+(\.\d)? [KMGTPE]?i?B`)
	reSizeJSON = regexp.MustCompile(`"(bytes|freeBytes|bytesAfter)":\d+`)
)

func goldenForget(t *testing.T, name string, dirs []string, args ...string) {
	t.Helper()
	for _, mode := range []string{"text", "json"} {
		a := args
		if mode == "json" {
			a = append(append([]string(nil), args...), "--format", "json")
		}
		out, err := runGolden(t, a...)
		if err != nil && mode == "text" {
			out += fmt.Sprintf("error: %v\n", err)
		}
		out += fmt.Sprintf("exit: %d\n", exitOf(err))
		out = normalizeOut(out, dirs...)
		out = reSizeJSON.ReplaceAllString(reSizeText.ReplaceAllString(out, "<SIZE>"), `"$1":0`)
		checkGolden(t, "forget_"+name+"."+mode+".golden", out)
	}
}

func exitOf(err error) int {
	if err == nil {
		return 0
	}
	return exitCodeOf(err)
}

func TestGoldenForget(t *testing.T) {
	root := forgetEnv(t)
	old := stdinIsTerminal
	stdinIsTerminal = func() bool { return false }
	t.Cleanup(func() { stdinIsTerminal = old })

	fresh := func() (string, string) {
		_ = os.RemoveAll(root)
		dir := t.TempDir()
		path := filepath.Join(dir, "fss.db")
		seedForgetDB(t, path)
		return dir, path
	}

	dir, path := fresh()
	goldenForget(t, "dry_run", []string{dir, root}, "forget", "--db="+path, targetURL, "https://absent.example.com")
	goldenForget(t, "not_found", []string{dir, root}, "forget", "--db="+path, "https://absent.example.com")
	goldenForget(t, "all_refused", []string{dir, root}, "forget", "--db="+path, "--all", "--apply")

	// A studio with only an interrupted-scrape mark.
	const orphanURL = "https://orphan.example.com/cut-off"
	markOrphan := func(path string) {
		db, err := store.NewSQLite(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		if _, err := db.MarkInFlight(store.KeyFor(orphanURL), forgetClock); err != nil {
			t.Fatal(err)
		}
	}
	markOrphan(path)
	goldenForget(t, "orphan_mark_dry_run", []string{dir, root}, "forget", "--db="+path, orphanURL)
	goldenForget(t, "orphan_mark_all_dry_run", []string{dir, root}, "forget", "--db="+path, "--all")
	for _, mode := range []string{"text", "json"} {
		dir, path = fresh()
		markOrphan(path)
		args := []string{"forget", "--db=" + path, orphanURL, "--apply"}
		if mode == "json" {
			args = append(args, "--format", "json")
		}
		out, err := runGolden(t, args...)
		out += fmt.Sprintf("exit: %d\n", exitOf(err))
		checkGolden(t, "forget_orphan_mark_apply."+mode+".golden", normalizeOut(out, dir, root))
	}

	for _, mode := range []string{"text", "json"} {
		dir, path = fresh()
		args := []string{"forget", "--db=" + path, targetURL, "--apply"}
		rargs := []string{"forget", "--db=" + path, "--restore", "--apply"}
		if mode == "json" {
			args = append(args, "--format", "json")
			rargs = append(rargs, "--format", "json")
		}
		for _, step := range []struct {
			name string
			args []string
		}{{"apply", args}, {"restore", rargs}} {
			out, err := runGolden(t, step.args...)
			out += fmt.Sprintf("exit: %d\n", exitOf(err))
			checkGolden(t, "forget_"+step.name+"."+mode+".golden", normalizeOut(out, dir, root))
		}
	}

	// A studio scraped again since the forget is skipped, not rolled back.
	for _, mode := range []string{"text", "json"} {
		dir, path = fresh()
		forgetApply(t, path, targetURL)
		rescrape(t, path)
		args := []string{"forget", "--db=" + path, "--restore", "--apply"}
		if mode == "json" {
			args = append(args, "--format", "json")
		}
		out, err := runGolden(t, args...)
		out += fmt.Sprintf("exit: %d\n", exitOf(err))
		checkGolden(t, "forget_restore_skipped."+mode+".golden", normalizeOut(out, dir, root))
	}
}
