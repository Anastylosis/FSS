package cmd

import (
	"context"
	"os"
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

func assertAbsent(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("doctor created %s (err=%v)", p, err)
		}
	}
}

func TestDoctorCreatesNothing(t *testing.T) {
	t.Run("missing database and parent", func(t *testing.T) {
		parent := filepath.Join(t.TempDir(), "absent")
		db := filepath.Join(parent, "fss.db")
		doctorText(t, &config.Config{OutDir: t.TempDir(), DB: &db})
		assertAbsent(t, db, db+"-wal", db+"-shm", db+".lock", db+"-journal", parent)
	})
	t.Run("missing out_dir", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "absent")
		doctorText(t, &config.Config{OutDir: out})
		assertAbsent(t, out, filepath.Join(out, store.RunLogName), filepath.Join(out, store.RunLogName+".lock"))
	})
}

// A database that exists but cannot be opened fails its checks, and the
// history section is left out rather than reported.
func TestDoctorUnopenableDatabaseHasNoHistory(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "bad.db")
	if err := os.WriteFile(bad, []byte(strings.Repeat("this is not a sqlite file ", 100)), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &config.Config{OutDir: t.TempDir(), DB: &bad}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var b strings.Builder
	res := doctorCore(ctx, c, doctorOpts{w: &b})
	for _, ck := range res.Checks {
		if ck.Name == "store contents" && ck.Status != statusFail {
			t.Errorf("store contents = %s (%s), want fail", ck.Status, ck.Detail)
		}
	}
	if len(historySection(res)) != 0 {
		t.Errorf("history checks present: %+v", historySection(res))
	}
	if text := sectionText(b.String(), "Scrape history:"); text != "" {
		t.Errorf("history section shown:\n%s", text)
	}
}
