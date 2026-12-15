package cmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
)

// Two inits racing where hard links are unsupported: exactly one may report
// success, the other must report an existing config, and the file must be the
// winner's.
func TestConfigInitConcurrentWithoutHardLinks(t *testing.T) {
	noHardLinks(t)
	raceConfigInit(t, nil, 30)
}

func TestConfigInitConcurrentOverEmptyConfig(t *testing.T) {
	raceConfigInit(t, []byte{}, 30)
}

// Where the filesystem cannot lock, an empty config is left alone, so the
// race stays single-winner.
func TestConfigInitConcurrentWithoutLocksOrHardLinks(t *testing.T) {
	noHardLinks(t)
	noConfigInitLock(t)
	raceConfigInit(t, nil, 2000)
}

func noConfigInitLock(t *testing.T) {
	t.Helper()
	old := lockConfigInit
	lockConfigInit = func(string) (func(), bool) { return func() {}, false }
	t.Cleanup(func() { lockConfigInit = old })
}

func TestConfigInitWithoutLockKeepsEmptyConfig(t *testing.T) {
	noConfigInitLock(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := createConfigFile(path, []byte("workers: 1\n")); !isExistsErr(err) {
		t.Fatalf("err = %v, want exists", err)
	}
	if got, _ := os.ReadFile(path); len(got) != 0 {
		t.Errorf("empty config replaced: %q", got)
	}
}

// An init that saw the empty config must not remove it while another init
// holds the lock and fills the name.
func TestConfigInitWaitsForAnotherInit(t *testing.T) {
	noHardLinks(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	held, err := store.LockFile(context.Background(), path+".lock", "")
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- createConfigFile(path, []byte("workers: 2\n")) }()
	select {
	case err := <-result:
		t.Fatalf("init returned while the lock was held: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if fi, err := os.Stat(path); err != nil || fi.Size() != 0 {
		t.Fatalf("empty config touched while the lock was held: %v", err)
	}
	if err := os.WriteFile(path, []byte("workers: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = held.Close()
	if err := <-result; !isExistsErr(err) {
		t.Fatalf("err = %v, want exists", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "workers: 1\n" {
		t.Errorf("config overwritten: %q", got)
	}
}

// A contended lock is polled every 100ms, so locked runs stay short.
func raceConfigInit(t *testing.T, existing []byte, iterations int) {
	t.Helper()
	root := t.TempDir()
	for i := range iterations {
		path := filepath.Join(root, strconv.Itoa(i), "config.yaml")
		if existing != nil {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, existing, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		bodies := [2]string{"workers: 1\n", "workers: 2\n"}
		var errs [2]error
		var start, done sync.WaitGroup
		start.Add(1)
		for g := range 2 {
			done.Add(1)
			go func() {
				defer done.Done()
				start.Wait()
				errs[g] = createConfigFile(path, []byte(bodies[g]))
			}()
		}
		start.Done()
		done.Wait()

		winners := 0
		var want string
		for g, err := range errs {
			switch {
			case err == nil:
				winners++
				want = bodies[g]
			case !isExistsErr(err):
				t.Fatalf("iteration %d: unexpected error: %v", i, err)
			}
		}
		if winners != 1 {
			t.Fatalf("iteration %d: %d inits reported success, want 1 (errors %v)", i, winners, errs)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("iteration %d: %v", i, err)
		}
		if string(got) != want {
			t.Fatalf("iteration %d: file %q, want the winner's %q", i, got, want)
		}
	}
}

func isExistsErr(err error) bool {
	var ce *codedError
	return errors.As(err, &ce) && ce.reason == "exists"
}
