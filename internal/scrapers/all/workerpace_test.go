package all

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// paceExempt lists packages that fan out with goroutines yet issue no per-item
// request that needs `--delay`.
var paceExempt = map[string]string{}

// A worker pool that never calls Pace ignores `--delay`: every worker fires as
// fast as the origin answers.
func TestWorkerPoolsPace(t *testing.T) {
	entries, err := os.ReadDir("..")
	if err != nil {
		t.Fatal(err)
	}
	var flagged []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		files, _ := filepath.Glob(filepath.Join("..", e.Name(), "*.go"))
		pool, paced := false, false
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			src := string(b)
			if strings.Contains(src, "sync.WaitGroup") || strings.Contains(src, "errgroup.") {
				pool = true
			}
			if strings.Contains(src, "Pace(") {
				paced = true
			}
		}
		if !pool || paced {
			continue
		}
		if _, ok := paceExempt[e.Name()]; ok {
			continue
		}
		flagged = append(flagged, e.Name())
	}
	sort.Strings(flagged)
	for _, n := range flagged {
		t.Errorf("%s runs goroutines (sync.WaitGroup/errgroup) but never calls scraper.Pace; "+
			"pace each request or add it to paceExempt with a reason", n)
	}
	for n := range paceExempt {
		if _, err := os.Stat(filepath.Join("..", n)); err != nil {
			t.Errorf("paceExempt lists %s, which does not exist", n)
		}
	}
}
