package cmd

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/models"
)

// Found when an assistant used the server for the first time.

func TestImportPreviewNamesWhatItCannotDecide(t *testing.T) {
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		var scenes []models.Scene
		for i, date := range []string{"2024-01-01", "2024-06-01"} {
			sc := shopScene(string(rune('1'+i)), "Twin Day")
			sc.Date, _ = time.Parse(time.DateOnly, date)
			sc.Tags = nil
			scenes = append(scenes, sc)
		}
		for i, tag := range []string{"Red Hair", "red hair", "RED HAIR ", "Red-Hair"} {
			sc := shopScene(string(rune('5'+i)), "Walk Number "+strings.Repeat("I", i+1))
			sc.Tags, sc.Categories = []string{tag}, nil
			scenes = append(scenes, sc)
			r.srv.add(srvScene{ID: 60 + i, files: []srvFile{far(sc.Title + ".mp4")}})
		}
		r.srv.add(srvScene{ID: 50, files: []srvFile{far("Twin Day.mp4")}})
		r.srv.add(srvScene{ID: 51, files: []srvFile{far("Nobody Knows This.mp4")}})
		c := r.config()
		c.OutDir = filepath.Dir(putStudio(t, t.TempDir(), scenes...))
		rig := newChangeRig(t, c)

		for _, allowed := range []bool{true, false} {
			if !allowed {
				plain := *c
				plain.MCP.Allow = nil
				rig = newChangeRig(t, &plain)
			}
			raw, bad := rig.call(r.tool("import_preview"), nil)
			if bad {
				t.Fatal(raw)
			}
			var p struct {
				Scenes []struct {
					Status          string
					Candidates      int
					CandidateScenes []candidateSceneJSON
				}
				SkippedReasons map[string]int
				Stats          map[string]int
				WouldCreate    importWouldCreateJSON
			}
			if err := json.Unmarshal([]byte(raw), &p); err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(p.Scenes, func(s struct {
				Status          string
				Candidates      int
				CandidateScenes []candidateSceneJSON
			}) bool {
				return s.Status == "ambiguous"
			})
			if i < 0 || len(p.Scenes[i].CandidateScenes) != 2 || p.Scenes[i].Candidates != 2 {
				t.Fatalf("allowed %v: %+v", allowed, p.Scenes)
			}
			if got := p.Scenes[i].CandidateScenes[0]; got.Title != "Twin Day" || got.URL == "" || got.SiteID == "" || got.Date != "2024-01-01" {
				t.Errorf("%+v", got)
			}
			total := 0
			for _, n := range p.SkippedReasons {
				total += n
			}
			if p.SkippedReasons[skipNoStoredScene] == 0 || total != p.Stats["skipped"] {
				t.Errorf("skipped %v of %v", p.SkippedReasons, p.Stats)
			}
			spelled := slices.DeleteFunc(slices.Clone(p.WouldCreate.Tags), func(n string) bool { return !strings.EqualFold(strings.TrimSpace(n), "red hair") })
			if len(spelled) != 1 || !slices.Contains(p.WouldCreate.Tags, "Red-Hair") {
				t.Errorf("would create %q", p.WouldCreate.Tags)
			}
		}
	})
}

func TestUnknownCreatorSaysWhereElseToLook(t *testing.T) {
	f := newCatFixture(t)
	f.useConfig(t, "stash")
	s := connectMCP(t, f.cfg)
	fix := &mcpFixture{cfg: f.cfg, session: s}
	for _, tool := range []string{"compare_creator", catalogGapsTool, "find_scenes"} {
		in := map[string]any{"from_creator": []string{"Nobody"}}
		if tool == catalogGapsTool {
			in["in"] = "stash"
		}
		res := fix.call(t, tool, in)
		b, _ := json.Marshal(res.Content)
		if got := string(b); !res.IsError || !strings.Contains(got, "no creator matches") {
			t.Errorf("%s: %s", tool, got)
		}
		got := string(b)
		if !strings.Contains(got, "from_performer or from_studio may find it") || strings.Contains(got, "--from") {
			t.Errorf("%s: %s", tool, got)
		}
	}
	_, err := runGolden(t, "catalog", "gaps", "--from-creator", "Nobody")
	if err == nil || !strings.Contains(err.Error(), "--from-performer or --from-studio may find it") {
		t.Errorf("%v", err)
	}
}

func TestPreviewsNameTheCommandToRun(t *testing.T) {
	db := filepath.Join(t.TempDir(), "x.db")
	c := &config.Config{OutDir: t.TempDir(), DB: &db}
	for sceneDB, want := range map[string]string{"": "`fss cove import --apply`", db: "`fss cove import --db --apply`", "/other.db": "`fss cove import --db=<database of this server> --apply`"} {
		if got := runItYourself("fss cove import", c, sceneDB); !strings.Contains(got, want) {
			t.Errorf("%q: %s", sceneDB, got)
		}
	}
}
