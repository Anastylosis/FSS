package cmd

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
)

// connectMCPDB is connectMCP for a server started with --db; "" is one without.
func connectMCPDB(t *testing.T, c *config.Config, sceneDB string) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := newMCPServerDB(c, sceneDB).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// mcpTorrentRig is a torrentRig whose config the MCP server uses too: the
// folder of torrents is "films", that of videos "movies", and the stored scenes
// are in out_dir and in db.
type mcpTorrentRig struct {
	*torrentRig
	mcp    *mcpFixture
	db     string
	server *mcpFixture // started with --db
}

func (r *mcpTorrentRig) preview() string { return r.srv.name() + "_import_preview" }

// newMCPTorrentRig holds one scene for each status a dry run can list.
func newMCPTorrentRig(t *testing.T, srv importServer) *mcpTorrentRig {
	t.Helper()
	t.Setenv("FSS_STASH_API_KEY", "")
	t.Setenv("FSS_COVE_API_TOKEN", "")
	t.Setenv("PATH", "") // without ffprobe
	videos, torrents, stored := joinedFixture(t)
	r := newTorrentRig(t, srv) // the fixture took the config away
	r.videos, r.dir, r.data = videos, torrents, filepath.Dir(stored)
	putFile(t, torrents, "zz.torrent", []byte("d8:announce"))
	srv.know("tag", "Red Hair")
	srv.know("performer", "Hester Prynne", "Lady Scarlet")
	for i, name := range []string{"exact.mp4", "renamed.mp4", "0042.mp4", "Market Day.mp4", "Twin Title.mp4", "unknown.mp4", "double.mp4"} {
		size := int64(3 * testPiece)
		if i == 3 || i == 4 {
			size = 6
		}
		srv.add(srvScene{ID: i + 1, files: []srvFile{{filepath.Join(videos, name), size, 600}}})
	}
	srv.add(srvScene{ID: 8, files: []srvFile{far("strange name.mp4")}})
	srv.add(srvScene{
		ID: 9, files: []srvFile{far("exact.mp4")}, Title: "Mine", Details: "Mine", Date: "2020-01-01", Studio: "Mine",
		Performers: []string{"Hester Prynne"}, Tags: []string{"Red Hair"}, URLs: []string{"https://mine.test/1"},
	})

	c := config.Defaults()
	c.OutDir = r.data
	c.Stash.URL, c.Cove.URL = srv.http().URL, srv.http().URL
	c.MCP.TorrentDirs = map[string]string{"films": torrents, "gone": filepath.Join(t.TempDir(), "gone"), "file": stored}
	c.MCP.IdentifyDirs = map[string]string{"movies": videos}
	db := newDB(t)
	mustFSS(t, "import", "--db="+db, stored)
	good := t.TempDir()
	for _, p := range globAll(t, torrents) {
		if filepath.Base(p) != "zz.torrent" {
			putFile(t, good, filepath.Base(p), []byte(readText(t, torrents, filepath.Base(p))))
		}
	}
	keep(t, db, good)
	return &mcpTorrentRig{
		torrentRig: r, db: db,
		mcp:    &mcpFixture{cfg: c, session: connectMCPDB(t, c, "")},
		server: &mcpFixture{cfg: c, session: connectMCPDB(t, c, db)},
	}
}

func onBothMCPServers(t *testing.T, test func(t *testing.T, r *mcpTorrentRig)) {
	t.Helper()
	for _, make := range []func(t *testing.T) importServer{
		func(t *testing.T) importServer { return newStashDB(t) },
		func(t *testing.T) importServer { return coveDB{newFakeCove(t)} },
	} {
		srv := make(t)
		t.Run(srv.name(), func(t *testing.T) { test(t, newMCPTorrentRig(t, srv)) })
	}
}

// likeCLI removes what a preview adds to the result of its command.
func likeCLI(m map[string]any) map[string]any {
	for _, k := range []string{"total", "offset", "limit", "count", "hasMore", "library", "omitted", "truncated"} {
		delete(m, k)
	}
	return m
}

func cliResult(t *testing.T, args ...string) map[string]any {
	t.Helper()
	out, stderr, err := fssRun(t, append(args, "--format", "json")...)
	if err != nil {
		t.Fatalf("%v: %v\n%s%s", args, err, out, stderr)
	}
	var env struct{ Result map[string]any }
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	return env.Result
}

