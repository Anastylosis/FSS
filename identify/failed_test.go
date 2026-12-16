package identify

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/match"
)

func TestSummarizeCountsFailedOnce(t *testing.T) {
	results := []Result{
		{Confidence: match.MatchExact, Scene: &match.MergedScene{}},
		{Confidence: match.MatchExact, Scene: &match.MergedScene{}, Failed: true, WriteError: errors.New("denied")},
		{Confidence: match.MatchNone},
	}
	s := Summarize(results)
	if s.Failed != 1 || s.Matched != 1 || s.Skipped != 0 || s.Unmatched != 1 || s.Total != 3 {
		t.Errorf("stats = %+v", s)
	}
}

func TestWriteReportListsFailed(t *testing.T) {
	dir := t.TempDir()
	results := []Result{
		{VideoPath: filepath.Join(dir, "sub", "broken.mp4"), Confidence: match.MatchExact, Scene: &match.MergedScene{}, Failed: true, WriteError: errors.New("permission denied")},
		{VideoPath: filepath.Join(dir, "fine.mp4"), Confidence: match.MatchExact, Scene: &match.MergedScene{}},
	}
	if err := WriteReport(dir, results); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "fss-report.txt"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	if !strings.Contains(s, "## Failed (1)") || !strings.Contains(s, filepath.Join("sub", "broken.mp4")+" (permission denied)") {
		t.Errorf("report = %s", s)
	}
	if strings.Contains(s, "Skipped") || strings.Contains(s, "fine.mp4") {
		t.Errorf("report lists more than the failure:\n%s", s)
	}
}
