package cmd

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	stash "github.com/Anastylosis/stash-go"
)

// idStash serves findScene with the given files and answers the by-ID lookups
// from the maps (id -> JSON object); a missing id is "not found".
func idStash(t *testing.T, files []string, tags, perfs, studios map[string]string) (*recStash, *stash.Client) {
	t.Helper()
	s := newRecStash(t, func(r recReq) string {
		id, _ := r.Variables["id"].(string)
		obj := func(m map[string]string) string {
			if v, ok := m[id]; ok {
				return v
			}
			return "null"
		}
		switch {
		case strings.Contains(r.Query, "findScene("):
			var fs []string
			for _, f := range files {
				fs = append(fs, fmt.Sprintf(`{"basename":%q,"path":"/v/%s"}`, f, f))
			}
			return `{"findScene":{"id":"42","title":"New","files":[` + strings.Join(fs, ",") + `]}}`
		case strings.Contains(r.Query, "findTag("):
			return `{"findTag":` + obj(tags) + `}`
		case strings.Contains(r.Query, "findPerformer("):
			return `{"findPerformer":` + obj(perfs) + `}`
		case strings.Contains(r.Query, "findStudio("):
			return `{"findStudio":` + obj(studios) + `}`
		}
		return ""
	})
	return s, s.client()
}

