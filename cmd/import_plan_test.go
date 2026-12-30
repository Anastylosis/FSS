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
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/scaletest"
	"github.com/Anastylosis/FSS/models"
)

// planShop is a source with a value for every field of three scenes.
func planShop(t *testing.T, r *torrentRig, cover string) (dir string) {
	t.Helper()
	var scenes []models.Scene
	for i, title := range []string{"Market Day", "Forest Walk", "Letter Home"} {
		sc := shopScene(fmt.Sprint(i+1), title)
		sc.Description = threadPlot + " " + title
		sc.Thumbnail = ""
		if cover != "" {
			sc.Thumbnail = cover + "/" + sc.ID + ".jpg?sig=abc&e=1"
		}
		scenes = append(scenes, sc)
	}
	dir = t.TempDir()
	putStudio(t, dir, scenes...)
	r.srv.know("tag", "Shop Tag")
	r.srv.know("performer", "Someone Else")
	r.srv.add(srvScene{ID: 1, files: []srvFile{far("Market Day.mp4")}, Title: "market", Details: "Old words", Date: "2025-01-01", Studio: "Old Studio",
		Tags: []string{"kept"}, Performers: []string{"Someone Else"}, URLs: []string{"https://old.test/1"}})
	r.srv.add(srvScene{ID: 2, files: []srvFile{far("Forest Walk.mp4")}, External: true})
	r.srv.add(srvScene{ID: 3, files: []srvFile{far("Letter Home.mp4")}})
	return dir
}

func (r *torrentRig) linkedFlag() string {
	if r.srv.name() == "cove" {
		return "--include-remote"
	}
	return "--include-stashbox"
}

func (r *torrentRig) mustImport(args ...string) string {
	r.t.Helper()
	out, stderr, err := r.command("import", args...)
	if err != nil {
		r.t.Fatalf("import %v: %v\n%s\n%s", args, err, out, stderr)
	}
	return out + stderr
}

// change edits a scene on the server, as a person would.
func (r *torrentRig) change(id int, files []srvFile, edit func(s *srvScene)) {
	s := r.srv.get(id)
	s.files = files
	edit(&s)
	r.srv.add(s)
}

// journal is the changelog without what differs between any two runs.
func (r *torrentRig) journal() []changelogEntry {
	if _, err := os.Stat(r.changelogPath()); os.IsNotExist(err) {
		return nil
	}
	list := r.changelog()
	for i := range list {
		list[i].Timestamp = time.Time{}
	}
	return list
}

func planPath(t *testing.T) string { return filepath.Join(t.TempDir(), "plan.json") }

// planIDs returns the entries of an import plan.
func planIDs(t *testing.T, path string) (ids []string) {
	t.Helper()
	var p struct{ Entries []struct{ ID string } }
	if err := json.Unmarshal([]byte(readText(t, filepath.Dir(path), filepath.Base(path))), &p); err != nil {
		t.Fatal(err)
	}
	for _, e := range p.Entries {
		ids = append(ids, e.ID)
	}
	return ids
}

type planResult struct {
	Stats  map[string]int
	Scenes []map[string]any
	Plan   *planInfoJSON
}

func (r *torrentRig) importJSON(args ...string) (planResult, map[string]map[string]any) {
	r.t.Helper()
	out, stderr, err := r.command("import", append(args, "--format", "json")...)
	if err != nil {
		r.t.Fatalf("%v\n%s\n%s", err, out, stderr)
	}
	var env struct{ Result planResult }
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		r.t.Fatal(err)
	}
	byID := map[string]map[string]any{}
	for _, s := range env.Result.Scenes {
		id, _ := s["stashSceneId"].(string)
		if id == "" {
			id = s["coveVideoId"].(string)
		}
		byID[id] = s
	}
	return env.Result, byID
}

