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
	if got := identifyErrCode(t, out); got != codeError {
		t.Errorf("code = %q, want %q", got, codeError)
	}
}

func identifyErrCode(t *testing.T, out string) string {
	t.Helper()
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, out)
	}
	return env.Error.Code
}

func TestIdentifyJSONLocalFailureCodes(t *testing.T) {
	videos, jsonFile := identifyFixture(t)
	missing := filepath.Join(t.TempDir(), "absent")
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"missing video dir", []string{missing, "--json", jsonFile}, codeInvalidArgs},
		{"missing --json file", []string{videos, "--json", missing + ".json"}, codeInvalidArgs},
		{"--db with --json", []string{videos, "--json", jsonFile, "--db=" + filepath.Join(t.TempDir(), "x.db")}, codeInvalidArgs},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"identify"}, tc.args...)
			out, err := runGolden(t, append(args, "--format", "json")...)
			if err == nil {
				t.Fatalf("no error: %s", out)
			}
			if got := identifyErrCode(t, out); got != tc.want {
				t.Errorf("code = %q, want %q\n%s", got, tc.want, out)
			}
		})
	}
}

func TestIdentifyJSONReportWriteFailureCode(t *testing.T) {
	videos, jsonFile := identifyFixture(t)
	if err := os.Mkdir(filepath.Join(videos, "fss-report.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := runGolden(t, "identify", videos, "--json", jsonFile, "--apply", "--format", "json")
	if err == nil {
		t.Fatalf("no error: %s", out)
	}
	if got := identifyErrCode(t, out); got != codeError {
		t.Errorf("code = %q, want %q\n%s", got, codeError, out)
	}
}

func writeFailureFixture(t *testing.T) (videos, jsonFile string) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory the process cannot write to")
	}
	videos, jsonFile = identifyFixture(t)
	if err := os.WriteFile(filepath.Join(videos, "Some Other Scene.mp4"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(videos, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(videos, 0o755) })
	return videos, jsonFile
}

func TestIdentifyApplyWriteFailureText(t *testing.T) {
	videos, jsonFile := writeFailureFixture(t)
	out, err := runGolden(t, "identify", videos, "--json", jsonFile, "--apply", "--no-report")
	if err == nil || exitCodeOf(err) != 1 {
		t.Fatalf("err = %v, exit %d, want exit 1", err, exitCodeOf(err))
	}
	if !strings.Contains(out, "FAILED") || !strings.Contains(out, "1 failed") || strings.Contains(out, "SKIP") {
		t.Errorf("output = %s", out)
	}
}

func TestIdentifyApplyWriteFailureJSON(t *testing.T) {
	videos, jsonFile := writeFailureFixture(t)
	out, err := runGolden(t, "identify", videos, "--json", jsonFile, "--apply", "--no-report", "--format", "json")
	if exitCodeOf(err) != 1 {
		t.Fatalf("exit = %d (err %v), want 1", exitCodeOf(err), err)
	}
	var env struct {
		OK     bool `json:"ok"`
		Result struct {
			Stats struct {
				Failed  int `json:"failed"`
				Skipped int `json:"skipped"`
			} `json:"stats"`
			Files []struct {
				File       string `json:"file"`
				Status     string `json:"status"`
				NFOWritten bool   `json:"nfoWritten"`
				WriteError string `json:"writeError"`
			} `json:"files"`
		} `json:"result"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if jerr := json.Unmarshal([]byte(out), &env); jerr != nil {
		t.Fatalf("not JSON: %v\n%s", jerr, out)
	}
	if env.OK || env.Error.Code != codeError || env.Result.Stats.Failed != 1 || env.Result.Stats.Skipped != 0 {
		t.Fatalf("envelope = %+v", env)
	}
	found := false
	for _, f := range env.Result.Files {
		if f.File == "Some Other Scene.mp4" {
			found = true
			if f.Status != "failed" || f.NFOWritten || f.WriteError == "" {
				t.Errorf("file = %+v", f)
			}
		}
	}
	if !found {
		t.Errorf("no entry for Some Other Scene.mp4: %s", out)
	}
}

func TestIdentifyApplyBothWritesFailNamesNFOFirst(t *testing.T) {
	videos, jsonFile := writeFailureFixture(t)
	_, err := runGolden(t, "identify", videos, "--json", jsonFile, "--apply")
	if exitCodeOf(err) != 1 || err == nil {
		t.Fatalf("err = %v, exit %d", err, exitCodeOf(err))
	}
	msg := err.Error()
	i, j := strings.Index(msg, ".nfo file(s) could not be written"), strings.Index(msg, "writing report")
	if i < 0 || j < 0 || i > j {
		t.Errorf("error = %q, want .nfo failures named before the report failure", msg)
	}
}

// subdirFailureFixture makes the .nfo target unwritable while the report
// directory (the root) stays writable.
func subdirFailureFixture(t *testing.T) (videos, jsonFile string) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory the process cannot write to")
	}
	videos, jsonFile = identifyFixture(t)
	sub := filepath.Join(videos, "locked")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "Some Other Scene.mp4"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sub, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sub, 0o755) })
	return videos, jsonFile
}

func TestIdentifyApplyFailedOnlyWritesReportAndReportPath(t *testing.T) {
	videos, jsonFile := subdirFailureFixture(t)
	out, err := runGolden(t, "identify", videos, "--json", jsonFile, "--apply", "--format", "json")
	if exitCodeOf(err) != 1 {
		t.Fatalf("exit = %d (err %v), want 1", exitCodeOf(err), err)
	}
	var env struct {
		Result struct {
			ReportPath string `json:"reportPath"`
			Stats      struct {
				Failed int `json:"failed"`
			} `json:"stats"`
		} `json:"result"`
	}
	if jerr := json.Unmarshal([]byte(out), &env); jerr != nil {
		t.Fatalf("not JSON: %v\n%s", jerr, out)
	}
	if env.Result.Stats.Failed != 1 || env.Result.ReportPath != filepath.Join(videos, "fss-report.txt") {
		t.Errorf("result = %+v", env.Result)
	}
	data, rerr := os.ReadFile(filepath.Join(videos, "fss-report.txt"))
	if rerr != nil {
		t.Fatal(rerr)
	}
	if !strings.Contains(string(data), "## Failed (1)") || !strings.Contains(string(data), "locked") {
		t.Errorf("report = %s", data)
	}
	if code := identifyErrCode(t, out); code != codeError {
		t.Errorf("code = %q", code)
	}
}

func TestIdentifyDryRunOverUnwritableFixtureSucceeds(t *testing.T) {
	videos, jsonFile := subdirFailureFixture(t)
	out, err := runGolden(t, "identify", videos, "--json", jsonFile, "--format", "json")
	if err != nil {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if strings.Contains(out, `"failed"`) && !strings.Contains(out, `"failed":0`) {
		t.Errorf("dry run reported a failure: %s", out)
	}
	if _, serr := os.Stat(filepath.Join(videos, "fss-report.txt")); !os.IsNotExist(serr) {
		t.Errorf("dry run wrote a report: %v", serr)
	}
}
