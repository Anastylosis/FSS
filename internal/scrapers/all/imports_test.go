package all

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A scraper package that registers itself but is not blank-imported in all.go
// is invisible to the CLI.
func TestEveryRegisteringScraperIsImported(t *testing.T) {
	src, err := os.ReadFile("all.go")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir("..")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !e.IsDir() || e.Name() == "all" {
			continue
		}
		if !registers(t, filepath.Join("..", e.Name())) {
			continue
		}
		if !strings.Contains(string(src), `internal/scrapers/`+e.Name()+`"`) {
			t.Errorf("%s calls scraper.Register but is not imported in all.go", e.Name())
		}
	}
}

func registers(t *testing.T, dir string) bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "scraper.Register(") {
			return true
		}
	}
	return false
}
