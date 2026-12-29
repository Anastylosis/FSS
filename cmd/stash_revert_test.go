package cmd

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	stash "github.com/Anastylosis/stash-go"
)

func TestParseRevertFields(t *testing.T) {
	t.Run("empty returns nil", func(t *testing.T) {
		got, err := parseRevertFields(nil)
		if err != nil {
			t.Fatal(err)
		}
		if got != nil {
			t.Errorf("got %v, want nil (= all fields)", got)
		}
	})

	t.Run("valid fields parsed", func(t *testing.T) {
		got, err := parseRevertFields([]string{"tags", "urls"})
		if err != nil {
			t.Fatal(err)
		}
		if !got["tags"] || !got["urls"] || got["title"] {
			t.Errorf("got %v", got)
		}
	})

	t.Run("accepts details, which --torrents records in full", func(t *testing.T) {
		if got, err := parseRevertFields([]string{"details"}); err != nil || !got["details"] {
			t.Errorf("got %v, %v", got, err)
		}
	})

	t.Run("rejects cover (not revertable)", func(t *testing.T) {
		_, err := parseRevertFields([]string{"cover"})
		if err == nil {
			t.Error("expected error for non-revertable field 'cover'")
		}
	})

	t.Run("rejects unknown", func(t *testing.T) {
		_, err := parseRevertFields([]string{"banana"})
		if err == nil {
			t.Error("expected error for unknown field")
		}
	})
}

func TestSubtractStrings(t *testing.T) {
	cases := []struct {
		from   []string
		remove []string
		want   []string
	}{
		{[]string{"a", "b", "c"}, []string{"b"}, []string{"a", "c"}},
		{[]string{"a", "b", "c"}, []string{"x"}, []string{"a", "b", "c"}},
		{[]string{"a", "b"}, []string{"a", "b"}, []string{}},
		{[]string{}, []string{"x"}, []string{}},
		{[]string{"a", "b"}, nil, []string{"a", "b"}}, // empty remove = identity
	}
	for _, c := range cases {
		got := subtractStrings(c.from, c.remove)
		if len(got) == 0 && len(c.want) == 0 {
			continue // both empty
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("subtractStrings(%v, %v) = %v, want %v", c.from, c.remove, got, c.want)
		}
	}
}

func TestEntriesForScene(t *testing.T) {
	all := []changelogEntry{
		{StashSceneID: "1", Filename: "a"},
		{StashSceneID: "2", Filename: "b"},
		{StashSceneID: "1", Filename: "c"},
	}
	got := entriesForScene(all, "1")
	if len(got) != 2 || got[0].Filename != "a" || got[1].Filename != "c" {
		t.Errorf("got %+v", got)
	}
	if entriesForScene(all, "9") != nil {
		t.Errorf("expected nil for missing scene")
	}
}

