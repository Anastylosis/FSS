package cmd

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
)

const ackStudio = "https://doctor.example"

var ackEpoch = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

// flaggedRuns is the history of TestDoctorRunHistory with start times, so an
// acknowledgement has a moment to be measured from.
func flaggedRuns() []store.RunRecord {
	full := store.FieldCounts{Title: 100, Date: 100, Tags: 100}
	thin := store.FieldCounts{Title: 30, Date: 30}
	runs := []store.RunRecord{
		{Mode: "refresh", Status: statusSaved, Complete: true, Fresh: 100, Filled: full},
		{Mode: "refresh", Status: statusSaved, Complete: true, Fresh: 100, Filled: full},
		{Mode: "refresh", Status: statusPartial, Fresh: 30, Filled: thin},
		{Mode: "refresh", Status: statusRefused, Reason: refusalCoverageCollapse, Complete: true, Fresh: 30, Filled: thin},
		{Mode: "refresh", Status: statusRefused, Reason: refusalCoverageCollapse, Complete: true, Fresh: 30, Filled: thin},
	}
	for i := range runs {
		runs[i].StartedAt = ackEpoch.Add(time.Duration(i) * time.Hour)
	}
	return runs
}

func ackConfigs(t *testing.T) map[string]*config.Config {
	t.Helper()
	db := filepath.Join(t.TempDir(), "ack.db")
	return map[string]*config.Config{
		"flat":   {OutDir: t.TempDir()},
		"sqlite": {OutDir: t.TempDir(), DB: &db},
	}
}

func seedRuns(t *testing.T, c *config.Config, url string, runs []store.RunRecord) {
	t.Helper()
	createDB(t, c)
	st, done, err := runStoreFor(c, true)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	type recorder interface {
		RecordRun(store.StudioKey, store.RunRecord) error
	}
	for _, r := range runs {
		if err := st.(recorder).RecordRun(store.KeyFor(url), r); err != nil {
			t.Fatal(err)
		}
	}
}

func doctorText(t *testing.T, c *config.Config) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var b strings.Builder
	doctorCore(ctx, c, doctorOpts{w: &b})
	return b.String()
}

