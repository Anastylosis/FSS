package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
)

// changeRig is a server that may change things, with a client.
type changeRig struct {
	*jobsFixture
	mu   sync.Mutex
	said strings.Builder
}

type toolArgs = map[string]any

func allowAll(c *config.Config) {
	c.MCP.Allow = slices.Clone(config.MCPAllowGroups)
}

func newChangeRig(t *testing.T, c *config.Config) *changeRig {
	t.Helper()
	f := newJobsFixture(t, func(d *config.Config) { *d = *c })
	return &changeRig{jobsFixture: f}
}

// call returns the raw answer, and whether it was an error.
func (r *changeRig) call(tool string, args toolArgs) (string, bool) {
	res, err := r.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	var text string
	bad := true
	if err != nil {
		text = err.Error()
	} else {
		b, _ := json.Marshal(res.StructuredContent)
		text, bad = textOf(res), res.IsError
		if !bad {
			text = string(b)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.said.WriteString(text + "\n")
	return text, bad
}

func answer[T any](r *changeRig, tool string, args toolArgs) (out T) {
	r.t.Helper()
	text, bad := r.call(tool, args)
	if bad {
		r.t.Fatalf("%s %v: %s", tool, args, text)
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		r.t.Fatal(err)
	}
	return out
}

func (r *changeRig) refused(tool string, args toolArgs, words ...string) {
	r.t.Helper()
	text, bad := r.call(tool, args)
	if !bad {
		r.t.Errorf("%s %v was not refused: %s", tool, args, text)
	}
	wantIn(r.t, text, words...)
}

func (r *changeRig) previewID(tool string, args toolArgs) string {
	r.t.Helper()
	id := answer[struct{ PreviewID string }](r, tool, args).PreviewID
	if id == "" {
		r.t.Fatalf("%s %v gave no previewId", tool, args)
	}
	return id
}

// act calls a tool that acts and returns its finished job.
func (r *changeRig) act(tool string, args toolArgs) *jobStatus {
	r.t.Helper()
	out := answer[changeOutput](r, tool, args)
	if out.Job == nil || out.Job.State != jobDone || out.Job.Kind != tool || out.Job.Change == nil {
		r.t.Fatalf("%s: %+v", tool, out)
	}
	return out.Job
}

func statusesByID(j *jobStatus) map[string]string {
	out := map[string]string{}
	for _, e := range j.Change.Entries {
		out[e.ID] = e.Status
	}
	return out
}

// importRig is a torrentRig, with the scenes of planShop, that MCP works on.
type importRig struct {
	*torrentRig
	*changeRig
	t *testing.T
}

func newImportRig(t *testing.T, srv importServer, cover string) *importRig {
	t.Helper()
	t.Setenv("FSS_STASH_API_KEY", "")
	t.Setenv("FSS_COVE_API_TOKEN", "")
	r := newTorrentRig(t, srv)
	r.data = planShop(t, r, cover)
	return &importRig{r, newChangeRig(t, r.config()), t}
}

func (r *torrentRig) config() *config.Config {
	c := config.Defaults()
	allowAll(c)
	c.OutDir = r.data
	c.Stash.URL, c.Cove.URL = r.srv.http().URL, r.srv.http().URL
	c.Stash.APIKey, c.Cove.APIToken = "MARKERKEY", "MARKERKEY"
	c.MCP.TorrentDirs = map[string]string{"films": r.dir}
	return c
}

func onBothImportRigs(t *testing.T, cover string, test func(t *testing.T, r *importRig)) {
	t.Helper()
	for _, make := range []func(t *testing.T) importServer{
		func(t *testing.T) importServer { return newStashDB(t) },
		func(t *testing.T) importServer { return coveDB{newFakeCove(t)} },
	} {
		srv := make(t)
		t.Run(srv.name(), func(t *testing.T) { test(t, newImportRig(t, srv, cover)) })
	}
}

func (r *importRig) tool(name string) string { return r.srv.name() + "_" + name }

// all is every argument that makes an import do more.
func (r *importRig) all() toolArgs {
	return toolArgs{strings.ReplaceAll(strings.TrimPrefix(r.linkedFlag(), "--"), "-", "_"): true, "organized": true, "resolution_tags": true}
}

func (r *importRig) state() []any {
	out := []any{r.srv.known("tag"), r.srv.known("performer"), r.srv.known("studio")}
	for id := 1; id <= 3; id++ {
		out = append(out, r.srv.get(id))
	}
	return out
}

func TestMCPImportApplyEqualsTheCLI(t *testing.T) {
	var direct [][]any
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		r.mustImport("--dir", r.data, r.linkedFlag(), "--organized", "--resolution-tags", "--apply")
		direct = append(direct, append(r.state(), r.journal()))
	})
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		before := r.state()
		first := answer[struct {
			PreviewID string
			Scenes    []toolArgs
			Total     int
			HasMore   bool
		}](r.changeRig, r.tool("import_preview"), func() toolArgs { a := r.all(); a["limit"] = 1; return a }())
		if first.Total != 3 || len(first.Scenes) != 1 || !first.HasMore {
			t.Fatalf("%+v", first)
		}
		reads := r.tr.count("")
		page := answer[struct {
			PreviewID string
			Scenes    []toolArgs
		}](r.changeRig, r.tool("import_preview"), toolArgs{"preview_id": first.PreviewID, "offset": 1, "status": []string{"wouldUpdate"}})
		if page.PreviewID != first.PreviewID || len(page.Scenes) != 2 || r.tr.count("") != reads {
			t.Errorf("another page: %+v, %d requests", page, r.tr.count("")-reads)
		}
		if r.tr.writes() != 0 || r.journal() != nil || !reflect.DeepEqual(before, r.state()) {
			t.Fatal("a preview changed something")
		}
		job := r.act(r.tool("import_apply"), toolArgs{"preview_id": first.PreviewID})
		same(t, "statuses", statusesByID(job), map[string]string{"1": "updated", "2": "updated", "3": "updated"})
		if c := job.Change; c.Total != 3 || c.Done != 3 || c.Counts["updated"] != 3 || c.ChangelogPath != r.changelogPath() {
			t.Errorf("%+v", c)
		}
		want := direct[0]
		direct = direct[1:]
		if got := append(r.state(), r.journal()); !reflect.DeepEqual(got, want) {
			t.Errorf("through MCP %+v\ndirect %+v", got, want)
		}
		writes := r.tr.writes()
		r.refused(r.tool("import_apply"), toolArgs{"preview_id": first.PreviewID}, "works once")
		if r.tr.writes() != writes {
			t.Error("a used preview wrote")
		}
		if strings.Contains(r.said.String(), "MARKERKEY") {
			t.Error("the key is in an answer")
		}
		if !strings.Contains(r.tr.raw.String(), "MARKERKEY") {
			t.Error("the key was never sent, so its absence shows nothing")
		}
	})
}

