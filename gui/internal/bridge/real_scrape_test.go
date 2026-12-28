package bridge

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestRealScrapeUnsupportedURL drives the bridge against a real fss with an
// address no scraper handles, so fss rejects it without any network request.
// Set FSS_REAL_RUN_OUT to also write the events and finished payload as JSON,
// which the frontend model test reads.
func TestRealScrapeUnsupportedURL(t *testing.T) {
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
	work := filepath.Join(tmp, "work")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	cfgDir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fss")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte("out_dir: '"+work+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")

	var mu sync.Mutex
	var events []ScrapeEvent
	done := make(chan ScrapeFinished, 1)
	s := New(Config{
		SettingsPath: filepath.Join(tmp, "settings.json"),
		Locate:       func(string) (string, string, error) { return bin, SourceSetting, nil },
		EmitEvent:    func(e ScrapeEvent) { mu.Lock(); events = append(events, e); mu.Unlock() },
		EmitFinished: func(f ScrapeFinished) { done <- f },
		Logf:         t.Logf,
	})
	if _, err := s.StartScrape(ScrapeOptions{Targets: []string{"https://example.invalid/x"}}); err != nil {
		t.Fatal(err)
	}
	var fin ScrapeFinished
	select {
	case fin = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("scrape did not finish")
	}

	mu.Lock()
	defer mu.Unlock()
	// The bridge asked this fss for --progress, so the target is framed by
	// its start line and a final progress line.
	if len(events) != 4 || events[0].Event.Start == nil || events[1].Event.Progress == nil ||
		events[2].Event.Target == nil || events[3].Event.Summary == nil {
		t.Fatalf("events = %+v", events)
	}
	if st := events[0].Event.Start; st.Index != 1 || st.Count != 1 {
		t.Fatalf("start = %+v", st)
	}
	if p := events[1].Event.Progress; !p.Final || p.Scenes != 0 {
		t.Fatalf("progress = %+v", p)
	}
	tg := events[2].Event.Target
	if tg.Status != "failed" || events[2].Event.Error == nil || events[2].Event.Error.Code != "unsupported_url" {
		t.Fatalf("target = %+v error = %+v", tg, events[2].Event.Error)
	}
	if fin.Result.ExitCode != 1 || fin.Result.Summary == nil || fin.Result.Summary.Failed != 1 || fin.Error == nil || fin.Error.Code != "unsupported_url" {
		t.Fatalf("finished = %+v", fin)
	}

	if out := os.Getenv("FSS_REAL_RUN_OUT"); out != "" {
		b, err := json.MarshalIndent(map[string]any{"events": events, "finished": fin}, "", " ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(out, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
