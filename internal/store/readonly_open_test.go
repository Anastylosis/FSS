package store

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func roScenes(n int, title string) []models.Scene {
	scenes := make([]models.Scene, n)
	for i := range scenes {
		scenes[i] = models.Scene{ID: fmt.Sprint(i), SiteID: "x", Title: title, ScrapedAt: time.Unix(1700000000, 0).UTC()}
	}
	return scenes
}

// cleanDB returns a closed, checkpointed database alone in its directory.
func cleanDB(t *testing.T) (dir, path string, key StudioKey) {
	t.Helper()
	dir = t.TempDir()
	path = filepath.Join(dir, "fss.db")
	key = KeyFor("https://www.example.com")
	s, err := NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Save(key, roScenes(3, "a")); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path + ".migrate.lock"); err != nil {
		t.Fatal(err)
	}
	if got := dirNames(t, dir); !slices.Equal(got, []string{"fss.db"}) {
		t.Fatalf("setup left %v", got)
	}
	return dir, path, key
}

func TestOpenSQLiteExistingLeavesNoSidecars(t *testing.T) {
	dir, path, key := cleanDB(t)
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	r, err := OpenSQLiteExisting(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.Load(key); err != nil || len(got) != 3 {
		t.Fatalf("Load = %d scenes, %v", len(got), err)
	}
	if err := r.Save(key, nil); err == nil {
		t.Error("a read-only open accepted a write")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}

	if got := dirNames(t, dir); !slices.Equal(got, []string{"fss.db"}) {
		t.Errorf("directory after a read = %v, want only fss.db", got)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, want) {
		t.Error("the database file changed")
	}
}

// A writer that has not checkpointed (still running, or killed) keeps its
// commits in the -wal; a reader must see them.
func TestOpenSQLiteExistingReadsUncheckpointedWAL(t *testing.T) {
	_, path, key := cleanDB(t)
	w, err := NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	if err := w.Save(key, roScenes(5, "b")); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path + "-wal"); err != nil || fi.Size() == 0 {
		t.Fatalf("expected a non-empty -wal: %v", err)
	}

	// A copy of the files as a killed writer leaves them.
	crashed := filepath.Join(t.TempDir(), "fss.db")
	for _, suffix := range []string{"", "-wal"} {
		b, err := os.ReadFile(path + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(crashed+suffix, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for name, p := range map[string]string{"live writer": path, "killed writer": crashed} {
		t.Run(name, func(t *testing.T) {
			r, err := OpenSQLiteExisting(p)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = r.Close() }()
			got, err := r.Load(key)
			if err != nil || len(got) != 5 || got[0].Title != "b" {
				t.Fatalf("Load = %d scenes, %v; want the 5 uncheckpointed scenes", len(got), err)
			}
		})
	}
	// Closing last, the reader checkpoints the killed writer's commits into
	// the file, as any SQLite connection would, and removes the sidecars.
	if got := dirNames(t, filepath.Dir(crashed)); !slices.Equal(got, []string{"fss.db"}) {
		t.Errorf("after reading a killed writer's WAL: %v", got)
	}
	r2, err := OpenSQLiteImmutable(crashed)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r2.Load(key); err != nil || len(got) != 5 {
		t.Errorf("checkpointed file holds %d scenes, %v; want 5", len(got), err)
	}
	_ = r2.Close()

	// Commits made after the reader opened are seen by its next read.
	r, err := OpenSQLiteExisting(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if err := w.Save(key, roScenes(2, "c")); err != nil {
		t.Fatal(err)
	}
	if got, err := r.Load(key); err != nil || len(got) != 2 || got[0].Title != "c" {
		t.Fatalf("Load after a later commit = %d scenes, %v; want 2", len(got), err)
	}
}

// Every Load sees one whole save, and the writer never fails because of readers.
func TestOpenSQLiteExistingBesideAWriter(t *testing.T) {
	_, path, key := cleanDB(t)
	w, err := NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })

	var wg sync.WaitGroup
	done := make(chan struct{})
	var writeErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(done)
		for i := 0; i < 15; i++ {
			if writeErr = w.Save(key, roScenes(100, fmt.Sprint(i))); writeErr != nil {
				return
			}
		}
	}()
	for reads := 0; ; reads++ {
		select {
		case <-done:
			wg.Wait()
			if writeErr != nil {
				t.Fatalf("writer: %v", writeErr)
			}
			if reads == 0 {
				t.Log("writer finished before any read")
			}
			return
		default:
		}
		r, err := OpenSQLiteExisting(path)
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.Load(key)
		_ = r.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, sc := range got {
			if sc.Title != got[0].Title {
				t.Fatalf("one Load mixed saves %q and %q", got[0].Title, sc.Title)
			}
		}
	}
}