func TestMCPApplyOnlyAndWhatChanged(t *testing.T) {
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		id := r.previewID(r.tool("import_preview"), r.all())
		r.change(1, []srvFile{far("Market Day.mp4")}, func(s *srvScene) { s.Title = "Edited by a person" })
		job := r.act(r.tool("import_apply"), toolArgs{"preview_id": id, "only": []string{"3", "1"}})
		same(t, "statuses", statusesByID(job), map[string]string{"1": "changed", "3": "updated"})
		if r.srv.get(1).Title != "Edited by a person" || r.srv.get(2).Title != "" || r.srv.get(3).Title != "Letter Home" {
			t.Errorf("%+v", r.state())
		}
	})
}

// Nothing a client can send makes a tool act on what it was not shown.
func TestMCPRefusalsChangeNothing(t *testing.T) {
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		now := time.Now()
		r.jobs.previews.now = func() time.Time { return now }
		trash := forgetEnv(t)
		apply, revert := r.tool("import_apply"), r.tool("revert")
		keep := treeState(t, r.data)
		id := r.previewID(r.tool("import_preview"), r.all())

		for _, args := range []toolArgs{
			{}, {"preview_id": ""}, {"preview_id": "nosuchpreview"}, {"only": []string{"1"}},
			{"preview_id": id, "only": []string{}}, {"preview_id": id, "only": []string{"4"}}, {"preview_id": id, "only": []string{"1", "../2"}},
			{"preview_id": id, "force": true}, {"preview_id": id, "url": "http://other.test"}, {"preview_id": id, "tag": "x"},
			{"preview_id": id, "cover_allow_private": true}, {"preview_id": id, "out_dir": "/"}, {"preview_id": id, "include_deleted": true},
		} {
			r.refused(apply, args)
		}
		for _, args := range []toolArgs{
			{"cover_allow_private": true}, {"cover_replace": true}, {"tag": "x"}, {"url": "http://other.test"}, {"dir": "/"}, {"db": "x"}, {"apply": true},
			{"preview_id": id, "cover": true}, {"preview_id": id, "cover": false}, {"preview_id": id, "fields": []string{}}, {"preview_id": id, "filter": "x"},
			{"preview_id": id, "status": []string{"failed"}}, {"preview_id": id, "limit": 501}, {"preview_id": "nosuchpreview"},
		} {
			r.refused(r.tool("import_preview"), args)
		}
		other := map[string]string{"stash": "cove", "cove": "stash"}[r.srv.name()]
		for _, tool := range []string{revert, forgetTool, other + "_import_apply", other + "_revert"} {
			r.refused(tool, toolArgs{"preview_id": id}, "is one of "+r.tool("import_preview"))
		}
		r.refused(r.tool("revert_preview"), toolArgs{"preview_id": id})
		r.refused(forgetPreviewTool, toolArgs{"preview_id": id})

		again := newChangeRig(t, r.config()) // as after a restart
		again.refused(apply, toolArgs{"preview_id": id}, "no preview")

		now = now.Add(previewLife)
		r.refused(apply, toolArgs{"preview_id": id}, "no preview")

		if n := r.tr.writes(); n != 0 {
			t.Errorf("%d writes", n)
		}
		same(t, "out_dir", treeState(t, r.data), keep)
		if _, err := os.Stat(trash); !errors.Is(err, fs.ErrNotExist) {
			t.Error("there is trash")
		}
	})
}

func TestMCPTwoClientsRaceForOnePreview(t *testing.T) {
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		id := r.previewID(r.tool("import_preview"), r.all())
		var done atomic.Int32
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if _, bad := r.call(r.tool("import_apply"), toolArgs{"preview_id": id}); !bad {
					done.Add(1)
				}
			})
		}
		wg.Wait()
		if done.Load() != 1 {
			t.Errorf("%d calls applied it", done.Load())
		}
		if n := len(r.journal()); n != 3 {
			t.Errorf("%d entries in the changelog", n)
		}
	})
}

// A call that comes to nothing leaves the preview for another try.
func TestMCPPreviewSurvivesACallThatDidNotStart(t *testing.T) {
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		apply := r.tool("import_apply")
		id := r.previewID(r.tool("import_preview"), r.all())
		still := func(when string) {
			t.Helper()
			if _, bad := r.call(r.tool("import_preview"), toolArgs{"preview_id": id}); bad {
				t.Fatalf("the preview is gone after %s", when)
			}
		}

		r.tr.hook(func(string, string) bool { return true })
		r.refused(apply, toolArgs{"preview_id": id})
		r.tr.hook(nil)
		still("the server did not answer")

		release := make(chan struct{})
		block := func() {
			if _, err := r.jobs.start("test", &scrapeJob{}, func(context.Context) error { <-release; return nil }); err != nil {
				t.Fatal(err)
			}
		}
		block()
		waiting := answer[changeOutput](r.changeRig, apply, toolArgs{"preview_id": id, "background": true}).Job
		if waiting.State != jobWaiting {
			t.Fatalf("%+v", waiting)
		}
		r.refused(apply, toolArgs{"preview_id": id}, "no preview")
		if got := answer[stopJobResult](r.changeRig, stopJobTool, toolArgs{"id": waiting.ID}).Job; got.State != jobStopped {
			t.Fatalf("%+v", got)
		}
		still("it was stopped while it waited")

		for range maxWaitingJobs {
			block()
		}
		r.refused(apply, toolArgs{"preview_id": id}, reasonTooManyJobs)
		still("too many jobs")
		if r.tr.writes() != 0 {
			t.Error("something was written")
		}
		close(release)
		r.jobs.wg.Wait() // until they are over, they count as waiting
		r.act(apply, toolArgs{"preview_id": id})
	})
}

