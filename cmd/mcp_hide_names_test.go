package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
)

// Every name in the test library holds this.
const libraryMark = "MARKER"

// hideRig is a client that keeps what every tool said.
type hideRig struct {
	t      *testing.T
	cs     *mcp.ClientSession
	tools  map[string]*mcp.Tool
	said   map[string]string
	failed map[string]string

	mu       sync.Mutex
	progress []string
	heard    chan struct{}
}

func newHideRig(t *testing.T, c *config.Config, sceneDB string, hide bool) *hideRig {
	t.Helper()
	d := *c
	d.MCP.HideNames = hide
	r := &hideRig{t: t, said: map[string]string{}, failed: map[string]string{}, heard: make(chan struct{}, 1000)}
	jobs := newJobRegistry()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := newMCPServerJobs(&d, sceneDB, jobs).Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.cs, err = mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, n *mcp.ProgressNotificationClientRequest) {
			r.mu.Lock()
			r.progress = append(r.progress, n.Params.Message)
			r.mu.Unlock()
			r.heard <- struct{}{}
		},
	}).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = r.cs.Close()
		_ = ss.Close()
		<-jobs.close()
	})
	r.tools = offeredTools(t, r.cs)
	return r
}

// ask calls a tool, checks a result against the schema that the client was
// given, and returns the whole answer.
func (r *hideRig) ask(tool string, args toolArgs) (string, bool) {
	r.t.Helper()
	p := &mcp.CallToolParams{Name: tool, Arguments: args}
	p.SetProgressToken("p")
	res, err := r.cs.CallTool(context.Background(), p)
	if err != nil {
		r.failed[tool] += err.Error() + "\n"
		return err.Error(), true
	}
	b, err := json.Marshal(res)
	if err != nil {
		r.t.Fatal(err)
	}
	if res.IsError {
		r.failed[tool] += textOf(res) + "\n"
		return textOf(res), true
	}
	r.said[tool] += string(b) + "\n"
	b, _ = json.Marshal(res.StructuredContent)
	var result any
	if err := json.Unmarshal(b, &result); err != nil {
		r.t.Fatal(err)
	}
	resolved, err := readSchema(r.t, r.tools[tool].OutputSchema).Resolve(nil)
	if err == nil {
		err = resolved.Validate(result)
	}
	if err != nil {
		r.t.Errorf("%s does not fit its schema: %v\n%s", tool, err, b)
	}
	return string(b), false
}

func (r *hideRig) get(tool string, args toolArgs, into any) string {
	r.t.Helper()
	text, bad := r.ask(tool, args)
	if bad {
		r.t.Fatalf("%s %v: %s", tool, args, text)
	}
	if into != nil {
		if err := json.Unmarshal([]byte(text), into); err != nil {
			r.t.Fatal(err)
		}
	}
	return text
}

// fail wants an error that is JSON with a message.
func (r *hideRig) fail(tool string, args toolArgs, words ...string) jsonError {
	r.t.Helper()
	text, bad := r.ask(tool, args)
	var e jsonError
	if err := json.Unmarshal([]byte(text), &e); err != nil || !bad || e.Message == "" {
		r.t.Errorf("%s %v: %q", tool, args, text)
	}
	wantIn(r.t, text, words...)
	return e
}

func (r *hideRig) silent(names ...string) {
	r.t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	listed, _ := json.Marshal(r.tools)
	all := map[string]string{"the list of tools": string(listed), "progress": strings.Join(r.progress, "\n")}
	for tool, s := range r.said {
		all[tool] = s
	}
	for tool, s := range r.failed {
		all[tool+" (failed)"] = s
	}
	for where, s := range all {
		for _, name := range append(names, libraryMark) {
			if i := strings.Index(s, name); i >= 0 {
				r.t.Errorf("%s says %q: …%s…", where, name, s[max(0, i-200):min(len(s), i+80)])
			}
		}
	}
}

