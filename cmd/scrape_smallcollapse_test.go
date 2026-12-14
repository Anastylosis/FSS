package cmd

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
)

func TestSmallCollapsed(t *testing.T) {
	cases := []struct {
		name string
		cov  coverage
		want bool
	}{
		{"9 to 1", coverage{stored: 9, seen: 1, fresh: 1}, true},
		{"9 to 5", coverage{stored: 9, seen: 5, fresh: 5}, false},
		{"5 to 2", coverage{stored: 5, seen: 2, fresh: 2}, true},
		{"4 to 2", coverage{stored: 4, seen: 2, fresh: 2}, false},
		{"3 to 2", coverage{stored: 3, seen: 2, fresh: 2}, false},
		{"3 to 1", coverage{stored: 3, seen: 1, fresh: 1}, true},
		{"2 to 0 with 2 new", coverage{stored: 2, seen: 0, fresh: 2, newScenes: 2}, true},
		{"2 to 1", coverage{stored: 2, seen: 1, fresh: 1}, false},
		{"1 to 0 with 1 new", coverage{stored: 1, seen: 0, fresh: 1, newScenes: 1}, false},
		{"incomplete", coverage{stored: 9, seen: 1, fresh: 1, traversal: traversal{incomplete: true}}, false},
		{"stopped early", coverage{stored: 9, seen: 1, fresh: 1, traversal: traversal{stoppedEarly: true}}, false},
		{"fresh 0", coverage{stored: 9}, false},
		{"stored 10", coverage{stored: 10, seen: 1, fresh: 1}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.cov.smallCollapsed(); got != c.want {
				t.Errorf("smallCollapsed() = %v, want %v", got, c.want)
			}
		})
	}
}

func TestGuardsFiredSmallStudio(t *testing.T) {
	cov := coverage{stored: 9, seen: 1, fresh: 1}
	if got := guardsFired(cov, true); !reflect.DeepEqual(got, []string{refusalCoverageCollapse}) {
		t.Errorf("destructive: %v", got)
	}
	if got := guardsFired(cov, false); len(got) != 0 {
		t.Errorf("incremental: %v", got)
	}
}

func storeBytes(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	_ = filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() && filepath.Ext(p) == ".json" {
			b, _ := os.ReadFile(p)
			out[p] = string(b)
		}
		return nil
	})
	return out
}

func TestScrapeOne_smallStudioCollapse(t *testing.T) {
	for _, mode := range []string{"full", "refresh"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			st := store.NewFlat(dir, []string{"json"})
			url, _ := guardStudio(t, "smallc"+mode, st, 9, func(i int, s models.Scene) (models.Scene, bool) { return s, i == 0 })
			before := storeBytes(t, dir)
			full, refresh := mode == "full", mode == "refresh"

			withPrompt(t, false, "")
			_, err := runGuarded(t, st, url, full, refresh, false)
			if exitCodeOf(err) != ExitRefused {
				t.Fatalf("want ExitRefused, got %v", err)
			}
			if !reflect.DeepEqual(before, storeBytes(t, dir)) {
				t.Fatal("store changed by a refused run")
			}

			if _, err := runGuarded(t, st, url, full, refresh, true); err != nil {
				t.Fatal(err)
			}
			got, _ := st.Load(store.KeyFor(url))
			live := 0
			for _, s := range got {
				if s.DeletedAt == nil {
					live++
				}
			}
			if live != 1 {
				t.Errorf("live after --force = %d, want 1", live)
			}
		})
	}
}

func TestScrapeOne_smallStudioLosingOneSaves(t *testing.T) {
	st := store.NewFlat(t.TempDir(), []string{"json"})
	url, _ := guardStudio(t, "smallc3", st, 3, func(i int, s models.Scene) (models.Scene, bool) { return s, i != 0 })
	withPrompt(t, true, "")
	stderr, err := runGuarded(t, st, url, true, false, false)
	if err != nil || guardWarned(stderr) {
		t.Fatalf("err=%v stderr=%q", err, stderr)
	}
	if got, _ := st.Load(store.KeyFor(url)); len(got) != 2 {
		t.Errorf("scenes = %d, want 2", len(got))
	}
}

func TestScrapeJSONSmallStudioCollapseIsRefused(t *testing.T) {
	dir := t.TempDir()
	st := store.NewFlat(dir, []string{"json"})
	url, _ := guardStudio(t, "smallcjson", st, 9, func(i int, s models.Scene) (models.Scene, bool) { return s, i == 0 })
	before := storeBytes(t, dir)
	stdout, _, err := runScrapeCLI(t, "--format", "json", "--full", "--out-dir", dir, url)
	if exitCodeOf(err) != ExitRefused {
		t.Fatalf("want ExitRefused, got %v", err)
	}
	res := jsonLines(t, stdout)[0]["result"].(map[string]any)
	if res["status"] != "refused" || res["refusalReason"] != "coverage_collapse" ||
		!reflect.DeepEqual(res["guardWarnings"], []any{"coverage_collapse"}) {
		t.Errorf("result: %v", res)
	}
	if !reflect.DeepEqual(before, storeBytes(t, dir)) {
		t.Error("store changed")
	}
}
