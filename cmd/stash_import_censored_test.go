package cmd

import (
	"context"
	"testing"

	"github.com/Anastylosis/stash-go"

	"github.com/Anastylosis/FSS/match"
)

func TestCensoredTitleKeepsExisting(t *testing.T) {
	for _, tc := range []struct {
		existing, scraped string
		change            bool
	}{
		{"Public Garden Party", "****** Garden Party", false},
		{"", "****** Garden Party", true},
		{"P***** Garden Party", "****** Garden Party", true},
		{"****** Garden Party", "Public Garden Party", true},
		{"Garden Party", "Public Garden Party", true},
	} {
		changes := buildChanges(targetScene{Title: tc.existing}, match.MergedScene{Title: tc.scraped}, nil, nil, false, false)
		if _, got := changes["title"]; got != tc.change {
			t.Errorf("%q over %q: title change = %v, want %v", tc.scraped, tc.existing, got, tc.change)
		}
	}
}

func TestApplyScene_censoredTitleIsNotWritten(t *testing.T) {
	f := newFakeStash(t)
	ss := stash.Scene{ID: "1", Title: "Public Garden Party", Files: []stash.File{{Path: "/v/a.mp4"}}}
	o := importOpts{apply: true, allowedFields: map[string]bool{"title": true}}
	if _, err := applyScene(context.Background(), newEntityLookup(context.Background(), f.client()), ts(ss),
		match.MergedScene{Title: "****** Garden Party"}, nil, nil, "imp1", o); err != nil {
		t.Fatalf("applyScene: %v", err)
	}
	if f.sawOp("sceneUpdate") {
		t.Error("the censored title was written")
	}
}