func markedDir(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), libraryMark+name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// newMarkedLibrary is a server, a folder of videos and one of torrents that
// belong to one person, beside a catalogue of published scenes. Two scenes are
// imported already.
func newMarkedLibrary(t *testing.T, srv importServer) (*torrentRig, *config.Config) {
	t.Helper()
	t.Setenv("FSS_STASH_API_KEY", "")
	t.Setenv("FSS_COVE_API_TOKEN", "")
	r := newTorrentRig(t, srv)
	r.data, r.dir, r.videos = markedDir(t, "data"), markedDir(t, "torrents"), markedDir(t, "videos")
	lost := shopScene("6", "Lost Day")
	gone := lost.ScrapedAt
	lost.DeletedAt = &gone
	putStudio(t, r.data, shopScene("1", "Market Day"), shopScene("2", "Forest Walk"), shopScene("3", "Letter Home"),
		plainScene("4", "Twice Told"), plainScene("5", "Twice Told"), lost)
	at := func(name string) []srvFile { return []srvFile{far(libraryMark + "dir/" + name)} }
	r.srv.add(srvScene{ID: 1, files: at("Market Day.mp4"), Title: "MARKERtitle", Details: "MARKERdetails", Studio: "MARKERstudio",
		Tags: []string{"MARKERtag"}, Performers: []string{"MARKERperson"}, URLs: []string{"https://old.test/MARKERpage"}})
	r.srv.add(srvScene{ID: 2, files: at("Forest Walk.mp4"), Title: "MARKERbefore"})
	r.srv.add(srvScene{ID: 3, files: at("Letter Home.mp4")})
	r.srv.add(srvScene{ID: 4, files: at("MARKERown.mp4"), Title: "MARKERholiday", Performers: []string{"MARKERperson"}})
	r.srv.add(srvScene{ID: 5, files: at("Twice Told.mp4")})
	r.torrent(1, "MARKERfilm.mp4", "MARKERfilmtitle", "", "MARKERfilmtag")
	putFile(t, r.dir, "MARKERbroken.torrent", []byte("x"))
	r.srv.add(srvScene{ID: 7, files: []srvFile{r.here(1, "MARKERfilm.mp4")}})

	c := r.config()
	c.MCP.IdentifyDirs = map[string]string{"videos": r.videos, "unmounted": filepath.Join(r.videos, "MARKERgone")}
	db := filepath.Join(markedDir(t, "db"), "fss.db")
	c.DB, c.CreatorsDir = &db, markedDir(t, "creators")

	plain := newChangeRig(t, c)
	tool := func(name string) string { return r.srv.name() + "_" + name }
	for _, name := range []string{"Forest", "Letter"} {
		plain.act(tool("import_apply"), toolArgs{"preview_id": plain.previewID(tool("import_preview"), toolArgs{"filter": name})})
	}
	r.change(3, at("MARKERrenamed.mp4"), func(*srvScene) {})
	r.srv.add(srvScene{ID: 8, files: at("MARKERlater.mp4"), Tags: []string{"Shop Category"}})
	return r, c
}

func onBothMarkedLibraries(t *testing.T, test func(t *testing.T, r *torrentRig, c *config.Config)) {
	for _, srv := range []importServer{newStashDB(t), coveDB{newFakeCove(t)}} {
		t.Run(srv.name(), func(t *testing.T) {
			r, c := newMarkedLibrary(t, srv)
			test(t, r, c)
		})
	}
}

func keepTheNetworkOut(t *testing.T) {
	egress, latest := egressURL, fetchLatestRelease
	t.Cleanup(func() { egressURL, fetchLatestRelease = egress, latest })
	egressURL = "http://127.0.0.1:1/zen"
	fetchLatestRelease = func(context.Context) (latestRelease, error) { return latestRelease{}, errors.New(libraryMark) }
}

// published are names that only say something here because a video has them.
var published = []string{"Market Day", "Forest Walk", "Letter Home", "Twice Told", "Pearl Prynne", "Quill Shop", "Shop Tag", "Shop Category"}

