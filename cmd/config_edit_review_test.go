package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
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
