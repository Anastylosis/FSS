package cmd

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// docs/usage.md promises that a lookup writes nothing.
func TestScenesLeavesTheDatabaseDirectoryAlone(t *testing.T) {
	isolateConfig(t)
	dbPath := seedDB(t, "https://scenes-ro.example.com/studio")
	dir := filepath.Dir(dbPath)
	if err := os.Remove(dbPath + ".migrate.lock"); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := runGolden(t, "scenes", "--db="+dbPath, "--title", "a", "--from-performer", "Irene Adler"); err != nil {
		t.Fatalf("scenes: %v", err)
	}

	if got := dirListing(t, dir); !slices.Equal(got, []string{"fss.db"}) {
		t.Errorf("directory after scenes = %v, want only fss.db", got)
	}
	if got, _ := os.ReadFile(dbPath); !slices.Equal(got, want) {
		t.Error("scenes changed the database file")
	}
}