func TestImportPlanEqualsDirectApply(t *testing.T) {
	cover := coverServer(t)
	type source func(t *testing.T, r *torrentRig) []string
	sources := map[string]source{
		"dir": func(t *testing.T, r *torrentRig) []string {
			return []string{"--dir", planShop(t, r, ""), r.linkedFlag(), "--organized", "--resolution-tags"}
		},
		"cover": func(t *testing.T, r *torrentRig) []string {
			return []string{"--dir", planShop(t, r, cover.URL), "--cover", "--cover-allow-private"}
		},
		"db": func(t *testing.T, r *torrentRig) []string {
			dir, db := planShop(t, r, ""), newDB(t)
			mustFSS(t, "import", "--db="+db, dir)
			return []string{"--db=" + db, "--fields", "title,tags,performers"}
		},
		"torrents": func(t *testing.T, r *torrentRig) []string {
			planShop(t, r, "")
			r.fullTorrent(cover.URL + "/c.jpg")
			r.srv.know("tag", "Red Hair")
			r.srv.know("performer", "Mistress Hester", "Hester Prynne")
			r.srv.add(srvScene{ID: 7, files: []srvFile{r.here(1, "renamed.mp4")}, Title: "renamed"})
			r.srv.add(srvScene{ID: 8, files: []srvFile{r.here(1, "other.mp4")}, Title: "Mine", Tags: []string{"mine"}})
			return []string{"--torrents", r.dir, "--cover", "--cover-allow-private"}
		},
		"torrents and dir": func(t *testing.T, r *torrentRig) []string {
			r.fullTorrent("")
			r.srv.add(srvScene{ID: 7, files: []srvFile{r.here(1, "renamed.mp4")}})
			return []string{"--torrents", r.dir, "--torrent-new-tags", "--dir", planShop(t, r, "")}
		},
	}
	for name, src := range sources {
		t.Run(name, func(t *testing.T) {
			var direct, planned []any
			state := func(r *torrentRig) (out []any) {
				for id := 1; id <= 8; id++ {
					if id <= 3 || id >= 7 && strings.HasPrefix(name, "torrents") && (id == 7 || name == "torrents") {
						out = append(out, r.srv.get(id))
					}
				}
				return append(out, r.srv.known("tag"), r.srv.known("performer"), r.srv.known("studio"))
			}
			// With --dir the changelog is there.
			journalIn := func(r *torrentRig, args []string) {
				if i := slices.Index(args, "--dir"); i >= 0 {
					r.data = args[i+1]
				}
			}
			onBothServers(t, func(t *testing.T, r *torrentRig) {
				args := src(t, r)
				journalIn(r, args)
				r.mustImport(append(args, "--apply")...)
				direct = append(direct, state(r), r.journal())
			})
			onBothServers(t, func(t *testing.T, r *torrentRig) {
				args := src(t, r)
				journalIn(r, args)
				plan := planPath(t)
				out := r.mustImport(append(args, "--save-plan", plan)...)
				wantIn(t, out, "Plan saved to "+plan)
				if n := r.tr.writes(); n != 0 {
					t.Fatalf("saving a plan wrote to the server %d times", n)
				}
				if r.journal() != nil {
					t.Fatal("saving a plan wrote a changelog")
				}
				// Applying must not need the source.
				if r.dir != r.data {
					_ = os.RemoveAll(r.dir)
				}
				_ = os.Remove(filepath.Join(r.data, "shop.json"))

				apply := []string{"--apply-plan", plan}
				if slices.Contains(args, "--cover-allow-private") {
					apply = append(apply, "--cover-allow-private")
				}
				wantIn(t, r.mustImport(apply...), "DRY RUN", "PLANNED")
				if n := r.tr.writes(); n != 0 {
					t.Fatalf("showing a plan wrote %d times", n)
				}
				r.mustImport(append(apply, "--apply")...)
				planned = append(planned, state(r), r.journal())

				writes, before := r.tr.writes(), len(r.journal())
				res, _ := r.importJSON(append(apply, "--apply")...)
				if r.tr.writes() != writes || len(r.journal()) != before {
					t.Error("applying it a second time wrote something")
				}
				if n := len(planIDs(t, plan)); res.Stats["alreadyApplied"] != n || n == 0 {
					t.Errorf("%d entries, second time %v", n, res.Stats)
				}
			})
			if len(direct) != 4 || len(planned) != 4 {
				t.Fatal("a part did not finish")
			}
			for i := range direct {
				if !reflect.DeepEqual(direct[i], planned[i]) {
					t.Errorf("%d:\ndirect  %+v\nplanned %+v", i, direct[i], planned[i])
				}
			}
		})
	}
}

func TestImportPlanOnly(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		dir, plan := planShop(t, r, ""), planPath(t)
		saved, scenes := r.importJSON("--dir", dir, r.linkedFlag(), "--save-plan", plan)
		same(t, "ids", planIDs(t, plan), []string{"1", "2", "3"})
		if saved.Plan == nil || saved.Plan.Path != plan || saved.Plan.Entries != 3 || scenes["2"] == nil {
			t.Fatalf("saved = %+v", saved)
		}

		requests := len(r.tr.keys)
		for _, bad := range []string{"4", "1,4", "1,", ","} {
			_, stderr, err := r.command("import", "--apply-plan", plan, "--apply", "--only", bad)
			if err == nil || toJSONError(err).Code != codeInvalidArgs || !strings.Contains(stderr+err.Error(), "--only") {
				t.Errorf("--only %q: %v", bad, err)
			}
		}
		if len(r.tr.keys) != requests {
			t.Error("a bad --only reached the server")
		}

		before := r.srv.get(2)
		res, _ := r.importJSON("--apply-plan", plan, "--apply", "--only", "3,1")
		if res.Stats["updated"] != 2 || res.Stats["total"] != 2 {
			t.Errorf("stats = %v", res.Stats)
		}
		same(t, "scene that was not named", r.srv.get(2), before)
		same(t, "title", r.srv.get(3).Title, "Letter Home")
	})
}

