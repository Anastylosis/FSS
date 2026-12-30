package cmd

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/scaletest"
	"github.com/Anastylosis/FSS/models"
)

var generatedRe = regexp.MustCompile(`(?m)^# Generated:.*$`)

// sidecars is every file below dir that is no video, with its content.
func sidecars(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, ".mp4") {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			if info, serr := os.Stat(p); serr != nil || info.IsDir() {
				return serr
			}
		}
		data, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		out[filepath.ToSlash(rel)] = strings.ReplaceAll(generatedRe.ReplaceAllString(string(data), ""), dir, "DIR")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

type identifyPlanResult struct {
	Stats map[string]int
	Files []map[string]any
	Plan  *planInfoJSON
}

func identifyResult(t *testing.T, args ...string) (identifyPlanResult, map[string]map[string]any) {
	t.Helper()
	out, stderr, err := fssRun(t, append([]string{"identify", "--format", "json"}, args...)...)
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, stderr)
	}
	var env struct{ Result identifyPlanResult }
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	byFile := map[string]map[string]any{}
	for _, f := range env.Result.Files {
		byFile[f["file"].(string)] = f
	}
	return env.Result, byFile
}

// planVideos is a folder with two videos that match, one of them in a folder
// below, and one that does not.
func planVideos(t *testing.T, cover string) (videos, stored string) {
	t.Helper()
	isolateXDG(t)
	videos = t.TempDir()
	putFile(t, videos, "Market Day.mp4", []byte("market"))
	putFile(t, videos, "nothing.mp4", []byte("nothing"))
	if err := os.Mkdir(filepath.Join(videos, "sub, one"), 0o755); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(videos, "sub, one"), "Forest Walk.mp4", []byte("forest"))
	first, second := shopScene("1", "Market Day"), shopScene("2", "Forest Walk")
	first.Thumbnail, second.Thumbnail = cover, cover
	return videos, putStudio(t, t.TempDir(), first, second)
}

func TestIdentifyPlanEqualsDirectApply(t *testing.T) {
	cover := coverServer(t)
	plain := func(t *testing.T) (string, []string) {
		videos, stored := planVideos(t, "https://img.test/a.jpg")
		return videos, []string{"--json", stored}
	}
	for name, fixture := range map[string]func(t *testing.T) (string, []string){
		"json": plain,
		"force": func(t *testing.T) (string, []string) {
			videos, args := plain(t)
			putFile(t, videos, "Market Day.nfo", []byte("mine"))
			return videos, append(args, "--force")
		},
		"existing": func(t *testing.T) (string, []string) {
			videos, args := plain(t)
			putFile(t, videos, "Market Day.nfo", []byte("mine"))
			return videos, args
		},
		"no report": func(t *testing.T) (string, []string) {
			videos, args := plain(t)
			return videos, append(args, "--no-report")
		},
		"poster": func(t *testing.T) (string, []string) {
			videos, stored := planVideos(t, cover.URL+"/a.jpg?sig=1")
			return videos, []string{"--json", stored, "--poster", "--poster-allow-private"}
		},
		"no poster": func(t *testing.T) (string, []string) {
			videos, stored := planVideos(t, cover.URL+"/a.jpg")
			return videos, []string{"--json", stored, "--poster"} // a private address
		},
		"db": func(t *testing.T) (string, []string) {
			videos, stored := planVideos(t, "")
			db := newDB(t)
			mustFSS(t, "import", "--db="+db, stored)
			return videos, []string{"--db=" + db}
		},
		"torrents": func(t *testing.T) (string, []string) {
			videos, torrents := torrentsFixture(t, "https://img.test/cover.jpg")
			return videos, []string{"--torrents", torrents}
		},
		"torrents and json": func(t *testing.T) (string, []string) {
			videos, torrents, stored := joinedFixture(t)
			return videos, []string{"--torrents", torrents, "--json", stored}
		},
	} {
		t.Run(name, func(t *testing.T) {
			videos, args := fixture(t)
			mustFSS(t, append([]string{"identify", videos, "--apply"}, args...)...)
			direct := sidecars(t, videos)
			if name == "torrents and json" { // a plan leaves out a cover link that holds a token
				const personal = "  <thumb aspect=\"poster\">https://img.test/cover.jpg?token=x</thumb>\n"
				wantIn(t, direct["exact.nfo"], personal)
				direct["exact.nfo"] = strings.Replace(direct["exact.nfo"], personal, "", 1)
			}

			videos, args = fixture(t)
			before, plan := sidecars(t, videos), planPath(t)
			saved, _ := identifyResult(t, append([]string{videos, "--save-plan", plan}, args...)...)
			if saved.Plan == nil || saved.Plan.Entries == 0 {
				t.Fatalf("plan = %+v", saved.Plan)
			}
			same(t, "files after saving", sidecars(t, videos), before)

			apply := []string{videos, "--apply-plan", plan}
			if slices.Contains(args, "--poster-allow-private") {
				apply = append(apply, "--poster-allow-private")
			}
			shown, _ := identifyResult(t, apply...)
			same(t, "files after showing", sidecars(t, videos), before)
			same(t, "stats shown", shown.Stats, saved.Stats)

			apply = append(apply, "--apply")
			identifyResult(t, apply...)
			planned := sidecars(t, videos)
			if !reflect.DeepEqual(planned, direct) {
				t.Errorf("planned %q\ndirect  %q", planned, direct)
			}

			old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
			for f := range planned { // a second run must not touch them
				if err := os.Chtimes(filepath.Join(videos, filepath.FromSlash(f)), old, old); err != nil {
					t.Fatal(err)
				}
			}
			again, _ := identifyResult(t, apply...)
			if again.Stats["alreadyApplied"] != saved.Plan.Entries || again.Stats["matched"] != 0 {
				t.Errorf("second time: %v", again.Stats)
			}
			for f := range sidecars(t, videos) {
				if info, err := os.Stat(filepath.Join(videos, filepath.FromSlash(f))); err != nil || !info.ModTime().Equal(old) {
					t.Errorf("%s was written again", f)
				}
			}
		})
	}
}

