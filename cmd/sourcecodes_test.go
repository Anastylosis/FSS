package cmd

import (
	"path/filepath"
	"testing"
)

func TestSceneSourceErrorCodesJSON(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent.json")
	db := "--db=" + filepath.Join(t.TempDir(), "x.db")
	srv := stashJSONServer(t, `[]`)
	cmds := map[string][]string{
		"compare":          {"compare"},
		"stash import":     {"stash", "import", "--url", srv.URL},
		"creators suggest": {"creators", "suggest"},
		"identify":         {"identify", t.TempDir()},
	}
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"missing --json file", []string{"--json", missing}, codeInvalidArgs},
		{"--db with --json", []string{"--json", missing, db}, codeInvalidArgs},
	}
	for name, base := range cmds {
		for _, tc := range cases {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				args := append(append([]string{}, base...), tc.args...)
				// creators suggest has no JSON mode: read the code off the error.
				if name != "creators suggest" {
					args = append(args, "--format", "json")
				}
				out, err := runGolden(t, args...)
				if err == nil {
					t.Fatalf("no error: %s", out)
				}
				got := ""
				if name == "creators suggest" {
					got = toJSONError(err).Code
				} else {
					got = identifyErrCode(t, out)
				}
				if got != tc.want {
					t.Errorf("code = %q, want %q\n%s", got, tc.want, out)
				}
			})
		}
	}
}