// Each edit makes the plan skip scene 1, and nothing else.
func TestImportPlanSkipsWhatChanged(t *testing.T) {
	cover := coverServer(t)
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		dir, plan := planShop(t, r, cover.URL), planPath(t)
		file := []srvFile{far("Market Day.mp4")}
		original := r.srv.get(1)
		r.mustImport("--dir", dir, "--cover", "--organized", "--save-plan", plan)
		edits := map[string]func(s *srvScene){
			"title":       func(s *srvScene) { s.Title = "Mine" },
			"details":     func(s *srvScene) { s.Details = "" },
			"date":        func(s *srvScene) { s.Date = "2020-02-02" },
			"studio":      func(s *srvScene) { s.Studio = "" },
			"studio ":     func(s *srvScene) { s.Studio = "Another" },
			"urls":        func(s *srvScene) { s.URLs = append(s.URLs, "https://mine.test/1") },
			"urls ":       func(s *srvScene) { s.URLs = nil },
			"tags":        func(s *srvScene) { s.Tags = append(s.Tags, "mine") },
			"tags ":       func(s *srvScene) { s.Tags = nil },
			"performers":  func(s *srvScene) { s.Performers = append(s.Performers, "New Person") },
			"performers ": func(s *srvScene) { s.Performers = nil },
			"linked":      func(s *srvScene) { s.External = true },
			"cover":       func(s *srvScene) { s.Cover = true },
			"files":       func(s *srvScene) { s.files = []srvFile{far("Market Day 2.mp4")} },
			"files ":      func(s *srvScene) { s.files = append(s.files, far("Second.mp4")) },
		}
		for name, edit := range edits {
			original.files = file
			r.srv.add(original)
			r.change(1, file, edit)
			before, writes := r.srv.get(1), r.tr.writes()
			res, scenes := r.importJSON("--apply-plan", plan, "--apply", "--only", "1")
			reason, _ := scenes["1"]["reason"].(string)
			if res.Stats["changed"] != 1 || scenes["1"]["status"] != "changed" || !strings.Contains(reason, strings.TrimSpace(name)) {
				t.Errorf("%s: stats = %v, scene = %v", name, res.Stats, scenes["1"])
			}
			same(t, name, r.srv.get(1), before)
			same(t, name+": writes", r.tr.writes(), writes)
		}

		// The others go on.
		r.change(1, file, edits["title"])
		res, scenes := r.importJSON("--apply-plan", plan, "--apply", "--cover-allow-private")
		if res.Stats["changed"] != 1 || res.Stats["updated"] != 1 || scenes["3"]["status"] != "updated" {
			t.Errorf("stats = %v, scenes = %v", res.Stats, scenes)
		}
	})
}

func TestImportPlanEntitiesThatChanged(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		dir, plan := planShop(t, r, ""), planPath(t)
		r.mustImport("--dir", dir, "--save-plan", plan)
		text := readText(t, filepath.Dir(plan), filepath.Base(plan))
		wantIn(t, text, `"name": "Shop Tag",`, `"create": true`)

		// The id of the tag now names another, as after a rebuilt database.
		other := r.srv.know("tag", "Unrelated")
		withTag := func(edit func(tag *planName)) string {
			var p importPlanFile
			if err := parsePlan([]byte(text), r.srv.name()+" import", &p); err != nil {
				t.Fatal(err)
			}
			for _, e := range p.Entries {
				for i := range e.Tags.Add {
					if e.Tags.Add[i].Name == "Shop Tag" {
						edit(&e.Tags.Add[i])
					}
				}
			}
			b, _ := json.Marshal(p)
			return putFile(t, t.TempDir(), "plan.json", b)
		}
		for want, edit := range map[string]func(tag *planName){
			`is now called \"Unrelated\"`: func(tag *planName) { tag.ID = fmt.Sprint(other) },
			`\"Shop Tag\" is gone`:        func(tag *planName) { tag.ID = "99999" },
			`did not show that it would`:  func(tag *planName) { *tag = planName{Name: "Never Shown"} },
		} {
			out, _, err := r.command("import", "--apply-plan", withTag(edit), "--apply", "--format", "json")
			if err != nil {
				t.Fatal(err)
			}
			wantIn(t, out, want)
			if n := strings.Count(strings.ReplaceAll(out, " ", ""), `"status":"changed"`); n != 2 {
				t.Errorf("%d changed:\n%s", n, out)
			}
		}
		same(t, "writes", r.tr.writes(), 0)
	})
}