func TestIdentifyPlanAsValue(t *testing.T) {
	videos, stored := planVideos(t, "")
	c := &config.Config{}
	stdout := captureStdout(t, func() {
		made, err := identifyCore(t.Context(), c, identifyOpts{dir: videos, src: sourceOpts{jsonFiles: []string{stored}}, makePlan: true})
		if err != nil || made.madePlan == nil || made.Plan.Path != "" {
			t.Fatalf("made = %+v, %v", made, err)
		}
		p := made.madePlan
		for what, o := range map[string]identifyOpts{
			"empty only": {planned: p, only: []string{}, apply: true},
			"empty plan": {planned: &identifyPlanFile{}, apply: true},
			"both":       {planned: p, makePlan: true},
		} {
			o.dir = videos
			if _, err := identifyCore(t.Context(), c, o); err == nil || toJSONError(err).Code != codeInvalidArgs {
				t.Errorf("%s: %v", what, err)
			}
		}
		res, err := identifyCore(t.Context(), c, identifyOpts{dir: videos, planned: p, only: []string{planFileID("Market Day.mp4")}, apply: true})
		if err != nil || res.Stats.Matched != 1 {
			t.Errorf("res = %+v, %v", res, err)
		}
	})
	same(t, "stdout", stdout, "")
	if got := sidecars(t, videos); len(got) != 1 || got["Market Day.nfo"] == "" {
		t.Errorf("files = %v", got)
	}
}

func TestIdentifyPlanOnly(t *testing.T) {
	videos, stored := planVideos(t, "")
	plan := planPath(t)
	saved, files := identifyResult(t, videos, "--json", stored, "--save-plan", plan)
	id, _ := files["sub, one/Forest Walk.mp4"]["id"].(string)
	if id != planFileID("sub, one/Forest Walk.mp4") || saved.Plan.Entries != 2 || files["nothing.mp4"]["id"] != nil {
		t.Fatalf("files = %v", files)
	}
	wantIn(t, mustFSS(t, "identify", videos, "--json", stored, "--save-plan", plan), "id: "+id, "Plan saved to")

	for _, bad := range []string{"x", id + ",x", planFileID("nothing.mp4"), "Forest Walk.mp4"} {
		_, _, err := fssRun(t, "identify", videos, "--apply-plan", plan, "--apply", "--only", bad)
		if err == nil || toJSONError(err).Code != codeInvalidArgs || !strings.Contains(err.Error(), "--only") {
			t.Errorf("--only %s: %v", bad, err)
		}
	}
	same(t, "files", sidecars(t, videos), map[string]string{})
	res, _ := identifyResult(t, videos, "--apply-plan", plan, "--apply", "--only", id)
	if res.Stats["matched"] != 1 || len(res.Files) != 1 {
		t.Errorf("res = %+v", res)
	}
	if got := sidecars(t, videos); len(got) != 1 || got["sub, one/Forest Walk.nfo"] == "" {
		t.Errorf("files = %v", got)
	}
}