func TestDoctorAck(t *testing.T) {
	for name, c := range ackConfigs(t) {
		t.Run(name, func(t *testing.T) {
			seedRuns(t, c, ackStudio, flaggedRuns())
			if res := historyDoctor(t, c); res.AllOK || len(historySection(res)) != 3 {
				t.Fatalf("precondition: %+v", res.Checks)
			}

			res, err := doctorAckCore(c, doctorOpts{ack: []string{ackStudio + "/"}, w: io.Discard}, ackEpoch.Add(24*time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Acknowledged) != 1 || res.Acknowledged[0].StudioURL != ackStudio || len(res.Acknowledged[0].Flags) != 3 {
				t.Fatalf("result = %+v", res)
			}

			hist := historySection(historyDoctor(t, c))
			if len(hist) != 3 {
				t.Fatalf("checks = %+v", hist)
			}
			for _, chk := range hist {
				if !chk.OK || len(chk.Acknowledged) != 1 || !strings.Contains(chk.Detail, "acknowledged: "+ackStudio) {
					t.Errorf("%s should pass with the flag acknowledged: %+v", chk.Name, chk)
				}
			}
			for _, chk := range historyDoctor(t, c).Checks {
				if chk.Section != "Scrape history" && len(chk.Acknowledged) != 0 {
					t.Errorf("%s carries acknowledgements", chk.Name)
				}
			}
			// Only the history checks can be affected by the acknowledgement.
			for _, chk := range historyDoctor(t, c).Checks {
				if chk.Section == "Scrape history" && !chk.OK {
					t.Errorf("%s still fails", chk.Name)
				}
			}
		})
	}
}

// The acknowledgement covers what was seen, not what follows.
func TestDoctorAckDoesNotCoverNewBadRuns(t *testing.T) {
	for name, c := range ackConfigs(t) {
		t.Run(name, func(t *testing.T) {
			seedRuns(t, c, ackStudio, flaggedRuns())
			if _, err := doctorAckCore(c, doctorOpts{ack: []string{ackStudio}}, ackEpoch.Add(24*time.Hour)); err != nil {
				t.Fatal(err)
			}

			seedRuns(t, c, ackStudio, []store.RunRecord{{Mode: "refresh", Status: statusRefused, Reason: refusalCoverageCollapse, Complete: true, Fresh: 30,
				Filled: store.FieldCounts{Title: 30, Date: 30}, StartedAt: ackEpoch.Add(48 * time.Hour)}})
			res := historyDoctor(t, c)
			if res.AllOK {
				t.Fatal("a refused run after the acknowledgement must fail doctor again")
			}
			for _, chk := range historySection(res) {
				if chk.OK || len(chk.Acknowledged) != 0 {
					t.Errorf("%s should flag again: %+v", chk.Name, chk)
				}
			}

			// Acknowledging again covers the new run too.
			if _, err := doctorAckCore(c, doctorOpts{ack: []string{ackStudio}}, ackEpoch.Add(72*time.Hour)); err != nil {
				t.Fatal(err)
			}
			for _, chk := range historySection(historyDoctor(t, c)) {
				if !chk.OK {
					t.Errorf("%s fails after a second acknowledgement: %+v", chk.Name, chk)
				}
			}
		})
	}
}

func TestDoctorAckSurvivesHealthyRun(t *testing.T) {
	c := ackConfigs(t)["flat"]
	seedRuns(t, c, ackStudio, flaggedRuns())
	if _, err := doctorAckCore(c, doctorOpts{ack: []string{ackStudio}}, ackEpoch.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	seedRuns(t, c, ackStudio, []store.RunRecord{{Mode: "incremental", Status: statusSaved, Complete: true, StartedAt: ackEpoch.Add(30 * time.Hour)}})
	for _, chk := range historySection(historyDoctor(t, c)) {
		if !chk.OK {
			t.Errorf("a healthy run after the acknowledgement must not fail %s: %+v", chk.Name, chk)
		}
	}
}

func TestDoctorAckNothingFlaggedAndUnknown(t *testing.T) {
	for name, c := range ackConfigs(t) {
		t.Run(name, func(t *testing.T) {
			seedRuns(t, c, ackStudio, flaggedRuns())
			seedRuns(t, c, "https://healthy.example", []store.RunRecord{{Mode: "full", Status: statusSaved, Complete: true, Fresh: 5, StartedAt: ackEpoch}})

			var out strings.Builder
			res, err := doctorAckCore(c, doctorOpts{ack: []string{"https://healthy.example"}, w: &out}, ackEpoch)
			if err != nil || len(res.Acknowledged) != 0 || len(res.NothingFlagged) != 1 ||
				!strings.Contains(out.String(), "Nothing flagged for https://healthy.example") {
				t.Fatalf("res %+v, err %v, out %q", res, err, out.String())
			}

			// One unknown studio acknowledges nothing, flagged ones included.
			_, err = doctorAckCore(c, doctorOpts{ack: []string{ackStudio, "https://nope.example"}}, ackEpoch)
			if err == nil || toJSONError(err).Code != codeInvalidArgs || !strings.Contains(err.Error(), "https://nope.example") {
				t.Fatalf("err = %v", err)
			}
			st, done, _ := runStoreFor(c, false)
			defer done()
			if acks, err := st.RunAcks(); err != nil || len(acks) != 0 {
				t.Errorf("acks = %+v, err %v", acks, err)
			}
			if historyDoctor(t, c).AllOK {
				t.Error("nothing was acknowledged, so doctor must still fail")
			}
		})
	}
}

func writeConfigOutDir(t *testing.T, outDir string) {
	t.Helper()
	isolateXDG(t)
	path := config.DefaultPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("out_dir: "+outDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestGoldenDoctorAck(t *testing.T) {
	c := &config.Config{OutDir: t.TempDir()}
	writeConfigOutDir(t, c.OutDir)
	seedRuns(t, c, ackStudio, flaggedRuns())
	seedRuns(t, c, "https://healthy.example", []store.RunRecord{{Mode: "full", Status: statusSaved, Complete: true, Fresh: 5, StartedAt: ackEpoch}})

	out, err := runGolden(t, "doctor", "--ack", "https://nope.example", "--format", "json")
	if err == nil || !strings.Contains(out, `"code":"invalid_args"`) || !strings.Contains(out, `"ok":false`) {
		t.Fatalf("unknown studio: %v\n%s", err, out)
	}
	checkGolden(t, "doctor_ack_unknown.json.golden", out)

	out, err = runGolden(t, "doctor", "--ack", ackStudio, "--ack", "https://healthy.example", "--format", "json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	checkGolden(t, "doctor_ack.json.golden", out)

	out, err = runGolden(t, "doctor", "--ack", ackStudio)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "doctor_ack.text.golden", out)

	out, _ = runGolden(t, "doctor", "--format", "json")
	var env struct {
		Result doctorResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	b, _ := json.MarshalIndent(historySection(env.Result), "", "  ")
	checkGolden(t, "doctor_history_acked.json.golden", string(b)+"\n")
	checkGolden(t, "doctor_history_acked.text.golden", scrubRunLog(sectionText(doctorText(t, c), "Scrape history:"), c.OutDir))

	if out, err := runGolden(t, "doctor", "--ack", ackStudio, "--prune", "--format", "json"); err == nil || !strings.Contains(out, `"code":"invalid_args"`) {
		t.Errorf("--ack with --prune: %v\n%s", err, out)
	}
}

// createDB makes the configured database file exist, as a scrape would.
func createDB(t *testing.T, c *config.Config) {
	t.Helper()
	if p, _ := c.DBSetting(); p != "" {
		db, err := store.NewSQLite(config.ResolveDBPath(p))
		if err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
	}
}