func TestImportPlanSceneIsGone(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		plan := planPath(t)
		r.mustImport("--dir", planShop(t, r, ""), "--save-plan", plan)
		text := strings.Replace(readText(t, filepath.Dir(plan), "plan.json"), `"id": "1"`, `"id": "4321"`, 1)
		res, scenes := r.importJSON("--apply", "--apply-plan", putFile(t, t.TempDir(), "plan.json", []byte(text)))
		reason, _ := scenes["4321"]["reason"].(string)
		if res.Stats["changed"] != 1 || res.Stats["updated"] != 1 || !strings.Contains(reason, "no longer in") {
			t.Errorf("res = %+v", res)
		}
	})
}

func TestImportPlanRevert(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		dir, plan := planShop(t, r, ""), planPath(t)
		before := r.srv.get(2)
		r.mustImport("--dir", dir, r.linkedFlag(), "--save-plan", plan)
		r.mustImport("--apply-plan", plan, "--apply")
		if reflect.DeepEqual(r.srv.get(2), before) {
			t.Fatal("nothing was applied")
		}
		if out, stderr, err := r.command("revert", "2", "--apply", "--dir", dir); err != nil {
			t.Fatalf("%v\n%s%s", err, out, stderr)
		}
		after := r.srv.get(2)
		if r.srv.name() == "stash" {
			after.Details = before.Details // recorded in full only by Cove and with torrents
		}
		same(t, "reverted", after, before)
	})
}

// planCore runs the import core with in, without cobra.
func (r *torrentRig) planCore(ctx context.Context, in stashImportOpts) (*importResultJSON, error) {
	c := &config.Config{OutDir: r.data}
	in.tag, in.stashboxTag = "fss_import", "fss_linked"
	if r.srv.name() == "cove" {
		d := pushDest{
			target: newCoveTargetFor(c, coveOpts{url: r.srv.http().URL}), clDir: changelogDirFor(c, in.src.dir), clName: coveChangelogName,
			clLabel: "changelog", unreachable: codeCoveUnreachable, profile: coveImportProfile(c), command: "cove import", server: r.srv.http().URL,
		}
		return importCore(ctx, c, d, in)
	}
	in.stash.url = r.srv.http().URL
	return stashImportCore(ctx, c, in)
}

func (r *torrentRig) revertCore(ctx context.Context, o revertOpts) (*revertResultJSON, error) {
	c := &config.Config{OutDir: r.data}
	if r.srv.name() == "cove" {
		return coveRevertCore(ctx, c, coveRevertOpts{cove: coveOpts{url: r.srv.http().URL}, revertOpts: o, deleteCreated: true})
	}
	return stashRevertCore(ctx, c, stashRevertOpts{stash: stashOpts{url: r.srv.http().URL}, revertOpts: o})
}

// Two plans may be applied at the same time from one process, with one changelog.
func TestImportPlansAsValues(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		dir := planShop(t, r, "")
		r.data = dir
		include := true
		in := stashImportOpts{src: sourceOpts{dir: dir}, includeStashbox: include, makePlan: true}
		stdout := captureStdout(t, func() {
			made, err := r.planCore(t.Context(), in)
			if err != nil || made.madePlan == nil || made.Plan.Path != "" || made.Plan.Entries != 3 {
				t.Fatalf("made = %+v, %v", made, err)
			}
			p := made.madePlan
			text, err := encodePlan(p.Command, p, &importPlanFile{})
			if err != nil {
				t.Fatal(err)
			}

			for what, o := range map[string]stashImportOpts{
				"empty only":   {planned: p, only: []string{}, apply: true},
				"unknown only": {planned: p, only: []string{"9"}, apply: true},
				"empty plan":   {planned: &importPlanFile{}, apply: true},
				"both":         {planned: p, makePlan: true},
				"make applied": {src: in.src, makePlan: true, apply: true},
			} {
				if _, err := r.planCore(t.Context(), o); err == nil || toJSONError(err).Code != codeInvalidArgs {
					t.Errorf("%s: %v", what, err)
				}
			}

			var wg sync.WaitGroup
			for _, id := range []string{"1", "2", "3"} {
				wg.Go(func() {
					res, err := r.planCore(t.Context(), stashImportOpts{planned: p, only: []string{id}, apply: true})
					if err != nil || res.Stats.Updated != 1 || len(res.Scenes) != 1 || res.Scenes[0].StashSceneID != id {
						t.Errorf("%s: %+v, %v", id, res, err)
					}
				})
			}
			wg.Wait()
			after, err := encodePlan(p.Command, p, &importPlanFile{})
			if err != nil || string(after) != string(text) {
				t.Errorf("applying changed the plan: %v", err)
			}
			if n := len(r.changelog()); n != 3 {
				t.Errorf("%d changelog entries, want 3", n)
			}

			shown, err := r.revertCore(t.Context(), revertOpts{sceneIDs: []string{"2", "77"}})
			if err != nil || len(shown.Entries) != 2 || shown.Entries[0].Status != "planned" || len(shown.Entries[0].Changes) == 0 || shown.Entries[1].Status != "noEntry" {
				t.Errorf("shown = %+v, %v", shown, err)
			}
			done, err := r.revertCore(t.Context(), revertOpts{sceneIDs: []string{"2"}, apply: true})
			if err != nil || done.Applied != 1 || done.Entries[0].Status != "reverted" {
				t.Errorf("done = %+v, %v", done, err)
			}
			same(t, "title", r.srv.get(2).Title, "")
			again, err := r.revertCore(t.Context(), revertOpts{sceneIDs: []string{"2"}, apply: true})
			if err != nil || again.Applied != 0 || again.Entries[0].Status != "alreadyReverted" {
				t.Errorf("again = %+v, %v", again, err)
			}
		})
		same(t, "stdout", stdout, "")
	})
}

