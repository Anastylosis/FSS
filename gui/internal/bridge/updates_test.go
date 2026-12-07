package bridge

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

type updRunner struct {
	*fakeRunner
	ver     fssrunner.VersionResult
	verErr  error
	text    TextResult
	textErr error
	ran     [][]string
	// after runs once the update command has "finished".
	after func()
}

func (u *updRunner) Version(context.Context) (fssrunner.VersionResult, error) {
	return u.ver, u.verErr
}

func (u *updRunner) RunText(_ context.Context, args ...string) (TextResult, error) {
	u.ran = append(u.ran, args)
	if u.after != nil {
		u.after()
	}
	return u.text, u.textErr
}

func hsAt(v string) fssrunner.Handshake {
	h := good()
	h.Version = v
	return h
}

func newUpdHarness(t *testing.T, u *updRunner) *harness {
	t.Helper()
	h := newHarness(t, u.fakeRunner)
	h.svc.newRunner = func(string) Runner { return u }
	return h
}

const (
	outReplaced = "fss v1.31.0 (abc1234, 2026-09-11, release)\nUpdate available: v1.31.0 → v1.32.0\nhttps://github.com/Anastylosis/FSS/releases/latest\n\nUpdating /home/me/bin/fss (release)\n  downloading fss-v1.32.0-linux-amd64.tar.gz\n  verified SHA-256 ed9be2ded6420d35\n  installed v1.32.0\n"
	outCurrent  = "fss v1.32.0 (abc1234, 2026-09-11, release)\nYou are running the latest version.\n"
	outBrew     = "fss v1.31.0 (abc1234, 2026-09-11)\nUpdate available: v1.31.0 → v1.32.0\nhttps://github.com/Anastylosis/FSS/releases/latest\nError: this copy is installed by homebrew (/opt/homebrew/Cellar/fss/1.31.0/bin/fss) — update it with:\n\n  brew upgrade fss\n"
	outDeb      = "fss v1.31.0 (abc1234, 2026-09-11, deb)\nUpdate available: v1.31.0 → v1.32.0\n\nThis copy is installed by deb (/usr/bin/fss); fetching the package for v1.32.0\n  saved /home/me/.cache/fss/updates/fss_1.32.0_amd64.deb\n\nInstall it with:\n\n  sudo apt install /home/me/.cache/fss/updates/fss_1.32.0_amd64.deb\n"
)

