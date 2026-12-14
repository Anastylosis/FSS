package cmd

import (
	"context"
	"encoding/json"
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

// identifyGoldenFixture lays out one video per outcome: exact, substring,
// ambiguous, unmatched, an existing nfo and a shared nfo name. Files are empty
// so ffprobe reports nothing and matching never depends on it.
func identifyGoldenFixture(t *testing.T, thumb string) (videos, jsonFile string) {
	t.Helper()
	videos = t.TempDir()
	for _, name := range []string{
		"Alpha Scene.mp4", "Beta Scene - extra words.mp4", "Twin Title.mp4",
		"nothing like it.mp4", "Gamma Scene.mp4", "Delta Scene.mp4", "Delta Scene.mkv",
		"Epsilon Scene.mp4",
	} {
		p := filepath.Join(videos, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(videos, "Gamma Scene.nfo"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	mk := func(id, title string, day int) models.Scene {
		sc := models.Scene{
			ID: id, SiteID: "ex", StudioURL: "https://example.com", Title: title,
			URL: "https://example.com/" + id, ScrapedAt: now,
			Date: time.Date(2024, 1, day, 0, 0, 0, 0, time.UTC),
		}
		if thumb != "" {
			sc.Thumbnail = thumb + id + ".jpg"
		}
		return sc
	}
	twin := func(sc models.Scene, d int) models.Scene { sc.Duration = d; return sc }
	scenes := []models.Scene{
		mk("1", "Alpha Scene", 1), mk("2", "Beta Scene", 2), twin(mk("3", "Twin Title", 3), 600), twin(mk("4", "Twin Title", 4), 3000),
		mk("5", "Gamma Scene", 5), mk("6", "Delta Scene", 6), mk("7", "Epsilon Scene", 7),
	}
	jsonFile = filepath.Join(t.TempDir(), "studio.json")
	sf := models.StudioFile{StudioURL: "https://example.com", ScrapedAt: now, SceneCount: len(scenes), Scenes: scenes}
	if err := output.WriteJSON(sf, jsonFile); err != nil {
		t.Fatal(err)
	}
	return videos, jsonFile
}

func TestIdentifyJSONInterrupted(t *testing.T) {
	videos, jsonFile := identifyFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	identifyCmd.SetContext(ctx)
	defer identifyCmd.SetContext(context.Background())

	out, err := runGolden(t, "identify", videos, "--json", jsonFile, "--apply", "--format", "json")
	if exitCodeOf(err) != ExitInterrupted {
		t.Fatalf("exit code = %d (err %v), want %d", exitCodeOf(err), err, ExitInterrupted)
	}
	var env struct {
		OK     bool `json:"ok"`
		Result struct {
			Interrupted bool `json:"interrupted"`
		} `json:"result"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if jerr := json.Unmarshal([]byte(out), &env); jerr != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", jerr, out)
	}
	if env.OK || !env.Result.Interrupted || env.Error.Code != codeInterrupted {
		t.Errorf("envelope = %+v", env)
	}
	if _, statErr := os.Stat(filepath.Join(videos, "fss-report.txt")); !os.IsNotExist(statErr) {
		t.Errorf("interrupted run wrote a report: %v", statErr)
	}
}

func TestIdentifyJSONNoVideosIsAnError(t *testing.T) {
	_, jsonFile := identifyFixture(t)
	out, err := runGolden(t, "identify", t.TempDir(), "--json", jsonFile, "--format", "json")
	if err == nil || !strings.Contains(out, `"ok":false`) || !strings.Contains(out, `"result":null`) {
		t.Fatalf("err = %v, out = %s", err, out)
	}
}