// A revert that is cut off says what it did before.
func TestRevertCoreCancelled(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		dir := planShop(t, r, "")
		r.data = dir
		r.change(1, []srvFile{far("Market Day.mp4")}, func(s *srvScene) { s.External = true })
		r.mustImport("--dir", dir, r.linkedFlag(), "--apply")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		one := r.srv.get(1).Title
		r.tr.hook(func(string, string) bool {
			if r.srv.get(1).Title != one && len(r.srv.get(1).Performers) == 1 {
				cancel()
			}
			return false
		})
		res, err := r.revertCore(ctx, revertOpts{sceneIDs: []string{"1", "2"}, apply: true})
		if err == nil || res == nil || !res.Interrupted || len(res.Entries) != 1 || res.Entries[0].SceneID != "1" {
			t.Errorf("res = %+v, %v", res, err)
		}
		same(t, "second scene", r.srv.get(2).Title, "Forest Walk")
	})
}

func TestImportPlanInterrupted(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		dir, plan := planShop(t, r, ""), planPath(t)
		r.mustImport("--dir", dir, r.linkedFlag(), "--save-plan", plan)
		// Cut off between the scalar fields of the second scene and its lists.
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		r.tr.hook(func(string, string) bool {
			if r.srv.get(2).Title != "" {
				cancel()
			}
			return false
		})
		partly, err := r.planCore(ctx, stashImportOpts{apply: true, plan: planOpts{apply: plan}})
		if exitCodeOf(err) != ExitInterrupted || partly == nil || len(partly.Scenes) != 2 || partly.Scenes[0].Status != "updated" {
			t.Fatalf("err = %v, result = %+v", err, partly)
		}
		r.tr.hook(nil)
		if got := r.srv.get(2); got.Title != "Forest Walk" || len(got.Tags) != 0 || r.srv.get(3).Title != "" {
			t.Fatalf("it was not cut off where this test means to: %+v", got)
		}

		res, scenes := r.importJSON("--apply-plan", plan, "--apply")
		if res.Stats["alreadyApplied"] != 1 || res.Stats["updated"] != 2 || res.Stats["changed"] != 0 {
			t.Errorf("stats = %v", res.Stats)
		}
		changes, _ := scenes["2"]["changes"].(map[string]any)
		if changes["title"] != nil || changes["tags"] == nil {
			t.Errorf("the second scene got %v", changes)
		}
		for id := 1; id <= 3; id++ {
			if got := r.srv.get(id); !slices.Contains(got.Tags, "Shop Tag") || !slices.Contains(got.Performers, "Pearl Prynne") || len(got.URLs) == 0 {
				t.Errorf("scene %d = %+v", id, got)
			}
		}
	})
}

func TestImportPlanFailures(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		dir, plan := planShop(t, r, ""), planPath(t)
		r.mustImport("--dir", dir, "--save-plan", plan)
		first := true
		r.tr.hook(func(key, _ string) bool {
			fail := first && isUpdate(key)
			first = first && !fail
			return fail
		})
		out, _, err := r.command("import", "--apply-plan", plan, "--apply", "--format", "json")
		if exitCodeOf(err) != ExitFailure {
			t.Fatalf("err = %v", err)
		}
		wantIn(t, strings.ReplaceAll(out, `": `, `":`), `"failed":1`, `"updated":1`, `"status":"failed"`)
	})
}