// A reader that closes last runs the close-time checkpoint; a writer opening
// at that moment must still succeed.
func TestOpenSQLiteExistingBesideWritersOpeningAndClosing(t *testing.T) {
	_, path, key := cleanDB(t)
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 30; i++ {
			w, err := NewSQLite(path)
			if err != nil {
				done <- err
				return
			}
			err = w.Save(key, roScenes(20, fmt.Sprint(i)))
			if cerr := w.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("writer: %v", err)
			}
			return
		default:
		}
		r, err := OpenSQLiteExisting(path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = r.Load(key)
		if cerr := r.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			t.Fatalf("reader: %v", err)
		}
	}
}

func TestOpenSQLiteExistingInReadOnlyDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permissions do not stop file creation on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir, path, key := cleanDB(t)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	r, err := OpenSQLiteExisting(path)
	if err != nil {
		t.Fatalf("open in a read-only directory: %v", err)
	}
	got, err := r.Load(key)
	_ = r.Close()
	if err != nil || len(got) != 3 {
		t.Fatalf("Load = %d scenes, %v", len(got), err)
	}
	if got := dirNames(t, dir); !slices.Equal(got, []string{"fss.db"}) {
		t.Errorf("directory after a read = %v", got)
	}
}

// walInReadOnlyDir returns a read-only directory holding a database whose 5
// scenes are only in the -wal, as a killed writer leaves it.
func walInReadOnlyDir(t *testing.T) (dir, path string, key StudioKey) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("directory permissions do not stop file creation on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	_, live, key := cleanDB(t)
	w, err := NewSQLite(live)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	if err := w.Save(key, roScenes(5, "b")); err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	path = filepath.Join(dir, "fss.db")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		b, err := os.ReadFile(live + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path+suffix, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	return dir, path, key
}

// With -wal and -shm present in an unwritable directory, the reader sees the
// commits that exist only in the WAL. The first, read-write open already
// succeeds here, so this does not reach OpenSQLiteExisting's mode=ro fallback.
func TestOpenSQLiteExistingReadsWALInReadOnlyDirectory(t *testing.T) {
	_, path, key := walInReadOnlyDir(t)
	r, err := OpenSQLiteExisting(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = r.Close() }()
	if got, err := r.Load(key); err != nil || len(got) != 5 || got[0].Title != "b" {
		t.Fatalf("Load = %d scenes, %v; want the 5 scenes only in the WAL", len(got), err)
	}
}

// Pins today's behaviour: with a -wal but no -shm, an unwritable directory
// cannot be opened (SQLITE_CANTOPEN from the first open). It must fail loudly; returning the 3 checkpointed scenes would be a
// silent stale read.
func TestOpenSQLiteExistingWALWithoutSHMInReadOnlyDirectoryErrors(t *testing.T) {
	dir, path, key := walInReadOnlyDir(t)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path + "-shm"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	r, err := OpenSQLiteExisting(path)
	if err == nil {
		got, _ := r.Load(key)
		_ = r.Close()
		t.Fatalf("open succeeded (Load saw %d scenes); want an error, never a stale read", len(got))
	}
	t.Logf("open error: %v", err)
}