// The library tools ask the same with names and without: with them the marker
// is in every answer, which shows that the test looks at the right places.
func TestMCPHideNamesInTheLibraryTools(t *testing.T) {
	keepTheNetworkOut(t)
	onBothMarkedLibraries(t, func(t *testing.T, lib *torrentRig, c *config.Config) {
		putFile(t, lib.videos, "Forest Walk.mp4", []byte("x"))
		putFile(t, lib.videos, "Forest Walk.mkv", []byte("x"))
		putFile(t, lib.videos, "Letter Home.mp4", []byte("x"))
		putFile(t, lib.videos, "Letter Home.nfo", []byte("mine"))
		putFile(t, lib.videos, "Twice Told.mp4", []byte("x"))
		name := func(s string) string { return lib.srv.name() + "_" + s }
		type page struct {
			Total      int
			PreviewID  string
			Stats      map[string]int
			Scenes     []map[string]any
			Entries    []map[string]any
			Files      []map[string]any
			Created    []map[string]any
			Performers []map[string]any
		}
		calls := func(r *hideRig) map[string]page {
			out := map[string]page{}
			get := func(as, tool string, args toolArgs) {
				var p page
				r.get(tool, args, &p)
				out[as] = p
			}
			in := lib.srv.name()
			get("unmatched", name("unmatched"), nil)
			get("import", name("import_preview"), nil)
			get("torrents", name("import_preview"), toolArgs{"torrents": []string{"films"}, "torrent_new_tags": true})
			get("list", name("revert_preview"), nil)
			var ids []string
			for _, s := range out["list"].Scenes {
				ids = append(ids, s["sceneId"].(string))
			}
			ask := toolArgs{"ids": append(ids, "4")}
			if in == "cove" {
				ask["delete_created"] = true
			}
			get("revert", name("revert_preview"), ask)
			get("page", name("revert_preview"), toolArgs{"preview_id": out["revert"].PreviewID, "limit": 1})
			get("identify", identifyPreviewTool, toolArgs{"library": "videos"})
			get("films", identifyPreviewTool, toolArgs{"library": "videos", "torrents": []string{"films"}, "performers_from": in})
			return out
		}
		plain, hidden := newHideRig(t, c, "", false), newHideRig(t, c, "", true)
		a, b := calls(plain), calls(hidden)
		for as, p := range a {
			q := b[as]
			if p.Total == 0 || p.Total != q.Total || len(p.Scenes) != len(q.Scenes) || len(p.Entries) != len(q.Entries) || len(p.Files) != len(q.Files) || len(p.Created) != len(q.Created) {
				t.Errorf("%s: %+v\nhidden: %+v", as, p, q)
			}
			same(t, as+": stats", q.Stats, p.Stats)
		}
		for _, tool := range []string{name("unmatched"), name("import_preview"), name("revert_preview"), identifyPreviewTool} {
			if !strings.Contains(plain.said[tool], libraryMark) {
				t.Errorf("%s: no marker with names shown", tool)
			}
		}
		id := lib.srv.name() + "SceneId"
		if lib.srv.name() == "cove" {
			id = "coveVideoId"
		}
		for i, s := range b["import"].Scenes {
			if p := a["import"].Scenes[i]; s[id] != p[id] || s["status"] != p["status"] || s[id] == nil {
				t.Errorf("import: %v, with names %v", s, p)
			}
		}
		first := b["import"].Scenes[slices.IndexFunc(b["import"].Scenes, func(s map[string]any) bool { return s["status"] == "wouldUpdate" })]
		if fields, _ := first["changes"].(map[string]any); fields["title"] == nil {
			t.Errorf("the names of the fields are missing: %v", first)
		}
		for i, s := range b["revert"].Entries {
			if p := a["revert"].Entries[i]; s["sceneId"] != p["sceneId"] || s["status"] != p["status"] {
				t.Errorf("revert: %v, with names %v", s, p)
			}
			switch s["status"] {
			case "planned":
				if c, _ := s["changes"].([]any); !slices.Contains(c, any("title")) {
					t.Errorf("revert: %v", s)
				}
			case "refused":
				if s["reason"] != "it has another file than the changelog recorded" {
					t.Errorf("revert: %v", s)
				}
			}
		}
		for i, f := range b["identify"].Files {
			p := a["identify"].Files[i]
			if f["id"] != planFileID(p["file"].(string)) || f["status"] != p["status"] || p["status"] == "skipped" && f["skipReason"] == nil {
				t.Errorf("identify: %v, with names %v", f, p)
			}
		}
		hidden.silent(published...)
	})
}

func TestMCPHideNamesInTheCatalogueTools(t *testing.T) {
	onBothMarkedLibraries(t, func(t *testing.T, lib *torrentRig, c *config.Config) {
		ask := func(r *hideRig) {
			in := lib.srv.name()
			r.get(catalogGapsTool, toolArgs{"in": in, "from_studio": []string{shopURL}, "whole_library": true}, nil)
			r.get(catalogGapsTool, toolArgs{"in": in, "from_performer": []string{"Pearl Prynne"}}, nil)
			r.get(catalogGapsTool, toolArgs{"in": in, "from_studio": []string{"Quill Shop"}, "not_linked": true}, nil)
			r.get(catalogDatesTool, toolArgs{"in": in, "whole_library": true}, nil)
			r.get(findStoresTool, toolArgs{"in": in, "min_videos": 1}, nil)
		}
		plain, hidden := newHideRig(t, c, "", false), newHideRig(t, c, "", true)
		ask(plain)
		ask(hidden)
		for _, tool := range []string{catalogGapsTool, catalogDatesTool, findStoresTool} {
			if !strings.Contains(plain.said[tool], libraryMark) {
				t.Errorf("%s: no marker with names shown", tool)
			}
		}
		hidden.silent("Forest Walk", "Letter Home") // Market Day is missing for one of the questions
		if !strings.Contains(hidden.said[catalogGapsTool], "Lost Day") {
			t.Error("a work that is not there lost its title")
		}
	})
}

