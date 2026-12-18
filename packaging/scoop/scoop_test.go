package scoop

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The release workflow renders the template by substituting these tokens; a
// token the test does not know about would ship as a literal.
func render(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("fss.json")
	if err != nil {
		t.Fatal(err)
	}
	return strings.NewReplacer(
		"__VERSION__", "1.2.3",
		"__SHA256_WINDOWS_AMD64__", strings.Repeat("ab", 32),
	).Replace(string(b))
}

func TestManifestRendersToValidScoopJSON(t *testing.T) {
	out := render(t)
	if strings.Contains(out, "__") {
		t.Fatalf("placeholder left after rendering:\n%s", out)
	}
	var m struct {
		Version      string `json:"version"`
		Description  string `json:"description"`
		Homepage     string `json:"homepage"`
		License      string `json:"license"`
		Bin          string `json:"bin"`
		Architecture map[string]struct {
			URL  string `json:"url"`
			Hash string `json:"hash"`
		} `json:"architecture"`
		Checkver   json.RawMessage `json:"checkver"`
		Autoupdate struct {
			Architecture map[string]struct {
				URL string `json:"url"`
			} `json:"architecture"`
		} `json:"autoupdate"`
	}
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("rendered manifest is not JSON: %v", err)
	}
	if m.Version != "1.2.3" || m.Description == "" || m.Homepage == "" || m.License == "" || m.Bin != "fss.exe" || len(m.Checkver) == 0 {
		t.Errorf("missing field: %+v", m)
	}
	a := m.Architecture["64bit"]
	const asset = "https://github.com/Anastylosis/FSS/releases/download/v1.2.3/fss-v1.2.3-windows-amd64.zip"
	if a.URL != asset {
		t.Errorf("url = %q, want %q", a.URL, asset)
	}
	if len(a.Hash) != 64 {
		t.Errorf("hash = %q, want 64 hex characters", a.Hash)
	}
	// autoupdate must produce the same asset URL from $version.
	au := strings.ReplaceAll(m.Autoupdate.Architecture["64bit"].URL, "$version", "1.2.3")
	if au != asset {
		t.Errorf("autoupdate url resolves to %q, want %q", au, asset)
	}
}
