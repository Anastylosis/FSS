package bridge

import (
	"context"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

type libRunner struct {
	*fakeRunner
	inits, sets []string
	initErr     error
	setErr      error
	onWrite     func()
	imports     []bool
	importRes   fssrunner.ImportSummary
	importWait  chan struct{}
}

func (l *libRunner) ConfigInit(_ context.Context, db string) (fssrunner.ConfigInitResult, error) {
	l.inits = append(l.inits, db)
	if l.initErr == nil && l.onWrite != nil {
		l.onWrite()
	}
	return fssrunner.ConfigInitResult{Created: l.initErr == nil}, l.initErr
}

func (l *libRunner) ConfigSet(_ context.Context, key, value string, _ bool) (fssrunner.ConfigSetResult, error) {
	l.sets = append(l.sets, key+"="+value)
	if l.setErr == nil && l.onWrite != nil {
		l.onWrite()
	}
	return fssrunner.ConfigSetResult{Key: key}, l.setErr
}

func (l *libRunner) Import(_ context.Context, _ string, dryRun bool) (fssrunner.ImportSummary, error) {
	l.imports = append(l.imports, dryRun)
	if l.importWait != nil && !dryRun {
		<-l.importWait
	}
	return l.importRes, nil
}

func cfgState(exists bool, db any, database string) *fssrunner.ConfigGetResult {
	v := fssrunner.ConfigValue{Value: ""}
	if db != nil {
		v = fssrunner.ConfigValue{Set: true, Value: db}
	}
	return &fssrunner.ConfigGetResult{
		Path: "/c/config.yaml", Exists: exists, Database: database, DefaultDatabase: "/d/fss.db",
		Values: map[string]fssrunner.ConfigValue{"db": v, "delay": {Value: float64(500)}, "output": {Value: "json"}, "out_dir": {Value: testOut}},
	}
}

func newLibHarness(t *testing.T, cfg *fssrunner.ConfigGetResult) (*harness, *libRunner) {
	t.Helper()
	fr := &fakeRunner{hs: good(), cfg: cfg}
	lr := &libRunner{fakeRunner: fr}
	h := newHarness(t, fr)
	h.svc.newRunner = func(string) Runner { return lr }
	return h, lr
}

func TestSetupStepFromConfig(t *testing.T) {
	for _, tc := range []struct {
		name, step, db string
		cfg            *fssrunner.ConfigGetResult
		err            error
	}{
		{name: "no config", cfg: cfgState(false, nil, ""), step: StepNew, db: CfgAbsent},
		{name: "config without db", cfg: cfgState(true, nil, ""), step: StepChoose, db: CfgAbsent},
		{name: "db off on purpose", cfg: cfgState(true, "", ""), step: StepChoose, db: DBOff},
		{name: "db default", cfg: cfgState(true, "default", "/d/fss.db"), step: StepReady, db: DBDefault},
		{name: "db path", cfg: cfgState(true, "/x.db", "/x.db"), step: StepReady, db: DBCustom},
		{name: "unreadable", cfg: &fssrunner.ConfigGetResult{Path: "/c", Exists: true}, err: &fssrunner.CommandError{Code: fssrunner.CodeConfig, Message: "parsing config"}, step: StepUnreadable, db: CfgUnreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newLibHarness(t, tc.cfg)
			h.runner.cfgErr = tc.err
			l, err := h.svc.LibrarySettings(context.Background())
			if err != nil || l.Step != tc.step || l.Database.State != tc.db {
				t.Fatalf("%+v %v", l, err)
			}
			if tc.err != nil && (l.Error == nil || !l.Unreadable) {
				t.Fatalf("unreadable not reported: %+v", l)
			}
		})
	}
}

func TestSetUpLibraryNeverTouchesAnExistingConfig(t *testing.T) {
	h, lr := newLibHarness(t, cfgState(true, nil, ""))
	if _, err := h.svc.SetUpLibrary(context.Background()); MapError(err).Code != "config_exists" || len(lr.inits) != 0 {
		t.Fatalf("err %v, inits %v", err, lr.inits)
	}

	h, lr = newLibHarness(t, cfgState(false, nil, ""))
	lr.onWrite = func() { h.runner.cfg = cfgState(true, "default", "/d/fss.db") }
	l, err := h.svc.SetUpLibrary(context.Background())
	if err != nil || l.Step != StepReady || len(lr.inits) != 1 || lr.inits[0] != "" {
		t.Fatalf("%+v %v %v", l, err, lr.inits)
	}

	h, lr = newLibHarness(t, cfgState(false, nil, ""))
	lr.initErr = &fssrunner.CommandError{Code: fssrunner.CodeError, Message: "creating config directory: permission denied"}
	l, err = h.svc.SetUpLibrary(context.Background())
	be := MapError(err)
	if be == nil || be.Message != "Your library could not be set up. Nothing was changed." || be.Detail == "" || l.Step != StepNew {
		t.Fatalf("%+v %+v", l, be)
	}
}

