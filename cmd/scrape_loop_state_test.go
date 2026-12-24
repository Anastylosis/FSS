package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
)

// countingStore counts the calls whose cost grows with the number of studios.
type countingStore struct {
	store.Store
	mu    sync.Mutex
	calls map[string]int
}

func (c *countingStore) count(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls[name]++
}

func (c *countingStore) ListStudios() ([]models.Studio, error) {
	c.count("ListStudios")
	return c.Store.ListStudios()
}

func (c *countingStore) ListStudiosPage(q store.StudioQuery) ([]models.Studio, int, error) {
	c.count("ListStudiosPage")
	return c.Store.ListStudiosPage(q)
}

func newCountingStore(t *testing.T, dbPath string) *countingStore {
	t.Helper()
	db, err := store.NewSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &countingStore{Store: db, calls: map[string]int{}}
}

func runAll(t *testing.T, st store.Store, r scrapeRun, urls ...string) {
	t.Helper()
	withPrompt(t, false, "")
	targets := make([]scrapeTarget, len(urls))
	for i, u := range urls {
		targets[i] = scrapeTarget{url: u}
	}
	var err error
	_ = captureStdout(t, func() {
		_ = captureStderr(t, func() {
			err = r.all(context.Background(), st, targets, newScrapeReporter(scrapeOpts{stderr: io.Discard}))
		})
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
}

func TestScrapeRun_studioListingDoesNotGrowWithTargets(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "n.db")
	st := newCountingStore(t, db)
	urls := make([]string, 50)
	for i := range urls {
		urls[i] = fmt.Sprintf("%sok-n%d", mktPrefix, i)
	}
	runAll(t, st, scrapeRun{dbPath: db, outDir: dir, formats: []string{"json"}, workers: 1, preserve: true}, urls...)

	if n := st.calls["ListStudios"]; n > 1 {
		t.Errorf("ListStudios called %d times for %d targets, want at most 1", n, len(urls))
	}
	if n := st.calls["ListStudiosPage"]; n != 0 {
		t.Errorf("ListStudiosPage called %d times", n)
	}
	all, _ := st.Store.ListStudios()
	if len(all) != 50 || all[7].Name != "Studio ok-n7" {
		t.Errorf("%d studios, name of #7 = %q", len(all), all[7].Name)
	}
}

// The name a target ends up with must not depend on how the lookup is done:
// an existing name is never overwritten, an empty one is filled, and a name
// stored earlier in the same run counts as existing.
func TestScrapeRun_derivedNamesUnchanged(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "d.db")
	st := newCountingStore(t, db)
	named, unnamed := mktPrefix+"ok-named", mktPrefix+"ok-unnamed"
	now := models.Studio{SiteID: "mktpins"}
	now.AddedAt = time.Now().UTC()
	for url, name := range map[string]string{named: "Kept", unnamed: ""} {
		s := now
		s.URL, s.Name = url, name
		if err := st.UpsertStudio(store.KeyFor(url), s); err != nil {
			t.Fatal(err)
		}
	}
	// The second spelling is the same studio, so it must not rename the first.
	runAll(t, st, scrapeRun{dbPath: db, outDir: dir, formats: []string{"json"}, workers: 1, preserve: true},
		named, unnamed, mktPrefix+"ok-twice", mktPrefix+"ok-twice/")

	got := map[string]string{}
	all, _ := st.Store.ListStudios()
	for _, s := range all {
		got[s.URL] = s.Name
	}
	want := map[string]string{named: "Kept", unnamed: "Studio ok-unnamed", mktPrefix + "ok-twice": "Studio ok-twice"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("names = %v, want %v", got, want)
	}
}

// memStore keeps nothing, so a long run measures the loop and not the disk.
type memStore struct{ store.Store }