func TestIdentifyPlanSkipsWhatChanged(t *testing.T) {
	const video, sidecar = "Market Day.mp4", "Market Day.nfo"
	write := func(name, data string) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) {
			p := filepath.Join(dir, name)
			info, err := os.Stat(p)
			putFile(t, dir, name, []byte(data))
			if err == nil { // only the content may tell
				if err := os.Chtimes(p, info.ModTime(), info.ModTime()); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	remove := func(name string) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		want  string
		force bool // with an .nfo there from the start
		edit  func(t *testing.T, dir string)
	}{
		{"the size of the video", false, write(video, "another market")},
		{"the modification time of the video", false, func(t *testing.T, dir string) {
			at := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
			if err := os.Chtimes(filepath.Join(dir, video), at, at); err != nil {
				t.Fatal(err)
			}
		}},
		{"the video is gone", false, remove(video)},
		{"there is an .nfo now", false, write(sidecar, "new")},
		{"the .nfo", true, write(sidecar, "your")},
		{"the .nfo is gone", true, remove(sidecar)},
	} {
		t.Run(c.want, func(t *testing.T) {
			videos, stored := planVideos(t, "")
			plan := planPath(t)
			args := []string{videos, "--json", stored, "--save-plan", plan}
			if c.force {
				putFile(t, videos, sidecar, []byte("mine"))
				args = append(args, "--force")
			}
			identifyResult(t, args...)
			c.edit(t, videos)
			before := sidecars(t, videos)[sidecar]
			res, files := identifyResult(t, videos, "--apply-plan", plan, "--apply")
			f := files[video]
			same(t, "status", f["status"], any("changed"))
			same(t, "reason", f["skipReason"], any("changed since the plan was made: "+c.want))
			if res.Stats["changed"] != 1 || res.Stats["matched"] != 1 || res.Stats["skipped"] != 0 {
				t.Errorf("stats = %v", res.Stats)
			}
			after := sidecars(t, videos)
			same(t, "the .nfo", after[sidecar], before)
			wantIn(t, after["fss-report.txt"], "changed since the plan was made", "nothing.mp4")
			if after["sub, one/Forest Walk.nfo"] == "" {
				t.Error("the other video got no .nfo")
			}
		})
	}
}

func TestIdentifyPlanInterrupted(t *testing.T) {
	videos, stored := planVideos(t, "")
	plan := planPath(t)
	identifyResult(t, videos, "--json", stored, "--save-plan", plan)
	o := identifyOpts{dir: videos, apply: true, plan: planOpts{apply: plan}}
	for n := 0; ; n++ {
		res, err := identifyCore(&endingCtx{t.Context(), n}, &config.Config{}, o)
		if err == nil {
			if n < 2 || res.Stats.AlreadyApplied == 0 {
				t.Errorf("finished after %d checks: %+v", n, res.Stats)
			}
			break
		}
		if exitCodeOf(err) != ExitInterrupted || !res.Interrupted || sidecars(t, videos)["fss-report.txt"] != "" {
			t.Fatalf("after %d checks: %v, %+v", n, err, res)
		}
	}
	got := sidecars(t, videos)
	if got["Market Day.nfo"] == "" || got["sub, one/Forest Walk.nfo"] == "" {
		t.Errorf("files = %v", got)
	}

	for n := 0; ; n++ {
		plan := planPath(t)
		o := identifyOpts{dir: videos, src: sourceOpts{jsonFiles: []string{stored}}, plan: planOpts{save: plan}}
		_, err := identifyCore(&endingCtx{t.Context(), n}, &config.Config{}, o)
		if err == nil {
			break
		}
		if _, serr := os.Stat(plan); !os.IsNotExist(serr) {
			t.Fatalf("interrupted after %d checks, but a plan was saved", n)
		}
	}
}

