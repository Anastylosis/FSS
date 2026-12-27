package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
)

func ifForgetOpts(e *mktEnv, urls ...string) forgetOpts {
	db := e.dbPath()
	return forgetOpts{urls: urls, db: &db, outDir: e.dir}
}

func ifMarkAt(t *testing.T, e *mktEnv, url string) time.Time {
	t.Helper()
	st, closeSt := e.open()
	defer closeSt()
	marks, err := st.InFlightStudios()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range marks {
		if m.StudioURL == store.KeyFor(url).String() {
			return m.Since
		}
	}
	return time.Time{}
}

func ifForget(t *testing.T, e *mktEnv, url string) string {
	t.Helper()
	o := ifForgetOpts(e, url)
	o.apply = true
	res, err := forgetCore(context.Background(), nil, o)
	if err != nil {
		t.Fatal(err)
	}
	return res.Trash
}

func ifRestore(t *testing.T, e *mktEnv) forgetResult {
	t.Helper()
	o := ifForgetOpts(e)
	o.restore, o.apply = true, true
	res, err := forgetCore(context.Background(), nil, o)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Restore.Studios) != 1 || res.Restore.Studios[0].Status != forgetRestored {
		t.Fatalf("restore = %+v", res.Restore.Studios)
	}
	return res
}

// A studio cut off, forgotten and restored is partial again: it comes back
// marked, with the mark's time, and its next incremental run is a repair.
func TestForgetRestoreKeepsTheMark(t *testing.T) {
	for _, k := range rekeyKinds {
		t.Run(k.name, func(t *testing.T) {
			forgetEnv(t)
			e := &mktEnv{t: t, sqlite: k.sqlite, dir: t.TempDir()}
			url := ifPrefix + "ok/kept"
			ifSeed(t, e, url, "new1")
			st, closeSt := e.open()
			since := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
			if _, err := st.MarkInFlight(store.KeyFor(url), since); err != nil {
				t.Fatal(err)
			}
			closeSt()

			ifForget(t, e, url)
			if ifMarked(t, e, url) {
				t.Fatal("forget left the mark")
			}
			ifRestore(t, e)
			if got := ifMarkAt(t, e, url); !got.Equal(since) {
				t.Fatalf("mark after restore = %v, want %v", got, since)
			}

			ifSc.reset("new1", "mid", "old")
			if res := e.run(nil, url); res.code != 0 {
				t.Fatalf("exit %d: %v", res.code, res.err)
			}
			if kn := ifSc.known(); len(kn) != 1 || kn[0] != 0 {
				t.Errorf("known lookups = %v, want none (a repair)", kn)
			}
			if got := ifIDs(t, e, url); !slices.Equal(got, []string{"mid", "new1", "old"}) {
				t.Errorf("stored = %v", got)
			}
			if ifMarked(t, e, url) {
				t.Error("mark left after the repair")
			}
		})
	}
}

// An unmarked studio comes back unmarked, and so does one marked after the
// forget while it was absent.
func TestForgetRestoreUnmarkedStaysUnmarked(t *testing.T) {
	for _, k := range rekeyKinds {
		for _, late := range []bool{false, true} {
			name := k.name
			if late {
				name += "/marked after the forget"
			}
			t.Run(name, func(t *testing.T) {
				forgetEnv(t)
				e := &mktEnv{t: t, sqlite: k.sqlite, dir: t.TempDir()}
				url := ifPrefix + "ok/plain"
				ifSeed(t, e, url, "a")
				ifForget(t, e, url)
				if late {
					ifMark(t, e, url)
				}
				ifRestore(t, e)
				if ifMarked(t, e, url) {
					t.Error("restored studio is marked")
				}
				ifSc.reset("a")
				if res := e.run(nil, url); res.code != 0 {
					t.Fatalf("exit %d", res.code)
				}
				if kn := ifSc.known(); len(kn) != 1 || kn[0] == 0 {
					t.Errorf("known lookups = %v, want an incremental run", kn)
				}
			})
		}
	}
}

// Trash written before the mark was recorded has no such field, and a build
// that reads it ignores the field it does not know: both restore unmarked.
func TestForgetRestoreFromTrashWithoutTheField(t *testing.T) {
	for _, k := range rekeyKinds {
		t.Run(k.name, func(t *testing.T) {
			forgetEnv(t)
			e := &mktEnv{t: t, sqlite: k.sqlite, dir: t.TempDir()}
			url := ifPrefix + "ok/old"
			ifSeed(t, e, url, "a")
			ifMark(t, e, url)
			trash := ifForget(t, e, url)

			path := filepath.Join(trash, trashManifestName)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]any
			if err := json.Unmarshal(data, &m); err != nil {
				t.Fatal(err)
			}
			entries := m["studios"].([]any)
			if _, ok := entries[0].(map[string]any)["inFlight"]; !ok {
				t.Fatal("the manifest does not record the mark")
			}
			delete(entries[0].(map[string]any), "inFlight")
			data, _ = json.Marshal(m)
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}

			ifRestore(t, e)
			if ifMarked(t, e, url) {
				t.Error("trash without the field restored a mark")
			}
		})
	}
}

