package cmd

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	stash "github.com/Anastylosis/stash-go"

	"github.com/Anastylosis/FSS/match"
)

// Step 2 of applyScene: what the URL, tag and performer adds record depends on
// what Stash holds, not on what fss believes it sent.

func tagsOnly() importOpts {
	return importOpts{apply: true, allowedFields: map[string]bool{"tags": true}, tagName: "fss"}
}

func shortTimeoutClient(f *fakeStash) *stash.Client {
	return stash.NewClient(f.srv.URL, stash.WithHTTPClient(&http.Client{Timeout: 100 * time.Millisecond}))
}

func failureNames(fs []importFailure, op string) []string {
	var out []string
	for _, f := range fs {
		if f.Op == op {
			out = append(out, f.Name)
		}
	}
	return out
}

func TestApplyScene_addTimedOutButLandedIsRecorded(t *testing.T) {
	f := newFakeStash(t)
	f.bulkDelay = 400 * time.Millisecond
	c := shortTimeoutClient(f)
	ss := stash.Scene{ID: "1", Files: []stash.File{{Path: "/v/a.mp4"}}}

	var res sceneResult
	stderr := captureStderr(t, func() {
		var err error
		res, err = applyScene(context.Background(), newEntityLookup(context.Background(), c), ts(ss), match.MergedScene{}, nil, nil, "imp1", tagsOnly())
		if err != nil {
			t.Errorf("applyScene: %v", err)
		}
	})
	if len(res.failures) != 0 {
		t.Errorf("failures = %v, want none: the add landed", res.failures)
	}
	if !reflect.DeepEqual(res.addedTagIDs, []string{"imp1"}) || !reflect.DeepEqual(res.addedTagNames, []string{"fss"}) {
		t.Errorf("added = %v %v, want the tag that landed recorded", res.addedTagIDs, res.addedTagNames)
	}
	if !strings.Contains(stderr, "Stash applied it") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestApplyScene_addTimedOutAndAbsentIsAFailure(t *testing.T) {
	f := newFakeStash(t)
	f.bulkDelay, f.bulkNoApply = 400*time.Millisecond, true
	ss := stash.Scene{ID: "1", Files: []stash.File{{Path: "/v/a.mp4"}}}

	res, err := applyScene(context.Background(), newEntityLookup(context.Background(), shortTimeoutClient(f)), ts(ss), match.MergedScene{}, nil, nil, "imp1", tagsOnly())
	if err != nil {
		t.Fatalf("applyScene: %v", err)
	}
	if len(res.addedTagIDs) != 0 || !reflect.DeepEqual(failureNames(res.failures, "tag"), []string{"fss"}) {
		t.Errorf("added=%v failures=%v, want nothing recorded and the tag failed", res.addedTagIDs, res.failures)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.finds != 2 {
		t.Errorf("findScene calls = %d, want 2 (before the add, and the read-back)", f.finds)
	}
}

// Ctrl-C during an add: the read-back must still run, or what landed goes
// unrecorded and revert can never remove it.
func TestApplyScene_cancelledAddThatLandedIsRecorded(t *testing.T) {
	f := newFakeStash(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.bulkHook, f.bulkDelay = cancel, 200*time.Millisecond
	ss := stash.Scene{ID: "1", Files: []stash.File{{Path: "/v/a.mp4"}}}

	var res sceneResult
	captureStderr(t, func() {
		var err error
		res, err = applyScene(ctx, newEntityLookup(ctx, f.client()), ts(ss), match.MergedScene{}, nil, nil, "imp1", tagsOnly())
		if err != nil {
			t.Errorf("applyScene: %v", err)
		}
	})
	if !reflect.DeepEqual(res.addedTagIDs, []string{"imp1"}) || len(res.failures) != 0 {
		t.Errorf("added=%v failures=%v, want the landed tag recorded", res.addedTagIDs, res.failures)
	}
}

// Without a fresh read nothing is added: the scan-time lists could claim what
// the user added since.
func TestApplyScene_failedReadBeforeAddsAddsNothing(t *testing.T) {
	f := newFakeStash(t)
	f.failFind = true
	ss := stash.Scene{ID: "1", Files: []stash.File{{Path: "/v/a.mp4"}}}

	res, err := applyScene(context.Background(), newEntityLookup(context.Background(), f.client()), ts(ss), match.MergedScene{}, nil, nil, "imp1", tagsOnly())
	if err != nil {
		t.Fatalf("applyScene: %v", err)
	}
	if f.sawOp("bulkSceneUpdate") || len(res.addedTagIDs) != 0 || !reflect.DeepEqual(failureNames(res.failures, "tag"), []string{"fss"}) {
		t.Errorf("bulk sent=%v added=%v failures=%v", f.sawOp("bulkSceneUpdate"), res.addedTagIDs, res.failures)
	}
}

func TestApplyScene_addReadBackFailsSaysOutcomeUnknown(t *testing.T) {
	f := newFakeStash(t)
	f.bulkDelay = 400 * time.Millisecond
	f.bulkHook = func() {
		f.mu.Lock()
		f.failFind = true
		f.mu.Unlock()
	}
	ss := stash.Scene{ID: "1", Files: []stash.File{{Path: "/v/a.mp4"}}}

	res, err := applyScene(context.Background(), newEntityLookup(context.Background(), shortTimeoutClient(f)), ts(ss), match.MergedScene{}, nil, nil, "imp1", tagsOnly())
	if err != nil {
		t.Fatalf("applyScene: %v", err)
	}
	if len(res.addedTagIDs) != 0 || len(res.failures) != 1 || !strings.Contains(res.failures[0].Err.Error(), "outcome unknown") {
		t.Errorf("added=%v failures=%v, want one failure saying the outcome is unknown", res.addedTagIDs, res.failures)
	}
}

// Something the user put on the scene in Stash after the scan is not claimed
// by the import, so revert never removes it.
func TestApplyScene_freshReadNarrowsWhatIsAddedAndRecorded(t *testing.T) {
	f := newFakeStash(t)
	f.existingTags = map[string]string{"old": "t-old"}
	f.existingPerf = map[string]string{"P": "p-x"}
	f.scene = map[string]any{"id": "1", "urls": []any{"https://b"},
		"tags": []any{map[string]any{"id": "t-old", "name": "old"}}, "performers": []any{map[string]any{"id": "p-x", "name": "P"}}}
	ss := stash.Scene{ID: "1", Files: []stash.File{{Path: "/v/a.mp4"}}}
	o := importOpts{apply: true, allowedFields: map[string]bool{"tags": true, "urls": true, "performers": true}, tagName: "fss"}

	res, err := applyScene(context.Background(), newEntityLookup(context.Background(), f.client()), ts(ss),
		match.MergedScene{Performers: []string{"P"}}, []string{"old"}, []string{"https://b"}, "imp1", o)
	if err != nil {
		t.Fatalf("applyScene: %v", err)
	}
	if len(f.bulk) != 1 {
		t.Fatalf("bulk calls = %v, want only the tag add", f.bulk)
	}
	if tags, _ := f.bulk[0]["tag_ids"].(map[string]any); !reflect.DeepEqual(tags["ids"], []any{"imp1"}) {
		t.Errorf("tags sent = %v, want only imp1", tags)
	}
	planned := map[string]changelogFieldDiff{
		"tags":       {Added: []string{"old", "fss"}},
		"urls":       {Added: []string{"https://b"}},
		"performers": {Added: []string{"P"}},
	}
	got := recordAddedIDs(reconcileChanges(planned, res.failures), res)
	want := map[string]changelogFieldDiff{"tags": {Added: []string{"fss"}, AddedIDs: []string{"imp1"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("recorded = %+v, want %+v", got, want)
	}
}

func TestApplyScene_failedAddReportsOnlyTheNamesItSent(t *testing.T) {
	f := newFakeStash(t)
	f.failBulk = true
	f.existingTags = map[string]string{"mine": "t-mine"}
	ss := stash.Scene{ID: "1", Files: []stash.File{{Path: "/v/a.mp4"}}, Tags: []stash.Tag{{ID: "t-mine", Name: "mine"}}}

	res, err := applyScene(context.Background(), newEntityLookup(context.Background(), f.client()), ts(ss), match.MergedScene{},
		[]string{"mine", "new"}, nil, "imp1", tagsOnly())
	if err != nil {
		t.Fatalf("applyScene: %v", err)
	}
	if got := failureNames(res.failures, "tag"); !reflect.DeepEqual(got, []string{"fss", "new"}) {
		t.Errorf("failed tags = %v, want [fss new]: the scene already had \"mine\"", got)
	}
	for _, fl := range res.failures {
		created := strings.Contains(fl.Err.Error(), "created for this scene and has been left in Stash")
		if created != (fl.Name == "new") {
			t.Errorf("failure %q: %v (only the tag created for this scene is left behind)", fl.Name, fl.Err)
		}
	}
}

func TestApplyScene_failedURLAddIsPartialAndNotRecorded(t *testing.T) {
	f := newFakeStash(t)
	f.failBulk = true
	ss := stash.Scene{ID: "1", Files: []stash.File{{Path: "/v/a.mp4"}}}
	o := importOpts{apply: true, allowedFields: map[string]bool{"urls": true}}

	res, err := applyScene(context.Background(), newEntityLookup(context.Background(), f.client()), ts(ss), match.MergedScene{},
		nil, []string{"https://a"}, "imp1", o)
	if err != nil {
		t.Fatalf("applyScene: %v", err)
	}
	if got := failureNames(res.failures, "urls"); !reflect.DeepEqual(got, []string{"https://a"}) || len(res.addedURLs) != 0 {
		t.Errorf("failures=%v added=%v", res.failures, res.addedURLs)
	}
	planned := map[string]changelogFieldDiff{"urls": {Added: []string{"https://a"}}, "title": {From: "a", To: "b"}}
	if _, ok := reconcileChanges(planned, res.failures)["urls"]; ok {
		t.Error("the --format json changes of a partial scene still list the URLs that failed")
	}
	if _, ok := recordAddedIDs(planned, res)["urls"]; ok {
		t.Error("the changelog records URLs that were never added")
	}
}

func TestReconcileChanges_dropsStudioWhoseLookupFailed(t *testing.T) {
	changes := map[string]changelogFieldDiff{
		"studio": {From: "Old", To: "New", FromID: "9"},
		"title":  {From: "a", To: "b"},
	}
	got := reconcileChanges(changes, []importFailure{{Op: "studio", Name: "New", Err: errors.New("x")}})
	if _, ok := got["studio"]; ok {
		t.Error("studio kept although nothing was written; revert would clear a studio set later")
	}
	if _, ok := got["title"]; !ok {
		t.Error("title dropped")
	}
}

func TestUpdateApplied_unchangedFieldsAreNoEvidence(t *testing.T) {
	title, cover := "T", "data:image/png;base64,AA=="
	scanned := stash.Scene{ID: "1", Title: "T"}
	in := sceneUpdate{ID: "1", Title: &title, CoverImage: &cover}
	if _, checked := updateApplied(in, ts(scanned), ts(scanned)); checked {
		t.Error("an unchanged title counted as proof that a cover-only update landed")
	}
	scanned.Title = "old"
	if applied, checked := updateApplied(in, ts(scanned), ts(stash.Scene{Title: "T"})); !checked || !applied {
		t.Errorf("changed title: applied=%v checked=%v, want true true", applied, checked)
	}
	if applied, checked := updateApplied(in, ts(scanned), ts(scanned)); !checked || applied {
		t.Errorf("absent change: applied=%v checked=%v, want false true", applied, checked)
	}
}

func TestApplyScene_timedOutUpdateOfUnchangedFieldsIsUnknown(t *testing.T) {
	f := newFakeStash(t)
	f.applyDelay, f.noApply = 400*time.Millisecond, true
	f.scene = map[string]any{"id": "1", "title": "T", "organized": true}
	ss := stash.Scene{ID: "1", Files: []stash.File{{Path: "/v/a.mp4"}}, Title: "T", Organized: true}
	o := importOpts{apply: true, organized: true, allowedFields: map[string]bool{"title": true, "organized": true}}

	_, err := applyScene(context.Background(), newEntityLookup(context.Background(), shortTimeoutClient(f)), ts(ss),
		match.MergedScene{Title: "T"}, nil, nil, "imp1", o)
	if err == nil || !strings.Contains(err.Error(), "outcome unknown") {
		t.Errorf("err = %v, want the outcome reported unknown", err)
	}
}

func performersOnly() importOpts {
	return importOpts{apply: true, allowedFields: map[string]bool{"performers": true}}
}

func urlsOnly() importOpts {
	return importOpts{apply: true, allowedFields: map[string]bool{"urls": true}}
}

func applyPerformerP(t *testing.T, f *fakeStash) (res sceneResult, stderr string) {
	t.Helper()
	ss := stash.Scene{ID: "1", Files: []stash.File{{Path: "/v/a.mp4"}}}
	stderr = captureStderr(t, func() {
		var err error
		res, err = applyScene(context.Background(), newEntityLookup(context.Background(), shortTimeoutClient(f)), ts(ss),
			match.MergedScene{Performers: []string{"P"}}, nil, nil, "imp1", performersOnly())
		if err != nil {
			t.Errorf("applyScene: %v", err)
		}
	})
	return res, stderr
}

func applyURL(t *testing.T, f *fakeStash) (res sceneResult, stderr string) {
	t.Helper()
	ss := stash.Scene{ID: "1", Files: []stash.File{{Path: "/v/a.mp4"}}}
	stderr = captureStderr(t, func() {
		var err error
		res, err = applyScene(context.Background(), newEntityLookup(context.Background(), shortTimeoutClient(f)), ts(ss),
			match.MergedScene{}, nil, []string{"https://a"}, "imp1", urlsOnly())
		if err != nil {
			t.Errorf("applyScene: %v", err)
		}
	})
	return res, stderr
}

func TestApplyScene_performerAddTimedOutButLandedIsRecorded(t *testing.T) {
	f := newFakeStash(t)
	f.bulkDelay = 400 * time.Millisecond
	res, stderr := applyPerformerP(t, f)
	if len(res.failures) != 0 {
		t.Errorf("failures = %v, want none: the add landed", res.failures)
	}
	if !reflect.DeepEqual(res.addedPerfIDs, []string{"p1"}) || !reflect.DeepEqual(res.addedPerfNames, []string{"P"}) {
		t.Errorf("added = %v %v, want the performer that landed recorded", res.addedPerfIDs, res.addedPerfNames)
	}
	if !strings.Contains(stderr, "Stash applied it") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestApplyScene_performerAddTimedOutAndAbsentIsAFailure(t *testing.T) {
	f := newFakeStash(t)
	f.bulkDelay, f.bulkNoApply = 400*time.Millisecond, true
	res, _ := applyPerformerP(t, f)
	if len(res.addedPerfIDs) != 0 || !reflect.DeepEqual(failureNames(res.failures, "performer"), []string{"P"}) {
		t.Errorf("added=%v failures=%v, want nothing recorded and the performer failed", res.addedPerfIDs, res.failures)
	}
}

func TestApplyScene_urlAddTimedOutButLandedIsRecorded(t *testing.T) {
	f := newFakeStash(t)
	f.bulkDelay = 400 * time.Millisecond
	res, stderr := applyURL(t, f)
	if len(res.failures) != 0 {
		t.Errorf("failures = %v, want none: the add landed", res.failures)
	}
	if !reflect.DeepEqual(res.addedURLs, []string{"https://a"}) {
		t.Errorf("addedURLs = %v, want the URL that landed recorded", res.addedURLs)
	}
	if !strings.Contains(stderr, "Stash applied it") {
		t.Errorf("stderr = %q", stderr)
	}
}

// URLs have no ID-to-name map, so the failure is named by the URL itself.
func TestApplyScene_urlAddTimedOutAndAbsentIsAFailure(t *testing.T) {
	f := newFakeStash(t)
	f.bulkDelay, f.bulkNoApply = 400*time.Millisecond, true
	res, _ := applyURL(t, f)
	if len(res.addedURLs) != 0 || !reflect.DeepEqual(failureNames(res.failures, "urls"), []string{"https://a"}) {
		t.Errorf("added=%v failures=%v, want nothing recorded and the URL failed", res.addedURLs, res.failures)
	}
	if err := res.failures[0].Err.Error(); err == "" || strings.Contains(err, "outcome unknown") {
		t.Errorf("err = %q, want the timeout itself, not an unknown outcome", err)
	}
}

// Known limitation: a mutation Stash is still committing when the client
// times out lands after the read-back, so it is reported failed and unrecorded.
func TestApplyScene_knownLimitation_addLandingAfterReadBackIsNotRecorded(t *testing.T) {
	f := newFakeStash(t)
	f.bulkDelay, f.bulkLate = 400*time.Millisecond, true
	ss := stash.Scene{ID: "1", Files: []stash.File{{Path: "/v/a.mp4"}}}

	res, err := applyScene(context.Background(), newEntityLookup(context.Background(), shortTimeoutClient(f)), ts(ss), match.MergedScene{}, nil, nil, "imp1", tagsOnly())
	if err != nil {
		t.Fatalf("applyScene: %v", err)
	}
	if len(res.addedTagIDs) != 0 || !reflect.DeepEqual(failureNames(res.failures, "tag"), []string{"fss"}) {
		t.Errorf("added=%v failures=%v, want the tag failed and unrecorded", res.addedTagIDs, res.failures)
	}
	time.Sleep(500 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	if tags, _ := f.scene["tags"].([]any); len(tags) != 1 {
		t.Errorf("scene tags = %v, want the late add to have landed", f.scene["tags"])
	}
}
