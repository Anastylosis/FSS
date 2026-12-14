package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/config"
)

// A command that only reads must never create the database it was pointed at:
// a GUI asking "what is in the library?" once left an empty fss.db behind.
func TestReadersDoNotCreateTheDatabase(t *testing.T) {
	cfgPath, _ := isolateConfig(t)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("db: default\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dbPath := config.DefaultDBPath()
	_ = os.RemoveAll(filepath.Dir(dbPath))
	// Keep doctor's network check off the network: unreachable is only a warning.
	egress := egressURL
	t.Cleanup(func() { egressURL = egress })
	egressURL = "http://127.0.0.1:1/zen"
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(dbPath)) })

	cases := []struct {
		args     []string
		want     string
		contains string
		wantErr  bool
	}{
		{args: []string{"list-studios", "--db"}, want: "No studios tracked yet. Scrape a studio with --db to add it.\n"},
		{args: []string{"list-studios"}, want: "No studios tracked yet. Scrape a studio with --db to add it.\n"},
		{args: []string{"list-studios", "--db", "--format", "json", "--offset=0"},
			want: `{"formatVersion":1,"command":"list-studios","ok":true,"result":{"count":0,"total":0,"offset":0,"limit":50,"hasMore":false,"studios":[]},"error":null}` + "\n"},
		{args: []string{"scenes", "--db"}, wantErr: true},
		{args: []string{"creators", "--creators-dir", t.TempDir()}},
		{args: []string{"export", "--db", "--out-dir", t.TempDir()}, wantErr: true, contains: "does not exist"},
		{args: []string{"doctor"}, contains: "does not exist yet"},
		{args: []string{"doctor", "--format", "json"}, contains: "does not exist yet"},
	}
	for _, tc := range cases {
		out, err := runGolden(t, tc.args...)
		if (err != nil) != tc.wantErr {
			t.Errorf("%v: err = %v", tc.args, err)
		}
		if tc.want != "" && out != tc.want {
			t.Errorf("%v: got %q, want %q", tc.args, out, tc.want)
		}
		if tc.contains != "" && !strings.Contains(out+fmt.Sprint(err), tc.contains) {
			t.Errorf("%v: output %q, err %v lack %q", tc.args, out, err, tc.contains)
		}
		if _, err := os.Stat(filepath.Dir(dbPath)); !os.IsNotExist(err) {
			t.Fatalf("%v created %s", tc.args, filepath.Dir(dbPath))
		}
	}

	_, err := runGolden(t, "scenes", "--db", "--format", "json")
	if err == nil || !strings.Contains(err.Error(), "no studios tracked in "+dbPath) {
		t.Errorf("scenes on a missing database: %v", err)
	}
}