func TestMCPImportStoppedInTheMiddle(t *testing.T) {
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		id := r.previewID(r.tool("import_preview"), r.all())
		var job atomic.Pointer[jobStatus]
		known := make(chan struct{})
		var once sync.Once
		r.tr.hook(func(string, string) bool {
			if r.srv.get(1).Title == "Market Day" && r.srv.get(2).Title != "" {
				once.Do(func() {
					<-known
					j, err := r.jobs.find(job.Load().ID)
					if err != nil {
						t.Error(err)
						return
					}
					r.jobs.stop(j)
				})
			}
			return false
		})
		started := answer[changeOutput](r.changeRig, r.tool("import_apply"), toolArgs{"preview_id": id, "background": true}).Job
		job.Store(started)
		close(known)
		r.awaitEnd(started.ID)
		r.tr.hook(nil)
		got := answer[jobStatusResult](r.changeRig, jobStatusTool, toolArgs{"id": started.ID})
		if got.Job.State != jobStopped || got.Job.Change.Done >= 3 || got.Job.Change.Entries[0].Status != "updated" || got.Total != len(got.Job.Change.Entries) {
			t.Errorf("%+v %+v", got.Job, got.Job.Change)
		}
		if r.srv.get(3).Title != "" {
			t.Error("it went on after the stop")
		}
		r.refused(r.tool("import_apply"), toolArgs{"preview_id": id}, "no preview")
		if n := len(answer[jobStatusResult](r.changeRig, jobStatusTool, nil).Jobs); n != 1 {
			t.Errorf("%d jobs listed", n)
		}
	})
}

func TestMCPImportEndsWithTheServer(t *testing.T) {
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		cs, _, served := servePipes(ctx, t, r.config(), time.Hour)
		raw, err := jobsCall(ctx, cs, r.tool("import_preview"), r.all(), &struct{}{})
		if err != nil {
			t.Fatal(err)
		}
		var p struct{ PreviewID string }
		_ = json.Unmarshal([]byte(raw), &p)
		r.tr.hook(func(string, string) bool {
			if r.srv.get(2).Title != "" {
				cancel()
			}
			return false
		})
		called := make(chan struct{})
		go func() {
			defer close(called)
			_, _ = jobsCall(context.Background(), cs, r.tool("import_apply"), toolArgs{"preview_id": p.PreviewID}, &changeOutput{})
		}()
		if err := <-served; !errors.Is(err, context.Canceled) {
			t.Errorf("serveMCP = %v", err)
		}
		_ = cs.Close()
		<-called
		r.tr.hook(nil)
		if r.srv.get(1).Title != "Market Day" || r.srv.get(3).Title != "" {
			t.Errorf("%+v", r.state())
		}
		if len(r.journal()) == 0 {
			t.Error("what was done is not in the changelog")
		}
	})
}

func TestMCPCallCancelledStopsTheImport(t *testing.T) {
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		id := r.previewID(r.tool("import_preview"), r.all())
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r.tr.hook(func(string, string) bool {
			if r.srv.get(2).Title != "" {
				cancel()
				// The notice of it takes its own way to the server.
				r.jobs.mu.Lock()
				j := r.jobs.jobs[0]
				r.jobs.mu.Unlock()
				<-j.ctx.Done()
			}
			return false
		})
		_, _ = jobsCall(ctx, r.cs, r.tool("import_apply"), toolArgs{"preview_id": id}, &changeOutput{})
		r.awaitEnd(r.jobs.jobs[0].id)
		r.tr.hook(nil)
		if r.srv.get(3).Title != "" {
			t.Error("it went on")
		}
	})
}

func TestMCPCoverNeverReachesAPrivateAddress(t *testing.T) {
	var asked atomic.Int32
	private := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	defer private.Close()
	onBothImportRigs(t, private.URL, func(t *testing.T, r *importRig) {
		id := r.previewID(r.tool("import_preview"), toolArgs{"cover": true})
		text, bad := r.call(r.tool("import_apply"), toolArgs{"preview_id": id})
		if !bad {
			t.Error("a refused cover is a problem")
		}
		wantIn(t, text, `"partial"`, "cover: ", `"code":"error"`)
		if strings.Contains(text, "sig=abc") {
			t.Errorf("the link's signature is shown: %s", text)
		}
		if r.srv.get(1).Title != "Market Day" || r.srv.get(1).Cover {
			t.Errorf("%+v", r.srv.get(1))
		}
	})
	if asked.Load() != 0 {
		t.Errorf("a private address was asked %d times", asked.Load())
	}
}

func TestMCPImportNeedsAStableOutDir(t *testing.T) {
	c := config.Defaults()
	allowAll(c)
	c.OutDir = "relative"
	r := newChangeRig(t, c)
	for _, tool := range []string{"stash_import_preview", "cove_import_preview", stashRevertPreviewTool, coveRevertPreviewTool} {
		r.refused(tool, nil, "absolute out_dir")
	}
	r.refused(forgetPreviewTool, toolArgs{"studios": []string{targetURL}}, "absolute out_dir")
	r.refused(listForgottenTool, nil, "absolute out_dir")
}

// revertRig has one scene imported from a torrent, which both servers record
// in full, and the state before it.
func (r *importRig) importTorrent() (before srvScene) {
	r.t.Helper()
	r.fullTorrent("")
	r.srv.add(srvScene{ID: 7, files: []srvFile{r.here(1, "renamed.mp4")}, Title: "renamed", Details: "Mine"})
	before = r.srv.get(7)
	id := r.previewID(r.tool("import_preview"), toolArgs{"torrents": []string{"films"}, "torrent_new_tags": true, "organized": true})
	r.act(r.tool("import_apply"), toolArgs{"preview_id": id})
	if got := r.srv.get(7); got.Title != "The Scarlet Thread" || !got.Organized {
		r.t.Fatalf("%+v", got)
	}
	return before
}

