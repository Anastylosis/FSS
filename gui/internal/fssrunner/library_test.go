package fssrunner

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// textGoldens are fss text outputs the GUI parses; they drift-check like the JSON ones.
var textGoldens = []string{"import.text.golden", "import_dry_run.text.golden"}

func TestParseImportGoldens(t *testing.T) {
	stderr := "warning: /lib/fss-stashbox-changelog.json: parsing: json: cannot unmarshal array\n"
	for _, name := range textGoldens {
		s, done := ParseImport(string(readContract(t, filepath.Join(goldenDir, name))), stderr)
		if !done || s.Studios != 2 || s.Scenes != 3 || s.Files != 2 || len(s.Skipped) != 1 || s.Skipped[0].File != "/lib/fss-stashbox-changelog.json" {
			t.Errorf("%s: %+v done=%v", name, s, done)
		}
	}
	if _, done := ParseImport("", "Error: no .json files found in x\n"); done {
		t.Error("no Done line must not read as finished")
	}
	s, done := ParseImport("  a.json  →  https://a.example/ (2 scene(s))\r\n  b.json  →  https://a.example/ (1 scene(s))\r\nDone: imported 3 scene(s) from 2 file(s)\r\n", "")
	if !done || s.Studios != 1 || s.Files != 2 {
		t.Errorf("same studio twice, CRLF: %+v", s)
	}
}

func TestTextGoldensMatchUpstream(t *testing.T) {
	if _, err := os.Stat(upstreamDir); err != nil {
		t.Skip("fss tree not present:", err)
	}
	for _, name := range textGoldens {
		mine, err := os.ReadFile(filepath.Join(goldenDir, name))
		if err != nil {
			t.Fatal(err)
		}
		theirs, err := os.ReadFile(filepath.Join(upstreamDir, name))
		if err != nil || !bytes.Equal(mine, theirs) {
			t.Errorf("%s differs from cmd/testdata/golden (%v): copy it and check ParseImport", name, err)
		}
	}
}
