package cmd

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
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
	orig := cfg // the command loads its own
	t.Cleanup(func() { cfg = orig })
	home := t.TempDir()
	if yamlBody != "" && !strings.Contains(yamlBody, "stash:") {
		yamlBody += "stash:\n  url: \"\"\n"
	}
	if yamlBody != "" && !strings.Contains(yamlBody, "cove:") {
		yamlBody += "cove:\n  url: \"\"\n"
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

func stashConfigFrom(t *testing.T, yml string) *config.Config {
	t.Helper()
	c, err := config.Parse([]byte(yml), "test.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestStashIsBuiltInDefault(t *testing.T) {
	cases := []struct {
		name string
		yml  string
		want bool
	}{
		{"nothing set", "", true},
		{"url explicitly the default", "stash:\n  url: " + defaultStashURL + "\n", false},
		{"api key without url", "stash:\n  api_key: k\n", false},
		{"only a tag", "stash:\n  tag: x\n", true},
	}
	for _, tc := range cases {
		c := stashConfigFrom(t, tc.yml)
		if got := stashIsBuiltInDefault(c, stashOpts{}, c.Stash.URL); got != tc.want {
			t.Errorf("%s: = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestStashCheckUnreachableConfiguredURLFails(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	dead := srv.URL
	srv.Close()
	c := stashConfigFrom(t, "stash:\n  url: "+dead+"\n")
	if _, got := stashCheck(context.Background(), c, stashOpts{}); got != statusFail {
		t.Errorf("status = %s, want fail", got)
	}
}

// A cancelled context fails the probe without a request, so the result does
// not depend on whether anything listens on the default port.
func TestStashCheckDefaultURLRule(t *testing.T) {
	cases := []struct {
		name string
		yml  string
		want string
	}{
		{"nothing set", "", statusWarn},
		{"api key only, url left at the default", "stash:\n  api_key: k\n", statusFail},
		{"url explicitly the default", "stash:\n  url: http://localhost:9999\n", statusFail},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := stashConfigFrom(t, tc.yml)
			if c.Stash.URL != defaultStashURL {
				t.Fatalf("url = %q, want the default", c.Stash.URL)
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if _, got := stashCheck(ctx, c, stashOpts{}); got != tc.want {
				t.Errorf("status = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestStashCheckComparesTheVersion(t *testing.T) {
	cases := []struct{ version, want string }{
		{testedStashVersion, statusOK},
		{"v0.32.0", statusOK},
		{"v0.31.1", statusFail},
		{"v0.33.0", statusWarn},
		{"v1.0.0", statusWarn},
		{"", statusOK},
		{"develop", statusOK},
	}
	for _, tc := range cases {
		t.Run(tc.version, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"data":{"systemStatus":{"status":"OK"},"version":{"version":"`+tc.version+`"}}}`)
			}))
			defer srv.Close()
			c := stashConfigFrom(t, "stash:\n  url: "+srv.URL+"\n")
			if detail, got := stashCheck(context.Background(), c, stashOpts{}); got != tc.want {
				t.Errorf("status = %s (%s), want %s", got, detail, tc.want)
			}
		})
	}
}

func TestDoctorConfigFileFoundInConfigDirs(t *testing.T) {
	t.Cleanup(xdg.Reload)
	dirs := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dirs, "fss"), 0o755); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dirs, "fss", "config.yaml")
	if err := os.WriteFile(want, []byte("workers: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_DIRS", dirs)
	xdg.Reload()
	closed := egressURL
	t.Cleanup(func() { egressURL = closed })
	egressURL = "http://127.0.0.1:1/zen"

	res := doctorCore(context.Background(), &config.Config{OutDir: t.TempDir()}, doctorOpts{})
	for _, c := range res.Checks {
		if c.Name == "config file" && (c.Detail != want || c.Status != statusOK) {
			t.Errorf("config file = %+v, want %s ok", c, want)
		}
	}
}

func outDirCheck(t *testing.T, c *config.Config) doctorCheck {
	t.Helper()
	res := doctorCore(context.Background(), c, doctorOpts{})
	for _, ck := range res.Checks {
		if ck.Name == "output directory" {
			return ck
		}
	}
	t.Fatal("no output directory check")
	return doctorCheck{}
}

func TestDoctorOutDirWithDatabase(t *testing.T) {
	closed := egressURL
	t.Cleanup(func() { egressURL = closed })
	egressURL = "http://127.0.0.1:1/zen"
	db := config.DBRef(filepath.Join(t.TempDir(), "fss.db"))
	tmp := t.TempDir()

	if ck := outDirCheck(t, &config.Config{DB: db, OutDir: filepath.Join(tmp, "absent")}); ck.Status != statusWarn {
		t.Errorf("missing: %s, want warn", ck.Status)
	}
	file := filepath.Join(tmp, "afile")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if ck := outDirCheck(t, &config.Config{DB: db, OutDir: file}); ck.Status != statusFail {
		t.Errorf("not a directory: %s, want fail", ck.Status)
	}
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}
	ro := filepath.Join(tmp, "ro")
	if err := os.Mkdir(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	if ck := outDirCheck(t, &config.Config{DB: db, OutDir: ro}); ck.Status != statusFail {
		t.Errorf("unwritable: %s, want fail", ck.Status)
	}
}

func coveConfigFrom(t *testing.T, yml string) *config.Config {
	t.Helper()
	c, err := config.Parse([]byte(yml), "test.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDoctorKnowsTheDefaultCoveURL(t *testing.T) {
	if c := config.Defaults(); c.Cove.URL != defaultCoveURL {
		t.Fatalf("config default Cove URL is %q, doctor assumes %q", c.Cove.URL, defaultCoveURL)
	}
	c := coveConfigFrom(t, "cove:\n  tag: x\n")
	if !coveIsBuiltInDefault(c, coveOpts{}, c.Cove.URL) {
		t.Error("a config without a url is the built-in default")
	}
	c = coveConfigFrom(t, "cove:\n  api_token: k\n")
	if coveIsBuiltInDefault(c, coveOpts{}, c.Cove.URL) {
		t.Error("a configured token says the operator uses Cove")
	}
}

func TestCoveCheck(t *testing.T) {
	ctx := context.Background()
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()

	f := newFakeCove(t)
	f.token = coveTestToken
	cfgFor := func(url, token string) *config.Config {
		return coveConfigFrom(t, "cove:\n  url: "+url+"\n  api_token: \""+token+"\"\n")
	}
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"version":"0.0.1","authEnabled":false}`)
	}))
	t.Cleanup(old.Close)

	cases := []struct {
		name string
		c    *config.Config
		want string
		text string
	}{
		{"configured but unreachable", cfgFor(dead.URL, ""), statusFail, "not reachable"},
		{"auth on, no token", cfgFor(f.srv.URL, ""), statusFail, "no API token"},
		{"token rejected", cfgFor(f.srv.URL, "wrong"), statusFail, "rejected"},
		{"token good", cfgFor(f.srv.URL, coveTestToken), statusOK, ""},
		{"other version", cfgFor(old.URL, ""), statusWarn, "0.0.1"},
		{"url blank", coveConfigFrom(t, "cove:\n  url: \"\"\n"), statusOK, "not configured"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			detail, got := coveCheck(ctx, tc.c, coveOpts{})
			if got != tc.want || !strings.Contains(detail, tc.text) {
				t.Errorf("status=%q detail=%q, want %q containing %q", got, detail, tc.want, tc.text)
			}
			if strings.Contains(detail, coveTestToken) || strings.Contains(detail, "wrong") {
				t.Errorf("detail leaks the token: %q", detail)
			}
		})
	}
}

func TestDoctorConfiguredCoveFailureStaysAFailure(t *testing.T) {
	out, err := doctorRun(t, "out_dir: "+t.TempDir()+"\ncove:\n  url: http://127.0.0.1:1\n", "--format", "json")
	if err == nil || exitCodeOf(err) != ExitFailure {
		t.Fatalf("err = %v", err)
	}
	m, _ := doctorStatuses(t, out)
	wantStatus(t, m, "cove connection", statusFail)
}