func TestRevertOrder(t *testing.T) {
	matches := []changelogEntry{
		{Filename: "oldest"},
		{Filename: "middle"},
		{Filename: "newest"},
	}

	t.Run("all reverses to newest-first", func(t *testing.T) {
		got := revertOrder(matches, true)
		if len(got) != 3 || got[0].Filename != "newest" || got[1].Filename != "middle" || got[2].Filename != "oldest" {
			t.Errorf("got %+v", got)
		}
		// Source slice must not be mutated.
		if matches[0].Filename != "oldest" {
			t.Errorf("revertOrder mutated input: %+v", matches)
		}
	})

	t.Run("not-all returns only most recent", func(t *testing.T) {
		got := revertOrder(matches, false)
		if len(got) != 1 || got[0].Filename != "newest" {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("empty returns nil", func(t *testing.T) {
		if got := revertOrder(nil, true); got != nil {
			t.Errorf("got %+v, want nil", got)
		}
	})
}

func TestComputeRevert_titleAndDate(t *testing.T) {
	entry := changelogEntry{
		StashSceneID: "42",
		Changes: map[string]changelogFieldDiff{
			"title": {From: "Original", To: "Imported"},
			"date":  {From: "2025-01-15", To: "2024-06-01"},
		},
	}
	current := stash.Scene{ID: "42", Title: "Imported", Date: "2024-06-01"}

	in, plan, skipped := computeRevert(entry, ts(current), nil, false)

	if in.scene.Title == nil || *in.scene.Title != "Original" {
		t.Errorf("title not reverted: %+v", in.scene.Title)
	}
	if in.scene.Date == nil || *in.scene.Date != "2025-01-15" {
		t.Errorf("date not reverted: %+v", in.scene.Date)
	}
	if len(skipped) != 0 {
		t.Errorf("unexpected skipped: %v", skipped)
	}
	if len(plan) != 2 {
		t.Errorf("plan should have 2 lines, got %d: %v", len(plan), plan)
	}
}

func TestComputeRevert_urlsRemovesAdded(t *testing.T) {
	entry := changelogEntry{
		StashSceneID: "42",
		Changes: map[string]changelogFieldDiff{
			"urls": {Added: []string{"https://manyvids.com/foo", "https://c4s.com/bar"}},
		},
	}
	// Stash has the imported URLs plus a manually-added one.
	current := stash.Scene{
		ID:   "42",
		URLs: []string{"https://manyvids.com/foo", "https://c4s.com/bar", "https://user-added.example/x"},
	}

	in, _, _ := computeRevert(entry, ts(current), nil, false)

	want := []string{"https://manyvids.com/foo", "https://c4s.com/bar"}
	if !reflect.DeepEqual(in.removeURLs, want) {
		t.Errorf("removeURLs = %v, want %v", in.removeURLs, want)
	}
	if in.scene.URLs != nil {
		t.Errorf("URLs must go through RemoveSceneURLs, not the update: %v", in.scene.URLs)
	}
}

func TestComputeRevert_tagsAndPerfsAreNamesNotIDs(t *testing.T) {
	// computeRevert can't resolve tag/performer NAMES → IDs (that needs a
	// Stash client). It just records the names; the apply path resolves
	// and subtracts. So in.scene.TagIDs/PerformerIDs stay empty here.
	entry := changelogEntry{
		StashSceneID: "42",
		Changes: map[string]changelogFieldDiff{
			"tags":       {Added: []string{"POV", "MILF"}},
			"performers": {Added: []string{"Alice"}},
		},
	}
	current := stash.Scene{ID: "42"}

	in, plan, _ := computeRevert(entry, ts(current), nil, false)

	if len(in.scene.TagIDs) != 0 || len(in.scene.PerformerIDs) != 0 {
		t.Errorf("computeRevert must not set IDs (needs the Stash client): %+v", in.scene)
	}
	if !reflect.DeepEqual(in.removeTagNames, []string{"POV", "MILF"}) {
		t.Errorf("removeTagNames = %v", in.removeTagNames)
	}
	if !reflect.DeepEqual(in.removePerfNames, []string{"Alice"}) {
		t.Errorf("removePerfNames = %v", in.removePerfNames)
	}
	// Both should appear in the plan.
	joined := strings.Join(plan, "|")
	if !strings.Contains(joined, "tags") || !strings.Contains(joined, "performers") {
		t.Errorf("plan missing tags or performers: %v", plan)
	}
}

func TestComputeRevert_skipsDetailsAndCover(t *testing.T) {
	entry := changelogEntry{
		StashSceneID: "42",
		Changes: map[string]changelogFieldDiff{
			"details": {From: "Old preview...", To: "New preview..."},
			"cover":   {To: "https://cdn.example/cover.jpg"},
		},
	}
	current := stash.Scene{ID: "42"}

	in, _, skipped := computeRevert(entry, ts(current), nil, false)

	if in.scene.Details != nil || in.scene.CoverImage != nil {
		t.Errorf("must not attempt to revert details/cover: %+v", in.scene)
	}
	if len(skipped) != 2 {
		t.Errorf("expected 2 skipped entries, got %d: %v", len(skipped), skipped)
	}
	sort.Strings(skipped)
	if !strings.Contains(skipped[0], "cover") || !strings.Contains(skipped[1], "details") {
		t.Errorf("skipped entries unexpected: %v", skipped)
	}
}

func TestComputeRevert_fieldsFilterRespected(t *testing.T) {
	entry := changelogEntry{
		StashSceneID: "42",
		Changes: map[string]changelogFieldDiff{
			"title": {From: "Original", To: "Imported"},
			"tags":  {Added: []string{"POV"}},
			"urls":  {Added: []string{"https://x"}},
		},
	}
	current := stash.Scene{ID: "42", Title: "Imported", URLs: []string{"https://x"}}

	// Only allow tags.
	allowed := map[string]bool{"tags": true}
	in, plan, _ := computeRevert(entry, ts(current), allowed, false)

	if in.scene.Title != nil {
		t.Error("title should not be reverted when not in allowed fields")
	}
	if in.scene.URLs != nil {
		t.Error("urls should not be reverted when not in allowed fields")
	}
	if len(in.removeTagNames) != 1 {
		t.Errorf("tags should be reverted: %+v", in.removeTagNames)
	}
	if len(plan) != 1 || !strings.Contains(plan[0], "tags") {
		t.Errorf("plan should only mention tags: %v", plan)
	}
}

func TestComputeRevert_emptyAddedIsNoop(t *testing.T) {
	// A changelog entry where urls/tags/performers were tracked but the
	// Added list is empty (defensive — shouldn't normally happen).
	entry := changelogEntry{
		StashSceneID: "42",
		Changes: map[string]changelogFieldDiff{
			"urls":       {Added: []string{}},
			"tags":       {Added: nil},
			"performers": {},
		},
	}
	in, plan, _ := computeRevert(entry, ts(stash.Scene{ID: "42"}), nil, false)

	if in.scene.URLs != nil || in.removeTagNames != nil || in.removePerfNames != nil {
		t.Errorf("empty Added lists should be no-op: %+v", in)
	}
	if len(plan) != 0 {
		t.Errorf("plan should be empty: %v", plan)
	}
}

func TestLoadChangelog_missingFileError(t *testing.T) {
	_, err := loadChangelog(changelogFile(t.TempDir()))
	if err == nil {
		t.Error("expected error when changelog is missing")
	}
	if !strings.Contains(err.Error(), "no changelog") {
		t.Errorf("error should mention missing file, got: %v", err)
	}
}

func TestLoadChangelog_emptyFileReturnsEmpty(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "fss-stashbox-changelog.json"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := loadChangelog(changelogFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("empty file should yield empty entries, got %v", got)
	}
}

func TestLoadChangelog_roundTrip(t *testing.T) {
	dir := t.TempDir()
	want := []changelogEntry{
		{
			StashSceneID: "1",
			Timestamp:    time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC),
			Filename:     "a.mp4",
			Changes: map[string]changelogFieldDiff{
				"title": {From: "old", To: "new"},
				"tags":  {Added: []string{"POV"}},
			},
		},
	}
	writeChangelog(t, filepath.Join(dir, "fss-stashbox-changelog.json"), want)

	got, err := loadChangelog(changelogFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d entries, want 1", len(got))
	}
	if got[0].StashSceneID != "1" || got[0].Changes["title"].From != "old" {
		t.Errorf("round-trip mismatch: %+v", got)
	}
}

// --- revert id arithmetic ----------------------------------------------------
//
// `stash revert` works by subtracting the IDs an import added from whatever the
// scene carries now. Getting that arithmetic wrong either strips tags the user
// added by hand or leaves imported ones behind, and until now none of it was
// covered.

func TestSubtractIDs(t *testing.T) {
	cases := []struct {
		name         string
		from, remove []string
		want         []string
	}{
		{"removes the listed ids", []string{"1", "2", "3"}, []string{"2"}, []string{"1", "3"}},
		{"nothing to remove", []string{"1", "2"}, nil, []string{"1", "2"}},
		{"removing an absent id is a no-op", []string{"1"}, []string{"9"}, []string{"1"}},
		{"removing everything empties it", []string{"1", "2"}, []string{"1", "2"}, []string{}},
		{"empty source stays empty", nil, []string{"1"}, []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := subtractIDs(c.from, c.remove)
			if len(got) != len(c.want) {
				t.Fatalf("subtractIDs(%v, %v) = %v, want %v", c.from, c.remove, got, c.want)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Errorf("subtractIDs(%v, %v) = %v, want %v", c.from, c.remove, got, c.want)
					break
				}
			}
		})
	}
}