func TestImportPlanRefusals(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		dir, plan := planShop(t, r, ""), planPath(t)
		r.mustImport("--dir", dir, "--save-plan", plan)
		text := readText(t, filepath.Dir(plan), filepath.Base(plan))
		same(t, "ids", planIDs(t, plan), []string{"1", "3"})
		requests := len(r.tr.keys)
		refused := func(what, want string, args ...string) {
			t.Helper()
			_, _, err := r.command("import", args...)
			if err == nil || toJSONError(err).Code != codeInvalidArgs || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: err = %v, want it to say %q", what, err, want)
			}
		}
		edited := func(from, to string) string {
			t.Helper()
			if !strings.Contains(text, from) {
				t.Fatalf("the plan has no %q:\n%s", from, text)
			}
			return putFile(t, t.TempDir(), "plan.json", []byte(strings.Replace(text, from, to, 1)))
		}

		refused("another server", "the plan was made for", "--apply-plan", plan, "--apply", "--url", "http://other.test:9999")
		for what, c := range map[string][3]string{
			"command":       {`"command": "` + r.srv.name() + ` import"`, `"command": "identify"`, "this is a plan of"},
			"newer":         {`"formatVersion": 1`, `"formatVersion": 2`, "newer fss"},
			"older":         {`"formatVersion": 1`, `"formatVersion": 0`, "damaged"},
			"type":          {`"type": "fss-plan"`, `"type": "x"`, "not a plan"},
			"unknown field": {`"options": {`, `"options": {"x": 1,`, "damaged"},
			"wrong type":    {`"id": "1"`, `"id": 1`, "damaged"},
			"cut off":       {`"entries": [`, `"entries": `, "damaged"},
			"hostile id":    {`"id": "1"`, `"id": "1\") { x }"`, "damaged"},
			"twice":         {`"id": "3"`, `"id": "1"`, "twice"},
			"date":          {`"set": "2024-`, `"set": "x2024-`, "date"},
			"empty":         {`"set": "Letter Home"`, `"set": ""`, "title"},
			"server":        {`"server": "http://`, `"server": "http://user:pw@`, "damaged"},
			"changelog":     {`"changelogDir": "`, `"changelogDir": "nowhere`, "changelog"},
		} {
			refused(what, c[2], "--apply-plan", edited(c[0], c[1]), "--apply")
		}
		refused("no file", "--apply-plan", "--apply-plan", filepath.Join(dir, "none.json"), "--apply")
		refused("folder", "regular file", "--apply-plan", dir, "--apply")
		refused("nothing", "file name", "--apply-plan=", "--apply")
		func() {
			defer func(n int64) { maxPlanBytes = n }(maxPlanBytes)
			maxPlanBytes = 100
			refused("size", "larger than", "--apply-plan", plan)
		}()

		for _, flag := range []string{
			"--dir=x", "--json=x", "--db=x", "--torrents=x", "--db-torrents", "--torrent-new-tags", "--tag=x", "--fields=title",
			"--cover", "--organized", "--resolution-tags", "--filter=x", "--top=1", "--performer=x", "--studio=x", "--from-studio=x", r.linkedFlag(),
		} {
			name, _, _ := strings.Cut(flag, "=")
			refused(flag, name+" cannot be combined", "--apply-plan", plan, flag)
		}
		refused("both", "--save-plan cannot", "--apply-plan", plan, "--save-plan", plan)
		refused("save and apply", "--save-plan cannot", "--save-plan", plan, "--apply", "--dir", dir)
		refused("save nothing", "file name", "--save-plan=", "--dir", dir)
		refused("only alone", "--only needs", "--only", "1", "--dir", dir)
		refused("no folder", "does not exist", "--save-plan", filepath.Join(dir, "none", "p.json"), "--dir", dir)
		if len(r.tr.keys) != requests {
			t.Error("a refused run reached the server")
		}

		// The same server under another spelling is fine.
		upper := strings.Replace(r.srv.http().URL, "http://", "HTTP://", 1) + "/"
		r.mustImport("--apply-plan", plan, "--url", upper)
	})
}

func TestSavePlanReplacesOnlyItsOwnKind(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		dir, plan := planShop(t, r, ""), planPath(t)
		r.mustImport("--dir", dir, "--save-plan", plan)
		if info, err := os.Stat(plan); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, %v", info.Mode(), err)
		}
		r.mustImport("--dir", dir, "--filter", "Letter", "--save-plan", plan)
		if n := len(planIDs(t, plan)); n != 1 {
			t.Errorf("%d entries, so the plan was not replaced", n)
		}
		if entries, _ := os.ReadDir(filepath.Dir(plan)); len(entries) != 1 {
			t.Errorf("left behind: %v", entries)
		}

		text := readText(t, filepath.Dir(plan), "plan.json")
		for name, content := range map[string]string{
			"other command": strings.Replace(text, r.srv.name()+" import", "identify", 1),
			"envelope":      `{"formatVersion":1,"command":"` + r.srv.name() + ` import"}`,
			"text":          "my notes", "empty": "",
		} {
			file := putFile(t, t.TempDir(), "mine", []byte(content))
			_, _, err := r.command("import", "--dir", dir, "--save-plan", file)
			if err == nil || toJSONError(err).Code != codeInvalidArgs || !strings.Contains(err.Error(), "is not replaced") {
				t.Errorf("%s: %v", name, err)
			}
			same(t, name, readText(t, filepath.Dir(file), "mine"), content)
		}
	})
}

