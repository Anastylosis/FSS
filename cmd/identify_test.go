package cmd

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/output"
)

func identifyFixture(t *testing.T) (videos, jsonFile string) {
	t.Helper()
	videos = t.TempDir()
	if err := os.WriteFile(filepath.Join(videos, "nothing like it.mp4"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	jsonFile = filepath.Join(t.TempDir(), "studio.json")
	now := time.Now().UTC()
	sf := models.StudioFile{StudioURL: "https://example.com", ScrapedAt: now, SceneCount: 1, Scenes: []models.Scene{{
		ID: "1", SiteID: "ex", StudioURL: "https://example.com", Title: "Some Other Scene",
		URL: "https://example.com/1", ScrapedAt: now,
	}}}
	if err := output.WriteJSON(sf, jsonFile); err != nil {
		t.Fatal(err)
	}
	return videos, jsonFile
}

func TestIdentifyDryRunWritesNoReport(t *testing.T) {
	videos, jsonFile := identifyFixture(t)
	if _, err := runGolden(t, "identify", videos, "--json", jsonFile); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(videos, "fss-report.txt")); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote a report: %v", err)
	}
}

func TestIdentifyApplyWritesReadableReport(t *testing.T) {
	videos, jsonFile := identifyFixture(t)
	if _, err := runGolden(t, "identify", videos, "--json", jsonFile, "--apply"); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(videos, "fss-report.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o644 {
		t.Errorf("report mode = %v, want 0644", fi.Mode().Perm())
	}
}

func TestIdentifyInterruptedExitsInterrupted(t *testing.T) {
	videos, jsonFile := identifyFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	identifyCmd.SetContext(ctx)
	defer identifyCmd.SetContext(context.Background())

	out, err := runGolden(t, "identify", videos, "--json", jsonFile, "--apply")
	if exitCodeOf(err) != ExitInterrupted {
		t.Fatalf("exit code = %d (err %v), want %d", exitCodeOf(err), err, ExitInterrupted)
	}
	if !strings.Contains(out, "Interrupted") {
		t.Errorf("output does not say interrupted:\n%s", out)
	}
	if _, statErr := os.Stat(filepath.Join(videos, "fss-report.txt")); !os.IsNotExist(statErr) {
		t.Errorf("interrupted run wrote a report: %v", statErr)
	}
}