// Order is preserved so a revert does not reshuffle the user's tag list.
func TestSubtractIDsPreservesOrder(t *testing.T) {
	got := subtractIDs([]string{"c", "a", "b", "d"}, []string{"b"})
	want := []string{"c", "a", "d"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("subtractIDs = %v, want %v", got, want)
		}
	}
}

// A tag named in the changelog may have been deleted from Stash since the
// import. Those names must be dropped silently — there is nothing to remove —
// rather than failing the revert.
func TestResolveExistingTagIDsDropsUnknownNames(t *testing.T) {
	f := newFakeStash(t)
	f.existingTags = map[string]string{"FSS": "t9"}

	ids, err := resolveExistingTagIDs(context.Background(), tgt(f.client()), []string{"FSS", "deleted-since-import"})
	if err != nil {
		t.Fatalf("resolveExistingTagIDs: %v", err)
	}
	if len(ids) != 1 || ids[0] != "t9" {
		t.Errorf("ids = %v, want just the tag that still exists", ids)
	}
}

func TestResolveExistingPerfIDsDropsUnknownNames(t *testing.T) {
	f := newFakeStash(t)
	f.existingPerf = map[string]string{"Someone": "p9"}

	ids, err := resolveExistingPerfIDs(context.Background(), tgt(f.client()), []string{"Someone", "gone"})
	if err != nil {
		t.Fatalf("resolveExistingPerfIDs: %v", err)
	}
	if len(ids) != 1 || ids[0] != "p9" {
		t.Errorf("ids = %v, want just the performer that still exists", ids)
	}
}