func TestMCPHideNamesCatalogueEntries(t *testing.T) {
	f := newCatFixture(t)
	for _, server := range catServers {
		r := newHideRig(t, f.cfg, "", true)
		var gaps catalogGapsPage
		r.get(catalogGapsTool, toolArgs{"in": server, "from_creator": []string{"Jane Roe"}}, &gaps)
		wantLines(t, server, brief(&gaps.catalogGapsResult), []string{
			"missing Winter Walk Part 1 [] ()", "missing Half Gone Story [] ()", "gone Lost Forever [] ()",
			"uncertain  [] (4) hidden_title", "uncertain  [] (3) duration_differs", "local_only  [4] ()",
			"owned  [2] ()", "owned  [5] ()", "owned  [1] ()",
		})
		for _, e := range gaps.Entries {
			if len(e.Listings) > 0 != (e.Bucket == bucketMissing || e.Bucket == bucketGone) {
				t.Errorf("%s: %+v", server, e)
			}
		}
		if len(gaps.Notices) != 2 || len(gaps.Stores) != 3 || !strings.Contains(gaps.Notices[0], catNever) {
			t.Errorf("%s: %q %+v", server, gaps.Notices, gaps.Stores)
		}
		var dates catalogDatesPage
		r.get(catalogDatesTool, toolArgs{"in": server, "whole_library": true, "one_day": true}, &dates)
		if len(dates.Videos) == 0 || dates.Videos[0].ID == "" || dates.Videos[0].Status == "" || len(dates.Videos[0].Dates) == 0 || dates.Videos[0].Dates[0].Date == "" {
			t.Errorf("%s: %+v", server, dates.Videos)
		}
		var stores catalogStoresResult
		r.get(findStoresTool, toolArgs{"in": server, "min_videos": 1}, &stores)
		if len(stores.Performers) == 0 || stores.Performers[0].ID == "" || len(stores.Performers[0].Pages) == 0 || stores.Performers[0].Pages[0].Status == "" {
			t.Errorf("%s: %+v", server, stores.Performers)
		}
		for _, tool := range []string{catalogDatesTool, findStoresTool} {
			wantAbsent(t, tool, r.said[tool], "Garden", "Winter", "Jane Roe", "shop.test/studio/077", ".mp4")
		}
		r.silent("a1.mp4", "Old Name", "Holiday", "Youre my garden", "Mary Major")
	}
}

func wantAbsent(t *testing.T, what, text string, words ...string) {
	t.Helper()
	for _, w := range words {
		if strings.Contains(text, w) {
			t.Errorf("%s has %q: %s", what, w, text)
		}
	}
}

// Names must not be found by guessing either.
func TestMCPHideNamesRefusesSearches(t *testing.T) {
	onBothMarkedLibraries(t, func(t *testing.T, lib *torrentRig, c *config.Config) {
		r := newHideRig(t, c, "", true)
		in := lib.srv.name()
		for tool, args := range map[string][]string{
			in + "_unmatched": {"performer", "studio", "filter"}, in + "_import_preview": {"filter"},
			in + "_revert_preview": {"filter"}, findStoresTool: {"performer"},
		} {
			for _, arg := range args {
				hit := r.fail(tool, toolArgs{arg: "MARKERperson"}, codeInvalidArgs, arg, "hide_names")
				miss := r.fail(tool, toolArgs{arg: "nobody"})
				if hit != miss {
					t.Errorf("%s %s: %+v and %+v", tool, arg, hit, miss)
				}
				if props := readSchema(t, r.tools[tool].InputSchema).Properties; props[arg] != nil || len(props) == 0 {
					t.Errorf("%s offers %s", tool, arg)
				}
			}
			empty := toolArgs{args[0]: ""}
			if tool == findStoresTool {
				empty["in"] = in
			}
			r.get(tool, empty, nil)
		}
		r.silent()
	})
}

