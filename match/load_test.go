package match

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/models"
)

func TestLoadJSONFilesReportNamesUnparseableFiles(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.json")
	data, _ := json.Marshal(models.StudioFile{Scenes: []models.Scene{scene("1", "site", "One")}})
	if err := os.WriteFile(good, data, 0o644); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}

	scenes, skipped, err := LoadJSONFilesReport([]string{bad, good})
	if err != nil {
		t.Fatal(err)
	}
	if len(scenes) != 1 {
		t.Errorf("got %d scenes, want 1", len(scenes))
	}
	if len(skipped) != 1 || skipped[0].Path != bad || skipped[0].Err == nil {
		t.Errorf("skipped = %+v, want only %s", skipped, bad)
	}
}

// captureStderr runs fn with os.Stderr redirected to a file and returns what
// was written.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	log, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	orig := os.Stderr
	os.Stderr = log
	defer func() { os.Stderr = orig }()
	fn()
	out, _ := os.ReadFile(log.Name())
	return string(out)
}

func TestLoadJSONFilesWarnsOnStderr(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte("[1,2]"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := captureStderr(t, func() {
		if _, err := LoadJSONFiles([]string{bad}); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, "[warn]") || !strings.Contains(out, bad) {
		t.Errorf("stderr = %q, want a warning naming %s", out, bad)
	}
}

func TestLoadJSONDirIgnoresStashImportChangelog(t *testing.T) {
	dir := t.TempDir()
	data, _ := json.Marshal(models.StudioFile{Scenes: []models.Scene{scene("1", "site", "One")}})
	files := map[string][]byte{
		"studio.json":                 data,
		"fss-stashbox-changelog.json": []byte("[1]"),
		"fss-stashbox-changelog.corrupt-20260101-000000.json": []byte("garbage"),
	}
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var scenes []models.Scene
	out := captureStderr(t, func() {
		var err error
		if scenes, err = LoadJSONDir(dir); err != nil {
			t.Error(err)
		}
	})
	if len(scenes) != 1 {
		t.Errorf("got %d scenes, want 1", len(scenes))
	}
	if out != "" {
		t.Errorf("changelog files were reported: %q", out)
	}
}

func TestLoadJSONDirIgnoresCoveImportChangelog(t *testing.T) {
	dir := t.TempDir()
	data, _ := json.Marshal(models.StudioFile{Scenes: []models.Scene{scene("1", "site", "One")}})
	for name, b := range map[string][]byte{
		"studio.json":             data,
		"fss-cove-changelog.json": []byte("[1]"),
		"fss-cove-changelog.corrupt-20260101-000000.json": []byte("garbage"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := captureStderr(t, func() {
		scenes, err := LoadJSONDir(dir)
		if err != nil || len(scenes) != 1 {
			t.Errorf("got %d scenes, %v; want 1", len(scenes), err)
		}
	})
	if out != "" {
		t.Errorf("changelog files were reported: %q", out)
	}
}
