package cmd

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrg/xdg"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/store"
)

// doctorRun executes `fss doctor` with a config file holding yamlBody (none
// when empty) and the egress check pointed at a closed port.
func doctorRun(t *testing.T, yamlBody string, args ...string) (string, error) {
	t.Helper()
	home := t.TempDir()
	if yamlBody != "" && !strings.Contains(yamlBody, "stash:") {
		yamlBody += "stash:\n  url: \"\"\n"
	}
	t.Cleanup(xdg.Reload)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	closed := egressURL
	t.Cleanup(func() { egressURL = closed })
	egressURL = "http://127.0.0.1:1/zen"
	xdg.Reload()
	if yamlBody != "" {
		if err := os.MkdirAll(filepath.Join(home, "fss"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, "fss", "config.yaml"), []byte(yamlBody), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return runGolden(t, append([]string{"doctor"}, args...)...)
}

func doctorStatuses(t *testing.T, out string) (map[string]doctorCheck, map[string]any) {
	t.Helper()
	var env struct {
		OK     bool         `json:"ok"`
		Result doctorResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	m := map[string]doctorCheck{}
	for _, c := range env.Result.Checks {
		if c.OK != (c.Status != statusFail) {
			t.Errorf("%s: ok=%v but status=%q", c.Name, c.OK, c.Status)
		}
		m[c.Name] = c
	}
	return m, map[string]any{"ok": env.OK, "allOk": env.Result.AllOK}
}

func wantStatus(t *testing.T, m map[string]doctorCheck, name, want string) {
	t.Helper()
	if got := m[name].Status; got != want {
		t.Errorf("%s = %q (%s), want %q", name, got, m[name].Detail, want)
	}
}

// Passing runs exit 0 in both modes and differ only in the verdict line.
func TestDoctorWarningsExitZero(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone")
	existingDB := filepath.Join(t.TempDir(), "x.db")
	s, err := store.NewSQLite(existingDB)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	cases := []struct {
		name  string
		yaml  string
		check string
	}{
		{"offline", "out_dir: " + t.TempDir() + "\n", "HTTP egress"},
		{"db only without out_dir", "db: " + existingDB + "\nout_dir: " + missing + "\n", "output directory"},
		{"configured db missing", "db: " + filepath.Join(t.TempDir(), "new.db") + "\nout_dir: " + t.TempDir() + "\n", "SQLite"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := doctorRun(t, tc.yaml, "--format", "json")
			if err != nil {
				t.Fatalf("json mode: %v\n%s", err, out)
			}
			m, env := doctorStatuses(t, out)
			wantStatus(t, m, tc.check, statusWarn)
			if env["ok"] != true || env["allOk"] != true {
				t.Errorf("envelope = %v", env)
			}
			for n, c := range m {
				if c.Status == statusFail {
					t.Errorf("%s failed: %s", n, c.Detail)
				}
			}

			text, err := doctorRun(t, tc.yaml)
			if err != nil {
				t.Fatalf("text mode: %v\n%s", err, text)
			}
			if !strings.Contains(text, "Passed with warnings — see above.") || strings.Contains(text, "FAIL") {
				t.Errorf("text verdict:\n%s", text)
			}
			if !strings.Contains(text, "  "+tc.check) || !strings.Contains(text, " warn") {
				t.Errorf("no warn line:\n%s", text)
			}
		})
	}
}

// Doctor's default Stash URL is not answered here, so the missing-config case
// runs the core with an empty Stash setting rather than the full command.
func TestDoctorNoConfigFileWarns(t *testing.T) {
	t.Cleanup(xdg.Reload)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	xdg.Reload()
	closed := egressURL
	t.Cleanup(func() { egressURL = closed })
	egressURL = "http://127.0.0.1:1/zen"

	res := doctorCore(context.Background(), &config.Config{OutDir: t.TempDir()}, doctorOpts{})
	if !res.AllOK || !res.hasWarnings() {
		t.Errorf("allOk=%v warnings=%v", res.AllOK, res.hasWarnings())
	}
	for _, c := range res.Checks {
		if c.Name == "config file" && (c.Status != statusWarn || !c.OK) {
			t.Errorf("config file = %+v", c)
		}
	}
}

// A database that exists but cannot be opened is a failure everywhere it is
// used, not "no database".
func TestDoctorDatabaseOpenErrorFails(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "bad.db")
	if err := os.WriteFile(bad, []byte(strings.Repeat("this is not a sqlite file ", 100)), 0o644); err != nil {
		t.Fatal(err)
	}
	yaml := "db: " + bad + "\nout_dir: " + t.TempDir() + "\n"

	out, err := doctorRun(t, yaml, "--format", "json")
	if err == nil || exitCodeOf(err) != ExitFailure {
		t.Fatalf("json err = %v, want exit 1", err)
	}
	m, env := doctorStatuses(t, out)
	for _, n := range []string{"store contents", "junction foreign keys", "vocabulary"} {
		wantStatus(t, m, n, statusFail)
		if strings.Contains(m[n].Detail, "no database") {
			t.Errorf("%s hides the error: %q", n, m[n].Detail)
		}
	}
	if env["ok"] != false || env["allOk"] != false {
		t.Errorf("envelope = %v", env)
	}

	text, err := doctorRun(t, yaml)
	if err == nil || exitCodeOf(err) != ExitFailure || !strings.Contains(text, "Some checks failed — see above.") {
		t.Errorf("text: err=%v\n%s", err, text)
	}
}

// What the operator configured stays a failure.
func TestDoctorConfiguredFailuresStayFailures(t *testing.T) {
	t.Run("stash", func(t *testing.T) {
		out, err := doctorRun(t, "out_dir: "+t.TempDir()+"\nstash:\n  url: http://127.0.0.1:1\n", "--format", "json")
		if err == nil || exitCodeOf(err) != ExitFailure {
			t.Fatalf("err = %v", err)
		}
		m, _ := doctorStatuses(t, out)
		wantStatus(t, m, "stash connection", statusFail)
	})
	t.Run("missing out_dir without a database", func(t *testing.T) {
		out, err := doctorRun(t, "out_dir: "+filepath.Join(t.TempDir(), "gone")+"\n", "--format", "json")
		if err == nil {
			t.Fatal("want failure")
		}
		m, _ := doctorStatuses(t, out)
		wantStatus(t, m, "output directory", statusFail)
	})
}

func TestDoctorUnreachable(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"dial", &net.OpError{Op: "dial", Err: errors.New("refused")}, true},
		{"dns", &net.DNSError{Err: "no such host", Name: "api.github.com"}, true},
		{"timeout", context.DeadlineExceeded, true},
		{"github answered", &httpx.StatusError{StatusCode: 403}, false},
		{"rate limited after retries", errors.Join(&httpx.StatusError{StatusCode: 429}), false},
		{"bad certificate", x509.UnknownAuthorityError{}, false},
		{"other", errors.New("malformed"), false},
		{"cancelled", context.Canceled, false},
	}
	for _, tc := range cases {
		if got := unreachable(tc.err); got != tc.want {
			t.Errorf("%s: unreachable = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDoctorKnowsTheDefaultStashURL(t *testing.T) {
	if c := config.Defaults(); c.Stash.URL != defaultStashURL {
		t.Fatalf("config default Stash URL is %q, doctor assumes %q", c.Stash.URL, defaultStashURL)
	}
}
