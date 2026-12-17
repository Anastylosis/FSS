package cmd

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScenesSourceErrorCodesJSON(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "absent.json")
	db := "--db=" + filepath.Join(dir, "x.db")
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"--db with --json", []string{"--json", missing, db}, codeInvalidArgs},
		{"--db with --dir", []string{"--dir", dir, db}, codeInvalidArgs},
		{"missing --json file", []string{"--json", missing}, codeInvalidArgs},
		{"missing --dir", []string{"--dir", filepath.Join(dir, "nodir")}, codeInvalidArgs},
		// noStudiosTracked does not wrap fs.ErrNotExist, so a missing database is a plain error.
		{"missing --db file", []string{db}, codeError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runGolden(t, append([]string{"scenes"}, append(tc.args, "--format", "json")...)...)
			if err == nil {
				t.Fatalf("no error: %s", out)
			}
			if got := identifyErrCode(t, out); got != tc.want {
				t.Errorf("code = %q, want %q\n%s", got, tc.want, out)
			}
		})
	}
}

// A missing default out_dir is invalid_args like a missing --dir, unlike a
// missing --db file.
func TestScenesMissingDefaultOutDirCodeJSON(t *testing.T) {
	cfgPath, _ := isolateConfig(t)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(t.TempDir(), "no-out-dir")
	if err := os.WriteFile(cfgPath, []byte("out_dir: "+gone+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := runGolden(t, "scenes", "--format", "json")
	if err == nil {
		t.Fatalf("no error: %s", out)
	}
	if got := identifyErrCode(t, out); got != codeInvalidArgs {
		t.Errorf("code = %q, want %q\n%s", got, codeInvalidArgs, out)
	}
}