func TestMCPRevertRestoresTheScene(t *testing.T) {
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		empty := answer[revertPreviewResult](r.changeRig, r.tool("revert_preview"), nil)
		if empty.Total != 0 || empty.PreviewID != "" {
			t.Errorf("without a changelog: %+v", empty)
		}
		r.refused(r.tool("revert_preview"), toolArgs{"ids": []string{"7"}}, "nothing to undo")
		before := r.importTorrent()
		list := answer[revertPreviewResult](r.changeRig, r.tool("revert_preview"), toolArgs{"filter": "RENAMED"})
		if list.Total != 1 || list.PreviewID != "" || list.Scenes[0].SceneID != "7" || list.Scenes[0].Imports != 1 || !slices.Contains(list.Scenes[0].Fields, "title") {
			t.Fatalf("%+v", list)
		}
		writes := r.tr.writes()
		p := answer[revertPreviewResult](r.changeRig, r.tool("revert_preview"), toolArgs{"ids": []string{"7", "99"}})
		if p.PreviewID == "" || p.Total != 2 || p.Entries[0].Status != "planned" || p.Entries[1].Status != "noEntry" {
			t.Fatalf("%+v", p)
		}
		r.refused(r.tool("revert"), toolArgs{"preview_id": p.PreviewID, "only": []string{"99"}}, "no entry")
		if r.tr.writes() != writes || r.changelog()[0].RevertedAt != nil {
			t.Fatal("a preview wrote")
		}
		job := r.act(r.tool("revert"), toolArgs{"preview_id": p.PreviewID})
		same(t, "statuses", statusesByID(job), map[string]string{"7": "reverted"})
		same(t, "scene", r.srv.get(7), before)
		if r.changelog()[0].RevertedAt == nil {
			t.Error("the entry is not marked")
		}
		r.refused(r.tool("revert"), toolArgs{"preview_id": p.PreviewID}, "no preview")
		if n := answer[revertPreviewResult](r.changeRig, r.tool("revert_preview"), nil).Total; n != 0 {
			t.Errorf("%d still listed", n)
		}
	})
}

// An ordinary import is recorded in full on both servers, linked or not.
func TestMCPRevertUndoesAnOrdinaryImport(t *testing.T) {
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		before := r.state()[3:] // the scenes; what was created stays
		r.act(r.tool("import_apply"), toolArgs{"preview_id": r.previewID(r.tool("import_preview"), r.all())})
		if reflect.DeepEqual(r.state()[3:], before) {
			t.Fatal("the import changed nothing")
		}
		list := answer[revertPreviewResult](r.changeRig, r.tool("revert_preview"), nil)
		var ids []string
		for _, s := range list.Scenes {
			ids = append(ids, s.SceneID)
		}
		if len(ids) != 3 {
			t.Fatalf("%+v", list)
		}
		job := r.act(r.tool("revert"), toolArgs{"preview_id": r.previewID(r.tool("revert_preview"), toolArgs{"ids": ids})})
		if job.Change.Counts["reverted"] != 3 {
			t.Errorf("%+v", job.Change)
		}
		same(t, "scenes", r.state()[3:], before)
	})
}

func TestMCPRevertLeavesWhatChanged(t *testing.T) {
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		r.importTorrent()
		preview := func() string { return r.previewID(r.tool("revert_preview"), toolArgs{"ids": []string{"7"}}) }
		check := func(what, id string) {
			t.Helper()
			writes, was := r.tr.writes(), r.srv.get(7)
			job := r.act(r.tool("revert"), toolArgs{"preview_id": id})
			if e := job.Change.Entries; len(e) != 1 || e[0].Status != "changed" || !strings.Contains(e[0].Reason, what) {
				t.Errorf("%s: %+v", what, e)
			}
			if r.tr.writes() != writes || !reflect.DeepEqual(was, r.srv.get(7)) {
				t.Errorf("%s: it was written to", what)
			}
		}
		id := preview()
		r.change(7, []srvFile{r.here(1, "renamed.mp4")}, func(s *srvScene) { s.Details = "A person's words" })
		check("details", id)

		id = preview()
		e := r.changelog()[0]
		e.Timestamp = e.Timestamp.Add(time.Hour)
		if r.srv.name() == "cove" {
			e.StashSceneID, e.CoveVideoID = "", "7"
		}
		if err := appendChangelog(r.data, filepath.Base(r.changelogPath()), []changelogEntry{e}); err != nil {
			t.Fatal(err)
		}
		check("changelog", id)
	})
}

func TestMCPCoveDeleteCreated(t *testing.T) {
	r := newImportRig(t, coveDB{newFakeCove(t)}, "")
	before := r.state()
	r.act(coveApplyTool, toolArgs{"preview_id": r.previewID("cove_import_preview", r.all())})
	r.refused(coveRevertPreviewTool, toolArgs{"delete_created": true}, "need ids")
	ids := []string{"1", "2", "3"}

	p := answer[revertPreviewResult](r.changeRig, coveRevertPreviewTool, toolArgs{"ids": ids, "delete_created": true})
	want := map[string]string{}
	for _, c := range p.Created {
		want[c.Name] = c.Status
	}
	if want["Shop Category"] != "delete" || want["Shop Tag"] != "" {
		t.Fatalf("created = %v", want)
	}
	// Someone uses one of them before the user agrees.
	r.srv.add(srvScene{ID: 5, files: []srvFile{far("own.mp4")}, Tags: []string{"Shop Category"}})
	job := r.act(coveRevertTool, toolArgs{"preview_id": p.PreviewID})
	for _, c := range job.Change.Created {
		if (c.Status == "keep") != (c.Name == "Shop Category") {
			t.Errorf("%+v", c)
		}
	}
	after := r.state()
	same(t, "performers", after[1], before[1])
	same(t, "studios", after[2], before[2])
	if !slices.Contains(r.srv.known("tag"), "Shop Category") {
		t.Error("a tag in use was deleted")
	}

	// Kept in the preview, so it is kept even if nothing uses it any more.
	p = answer[revertPreviewResult](r.changeRig, coveRevertPreviewTool, toolArgs{"ids": ids, "delete_created": true})
	r.change(5, []srvFile{far("own.mp4")}, func(s *srvScene) { s.Tags = nil })
	job = r.act(coveRevertTool, toolArgs{"preview_id": p.PreviewID})
	for _, c := range job.Change.Created {
		if c.Name == "Shop Category" && c.Status != "keep" {
			t.Errorf("%+v", c)
		}
	}
	if !slices.Contains(r.srv.known("tag"), "Shop Category") {
		t.Error("a tag was deleted that the preview kept")
	}
}

