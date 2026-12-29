package cmd

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	cove "github.com/Anastylosis/cove-go"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/models"
)

// createdFixture imports two videos that share every created entity.
func createdFixture(t *testing.T) (*fakeCove, *config.Config) {
	t.Helper()
	f, c, o := coveFixture(t, nil)
	f.addVideo(8, "Other Title.mp4", nil)
	var scenes []models.Scene
	for _, title := range []string{"Some Title", "Other Title"} {
		scenes = append(scenes, models.Scene{
			ID: title, SiteID: "example", StudioURL: "https://example.com", Title: title, URL: "https://example.com/" + title,
			Performers: []string{"Jane"}, Tags: []string{"Tag One"}, Studio: "Studio X",
			ScrapedAt: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
		})
	}
	writeScenesFile(t, c.OutDir, "s.json", "https://example.com", scenes)
	o.imp.apply = true
	if res, out, err := runCoveImportCore(t, f.target(), c, o); err != nil || res.Stats.Updated != 2 {
		t.Fatalf("import: %v\n%s", err, out)
	}
	return f, c
}

func revertCreated(t *testing.T, f *fakeCove, c *config.Config, apply bool, ids ...string) (string, error) {
	t.Helper()
	var err error
	out := captureStdout(t, func() {
		err = printCoveRevert(context.Background(), c, f.target(), coveRevertOpts{revertOpts: revertOpts{sceneIDs: ids, apply: apply}, deleteCreated: true})
	})
	return out, err
}

func (f *fakeCove) names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, e := range f.tags {
		out = append(out, e.Name)
	}
	for _, e := range f.performers {
		out = append(out, e.Name)
	}
	for _, e := range f.studios {
		out = append(out, e.Name)
	}
	slices.Sort(out)
	return out
}

var allCreated = []string{"Jane", "Studio X", "Tag One", "fss_import"}

func TestCoveDeleteCreatedDryRunDeletesNothing(t *testing.T) {
	f, c := createdFixture(t)
	f.mu.Lock()
	for _, studio := range f.studios {
		studio.PerformerCount = 1 // Cove counts the performers of the studio's videos
	}
	f.mu.Unlock()
	out, err := revertCreated(t, f, c, false, "7", "8")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out, "\n  delete  "); n != 4 {
		t.Errorf("%d planned deletions, want 4:\n%s", n, out)
	}
	if f.count("DELETE ") != 0 || !slices.Equal(f.names(), allCreated) {
		t.Errorf("the dry run deleted something: %v", f.names())
	}
	out, _ = revertCreated(t, f, c, false, "7")
	if n := strings.Count(out, "used by 1 video(s)"); n != 4 {
		t.Errorf("%d kept for the other video, want 4:\n%s", n, out)
	}
}

func TestCoveDeleteCreatedWithTheLastVideo(t *testing.T) {
	for _, order := range [][]string{{"7", "8"}, {"8", "7"}} {
		f, c := createdFixture(t)
		if out, err := revertCreated(t, f, c, true, order[0]); err != nil || !slices.Equal(f.names(), allCreated) {
			t.Fatalf("after the first video: %v %v\n%s", err, f.names(), out)
		}
		if out, err := revertCreated(t, f, c, true, order[1]); err != nil || len(f.names()) != 0 {
			t.Errorf("after both videos: %v %v\n%s", err, f.names(), out)
		}
	}
}

func TestCoveRevertWithoutTheFlagThenCleanUp(t *testing.T) {
	f, c := createdFixture(t)
	captureStdout(t, func() {
		if err := printCoveRevert(context.Background(), c, f.target(), coveRevertOpts{revertOpts: revertOpts{sceneIDs: []string{"7", "8"}, apply: true}}); err != nil {
			t.Error(err)
		}
	})
	if !slices.Equal(f.names(), allCreated) {
		t.Fatalf("a plain revert deleted something: %v", f.names())
	}
	if out, err := revertCreated(t, f, c, true, "7", "8"); err != nil || len(f.names()) != 0 {
		t.Errorf("clean-up of reverted videos: %v %v\n%s", err, f.names(), out)
	}
}