func TestIdentifyPlanRefusals(t *testing.T) {
	videos, stored := planVideos(t, "")
	plan := planPath(t)
	identifyResult(t, videos, "--json", stored, "--save-plan", plan)
	text := readText(t, filepath.Dir(plan), "plan.json")
	refused := func(what, want string, args ...string) {
		t.Helper()
		_, _, err := fssRun(t, append([]string{"identify"}, args...)...)
		if err == nil || toJSONError(err).Code != codeInvalidArgs || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want it to say %q", what, err, want)
		}
	}
	refused("another folder", "the plan was made for", t.TempDir(), "--apply-plan", plan, "--apply")
	for _, flag := range []string{"--force", "--poster", "--json=x", "--dir=x", "--db=x", "--torrents=x", "--performers-from=stash", "--from-studio=x"} {
		name, _, _ := strings.Cut(flag, "=")
		refused(flag, name+" cannot be combined", videos, "--apply-plan", plan, flag)
	}
	refused("save and apply", "--save-plan cannot", videos, "--save-plan", plan, "--apply")

	set := func(edit func(e map[string]any)) string {
		var p map[string]any
		if err := json.Unmarshal([]byte(text), &p); err != nil {
			t.Fatal(err)
		}
		edit(p["entries"].([]any)[0].(map[string]any))
		b, _ := json.Marshal(p)
		return putFile(t, t.TempDir(), "plan.json", b)
	}
	outside := t.TempDir()
	putFile(t, outside, "Market Day.mp4", []byte("market"))
	paths := []string{
		"../x.mp4", "a/../../x.mp4", "a/../x.mp4", "./x.mp4", "a//x.mp4", "/x.mp4", "", ".", "x\x00.mp4", "x.nfo", "x",
		filepath.ToSlash(filepath.Join(outside, "Market Day.mp4")),
	}
	if runtime.GOOS == "windows" {
		paths = append(paths, `..\x.mp4`, `C:\x.mp4`, `C:x.mp4`, `\\host.test\share\x.mp4`, `a\x.mp4`, "NUL/x.mp4")
	}
	for _, file := range paths {
		refused("path "+file, "damaged", videos, "--apply", "--apply-plan", set(func(e map[string]any) { e["file"], e["id"] = file, planFileID(file) }))
	}
	for what, edit := range map[string]func(e map[string]any){
		"id":         func(e map[string]any) { e["id"] = "0123456789abcdef" },
		"size":       func(e map[string]any) { e["size"] = -1 },
		"time":       func(e map[string]any) { delete(e, "modified") },
		"checksum":   func(e map[string]any) { e["nfo"] = map[string]any{"sha256": "x"} },
		"title":      func(e map[string]any) { e["scene"] = map[string]any{"title": " "} },
		"date":       func(e map[string]any) { e["scene"] = map[string]any{"title": "x", "date": "soon"} },
		"confidence": func(e map[string]any) { e["confidence"] = "x" },
	} {
		refused(what, "damaged", videos, "--apply", "--apply-plan", set(edit))
	}
	same(t, "files", sidecars(t, videos), map[string]string{})
}

func TestIdentifyPlanLinks(t *testing.T) {
	outside := t.TempDir()
	link := func(t *testing.T, target, name string) {
		t.Helper()
		if err := makeSymlink(target, name); err != nil {
			t.Skipf("no symbolic links here: %v", err)
		}
	}
	moved := func(t *testing.T, to string) (videos, plan string) {
		videos, stored := planVideos(t, "")
		plan = planPath(t)
		identifyResult(t, videos, "--json", stored, "--save-plan", plan)
		if to == "" {
			to = filepath.Join(videos, "elsewhere")
		}
		if err := os.Rename(filepath.Join(videos, "sub, one"), to); err != nil {
			t.Fatal(err)
		}
		link(t, to, filepath.Join(videos, "sub, one"))
		return videos, plan
	}

	t.Run("outside", func(t *testing.T) {
		to := filepath.Join(outside, "moved")
		videos, plan := moved(t, to)
		_, _, err := fssRun(t, "identify", videos, "--apply-plan", plan, "--apply")
		if err == nil || toJSONError(err).Code != codeInvalidArgs || !strings.Contains(err.Error(), "leads outside") {
			t.Errorf("err = %v", err)
		}
		if len(sidecars(t, to))+len(sidecars(t, videos)) != 0 {
			t.Error("something was written")
		}
	})
	t.Run("inside", func(t *testing.T) {
		videos, plan := moved(t, "")
		res, files := identifyResult(t, videos, "--apply-plan", plan, "--apply")
		if res.Stats["changed"] != 1 || res.Stats["matched"] != 1 || files["sub, one/Forest Walk.mp4"]["status"] != "changed" {
			t.Errorf("stats = %v", res.Stats)
		}
	})
	t.Run("video", func(t *testing.T) { // as without a plan: the .nfo goes beside the link
		videos, stored := planVideos(t, "")
		if err := os.Remove(filepath.Join(videos, "Market Day.mp4")); err != nil {
			t.Fatal(err)
		}
		link(t, putFile(t, outside, "real.mp4", []byte("market")), filepath.Join(videos, "Market Day.mp4"))
		plan := planPath(t)
		identifyResult(t, videos, "--json", stored, "--save-plan", plan)
		identifyResult(t, videos, "--apply-plan", plan, "--apply")
		if sidecars(t, videos)["Market Day.nfo"] == "" {
			t.Error("no .nfo")
		}
	})
	t.Run("nfo", func(t *testing.T) { // the link is replaced, its target is not
		videos, stored := planVideos(t, "")
		target := putFile(t, outside, "mine.txt", []byte("mine"))
		link(t, target, filepath.Join(videos, "Market Day.nfo"))
		plan := planPath(t)
		identifyResult(t, videos, "--json", stored, "--force", "--save-plan", plan)
		identifyResult(t, videos, "--apply-plan", plan, "--apply")
		same(t, "target", readText(t, outside, "mine.txt"), "mine")
		wantIn(t, readText(t, videos, "Market Day.nfo"), "<title>Market Day</title>")
	})
}