func TestUpdateFssOutcomes(t *testing.T) {
	tests := []struct {
		name       string
		out        string
		code       int
		versionNow string // handshake version after the run
		wantOut    string
		wantCmd    string
		wantMethod string
		wantErr    string
	}{
		{"replaced", outReplaced, 0, "v1.32.0", UpdateReplaced, "", "", ""},
		{"replaced on CRLF output", strings.ReplaceAll(outReplaced, "\n", "\r\n"), 0, "v1.32.0", UpdateReplaced, "", "", ""},
		{"already current", outCurrent, 0, "v1.31.0", UpdateCurrent, "", "", ""},
		{"homebrew", outBrew, 1, "v1.31.0", UpdatePackage, "brew upgrade fss", "homebrew", ""},
		{"deb package fetched", outDeb, 0, "v1.31.0", UpdatePackage, "sudo apt install /home/me/.cache/fss/updates/fss_1.32.0_amd64.deb", "deb", ""},
		{"dev build", "fss dev (none, unknown)\nError: this is a development build, not a release — install a release\n", 1, "dev", "", "", "", "development build"},
		{"newer build", "You are running a newer build (v2) than the latest release (v1).\nError: this build (v2) is newer than the latest release (v1) — pass --allow-downgrade\n", 1, "v2", "", "", "", "newer than the latest release"},
		{"offline", "Error: checking for updates: dial tcp: no route\n", 1, "v1.31.0", "", "", "", "Could not reach GitHub"},
		{"not writable", "Error: cannot write to /usr/local/bin: permission denied\n", 1, "v1.31.0", "", "", "", "cannot write to"},
		{"silent exit 0", "", 0, "v1.31.0", "", "", "", "did not say"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fr := &fakeRunner{hs: hsAt("v1.31.0")}
			u := &updRunner{fakeRunner: fr, text: TextResult{Output: tc.out, ExitCode: tc.code}}
			u.after = func() { fr.hs = hsAt(tc.versionNow) }
			h := newUpdHarness(t, u)
			res, err := h.svc.UpdateFss(context.Background())
			if tc.wantErr != "" {
				be := MapError(err)
				if be == nil || !strings.Contains(be.Message+be.Detail, tc.wantErr) {
					t.Fatalf("err = %v", err)
				}
				if be.Detail == "" && tc.out != "" {
					t.Error("details missing")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if res.Outcome != tc.wantOut || res.Command != tc.wantCmd || res.Method != tc.wantMethod {
				t.Fatalf("res = %+v", res)
			}
			if res.Before != "v1.31.0" || res.After != tc.versionNow {
				t.Errorf("versions = %s -> %s", res.Before, res.After)
			}
			if res.Status.State != StateReady || res.Output == "" {
				t.Errorf("status/output = %+v", res)
			}
			if len(u.ran) != 1 || strings.Join(u.ran[0], " ") != "version --update" {
				t.Errorf("ran %v", u.ran)
			}
		})
	}
}

func TestUpdateFssRefusesWhileScraping(t *testing.T) {
	fr := &fakeRunner{hs: good()}
	run := newFakeRun()
	fr.scrape = func() (ScrapeRun, error) { return run, nil }
	u := &updRunner{fakeRunner: fr}
	h := newUpdHarness(t, u)
	if _, err := h.svc.StartScrape(ScrapeOptions{Targets: []string{"https://x.example"}}); err != nil {
		t.Fatal(err)
	}
	_, err := h.svc.UpdateFss(context.Background())
	if be := MapError(err); be == nil || be.Kind != KindBusy {
		t.Fatalf("err = %v", err)
	}
	if len(u.ran) != 0 {
		t.Fatalf("ran %v", u.ran)
	}
	close(run.events)
	close(run.done)
	<-h.finished
}

func TestUpdateFssOnlyOneAtATime(t *testing.T) {
	u := &updRunner{fakeRunner: &fakeRunner{hs: good()}}
	h := newUpdHarness(t, u)
	h.svc.updating = true
	_, err := h.svc.UpdateFss(context.Background())
	if be := MapError(err); be == nil || be.Kind != KindBusy {
		t.Fatalf("err = %v", err)
	}
}

func TestUpdateFssRunError(t *testing.T) {
	u := &updRunner{fakeRunner: &fakeRunner{hs: good()}, textErr: &fssrunner.ProcessError{ExitCode: -1, Err: errors.New("exec: denied")}}
	h := newUpdHarness(t, u)
	_, err := h.svc.UpdateFss(context.Background())
	if be := MapError(err); be == nil || be.Kind != KindProcess {
		t.Fatalf("err = %v", err)
	}
	if h.svc.updating {
		t.Fatal("update flag left set")
	}
}

func TestParseUpdateOutputCommandIsNextNonEmptyLine(t *testing.T) {
	f := parseUpdateOutput("x — update it with:\n\n\n  go install github.com/Anastylosis/FSS@latest\n")
	if f.command != "go install github.com/Anastylosis/FSS@latest" {
		t.Fatalf("command = %q", f.command)
	}
	if f := parseUpdateOutput("Install it with:\n"); f.command != "" {
		t.Fatalf("command = %q", f.command)
	}
}

func rel(tag string, draft, pre bool) listedRelease {
	return listedRelease{TagName: tag, Draft: draft, Prerelease: pre}
}

func TestPickGUIRelease(t *testing.T) {
	tests := []struct {
		name string
		in   []listedRelease
		want string
	}{
		{"empty", nil, ""},
		{"unsorted, numeric not lexical", []listedRelease{rel("gui/v0.9.0", false, false), rel("gui/v0.10.0", false, false), rel("gui/v0.2.0", false, false)}, "gui/v0.10.0"},
		{"fss tags ignored", []listedRelease{rel("v9.9.9", false, false), rel("gui/v0.1.0", false, false)}, "gui/v0.1.0"},
		{"only fss tags", []listedRelease{rel("v1.0.0", false, false)}, ""},
		{"draft and prerelease skipped", []listedRelease{rel("gui/v2.0.0", true, false), rel("gui/v1.5.0", false, true), rel("gui/v1.0.0", false, false)}, "gui/v1.0.0"},
		{"suffixed tags skipped", []listedRelease{rel("gui/v3.0.0-rc1", false, false), rel("gui/v1.0.0", false, false)}, "gui/v1.0.0"},
		{"lookalikes skipped", []listedRelease{rel("gui/1.0.0", false, false), rel("xgui/v5.0.0", false, false), rel("gui/v1.0", false, false), rel("", false, false)}, ""},
		{"whitespace trimmed", []listedRelease{rel(" gui/v1.0.1 ", false, false)}, "gui/v1.0.1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := pickGUIRelease(tc.in).Tag; got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLatestGUIRelease(t *testing.T) {
	serve := func(h http.HandlerFunc) (*httptest.Server, string) {
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		return srv, srv.URL
	}
	t.Run("picks the highest and sends a generic request", func(t *testing.T) {
		var ua, accept, auth string
		_, url := serve(func(w http.ResponseWriter, r *http.Request) {
			ua, accept, auth = r.Header.Get("User-Agent"), r.Header.Get("Accept"), r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`[{"tag_name":"v1.40.0"},{"tag_name":"gui/v0.2.0"},{"tag_name":"gui/v0.10.1","extra":1},{"tag_name":"gui/v0.11.0","draft":true}]`))
		})
		got, err := latestGUIRelease(context.Background(), &http.Client{Timeout: time.Second}, url)
		if err != nil || got.Tag != "gui/v0.10.1" {
			t.Fatalf("got %+v, %v", got, err)
		}
		if ua != "fss-gui" || accept == "" || auth != "" {
			t.Errorf("headers: ua=%q accept=%q auth=%q", ua, accept, auth)
		}
	})
	t.Run("empty list", func(t *testing.T) {
		_, url := serve(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`[]`)) })
		got, err := latestGUIRelease(context.Background(), &http.Client{Timeout: time.Second}, url)
		if err != nil || got.Tag != "" {
			t.Fatalf("got %+v, %v", got, err)
		}
	})
	t.Run("server error", func(t *testing.T) {
		_, url := serve(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusForbidden) })
		if _, err := latestGUIRelease(context.Background(), &http.Client{Timeout: time.Second}, url); err == nil {
			t.Fatal("want error")
		}
	})
	t.Run("not json", func(t *testing.T) {
		_, url := serve(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`<html>`)) })
		if _, err := latestGUIRelease(context.Background(), &http.Client{Timeout: time.Second}, url); err == nil {
			t.Fatal("want error")
		}
	})
	t.Run("timeout", func(t *testing.T) {
		release := make(chan struct{})
		srv, url := serve(func(http.ResponseWriter, *http.Request) { <-release })
		defer srv.Close()
		defer close(release)
		start := time.Now()
		_, err := latestGUIRelease(context.Background(), &http.Client{Timeout: 50 * time.Millisecond}, url)
		if err == nil || time.Since(start) > 2*time.Second {
			t.Fatalf("err = %v after %v", err, time.Since(start))
		}
	})
}