func TestImportPlanHoldsNoSecrets(t *testing.T) {
	cover := coverServer(t)
	info := torrentInfo("folder", torrentVideo{"video.mp4", videoBody(1)})
	info["source"] = "MARKERSOURCE"
	check := leakCheck(info)
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		meta := torrentMeta(threadTitle, cover.URL+"/c.jpg?token=MARKERTOKEN#MARKERPART", "hester.prynne")
		putTorrent(t, r.dir, "a.torrent", bdict{
			"announce": "https://tracker.test/MARKERANNOUNCE/announce", "comment": "https://tracker.test/MARKERCOMMENT",
			"info": info, "metadata": meta,
		})
		r.srv.add(srvScene{ID: 1, files: []srvFile{r.here(1, "video.mp4")}})
		key := "--api-key"
		if r.srv.name() == "cove" {
			key = "--api-token"
		}
		plan := planPath(t)
		url := strings.Replace(r.srv.http().URL, "http://", "http://MARKERUSER:MARKERPASS@", 1)
		res, scenes := r.importJSON("--torrents", r.dir, "--cover", "--cover-allow-private", "--save-plan", plan, key, "MARKERKEY", "--url", url)
		if res.Plan == nil || res.Plan.Entries != 1 {
			t.Fatalf("%+v", res)
		}
		same(t, "notInPlan", scenes["1"]["notInPlan"], any([]any{"cover"}))
		text := readText(t, filepath.Dir(plan), "plan.json")
		check(t, "the plan", text)
		wantIn(t, text, "The Scarlet Thread")

		out := r.mustImport("--apply-plan", plan, "--apply")
		check(t, "the output", out)
		if got := r.srv.get(1); got.Title != "The Scarlet Thread" || got.Cover {
			t.Errorf("scene = %+v", got)
		}
	})
}

// A plan is no way around the refusal of private addresses.
func TestImportPlanPrivateCover(t *testing.T) {
	var hits atomic.Int32
	images := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("\xff\xd8\xffjpegdata"))
	}))
	defer images.Close()
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		hits.Store(0)
		dir, plan := planShop(t, r, images.URL), planPath(t)
		r.mustImport("--dir", dir, "--cover", "--cover-allow-private", "--save-plan", plan)
		out, stderr, err := r.command("import", "--apply-plan", plan, "--apply", "--only", "3")
		if exitCodeOf(err) != ExitFailure || hits.Load() != 0 {
			t.Errorf("err = %v, %d requests", err, hits.Load())
		}
		wantIn(t, out+stderr, "a plan cannot grant", "1 partial")
		if got := r.srv.get(3); got.Title != "Letter Home" || got.Cover {
			t.Errorf("scene = %+v", got)
		}
		r.mustImport("--apply-plan", plan, "--apply", "--only", "1", "--cover-allow-private")
		if !r.srv.get(1).Cover || hits.Load() != 1 {
			t.Errorf("%d requests", hits.Load())
		}
	})
}

func TestImportPlanInterruptedSaving(t *testing.T) {
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		in := stashImportOpts{src: sourceOpts{dir: planShop(t, r, "")}}
		for n := 0; ; n++ {
			plan := planPath(t)
			in.plan = planOpts{save: plan}
			_, err := r.planCore(&endingCtx{t.Context(), n}, in)
			_, serr := os.Stat(plan)
			if err == nil {
				if n < 3 || serr != nil {
					t.Errorf("finished after %d checks, plan: %v", n, serr)
				}
				return
			}
			if !os.IsNotExist(serr) || n > 1000 {
				t.Fatalf("after %d checks: %v, plan: %v", n, err, serr)
			}
		}
	})
}

// bigImportPlan is a plan of n scenes.
func bigImportPlan(n int) *importPlanFile {
	p := &importPlanFile{planHeader: newPlanHeader("stash import"), Server: "http://stash.test:9999", Options: importPlanOptions{Tag: "fss_import"}}
	for i := range n {
		e := importPlanEntry{ID: fmt.Sprint(i + 1), Filename: fmt.Sprintf("video %d.mp4", i), Title: &planText{"", "A title"}}
		e.Tags = &planNames{WasIDs: []string{}, Add: []planName{{Name: "Tag", ID: "1"}, {Name: fmt.Sprintf("Tag %d", i), Create: true}}}
		p.Entries = append(p.Entries, e)
	}
	return p
}

