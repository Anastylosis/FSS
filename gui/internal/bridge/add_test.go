package bridge

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestRealCheckOffline asks a real fss what `check` says for the addresses the
// Add studio screen maps to states, with every network path pointed nowhere.
func TestRealCheckOffline(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	mod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil || !strings.HasPrefix(string(mod), "module github.com/Anastylosis/FSS\n") {
		t.Skip("fss tree not present")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not on PATH")
	}
	bin := filepath.Join(t.TempDir(), "fss")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command(goBin, "build", "-o", bin, ".")
	build.Dir = root
	build.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOFLAGS=")
	if msg, err := build.CombinedOutput(); err != nil {
		t.Skipf("cannot build fss: %v\n%s", err, msg)
	}

	tmp := t.TempDir()
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_DIRS"} {
		d := filepath.Join(tmp, strings.ToLower(k))
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv(k, d)
	}
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")

	s := New(Config{
		SettingsPath: filepath.Join(tmp, "settings.json"),
		Locate:       func(string) (string, string, error) { return bin, SourceSetting, nil },
		EmitEvent:    func(ScrapeEvent) {},
		EmitFinished: func(ScrapeFinished) {},
		Logf:         t.Logf,
	})
	cases := []struct {
		in        string
		url       string
		supported bool
		scraper   string
		retired   string
		support   bool
	}{
		{in: "https://www.brazzers.com/pornstar/1/x", url: "https://www.brazzers.com/pornstar/1/x", supported: true, scraper: "brazzers"},
		{in: "brazzers.com", url: "https://brazzers.com", supported: true, scraper: "brazzers"},
		{in: "https://example.com/x", url: "https://example.com/x", support: true},
		{in: "sexunderwater.com", url: "https://sexunderwater.com", retired: "Sex Underwater"},
		{in: "https://www.clips4sale.com", url: "https://www.clips4sale.com", support: true},
		{in: "https://www.manyvids.com", url: "https://www.manyvids.com", support: true},
	}
	for _, c := range cases {
		res, err := s.Check(context.Background(), c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		t.Logf("%s -> %+v", c.in, res)
		if res.URL != c.url || res.Supported != c.supported || res.Scraper != c.scraper {
			t.Errorf("%s: got %+v", c.in, res)
		}
		if (res.Retired != nil) != (c.retired != "") || (res.Retired != nil && res.Retired.Name != c.retired) {
			t.Errorf("%s: retired = %+v", c.in, res.Retired)
		}
		if (res.RequestSupportURL != "") != c.support {
			t.Errorf("%s: requestSupportUrl = %q", c.in, res.RequestSupportURL)
		}
		if c.supported && len(res.Patterns) == 0 {
			t.Errorf("%s: no patterns", c.in)
		}
	}
}
