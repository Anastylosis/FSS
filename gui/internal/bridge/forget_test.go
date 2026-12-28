package bridge

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

func TestRemovePassesTheConfirmedSet(t *testing.T) {
	h := newHarness(t, &fakeRunner{})
	ctx := context.Background()
	urls := []string{"https://a.example/x", "https://b.example/y"}
	if _, err := h.svc.RemovePreview(ctx, RemoveRequest{URLs: urls, Files: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Remove(ctx, RemoveRequest{URLs: urls}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Remove(ctx, RemoveRequest{All: true}); err != nil {
		t.Fatal(err)
	}
	f := h.runner.forgets
	if len(f) != 3 {
		t.Fatalf("%+v", f)
	}
	if f[0].Apply || !f[0].Files || len(f[0].URLs) != 2 || f[0].Yes {
		t.Errorf("preview: %+v", f[0])
	}
	if !f[1].Apply || f[1].All || f[1].Yes || f[1].URLs[1] != urls[1] {
		t.Errorf("remove: %+v", f[1])
	}
	if !f[2].Apply || !f[2].All || !f[2].Yes || len(f[2].URLs) != 0 {
		t.Errorf("clear: %+v", f[2])
	}
	for _, req := range []RemoveRequest{{}, {All: true, URLs: urls}} {
		if _, err := h.svc.Remove(ctx, req); err == nil {
			t.Errorf("%+v was accepted", req)
		}
	}
	if len(h.runner.forgets) != 3 {
		t.Error("a bad request reached fss")
	}
}

func TestRemoveNeedsTheDatabase(t *testing.T) {
	h := newHarness(t, &fakeRunner{cfg: &fssrunner.ConfigGetResult{Exists: true}})
	_, err := h.svc.Remove(context.Background(), RemoveRequest{URLs: []string{"https://a.example/x"}})
	if be := MapError(err); be == nil || be.Code != CodeNotSetUp || len(h.runner.forgets) != 0 {
		t.Fatalf("%v", err)
	}
}

func TestRemoveOutcomeKeepsFssResult(t *testing.T) {
	res := fssrunner.ForgetResult{Mode: "forget", Applied: true, All: true,
		Studios:  []fssrunner.ForgetStudio{{URL: "https://a.example/x", Status: fssrunner.ForgetWouldRemove, Scenes: 4}},
		Database: &fssrunner.ForgetDatabase{Bytes: 100}}
	h := newHarness(t, &fakeRunner{forget: func(context.Context, fssrunner.ForgetOptions) (fssrunner.ForgetResult, error) {
		return res, &fssrunner.CommandError{Command: "forget", Code: fssrunner.CodeRefused, Reason: fssrunner.ReasonNoSpace, Message: "copying the database needs about 1 GiB", ExitCode: 2}
	}})
	out, err := h.svc.Remove(context.Background(), RemoveRequest{All: true})
	if err != nil || out.Code != fssrunner.CodeRefused || out.Reason != fssrunner.ReasonNoSpace || out.Error == nil || out.Result.Database.Bytes != 100 || out.TrashName != "" {
		t.Fatalf("%+v %v", out, err)
	}

	h.runner.forget = func(context.Context, fssrunner.ForgetOptions) (fssrunner.ForgetResult, error) {
		return fssrunner.ForgetResult{Trash: "/d/forgotten/20261206T101500Z"}, nil
	}
	out, err = h.svc.Remove(context.Background(), RemoveRequest{URLs: []string{"u"}})
	if err != nil || out.TrashName != "20261206T101500Z" || out.Error != nil || out.Result.Studios == nil {
		t.Fatalf("%+v %v", out, err)
	}

	h.runner.forget = func(context.Context, fssrunner.ForgetOptions) (fssrunner.ForgetResult, error) {
		return fssrunner.ForgetResult{}, fssrunner.ErrCommandLineTooLong
	}
	if _, err := h.svc.Remove(context.Background(), RemoveRequest{URLs: []string{"u"}}); MapError(err).Code != CodeTooManyStudios {
		t.Fatalf("%v", err)
	}
	h.runner.forget = func(context.Context, fssrunner.ForgetOptions) (fssrunner.ForgetResult, error) {
		return fssrunner.ForgetResult{}, &fssrunner.ProcessError{ExitCode: -1, Err: errors.New("killed")}
	}
	if _, err := h.svc.Remove(context.Background(), RemoveRequest{URLs: []string{"u"}}); MapError(err).Kind != KindProcess {
		t.Fatalf("%v", err)
	}
}

func TestRemoveAndScrapeExcludeEachOther(t *testing.T) {
	run := newFakeRun()
	release := make(chan struct{})
	entered := make(chan struct{})
	h := newHarness(t, &fakeRunner{
		scrape: func() (ScrapeRun, error) { return run, nil },
		forget: func(context.Context, fssrunner.ForgetOptions) (fssrunner.ForgetResult, error) {
			close(entered)
			<-release
			return fssrunner.ForgetResult{}, nil
		},
	})
	ctx := context.Background()
	if _, err := h.svc.StartScrape(ScrapeOptions{Targets: []string{"https://x"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Remove(ctx, RemoveRequest{URLs: []string{"u"}}); MapError(err).Kind != KindBusy {
		t.Fatalf("remove during a scrape: %v", err)
	}
	if _, err := h.svc.UndoRemove(ctx, "20261206T101500Z"); MapError(err).Kind != KindBusy || len(h.runner.restores) != 0 {
		t.Fatalf("undo during a scrape: %v", err)
	}
	close(run.events)
	close(run.done)
	waitFinished(t, h)

	done := make(chan error, 1)
	go func() {
		_, err := h.svc.Remove(ctx, RemoveRequest{URLs: []string{"u"}})
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("remove did not start")
	}
	if _, err := h.svc.StartScrape(ScrapeOptions{Targets: []string{"https://x"}}); MapError(err).Kind != KindBusy {
		t.Errorf("scrape during a remove: %v", err)
	}
	if _, err := h.svc.UndoRemove(ctx, "20261206T101500Z"); MapError(err).Kind != KindBusy {
		t.Errorf("undo during a remove: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(h.runner.started) != 1 {
		t.Errorf("started %d scrapes", len(h.runner.started))
	}
}

func TestUndoNamesItsTrash(t *testing.T) {
	h := newHarness(t, &fakeRunner{})
	ctx := context.Background()
	for _, bad := range []string{"", "../x", "a/b"} {
		if _, err := h.svc.UndoRemove(ctx, bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if len(h.runner.restores) != 0 {
		t.Fatalf("%v", h.runner.restores)
	}
	h.runner.restore = func(name string, apply bool) (fssrunner.ForgetResult, error) {
		return fssrunner.ForgetResult{Mode: "restore", Applied: apply, Restore: &fssrunner.RestoreInfo{Chosen: name,
			Studios: []fssrunner.RestoredStudio{{URL: "u", Status: fssrunner.ForgetSkipped, Reason: "already in the store"}}}}, nil
	}
	out, err := h.svc.UndoRemove(ctx, "20261206T101500Z")
	if err != nil || out.Error != nil || out.Result.Restore.Studios[0].Status != fssrunner.ForgetSkipped || h.runner.restores[0] != "20261206T101500Z" {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestLastRemovalAsksFssWhichBackupIsThisLibraries(t *testing.T) {
	// The same library through a symlink and in other letter case: only fss
	// can tell, and it accepts both; the app must not compare the paths.
	link := fssrunner.ForgetStore{Kind: "sqlite", Path: "/LINK/Fss.db"}
	here := fssrunner.ForgetStore{Kind: "sqlite", Path: "/d/fss.db"}
	t0 := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	avail := []fssrunner.TrashEntry{
		{Name: "20261204T100000Z", Store: link, Complete: true, Studios: 9, CreatedAt: t0.Add(-48 * time.Hour)},
		{Name: "20261206T120000Z", Store: fssrunner.ForgetStore{Kind: "sqlite", Path: "/elsewhere/fss.db"}, Complete: true, CreatedAt: t0},
		{Name: "20261206T110000Z", Store: link, CreatedAt: t0.Add(-time.Hour)},
		{Name: "20261205T100000Z", Store: link, Complete: true, Studios: 2, CreatedAt: t0.Add(-24 * time.Hour)},
	}
	h := newHarness(t, &fakeRunner{restore: func(name string, apply bool) (fssrunner.ForgetResult, error) {
		res := fssrunner.ForgetResult{Mode: "restore", Store: here, Restore: &fssrunner.RestoreInfo{Available: avail}}
		if name == "" || name == avail[1].Name {
			res.Restore.Chosen = avail[1].Name
			return res, &fssrunner.CommandError{Code: fssrunner.CodeRefused, Reason: fssrunner.ReasonOtherStore}
		}
		res.Restore.Chosen = name
		res.Restore.Studios = []fssrunner.RestoredStudio{{Status: fssrunner.ForgetWouldRestore}, {Status: fssrunner.ForgetSkipped, Reason: "r"}}
		return res, nil
	}})
	got, err := h.svc.LastRemoval(context.Background())
	if err != nil || got.Backup == nil || got.Backup.Name != "20261205T100000Z" || got.Restorable != 1 || len(got.Studios) != 2 || got.Error != nil {
		t.Fatalf("%+v %v", got, err)
	}
	// Previewed by name, newest first, the incomplete one never.
	want := []string{"", "20261206T120000Z", "20261205T100000Z"}
	if r := h.runner.restores; len(r) != len(want) || r[0] != want[0] || r[1] != want[1] || r[2] != want[2] {
		t.Errorf("%v, want %v", r, want)
	}

	// Every folder belongs to another library: nothing to undo.
	h.runner.restore = func(name string, _ bool) (fssrunner.ForgetResult, error) {
		return fssrunner.ForgetResult{Mode: "restore", Store: here, Restore: &fssrunner.RestoreInfo{Available: avail, Chosen: name}},
			&fssrunner.CommandError{Code: fssrunner.CodeRefused, Reason: fssrunner.ReasonOtherStore}
	}
	if got, err := h.svc.LastRemoval(context.Background()); err != nil || got.Backup != nil {
		t.Fatalf("all other store: %+v %v", got, err)
	}

	// A refusal for another reason is reported, not skipped over.
	h.runner.restore = func(name string, _ bool) (fssrunner.ForgetResult, error) {
		return fssrunner.ForgetResult{Mode: "restore", Store: here, Restore: &fssrunner.RestoreInfo{Available: avail, Chosen: name}},
			&fssrunner.CommandError{Code: fssrunner.CodeInvalidArgs, Message: "unreadable"}
	}
	if got, err := h.svc.LastRemoval(context.Background()); err != nil || got.Backup == nil || got.Error == nil {
		t.Fatalf("other failure: %+v %v", got, err)
	}

	h.runner.restore = func(string, bool) (fssrunner.ForgetResult, error) {
		return fssrunner.ForgetResult{Mode: "restore", Store: here, Restore: &fssrunner.RestoreInfo{Available: []fssrunner.TrashEntry{}}}, nil
	}
	if got, err := h.svc.LastRemoval(context.Background()); err != nil || got.Backup != nil {
		t.Fatalf("no trash: %+v %v", got, err)
	}
}
