package cmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func configErrorOf(t *testing.T, args ...string) (ok bool, code, reason string, err error) {
	t.Helper()
	out, err := runGolden(t, append(args, "--format", "json")...)
	var env struct {
		OK    bool       `json:"ok"`
		Error *jsonError `json:"error"`
	}
	if jerr := json.Unmarshal([]byte(out), &env); jerr != nil {
		t.Fatalf("%v: stdout %q: %v", args, out, jerr)
	}
	if env.Error != nil {
		code, reason = env.Error.Code, env.Error.Reason
	}
	return env.OK, code, reason, err
}

func TestConfigGetValidatesTheKey(t *testing.T) {
	cfgPath, _ := isolateConfig(t)
	if _, err := runGolden(t, "config", "init"); err != nil {
		t.Fatal(err)
	}
	_ = cfgPath
	ok, code, _, err := configErrorOf(t, "config", "get", "bogus")
	if ok || code != codeInvalidArgs || err == nil {
		t.Errorf("json: ok=%v code=%q err=%v", ok, code, err)
	}
	if _, err := runGolden(t, "config", "get", "bogus"); err == nil || toJSONError(err).Code != codeInvalidArgs {
		t.Errorf("text: %v", err)
	}
	// A valid key keeps the whole result, so existing readers see no change.
	ok, _, _, err = configErrorOf(t, "config", "get", "delay")
	if !ok || err != nil {
		t.Errorf("valid key: ok=%v err=%v", ok, err)
	}
}

func TestConfigSetErrorCodes(t *testing.T) {
	cfgPath, _ := isolateConfig(t)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(cfgPath, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, file string
		args       []string
		code, why  string
	}{
		{"bad output", "output: json\n", []string{"output", "xml"}, codeInvalidArgs, "invalid_value"},
		{"huge delay", "delay: 5\n", []string{"delay", "9223372036854775807"}, codeInvalidArgs, "invalid_value"},
		{"line separator", "db: x\n", []string{"db", "/a b"}, codeInvalidArgs, "invalid_value"},
		{"duplicate key", "db: a\ndb: b\n", []string{"db", "c"}, codeConfig, "duplicate_key"},
		{"duplicate other key", "db: a\ndelay: 1\ndelay: 2\n", []string{"db", "c"}, codeConfig, "duplicate_key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write(tc.file)
			ok, code, reason, err := configErrorOf(t, append([]string{"config", "set"}, tc.args...)...)
			if ok || err == nil || code != tc.code || reason != tc.why {
				t.Errorf("ok=%v code=%q reason=%q err=%v; want %q %q", ok, code, reason, err, tc.code, tc.why)
			}
			if b, _ := os.ReadFile(cfgPath); string(b) != tc.file {
				t.Errorf("file changed: %q", b)
			}
		})
	}
}

func TestCreateConfigFileNeverReplaces(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "config.yaml")
	if err := createConfigFile(p, []byte("a: 1\n")); err != nil {
		t.Fatal(err)
	}
	err := createConfigFile(p, []byte("b: 2\n"))
	if err == nil || toJSONError(err).Reason != "exists" {
		t.Fatalf("second create: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "a: 1\n" {
		t.Errorf("file replaced: %q", b)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	// A file that appears between the check and the write is not replaced either.
	if err := os.WriteFile(p, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeDurableNew(p, []byte("x"), time.Time{}); err == nil {
		t.Error("writeDurableNew replaced an existing file")
	}
}

func TestCreateConfigFileTreatsAnEmptyFileAsAbsent(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := createConfigFile(p, []byte("a: 1\n")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "a: 1\n" {
		t.Errorf("content %q", b)
	}
}

func TestListStudiosLimitMessageMatchesBehaviour(t *testing.T) {
	_, err := loadStudioPageForTest(listStudiosOpts{limit: -1})
	if err == nil || !strings.Contains(err.Error(), "0 (the default, 50) or between 1 and 500") {
		t.Errorf("message: %v", err)
	}
}

func loadStudioPageForTest(o listStudiosOpts) (int, error) {
	_, n, _, err := loadStudioPage(nil, o, &listStudiosResult{})
	return n, err
}

// The run record and the target line report the status computed first, even
// when an interrupt arrives between the two.
func TestTargetOutcomeStatusIsComputedOnce(t *testing.T) {
	var oc targetOutcome
	ctx, cancel := context.WithCancel(context.Background())
	if got := oc.statusOf(ctx, nil); got != statusSaved {
		t.Fatalf("first = %q", got)
	}
	cancel()
	if got := oc.statusOf(ctx, nil); got != statusSaved {
		t.Errorf("after the interrupt = %q, want the status already recorded", got)
	}
}
