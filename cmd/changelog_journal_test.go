package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func appendChangelog(dir, name string, entries []changelogEntry) error {
	w := &changelogWriter{dir: dir, name: name}
	for _, e := range entries {
		if err := w.intend(context.Background(), e); err != nil {
			return err
		}
		if err := w.settle(context.Background(), &e); err != nil {
			return err
		}
	}
	return w.flush(context.Background())
}

func journalExists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(journalFile(path))
	return err == nil
}

// Whenever fss is killed, each scene that was changed can be undone.
func TestImportIsRecordedAtEveryMoment(t *testing.T) {
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		before := r.state()[3:]
		moments := 0
		r.tr.hook(func(string, string) bool {
			for i, was := range before {
				id := i + 1
				if reflect.DeepEqual(r.srv.get(id), was) {
					continue
				}
				moments++
				entries, err := loadChangelog(r.changelogPath())
				if err != nil || len(entriesForScene(entries, fmt.Sprint(id))) != 1 {
					t.Errorf("video %d is changed and has no entry: %v", id, err)
				}
			}
			return false
		})
		r.act(r.tool("import_apply"), toolArgs{"preview_id": r.previewID(r.tool("import_preview"), r.all())})
		r.tr.hook(nil)
		if moments < 3 {
			t.Errorf("only %d moments were looked at", moments)
		}
		if journalExists(t, r.changelogPath()) {
			t.Error("the journal is left behind")
		}
		for _, e := range r.changelog() {
			if e.Interrupted {
				t.Errorf("%+v", e)
			}
		}
	})
}

func TestImportStopsWithoutAChangelog(t *testing.T) {
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		before := r.state()
		id := r.previewID(r.tool("import_preview"), r.all())
		block := journalFile(r.changelogPath())
		if err := os.MkdirAll(filepath.Join(block, "x"), 0o750); err != nil {
			t.Fatal(err)
		}
		r.refused(r.tool("import_apply"), toolArgs{"preview_id": id}, "nothing was changed", `"code":"error"`)
		same(t, "server", r.state(), before)
		if err := os.RemoveAll(block); err != nil {
			t.Fatal(err)
		}

		// Now it fails while the first scene is written.
		r.tr.hook(func(string, string) bool {
			if r.srv.get(1).Title == "Market Day" {
				_ = os.Remove(block)
				_ = os.MkdirAll(filepath.Join(block, "x"), 0o750)
			}
			return false
		})
		if text, bad := r.call(r.tool("import_apply"), toolArgs{"preview_id": id}); !bad {
			t.Errorf("no error: %s", text)
		}
		r.tr.hook(nil)
		if r.srv.get(1).Title != "Market Day" || r.srv.get(2).Title != "" || r.srv.get(3).Title != "" {
			t.Errorf("%+v", r.state())
		}
	})
}

func TestInterruptedImportCanBeUndone(t *testing.T) {
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		before := r.state()[3:]
		r.act(r.tool("import_apply"), toolArgs{"preview_id": r.previewID(r.tool("import_preview"), r.all())})
		// As if fss had been killed in the middle of each scene, and scene 3 had
		// not been changed yet.
		path := r.changelogPath()
		raws, err := readChangelogRaw(path)
		if err != nil || len(raws) != 3 {
			t.Fatal(raws, err)
		}
		var lines []journalLine
		for i, raw := range raws {
			var e changelogEntry
			if err := json.Unmarshal(raw, &e); err != nil {
				t.Fatal(err)
			}
			for f, d := range e.Changes {
				d.AddedIDs, d.ToID = nil, ""
				e.Changes[f] = d
			}
			e.Created = nil
			raw, _ := json.Marshal(e)
			lines = append(lines, journalLine{Key: string(rune('a' + i)), Entry: raw})
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := appendJournal(path, lines); err != nil {
			t.Fatal(err)
		}
		r.change(3, []srvFile{far("Letter Home.mp4")}, func(s *srvScene) { *s = srvScene{ID: 3, files: s.files} })

		p := answer[revertPreviewResult](r.changeRig, r.tool("revert_preview"), toolArgs{"ids": []string{"1", "2", "3"}})
		if len(p.Entries) != 3 || !strings.Contains(strings.Join(p.Entries[0].Notes, " "), "interrupted") {
			t.Fatalf("%+v", p)
		}
		r.act(r.tool("revert"), toolArgs{"preview_id": p.PreviewID})
		same(t, "scenes", r.state()[3:], before)
		reverted := 0
		for _, e := range r.changelog() {
			if e.RevertedAt != nil && e.Interrupted {
				reverted++
			}
		}
		if reverted < 2 {
			t.Errorf("%d entries are marked: %+v", reverted, r.changelog())
		}
	})
}

