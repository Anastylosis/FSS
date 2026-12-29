//go:build integration

package cmd

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	cove "github.com/Anastylosis/cove-go"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/models"
)

// Live tests against a Cove server, read-only unless FSS_COVE_IT_WRITE=1.
// The write test runs only against a loopback Cove (the disposable dev rig)
// and must leave it as it found it.

func liveCoveEnv(t *testing.T) (string, string) {
	t.Helper()
	u := os.Getenv("FSS_COVE_URL")
	if u == "" {
		u = "http://localhost:5074"
	}
	token := os.Getenv("FSS_COVE_API_TOKEN")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	probe := cove.NewClient(u, cove.WithHTTPClient(&http.Client{Timeout: 2 * time.Second}))
	if _, err := probe.Status(ctx); err != nil {
		t.Skipf("Cove not reachable at %s: %v", u, err)
	}
	return u, token
}

func liveCove(t *testing.T) (coveTarget, *cove.Client, *config.Config) {
	t.Helper()
	u, token := liveCoveEnv(t)
	c := config.Defaults()
	c.Cove.URL, c.Cove.APIToken = u, token
	c.OutDir = t.TempDir()
	return newCoveTargetFor(c, coveOpts{}), cove.NewClient(u, cove.WithAPIToken(token)), c
}

func TestLiveCovePing(t *testing.T) {
	tg, raw, _ := liveCove(t)
	if err := tg.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	s, err := raw.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.Version != cove.TestedCoveVersion {
		t.Logf("Cove %s; cove-go is tested against %s", s.Version, cove.TestedCoveVersion)
	}
}

func TestLiveCoveListScenes(t *testing.T) {
	tg, _, _ := liveCove(t)
	scenes, total, err := tg.ListScenes(context.Background(), sceneFilter{}, 0, nil)
	if errors.Is(err, cove.ErrNoFilePaths) {
		t.Skipf("token cannot read file paths: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if total != len(scenes) {
		t.Errorf("total = %d, listed %d", total, len(scenes))
	}
	for _, s := range scenes {
		if stashFilename(s) == "" && len(s.Files) > 0 {
			t.Errorf("video %s has a file with no name", s.ID)
		}
		for _, tag := range s.Tags {
			if tag.Name == "" {
				t.Errorf("video %s tag %s has no name: the tag lookup missed it", s.ID, tag.ID)
			}
		}
	}
	if len(scenes) > 1 {
		one, total, err := tg.ListScenes(context.Background(), sceneFilter{}, 1, nil)
		if err != nil || len(one) != 1 || total != len(scenes) {
			t.Errorf("top 1: %d scenes, total %d, %v", len(one), total, err)
		}
	}
}

func TestLiveCoveUnknownFilterName(t *testing.T) {
	tg, _, _ := liveCove(t)
	_, _, err := tg.ListScenes(context.Background(), sceneFilter{PerformerName: "fss-live-no-such-performer"}, 0, nil)
	var unknown *unknownFilterNameError
	if !errors.As(err, &unknown) {
		t.Errorf("err = %v, want an unknown filter name", err)
	}
}

func TestLiveCoveGetSceneMatchesList(t *testing.T) {
	tg, _, _ := liveCove(t)
	scenes, _, err := tg.ListScenes(context.Background(), sceneFilter{}, 1, nil)
	if err != nil || len(scenes) == 0 {
		t.Skipf("no videos: %v", err)
	}
	got, found, err := tg.GetScene(context.Background(), scenes[0].ID)
	if err != nil || !found {
		t.Fatalf("GetScene: %v %v", found, err)
	}
	if got.ID != scenes[0].ID || stashFilename(got) != stashFilename(scenes[0]) || !slices.Equal(slices.Sorted(slices.Values(got.TagIDs())), slices.Sorted(slices.Values(scenes[0].TagIDs()))) {
		t.Errorf("get = %+v\nlist = %+v", got, scenes[0])
	}
}

// liveCoveSource writes one FSS scene per video, titled after its file so
// that filename matching finds it.
func liveCoveSource(t *testing.T, dir string, scenes []targetScene, thumb string) {
	t.Helper()
	var out []models.Scene
	for _, s := range scenes {
		name := stashFilename(s)
		if name == "" {
			continue
		}
		out = append(out, models.Scene{
			ID: "it-" + s.ID, SiteID: "fssit", StudioURL: "https://example.invalid/fss-it",
			Title:       strings.TrimSuffix(name, path.Ext(name)),
			URL:         "https://example.invalid/fss-it/" + s.ID,
			Performers:  []string{"FSS IT Performer"},
			Tags:        []string{"fss-it-tag", "fss-it-edited", "fss-it-used"},
			Studio:      "FSS IT Studio",
			Description: "fss integration details " + s.ID,
			Date:        time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC),
			Thumbnail:   thumb,
			ScrapedAt:   time.Now().UTC(),
		})
	}
	writeScenesFile(t, dir, "fss-it.json", "https://example.invalid/fss-it", out)
}