func TestVerifyRevert_keepsOnlyIDsStillNamedAsRecorded(t *testing.T) {
	_, c := idStash(t, nil,
		map[string]string{
			"10": `{"id":"10","name":"a"}`,                                      // case folded
			"11": `{"id":"11","name":"Other"}`,                                  // reused id
			"13": `{"id":"13","name":"Femdom","aliases":["Female Domination"]}`, // resolved through an alias at import
		},
		map[string]string{"20": `{"id":"20","name":"Someone Else"}`},
		map[string]string{"9": `{"id":"9","name":"Elsewhere"}`})
	studio := "9"
	in := revertInput{
		removeTagIDs:    []string{"10", "11", "12", "13"},
		removeTagNames:  []string{"A", "B", "Female Domination"},
		removePerfIDs:   []string{"20"},
		removePerfNames: []string{"Jane"},
		studioFromName:  "Old",
	}
	in.scene.StudioID = &studio

	notReverted, gone, err := verifyRevert(context.Background(), tgt(c), &in)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in.removeTagIDs, []string{"10", "13"}) || len(in.removePerfIDs) != 0 || in.scene.StudioID != nil {
		t.Errorf("tags=%v perfs=%v studio=%v", in.removeTagIDs, in.removePerfIDs, in.scene.StudioID)
	}
	if in.removeTagNames != nil || in.removePerfNames != nil {
		t.Error("names kept: applyRevert would fall back to removing by name what the ID check refused")
	}
	joined := strings.Join(notReverted, "\n")
	for _, want := range []string{`tag 11 is now "Other"`, `performer 20 is now "Someone Else"`, `studio 9 is now "Elsewhere"`} {
		if !strings.Contains(joined, want) {
			t.Errorf("report lacks %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "tag 12") {
		t.Errorf("a deleted tag is nothing to remove, not a skip:\n%s", joined)
	}
	if len(gone) != 1 || !strings.Contains(gone[0], "tag 12") {
		t.Errorf("gone = %v, want the deleted tag reported", gone)
	}
}

func TestVerifyRevert_legacyNamesAreLeftToTheNameLookup(t *testing.T) {
	s, c := idStash(t, nil, nil, nil, nil)
	in := revertInput{removeTagNames: []string{"A"}, removePerfNames: []string{"P"}, studioName: "Old"}
	if notReverted, _, err := verifyRevert(context.Background(), tgt(c), &in); err != nil || len(notReverted) != 0 {
		t.Fatalf("notReverted=%v err=%v", notReverted, err)
	}
	if len(s.reqs) != 0 || !reflect.DeepEqual(in.removeTagNames, []string{"A"}) || in.studioName != "Old" {
		t.Errorf("requests=%d in=%+v", len(s.reqs), in)
	}
}

func tagEntry(file string) changelogEntry {
	return changelogEntry{
		StashSceneID: "42", Timestamp: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Filename: file,
		Changes: map[string]changelogFieldDiff{"tags": {Added: []string{"A"}, AddedIDs: []string{"10"}}},
	}
}

func revertOnce(t *testing.T, c *stash.Client, dir string, e changelogEntry, apply bool) (applied, failed, matched int, out string) {
	t.Helper()
	writeChangelog(t, changelogFile(dir), []changelogEntry{e})
	entries, _ := loadChangelog(changelogFile(dir))
	out = captureStdout(t, func() {
		applied, failed, matched, _ = revertScene(context.Background(), tgt(c), newEntityLookup(context.Background(), c), changelogFile(dir), "42", entries, nil, apply, false, nil)
	})
	return applied, failed, matched, out
}

func removedTagIDs(s *recStash) []any {
	var ids []any
	for _, r := range s.with("bulkSceneUpdate") {
		in, _ := r.Variables["input"].(map[string]any)
		if spec, ok := in["tag_ids"].(map[string]any); ok && spec["mode"] == "REMOVE" {
			got, _ := spec["ids"].([]any)
			ids = append(ids, got...)
		}
	}
	return ids
}

func TestRevertScene_reusedIDIsNotRemovedAndEntryStaysUnstamped(t *testing.T) {
	s, c := idStash(t, []string{"a.mp4"}, map[string]string{"10": `{"id":"10","name":"Other"}`}, nil, nil)
	dir := t.TempDir()
	applied, failed, _, out := revertOnce(t, c, dir, tagEntry("a.mp4"), true)
	if ids := removedTagIDs(s); len(ids) != 0 {
		t.Errorf("removed tags %v: the id now names another tag", ids)
	}
	if applied != 1 || failed != 1 || !strings.Contains(out, "not reverted: tag 10") {
		t.Errorf("applied=%d failed=%d out=%q", applied, failed, out)
	}
	if got, _ := loadChangelog(changelogFile(dir)); got[0].RevertedAt != nil {
		t.Error("entry stamped reverted although its tag was left on the scene")
	}
}

func TestRevertScene_verifiedIDIsRemoved(t *testing.T) {
	s, c := idStash(t, []string{"a.mp4"}, map[string]string{"10": `{"id":"10","name":"A"}`}, nil, nil)
	dir := t.TempDir()
	applied, failed, _, _ := revertOnce(t, c, dir, tagEntry("a.mp4"), true)
	if ids := removedTagIDs(s); !reflect.DeepEqual(ids, []any{"10"}) || applied != 1 || failed != 0 {
		t.Errorf("removed=%v applied=%d failed=%d", ids, applied, failed)
	}
	if got, _ := loadChangelog(changelogFile(dir)); got[0].RevertedAt == nil {
		t.Error("fully reverted entry not stamped")
	}
}

func TestRevertScene_dryRunLooksNothingUpByID(t *testing.T) {
	s, c := idStash(t, []string{"a.mp4"}, nil, nil, nil)
	revertOnce(t, c, t.TempDir(), tagEntry("a.mp4"), false)
	for _, q := range []string{"findTag(", "findPerformer(", "findStudio(", "bulkSceneUpdate", "sceneUpdate"} {
		if n := len(s.with(q)); n != 0 {
			t.Errorf("dry run sent %d %s requests", n, q)
		}
	}
}

// Entries without a recorded filename cannot be checked and proceed; the ID
// check still guards what they remove.
func TestRevertScene_emptyRecordedFilenameProceeds(t *testing.T) {
	_, c := idStash(t, []string{"other.mp4"}, map[string]string{"10": `{"id":"10","name":"A"}`}, nil, nil)
	applied, failed, matched, _ := revertOnce(t, c, t.TempDir(), tagEntry(""), true)
	if applied != 1 || failed != 0 || matched != 1 {
		t.Errorf("applied=%d failed=%d matched=%d", applied, failed, matched)
	}
}

func TestRevertScene_anyOfSeveralFilesMatches(t *testing.T) {
	files := []string{"primary.mp4", "a.mp4"}
	_, c := idStash(t, files, map[string]string{"10": `{"id":"10","name":"A"}`}, nil, nil)
	if applied, failed, _, _ := revertOnce(t, c, t.TempDir(), tagEntry("a.mp4"), true); applied != 1 || failed != 0 {
		t.Errorf("second file: applied=%d failed=%d", applied, failed)
	}
	applied, failed, _, out := revertOnce(t, c, t.TempDir(), tagEntry("b.mp4"), true)
	if applied != 0 || failed != 1 || !strings.Contains(out, `"primary.mp4", "a.mp4"`) {
		t.Errorf("no file: applied=%d failed=%d out=%q", applied, failed, out)
	}
}
