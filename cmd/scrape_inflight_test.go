package cmd

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// ifScraper serves a listing set per test and records the known-scene lookups
// it was given. The URL's first path segment picks how the walk ends.
const ifPrefix = "https://inflight.example/"

type ifScraper struct {
	mu        sync.Mutex
	ids       []string // the listing, newest first
	gotKnown  []int    // len(KnownIDs)+len(KnownScenes) per call
	started   chan struct{}
	gate      chan struct{}
	stopKnown bool   // stop at the first known scene, as Paginate would
	mode      string // overrides the URL's first path segment
}

var ifSc = &ifScraper{}

func init() { scraper.Register(ifSc) }

func (s *ifScraper) ID() string                { return "inflight" }
func (s *ifScraper) Patterns() []string        { return nil }
func (s *ifScraper) MatchesURL(u string) bool  { return strings.HasPrefix(u, ifPrefix) }
func (s *ifScraper) RecognizesURL(string) bool { return true }

func (s *ifScraper) reset(ids ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ids, s.gotKnown, s.started, s.gate, s.stopKnown, s.mode = ids, nil, nil, nil, true, ""
}

func (s *ifScraper) known() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int(nil), s.gotKnown...)
}

func (s *ifScraper) ListScenes(ctx context.Context, u string, o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	s.mu.Lock()
	s.gotKnown = append(s.gotKnown, len(o.KnownIDs)+len(o.KnownScenes))
	ids, started, gate, stopKnown, mode := s.ids, s.started, s.gate, s.stopKnown, s.mode
	s.mu.Unlock()
	if mode == "" {
		mode = strings.SplitN(strings.TrimPrefix(u, ifPrefix), "/", 2)[0]
	}
	scene := func(id string) models.Scene {
		return models.Scene{ID: id, SiteID: "inflight", StudioURL: u, Studio: "If", Title: "t " + id, URL: u + "/" + id, ScrapedAt: time.Now().UTC()}
	}
	ch := make(chan scraper.SceneResult)
	go func() {
		defer close(ch)
		send := func(r scraper.SceneResult) bool {
			select {
			case ch <- r:
				return true
			case <-ctx.Done():
				return false
			}
		}
		switch mode {
		case "fail":
			send(scraper.Error(errors.New("listing failed")))
			return
		case "intfirst":
			mktSc.onInterrupt()
			<-ctx.Done()
			return
		}
		for i, id := range ids {
			if stopKnown && o.Known("inflight", id) {
				send(scraper.StoppedEarly())
				return
			}
			switch {
			case mode == "lost" && i == 1:
				if !send(scraper.Error(errors.New("page 2 failed"))) {
					return
				}
				continue
			case mode == "detail" && i == 1:
				if !send(scraper.SceneWithoutDetail(scene(id), errors.New("detail failed"))) {
					return
				}
				continue
			}
			if !send(scraper.Scene(scene(id))) {
				return
			}
			if i == 0 && started != nil {
				close(started)
				select {
				case <-gate:
				case <-time.After(20 * time.Second):
				}
			}
			if mode == "int" && i == 1 {
				mktSc.onInterrupt()
				<-ctx.Done()
				return
			}
		}
	}()
	return ch, nil
}

