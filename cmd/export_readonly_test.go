package cmd

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestExportLeavesTheDatabaseDirectoryAlone(t *testing.T) {
	dbPath := seedDB(t, "https://export-ro.example.com/studio")
	dir := filepath.Dir(dbPath)
	if err := os.Remove(dbPath + ".migrate.lock"); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := dirListing(t, dir); !slices.Equal(got, []string{"fss.db"}) {
		t.Fatalf("setup left %v", got)
	}

	c := exportCmdFor(t, "--db="+dbPath, "--out-dir", t.TempDir())
	if err := runExport(c, nil); err != nil {
		t.Fatalf("runExport: %v", err)
	}

	if got := dirListing(t, dir); !slices.Equal(got, []string{"fss.db"}) {
		t.Errorf("directory after export = %v, want only fss.db", got)
	}
	if got, _ := os.ReadFile(dbPath); !slices.Equal(got, want) {
		t.Error("export changed the database file")
	}
}