func TestUseDatabase(t *testing.T) {
	h, lr := newLibHarness(t, cfgState(true, "", ""))
	if _, err := h.svc.SetDatabaseNotNow(true); err != nil {
		t.Fatal(err)
	}
	lr.onWrite = func() { h.runner.cfg = cfgState(true, "default", "/d/fss.db") }
	l, err := h.svc.UseDatabase(context.Background())
	if err != nil || l.Step != StepReady || len(lr.sets) != 1 || lr.sets[0] != "db=default" {
		t.Fatalf("%+v %v %v", l, err, lr.sets)
	}
	if h.svc.GetSettings().DatabaseNotNow {
		t.Fatal("Not now outlived the yes")
	}
	// Already on: nothing written.
	if _, err := h.svc.UseDatabase(context.Background()); err != nil || len(lr.sets) != 1 {
		t.Fatalf("%v %v", err, lr.sets)
	}

	h, lr = newLibHarness(t, cfgState(true, nil, ""))
	lr.setErr = &fssrunner.CommandError{Code: fssrunner.CodeConfig, Reason: "duplicate_key", Message: "db appears 2 times"}
	if be := MapError(func() error { _, err := h.svc.UseDatabase(context.Background()); return err }()); be == nil || be.Code != CodeNotChanged || !strings.Contains(be.Detail, "duplicate") {
		t.Fatalf("err %+v", be)
	}

	// fss reports success but reads something else back: not confirmed.
	h, _ = newLibHarness(t, cfgState(true, nil, ""))
	if _, err := h.svc.UseDatabase(context.Background()); MapError(err) == nil || MapError(err).Code != "not_confirmed" {
		t.Fatalf("err %v", err)
	}
}

func TestImportIsExclusive(t *testing.T) {
	h, lr := newLibHarness(t, cfgState(true, "default", "/d/fss.db"))
	lr.importWait = make(chan struct{})
	lr.importRes = fssrunner.ImportSummary{Studios: 2}
	done := make(chan error, 1)
	go func() {
		_, err := h.svc.ImportLibrary(context.Background())
		done <- err
	}()
	for {
		h.svc.mu.Lock()
		busy := h.svc.importing
		h.svc.mu.Unlock()
		if busy {
			break
		}
	}
	if _, err := h.svc.StartScrape(ScrapeOptions{Targets: []string{"https://x.example"}}); MapError(err).Kind != KindBusy {
		t.Fatalf("scrape during import: %v", err)
	}
	if _, err := h.svc.ImportLibrary(context.Background()); MapError(err).Kind != KindBusy {
		t.Fatalf("second import: %v", err)
	}
	close(lr.importWait)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	h, _ = newLibHarness(t, cfgState(true, nil, ""))
	if _, err := h.svc.ImportPreview(context.Background()); MapError(err).Code != CodeNotSetUp {
		t.Fatalf("preview without a database: %v", err)
	}
}

func TestSettingsControlsConfirmThroughFss(t *testing.T) {
	h, lr := newLibHarness(t, cfgState(true, "default", "/d/fss.db"))
	lr.onWrite = func() {
		c := cfgState(true, "default", "/d/fss.db")
		c.Values["delay"] = fssrunner.ConfigValue{Set: true, Value: float64(750)}
		c.Values["output"] = fssrunner.ConfigValue{Set: true, Value: "json,csv"}
		h.runner.cfg = c
	}
	if l, err := h.svc.SetDelay(context.Background(), 750); err != nil || l.Delay.Value != 750 {
		t.Fatalf("%+v %v", l, err)
	}
	if l, err := h.svc.SetOutput(context.Background(), []string{"csv", "json", "xml"}); err != nil || len(l.Output.Values) != 2 {
		t.Fatalf("%+v %v", l, err)
	}
	if lr.sets[1] != "output=json,csv" {
		t.Fatalf("sets %v", lr.sets)
	}
	if _, err := h.svc.SetDelay(context.Background(), -1); MapError(err) == nil || len(lr.sets) != 2 {
		t.Fatalf("negative delay: %v", err)
	}
	if _, err := h.svc.SetDatabaseOff(context.Background()); MapError(err).Code != "not_confirmed" {
		t.Fatalf("db off not confirmed: %v", err)
	}
}

func TestUpdateFssRefusedWhileImporting(t *testing.T) {
	u := &updRunner{fakeRunner: &fakeRunner{hs: good()}}
	h := newUpdHarness(t, u)
	h.svc.importing = true
	if _, err := h.svc.UpdateFss(context.Background()); MapError(err).Kind != KindBusy || len(u.ran) != 0 {
		t.Fatalf("update during an import: %v %v", err, u.ran)
	}
}