func ifMarked(t *testing.T, e *mktEnv, url string) bool {
	t.Helper()
	st, closeSt := e.open()
	defer closeSt()
	ok, err := st.InFlight(store.KeyFor(url))
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func ifMark(t *testing.T, e *mktEnv, url string) {
	t.Helper()
	st, closeSt := e.open()
	defer closeSt()
	if _, err := st.MarkInFlight(store.KeyFor(url), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
}

func ifSeed(t *testing.T, e *mktEnv, url string, ids ...string) {
	t.Helper()
	st, closeSt := e.open()
	defer closeSt()
	var scenes []models.Scene
	for _, id := range ids {
		scenes = append(scenes, models.Scene{ID: id, SiteID: "inflight", StudioURL: url, Title: "t " + id, URL: url + "/" + id,
			ScrapedAt: time.Now().UTC().Truncate(time.Second)})
	}
	if err := st.Save(store.KeyFor(url), scenes); err != nil {
		t.Fatal(err)
	}
}

func ifIDs(t *testing.T, e *mktEnv, url string) []string {
	t.Helper()
	st, closeSt := e.open()
	defer closeSt()
	got, err := st.Load(store.KeyFor(url))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range got {
		out = append(out, s.ID)
	}
	slices.Sort(out)
	return out
}

// The mark is in the store while the scrape runs, so another process sees it,
// and is gone once the walk finished.
func TestInFlight_visibleWhileScraping(t *testing.T) {
	for _, k := range rekeyKinds {
		t.Run(k.name, func(t *testing.T) {
			e := &mktEnv{t: t, sqlite: k.sqlite, dir: t.TempDir()}
			url := ifPrefix + "ok/block"
			ifSc.reset("a", "b")
			started, gate := make(chan struct{}), make(chan struct{})
			ifSc.mu.Lock()
			ifSc.started, ifSc.gate = started, gate
			ifSc.mu.Unlock()

			done := make(chan mktResult, 1)
			go func() { done <- e.run(nil, url) }()
			select {
			case <-started:
			case <-time.After(20 * time.Second):
				t.Fatal("the scrape never started")
			}
			if !ifMarked(t, e, url) {
				t.Error("no mark while the scrape is in flight")
			}
			close(gate)
			var res mktResult
			select {
			case res = <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("the scrape never finished")
			}
			if res.code != 0 {
				t.Fatalf("exit %d: %v", res.code, res.err)
			}
			if ifMarked(t, e, url) {
				t.Error("the mark outlived a complete scrape")
			}
		})
	}
}

// Which outcomes leave the mark: see docs/storage.md § In-flight marks.
func TestInFlight_outcomes(t *testing.T) {
	for _, tc := range []struct {
		name       string
		path       string
		ids        []string
		seed       []string
		full       bool
		markBefore bool
		// walkKnown: the walk does not stop at a known scene, so a lost page
		// after one still happens.
		walkKnown bool
		wantMark  bool
		wantCode  int
	}{
		{name: "complete", path: "ok", ids: []string{"a", "b"}, wantMark: false},
		{name: "complete repair", path: "ok", ids: []string{"a", "b"}, seed: []string{"b"}, markBefore: true, wantMark: false},
		{name: "empty complete", path: "ok", wantMark: false},
		{name: "interrupted", path: "int", ids: []string{"a", "b", "c"}, wantMark: true, wantCode: ExitInterrupted},
		{name: "interrupted stored", path: "int", ids: []string{"a", "b", "c"}, seed: []string{"z"}, wantMark: true, wantCode: ExitInterrupted},
		{name: "interrupted before anything new", path: "intfirst", seed: []string{"a"}, wantMark: false, wantCode: ExitInterrupted},
		{name: "interrupted before anything new, marked", path: "intfirst", seed: []string{"a"}, markBefore: true, wantMark: true, wantCode: ExitInterrupted},
		{name: "listing page lost, nothing new", path: "lost", ids: []string{"a", "b", "c"}, seed: []string{"a", "c"}, walkKnown: true, wantMark: false},
		{name: "listing page lost", path: "lost", ids: []string{"a", "b", "c"}, wantMark: true},
		{name: "detail page lost", path: "detail", ids: []string{"a", "b", "c"}, wantMark: false},
		{name: "failed before any scene", path: "fail", wantMark: false, wantCode: ExitFailure},
		{name: "failed before any scene, marked", path: "fail", seed: []string{"a"}, markBefore: true, wantMark: true, wantCode: ExitFailure},
		{name: "refused", path: "ok", seed: []string{"a"}, full: true, wantMark: false, wantCode: ExitRefused},
		{name: "refused, marked", path: "ok", seed: []string{"a"}, full: true, markBefore: true, wantMark: true, wantCode: ExitRefused},
		{name: "full on marked", path: "ok", ids: []string{"a"}, seed: []string{"a"}, full: true, markBefore: true, wantMark: false},
	} {
		for _, k := range rekeyKinds {
			t.Run(tc.name+"/"+k.name, func(t *testing.T) {
				e := &mktEnv{t: t, sqlite: k.sqlite, dir: t.TempDir()}
				url := ifPrefix + tc.path + "/s"
				ifSc.reset(tc.ids...)
				if tc.walkKnown {
					ifSc.mu.Lock()
					ifSc.stopKnown = false
					ifSc.mu.Unlock()
				}
				if len(tc.seed) > 0 {
					ifSeed(t, e, url, tc.seed...)
				}
				if tc.markBefore {
					ifMark(t, e, url)
				}
				res := e.run(func(o *scrapeOpts) { o.full = tc.full }, url)
				if res.code != tc.wantCode {
					t.Fatalf("exit %d, want %d: %v", res.code, tc.wantCode, res.err)
				}
				if got := ifMarked(t, e, url); got != tc.wantMark {
					t.Errorf("marked = %v, want %v", got, tc.wantMark)
				}
			})
		}
	}
}

// A marked studio is walked in full without known lookups, keeps the stored
// scenes the walk did not see, and says so; the next run is incremental again.
func TestInFlight_repairWalksEverythingAndKeepsStored(t *testing.T) {
	eachMktEnv(t, func(t *testing.T, e *mktEnv) {
		url := ifPrefix + "ok/repair"
		ifSeed(t, e, url, "new1", "gone")
		ifMark(t, e, url)
		ifSc.reset("new1", "mid", "old")

		var stderr bytes.Buffer
		// In JSON mode the reporter's stderr carries the prose.
		res := e.run(func(o *scrapeOpts) { o.stderr = &stderr }, url)
		if res.code != 0 {
			t.Fatalf("exit %d: %v", res.code, res.err)
		}
		if k := ifSc.known(); len(k) != 1 || k[0] != 0 {
			t.Errorf("known lookups passed = %v, want none", k)
		}
		if got := ifIDs(t, e, url); !slices.Equal(got, []string{"gone", "mid", "new1", "old"}) {
			t.Errorf("stored = %v, want the walk plus the unseen stored scene", got)
		}
		if ifMarked(t, e, url) {
			t.Error("mark left after a complete repair")
		}
		if e.json {
			tl := res.targets()
			if len(tl) != 1 || !tl[0].Repair || tl[0].Mode != "incremental" || tl[0].StoppedEarly {
				t.Errorf("target line = %+v", tl)
			}
			if !strings.Contains(stderr.String(), "note: the last scrape of "+url+" was cut off; walking its whole listing") {
				t.Errorf("stderr = %q", stderr.String())
			}
		}

		ifSc.reset("new2", "new1", "mid", "old")
		res = e.run(nil, url)
		if res.code != 0 {
			t.Fatalf("second run: exit %d", res.code)
		}
		if k := ifSc.known(); len(k) != 1 || k[0] == 0 {
			t.Errorf("second run known lookups = %v, want the stored scenes", k)
		}
		if ifMarked(t, e, url) {
			t.Error("an early-stopped incremental run left a mark")
		}
		if e.json && res.targets()[0].Repair {
			t.Error("an unmarked studio was reported as a repair")
		}
	})
}

// The scenario the mark exists for: an interrupted first scrape saves the
// newest scenes, and the next plain run reaches the ones it never got to.
func TestInFlight_interruptThenRepair(t *testing.T) {
	for _, k := range rekeyKinds {
		t.Run(k.name, func(t *testing.T) {
			e := &mktEnv{t: t, sqlite: k.sqlite, dir: t.TempDir()}
			url := ifPrefix + "ok/x"
			ifSc.reset("s5", "s4", "s3", "s2", "s1")
			ifSc.mode = "int"
			if res := e.run(nil, url); res.code != ExitInterrupted {
				t.Fatalf("exit %d", res.code)
			}
			if got := ifIDs(t, e, url); !slices.Equal(got, []string{"s4", "s5"}) || !ifMarked(t, e, url) {
				t.Fatalf("after the interrupt: %v, marked %v", got, ifMarked(t, e, url))
			}
			ifSc.reset("s5", "s4", "s3", "s2", "s1")
			if res := e.run(nil, url); res.code != 0 {
				t.Fatalf("exit %d", res.code)
			}
			if got := ifIDs(t, e, url); !slices.Equal(got, []string{"s1", "s2", "s3", "s4", "s5"}) {
				t.Errorf("after the repair: %v", got)
			}
			if ifMarked(t, e, url) {
				t.Error("mark left after the repair")
			}
		})
	}
}

// The mark does not travel between stores, and neither command trips over
// the table or the sidecar.
func TestInFlight_notCarriedByImportOrExport(t *testing.T) {
	flatDir := t.TempDir()
	flat := store.NewFlat(flatDir, []string{"json"})
	url := "https://carry.example.com/s"
	key := store.KeyFor(url)
	if err := flat.Save(key, []models.Scene{{ID: "1", SiteID: "carry", StudioURL: url, Title: "t", URL: url + "/1", ScrapedAt: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	if _, err := flat.MarkInFlight(key, time.Now()); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(t.TempDir(), "c.db")
	if _, err := runGolden(t, "import", "--db="+db, flatDir); err != nil {
		t.Fatalf("import: %v", err)
	}
	if hasInFlightTable(t, db) {
		t.Error("import carried the mark into the database")
	}
	sq, err := store.NewSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := sq.Load(key); len(n) != 1 {
		t.Fatalf("import stored %d scenes", len(n))
	}
	if _, err := sq.MarkInFlight(key, time.Now()); err != nil {
		t.Fatal(err)
	}
	_ = sq.Close()
	out := t.TempDir()
	if _, err := runGolden(t, "export", "--db="+db, "--out-dir", out, "-o", "json"); err != nil {
		t.Fatalf("export: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, store.InFlightName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("export wrote %s: %v", store.InFlightName, err)
	}
	if m, _ := store.NewFlat(out, nil).InFlightStudios(); len(m) != 0 {
		t.Errorf("export carried marks: %+v", m)
	}
}

// A name stored by another process during a run is seen by the next target.
func TestDerivedStudioNameReadsTheStoreEachTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "n.db")
	a, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	b, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	key := store.KeyFor("https://n.example/s")
	if got := derivedStudioName(a, key, "Derived"); got != "Derived" {
		t.Errorf("no row: %q", got)
	}
	if err := b.UpsertStudio(key, models.Studio{SiteID: "x", Name: "Set elsewhere", AddedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if got := derivedStudioName(a, key, "Derived"); got != "" {
		t.Errorf("named elsewhere: %q, want no overwrite", got)
	}
	if got := derivedStudioName(store.NewFlat(t.TempDir(), nil), key, "Derived"); got != "Derived" {
		t.Errorf("flat: %q", got)
	}
}

func hasInFlightTable(t *testing.T, path string) bool {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = ?`, store.InFlightTable).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

// forget removes the mark with the studio, --all clears a mark that has no
// studio behind it, a restore brings a studio back with the mark it was
// forgotten with, and a dry run creates nothing.
func TestInFlight_forgetAndRestore(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		forgetEnv(t)
		path := filepath.Join(t.TempDir(), "fss.db")
		seedForgetDB(t, path)
		if _, err := forgetCore(context.Background(), nil, dbOpts(path, targetURL)); err != nil {
			t.Fatal(err)
		}
		if hasInFlightTable(t, path) {
			t.Fatal("a dry run created the in-flight table")
		}
		setMark := func(url string) {
			db, err := store.NewSQLite(path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			if _, err := db.MarkInFlight(store.KeyFor(url), forgetClock); err != nil {
				t.Fatal(err)
			}
		}
		marks := func() []store.InFlightMark {
			db, err := store.OpenSQLiteExisting(path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			m, err := db.InFlightStudios()
			if err != nil {
				t.Fatal(err)
			}
			return m
		}
		setMark(targetURL)
		forgetApply(t, path, targetURL)
		if m := marks(); len(m) != 0 {
			t.Errorf("marks after forget: %+v", m)
		}
		setMark(targetURL) // a scrape killed after the forget
		if _, err := doRestore(t, forgetOpts{db: &path}); err != nil {
			t.Fatal(err)
		}
		if m := marks(); len(m) != 1 || m[0].StudioURL != targetURL || !m[0].Since.Equal(forgetClock) {
			t.Errorf("marks after restore: %+v, want the one the studio was forgotten with", m)
		}
		orphan := "https://orphan.example.com/s"
		setMark(orphan)
		setMark(keeperURL)
		if _, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, all: true, apply: true, yes: true}); err != nil {
			t.Fatal(err)
		}
		if m := marks(); len(m) != 0 {
			t.Errorf("marks after --all: %+v", m)
		}
	})
	t.Run("flat", func(t *testing.T) {
		forgetEnv(t)
		dir, flat := flatStore(t)
		key := store.KeyFor(targetURL)
		if err := flat.Save(key, targetScenes()); err != nil {
			t.Fatal(err)
		}
		o := forgetOpts{urls: []string{targetURL}, db: noDB(), outDir: dir}
		if _, err := forgetCore(context.Background(), nil, o); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{store.InFlightName, store.InFlightName + ".lock"} {
			if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a dry run made %s: %v", name, err)
			}
		}
		if _, err := flat.MarkInFlight(key, forgetClock); err != nil {
			t.Fatal(err)
		}
		o.apply = true
		if _, err := forgetCore(context.Background(), nil, o); err != nil {
			t.Fatal(err)
		}
		if m, _ := flat.InFlightStudios(); len(m) != 0 {
			t.Errorf("marks after forget: %+v", m)
		}
		if _, err := flat.MarkInFlight(key, forgetClock); err != nil {
			t.Fatal(err)
		}
		if _, err := doRestore(t, forgetOpts{db: noDB(), outDir: dir}); err != nil {
			t.Fatal(err)
		}
		if m, _ := flat.InFlightStudios(); len(m) != 1 || m[0].StudioURL != targetURL || !m[0].Since.Equal(forgetClock) {
			t.Errorf("marks after restore: %+v, want the one the studio was forgotten with", m)
		}
		if _, err := flat.MarkInFlight(store.KeyFor("https://orphan.example.com/s"), forgetClock); err != nil {
			t.Fatal(err)
		}
		if _, err := forgetCore(context.Background(), nil, forgetOpts{db: noDB(), outDir: dir, all: true, apply: true, yes: true}); err != nil {
			t.Fatal(err)
		}
		if m, _ := flat.InFlightStudios(); len(m) != 0 {
			t.Errorf("marks after --all: %+v", m)
		}
	})
}

// Read-only commands on a database without the table create nothing.
func TestInFlight_readCommandsCreateNothing(t *testing.T) {
	prev := egressURL
	t.Cleanup(func() { egressURL = prev })
	egressURL = "http://127.0.0.1:1/zen"
	dir := t.TempDir()
	path := filepath.Join(dir, "fss.db")
	seedForgetDB(t, path)
	_ = os.Remove(path + ".migrate.lock")
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	before := dirListing(t, dir)
	c := &config.Config{DB: &path, OutDir: t.TempDir()}
	if _, err := listStudiosCore(context.Background(), c, listStudiosOpts{db: &path}); err != nil {
		t.Fatal(err)
	}
	if _, err := listStudiosCore(context.Background(), c, listStudiosOpts{db: &path, paged: true, limit: 5}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	doctorCore(ctx, c, doctorOpts{})
	got, _ := os.ReadFile(path)
	if !bytes.Equal(got, want) || !slices.Equal(dirListing(t, dir), before) || hasInFlightTable(t, path) {
		t.Errorf("a read changed the database or its folder: %v -> %v", before, dirListing(t, dir))
	}
	flatDir := c.OutDir
	doctorCore(ctx, &config.Config{OutDir: flatDir}, doctorOpts{})
	if l := dirListing(t, flatDir); len(l) != 0 {
		t.Errorf("doctor on a flat store made %v", l)
	}
}

func TestListStudiosShowsTheMark(t *testing.T) {
	path := filepath.Join(t.TempDir(), "l.db")
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, u := range []string{"https://a.example.com", "https://b.example.com"} {
		if err := db.UpsertStudio(store.KeyFor(u), models.Studio{SiteID: "x", AddedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.MarkInFlight(store.KeyFor("https://b.example.com"), now); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	for _, paged := range []bool{false, true} {
		res, err := listStudiosCore(context.Background(), nil, listStudiosOpts{db: &path, paged: paged, sort: "name", asc: true})
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, s := range res.Studios {
			got[s.URL] = s.Interrupted
		}
		if len(got) != 2 || got["https://a.example.com"] || !got["https://b.example.com"] {
			t.Errorf("paged=%v: %v", paged, got)
		}
	}
}

// The mark is looked up for the studios on the page, not the first page: a
// marked studio beyond --offset, or the only one on a later page, shows it.
func TestListStudiosMarkOnALaterPage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "l.db")
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	urls := []string{"https://a.example.com", "https://b.example.com", "https://c.example.com", "https://d.example.com", "https://e.example.com"}
	for _, u := range urls {
		if err := db.UpsertStudio(store.KeyFor(u), models.Studio{SiteID: "x", AddedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.MarkInFlight(store.KeyFor("https://e.example.com"), now); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	for _, tc := range []struct {
		offset, limit int
		want          []string
		marked        string
	}{
		{0, 2, urls[:2], ""},
		{2, 2, urls[2:4], ""},
		{4, 2, urls[4:], "https://e.example.com"},
		{3, 5, urls[3:], "https://e.example.com"},
	} {
		res, err := listStudiosCore(context.Background(), nil, listStudiosOpts{db: &path, paged: true, sort: "name", asc: true, offset: tc.offset, limit: tc.limit})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, s := range res.Studios {
			got = append(got, s.URL)
			if s.Interrupted != (s.URL == tc.marked) {
				t.Errorf("offset %d: %s interrupted = %v", tc.offset, s.URL, s.Interrupted)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("offset %d limit %d: page = %v, want %v", tc.offset, tc.limit, got, tc.want)
		}
	}
}

func TestDoctorListsInterruptedScrapes(t *testing.T) {
	dir := t.TempDir()
	c := &config.Config{OutDir: dir}
	f := store.NewFlat(dir, nil)
	since := time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC)
	for _, u := range []string{"https://b.example.com/s", "https://a.example.com/s"} {
		if _, err := f.MarkInFlight(store.KeyFor(u), since); err != nil {
			t.Fatal(err)
		}
	}
	res := historyDoctor(t, c)
	got := historySection(res)
	if len(got) != 1 || got[0].Name != "interrupted scrapes" || got[0].Status != statusWarn || !got[0].OK {
		t.Fatalf("checks = %+v", got)
	}
	b, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "doctor_interrupted.json.golden", string(b)+"\n")
	var text strings.Builder
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	doctorCore(ctx, c, doctorOpts{w: &text})
	checkGolden(t, "doctor_interrupted.text.golden", scrubRunLog(sectionText(text.String(), "Scrape history:"), dir))
}

// The text caps the studios it names; the JSON field lists every marked one.
func TestDoctorInterruptedListsEveryStudioInJSON(t *testing.T) {
	dir := t.TempDir()
	c := &config.Config{OutDir: dir}
	f := store.NewFlat(dir, nil)
	since := time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC)
	const n = maxFlagsShown + 3
	var want []doctorInterrupted
	for i := 0; i < n; i++ {
		u := fmt.Sprintf("https://s%02d.example.com/s", i)
		if _, err := f.MarkInFlight(store.KeyFor(u), since); err != nil {
			t.Fatal(err)
		}
		want = append(want, doctorInterrupted{URL: u, Since: since})
	}
	got := historySection(historyDoctor(t, c))
	if len(got) != 1 || got[0].Name != "interrupted scrapes" {
		t.Fatalf("checks = %+v", got)
	}
	if !slices.Equal(got[0].Interrupted, want) {
		t.Errorf("interrupted = %+v, want all %d", got[0].Interrupted, n)
	}
	if !strings.Contains(got[0].Detail, "… and 3 more") || strings.Contains(got[0].Detail, "s12.example.com") {
		t.Errorf("the text detail is not capped: %s", got[0].Detail)
	}
	b, _ := json.Marshal(got[0])
	if !strings.Contains(string(b), `"interrupted":[{"url":"https://s00.example.com/s","since":"2026-12-01T10:30:00Z"}`) {
		t.Errorf("json = %s", b)
	}
}

// markFails is a store whose in-flight mark write fails.
type markFails struct{ store.Store }

func (markFails) MarkInFlight(store.StudioKey, time.Time) (bool, error) {
	return false, errors.New("disk full")
}

// A failed mark write never clears a mark an earlier run left: the run reads
// the mark instead, repairs, and leaves the mark for a run that can write.
func TestInFlight_failedMarkWriteKeepsTheEarlierMark(t *testing.T) {
	db, err := store.NewSQLite(filepath.Join(t.TempDir(), "fss.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	url := ifPrefix + "ok/markfail"
	key := store.KeyFor(url)
	if err := db.Save(key, []models.Scene{{ID: "a", SiteID: "inflight", StudioURL: url, Title: "t a", URL: url + "/a", ScrapedAt: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.MarkInFlight(key, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	ifSc.reset("b", "a")
	ctx := context.Background()
	r := scrapeRun{dbPath: "x", workers: 1, preserve: true, skipExport: true}
	if err := r.one(ctx, markFails{db}, scrapeTarget{url: url}, &targetOutcome{}, nil); err != nil {
		t.Fatal(err)
	}
	if k := ifSc.known(); len(k) != 1 || k[0] != 0 {
		t.Errorf("known lookups = %v, want none: the studio was marked, so the run repairs", k)
	}
	if ok, err := db.InFlight(key); err != nil || !ok {
		t.Errorf("mark = %v, %v; want the earlier run's mark kept", ok, err)
	}
}