// Errors of every tool that can name something, from a server that puts names
// into its own and from files that cannot be read.
func TestMCPHideNamesInErrors(t *testing.T) {
	keepTheNetworkOut(t)
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"message":"MARKERserver","errors":[{"message":"MARKERserver"}]}`)
	}))
	defer bad.Close()
	onBothMarkedLibraries(t, func(t *testing.T, lib *torrentRig, c *config.Config) {
		in := lib.srv.name()
		name := func(s string) string { return in + "_" + s }
		r := newHideRig(t, c, "", true)
		r.fail(identifyPreviewTool, nil, "library is required", "unmounted, videos")
		r.fail(identifyPreviewTool, toolArgs{"library": "unmounted"}, "is it mounted?")
		r.fail(identifyPreviewTool, toolArgs{"library": "nope"}, `unknown library \"nope\"`)
		r.fail(identifyPreviewTool, toolArgs{"library": "videos", "from_studio": []string{"Nobody"}}, "no scenes matched from_studio")
		r.fail(name("import_preview"), toolArgs{"from_performer": []string{"Nobody"}}, "no scenes matched from_performer")
		r.fail(name("import_preview"), toolArgs{"fields": []string{"colour"}}, "colour")
		r.fail(name("import_preview"), toolArgs{"db_torrents": true}, "db_torrents needs a database")
		r.fail(name("import_preview"), toolArgs{"torrents": []string{"x"}}, "choose one of films")
		r.fail(name("import_preview"), toolArgs{"status": []string{"done"}}, "unknown status")
		r.fail(name("revert_preview"), toolArgs{"ids": []string{"x/y"}}, "is not the id of a scene")
		r.fail(name("revert_preview"), toolArgs{"preview_id": "nope"}, "no preview")
		r.fail(name("unmatched"), toolArgs{"limit": 501}, "limit must be 0")
		r.fail(catalogGapsTool, toolArgs{"in": in}, "choose whose catalogue: from_studio, from_performer or from_creator")
		r.fail(catalogGapsTool, toolArgs{"in": "plex", "from_studio": []string{"x"}}, "in must be stash or cove")
		r.fail(findStoresTool, toolArgs{"in": in, "min_videos": -1}, "min_videos must be")
		r.fail("list_studios", nil, "no database exists yet")
		r.fail("find_scenes", toolArgs{"since": "soon"}, "since: ", "is not a date")
		r.fail("compare_creator", toolArgs{"from_creator": []string{"Nobody"}}, "no creator matches", "Nobody")
		r.fail(listForgottenTool, toolArgs{"offset": -1}, "offset must not be negative")
		r.fail(jobStatusTool, toolArgs{"id": "x"}, "no job")
		r.fail(stopJobTool, toolArgs{"id": "x"}, "no job")
		for _, tool := range []string{identifyApplyTool, stashApplyTool, coveApplyTool, stashRevertTool, coveRevertTool} {
			if r.tools[tool] != nil {
				t.Errorf("%s is offered", tool)
			}
			r.fail(tool, toolArgs{"preview_id": "x"}, "hide_names")
		}
		r.fail("no_such_tool", nil)
		if text, isErr := r.ask(name("unmatched"), toolArgs{"MARKERarg": 1}); !isErr {
			t.Errorf("an unknown argument: %s", text)
		}
		delete(r.failed, name("unmatched")) // repeats the argument, which is the client's own
		r.silent()

		// A server that fails, and a store that cannot be read.
		d := *c
		d.Stash.URL, d.Cove.URL, d.OutDir = bad.URL, bad.URL, markedDir(t, "broken")
		putFile(t, d.OutDir, "MARKERscenes.json", []byte("{"))
		putFile(t, d.OutDir, map[string]string{"stash": stashChangelogName, "cove": coveChangelogName}[in], []byte("{MARKER"))
		putFile(t, filepath.Dir(*c.DB), "fss.db", []byte("MARKER no database"))
		s := newHideRig(t, &d, "", true)
		s.fail(name("unmatched"), nil)
		s.fail(name("import_preview"), nil)
		s.fail(name("import_preview"), toolArgs{"torrents": []string{"films"}})
		s.fail(name("revert_preview"), nil)
		s.fail(name("revert_preview"), toolArgs{"ids": []string{"1"}})
		s.fail(catalogGapsTool, toolArgs{"in": in, "from_performer": []string{"x"}})
		s.fail(catalogDatesTool, toolArgs{"in": in, "whole_library": true})
		s.fail(findStoresTool, toolArgs{"in": in})
		s.fail(identifyPreviewTool, toolArgs{"library": "videos"})
		s.ask("find_scenes", nil)
		s.fail("compare_creator", nil)
		s.fail("list_studios", nil)
		s.fail(forgetPreviewTool, toolArgs{"studios": []string{shopURL}})
		s.ask(listForgottenTool, nil)
		s.fail(restoreTool, toolArgs{"trash": "20260101T000000Z"})
		s.get("doctor", nil, nil)
		s.get("version", nil, nil)
		s.silent()
	})
}

