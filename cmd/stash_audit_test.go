package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	stash "github.com/Anastylosis/stash-go"

	"github.com/Anastylosis/FSS/match"
)

// recStash answers GraphQL requests from a per-test function and records
// every request body.
type recStash struct {
	mu   sync.Mutex
	reqs []recReq
	srv  *httptest.Server
}

type recReq struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

func newRecStash(t *testing.T, answer func(r recReq) string) *recStash {
	t.Helper()
	s := &recStash{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req recReq
		_ = json.NewDecoder(r.Body).Decode(&req)
		s.mu.Lock()
		s.reqs = append(s.reqs, req)
		s.mu.Unlock()
		resp := `{}`
		if answer != nil {
			if a := answer(req); a != "" {
				resp = a
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"data":%s}`, resp)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *recStash) client() *stash.Client { return stash.NewClient(s.srv.URL) }

func (s *recStash) with(substr string) []recReq {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []recReq
	for _, r := range s.reqs {
		if strings.Contains(r.Query, substr) {
			out = append(out, r)
		}
	}
	return out
}

func TestBuildChanges_caseInsensitiveNamesAreNotAdditions(t *testing.T) {
	ss := stash.Scene{
		Tags:       []stash.Tag{{ID: "1", Name: "JOI"}},
		Performers: []stash.Performer{{ID: "2", Name: "Jane Eyre"}},
		Studio:     &stash.Studio{ID: "3", Name: "Acme"},
	}
	merged := match.MergedScene{Performers: []string{"jane  eyre"}, Studio: "ACME"}
	changes := buildChanges(ts(ss), merged, nil, []string{"joi"}, false, false)
	if len(changes) != 0 {
		t.Fatalf("case/space-only differences produced changes: %+v", changes)
	}
}

func TestBuildChanges_studioRecordsPreviousID(t *testing.T) {
	ss := stash.Scene{Studio: &stash.Studio{ID: "9", Name: "Old"}}
	changes := buildChanges(ts(ss), match.MergedScene{Studio: "New"}, nil, nil, false, false)
	if got := changes["studio"]; got.FromID != "9" || got.From != "Old" {
		t.Fatalf("studio diff = %+v", got)
	}
}

func TestDiffScene_tagAndCategoryWithSameNameListedOnce(t *testing.T) {
	merged := match.MergedScene{Tags: []string{"Anal"}, Categories: []string{"anal", "Teen"}}
	changes, allTags, _ := diffScene(ts(stash.Scene{}), merged, importOpts{tagName: "FSS"})
	if got := changes["tags"].Added; !reflect.DeepEqual(got, []string{"Anal", "Teen", "FSS"}) {
		t.Fatalf("added = %v (allTags %v)", got, allTags)
	}
}

func TestStashFilename(t *testing.T) {
	tests := []struct {
		name string
		file stash.File
		want string
	}{
		{"basename wins", stash.File{Basename: "A.mp4", Path: `D:\v\B.mp4`}, "A.mp4"},
		{"windows path without basename", stash.File{Path: `D:\Videos\Scene Title.mp4`}, "Scene Title.mp4"},
		{"unix path without basename", stash.File{Path: "/v/x.mp4"}, "x.mp4"},
	}
	for _, tc := range tests {
		if got := stashFilename(ts(stash.Scene{Files: []stash.File{tc.file}})); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
	if stashFilename(ts(stash.Scene{})) != "" {
		t.Error("scene without files should have no filename")
	}
}

func TestDropAlreadyPresent_aliasResolvedTagIsNotAnAddition(t *testing.T) {
	s := newRecStash(t, func(r recReq) string {
		v, _ := r.Variables["v"].(string)
		switch {
		case strings.Contains(r.Query, "aliases"):
			if v == "Female Domination" {
				return `{"findTags":{"tags":[{"id":"7","name":"Femdom","aliases":["Female Domination"]}]}}`
			}
			return `{"findTags":{"tags":[]}}`
		case strings.Contains(r.Query, "findTags"):
			return `{"findTags":{"tags":[]}}`
		}
		return ""
	})
	ss := stash.Scene{Tags: []stash.Tag{{ID: "7", Name: "Femdom"}}}
	changes := map[string]changelogFieldDiff{"tags": {Added: []string{"Female Domination"}}}
	got := dropAlreadyPresent(changes, ts(ss), newEntityLookup(context.Background(), s.client()))
	if len(got) != 0 {
		t.Fatalf("alias-only difference still counted: %+v", got)
	}
}

func TestFind_rejectsWildcardMatchOfAnotherEntity(t *testing.T) {
	s := newRecStash(t, func(r recReq) string {
		switch {
		case strings.Contains(r.Query, "findTags"):
			return `{"findTags":{"tags":[{"id":"5","name":"fssXimport","aliases":["fssXalias"]}]}}`
		case strings.Contains(r.Query, "findPerformers"):
			return `{"findPerformers":{"performers":[{"id":"6","name":"fssXimport"}]}}`
		case strings.Contains(r.Query, "findStudios"):
			return `{"findStudios":{"studios":[{"id":"7","name":"fssXimport"}]}}`
		}
		return ""
	})
	l := newEntityLookup(context.Background(), s.client())
	if _, found, err := l.findTag("fss_import"); err != nil || found {
		t.Errorf("tag fss_import matched fssXimport: found=%v err=%v", found, err)
	}
	if _, found, err := l.findTag("fss_alias"); err != nil || found {
		t.Errorf("tag alias fss_alias matched fssXalias: found=%v err=%v", found, err)
	}
	if _, found, err := l.findPerformer("fss_import"); err != nil || found {
		t.Errorf("performer fss_import matched fssXimport: found=%v err=%v", found, err)
	}
	if _, found, err := l.findStudio("fss_import"); err != nil || found {
		t.Errorf("studio fss_import matched fssXimport: found=%v err=%v", found, err)
	}
}

func TestRecordAddedIDs(t *testing.T) {
	changes := map[string]changelogFieldDiff{
		"tags":       {Added: []string{"a", "planned-only"}},
		"performers": {Added: []string{"p"}},
		"urls":       {Added: []string{"https://planned"}},
		"title":      {From: "x", To: "y"},
	}
	got := recordAddedIDs(changes, sceneResult{addedTagIDs: []string{"10"}, addedTagNames: []string{"a"}})
	if !reflect.DeepEqual(got["tags"], changelogFieldDiff{Added: []string{"a"}, AddedIDs: []string{"10"}}) {
		t.Errorf("tags = %+v, want only what was added, names paired with ids", got["tags"])
	}
	if _, ok := got["performers"]; ok {
		t.Error("performers gained nothing and must not be recorded")
	}
	if _, ok := got["urls"]; ok {
		t.Error("urls gained nothing and must not be recorded")
	}
	if _, ok := got["title"]; !ok {
		t.Error("scalar field dropped")
	}
}

func TestComputeRevert_studioAndOrganized(t *testing.T) {
	entry := changelogEntry{Changes: map[string]changelogFieldDiff{
		"studio":    {From: "Old", To: "New", FromID: "9"},
		"organized": {From: false, To: true},
	}}
	in, plan, skipped := computeRevert(entry, ts(stash.Scene{ID: "1"}), nil)
	if in.scene.StudioID == nil || *in.scene.StudioID != "9" {
		t.Errorf("studio id not restored: %+v", in.scene)
	}
	if in.scene.Organized == nil || *in.scene.Organized {
		t.Errorf("organized not reset: %+v", in.scene.Organized)
	}
	if len(plan) != 2 || len(skipped) != 0 {
		t.Errorf("plan=%v skipped=%v", plan, skipped)
	}

	none := changelogEntry{Changes: map[string]changelogFieldDiff{"studio": {To: "New"}}}
	in, _, skipped = computeRevert(none, ts(stash.Scene{ID: "1"}), nil)
	if len(skipped) != 0 || !reflect.DeepEqual(in.clearFields, []string{"studio_id"}) {
		t.Errorf("studio with no previous value must be cleared, skipped=%v clear=%v", skipped, in.clearFields)
	}
}

func TestComputeRevert_emptiedListsAndScalarsAreCleared(t *testing.T) {
	entry := changelogEntry{Changes: map[string]changelogFieldDiff{
		"urls":  {Added: []string{"https://a"}},
		"title": {To: "T"},
		"date":  {To: "2026-01-01"},
	}}
	cur := stash.Scene{ID: "1", Title: "T", Date: "2026-01-01", URLs: []string{"https://a"}}
	in, _, _ := computeRevert(entry, ts(cur), nil)
	if in.scene.URLs != nil || in.scene.Title != nil || in.scene.Date != nil {
		t.Errorf("empty values must not go through the update: %+v", in.scene)
	}
	got := append([]string(nil), in.clearFields...)
	sort.Strings(got)
	if !reflect.DeepEqual(got, []string{"date", "title"}) {
		t.Errorf("clearFields = %v, want date,title", got)
	}
	if !reflect.DeepEqual(in.removeURLs, []string{"https://a"}) {
		t.Errorf("removeURLs = %v", in.removeURLs)
	}
}

func TestApplyRevert_removesByRecordedIDAndClearsEmptied(t *testing.T) {
	s := newRecStash(t, nil)
	in := revertInput{
		removeTagIDs:  []string{"10"},
		removePerfIDs: []string{"20"},
		removeURLs:    []string{"https://a"},
		clearFields:   []string{"title"},
	}
	l := newEntityLookup(context.Background(), s.client())
	if err := applyRevert(context.Background(), l, in, ts(stash.Scene{ID: "42"})); err != nil {
		t.Fatal(err)
	}
	if n := len(s.with("bulkSceneUpdate")); n != 3 {
		t.Errorf("bulk updates = %d, want 3 (urls, tags, performers)", n)
	}
	var sawURLs bool
	for _, r := range s.with("bulkSceneUpdate") {
		b, _ := json.Marshal(r.Variables)
		if strings.Contains(string(b), `"REMOVE"`) && strings.Contains(string(b), "https://a") {
			sawURLs = true
		}
	}
	if !sawURLs {
		t.Error("the imported URL was not removed with a bulk REMOVE")
	}
	if n := len(s.with("findTags")); n != 0 {
		t.Errorf("recorded IDs must not be re-resolved by name, saw %d lookups", n)
	}
	for _, r := range s.with("sceneUpdate") {
		input, _ := r.Variables["input"].(map[string]any)
		if _, ok := input["urls"]; ok {
			t.Error("urls reached sceneUpdate")
		}
		if v, ok := input["title"]; !ok || v != nil {
			t.Errorf("title not cleared: %v", input)
		}
	}
}

func TestApplyRevert_neverSendsAnEmptyListToUpdateScene(t *testing.T) {
	s := newRecStash(t, nil)
	entry := changelogEntry{Changes: map[string]changelogFieldDiff{
		"urls":       {Added: []string{"https://a"}},
		"tags":       {Added: []string{"t"}, AddedIDs: []string{"10"}},
		"performers": {Added: []string{"p"}, AddedIDs: []string{"20"}},
		"title":      {From: "Old", To: "New"},
	}}
	cur := stash.Scene{ID: "42", URLs: []string{"https://a"}, Tags: []stash.Tag{{ID: "10"}}, Performers: []stash.Performer{{ID: "20"}}}
	in, _, _ := computeRevert(entry, ts(cur), nil)
	if err := applyRevert(context.Background(), newEntityLookup(context.Background(), s.client()), in, ts(cur)); err != nil {
		t.Fatal(err)
	}
	for _, r := range s.with("sceneUpdate") {
		input, _ := r.Variables["input"].(map[string]any)
		for _, k := range []string{"urls", "tag_ids", "performer_ids"} {
			if _, ok := input[k]; ok {
				t.Errorf("%s reached sceneUpdate: %v", k, input)
			}
		}
	}
}

func TestApplyRevert_clearingStudioSendsNull(t *testing.T) {
	s := newRecStash(t, nil)
	in := revertInput{clearFields: []string{"studio_id"}}
	if err := applyRevert(context.Background(), newEntityLookup(context.Background(), s.client()), in, ts(stash.Scene{ID: "42"})); err != nil {
		t.Fatal(err)
	}
	reqs := s.with("sceneUpdate")
	if len(reqs) != 1 {
		t.Fatalf("sceneUpdate calls = %d", len(reqs))
	}
	input, _ := reqs[0].Variables["input"].(map[string]any)
	if v, ok := input["studio_id"]; !ok || v != nil {
		t.Errorf("studio_id = %v (present=%v), want null", v, ok)
	}
}

// A failed re-fetch mid-`--all` must stop that scene's remaining entries: they
// would be computed against the state from before the revert that just landed.
func TestRevertScene_failedRefetchStopsOlderEntries(t *testing.T) {
	var mu sync.Mutex
	var fetches, updates int
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req recReq
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(req.Query, "findScene("):
			fetches++
			if fetches > 1 {
				_, _ = fmt.Fprint(w, `{"errors":[{"message":"boom"}]}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"data":{"findScene":{"id":"42","title":"C"}}}`)
		case strings.Contains(req.Query, "sceneUpdate"):
			updates++
			_, _ = fmt.Fprint(w, `{"data":{"sceneUpdate":{"id":"42"}}}`)
		default:
			_, _ = fmt.Fprint(w, `{"data":{}}`)
		}
	}))
	t.Cleanup(ts.Close)

	client := stash.NewClient(ts.URL)
	entries := []changelogEntry{
		{StashSceneID: "42", Changes: map[string]changelogFieldDiff{"title": {From: "B", To: "C"}}},
		{StashSceneID: "42", Changes: map[string]changelogFieldDiff{"title": {From: "A", To: "B"}}},
	}
	dir := t.TempDir()
	writeChangelog(t, filepath.Join(dir, "fss-stashbox-changelog.json"), entries)
	var applied, failed int
	stderr := captureStderr(t, func() {
		applied, failed, _, _ = revertScene(context.Background(), tgt(client), newEntityLookup(context.Background(), client), changelogFile(dir), "42", entries, nil, true, false, nil)
	})
	if applied != 1 || failed != 1 {
		t.Errorf("applied=%d failed=%d, want 1 and 1", applied, failed)
	}
	if updates != 1 || fetches != 2 {
		t.Errorf("updates=%d fetches=%d, want 1 and 2: the older entry must not be reverted", updates, fetches)
	}
	if !strings.Contains(stderr, "re-fetching scene 42") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestApplyRevert_legacyNamesResolveThroughAlias(t *testing.T) {
	s := newRecStash(t, func(r recReq) string {
		if strings.Contains(r.Query, "aliases") {
			return `{"findTags":{"tags":[{"id":"7","name":"Femdom","aliases":["Female Domination"]}]}}`
		}
		if strings.Contains(r.Query, "findTags") {
			return `{"findTags":{"tags":[]}}`
		}
		return ""
	})
	l := newEntityLookup(context.Background(), s.client())
	in := revertInput{removeTagNames: []string{"Female Domination"}}
	if err := applyRevert(context.Background(), l, in, ts(stash.Scene{ID: "42"})); err != nil {
		t.Fatal(err)
	}
	reqs := s.with("bulkSceneUpdate")
	if len(reqs) != 1 {
		t.Fatalf("bulk updates = %d", len(reqs))
	}
	b, _ := json.Marshal(reqs[0].Variables)
	if !strings.Contains(string(b), `"7"`) {
		t.Errorf("alias-resolved tag not removed: %s", b)
	}
}

func TestAppendChangelog_createsDirAtomicallyAndSurvivesConcurrentWriters(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing", "out")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := appendChangelog(dir, stashChangelogName, []changelogEntry{{StashSceneID: fmt.Sprint(i)}}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	entries, err := loadChangelog(changelogFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 8 {
		t.Fatalf("lost entries under concurrent writers: %d of 8", len(entries))
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".fss-tmp-*"))
	if len(left) != 0 {
		t.Errorf("temp files left behind: %v", left)
	}
}

func TestAppendChangelog_failureIsAnError(t *testing.T) {
	file := filepath.Join(t.TempDir(), "afile")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := appendChangelog(filepath.Join(file, "sub"), stashChangelogName, []changelogEntry{{}}); err == nil {
		t.Fatal("expected an error when the directory cannot be created")
	}
}

func TestChangelogWriter_flushesInBatches(t *testing.T) {
	dir := t.TempDir()
	w := &changelogWriter{dir: dir, name: stashChangelogName}
	for i := 0; i < changelogFlushEvery; i++ {
		w.add(changelogEntry{StashSceneID: fmt.Sprint(i)})
	}
	if e, _ := loadChangelog(changelogFile(dir)); len(e) != changelogFlushEvery {
		t.Fatalf("batch not written before the end of the run: %d", len(e))
	}
	w.add(changelogEntry{StashSceneID: "last"})
	if err := w.flush(); err != nil {
		t.Fatal(err)
	}
	if e, _ := loadChangelog(changelogFile(dir)); len(e) != changelogFlushEvery+1 {
		t.Fatalf("final flush lost entries: %d", len(e))
	}
}
