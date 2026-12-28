package cmd

import (
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

func TestGoldenCoveImportDryRun(t *testing.T) {
	dir := t.TempDir()
	writeScenesFile(t, dir, "s.json", "https://example.com", []models.Scene{{
		ID: "1", SiteID: "example", StudioURL: "https://example.com", Title: "Some Title",
		URL: "https://example.com/1", Performers: []string{"Jane"}, Tags: []string{"Tag One"},
		ScrapedAt: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
	}})
	f := newFakeCove(t)
	f.addVideo(7, "Some Title.mp4", nil)
	args := []string{"cove", "import", "--dir", dir, "--url", f.srv.URL, "--tag", "fss-imported", "--resolution-tags=false"}

	out, err := runGolden(t, args...)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "cove_import.text.golden", normalizeOut(out, dir))
	out, err = runGolden(t, append(args, "--format", "json")...)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "cove_import.json.golden", normalizeOut(out, dir))
}