func (memStore) LockContext(context.Context, store.StudioKey) (io.Closer, error) {
	return nopCloser{}, nil
}
func (memStore) Load(store.StudioKey) ([]models.Scene, error)          { return nil, nil }
func (memStore) Save(store.StudioKey, []models.Scene) error            { return nil }
func (memStore) UpsertStudio(store.StudioKey, models.Studio) error     { return nil }
func (memStore) ListStudios() ([]models.Studio, error)                 { return nil, nil }
func (memStore) RecordRun(store.StudioKey, store.RunRecord) error      { return nil }
func (memStore) Studio(store.StudioKey) (*models.Studio, error)        { return nil, nil }
func (memStore) MarkInFlight(store.StudioKey, time.Time) (bool, error) { return false, nil }
func (memStore) ClearInFlight(store.StudioKey) error                   { return nil }
func (memStore) InFlight(store.StudioKey) (bool, error)                { return false, nil }

type nopCloser struct{}

func (nopCloser) Close() error { return nil }

// The loop keeps no per-target state: the summary is a fixed set of scalars
// and counts, however many targets ran.
func TestScrapeRun_summaryDoesNotGrowWithTargets(t *testing.T) {
	shape := func(n int) (map[string]any, scrapeSummaryResult) {
		targets := make([]scrapeTarget, n)
		for i := range targets {
			targets[i] = scrapeTarget{url: fmt.Sprintf("%sok-%d", mktPrefix, i)}
		}
		sink := &pkgbSink{}
		rep := newScrapeReporter(scrapeOpts{machine: true, stderr: io.Discard, emit: sink.emit})
		ctx := rep.bind(context.Background())
		if err := (scrapeRun{formats: []string{"json"}, workers: 1, preserve: true}).all(ctx, memStore{}, targets, rep); err != nil {
			t.Fatal(err)
		}
		if len(sink.ev) != n+1 {
			t.Fatalf("%d events for %d targets, want one each plus the summary", len(sink.ev), n)
		}
		b, _ := json.Marshal(rep.sum)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return m, rep.sum
	}
	small, _ := shape(20)
	big, sum := shape(2000)
	if sum.Targets != 2000 || sum.Saved != 2000 {
		t.Errorf("summary = %+v", sum)
	}
	if len(big) != len(small) {
		t.Errorf("summary has %d fields at 2000 targets, %d at 20", len(big), len(small))
	}
	for k, v := range big {
		switch v.(type) {
		case float64, bool:
		default:
			t.Errorf("summary field %s is %T, want a scalar", k, v)
		}
	}
	rt := reflect.TypeOf(scrapeReporter{})
	for i := 0; i < rt.NumField(); i++ {
		switch f := rt.Field(i); f.Type.Kind() {
		case reflect.Slice, reflect.Map, reflect.Array:
			t.Errorf("scrapeReporter.%s is a %s: it would grow with the run", f.Name, f.Type.Kind())
		}
	}
}

// With a database every target still writes its export file(s) to the output
// folder; skipExport is the switch a later caller can use to turn that off.
func TestScrapeRun_exportsPerTargetWithDatabase(t *testing.T) {
	for _, skip := range []bool{false, true} {
		t.Run(fmt.Sprintf("skip=%v", skip), func(t *testing.T) {
			dbDir, outDir := t.TempDir(), t.TempDir()
			db := filepath.Join(dbDir, "e.db")
			st := newCountingStore(t, db)
			urls := []string{mktPrefix + "ok-e1", mktPrefix + "ok-e2", mktPrefix + "ok-e3"}
			runAll(t, st, scrapeRun{dbPath: db, outDir: outDir, formats: []string{"json"}, workers: 1, preserve: true, skipExport: skip}, urls...)

			for _, u := range urls {
				_, err := os.Stat(writtenPaths(u, outDir, []string{"json"})[0])
				if wrote := err == nil; wrote == skip {
					t.Errorf("%s: export written = %v with skipExport=%v", u, wrote, skip)
				}
				if got, _ := st.Load(store.KeyFor(u)); len(got) != 2 {
					t.Errorf("%s: %d scenes in the database, want 2", u, len(got))
				}
			}
		})
	}
}