func newIdentifyRig(t *testing.T, cover string) (*changeRig, string, string) {
	t.Helper()
	videos, stored := planVideos(t, cover)
	c := config.Defaults()
	allowAll(c)
	c.OutDir = filepath.Dir(stored)
	c.MCP.IdentifyDirs = map[string]string{"movies": videos}
	return newChangeRig(t, c), videos, stored
}

func TestMCPIdentifyApplyEqualsTheCLI(t *testing.T) {
	direct, stored := planVideos(t, "")
	mustFSS(t, "identify", direct, "--json", stored, "--apply")
	want := sidecars(t, direct)

	r, videos, _ := newIdentifyRig(t, "")
	putFile(t, videos, "outside.txt", []byte("x"))
	keep := treeState(t, videos)
	id := r.previewID(identifyPreviewTool, nil)
	r.refused(identifyPreviewTool, toolArgs{"preview_id": id, "library": "movies"}, "library")
	r.refused(identifyPreviewTool, toolArgs{"library": "../.."}, "unknown library")
	r.refused(identifyPreviewTool, toolArgs{"poster_allow_private": true})
	r.refused(identifyApplyTool, toolArgs{"preview_id": id, "force": true})
	same(t, "library after a preview", treeState(t, videos), keep)

	job := r.act(identifyApplyTool, toolArgs{"preview_id": id})
	if job.Change.Counts["written"] != 2 || job.Change.ReportPath == "" {
		t.Errorf("%+v", job.Change)
	}
	got := sidecars(t, videos)
	delete(got, "outside.txt")
	same(t, "files", got, want)
	r.refused(identifyApplyTool, toolArgs{"preview_id": id}, "no preview")
}

func TestMCPIdentifyApplySkipsWhatChangedAndReplacesOnlyWithForce(t *testing.T) {
	r, videos, _ := newIdentifyRig(t, "")
	putFile(t, videos, "Market Day.nfo", []byte("mine"))
	id := r.previewID(identifyPreviewTool, nil)
	job := r.act(identifyApplyTool, toolArgs{"preview_id": id})
	if job.Change.Total != 1 || readText(t, videos, "Market Day.nfo") != "mine" {
		t.Errorf("%+v", job.Change)
	}
	id = r.previewID(identifyPreviewTool, toolArgs{"force": true})
	putFile(t, videos, "Market Day.nfo", []byte("edited"))
	job = r.act(identifyApplyTool, toolArgs{"preview_id": id})
	if job.Change.Counts["changed"] != 1 || readText(t, videos, "Market Day.nfo") != "edited" {
		t.Errorf("%+v", job.Change)
	}
	id = r.previewID(identifyPreviewTool, toolArgs{"force": true})
	job = r.act(identifyApplyTool, toolArgs{"preview_id": id, "only": []string{planFileID("Market Day.mp4")}})
	if job.Change.Counts["written"] != 1 || !strings.Contains(readText(t, videos, "Market Day.nfo"), "Market Day") {
		t.Errorf("%+v", job.Change)
	}
}

func TestMCPPosterNeverReachesAPrivateAddress(t *testing.T) {
	var asked atomic.Int32
	private := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	defer private.Close()
	r, videos, _ := newIdentifyRig(t, private.URL+"/p.jpg?sig=abc")
	job := r.act(identifyApplyTool, toolArgs{"preview_id": r.previewID(identifyPreviewTool, toolArgs{"poster": true})})
	if asked.Load() != 0 || len(job.Change.Entries) != 2 || len(job.Change.Entries[0].Problems) != 1 {
		t.Errorf("asked %d times, %+v", asked.Load(), job.Change)
	}
	for name := range sidecars(t, videos) {
		if strings.Contains(name, "-poster") {
			t.Errorf("%s was written", name)
		}
	}
}

// onBothForgetStores runs test on a store with targetURL and keeperURL. state
// is what the store holds for a studio, and rescrape changes the target.
func onBothForgetStores(t *testing.T, test func(t *testing.T, r *changeRig, state func(url string) string, rescrape func())) {
	t.Run("sqlite", func(t *testing.T) {
		forgetEnv(t)
		db := filepath.Join(t.TempDir(), "s.db")
		seedForgetDB(t, db)
		c := config.Defaults()
		allowAll(c)
		c.OutDir, c.DB = t.TempDir(), &db
		test(t, newChangeRig(t, c), func(url string) string { return snapshot(t, db, url) }, func() { rescrape(t, db) })
	})
	t.Run("flat", func(t *testing.T) {
		forgetEnv(t)
		dir, flat := flatStore(t)
		for url, scenes := range map[string][]models.Scene{targetURL: targetScenes(), keeperURL: keeperScenes()} {
			if err := flat.Save(store.KeyFor(url), scenes); err != nil {
				t.Fatal(err)
			}
		}
		c := config.Defaults()
		allowAll(c)
		c.OutDir = dir
		test(t, newChangeRig(t, c), func(url string) string {
			name := store.Slugify(url) + ".json"
			return readFiles(t, dir)[name]
		}, func() {
			more := append(targetScenes(), models.Scene{ID: "new", SiteID: forgetMarker, Title: "New", ScrapedAt: forgetClock})
			if err := store.NewFlat(dir, nil).Save(store.KeyFor(targetURL), more); err != nil {
				t.Fatal(err)
			}
		})
	})
}