// The tools about the store, with a database and creators in marked places.
func TestMCPHideNamesInTheStoreTools(t *testing.T) {
	keepTheNetworkOut(t)
	forgetEnv(t)
	root := forgetTrashRoot()
	forgetTrashRoot = func() string { return filepath.Join(root, "MARKERtrash") }
	db := filepath.Join(markedDir(t, "db"), "fss.db")
	seedForgetDB(t, db)
	c := config.Defaults()
	allowAll(c)
	c.OutDir, c.DB, c.CreatorsDir = markedDir(t, "out"), &db, markedDir(t, "creators")
	c.Stash.URL, c.Cove.URL = "http://127.0.0.1:1/MARKERstash", "http://127.0.0.1:1/MARKERcove"
	putFile(t, c.CreatorsDir, "MARKERfile.yaml", []byte("name: Jane Roe\nstores:\n  - url: "+targetURL+"\n    note: MARKERnote\n  - url: "+keeperURL+"\n"))

	r := newHideRig(t, c, db, true)
	r.get("check_url", toolArgs{"url": targetURL}, nil)
	r.get("list_scrapers", toolArgs{"match": "mcps"}, nil)
	r.get("doctor", nil, nil)
	r.get("version", nil, nil)
	wantIn(t, r.get("find_scenes", toolArgs{"brief": false}, nil), `"kind":"db"`, `"title":`, targetURL)
	wantIn(t, r.get("list_studios", nil, nil), targetURL, keeperURL)
	wantIn(t, r.get("list_creators", nil, nil), "Jane Roe", targetURL)
	r.get("compare_creator", nil, nil)
	r.get("compare_creator", toolArgs{"from_creator": []string{"Jane Roe"}, "exclusives": true}, nil)
	r.fail("scrape", toolArgs{"creators": []string{"Nobody"}}, "no creator matches")

	var p forgetPreviewResult
	r.get(forgetPreviewTool, toolArgs{"studios": []string{targetURL}}, &p)
	r.get(forgetPreviewTool, toolArgs{"preview_id": p.PreviewID}, nil)
	if p.Total != 1 || p.Studios[0].URL != targetURL || p.Totals.Studios != 1 || p.Store.Kind != "sqlite" {
		t.Errorf("%+v", p)
	}
	var out changeOutput
	r.get(forgetTool, toolArgs{"preview_id": p.PreviewID, "only": []string{targetURL}}, &out)
	if e := out.Job.Change.Entries; len(e) != 1 || e[0].ID != targetURL || e[0].Status != forgetRemoved || out.Job.Change.Trash == "" {
		t.Errorf("%+v", out.Job.Change)
	}
	var list listForgottenResult
	r.get(listForgottenTool, nil, &list)
	if len(list.Studios) != 1 || list.Studios[0].Trash != out.Job.Change.Trash {
		t.Fatalf("%+v", list)
	}
	r.fail(restoreTool, toolArgs{"trash": "20010101T000000Z"}, "no trash folder")
	r.fail(restoreTool, toolArgs{"trash": list.Studios[0].Trash, "studios": []string{"https://other.test/x"}}, "it does not hold")
	r.get(restoreTool, toolArgs{"trash": list.Studios[0].Trash, "studios": []string{targetURL}, "background": true}, &out)
	var st jobStatusResult
	r.get(jobStatusTool, toolArgs{"id": out.Job.ID, "wait_seconds": 25}, &st)
	if st.Job.State != jobDone || st.Job.Change.Entries[0].Status != forgetRestored {
		t.Errorf("%+v", st.Job)
	}
	wantIn(t, r.get(jobStatusTool, nil, nil), restoreTool, forgetTool)
	r.get(stopJobTool, toolArgs{"id": out.Job.ID}, nil)
	r.silent()
}

func TestMCPHideNamesInScrapes(t *testing.T) {
	site, db := discoverSite(t, true)
	c := newJobsConfig(t)
	allowAll(c)
	c.DB, c.Delay = &db, 500
	c.OutDir = markedDir(t, "out")
	r := newHideRig(t, c, "", true)
	var out scrapeOutput
	r.get("scrape", toolArgs{"urls": []string{mcpsPrefix + "hidden"}}, &out)
	if out.Summary.Saved != 1 || out.Targets[0].URL != mcpsPrefix+"hidden" || out.Targets[0].ScenesSaved != 2 {
		t.Errorf("%+v", out)
	}
	<-r.heard
	if r.progress[0] != mcpsPrefix+"hidden saved (2 scenes saved)" {
		t.Errorf("progress %q", r.progress)
	}
	var p marketplacePreviewOutput
	r.get(marketplacePreviewTool, toolArgs{"url": site.root()}, &p)
	r.get(marketplacePreviewTool, toolArgs{"preview_id": p.Preview.PreviewID, "limit": 1}, nil)
	r.get(marketplaceScrapeTool, toolArgs{"preview_id": p.Preview.PreviewID, "limit": 1}, &out)
	var st jobStatusResult
	r.get(jobStatusTool, toolArgs{"id": out.Job.ID, "wait_seconds": 25}, &st)
	if st.Job.State != jobDone || len(st.Job.MarketplaceScrape.Targets) != 1 {
		t.Errorf("%+v", st.Job)
	}
	r.fail("scrape", toolArgs{"urls": []string{site.root()}}, "whole marketplace")
	r.fail("scrape", nil, "name at least one in urls or creators")

	// A folder below a file cannot be made, and the error names it.
	d := *c
	d.DB, d.OutDir = nil, filepath.Join(putFile(t, markedDir(t, "a"), "MARKERfile", nil), "out")
	s := newHideRig(t, &d, "", true)
	s.fail("scrape", toolArgs{"urls": []string{mcpsPrefix + "unwritable"}}, "mcp.hide_names")
	s.get("scrape", toolArgs{"urls": []string{mcpsPrefix + "unwritable"}, "background": true}, &out)
	s.get(jobStatusTool, toolArgs{"id": out.Job.ID, "wait_seconds": 25}, &st)
	if st.Job.State != jobFailed || !strings.Contains(st.Job.Error.Message, "mcp.hide_names") {
		t.Errorf("%+v", st.Job)
	}
	r.silent()
	s.silent()
}