func TestPlanGrowth(t *testing.T) {
	scaletest.Linear(t, "import plan", 300, func(n int) func() {
		data, err := json.Marshal(bigImportPlan(n))
		if err != nil {
			t.Fatal(err)
		}
		only := make([]string, n)
		for i := range only {
			only[i] = fmt.Sprint(n - i)
		}
		return func() {
			var p importPlanFile
			if err := parsePlan(data, "stash import", &p); err != nil {
				t.Fatal(err)
			}
			got, err := pickEntries(only, p.Entries, func(e importPlanEntry) string { return e.ID })
			if err != nil || len(got) != n {
				t.Fatal(len(got), err)
			}
		}
	})
	scaletest.Linear(t, "lists of one scene", 2000, func(n int) func() {
		var was, now []string
		var add []planName
		for i := range n {
			was, add = append(was, fmt.Sprint(i)), append(add, planName{ID: fmt.Sprint(n + i)})
		}
		now = append(now, was...)
		return func() {
			if left, ok := leftToAdd(was, add, now, func(p planName) string { return p.ID }); !ok || len(left) != n {
				t.Fatal(ok, len(left))
			}
		}
	})
}

func FuzzParsePlan(f *testing.F) {
	for _, p := range []planFile{bigImportPlan(2), bigIdentifyPlan(2)} {
		data, err := json.Marshal(p)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
	f.Add([]byte(`{"type":"fss-plan","formatVersion":1,"command":"identify","directory":"/","entries":[{"file":"../a.mp4"}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		var imp importPlanFile
		if parsePlan(data, "stash import", &imp) == nil {
			for _, e := range imp.Entries {
				if len(e.fields()) == 0 || !serverIDRe.MatchString(e.ID) {
					t.Errorf("accepted %+v", e)
				}
				e.fill(importOpts{})
			}
		}
		var ident identifyPlanFile
		if parsePlan(data, "identify", &ident) == nil {
			for _, e := range ident.Entries {
				if !filepath.IsLocal(filepath.FromSlash(e.File)) {
					t.Errorf("accepted the path %q", e.File)
				}
				e.Scene.merged()
			}
		}
	})
}

func TestPlanServer(t *testing.T) {
	for in, want := range map[string]string{
		"http://localhost:9999":                     "http://localhost:9999",
		"HTTP://Stash.Example:80/":                  "http://stash.example",
		"https://u:p@stash.example:443/x/?key=1#no": "https://stash.example/x",
		"localhost:9999":                            "", "": "", "http://": "",
	} {
		if got, err := planServer(in); got != want || (err != nil) != (want == "") {
			t.Errorf("planServer(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

// A cover that could not be fetched is set by the next run of the plan.
func TestImportPlanTriesAFailedCoverAgain(t *testing.T) {
	var broken atomic.Bool
	images := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if broken.Load() {
			http.NotFound(w, nil)
			return
		}
		_, _ = w.Write([]byte("\xff\xd8\xffjpegdata"))
	}))
	defer images.Close()
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		broken.Store(true)
		dir, plan := planShop(t, r, images.URL), planPath(t)
		r.mustImport("--dir", dir, "--cover", "--cover-allow-private", "--save-plan", plan)
		apply := []string{"--apply-plan", plan, "--apply", "--cover-allow-private"}
		out, stderr, err := r.command("import", apply...)
		if exitCodeOf(err) != ExitFailure || r.srv.get(3).Title != "Letter Home" || r.srv.get(3).Cover {
			t.Fatalf("err = %v, scene = %+v\n%s%s", err, r.srv.get(3), out, stderr)
		}
		broken.Store(false)
		res, _ := r.importJSON(apply...)
		if res.Stats["updated"] != 2 || !r.srv.get(1).Cover || !r.srv.get(3).Cover {
			t.Errorf("second run: %v, %+v", res.Stats, r.srv.get(3))
		}
		writes := r.tr.writes()
		res, _ = r.importJSON(apply...)
		if res.Stats["alreadyApplied"] != 2 || r.tr.writes() != writes {
			t.Errorf("third run: %v", res.Stats)
		}
	})
}

// Stash cannot tell a new cover from the one that was there.
func TestImportPlanSaysWhenACoverCannotBeChecked(t *testing.T) {
	cover := coverServer(t)
	onBothServers(t, func(t *testing.T, r *torrentRig) {
		if r.srv.name() == "cove" {
			t.Skip("Cove keeps the cover it has")
		}
		dir, plan := planShop(t, r, cover.URL), planPath(t)
		r.change(3, []srvFile{far("Letter Home.mp4")}, func(s *srvScene) { s.Cover = true })
		r.mustImport("--dir", dir, "--cover", "--cover-allow-private", "--save-plan", plan)
		apply := []string{"--apply-plan", plan, "--apply", "--only", "3", "--cover-allow-private"}
		r.mustImport(apply...)
		wantIn(t, r.mustImport(apply...), "APPLIED", "if it was not, make a new plan")
	})
}