func TestMCPTorrentPreviewsEqualTheCLI(t *testing.T) {
	type args = map[string]any
	films := []string{"films"}
	onBothMCPServers(t, func(t *testing.T, r *mcpTorrentRig) {
		imp := []string{r.srv.name(), "import", "--url", r.srv.http().URL}
		identify := []string{"identify", r.videos}
		writeCfg := func() { // for --performers-from
			if _, _, err := r.identify(); err != nil {
				t.Fatal(err)
			}
		}
		writeCfg()
		for name, tc := range map[string]struct {
			server bool
			tool   string
			args   args
			cli    []string
		}{
			"import, torrents alone":  {false, r.preview(), args{"torrents": films}, append(imp, "--torrents", r.dir)},
			"import, named twice":     {false, r.preview(), args{"torrents": []string{"films", "films"}}, append(imp, "--torrents", r.dir)},
			"import, new tags":        {false, r.preview(), args{"torrents": films, "torrent_new_tags": true}, append(imp, "--torrents", r.dir, "--torrent-new-tags")},
			"import, fields":          {false, r.preview(), args{"torrents": films, "fields": []string{"title", "cover"}, "filter": "exact", "top": 1}, append(imp, "--torrents", r.dir, "--fields", "title,cover", "--filter", "exact", "--top", "1")},
			"import, with JSON":       {false, r.preview(), args{"torrents": films, "with_stored_scenes": true}, append(imp, "--torrents", r.dir, "--dir", r.data)},
			"import, with a filter":   {false, r.preview(), args{"torrents": films, "with_stored_scenes": true, "from_performer": []string{"Pearl Prynne"}}, append(imp, "--torrents", r.dir, "--dir", r.data, "--from-performer", "Pearl Prynne")},
			"import, alone on --db":   {true, r.preview(), args{"torrents": films}, append(imp, "--torrents", r.dir)},
			"import, with --db":       {true, r.preview(), args{"torrents": films, "with_stored_scenes": true}, append(imp, "--torrents", r.dir, "--db="+r.db)},
			"import, db torrents":     {true, r.preview(), args{"db_torrents": true, "torrent_new_tags": true}, append(imp, "--db="+r.db, "--db-torrents", "--torrent-new-tags")},
			"import, both":            {true, r.preview(), args{"db_torrents": true, "torrents": films}, append(imp, "--db="+r.db, "--db-torrents", "--torrents", r.dir)},
			"import, without":         {true, r.preview(), nil, append(imp, "--db="+r.db)},
			"identify, alone":         {false, identifyPreviewTool, args{"torrents": films}, append(identify, "--torrents", r.dir)},
			"identify, with JSON":     {false, identifyPreviewTool, args{"torrents": films, "with_stored_scenes": true}, append(identify, "--torrents", r.dir, "--dir", r.data)},
			"identify, performers":    {false, identifyPreviewTool, args{"torrents": films, "performers_from": r.srv.name()}, append(identify, "--torrents", r.dir, "--performers-from", r.srv.name())},
			"identify, --db":          {true, identifyPreviewTool, nil, append(identify, "--db="+r.db)},
			"identify, --db and both": {true, identifyPreviewTool, args{"torrents": films, "with_stored_scenes": true}, append(identify, "--torrents", r.dir, "--db="+r.db)},
			"identify, --db and performers": {true, identifyPreviewTool, args{"performers_from": r.srv.name()},
				append(identify, "--db="+r.db, "--performers-from", r.srv.name())},
		} {
			f := r.mcp
			if tc.server {
				f = r.server
			}
			in := args{"limit": pageMaxLimit}
			maps.Copy(in, tc.args)
			got := map[string]any{}
			f.callOK(t, tc.tool, in, &got)
			want := cliResult(t, slices.Clone(tc.cli)...)
			same(t, name, likeCLI(got), want)
			if s, ok := want["scenes"].([]any); ok && len(s) == 0 {
				t.Errorf("%s: no scene is listed, so this proves nothing", name)
			}
		}
		same(t, "writes", r.tr.writes(), 0)
	})
}