func TestParseSemver(t *testing.T) {
	for in, ok := range map[string]bool{"1.2.3": true, "v1.2.3": true, "dev": false, "": false, "1.2": false, "1.2.3-rc1": false, "v1.2.3.4": false} {
		if _, got := parseSemver(in); got != ok {
			t.Errorf("parseSemver(%q) ok = %v", in, got)
		}
	}
}

func withGUIServer(t *testing.T, body string, status int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	oldURL, oldVer := guiReleasesURL, version
	guiReleasesURL = srv.URL
	t.Cleanup(func() { srv.Close(); guiReleasesURL, version = oldURL, oldVer })
}

func TestCheckForUpdates(t *testing.T) {
	latest := "v1.32.0"
	body := `[{"tag_name":"v1.32.0"},{"tag_name":"gui/v0.3.0"},{"tag_name":"gui/v0.2.0"}]`
	mk := func(t *testing.T) (*harness, *updRunner) {
		u := &updRunner{fakeRunner: &fakeRunner{hs: good()}, ver: fssrunner.VersionResult{Version: "v1.31.0", Latest: &latest, UpdateAvailable: true}}
		return newUpdHarness(t, u), u
	}
	t.Run("both available", func(t *testing.T) {
		withGUIServer(t, body, 200)
		version = "0.2.0"
		h, _ := mk(t)
		got, err := h.svc.CheckForUpdates(context.Background())
		if err != nil || !got.Checked {
			t.Fatalf("got %+v, %v", got, err)
		}
		if !got.Fss.Available || got.Fss.Latest != "v1.32.0" || got.Fss.NotesURL != "https://github.com/Anastylosis/FSS/releases/tag/v1.32.0" || got.Fss.Error != "" {
			t.Errorf("fss = %+v", got.Fss)
		}
		if !got.App.Available || got.App.Latest != "v0.3.0" || got.App.NotesURL != "https://github.com/Anastylosis/FSS/releases/tag/gui/v0.3.0" {
			t.Errorf("app = %+v", got.App)
		}
	})
	t.Run("up to date", func(t *testing.T) {
		withGUIServer(t, body, 200)
		version = "0.3.0"
		h, u := mk(t)
		u.ver = fssrunner.VersionResult{Version: "v1.32.0", Latest: &latest}
		got, _ := h.svc.CheckForUpdates(context.Background())
		if got.Fss.Available || got.App.Available || got.Fss.Error != "" || got.App.Error != "" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("dev app never offers an update", func(t *testing.T) {
		withGUIServer(t, body, 200)
		version = "dev"
		h, _ := mk(t)
		got, _ := h.svc.CheckForUpdates(context.Background())
		if got.App.Available || got.App.Latest != "v0.3.0" {
			t.Fatalf("app = %+v", got.App)
		}
	})
	t.Run("each half fails on its own", func(t *testing.T) {
		withGUIServer(t, "no", 500)
		version = "0.2.0"
		h, u := mk(t)
		u.ver = fssrunner.VersionResult{Version: "v1.31.0", UpdateCheckError: "dial tcp: offline"}
		got, err := h.svc.CheckForUpdates(context.Background())
		if err != nil || got.Fss.Error == "" || got.App.Error == "" || got.Fss.Available || got.App.Available {
			t.Fatalf("got %+v, %v", got, err)
		}
		if got.Fss.Detail == "" || got.App.Detail == "" {
			t.Errorf("details missing: %+v", got)
		}
	})
	t.Run("fss missing", func(t *testing.T) {
		withGUIServer(t, body, 200)
		h, u := mk(t)
		u.verErr = &fssrunner.NotFoundError{Tried: []string{"x"}}
		got, _ := h.svc.CheckForUpdates(context.Background())
		if got.Fss.Error == "" || got.App.Latest == "" {
			t.Fatalf("got %+v", got)
		}
	})
}

func TestStartupCheckRespectsToggle(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = w.Write([]byte(`[]`))
	}))
	oldURL := guiReleasesURL
	guiReleasesURL = srv.URL
	t.Cleanup(func() { srv.Close(); guiReleasesURL = oldURL })

	h := newUpdHarness(t, &updRunner{fakeRunner: &fakeRunner{hs: good()}})
	if _, err := h.svc.SetCheckForUpdates(false); err != nil {
		t.Fatal(err)
	}
	got, err := h.svc.CheckForUpdatesOnStartup(context.Background())
	if err != nil || got.Checked || calls != 0 {
		t.Fatalf("off: got %+v, %v, calls %d", got, err, calls)
	}
	if _, err := h.svc.SetCheckForUpdates(true); err != nil {
		t.Fatal(err)
	}
	got, err = h.svc.CheckForUpdatesOnStartup(context.Background())
	if err != nil || !got.Checked || calls != 1 {
		t.Fatalf("on: got %+v, %v, calls %d", got, err, calls)
	}
}