// --- revert guards and the reverted marker ------------------------------------

// revertStash serves one scene whose file is `basename` and counts writes.
func revertStash(t *testing.T, basename string) (*recStash, *stash.Client) {
	t.Helper()
	s := newRecStash(t, func(r recReq) string {
		if strings.Contains(r.Query, "findScene(") {
			return `{"findScene":{"id":"42","title":"New","files":[{"basename":"` + basename + `","path":"/v/` + basename + `"}]}}`
		}
		return ""
	})
	return s, s.client()
}

func titleEntry(file string, at time.Time) changelogEntry {
	return changelogEntry{
		StashSceneID: "42", Timestamp: at, Filename: file,
		Changes: map[string]changelogFieldDiff{"title": {From: "Old", To: "New"}},
	}
}

func TestRevertScene_skipsAndCountsAFilenameMismatch(t *testing.T) {
	s, client := revertStash(t, "other.mp4")
	dir := t.TempDir()
	e := titleEntry("a.mp4", time.Now())
	writeChangelog(t, changelogFile(dir), []changelogEntry{e})

	var applied, failed int
	out := captureStdout(t, func() {
		applied, failed, _, _ = revertScene(context.Background(), tgt(client), newEntityLookup(context.Background(), client), changelogFile(dir), "42", []changelogEntry{e}, nil, true, false, nil)
	})
	if applied != 0 || failed != 1 {
		t.Errorf("applied=%d failed=%d, want 0 and 1", applied, failed)
	}
	if n := len(s.with("sceneUpdate")); n != 0 {
		t.Errorf("sceneUpdate calls = %d, want none for a different scene", n)
	}
	if !strings.Contains(out, "skipped") || !strings.Contains(out, "--force") {
		t.Errorf("output = %q", out)
	}
	got, _ := loadChangelog(changelogFile(dir))
	if got[0].RevertedAt != nil {
		t.Error("a skipped entry was marked reverted")
	}
}