type liveVideoState struct {
	Title, Details, Date string
	StudioID             int
	URLs                 []string
	TagIDs, PerfIDs      []int
	Organized, HasCover  bool
}

func liveSnapshot(t *testing.T, raw *cove.Client) map[int]liveVideoState {
	t.Helper()
	ctx := context.Background()
	all, err := raw.FindAllVideos(ctx, cove.VideoFilter{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int]liveVideoState{}
	for _, lv := range all {
		v, err := raw.GetVideo(ctx, lv.ID)
		if err != nil {
			t.Fatal(err)
		}
		s := liveVideoState{
			Title: deref(v.Title), Details: deref(v.Details), Date: deref(v.Date),
			URLs: append([]string{}, v.URLs...), Organized: v.Organized, HasCover: v.ImagePath != nil,
			TagIDs: []int{}, PerfIDs: []int{},
		}
		if v.StudioID != nil {
			s.StudioID = *v.StudioID
		}
		for _, tag := range v.Tags {
			s.TagIDs = append(s.TagIDs, tag.ID)
		}
		for _, p := range v.Performers {
			s.PerfIDs = append(s.PerfIDs, p.ID)
		}
		slices.Sort(s.TagIDs)
		slices.Sort(s.PerfIDs)
		out[v.ID] = s
	}
	return out
}

func liveTagIDs(t *testing.T, raw *cove.Client) map[int]string {
	t.Helper()
	tags, err := raw.TagNames(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return tags
}

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for x := range 8 {
		for y := range 8 {
			img.Set(x, y, color.RGBA{R: uint8(x * 30), G: uint8(y * 30), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// restoreVideo puts a video back to a snapshot state, cover aside.
func restoreVideo(ctx context.Context, raw *cove.Client, id int, want liveVideoState) error {
	v, err := raw.GetVideo(ctx, id)
	if err != nil {
		return err
	}
	var u cove.VideoUpdate
	var clear []cove.VideoField
	set := func(cur *string, want string, field cove.VideoField, dst **string) {
		if deref(cur) == want {
			return
		}
		if want == "" {
			clear = append(clear, field)
			return
		}
		*dst = &want
	}
	set(v.Title, want.Title, cove.FieldTitle, &u.Title)
	set(v.Details, want.Details, cove.FieldDetails, &u.Details)
	set(v.Date, want.Date, cove.FieldDate, &u.Date)
	cur := 0
	if v.StudioID != nil {
		cur = *v.StudioID
	}
	if cur != want.StudioID {
		if want.StudioID == 0 {
			clear = append(clear, cove.FieldStudio)
		} else {
			u.StudioID = &want.StudioID
		}
	}
	if v.Organized != want.Organized {
		u.Organized = &want.Organized
	}
	if !reflect.DeepEqual(u, cove.VideoUpdate{}) {
		if _, err := raw.UpdateVideo(ctx, id, u); err != nil {
			return err
		}
	}
	if len(clear) > 0 {
		if _, err := raw.ClearVideoFields(ctx, id, clear...); err != nil {
			return err
		}
	}
	if !slices.Equal(v.URLs, want.URLs) {
		if err := raw.RemoveVideoURLs(ctx, id, v.URLs...); err != nil {
			return err
		}
		if err := raw.AddVideoURLs(ctx, id, want.URLs...); err != nil {
			return err
		}
	}
	var tagIDs, perfIDs []int
	for _, tag := range v.Tags {
		tagIDs = append(tagIDs, tag.ID)
	}
	for _, p := range v.Performers {
		perfIDs = append(perfIDs, p.ID)
	}
	extra := func(have, keep []int) []int {
		return slices.DeleteFunc(slices.Clone(have), func(x int) bool { return slices.Contains(keep, x) })
	}
	if err := raw.RemoveVideoTags(ctx, id, extra(tagIDs, want.TagIDs)...); err != nil {
		return err
	}
	if err := raw.AddVideoTags(ctx, id, extra(want.TagIDs, tagIDs)...); err != nil {
		return err
	}
	if err := raw.RemoveVideoPerformers(ctx, id, extra(perfIDs, want.PerfIDs)...); err != nil {
		return err
	}
	return raw.AddVideoPerformers(ctx, id, extra(want.PerfIDs, perfIDs)...)
}

func requireLoopback(t *testing.T, raw string) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		t.Skipf("write test refused against non-loopback Cove %s", raw)
	}
}

// TestLiveCoveImportApplyRevert seeds one video with values to restore,
// imports into the rig, checks the cover guard, reverts, and asserts every
// video is back as it was. Covers, the seed and the entities the import
// created are not revert's to undo; cleanup removes them and the rig is
// checked against its state before the test.
func TestLiveCoveImportApplyRevert(t *testing.T) {
	if os.Getenv("FSS_COVE_IT_WRITE") != "1" {
		t.Skip("set FSS_COVE_IT_WRITE=1 to write to the rig")
	}
	tg, raw, c := liveCove(t)
	requireLoopback(t, c.Cove.URL)
	ctx := context.Background()

	pristine := liveSnapshot(t, raw)
	tagsPristine := liveTagIDs(t, raw)
	for id, s := range pristine {
		if s.HasCover {
			t.Fatalf("video %d already has an uploaded cover; this test would delete it", id)
		}
	}
	for _, name := range []string{"FSS IT Performer"} {
		if _, err := raw.FindPerformerByName(ctx, name); !errors.Is(err, cove.ErrNotFound) {
			t.Fatalf("performer %q exists before the test: %v", name, err)
		}
	}
	if _, err := raw.FindStudioByName(ctx, "FSS IT Studio"); !errors.Is(err, cove.ErrNotFound) {
		t.Fatalf("studio exists before the test: %v", err)
	}

	cleanup := func() {
		for id, want := range pristine {
			if err := restoreVideo(ctx, raw, id, want); err != nil {
				t.Errorf("restoring video %d: %v", id, err)
			}
			if v, err := raw.GetVideo(ctx, id); err == nil && v.ImagePath != nil {
				if err := raw.DeleteEntityImage(ctx, cove.KindVideo, id); err != nil {
					t.Errorf("removing cover of %d: %v", id, err)
				}
			}
		}
		for id, name := range liveTagIDs(t, raw) {
			if _, ok := tagsPristine[id]; !ok {
				if err := raw.DeleteTag(ctx, id); err != nil {
					t.Errorf("deleting tag %q: %v", name, err)
				}
			}
		}
		if p, err := raw.FindPerformerByName(ctx, "FSS IT Performer"); err == nil {
			if err := raw.DeletePerformer(ctx, p.ID); err != nil {
				t.Errorf("deleting performer: %v", err)
			}
		}
		if s, err := raw.FindStudioByName(ctx, "FSS IT Studio"); err == nil {
			if err := raw.DeleteStudio(ctx, s.ID); err != nil {
				t.Errorf("deleting studio: %v", err)
			}
		}
	}
	t.Cleanup(cleanup)

	pngData := tinyPNG(t)
	img := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngData)
	}))
	defer img.Close()

	scenes, _, err := tg.ListScenes(ctx, sceneFilter{}, 0, nil)
	if err != nil || len(scenes) == 0 {
		t.Fatalf("listing: %d videos, %v", len(scenes), err)
	}

	// Seed values that revert must bring back, not just clear: details
	// longer than the 60-character preview, and a partial date.
	seedID, _ := strconv.Atoi(scenes[0].ID)
	seedTag, err := raw.CreateTag(ctx, cove.TagCreate{Name: "fss-it-seed"})
	if err != nil {
		t.Fatal(err)
	}
	seedTitle, seedDetails, seedDate := "Seeded title", "Seeded details that run well past the sixty-character preview a Stash journal keeps.", "2023"
	if _, err := raw.UpdateVideo(ctx, seedID, cove.VideoUpdate{Title: &seedTitle, Details: &seedDetails, Date: &seedDate}); err != nil {
		t.Fatal(err)
	}
	if err := raw.AddVideoURLs(ctx, seedID, "https://example.invalid/seed"); err != nil {
		t.Fatal(err)
	}
	if err := raw.AddVideoTags(ctx, seedID, seedTag.ID); err != nil {
		t.Fatal(err)
	}
	before := liveSnapshot(t, raw)

	src := t.TempDir()
	liveCoveSource(t, src, scenes, img.URL+"/cover.png")
	base := coveImportOpts{imp: stashImportOpts{
		src: sourceOpts{dir: src}, tag: "fss_it_import", cover: true, coverAllowPrivate: true,
	}}
	c.OutDir = src

	dry, out, err := runCoveImportCore(t, tg, c, base)
	if err != nil {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	if !reflect.DeepEqual(liveSnapshot(t, raw), before) {
		t.Fatal("the dry run changed the rig")
	}
	if dry.Stats.Matched == 0 {
		t.Fatalf("dry run matched nothing:\n%s", out)
	}
	t.Logf("dry run: %+v", dry.Stats)

	apply := base
	apply.imp.apply = true
	res, out, err := runCoveImportCore(t, tg, c, apply)
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	if res.Stats.Updated != dry.Stats.Matched || res.Stats.Partial+res.Stats.Failed != 0 {
		t.Fatalf("apply stats = %+v, dry = %+v\n%s", res.Stats, dry.Stats, out)
	}
	var updated []string
	for _, s := range res.Scenes {
		if s.Status == "updated" {
			updated = append(updated, s.CoveVideoID)
		}
	}
	for _, id := range updated {
		n, _ := strconv.Atoi(id)
		v, err := raw.GetVideo(ctx, n)
		if err != nil {
			t.Fatal(err)
		}
		// By prefix: files sharing a name but not an extension match one scene.
		if v.ImagePath == nil || !strings.HasPrefix(deref(v.Details), "fss integration details ") || deref(v.Date) != "2020-01-02" || len(v.Performers) == 0 {
			t.Errorf("video %s after apply = %+v", id, v)
		}
	}

	// A second dry run finds nothing to do: the listing carries every field
	// the diff reads.
	check := base
	check.imp.cover = false
	res0, out, err := runCoveImportCore(t, tg, c, check)
	if err != nil || res0.Stats.Matched != 0 || res0.Stats.UpToDate != res.Stats.Updated {
		t.Errorf("dry run after apply: %v %+v\n%s", err, res0.Stats, out)
	}

	// The listing must see the uploaded cover, or the guard below is blind.
	listed, _, err := tg.ListScenes(ctx, sceneFilter{}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range listed {
		if slices.Contains(updated, s.ID) && !s.HasCover {
			t.Errorf("listed video %s does not show its uploaded cover", s.ID)
		}
	}

	again := apply
	again.imp.fields = []string{"cover"}
	res2, out, err := runCoveImportCore(t, tg, c, again)
	if err != nil || res2.Stats.CoverKept != len(updated) || res2.Stats.Partial+res2.Stats.Failed != 0 || len(res2.Failures) != 0 {
		t.Errorf("second cover run: %v %+v, want every cover kept and no failure\n%s", err, res2.Stats, out)
	}

	description := "mine now"
	edited, err := raw.FindTagByName(ctx, "fss-it-edited")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.UpdateTag(ctx, edited.ID, cove.TagUpdate{Description: &description}); err != nil {
		t.Fatal(err)
	}
	used, err := raw.FindTagByName(ctx, "fss-it-used")
	if err != nil {
		t.Fatal(err)
	}
	holder, err := raw.CreateStudio(ctx, cove.StudioCreate{Name: "FSS IT Holder", TagIDs: []int{used.ID}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.DeleteStudio(ctx, holder.ID) })

	want := []string{
		`performer "FSS IT Performer"`, `studio "FSS IT Studio"`, `tag "fss-it-tag"`, `tag "fss_it_import"`,
	}
	for _, step := range []struct {
		verb  string
		apply bool
	}{{"delete  ", false}, {"deleted ", true}} {
		revertOut := captureStdout(t, func() {
			err = printCoveRevert(ctx, c, tg, coveRevertOpts{revertOpts: revertOpts{sceneIDs: updated, apply: step.apply, all: true}, deleteCreated: true})
		})
		if err != nil {
			t.Fatalf("revert: %v\n%s", err, revertOut)
		}
		for _, w := range want {
			if !strings.Contains(revertOut, step.verb+w) {
				t.Errorf("output lacks %q:\n%s", step.verb+w, revertOut)
			}
		}
		for _, w := range []string{`keep    tag "fss-it-edited": edited since: description`, `keep    tag "fss-it-used": used by 1 studio(s)`} {
			if !strings.Contains(revertOut, w) {
				t.Errorf("output lacks %q:\n%s", w, revertOut)
			}
		}
	}
	left := liveTagIDs(t, raw)
	for id, name := range left {
		if _, old := tagsPristine[id]; !old && name != "fss-it-seed" && name != "fss-it-edited" && name != "fss-it-used" {
			t.Errorf("tag %q left behind", name)
		}
	}
	if left[edited.ID] == "" || left[used.ID] == "" {
		t.Error("a tag that was edited or used elsewhere was deleted")
	}

	after := liveSnapshot(t, raw)
	for id, want := range before {
		got := after[id]
		got.HasCover = false // covers cannot be reverted; removed in cleanup
		if !reflect.DeepEqual(got, want) {
			t.Errorf("video %d after revert:\n got  %+v\n want %+v", id, got, want)
		}
	}

	if got := before[seedID]; got.Title != seedTitle || got.Details != seedDetails || got.Date != seedDate {
		t.Errorf("seed not in the snapshot: %+v", got)
	}

	cleanup()
	if final := liveSnapshot(t, raw); !reflect.DeepEqual(final, pristine) {
		t.Errorf("rig not restored:\n got  %+v\n want %+v", final, pristine)
	}
	if !reflect.DeepEqual(liveTagIDs(t, raw), tagsPristine) {
		t.Error("tags differ from the start")
	}
}