func TestJournalCutOffAndFoldedTwice(t *testing.T) {
	dir := t.TempDir()
	path := changelogFile(dir)
	at := time.Date(2026, 3, 1, 0, 0, 0, 7, time.UTC)
	entry := func(id string) json.RawMessage {
		raw, _ := json.Marshal(changelogEntry{StashSceneID: id, Timestamp: at, Changes: map[string]changelogFieldDiff{"title": {To: id}}})
		return raw
	}
	if err := appendJournal(path, []journalLine{{Key: "a", Entry: entry("1")}, {Key: "a", Settled: true, Entry: entry("1")}, {Key: "b", Entry: entry("2")}, {Key: "b", Settled: true}, {Key: "c", Entry: entry("3")}}); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(journalFile(path), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"key":"d","ent`)
	_ = f.Close()
	if err := appendJournal(path, []journalLine{{Key: "e", Settled: true, Entry: entry("5")}}); err != nil {
		t.Fatal(err)
	}
	ids := func() (out string) {
		entries, err := loadChangelog(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			out += e.StashSceneID
			if e.Interrupted {
				out += "?"
			}
		}
		return out
	}
	if got := ids(); got != "13?5" {
		t.Errorf("read %s", got)
	}
	journal, err := os.ReadFile(journalFile(path))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := foldJournal(path, nil); err != nil {
			t.Fatal(err)
		}
		if got := ids(); got != "153?" {
			t.Errorf("folded %s", got)
		}
		// Killed before the journal was replaced.
		if err := os.WriteFile(journalFile(path), journal, 0o600); err != nil {
			t.Fatal(err)
		}
		if got := ids(); got != "153?" {
			t.Errorf("with the old journal: %s", got)
		}
	}
	if _, err := foldJournal(path, func(raw json.RawMessage) bool { return bytes.Contains(raw, []byte(`"3"`)) }); err != nil {
		t.Fatal(err)
	}
	if got := ids(); got != "153?" || journalExists(t, path) {
		t.Errorf("%s, journal left: %v", got, journalExists(t, path))
	}
}

func TestRevertKeepsLaterEdits(t *testing.T) {
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		r.act(r.tool("import_apply"), toolArgs{"preview_id": r.previewID(r.tool("import_preview"), toolArgs{})})
		imported := r.srv.get(1)
		r.change(1, []srvFile{far("Market Day.mp4")}, func(s *srvScene) { s.Title, s.Details = "Mine", s.Details+"\nMy notes" })

		p := answer[revertPreviewResult](r.changeRig, r.tool("revert_preview"), toolArgs{"ids": []string{"1"}})
		kept := strings.Join(p.Entries[0].NotReverted, "\n")
		wantIn(t, kept, `title: changed since the import, left as it is: "Mine"`, "details: changed since the import")
		if strings.Contains(strings.Join(p.Entries[0].Changes, "\n"), "title") {
			t.Errorf("%q", p.Entries[0].Changes)
		}
		text, bad := r.call(r.tool("revert"), toolArgs{"preview_id": p.PreviewID})
		if !bad {
			t.Error("a revert that is not complete is a problem")
		}
		wantIn(t, text, `"partial"`)
		got := r.srv.get(1)
		if got.Title != "Mine" || !strings.HasSuffix(got.Details, "My notes") || got.Date == imported.Date {
			t.Errorf("%+v", got)
		}

		if _, err := r.revertCore(t.Context(), revertOpts{sceneIDs: []string{"1"}, apply: true, force: true}); err != nil {
			t.Fatal(err)
		}
		if got = r.srv.get(1); got.Title != "market" || strings.Contains(got.Details, "My notes") {
			t.Errorf("with force: %+v", got)
		}
	})
}

func TestRevertAllShowsEachStep(t *testing.T) {
	title := func(from, to string) changelogEntry {
		return changelogEntry{Changes: map[string]changelogFieldDiff{"title": {From: from, To: to}}}
	}
	now := targetScene{ID: "1", Title: "C"}
	in, plan, _ := computeRevert(title("B", "C"), now, nil, false)
	if len(plan) != 1 || plan[0] != `title: "C" → "B"` {
		t.Fatal(plan)
	}
	if _, plan, _ = computeRevert(title("A", "B"), afterRevert(now, in), nil, false); len(plan) != 1 || plan[0] != `title: "B" → "A"` {
		t.Fatal(plan)
	}
}

func TestRevertStudio(t *testing.T) {
	entry := func(d changelogFieldDiff) changelogEntry {
		return changelogEntry{Changes: map[string]changelogFieldDiff{"studio": d}}
	}
	scene := func(id, name string) targetScene { return targetScene{ID: "1", Studio: &targetEntity{id, name}} }
	none := targetScene{ID: "1"}
	for name, tc := range map[string]struct {
		diff  changelogFieldDiff
		now   targetScene
		plans int
		kept  int
	}{
		"imported":          {changelogFieldDiff{To: "Quill", ToID: "5"}, scene("5", "Quill"), 1, 0},
		"imported by alias": {changelogFieldDiff{To: "Quill Films", ToID: "5"}, scene("5", "Quill"), 1, 0},
		"no id recorded":    {changelogFieldDiff{To: "Quill"}, scene("5", "quill"), 1, 0},
		"another by now":    {changelogFieldDiff{To: "Quill", ToID: "5"}, scene("6", "Inkwell"), 0, 1},
		"never set":         {changelogFieldDiff{To: "Quill", ToID: "5"}, none, 0, 0},
		"back already":      {changelogFieldDiff{From: "Inkwell", FromID: "6", To: "Quill", ToID: "5"}, scene("6", "Inkwell"), 0, 0},
		"removed by hand":   {changelogFieldDiff{From: "Inkwell", FromID: "6", To: "Quill", ToID: "5"}, none, 0, 1},
	} {
		in, plan, _ := computeRevert(entry(tc.diff), tc.now, nil, false)
		if len(plan) != tc.plans || len(in.kept) != tc.kept {
			t.Errorf("%s: plan %q, kept %q", name, plan, in.kept)
		}
	}
}