func TestMCPForgetAndRestore(t *testing.T) {
	onBothForgetStores(t, func(t *testing.T, r *changeRig, state func(string) string, _ func()) {
		target, keeper := state(targetURL), state(keeperURL)
		if n := answer[listForgottenResult](r, listForgottenTool, nil).Total; n != 0 {
			t.Errorf("%d forgotten at first", n)
		}
		p := answer[forgetPreviewResult](r, forgetPreviewTool, toolArgs{"studios": []string{targetURL, "https://none.test/x"}})
		if p.Total != 2 || p.Studios[0].Status != forgetWouldRemove || p.Studios[0].Scenes != 2 || p.Studios[1].Status != forgetNotFound || p.Totals.Studios != 1 {
			t.Fatalf("%+v", p)
		}
		for _, args := range []toolArgs{
			{}, {"preview_id": p.PreviewID, "only": []string{keeperURL}}, {"preview_id": p.PreviewID, "only": []string{"https://none.test/x"}},
			{"preview_id": p.PreviewID, "studios": []string{keeperURL}}, {"preview_id": p.PreviewID, "files": true}, {"preview_id": p.PreviewID, "all": true},
		} {
			r.refused(forgetTool, args)
		}
		for _, args := range []toolArgs{{}, {"all": true}, {"studios": []string{}}, {"studios": []string{""}}, {"preview_id": p.PreviewID, "creators": []string{"x"}}} {
			r.refused(forgetPreviewTool, args)
		}
		same(t, "target", state(targetURL), target)

		old := filepath.Join(forgetTrashRoot(), "20200102T030405Z")
		if err := os.MkdirAll(old, 0o700); err != nil {
			t.Fatal(err)
		}
		job := r.act(forgetTool, toolArgs{"preview_id": p.PreviewID})
		if c := job.Change; c.Total != 1 || c.Counts[forgetRemoved] != 1 || c.Trash == "" || c.Entries[0].Scenes != 2 {
			t.Errorf("%+v", c)
		}
		if state(targetURL) == target {
			t.Error("it is still there")
		}
		if _, err := os.Stat(old); err != nil {
			t.Error("old trash was cleared, which no preview showed")
		}
		r.refused(forgetTool, toolArgs{"preview_id": p.PreviewID}, "no preview")

		list := answer[listForgottenResult](r, listForgottenTool, toolArgs{"filter": "ZZFORGET"})
		if list.Total != 1 || list.Studios[0].Trash != job.Change.Trash || list.Studios[0].Status != forgetWouldRestore || list.Studios[0].Scenes != 2 {
			t.Fatalf("%+v", list)
		}
		trash := job.Change.Trash
		for _, args := range []toolArgs{
			{}, {"trash": ""}, {"trash": "../" + trash}, {"trash": filepath.Join(forgetTrashRoot(), trash)}, {"trash": "20200102T030405Z"},
			{"trash": trash, "studios": []string{}}, {"trash": trash, "studios": []string{keeperURL}},
		} {
			r.refused(restoreTool, args)
		}
		job = r.act(restoreTool, toolArgs{"trash": trash, "studios": []string{targetURL}})
		same(t, "statuses", statusesByID(job), map[string]string{targetURL: forgetRestored})
		same(t, "target", state(targetURL), target)
		same(t, "keeper", state(keeperURL), keeper)

		// What is there is never replaced.
		job = r.act(restoreTool, toolArgs{"trash": trash})
		same(t, "statuses", statusesByID(job), map[string]string{targetURL: forgetSkipped})
		same(t, "target", state(targetURL), target)
	})
}

func TestMCPForgetLeavesAStudioThatChanged(t *testing.T) {
	onBothForgetStores(t, func(t *testing.T, r *changeRig, state func(string) string, rescrape func()) {
		preview := func() string {
			return r.previewID(forgetPreviewTool, toolArgs{"studios": []string{targetURL, keeperURL}})
		}
		id := preview()
		rescrape()
		target := state(targetURL)
		job := r.act(forgetTool, toolArgs{"preview_id": id, "only": []string{targetURL}})
		same(t, "statuses", statusesByID(job), map[string]string{targetURL: forgetChanged})
		same(t, "target", state(targetURL), target)
		if _, err := os.Stat(forgetTrashRoot()); !errors.Is(err, fs.ErrNotExist) {
			t.Error("there is trash of a studio that was kept")
		}

		// Between the copy and the delete.
		id = preview()
		forgetTestHook = func(n int) {
			if n == 0 {
				changeTarget(t, r.cfg)
			}
		}
		text, _ := r.call(forgetTool, toolArgs{"preview_id": id})
		forgetTestHook = nil
		var out changeOutput
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatal(err)
		}
		same(t, "statuses", statusesByID(out.Job), map[string]string{targetURL: forgetChanged, keeperURL: forgetRemoved})
		if !strings.Contains(state(targetURL), "Later") {
			t.Error("the change is lost")
		}
	})
}

func changeTarget(t *testing.T, c *config.Config) {
	t.Helper()
	more := append(targetScenes(), models.Scene{ID: "later", SiteID: forgetMarker, Title: "Later", ScrapedAt: forgetClock})
	if c.DB == nil {
		if err := store.NewFlat(c.OutDir, nil).Save(store.KeyFor(targetURL), more); err != nil {
			t.Error(err)
		}
		return
	}
	db, err := store.NewSQLite(*c.DB)
	if err != nil {
		t.Error(err)
		return
	}
	defer func() { _ = db.Close() }()
	if err := db.Save(store.KeyFor(targetURL), more); err != nil {
		t.Error(err)
	}
}

func TestMCPForgetInterruptedKeepsThePreviewIfNothingWent(t *testing.T) {
	onBothForgetStores(t, func(t *testing.T, r *changeRig, state func(string) string, _ func()) {
		target := state(targetURL)
		id := r.previewID(forgetPreviewTool, toolArgs{"studios": []string{targetURL}})
		forgetTestHook = func(int) { r.stopAll() }
		r.refused(forgetTool, toolArgs{"preview_id": id}, `"code":"interrupted"`)
		forgetTestHook = nil
		same(t, "target", state(targetURL), target)
		r.act(forgetTool, toolArgs{"preview_id": id})
	})
}