func TestIdentifyPlanHoldsNoSecrets(t *testing.T) {
	isolateXDG(t)
	videos, torrents := t.TempDir(), t.TempDir()
	putFile(t, videos, "video.mp4", videoBody(1))
	info := torrentInfo("folder", torrentVideo{"video.mp4", videoBody(1)})
	putTorrent(t, torrents, "a.torrent", bdict{
		"announce": "https://tracker.test/MARKERANNOUNCE/announce", "comment": "https://tracker.test/MARKERCOMMENT",
		"info": info, "metadata": torrentMeta(threadTitle, "https://img.test/c.jpg?token=MARKERTOKEN#MARKERPART", "hester.prynne"),
	})
	plan := planPath(t)
	res, files := identifyResult(t, videos, "--torrents", torrents, "--save-plan", plan)
	same(t, "notInPlan", files["video.mp4"]["notInPlan"], any([]any{"cover"}))
	if res.Plan.Entries != 1 {
		t.Fatalf("plan = %+v", res.Plan)
	}
	leakCheck(info)(t, "the plan", readText(t, filepath.Dir(plan), "plan.json"))
	identifyResult(t, videos, "--apply-plan", plan, "--apply")
	wantIn(t, readText(t, videos, "video.nfo"), "The Scarlet Thread")
}

// A name that JSON cannot hold would come back as another.
func TestIdentifyPlanLeavesOutUnstorableNames(t *testing.T) {
	isolateXDG(t)
	videos := t.TempDir()
	if err := os.WriteFile(filepath.Join(videos, "Market Day \xff.mp4"), []byte("x"), 0o600); err != nil {
		t.Skipf("no such names here: %v", err)
	}
	if entries, _ := os.ReadDir(videos); len(entries) != 1 || entries[0].Name() != "Market Day \xff.mp4" {
		t.Skip("the file system changes such names")
	}
	stored := putStudio(t, t.TempDir(), models.Scene{ID: "1", SiteID: "quillshop", StudioURL: shopURL, Title: "Market Day", URL: shopURL})
	out, stderr, err := fssRun(t, "identify", videos, "--json", stored, "--save-plan", planPath(t))
	if err != nil {
		t.Fatal(err)
	}
	wantIn(t, out+stderr, "is not in the plan", "0 .nfo files")
}

func bigIdentifyPlan(n int) *identifyPlanFile {
	dir, _ := filepath.Abs(string(filepath.Separator))
	p := &identifyPlanFile{planHeader: newPlanHeader("identify"), Directory: dir}
	for i := range n {
		file := fmt.Sprintf("folder %d/video %d.mp4", i%50, i)
		p.Entries = append(p.Entries, identifyPlanEntry{
			ID: planFileID(file), File: file, Size: 1, Modified: time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC),
			Confidence: "exact", Scene: planScene{Title: "A title", Date: "2026-01-02"},
		})
	}
	return p
}

func TestIdentifyPlanGrowth(t *testing.T) {
	scaletest.Linear(t, "identify plan", 300, func(n int) func() {
		data, err := json.Marshal(bigIdentifyPlan(n))
		if err != nil {
			t.Fatal(err)
		}
		return func() {
			var p identifyPlanFile
			if err := parsePlan(data, "identify", &p); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// makeSymlink is os.Symlink, which Wine lets succeed without making a link.
func makeSymlink(target, name string) error {
	if err := os.Symlink(target, name); err != nil {
		return err
	}
	_, err := os.Lstat(name)
	return err
}