func TestCoveDeleteCreatedKeeps(t *testing.T) {
	text := "mine"
	for name, tc := range map[string]struct {
		change func(f *fakeCove, tag *cove.Tag)
		reason string
	}{
		"renamed":          {func(_ *fakeCove, tag *cove.Tag) { tag.Name = "Renamed" }, `now named "Renamed"`},
		"aliased":          {func(_ *fakeCove, tag *cove.Tag) { tag.Aliases = []string{"T1"} }, "edited since: aliases"},
		"described":        {func(_ *fakeCove, tag *cove.Tag) { tag.Description = &text }, "edited since: description"},
		"has a child":      {func(_ *fakeCove, tag *cove.Tag) { tag.Children = []cove.Tag{{ID: 1}} }, "edited since: children"},
		"on an image":      {func(_ *fakeCove, tag *cove.Tag) { tag.ImageCount = 2 }, "used by 2 image(s)"},
		"on another video": {func(f *fakeCove, tag *cove.Tag) { f.videos[9].TagIDs = []int{tag.ID} }, "used by 1 video(s)"},
		"count is wrong": {func(f *fakeCove, tag *cove.Tag) {
			f.videos[9].TagIDs = []int{tag.ID}
			f.staleCounts = true
		}, "used by 1 video(s)"},
	} {
		t.Run(name, func(t *testing.T) {
			f, c := createdFixture(t)
			f.addVideo(9, "Unrelated.mp4", nil)
			f.mu.Lock()
			var id int
			for _, tag := range f.tags {
				if tag.Name == "Tag One" {
					id = tag.ID
				}
			}
			tc.change(f, f.tags[id])
			f.mu.Unlock()
			out, err := revertCreated(t, f, c, true, "7", "8")
			f.mu.Lock()
			kept := f.tags[id] != nil
			f.mu.Unlock()
			if !kept || !strings.Contains(out, tc.reason) {
				t.Errorf("kept = %v (%v), want kept with %q:\n%s", kept, err, tc.reason, out)
			}
			if len(f.names()) != 1 {
				t.Errorf("left = %v, want only the kept tag", f.names())
			}
		})
	}
}

func TestCoveDeleteCreatedNeverTouchesWhatExisted(t *testing.T) {
	f, c, o := coveFixture(t, nil)
	f.addTag("Tag One")
	f.addStudio("Studio X")
	f.raceCreate["Jane"] = true
	o.imp.apply = true
	if _, out, err := runCoveImportCore(t, f.target(), c, o); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := revertCreated(t, f, c, true, "7"); err != nil || !slices.Equal(f.names(), []string{"Jane", "Studio X", "Tag One"}) {
		t.Errorf("left = %v (%v), want all but fss_import\n%s", f.names(), err, out)
	}
}

func TestCoveDeleteCreatedOldChangelogAndFailure(t *testing.T) {
	f, c := createdFixture(t)
	path := filepath.Join(c.OutDir, coveChangelogName)
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	old := strings.ReplaceAll(string(saved), `"created"`, `"unknown_field"`)
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := revertCreated(t, f, c, true, "7", "8")
	if err != nil || !strings.Contains(out, "nothing recorded") || !slices.Equal(f.names(), allCreated) {
		t.Errorf("old changelog: %v %v\n%s", err, f.names(), out)
	}

	f, c = createdFixture(t)
	f.mu.Lock()
	for id := range f.studios {
		f.failOn["DELETE /api/studios/"+strconv.Itoa(id)] = 500
	}
	f.mu.Unlock()
	if out, err := revertCreated(t, f, c, true, "7", "8"); err == nil || !slices.Equal(f.names(), []string{"Studio X"}) {
		t.Errorf("failed delete: %v %v\n%s", err, f.names(), out)
	}
}