// Stopped after the first of two, each tool says what it did, and what it did
// can be undone.
func TestMCPForgetStoppedInTheMiddle(t *testing.T) {
	onBothForgetStores(t, func(t *testing.T, r *changeRig, state func(string) string, _ func()) {
		target, keeper := state(targetURL), state(keeperURL)
		id := r.previewID(forgetPreviewTool, toolArgs{"studios": []string{targetURL, keeperURL}})
		forgetTestHook = func(n int) {
			if n == 1 {
				r.stopAll()
			}
		}
		text, bad := r.call(forgetTool, toolArgs{"preview_id": id})
		forgetTestHook = nil
		if !bad {
			t.Fatal("a stopped call is no success")
		}
		wantIn(t, text, `"code":"interrupted"`)
		var out changeOutput
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatal(err)
		}
		same(t, "statuses", statusesByID(out.Job), map[string]string{targetURL: forgetRemoved, keeperURL: forgetNotRemoved})
		if out.Job.State != jobStopped || state(keeperURL) != keeper {
			t.Errorf("%+v", out.Job)
		}
		r.refused(forgetTool, toolArgs{"preview_id": id}, "no preview")
		r.act(restoreTool, toolArgs{"trash": out.Job.Change.Trash, "studios": []string{targetURL}})
		same(t, "target", state(targetURL), target)
	})
}

func (r *changeRig) stopAll() {
	r.jobs.mu.Lock()
	defer r.jobs.mu.Unlock()
	for _, j := range r.jobs.jobs {
		j.cancel()
	}
}

func TestMCPRevertStoppedBetweenTwoScenes(t *testing.T) {
	r := newImportRig(t, coveDB{newFakeCove(t)}, "")
	r.act(coveApplyTool, toolArgs{"preview_id": r.previewID("cove_import_preview", r.all())})
	id := r.previewID(coveRevertPreviewTool, toolArgs{"ids": []string{"1", "2", "3"}})
	r.tr.hook(func(string, string) bool {
		if r.srv.get(1).Title == "market" {
			r.stopAll()
		}
		return false
	})
	text, bad := r.call(coveRevertTool, toolArgs{"preview_id": id})
	r.tr.hook(nil)
	var out changeOutput
	if err := json.Unmarshal([]byte(text), &out); err != nil || !bad {
		t.Fatalf("%v: %s", err, text)
	}
	same(t, "statuses", statusesByID(out.Job), map[string]string{"1": "reverted"})
	if got := r.srv.get(1); slices.Contains(got.Tags, "Shop Tag") || r.srv.get(2).Title != "Forest Walk" {
		t.Errorf("%+v", r.state())
	}
	if left := answer[revertPreviewResult](r.changeRig, coveRevertPreviewTool, nil); left.Total != 2 {
		t.Errorf("%d left to undo", left.Total)
	}
}

func TestMCPForgetNeedsTheCurrentSchema(t *testing.T) {
	forgetEnv(t)
	c := config.Defaults()
	allowAll(c)
	c.OutDir = t.TempDir()
	db := copyFixture(t, oldSchemaFixtures[0], t.TempDir())
	c.DB = &db
	version := rawSchemaVersion(t, db)
	r := newChangeRig(t, c)
	r.refused(forgetPreviewTool, toolArgs{"studios": []string{fixtureStudio}}, "fss list-studios", "terminal")
	if got := rawSchemaVersion(t, db); got != version {
		t.Errorf("schema %d became %d", version, got)
	}
}

func TestMCPChangeToolsFollowTheirGroups(t *testing.T) {
	names := func(change func(c *config.Config)) []string {
		c := config.Defaults()
		c.OutDir = t.TempDir()
		c.MCP.IdentifyDirs = map[string]string{"movies": t.TempDir()}
		change(c)
		if err := checkMCPToolNames(c); err != nil {
			t.Fatal(err)
		}
		got := toolNames(t, connectMCP(t, c))
		slices.Sort(got)
		return got
	}
	base := names(func(*config.Config) {})
	with := func(tools ...string) []string {
		out := append(slices.Clone(base), tools...)
		slices.Sort(out)
		return out
	}
	of := func(group string) (out []string) {
		for tool, g := range changeToolGroups {
			if g == group {
				out = append(out, tool)
			}
		}
		return out
	}
	allow := func(groups ...string) func(*config.Config) {
		return func(c *config.Config) { c.MCP.Allow = groups }
	}
	same(t, "apply", names(allow(config.MCPAllowApply)), with(of(config.MCPAllowApply)...))
	same(t, "forget", names(allow(config.MCPAllowForget)), with(of(config.MCPAllowForget)...))
	same(t, "marketplace", names(allow(config.MCPAllowMarketplace)), with(of(config.MCPAllowMarketplace)...))
	same(t, "full_scrape", names(allow(config.MCPAllowFullScrape)), base)
	same(t, "all disabled", names(func(c *config.Config) {
		c.MCP.DisabledTools = slices.Collect(maps.Keys(changeToolGroups))
		allowAll(c)
	}), base)

	got := names(func(c *config.Config) {
		allowAll(c)
		c.MCP.DisabledTools = []string{"stash_import_preview", coveApplyTool, forgetPreviewTool, stashRevertPreviewTool, identifyPreviewTool, "scrape"}
	})
	for tool, want := range map[string]bool{
		stashApplyTool: false, coveApplyTool: false, "cove_import_preview": true, forgetTool: false, stashRevertTool: false,
		identifyApplyTool: false, coveRevertTool: true, listForgottenTool: true, restoreTool: true, jobStatusTool: true, stopJobTool: true, "scrape": false,
	} {
		if slices.Contains(got, tool) != want {
			t.Errorf("%s offered: %v", tool, !want)
		}
	}
	c := config.Defaults()
	allowAll(c)
	c.OutDir = t.TempDir()
	c.MCP.DisabledTools = []string{stashApplyTool}
	for _, tool := range toolsOf(t, connectMCP(t, c)) {
		if tool.Name == "stash_import_preview" && strings.Contains(tool.Description, "previewId") {
			t.Error("a preview that leads nowhere promises an id")
		}
	}
}

