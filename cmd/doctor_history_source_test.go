package cmd

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
)

// scrubRunLog replaces the temporary run-log path in doctor text.
func scrubRunLog(s, dir string) string {
	return strings.ReplaceAll(s, filepath.Join(dir, store.RunLogName), "<out_dir>/fss-runs.jsonl")
}

func TestDoctorHistoryReadsOnlyTheConfiguredStore(t *testing.T) {
	for _, tc := range []struct {
		name    string
		db      func(t *testing.T) *string
		section string // "" when doctor must show no history
	}{
		{"database without runs", func(t *testing.T) *string {
			p := filepath.Join(t.TempDir(), "fss.db")
			createDB(t, &config.Config{DB: &p})
			return &p
		}, ""},
		{"database not created yet", func(t *testing.T) *string {
			p := filepath.Join(t.TempDir(), "fss.db")
			return &p
		}, ""},
		{"flat store", func(*testing.T) *string { return nil }, "fss-runs.jsonl"},
		{"db set empty", func(*testing.T) *string { e := ""; return &e }, "fss-runs.jsonl"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := t.TempDir()
			seedRuns(t, &config.Config{OutDir: out}, ackStudio, flaggedRuns())
			c := &config.Config{OutDir: out, DB: tc.db(t)}
			text := sectionText(doctorText(t, c), "Scrape history:")
			if tc.section == "" {
				if text != "" {
					t.Fatalf("the run log in out_dir was read although a database is configured:\n%s", text)
				}
				return
			}
			want := "  read from " + filepath.Join(out, store.RunLogName) + "\n"
			if !strings.Contains(text, want) {
				t.Fatalf("missing %q in:\n%s", want, text)
			}
		})
	}
}

func TestDoctorHistoryNamesTheDatabase(t *testing.T) {
	p := filepath.Join(t.TempDir(), "fss.db")
	c := &config.Config{OutDir: t.TempDir(), DB: &p}
	seedRuns(t, c, ackStudio, flaggedRuns())
	text := sectionText(doctorText(t, c), "Scrape history:")
	if want := "Scrape history:\n  read from the database " + p + "\n"; !strings.HasPrefix(text, want) {
		t.Fatalf("want prefix %q, got:\n%s", want, text)
	}
}
