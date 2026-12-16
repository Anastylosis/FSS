package cmd

import (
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
