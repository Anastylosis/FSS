package bridge

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

func studioTotal(t *testing.T, e *realEnv) int {
	t.Helper()
	res, err := e.svc.ListStudios(context.Background(), fssrunner.StudiosQuery{Limit: 50})
	if err != nil || res.Total == nil {
		t.Fatalf("%+v %v", res, err)
	}
	return *res.Total
}

// realLibrary is a real fss with two imported studios in its database.
func realLibrary(t *testing.T) *realEnv {
	t.Helper()
	ctx := context.Background()
	e := newRealEnv(t)
	e.writeConfig(t, "db: default\nout_dir: "+filepath.ToSlash(e.outDir)+"\n")
	for name, body := range map[string]string{"a.json": studioA, "b.json": studioB} {
		if err := os.WriteFile(filepath.Join(e.outDir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.ImportLibrary(ctx); err != nil {
		t.Fatal(err)
	}
	if n := studioTotal(t, e); n != 2 {
		t.Fatalf("imported %d", n)
	}
	return e
}

func TestRealRemoveAndUndo(t *testing.T) {
	ctx := context.Background()
	e := realLibrary(t)
	if last, err := e.svc.LastRemoval(ctx); err != nil || last.Backup != nil {
		t.Fatalf("nothing removed yet: %+v %v", last, err)
	}

	one := RemoveRequest{URLs: []string{"https://a.example/x", "https://gone.example/y"}}
	pre, err := e.svc.RemovePreview(ctx, one)
	if err != nil || pre.Error != nil || pre.Result.Applied || pre.TrashName != "" {
		t.Fatalf("preview: %+v %v", pre, err)
	}
	if !strings.HasPrefix(pre.Result.Store.Path, e.tmp) {
		t.Fatalf("the store escapes the temp dir: %s", pre.Result.Store.Path)
	}
	st := pre.Result.Studios
	if len(st) != 2 || st[0].Status != fssrunner.ForgetWouldRemove || st[0].Scenes != 3 || st[0].Name != "Alpha Works" || st[1].Status != fssrunner.ForgetNotFound {
		t.Fatalf("preview studios: %+v", st)
	}
	if n := studioTotal(t, e); n != 2 {
		t.Fatal("the preview removed something")
	}

	got, err := e.svc.Remove(ctx, RemoveRequest{URLs: []string{st[0].URL}})
	if err != nil || got.Error != nil || got.TrashName == "" || got.Result.Studios[0].Status != fssrunner.ForgetRemoved {
		t.Fatalf("remove: %+v %v", got, err)
	}
	if !strings.HasPrefix(got.Result.Trash, e.tmp) {
		t.Fatalf("the trash escapes the temp dir: %s", got.Result.Trash)
	}
	if n := studioTotal(t, e); n != 1 {
		t.Fatalf("after remove: %d studios", n)
	}
	last, err := e.svc.LastRemoval(ctx)
	if err != nil || last.Backup == nil || last.Backup.Name != got.TrashName || last.Restorable != 1 {
		t.Fatalf("last removal: %+v %v", last, err)
	}

	back, err := e.svc.UndoRemove(ctx, got.TrashName)
	if err != nil || back.Error != nil || back.Result.Restore.Chosen != got.TrashName || back.Result.Restore.Studios[0].Status != fssrunner.ForgetRestored {
		t.Fatalf("undo: %+v %v", back, err)
	}
	if n := studioTotal(t, e); n != 2 {
		t.Fatalf("after undo: %d studios", n)
	}
	sc, err := e.svc.Scenes(ctx, fssrunner.ScenesQuery{Source: fssrunner.SceneSource{UseDB: true, FromStudio: []string{"https://a.example/x"}}})
	if err != nil || sc.Total != 3 {
		t.Fatalf("scenes after undo: %+v %v", sc.Total, err)
	}
	// The studio is back, so a second undo skips it, with fss's reason.
	again, err := e.svc.UndoRemove(ctx, got.TrashName)
	if err != nil || again.Error != nil || again.Result.Restore.Studios[0].Status != fssrunner.ForgetSkipped || again.Result.Restore.Studios[0].Reason == "" {
		t.Fatalf("undo again: %+v %v", again, err)
	}
	if last, err := e.svc.LastRemoval(ctx); err != nil || last.Restorable != 0 {
		t.Fatalf("nothing left to bring back: %+v %v", last, err)
	}
}

func TestRealClearAndUndo(t *testing.T) {
	ctx := context.Background()
	e := realLibrary(t)
	all := RemoveRequest{All: true}
	pre, err := e.svc.RemovePreview(ctx, all)
	if err != nil || pre.Error != nil || pre.Result.Totals.Studios != 2 || pre.Result.Totals.Scenes != 4 || pre.Result.Database == nil || pre.Result.Database.Bytes == 0 {
		t.Fatalf("clear preview: %+v %v", pre, err)
	}
	if !strings.HasPrefix(pre.Result.Store.Path, e.tmp) {
		t.Fatalf("the store escapes the temp dir: %s", pre.Result.Store.Path)
	}
	got, err := e.svc.Remove(ctx, all)
	if err != nil || got.Error != nil || got.TrashName == "" || got.Result.Totals.Studios != 2 || got.Result.Database == nil || got.Result.Database.Copy == "" {
		t.Fatalf("clear: %+v %v", got, err)
	}
	if !strings.HasPrefix(got.Result.Trash, e.tmp) {
		t.Fatalf("the trash escapes the temp dir: %s", got.Result.Trash)
	}
	if n := studioTotal(t, e); n != 0 {
		t.Fatalf("after clear: %d studios", n)
	}
	// Clearing an empty library: fss says so with its result filled in.
	empty, err := e.svc.RemovePreview(ctx, all)
	if err != nil || empty.Code != fssrunner.CodeInvalidArgs || empty.Result.Store.Kind != "sqlite" || len(empty.Result.Studios) != 0 || !empty.Result.All {
		t.Fatalf("empty preview: %+v %v", empty, err)
	}
	back, err := e.svc.UndoRemove(ctx, got.TrashName)
	if err != nil || back.Error != nil || len(back.Result.Restore.Studios) != 2 {
		t.Fatalf("undo clear: %+v %v", back, err)
	}
	for _, s := range back.Result.Restore.Studios {
		if s.Status != fssrunner.ForgetRestored {
			t.Errorf("%+v", s)
		}
	}
	if n := studioTotal(t, e); n != 2 {
		t.Fatalf("after undoing the clear: %d studios", n)
	}
}

func TestRealLastRemovalThroughASymlinkedLibraryPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	ctx := context.Background()
	e := realLibrary(t)
	got, err := e.svc.Remove(ctx, RemoveRequest{URLs: []string{"https://a.example/x"}})
	if err != nil || got.TrashName == "" {
		t.Fatalf("remove: %+v %v", got, err)
	}
	link := filepath.Join(e.tmp, "link-to-data")
	if err := os.Symlink(filepath.Join(e.data, "fss"), link); err != nil {
		t.Fatal(err)
	}
	e.writeConfig(t, "db: '"+filepath.ToSlash(filepath.Join(link, "fss.db"))+"'\nout_dir: "+filepath.ToSlash(e.outDir)+"\n")
	last, err := e.svc.LastRemoval(ctx)
	if err != nil || last.Backup == nil || last.Backup.Name != got.TrashName || last.Restorable != 1 {
		t.Fatalf("the same library through a symlink was not recognised: %+v %v", last, err)
	}
}