func TestMCPTorrentPreviewPages(t *testing.T) {
	onBothMCPServers(t, func(t *testing.T, r *mcpTorrentRig) {
		for _, tool := range []string{r.preview(), identifyPreviewTool} {
			page := func(args map[string]any) mcpPage {
				t.Helper()
				var p mcpPage
				args["torrents"] = []string{"films"}
				r.mcp.callOK(t, tool, args, &p)
				return p
			}
			ids, statuses := page(map[string]any{"limit": pageMaxLimit}).entries()
			var paged []string
			for offset := 0; ; {
				p := page(map[string]any{"limit": 2, "offset": offset})
				got, _ := p.entries()
				paged = append(paged, got...)
				if offset += p.Count; !p.HasMore || p.Count == 0 {
					break
				}
			}
			same(t, tool+": entries over all pages", paged, ids)
			if n := len(slices.Compact(slices.Sorted(slices.Values(ids)))); n != len(ids) || n == 0 {
				t.Errorf("%s: %d entries, %d of them different", tool, len(ids), n)
			}
			valid := identifyPreviewStatuses
			if tool != identifyPreviewTool {
				valid = importTorrentStatuses
			}
			if got := slices.Compact(slices.Sorted(slices.Values(statuses))); !slices.Equal(got, valid) {
				t.Errorf("%s lists the statuses %v, want every one of %v", tool, got, valid)
			}
			for _, status := range valid {
				want := 0
				for _, s := range statuses {
					if s == status {
						want++
					}
				}
				p := page(map[string]any{"status": []string{status}})
				if _, got := p.entries(); p.Total != want || slices.ContainsFunc(got, func(s string) bool { return s != status }) {
					t.Errorf("%s %s: total %d, listed %v; want %d", tool, status, p.Total, got, want)
				}
			}
		}
		je := errorCodeOf(t, r.mcp.call(t, r.preview(), map[string]any{"status": []string{"skipped"}}))
		if je.Code != codeInvalidArgs || !strings.Contains(je.Message, "valid: ambiguous, wouldUpdate)") {
			t.Errorf("a torrent status without torrents: %+v", je)
		}
	})
}

func TestMCPTorrentArgumentRules(t *testing.T) {
	type args = map[string]any
	films := []string{"films"}
	long := strings.Repeat("a", 5000)
	onBothMCPServers(t, func(t *testing.T, r *mcpTorrentRig) {
		requests := len(r.tr.keys)
		both := []string{r.preview(), identifyPreviewTool}
		for _, tc := range []struct {
			tools []string
			args  args
			want  string
		}{
			{both, args{"torrents": films, "from_studio": []string{"x"}}, "from_studio only applies to stored scenes: with torrents, it needs with_stored_scenes"},
			{both, args{"torrents": films, "from_performer": []string{"x"}}, "from_performer only applies"},
			{both, args{"torrents": films, "from_creator": []string{"x"}}, "from_creator only applies"},
			{both, args{"torrents": films, "include_deleted": true}, "include_deleted only applies"},
			{both, args{"torrents": []string{"films", "gone"}}, `torrent folder "gone"`},
			{both, args{"torrents": []string{"gone"}}, "mcp.torrent_dirs.gone"},
			{both, args{"torrents": []string{"file"}}, "is not a directory (mcp.torrent_dirs.file)"},
			{both, args{"torrents": []string{""}}, `unknown torrent folder "": choose one of file, films, gone`},
			{both, args{"torrents": []string{".."}}, "unknown torrent folder"},
			{both, args{"torrents": []string{"films/.."}}, "unknown torrent folder"},
			{both, args{"torrents": []string{r.dir}}, "unknown torrent folder"},
			{both, args{"torrents": []string{"FILMS"}}, "unknown torrent folder"},
			{both, args{"torrents": []string{"movies"}}, "unknown torrent folder"},
			{both, args{"torrents": []string{long}}, "unknown torrent folder"},
			{both[:1], args{"torrent_new_tags": true}, "torrent_new_tags needs torrents or db_torrents"},
			{both[:1], args{"db_torrents": true}, "db_torrents needs a database"},
			{both[:1], args{"db_torrents": true, "torrents": films}, "db_torrents needs a database"},
			{both[1:], args{"performers_from": "plex", "torrents": films}, "performers_from must be stash or cove"},
			{both[1:], args{"performers_from": r.srv.name()}, "performers_from needs torrents"},
		} {
			for _, tool := range tc.tools {
				je := errorCodeOf(t, r.mcp.call(t, tool, tc.args))
				if je.Code != codeInvalidArgs || !strings.Contains(je.Message, tc.want) || strings.Contains(je.Message, "--torrent") || len(je.Message) > 1000 {
					t.Errorf("%s %.80v: %.300s, want %q", tool, tc.args, je.Message, tc.want)
				}
			}
		}
		same(t, "requests", len(r.tr.keys), requests)

		// A database without torrent data.
		plain := putDB(t, shopScene("1", "Market Day"))
		f := &mcpFixture{session: connectMCPDB(t, r.mcp.cfg, plain)}
		for tool, args := range map[string]args{r.preview(): {"db_torrents": true}, identifyPreviewTool: {"performers_from": r.srv.name()}} {
			je := errorCodeOf(t, f.call(t, tool, args))
			if je.Code != codeInvalidArgs || !strings.Contains(je.Message, plain+" holds no torrent data") || strings.Contains(je.Message, "--performers-from") {
				t.Errorf("%s: %+v", tool, je)
			}
		}

		// No folder configured, but --db.
		c := *r.mcp.cfg
		c.MCP.TorrentDirs = nil
		f = &mcpFixture{session: connectMCPDB(t, &c, r.db)}
		for _, tool := range both {
			if je := errorCodeOf(t, f.call(t, tool, args{"torrents": films})); !strings.Contains(je.Message, "no torrent folder is configured") {
				t.Errorf("%s: %+v", tool, je)
			}
		}

		// Stored scenes from nowhere.
		c.MCP.TorrentDirs, c.OutDir = r.mcp.cfg.MCP.TorrentDirs, ""
		f = &mcpFixture{session: connectMCPDB(t, &c, "")}
		for _, tool := range both {
			if je := errorCodeOf(t, f.call(t, tool, args{"torrents": films, "with_stored_scenes": true})); !strings.Contains(je.Message, "with_stored_scenes needs out_dir") {
				t.Errorf("%s: %+v", tool, je)
			}
		}
	})
}