// What went wrong at a public site is no secret.
func TestMCPHideNamesKeepsErrorsOfSites(t *testing.T) {
	registerCanaries()
	c := newJobsConfig(t)
	r := newHideRig(t, c, "", true)
	r.get(testScraperTool, toolArgs{"url": canaryURL, "scenes": 3}, nil)
	e := r.fail(testScraperTool, toolArgs{"url": canaryDeadURL}, "video grid not found", `"canary":{`)
	if e.Code != codeParse {
		t.Errorf("%+v", e)
	}
	r.fail(testScraperTool, toolArgs{"url": "https://nobody-scrapes-this.example"}, "no scraper handles")
	r.fail("detect_platform", toolArgs{"url": "http://127.0.0.1:1/x"}, codeTransport, "127.0.0.1")
}

// A tool without rules is neither listed nor run, and a field without a
// decision does not leave.
func TestMCPHideForgottenDecisions(t *testing.T) {
	type out struct {
		Known, New string
		Deep       struct{ New string }
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "x", Version: "0"}, nil)
	ran := false
	add := func(name string) {
		mcp.AddTool(s, &mcp.Tool{Name: name}, func(ctx context.Context, req *mcp.CallToolRequest, in struct {
			Fail bool `json:"fail,omitempty"`
		}) (*mcp.CallToolResult, out, error) {
			ran = true
			if token := req.Params.GetProgressToken(); token != nil {
				_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{ProgressToken: token, Message: "read MARKERname", Progress: 1})
			}
			if in.Fail {
				return nil, out{}, fmt.Errorf("no JSON about MARKERname")
			}
			var o out
			o.Known, o.New, o.Deep.New = "yes", "MARKERname", "MARKERname"
			return nil, o, nil
		})
	}
	add("ruled")
	add("unruled")
	g := &mcpGate{log: io.Discard, hide: map[string]*hideRules{"ruled": {args: []string{"fail"}, result: &hideNode{}, failure: &hideNode{}}}}
	g.hide["ruled"].result.read(": Known")
	g.hide["ruled"].failure.read(": code ~message")
	g.install(s)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := s.Connect(t.Context(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ss.Close() }()
	r := &hideRig{t: t, said: map[string]string{}, failed: map[string]string{}, heard: make(chan struct{}, 10)}
	r.cs, err = mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, n *mcp.ProgressNotificationClientRequest) {
			r.mu.Lock()
			r.progress = append(r.progress, n.Params.Message)
			r.mu.Unlock()
			r.heard <- struct{}{}
		},
	}).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.cs.Close() }()
	r.tools = offeredTools(t, r.cs)
	if len(r.tools) != 1 || r.tools["ruled"] == nil {
		t.Errorf("listed: %v", r.tools)
	}
	r.fail("unruled", nil, "hide_names")
	if ran {
		t.Error("a tool without rules ran")
	}
	if got := r.get("ruled", nil, nil); got != `{"Known":"yes"}` {
		t.Errorf("got %s", got)
	}
	r.fail("ruled", toolArgs{"fail": true})
	<-r.heard
	<-r.heard
	r.silent()
	if len(r.progress) != 2 || r.progress[0] != "" {
		t.Errorf("progress %q", r.progress)
	}
}

