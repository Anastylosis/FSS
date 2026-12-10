package bridge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

func relCfg(output string) *fssrunner.ConfigGetResult {
	c := cfgState(true, "default", testDB)
	c.DefaultOutDir = filepath.Join(testOut, "suggested")
	c.Values["out_dir"] = fssrunner.ConfigValue{Value: "."}
	c.Values["output"] = fssrunner.ConfigValue{Set: true, Value: output}
	return c
}

func wantFolderNeeded(t *testing.T, err error) {
	t.Helper()
	if be := MapError(err); be == nil || be.Code != CodeExportFolderNeeded {
		t.Fatalf("got %v, want %s", err, CodeExportFolderNeeded)
	}
}

func TestExportFolderIsReportedFromFss(t *testing.T) {
	for _, tc := range []struct {
		name, dir string
		ready     bool
	}{
		{"unset", "", false}, {"dot", ".", false}, {"relative", "export", false}, {"absolute", testOut, true},
	} {
		c := relCfg("json")
		c.Values["out_dir"] = fssrunner.ConfigValue{Value: tc.dir}
		h, _ := newLibHarness(t, c)
		l, err := h.svc.LibrarySettings(context.Background())
		if err != nil || l.ExportFolder.Ready != tc.ready || l.ExportFolder.UpdatesHeld == tc.ready {
			t.Errorf("%s: %+v %v", tc.name, l.ExportFolder, err)
		}
		if l.ExportFolder.Suggested != c.DefaultOutDir {
			t.Errorf("%s: suggested %q", tc.name, l.ExportFolder.Suggested)
		}
	}
}

func TestRelativeExportFolderHoldsBackWhatNeedsIt(t *testing.T) {
	ctx := context.Background()
	h, lr := newLibHarness(t, relCfg("json"))
	h.runner.scrape = func() (ScrapeRun, error) { return newFakeRun(), nil }
	if _, err := h.svc.StartScrape(ScrapeOptions{Targets: []string{"https://a.example/x"}}); true {
		wantFolderNeeded(t, err)
	}
	if len(h.runner.started) != 0 {
		t.Fatal("a held update reached fss")
	}
	_, err := h.svc.ImportPreview(ctx)
	wantFolderNeeded(t, err)
	_, err = h.svc.ImportLibrary(ctx)
	wantFolderNeeded(t, err)
	if len(lr.imports) != 0 {
		t.Fatal("a held import reached fss")
	}
	_, err = h.svc.RemovePreview(ctx, RemoveRequest{URLs: []string{"https://a.example/x"}, Files: true})
	wantFolderNeeded(t, err)
	_, err = h.svc.Remove(ctx, RemoveRequest{All: true, Files: true})
	wantFolderNeeded(t, err)
	if len(h.runner.forgets) != 0 {
		t.Fatal("a held removal reached fss")
	}
	// Removing without files does not depend on the folder.
	if _, err := h.svc.RemovePreview(ctx, RemoveRequest{URLs: []string{"https://a.example/x"}}); err != nil {
		t.Fatalf("remove without files blocked: %v", err)
	}
}

func TestUpdatesNeedNoFolderWithoutFileOutput(t *testing.T) {
	h, _ := newLibHarness(t, relCfg(""))
	run := newFakeRun()
	h.runner.scrape = func() (ScrapeRun, error) { return run, nil }
	if _, err := h.svc.StartScrape(ScrapeOptions{Targets: []string{"https://a.example/x"}}); err != nil {
		t.Fatalf("blocked although no files are written: %v", err)
	}
	close(run.events)
	close(run.done)
	<-h.finished
}

func TestSetExportFolder(t *testing.T) {
	ctx := context.Background()
	h, lr := newLibHarness(t, relCfg("json"))
	for _, bad := range []string{"", ".", "export", "~/x", testOut + "\nx"} {
		if _, err := h.svc.SetExportFolder(ctx, bad); MapError(err) == nil || MapError(err).Code != "invalid_value" {
			t.Errorf("%q accepted: %v", bad, err)
		}
	}
	if len(lr.sets) != 0 {
		t.Fatalf("a bad folder reached fss: %v", lr.sets)
	}
	dir := filepath.Join(testOut, "mine")
	lr.onWrite = func() {
		c := relCfg("json")
		c.Values["out_dir"] = fssrunner.ConfigValue{Set: true, Value: dir}
		h.runner.cfg = c
	}
	l, err := h.svc.SetExportFolder(ctx, dir)
	if err != nil || !l.ExportFolder.Ready || len(lr.sets) != 1 || lr.sets[0] != "out_dir="+dir {
		t.Fatalf("%+v %v %v", l.ExportFolder, err, lr.sets)
	}
	// fss did not read it back: not confirmed.
	h, lr = newLibHarness(t, relCfg("json"))
	if _, err := h.svc.SetExportFolder(ctx, dir); MapError(err) == nil || MapError(err).Code != "not_confirmed" {
		t.Fatalf("unconfirmed save accepted: %v (%v)", err, lr.sets)
	}
}

func TestRealRunnerStartsInAFixedFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	r, ok := NewRealRunner("/x/fss").(realRunner)
	if !ok || r.Dir != home {
		t.Fatalf("Dir = %q, want %q", r.Dir, home)
	}
	if fi, err := os.Stat(r.Dir); err != nil || !fi.IsDir() {
		t.Fatal("not an existing folder")
	}
}

func TestRelativeLibraryPathHoldsBackEverythingThatUsesTheLibrary(t *testing.T) {
	ctx := context.Background()
	c := cfgState(true, "fss.db", "fss.db")
	h, lr := newLibHarness(t, c)
	h.runner.scrape = func() (ScrapeRun, error) { return newFakeRun(), nil }
	wantHeld := func(what string, err error) {
		t.Helper()
		be := MapError(err)
		if be == nil || be.Code != CodeLibraryPathRelative || !strings.Contains(be.Message, c.Path) {
			t.Fatalf("%s: got %v", what, err)
		}
	}
	_, err := h.svc.StartScrape(ScrapeOptions{Targets: []string{"https://a.example/x"}})
	wantHeld("scrape", err)
	_, err = h.svc.ImportPreview(ctx)
	wantHeld("import preview", err)
	_, err = h.svc.ImportLibrary(ctx)
	wantHeld("import", err)
	_, err = h.svc.ListStudios(ctx, fssrunner.StudiosQuery{})
	wantHeld("list", err)
	_, err = h.svc.Scenes(ctx, fssrunner.ScenesQuery{Source: fssrunner.SceneSource{UseDB: true}})
	wantHeld("scenes", err)
	_, err = h.svc.RemovePreview(ctx, RemoveRequest{URLs: []string{"https://a.example/x"}})
	wantHeld("remove preview", err)
	_, err = h.svc.Remove(ctx, RemoveRequest{All: true})
	wantHeld("remove", err)
	if len(h.runner.started)+len(lr.imports)+len(h.runner.forgets)+len(h.runner.listed) != 0 {
		t.Fatal("a held call reached fss")
	}
	l, err := h.svc.LibrarySettings(ctx)
	if err != nil || !l.LibraryPathHeld {
		t.Fatalf("not reported: %+v %v", l.LibraryPathHeld, err)
	}
	// A full path is not held.
	h, _ = newLibHarness(t, cfgState(true, testDB, testDB))
	if l, _ := h.svc.LibrarySettings(ctx); l.LibraryPathHeld {
		t.Error("a full path was held")
	}
}

func TestScrapeFailsClosedWhenTheConfigCannotBeRead(t *testing.T) {
	h, _ := newLibHarness(t, nil)
	h.runner.cfgErr = context.DeadlineExceeded
	h.runner.scrape = func() (ScrapeRun, error) { return newFakeRun(), nil }
	_, err := h.svc.StartScrape(ScrapeOptions{Targets: []string{"https://a.example/x"}})
	if be := MapError(err); be == nil || be.Code != CodeConfigUnavailable || !strings.Contains(be.Message, "Try again") {
		t.Fatalf("got %v", err)
	}
	if len(h.runner.started) != 0 {
		t.Fatal("the run started")
	}
	// A settings file fss cannot parse is for the run to report.
	h.runner.cfgErr = &fssrunner.CommandError{Code: fssrunner.CodeConfig, Message: "bad"}
	run := newFakeRun()
	h.runner.scrape = func() (ScrapeRun, error) { return run, nil }
	if _, err := h.svc.StartScrape(ScrapeOptions{Targets: []string{"https://a.example/x"}}); err != nil {
		t.Fatalf("an unparsable config blocked the run: %v", err)
	}
	close(run.events)
	close(run.done)
	<-h.finished
}

func TestScrapeRejectsFolderFlags(t *testing.T) {
	h, _ := newLibHarness(t, nil)
	h.runner.scrape = func() (ScrapeRun, error) { return newFakeRun(), nil }
	for _, f := range []string{"--db", "--db=x.db", "--out-dir", "--out-dir=/tmp/x"} {
		if _, err := h.svc.StartScrape(ScrapeOptions{Flags: []string{"--full", f}}); MapError(err) == nil || MapError(err).Code != "invalid_flag" {
			t.Errorf("%s: %v", f, err)
		}
	}
	if len(h.runner.started) != 0 {
		t.Fatal("a rejected call reached fss")
	}
}