func TestCappedBuffer(t *testing.T) {
	b := &cappedBuffer{limit: 5}
	n, _ := b.Write([]byte("abc"))
	_, _ = b.Write([]byte("defgh"))
	if n != 3 || b.String() != "abcde" {
		t.Fatalf("got %q", b.String())
	}
}

// The update replaces the binary a scrape would run, so no scrape may start
// while it runs.
func TestStartScrapeRefusedWhileUpdating(t *testing.T) {
	fr := &fakeRunner{hs: good()}
	fr.scrape = func() (ScrapeRun, error) { return newFakeRun(), nil }
	release := make(chan struct{})
	entered := make(chan struct{})
	u := &updRunner{fakeRunner: fr, text: TextResult{Output: outCurrent}}
	u.after = func() {
		close(entered)
		<-release
	}
	h := newUpdHarness(t, u)
	done := make(chan error, 1)
	go func() {
		_, err := h.svc.UpdateFss(context.Background())
		done <- err
	}()
	<-entered
	_, err := h.svc.StartScrape(ScrapeOptions{Targets: []string{"https://x.example"}})
	if be := MapError(err); be == nil || be.Kind != KindBusy {
		t.Fatalf("scrape during an update: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	run := newFakeRun()
	fr.scrape = func() (ScrapeRun, error) { return run, nil }
	if _, err := h.svc.StartScrape(ScrapeOptions{Targets: []string{"https://x.example"}}); err != nil {
		t.Fatalf("scrape after the update: %v", err)
	}
	close(run.events)
	close(run.done)
	<-h.finished
}

func TestDismissUpdatesPersists(t *testing.T) {
	h := newHarness(t, &fakeRunner{hs: good()})
	if _, err := h.svc.DismissUpdates("v0.4.0", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.DismissUpdates("", "v1.32.0"); err != nil {
		t.Fatal(err)
	}
	again := New(Config{SettingsPath: h.settings, Logf: func(string, ...any) {}})
	if st := again.GetSettings(); st.DismissedApp != "v0.4.0" || st.DismissedFss != "v1.32.0" || !st.CheckForUpdates {
		t.Fatalf("%+v", st)
	}
}
