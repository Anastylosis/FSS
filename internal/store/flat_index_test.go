package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

// Refresh sees files written, rewritten or removed since the last scan.
func TestFlatRefreshSeesChanges(t *testing.T) {
	dir := t.TempDir()
	f := NewFlat(dir, nil)
	a, b := KeyFor("https://a.example.com"), KeyFor("https://b.example.com")
	if err := f.Save(a, []models.Scene{{ID: "1", SiteID: "x", Title: "t", URL: "u", ScrapedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Index(); err != nil {
		t.Fatal(err)
	}
	variant := filepath.Join(dir, "variant.json")
	if err := os.WriteFile(variant, []byte(`{"studioUrl":"https://a.example.com","scenes":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	idx, err := f.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	if got := idx.files[a]; len(got) != 2 {
		t.Fatalf("after a new file: %+v", got)
	}
	if err := os.WriteFile(variant, []byte(`{"studioUrl":"https://b.example.com","scenes":[{}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if idx, err = f.Refresh(); err != nil {
		t.Fatal(err)
	}
	if len(idx.files[a]) != 1 || len(idx.files[b]) != 1 {
		t.Fatalf("after a rewrite: %+v", idx.files)
	}
	if err := os.Remove(variant); err != nil {
		t.Fatal(err)
	}
	if idx, err = f.Refresh(); err != nil {
		t.Fatal(err)
	}
	if len(idx.files[b]) != 0 || len(idx.seen) != 1 {
		t.Errorf("after a removal: %+v", idx.files)
	}
}