// Where a text leaves in other words, what is dropped can be anything.
func TestMCPHideTexts(t *testing.T) {
	fill := map[string]string{
		"n": "3", "url": "https://shop.test/x", "urls": "https://shop.test/x, https://shop.test/y and 4 more", "id": "tag", "ids": "limit, offset",
		"field": "title, date", "fixed": "words", "arg": "asked", "...": "MARKER one\nMARKER; two => x", "trash": "20260102T030405Z",
		"described": "; described by its file name only", "nostored": ", and no stored scene fits its name", "uses": "2 video(s), 3 tag(s)",
		"version": "v1.2.3", "flags": "\n    https://shop.test/x: fell", "folders": "a, b", "explained": "",
	}
	f := hideFilter{texts: []string{"asked"}}
	for _, rule := range mcpTexts {
		pattern, instead, changes := strings.Cut(rule, " => ")
		text := hideHoleRe.ReplaceAllStringFunc(pattern, func(h string) string { return fill[strings.Trim(h, "{}")] })
		got, ok := f.text(text)
		if !ok || strings.Contains(got, libraryMark) || !changes && got != text || changes && strings.Contains(instead, "${") {
			t.Errorf("%q\n leaves as %q, %v", text, got, ok)
		}
		if strings.Contains(pattern, "{arg}") {
			if got, ok := (hideFilter{}).text(strings.ReplaceAll(text, "asked", "MARKERname")); ok && strings.Contains(got, libraryMark) {
				t.Errorf("%q repeats what nobody asked for", got)
			}
		}
	}
	for _, s := range []string{"MARKERname", "MARKERname saved", "unknown thing", "same name and size: MARKERname", ""} {
		if got, ok := f.text(s); ok {
			t.Errorf("%q leaves as %q", s, got)
		}
	}
	for code := range map[string]bool{codeError: true, codeInvalidArgs: true, "later": true} {
		if s := hiddenMessage(code, 0); !strings.Contains(s, "mcp.hide_names") {
			t.Errorf("%s: %q", code, s)
		}
	}
}

// An error of a disk can look like one of a site. Its path must not leave.
func TestMCPHideErrorsOfSitesWithPaths(t *testing.T) {
	n := &hideNode{}
	n.read("{code=transport,parse}: ^message\n: code ~message")
	for message, leaves := range map[string]bool{
		"parse: https://shop.test/a/b: no </script> found":         true,
		`Get "https://shop.test/a": dial tcp 127.0.0.1:1: refused`: true,
		"HTTP 503": true,
		"mkdir /data/MARKERname: not a directory":      false,
		`open C:\MARKERname\x.json: Access is denied.`: false,
		`open \\nas\MARKERname: no route to host`:      false,
		"open ~/MARKERname":                            false,
		`stat "/MARKERname"`:                           false,
		"file:///MARKERname":                           false,
	} {
		for code, open := range map[string]bool{codeTransport: true, codeParse: true, codeError: false} {
			out, _ := hideFilter{}.keep(n, map[string]any{"code": code, "message": message})
			got, _ := out.(map[string]any)["message"].(string)
			if (got == message) != (leaves && open) || got == "" {
				t.Errorf("%s: %q leaves as %q", code, message, got)
			}
		}
	}
}

// Without the setting the server and its list of tools are as they were.
func TestMCPHideNamesIsOffByDefault(t *testing.T) {
	c, sceneDB := everyToolConfig(t)
	plain := newHideRig(t, c, sceneDB, false)
	if len(plain.tools) != len(mcpToolNames) {
		t.Errorf("%d tools", len(plain.tools))
	}
	for name, tool := range plain.tools {
		if strings.Contains(tool.Description, "hide_names") {
			t.Errorf("%s speaks of hidden names", name)
		}
	}
	hidden := newHideRig(t, c, sceneDB, true)
	for name, tool := range hidden.tools {
		if mcpHide[name].library != strings.Contains(tool.Description, "mcp.hide_names") {
			t.Errorf("%s: %s", name, tool.Description)
		}
		wantAbsent(t, name, tool.Description, "_apply", "stash_revert,", "cove_revert,")
	}
}

func TestMCPHideNamesFlagAndConfig(t *testing.T) {
	cmd := func(args ...string) *config.Config {
		c := *mcpCmd
		c.ResetFlags()
		addMCPFlags(&c)
		if err := c.ParseFlags(args); err != nil {
			t.Fatal(err)
		}
		return mcpConfig(&c, &config.Config{})
	}
	if cmd().MCP.HideNames || !cmd("--hide-names").MCP.HideNames {
		t.Error("the flag does not switch it on")
	}
	c := *mcpCmd
	c.ResetFlags()
	addMCPFlags(&c)
	if err := c.ParseFlags([]string{"--hide-names=false"}); err != nil {
		t.Fatal(err)
	}
	on := &config.Config{MCP: config.MCPConfig{HideNames: true}}
	if !mcpConfig(&c, on).MCP.HideNames {
		t.Error("the flag switched the setting off")
	}
	if hiddenApplyNotice(on) != "" || hiddenApplyNotice(&config.Config{MCP: config.MCPConfig{Allow: []string{"apply"}}}) != "" {
		t.Error("a notice without both settings")
	}
	on.MCP.Allow = []string{"forget", "apply"}
	notice := hiddenApplyNotice(on)
	for _, tool := range []string{identifyApplyTool, stashApplyTool, coveApplyTool, stashRevertTool, coveRevertTool} {
		if !regexp.MustCompile(`\b` + tool + `\b`).MatchString(notice) {
			t.Errorf("no %s in %q", tool, notice)
		}
	}
	wantAbsent(t, "the notice", notice, "forget", "_preview")
}
