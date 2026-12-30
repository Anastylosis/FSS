package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/output"
)

func agedDay(d int) time.Time { return time.Date(2026, 1, d, 0, 0, 0, 0, time.UTC) }

func TestAgedLossOf(t *testing.T) {
	type cohort struct {
		at         time.Time
		seen, gone int
		deleted    bool
	}
	old, mid := agedDay(1), agedDay(2)
	for _, c := range []struct {
		name    string
		cohorts []cohort
		want    agedLoss
	}{
		{"nothing stored", nil, agedLoss{}},
		{"the old half is gone", []cohort{{at: old, gone: 200}, {at: mid, seen: 200}}, agedLoss{200, 200, old}},
		{"hidden twice", []cohort{{at: old, seen: 5, gone: 20}, {at: mid, seen: 300, gone: 1}}, agedLoss{25, 20, old}},
		{"the latest that fails counts", []cohort{{at: old, gone: 10}, {at: mid, gone: 30}, {at: agedDay(3), seen: 100}}, agedLoss{40, 40, mid}},
		{"stored before there were dates", []cohort{{gone: 12}, {at: old, seen: 50}}, agedLoss{known: 12, gone: 12}},
		{"exactly half came back", []cohort{{at: old, seen: 10, gone: 10}, {at: mid, seen: 50}}, agedLoss{}},
		{"nine are gone", []cohort{{at: old, gone: 9}, {at: mid, seen: 50}}, agedLoss{}},
		{"a few of very many", []cohort{{at: old, gone: 10}, {at: mid, seen: 191}}, agedLoss{}},
		{"just enough of many", []cohort{{at: old, gone: 10}, {at: mid, seen: 190}}, agedLoss{10, 10, old}},
		{"the new ones are gone", []cohort{{at: old, seen: 50}, {at: mid, gone: 50}}, agedLoss{}},
		{"marked long ago", []cohort{{at: old, gone: 50, deleted: true}, {at: mid, seen: 50}}, agedLoss{}},
	} {
		existing, seen := map[sceneKey]models.Scene{}, map[sceneKey]bool{}
		for i, co := range c.cohorts {
			for j := range co.seen + co.gone {
				s := models.Scene{ID: fmt.Sprintf("%d-%d", i, j), SiteID: "x", FirstSeenAt: co.at}
				if co.deleted {
					s.DeletedAt = &old
				}
				existing[keyOf(s)] = s
				if j < co.seen {
					seen[keyOf(s)] = true
				}
			}
		}
		if got := agedLossOf(existing, seen); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
	for _, cov := range []coverage{
		{aged: agedLoss{known: 20, gone: 20}, traversal: traversal{incomplete: true}},
		{aged: agedLoss{known: 20, gone: 20}, traversal: traversal{stoppedEarly: true}},
	} {
		if cov.agedCollapsed() {
			t.Errorf("%+v is no complete traversal", cov.traversal)
		}
	}
}

// Junk that an incremental run stored must not let a full one drop the rest.
func TestScenesAddedLaterDoNotHideALoss(t *testing.T) {
	const url = "https://mcpmodes.example/aged"
	scenes := func(prefix string, n, day int) []models.Scene {
		out := make([]models.Scene, n)
		for i := range out {
			id := fmt.Sprint(prefix, i)
			out[i] = models.Scene{ID: id, SiteID: "mcpmodes", StudioURL: url, Title: id, ScrapedAt: agedDay(day)}
		}
		return out
	}
	first, junk := scenes("real", 200, 1), scenes("junk", 200, 2)
	modesSc.set(junk, false)
	for _, undated := range []bool{false, true} {
		dir := t.TempDir()
		st := store.NewFlat(dir, []string{"json"})
		if err := st.Save(store.KeyFor(url), first); err != nil {
			t.Fatal(err)
		}
		if stderr, err := runGuarded(t, st, url, false, false, false); err != nil || strings.Contains(stderr, "were not seen again") {
			t.Fatalf("the incremental run: %v\n%s", err, stderr)
		}
		want := "200 of the 200 stored scenes known since 2026-01-01 or longer were not seen again"
		if undated {
			want = "200 of the 200 oldest stored scenes were not seen again"
			for p, text := range storeBytes(t, dir) {
				if err := os.WriteFile(p, []byte(strings.ReplaceAll(text, `"firstSeenAt": "2026-01-01T00:00:00Z"`, `"firstSeenAt": "0001-01-01T00:00:00Z"`)), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			st = store.NewFlat(dir, []string{"json"})
		}
		before := storeBytes(t, dir)
		for _, full := range []bool{true, false} {
			stderr, err := runGuarded(t, st, url, full, !full, false)
			if exitCodeOf(err) != ExitRefused || !strings.Contains(stderr, want) || !strings.Contains(err.Error(), want) {
				t.Errorf("full=%v: %v\n%s", full, err, stderr)
			}
			if !reflect.DeepEqual(storeBytes(t, dir), before) {
				t.Fatalf("full=%v: the store changed", full)
			}
		}
		withPrompt(t, true, "y\n")
		if _, err := runGuarded(t, st, url, true, false, false); err != nil {
			t.Fatal(err)
		}
		if got := titles(t, st, url); len(got) != 200 {
			t.Errorf("%d scenes after a yes, want 200", len(got))
		}
	}
}

func TestMCPFullScrapeSaysWhichScenesAreMissing(t *testing.T) {
	onBothStores(t, func(t *testing.T, sqlite bool) {
		s := newModesStore(t, sqlite)
		junk := modesScenes("junk", 12)
		for i := range junk {
			junk[i].ScrapedAt = junk[i].ScrapedAt.AddDate(0, 1, 0)
		}
		for _, scenes := range [][]models.Scene{modesScenes("s", 12), junk} {
			modesSc.set(scenes, false)
			s.cli(false, false)
		}
		before := s.stored()
		for _, mode := range []string{modeFull, modeRefresh} {
			je := s.fails("scrape", s.args(mode))
			if je.Code != codeRefused || !strings.Contains(je.Message, "12 of the 12 stored scenes known since 2026-01-02 or longer were not seen again") {
				t.Errorf("%s: %+v", mode, je)
			}
		}
		if len(before) != 24 || !reflect.DeepEqual(s.stored(), before) {
			t.Error("the store changed")
		}
	})
}

func trashNames(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(forgetTrashRoot())
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestMCPFullScrapeCopiesWhatItDrops(t *testing.T) {
	onBothStores(t, func(t *testing.T, sqlite bool) {
		forgetEnv(t)
		s := newModesStore(t, sqlite)
		s.cfg.MCP.Allow = append(s.cfg.MCP.Allow, "forget")
		r := newChangeRig(t, s.cfg)
		modesSc.set(modesScenes("s", 12), false)
		s.cli(false, false)
		before := s.stored()

		// Nothing is dropped: no copy.
		for _, mode := range []string{modeFull, modeRefresh, modeIncremental} {
			if raw := r.ok("scrape", s.args(mode), &scrapeOutput{}); strings.Contains(raw, "trashCopy") {
				t.Errorf("%s: %s", mode, raw)
			}
		}
		modesSc.set(modesScenes("s", 8), false)
		s.cli(false, true) // marks four
		s.cli(false, false)
		modesSc.set(modesScenes("s", 12), false)
		s.cli(false, false)
		if got := trashNames(t); len(got) != 0 {
			t.Fatalf("copies without a loss: %v", got)
		}

		modesSc.set(modesScenes("s", 7), false)
		args := s.args(modeFull)
		args["background"] = true
		var out scrapeOutput
		r.ok("scrape", args, &out)
		r.awaitEnd(out.Job.ID)
		target := r.status(out.Job.ID, nil).Job.Scrape.Targets[0]
		if target.Coverage == nil || target.Coverage.Dropped != 5 || target.TrashCopy == "" || len(s.stored()) != 7 {
			t.Fatalf("%+v, %d stored", target, len(s.stored()))
		}
		if got := trashNames(t); !slices.Equal(got, []string{target.TrashCopy}) {
			t.Fatalf("trash = %v, want %s", got, target.TrashCopy)
		}
		list := answer[listForgottenResult](r, listForgottenTool, nil)
		if list.Total != 1 || list.Studios[0].Trash != target.TrashCopy || list.Studios[0].Origin != trashFullScrape ||
			list.Studios[0].Scenes != 12 || list.Studios[0].Status != forgetSkipped || !strings.Contains(list.Studios[0].Reason, "before a full scrape") {
			t.Fatalf("%+v", list)
		}

		// The command line's --restore without a name means the last forget.
		if res, err := forgetCore(t.Context(), s.cfg, forgetOpts{restore: true}); err != nil || res.Restore.Chosen != "" || len(res.Restore.Available) != 1 {
			t.Errorf("fss forget --restore took the copy of a scrape for a forget: %+v, %v", res.Restore, err)
		}

		// It is never put over the studio, and comes back whole once that is gone.
		job := r.act(restoreTool, toolArgs{"trash": target.TrashCopy})
		same(t, "statuses", statusesByID(job), map[string]string{modesURL: forgetSkipped})
		if len(s.stored()) != 7 {
			t.Error("the restore changed a studio that is there")
		}
		p := answer[forgetPreviewResult](r, forgetPreviewTool, toolArgs{"studios": []string{modesURL}})
		forgotten := r.act(forgetTool, toolArgs{"preview_id": p.PreviewID})
		for _, st := range answer[listForgottenResult](r, listForgottenTool, nil).Studios {
			if want := map[bool]string{true: "forget", false: trashFullScrape}[st.Trash == forgotten.Change.Trash]; st.Origin != want {
				t.Errorf("%s: origin %q, want %q", st.Trash, st.Origin, want)
			}
		}
		job = r.act(restoreTool, toolArgs{"trash": target.TrashCopy})
		same(t, "statuses", statusesByID(job), map[string]string{modesURL: forgetRestored})
		if got := s.stored(); !reflect.DeepEqual(got, before) {
			t.Errorf("restored\n%+v\nwant\n%+v", got, before)
		}
	})
}

// A site that loses less than half at a time passes every guard, so each step
// has to leave a copy.
func TestMCPRepeatedFullScrapesLeaveACopyEach(t *testing.T) {
	forgetEnv(t)
	s := newModesStore(t, false)
	modesSc.set(modesScenes("s", 16), false)
	s.cli(false, false)
	held := map[int]bool{}
	for _, n := range []int{8, 4, 2, 1} {
		modesSc.set(modesScenes("s", n), false)
		var out scrapeOutput
		s.ok("scrape", s.args(modeFull), &out)
		b, err := os.ReadFile(filepath.Join(forgetTrashRoot(), out.Targets[0].TrashCopy, trashStudiosDir, output.Slugify(modesURL)+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var file models.StudioFile
		if err := json.Unmarshal(b, &file); err != nil {
			t.Fatal(err)
		}
		held[len(file.Scenes)] = true
	}
	if !reflect.DeepEqual(held, map[int]bool{16: true, 8: true, 4: true, 2: true}) {
		t.Errorf("copies of %v scenes", held)
	}
}

func TestMCPFullScrapeWithoutACopySavesNothing(t *testing.T) {
	onBothStores(t, func(t *testing.T, sqlite bool) {
		forgetEnv(t)
		s := newModesStore(t, sqlite)
		modesSc.set(modesScenes("s", 12), false)
		s.cli(false, false)
		before := s.stored()
		if err := os.MkdirAll(filepath.Dir(forgetTrashRoot()), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(forgetTrashRoot(), nil, 0o600); err != nil { // no folder can be made here
			t.Fatal(err)
		}
		modesSc.set(modesScenes("s", 8), false)
		je := s.fails("scrape", s.args(modeFull))
		if je.Code != codeError || !strings.Contains(je.Message, "would drop 4 stored scenes") || !strings.Contains(je.Message, "nothing was saved") {
			t.Errorf("%+v", je)
		}
		if got := s.stored(); !reflect.DeepEqual(got, before) {
			t.Error("the store changed")
		}
		// The command line has no copy to fail on.
		s.cli(true, false)
		if n := len(s.stored()); n != 8 {
			t.Errorf("%d scenes, want 8", n)
		}
	})
}