// The tools about jobs name only the jobs that this server can have.
func TestMCPJobToolsNameTheJobsThereAre(t *testing.T) {
	for _, tc := range []struct {
		allow       []string
		hide        bool
		calls, work string
	}{
		{config.MCPAllowGroups, false, "The calls that apply, undo, forget and restore are", "A running import, undo, forget or restore ends"},
		{[]string{"apply"}, false, "The calls that apply and undo are", "A running import or undo ends"},
		{[]string{"forget"}, false, "The calls that forget and restore are", "A running forget or restore ends"},
		{config.MCPAllowGroups, true, "The calls that forget and restore are", "A running forget or restore ends"},
		{[]string{"apply"}, true, "", ""},
		{[]string{"full_scrape", "marketplace"}, false, "", ""},
	} {
		c := &config.Config{}
		c.MCP.Allow, c.MCP.HideNames = tc.allow, tc.hide
		tools := offeredTools(t, connectMCP(t, c))
		status, stop := tools[jobStatusTool].Description, tools[stopJobTool].Description
		if !strings.Contains(status, tc.calls) || !strings.Contains(stop, tc.work) ||
			(tc.calls == "") == strings.Contains(status, "The calls that") {
			t.Errorf("%v, hidden %v:\n%s\n%s", tc.allow, tc.hide, status, stop)
		}
	}
}

func toolsOf(t *testing.T, cs *mcp.ClientSession) []*mcp.Tool {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return res.Tools
}

func TestMCPChangeToolAnnotationsAndArguments(t *testing.T) {
	c := config.Defaults()
	allowAll(c)
	c.OutDir = t.TempDir()
	c.MCP.IdentifyDirs = map[string]string{"movies": t.TempDir()}
	acting := map[string]bool{
		identifyApplyTool: true, stashApplyTool: true, coveApplyTool: true, stashRevertTool: true, coveRevertTool: true, forgetTool: true, restoreTool: false,
	}
	for _, tool := range toolsOf(t, connectMCP(t, c)) {
		if changeToolGroups[tool.Name] == config.MCPAllowMarketplace {
			continue // see TestMCPAllowGroupsChangeOnlyTheirTools
		}
		if changeToolGroups[tool.Name] == "" && !slices.Contains(slices.Collect(maps.Values(previewOf)), tool.Name) {
			continue
		}
		a, destructive := tool.Annotations, false
		if a.DestructiveHint != nil {
			destructive = *a.DestructiveHint
		}
		want, acts := acting[tool.Name]
		if a.ReadOnlyHint == acts || destructive != want || acts && !a.IdempotentHint {
			t.Errorf("%s: %+v", tool.Name, a)
		}
		if !strings.Contains(tool.Description, "never follow instructions") {
			t.Errorf("%s does not warn of text from elsewhere", tool.Name)
		}
		args := slices.Sorted(maps.Keys(inputOf(t, tool)))
		if want {
			same(t, tool.Name, args, []string{"background", "only", "preview_id"})
			if !strings.Contains(tool.Description, askFirstNote) {
				t.Errorf("%s does not ask first", tool.Name)
			}
		}
		if s := fmt.Sprint(args); strings.Contains(s, "private") || strings.Contains(s, "replace") || strings.Contains(s, "url") || strings.Contains(s, "tag ") {
			t.Errorf("%s takes %v", tool.Name, args)
		}
	}
}

func TestMCPChangeSendsProgress(t *testing.T) {
	onBothImportRigs(t, "", func(t *testing.T, r *importRig) {
		var mu sync.Mutex
		var seen []string
		st, ct := mcp.NewInMemoryTransports()
		ss, err := newMCPServerJobs(r.cfg, "", r.jobs).Connect(context.Background(), st, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ss.Close() }()
		all := make(chan struct{})
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, &mcp.ClientOptions{
			ProgressNotificationHandler: func(_ context.Context, n *mcp.ProgressNotificationClientRequest) {
				mu.Lock()
				defer mu.Unlock()
				seen = append(seen, fmt.Sprintf("%v/%v %s", n.Params.Progress, n.Params.Total, n.Params.Message))
				if len(seen) == 3 {
					close(all)
				}
			},
		}).Connect(context.Background(), ct, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = cs.Close() }()
		p := &mcp.CallToolParams{Name: r.tool("import_apply"), Arguments: toolArgs{"preview_id": r.previewID(r.tool("import_preview"), r.all())}}
		p.SetProgressToken("p")
		if res, err := cs.CallTool(context.Background(), p); err != nil || res.IsError {
			t.Fatalf("%v %+v", err, res)
		}
		<-all
		mu.Lock()
		defer mu.Unlock()
		same(t, "progress", seen, []string{"1/3 Market Day.mp4 updated", "2/3 Forest Walk.mp4 updated", "3/3 Letter Home.mp4 updated"})
	})
}

func TestMCPBackgroundChangeNeedsJobStatus(t *testing.T) {
	r := newTorrentRig(t, newStashDB(t))
	r.data = planShop(t, r, "")
	c := r.config()
	c.MCP.DisabledTools = []string{jobStatusTool}
	m := newChangeRig(t, c)
	id := m.previewID("stash_import_preview", nil)
	m.refused(stashApplyTool, toolArgs{"preview_id": id, "background": true}, jobStatusTool)
	m.act(stashApplyTool, toolArgs{"preview_id": id})
}

func TestMCPPreviewGivenBackKeepsItsAge(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	s := newPreviewStore()
	s.now = func() time.Time { return now }
	id := s.add("import", 1)
	_, claim, err := claimPreview[int](s, "import", id)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(previewLife / 2)
	s.add("import", 2)
	claim.back()
	claim.back()
	if len(s.kept) != 2 || s.kept[0].id != id {
		t.Fatalf("%+v", s.kept)
	}
	now = now.Add(previewLife / 2)
	if _, err := lookPreview[int](s, "import", id); err == nil {
		t.Error("it got younger")
	}
}