func TestRevertScene_forceOverridesTheFilenameCheck(t *testing.T) {
	s, client := revertStash(t, "other.mp4")
	dir := t.TempDir()
	e := titleEntry("a.mp4", time.Now())
	writeChangelog(t, changelogFile(dir), []changelogEntry{e})

	var applied, failed int
	captureStdout(t, func() {
		applied, failed, _, _ = revertScene(context.Background(), tgt(client), newEntityLookup(context.Background(), client), changelogFile(dir), "42", []changelogEntry{e}, nil, true, true, nil)
	})
	if applied != 1 || failed != 0 || len(s.with("sceneUpdate")) != 1 {
		t.Errorf("applied=%d failed=%d updates=%d", applied, failed, len(s.with("sceneUpdate")))
	}
}

func TestRevertScene_marksEntryAndSecondRevertSkipsIt(t *testing.T) {
	s, client := revertStash(t, "a.mp4")
	dir := t.TempDir()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	writeChangelog(t, changelogFile(dir), []changelogEntry{titleEntry("a.mp4", at), titleEntry("a.mp4", at.Add(time.Hour))})
	entries, _ := loadChangelog(changelogFile(dir))

	run := func(allowed map[string]bool) (int, int) {
		entries, _ = loadChangelog(changelogFile(dir))
		var applied, matched int
		captureStdout(t, func() {
			applied, _, matched, _ = revertScene(context.Background(), tgt(client), newEntityLookup(context.Background(), client), changelogFile(dir), "42", revertOrder(entries, true), allowed, true, false, nil)
		})
		return applied, matched
	}

	if applied, _ := run(map[string]bool{"title": true}); applied != 2 {
		t.Fatalf("applied = %d, want 2", applied)
	}
	if entries, _ = loadChangelog(changelogFile(dir)); entries[0].RevertedAt != nil || entries[1].RevertedAt != nil {
		t.Fatal("a --fields revert must not mark entries: the rest of the entry is still unreverted")
	}
	if applied, _ := run(nil); applied != 2 {
		t.Fatalf("applied = %d, want 2", applied)
	}
	entries, _ = loadChangelog(changelogFile(dir))
	if entries[0].RevertedAt == nil || entries[1].RevertedAt == nil {
		t.Fatalf("entries not marked: %+v", entries)
	}
	before := len(s.with("sceneUpdate"))
	if applied, matched := run(nil); applied != 0 || matched != 0 {
		t.Errorf("second revert applied=%d matched=%d, want 0 and 0", applied, matched)
	}
	if n := len(s.with("sceneUpdate")); n != before {
		t.Errorf("sceneUpdate calls grew from %d to %d on a second revert", before, n)
	}
}

// A changelog written by a newer build may carry fields this one does not
// know; neither appending nor marking an entry may drop them.
func TestChangelogRewritesPreserveUnknownFields(t *testing.T) {
	dir := t.TempDir()
	path := changelogFile(dir)
	const seed = `[{"stash_scene_id":"42","timestamp":"2026-01-02T03:04:05Z","filename":"a.mp4",` +
		`"changes":{"title":{"from":"Old","to":"New","future_diff":1}},"future_entry":{"k":[1,2]}}]`
	if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := appendChangelog(dir, stashChangelogName, []changelogEntry{titleEntry("b.mp4", time.Now())}); err != nil {
		t.Fatal(err)
	}
	entries, err := loadChangelog(changelogFile(dir))
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries=%d err=%v", len(entries), err)
	}
	if err := markReverted(t.Context(), changelogFile(dir), entries[0]); err != nil {
		t.Fatal(err)
	}

	data, _ := os.ReadFile(path)
	for _, want := range []string{`"future_entry"`, `"future_diff"`, `"reverted_at"`, `"b.mp4"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("rewritten changelog lost %s:\n%s", want, data)
		}
	}
	entries, _ = loadChangelog(changelogFile(dir))
	if entries[0].RevertedAt == nil || entries[1].RevertedAt != nil {
		t.Errorf("marker on the wrong entry: %+v", entries)
	}
}