// --all keeps a copy of the whole database; the entry still carries the mark.
func TestForgetAllRestoreKeepsTheMark(t *testing.T) {
	forgetEnv(t)
	e := &mktEnv{t: t, sqlite: true, dir: t.TempDir()}
	url := ifPrefix + "ok/all"
	ifSeed(t, e, url, "a")
	ifMark(t, e, url)
	o := ifForgetOpts(e)
	o.all, o.apply, o.yes = true, true, true
	if _, err := forgetCore(context.Background(), nil, o); err != nil {
		t.Fatal(err)
	}
	if ifMarked(t, e, url) {
		t.Fatal("--all left the mark")
	}
	ifRestore(t, e)
	if !ifMarked(t, e, url) {
		t.Error("restore of an --all trash lost the mark")
	}
}

// dirState lists everything under dir with its size, so a read that creates or
// rewrites anything shows.
func dirState(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if fi.IsDir() {
			// A directory's own mtime moves with files that came and went.
			out = append(out, p)
			return nil
		}
		out = append(out, fmt.Sprintf("%s %d %v", p, fi.Size(), fi.ModTime().UnixNano()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func statusOf(res forgetResult, url string) string {
	for _, s := range res.Studios {
		if s.URL == store.KeyFor(url).String() {
			return s.Status
		}
	}
	return ""
}

// A studio with only a mark (killed before its first save) can be forgotten
// by URL: the dry run says so and changes nothing, --apply clears the mark
// and writes no trash.
func TestForgetClearsAnOrphanMark(t *testing.T) {
	for _, k := range rekeyKinds {
		t.Run(k.name, func(t *testing.T) {
			root := forgetEnv(t)
			e := &mktEnv{t: t, sqlite: k.sqlite, dir: t.TempDir()}
			url := ifPrefix + "ok/orphan"
			if k.sqlite {
				// The database must exist: forget never creates one.
				ifSeed(t, e, ifPrefix+"ok/other", "a")
			}
			ifMark(t, e, url)
			before := dirState(t, e.dir)

			o := ifForgetOpts(e, url)
			res, err := forgetCore(context.Background(), nil, o)
			if err != nil {
				t.Fatalf("dry run: %v", err)
			}
			if got := statusOf(res, url); got != forgetWouldClearMark {
				t.Fatalf("dry run status %q: %+v", got, res.Studios)
			}
			if after := dirState(t, e.dir); !slices.Equal(before, after) {
				t.Errorf("the dry run changed the store:\n%v\n%v", before, after)
			}
			if !ifMarked(t, e, url) {
				t.Fatal("the dry run cleared the mark")
			}

			o.apply = true
			res, err = forgetCore(context.Background(), nil, o)
			if err != nil {
				t.Fatalf("apply: %v", err)
			}
			if got := statusOf(res, url); got != forgetMarkCleared || res.Trash != "" {
				t.Errorf("apply status %q, trash %q", got, res.Trash)
			}
			if ifMarked(t, e, url) {
				t.Error("the mark is still there")
			}
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Errorf("a trash root was made: %v", err)
			}
			if k.sqlite && !slices.Equal(ifIDs(t, e, ifPrefix+"ok/other"), []string{"a"}) {
				t.Error("the other studio changed")
			}
		})
	}
}

// An orphan mark beside a studio that is stored: both are handled, and the
// trash holds only the stored one.
func TestForgetOrphanMarkBesideAStoredStudio(t *testing.T) {
	for _, k := range rekeyKinds {
		t.Run(k.name, func(t *testing.T) {
			forgetEnv(t)
			e := &mktEnv{t: t, sqlite: k.sqlite, dir: t.TempDir()}
			stored, orphan := ifPrefix+"ok/stored", ifPrefix+"ok/orphan"
			ifSeed(t, e, stored, "a")
			ifMark(t, e, orphan)
			o := ifForgetOpts(e, stored, orphan, ifPrefix+"ok/absent")
			o.apply = true
			res, err := forgetCore(context.Background(), nil, o)
			if err != nil {
				t.Fatal(err)
			}
			if statusOf(res, stored) != forgetRemoved || statusOf(res, orphan) != forgetMarkCleared || statusOf(res, ifPrefix+"ok/absent") != forgetNotFound {
				t.Errorf("studios = %+v", res.Studios)
			}
			if res.Totals.Studios != 1 || res.Totals.NotFound != 1 {
				t.Errorf("totals = %+v", res.Totals)
			}
			if ifMarked(t, e, orphan) {
				t.Error("orphan mark kept")
			}
		})
	}
}

// --all on a store holding only orphan marks reaches them instead of
// stopping at "nothing to forget".
func TestForgetAllClearsOnlyOrphanMarks(t *testing.T) {
	for _, k := range rekeyKinds {
		t.Run(k.name, func(t *testing.T) {
			root := forgetEnv(t)
			e := &mktEnv{t: t, sqlite: k.sqlite, dir: t.TempDir()}
			a, b := ifPrefix+"ok/a", ifPrefix+"ok/b"
			ifMark(t, e, a)
			ifMark(t, e, b)
			before := dirState(t, e.dir)
			o := ifForgetOpts(e)
			o.all = true
			res, err := forgetCore(context.Background(), nil, o)
			if err != nil {
				t.Fatalf("dry run: %v", err)
			}
			if statusOf(res, a) != forgetWouldClearMark || statusOf(res, b) != forgetWouldClearMark {
				t.Fatalf("studios = %+v", res.Studios)
			}
			if after := dirState(t, e.dir); !slices.Equal(before, after) {
				t.Errorf("the dry run changed the store:\n%v\n%v", before, after)
			}

			o.apply, o.yes = true, true
			res, err = forgetCore(context.Background(), nil, o)
			if err != nil {
				t.Fatalf("apply: %v", err)
			}
			if statusOf(res, a) != forgetMarkCleared || res.Trash != "" || res.Database != nil && res.Database.Copy != "" {
				t.Errorf("result = %+v", res)
			}
			if ifMarked(t, e, a) || ifMarked(t, e, b) {
				t.Error("a mark is left")
			}
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Errorf("a trash root was made: %v", err)
			}
		})
	}
}

// A studio stored again between the preview and the delete keeps its mark:
// the scrape that stored it may be the cut-off one, and clearing the mark
// would make its next run stop early at the stored scenes for ever.
func TestForgetAllKeepsTheMarkOfAStudioStoredAgain(t *testing.T) {
	for _, k := range rekeyKinds {
		t.Run(k.name, func(t *testing.T) {
			forgetEnv(t)
			e := &mktEnv{t: t, sqlite: k.sqlite, dir: t.TempDir()}
			stored, again := ifPrefix+"ok/stored", ifPrefix+"ok/again"
			ifSeed(t, e, stored, "a")
			ifMark(t, e, again)
			forgetTestHook = func(int) { ifSeed(t, e, again, "x", "y") }
			o := ifForgetOpts(e)
			o.all, o.apply, o.yes = true, true, true
			res, err := forgetCore(context.Background(), nil, o)
			// not_removed means a non-zero exit, here as everywhere.
			if err == nil || exitCodeOf(err) != ExitFailure || toJSONError(err).Code != codeError {
				t.Errorf("exit %d: %v", exitCodeOf(err), err)
			}
			if !ifMarked(t, e, again) {
				t.Error("the mark of a studio stored again was cleared")
			}
			if got := ifIDs(t, e, again); !slices.Equal(got, []string{"x", "y"}) {
				t.Errorf("stored again = %v", got)
			}
			if got := statusOf(res, again); got != forgetNotRemoved {
				t.Errorf("status %q", got)
			}
			if ifMarked(t, e, stored) || len(ifIDs(t, e, stored)) != 0 {
				t.Error("the stored studio survived")
			}
		})
	}
}

// forget <url> --apply on a studio holding only a mark, stored again before
// the clear, keeps the mark and fails like any studio not removed.
func TestForgetMarkOnlyStoredAgainFails(t *testing.T) {
	forgetEnv(t)
	dir, flat := flatStore(t)
	key := store.KeyFor(targetURL)
	if _, err := flat.MarkInFlight(key, forgetClock); err != nil {
		t.Fatal(err)
	}
	lock, err := flat.Lock(key)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		res forgetResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := forgetCore(context.Background(), nil, forgetOpts{urls: []string{targetURL}, db: noDB(), outDir: dir, apply: true})
		done <- result{res, err}
	}()
	time.Sleep(300 * time.Millisecond)
	writeInventoryFile(t, dir, "again.json", targetURL, 1)
	_ = lock.Close()
	r := <-done
	if r.err == nil || exitCodeOf(r.err) != ExitFailure || len(r.res.Studios) != 1 || r.res.Studios[0].Status != forgetNotRemoved || r.res.Studios[0].Error == "" {
		t.Errorf("exit %d, %+v: %v", exitCodeOf(r.err), r.res.Studios, r.err)
	}
	if m, _ := flat.InFlight(key); !m {
		t.Error("the mark was cleared")
	}
}