func inputOf(t *testing.T, tool *mcp.Tool) map[string]any {
	t.Helper()
	b, _ := json.Marshal(tool.InputSchema)
	var sch struct {
		Properties map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(b, &sch); err != nil {
		t.Fatal(err)
	}
	return sch.Properties
}

func TestMCPTorrentArgumentsAreOfferedOnlyWhenUseful(t *testing.T) {
	dir, db := t.TempDir(), putDB(t, shopScene("1", "Market Day"))
	shared := []string{"torrents", "with_stored_scenes"}
	imports := append(slices.Clone(shared), "db_torrents", "torrent_new_tags")
	extra := map[string][]string{
		"stash_import_preview": imports, "cove_import_preview": imports, identifyPreviewTool: append(slices.Clone(shared), "performers_from"),
	}
	for _, tc := range []struct {
		name  string
		dirs  map[string]string
		db    string
		offer bool
	}{
		{"nothing", nil, "", false},
		{"a folder", map[string]string{"films": dir, "clips": dir}, "", true},
		{"--db", nil, db, true},
	} {
		c := &config.Config{OutDir: t.TempDir(), MCP: config.MCPConfig{IdentifyDirs: map[string]string{"movies": t.TempDir()}, TorrentDirs: tc.dirs}}
		f := &mcpFixture{session: connectMCPDB(t, c, tc.db)}
		res, err := f.session.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range res.Tools {
			in := inputOf(t, tool)
			for _, k := range imports {
				if _, ok := in[k]; ok && extra[tool.Name] == nil {
					t.Errorf("%s: %s takes %s", tc.name, tool.Name, k)
				}
			}
			if extra[tool.Name] == nil {
				continue
			}
			for _, k := range extra[tool.Name] {
				if _, ok := in[k]; ok != tc.offer {
					t.Errorf("%s: %s has %s: %v, want %v", tc.name, tool.Name, k, ok, tc.offer)
				}
			}
			for _, k := range []string{"limit", "offset", "status", "from_studio"} {
				if _, ok := in[k]; !ok {
					t.Errorf("%s: %s lost %s", tc.name, tool.Name, k)
				}
			}
			if named := strings.Contains(tool.Description, "Torrent folders: clips, films."); named != (tc.dirs != nil) || strings.Contains(tool.Description, dir) {
				t.Errorf("%s: %s is described as %q", tc.name, tool.Name, tool.Description)
			}
			a := tool.Annotations
			if !a.ReadOnlyHint || *a.DestructiveHint || *a.OpenWorldHint != (tc.offer || tool.Name != identifyPreviewTool) {
				t.Errorf("%s: %s annotations = %+v", tc.name, tool.Name, a)
			}
			if !tc.offer {
				if r := f.call(t, tool.Name, map[string]any{"torrents": []string{"films"}}); !r.IsError || !strings.Contains(textOf(r), "additional properties") {
					t.Errorf("%s: %s took torrents: %s", tc.name, tool.Name, textOf(r))
				}
			}
		}
	}
}

func TestMCPTorrentDirsValidatedAtStart(t *testing.T) {
	abs := t.TempDir()
	for name, tc := range map[string]struct {
		dirs map[string]string
		key  string
	}{
		"ok":        {map[string]string{"films": abs}, ""},
		"relative":  {map[string]string{"films": "torrents"}, "mcp.torrent_dirs.films"},
		"bad name":  {map[string]string{"../films": abs}, "mcp.torrent_dirs"},
		"path name": {map[string]string{abs: abs}, "mcp.torrent_dirs"},
	} {
		err := checkMCPSettings(&config.Config{MCP: config.MCPConfig{TorrentDirs: tc.dirs}})
		if tc.key == "" && err != nil || tc.key != "" && (err == nil || !strings.Contains(err.Error(), tc.key) || toJSONError(err).Code != codeConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestMCPTorrentFoldersAndLinks(t *testing.T) {
	r := newMCPTorrentRig(t, newStashDB(t))
	dirs := r.mcp.cfg.MCP.TorrentDirs
	inside, links, whole := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "link")
	if err := makeSymlink(r.dir, filepath.Join(inside, "sub")); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	for link, target := range map[string]string{filepath.Join(links, "a.torrent"): filepath.Join(r.dir, "t1.torrent"), whole: r.dir} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	dirs["inside"], dirs["links"], dirs["whole"] = inside, links, whole
	for name, want := range map[string]int{"inside": -1, "links": 1, "whole": 3} {
		for _, tool := range []string{r.preview(), identifyPreviewTool} {
			res := r.mcp.call(t, tool, map[string]any{"torrents": []string{name}})
			if want < 0 {
				if je := errorCodeOf(t, res); !strings.Contains(je.Message, "no usable torrent") {
					t.Errorf("%s: a linked folder is followed: %+v", tool, je)
				}
				continue
			}
			var p mcpPage
			b, _ := json.Marshal(res.StructuredContent)
			if res.IsError || json.Unmarshal(b, &p) != nil || p.Stats["matched"]+p.Stats["upToDate"] < want {
				t.Errorf("%s %s: %s", tool, name, textOf(res))
			}
		}
	}
}

func TestMCPTorrentsWriteNothing(t *testing.T) {
	onBothMCPServers(t, func(t *testing.T, r *mcpTorrentRig) {
		roots := []string{r.videos, r.dir, r.data, filepath.Dir(r.db)}
		before := snapshotContents(t, roots)
		out := captureStdout(t, func() {
			for _, f := range []*mcpFixture{r.mcp, r.server} {
				for _, stored := range []bool{true, false} {
					args := map[string]any{"torrents": []string{"films"}, "with_stored_scenes": stored}
					var p mcpPage
					f.callOK(t, r.preview(), args, &p)
					args["performers_from"] = r.srv.name()
					f.callOK(t, identifyPreviewTool, args, &p)
				}
				f.call(t, r.preview(), map[string]any{"torrents": []string{"gone"}})
			}
			var p mcpPage
			r.server.callOK(t, r.preview(), map[string]any{"db_torrents": true, "torrent_new_tags": true}, &p)
		})
		if out != "" {
			t.Errorf("stdout got %q", out)
		}
		if after := snapshotContents(t, roots); !maps.Equal(before, after) {
			t.Errorf("files changed: %v, %v", slices.Sorted(maps.Keys(before)), slices.Sorted(maps.Keys(after)))
		}
		same(t, "writes", r.tr.writes(), 0)
	})
}

func TestMCPTorrentsLeakNothing(t *testing.T) {
	info := torrentInfo("folder", torrentVideo{"video.mp4", videoBody(1)})
	info["source"], info["private"] = "MARKERSOURCE", 1
	tor := bdict{
		"announce":      "https://tracker.test/MARKERANNOUNCE/announce",
		"announce-list": []string{"https://tracker.test/MARKERLIST/announce"},
		"comment":       "https://tracker.test/details?id=MARKERCOMMENT",
		"created by":    "MARKERCREATOR",
		"publisher-url": "https://tracker.test/MARKERPUBLISHER",
		"url-list":      []string{"https://seed.test/MARKERSEED/"},
		"httpseeds":     []string{"https://seed.test/MARKERHTTPSEED/"},
		"info":          info,
		"metadata": bdict{
			"title":       "[Quillfeather] Hester Prynne - The Scarlet Thread \x1b[31m",
			"description": "[b]Description[/b]\n" + threadPlot + " [url=https://tracker.test/MARKERLINK]more[/url] https://tracker.test/MARKERTEXT",
			"cover url":   "https://img.test/cover.jpg?passkey=MARKERPASSKEY",
			"taglist":     []string{"hester.prynne", "red.hair"},
		},
	}
	check := leakCheck(info)
	raw := bencode(tor)
	v1, v2 := sha1.Sum([]byte(bencode(info))), sha256.Sum256([]byte(bencode(info)))
	hash1, hash2 := hex.EncodeToString(v1[:]), strings.ToUpper(hex.EncodeToString(v2[:]))
	good, damaged := t.TempDir(), t.TempDir()
	putFile(t, good, hash1+".torrent", []byte(raw))
	for i := 1; i < 12; i++ {
		putFile(t, damaged, fmt.Sprintf("%s-%d.torrent", hash1, i), []byte(raw[:len(raw)*i/12]))
	}
	sub := filepath.Join(damaged, hash1)
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	putFile(t, sub, hash2+".torrent", []byte(raw+"MARKERTRAILING"))
	putFile(t, damaged, "type.torrent", []byte(strings.Replace(raw, "8:announce", "4:info", 1)))
	putFile(t, damaged, "text.torrent", []byte("https://tracker.test/MARKERBODY"))

	for _, make := range []func(t *testing.T) importServer{
		func(t *testing.T) importServer { return newStashDB(t) },
		func(t *testing.T) importServer { return coveDB{newFakeCove(t)} },
	} {
		srv := make(t)
		t.Run(srv.name(), func(t *testing.T) {
			r := newTorrentRig(t, srv)
			srv.add(srvScene{ID: 1, files: []srvFile{r.here(1, "renamed.mp4")}})
			srv.add(srvScene{ID: 2, files: []srvFile{r.here(1, "video.mp4")}})
			db := newDB(t)
			keep(t, db, good)
			c := config.Defaults()
			c.OutDir = r.data
			c.Stash.URL, c.Cove.URL = srv.http().URL, srv.http().URL
			c.MCP.TorrentDirs = map[string]string{"good": good, "damaged": damaged}
			c.MCP.IdentifyDirs = map[string]string{"movies": r.videos}
			f := &mcpFixture{session: connectMCPDB(t, c, db)}
			for _, tool := range []string{srv.name() + "_import_preview", identifyPreviewTool} {
				all := map[string]any{"torrents": []string{"good", "damaged"}}
				if tool == identifyPreviewTool {
					all["performers_from"] = srv.name()
				} else {
					all["fields"], all["torrent_new_tags"] = []string{"title", "details", "cover", "tags", "urls"}, true
				}
				fromDB := map[string]any{}
				if tool != identifyPreviewTool {
					fromDB["db_torrents"] = true
				}
				for _, tc := range []struct {
					args map[string]any
					fail bool
				}{{all, false}, {fromDB, false}, {map[string]any{"torrents": []string{"damaged"}}, true}} {
					var res *mcp.CallToolResult
					stderr := captureStderr(t, func() { res = f.call(t, tool, tc.args) })
					b, _ := json.Marshal(res)
					check(t, tool, string(b))
					check(t, tool, textOf(res))
					check(t, "stderr", stderr)
					if res.IsError != tc.fail {
						t.Errorf("%s %v: %s", tool, tc.args, textOf(res))
					}
					if !tc.fail && !strings.Contains(string(b), "The Scarlet Thread") {
						t.Errorf("%s %v: the torrent is not used, so this proves little: %s", tool, tc.args, b)
					}
					if _, ok := tc.args["torrents"]; ok && !tc.fail && !strings.Contains(string(b), `"torrentProblems":[`) {
						t.Errorf("%s: no problem is reported: %s", tool, b)
					}
				}
			}
			check(t, "a request", strings.ReplaceAll(r.tr.raw.String(), "scene_marker", ""))
		})
	}
}
