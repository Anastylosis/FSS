package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
)

const (
	pagingFiles     = 130 // on each server and in the library
	pagingAmbiguous = 13  // every tenth file
	pagingKey       = "key-SECRET-5678"
)

type pagingFixture struct {
	*mcpFixture
	stash  *unmatchedStash
	cove   *fakeCove
	videos string
	roots  []string // every directory a tool could write to
}

// newPagingFixture has the same files on a Stash, on a Cove and in a video
// library. Each fits a stored scene with a tag of its own, and every tenth fits
// two scenes.
func newPagingFixture(t *testing.T) *pagingFixture {
	t.Helper()
	t.Setenv("FSS_STASH_API_KEY", "")
	t.Setenv("FSS_COVE_API_TOKEN", "")
	t.Setenv("PATH", "") // without ffprobe, which would start once per file
	out, videos, cdir, dbDir := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	day := time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC)
	var scenes []models.Scene
	for i := 1; i <= pagingFiles; i++ {
		title := fmt.Sprintf("Scene %03d", i)
		if err := os.WriteFile(filepath.Join(videos, title+".mp4"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		sc := models.Scene{ID: fmt.Sprint(i), SiteID: "example", StudioURL: mcpStore, Title: title,
			URL: fmt.Sprintf("%s/%d", mcpStore, i), Tags: []string{fmt.Sprintf("tag %03d", i)}, Date: day, ScrapedAt: day}
		scenes = append(scenes, sc)
		if i%10 == 0 {
			sc.ID, sc.Date = "again-"+sc.ID, day.AddDate(1, 0, 0)
			scenes = append(scenes, sc)
		}
	}
	writeScenesFile(t, out, "a.json", mcpStore, scenes)

	db := filepath.Join(dbDir, "s.db")
	sq, err := store.NewSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 60 {
		n := fmt.Sprintf("%02d", i)
		url := "https://shop" + n + ".example.com"
		if err := sq.UpsertStudio(store.KeyFor(url), models.Studio{URL: url, SiteID: "example", Name: "Shop " + n, AddedAt: day}); err != nil {
			t.Fatal(err)
		}
		body := "name: Person " + n + "\naliases: [Alias " + n + "]\nstores:\n  - url: " + url + "\n"
		if err := os.WriteFile(filepath.Join(cdir, n+".yaml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_ = sq.Close()

	st, cv := newUnmatchedStash(t, pagingFiles), newUnmatchedCove(t, pagingFiles)
	c := &config.Config{
		OutDir: out, CreatorsDir: cdir, DB: &db,
		Stash: config.StashConfig{URL: st.URL, APIKey: pagingKey, Tag: "fss-imported"},
		Cove:  config.CoveConfig{URL: cv.srv.URL, APIToken: coveTestToken, Tag: "fss-imported"},
		MCP:   config.MCPConfig{IdentifyDirs: map[string]string{"movies": videos}},
	}
	return &pagingFixture{
		mcpFixture: &mcpFixture{cfg: c, dir: out, db: db, session: connectMCP(t, c)},
		stash:      st, cove: cv, videos: videos, roots: []string{out, videos, cdir, dbDir},
	}
}

// mcpPage is any paged result, whatever its list is called.
type mcpPage struct {
	pageJSON
	Studios   []struct{ URL string }
	Creators  []struct{ Name string }
	Scenes    []pagedScene
	Files     []struct{ File, Status string }
	Stats     map[string]int
	Omitted   *int
	Truncated map[string]int
	Found     int
}

type pagedScene struct{ StashSceneID, CoveVideoID, Status string }

func (p mcpPage) entries() (ids, statuses []string) {
	for _, s := range p.Studios {
		ids = append(ids, s.URL)
	}
	for _, c := range p.Creators {
		ids = append(ids, c.Name)
	}
	for _, s := range p.Scenes {
		ids, statuses = append(ids, s.StashSceneID+s.CoveVideoID), append(statuses, s.Status)
	}
	for _, f := range p.Files {
		ids, statuses = append(ids, f.File), append(statuses, f.Status)
	}
	return ids, statuses
}

func (f *pagingFixture) page(t *testing.T, tool string, args map[string]any) mcpPage {
	t.Helper()
	var p mcpPage
	f.callOK(t, tool, args, &p)
	if ids, _ := p.entries(); len(ids) != p.Count {
		t.Errorf("%s %v: count is %d, but %d are listed", tool, args, p.Count, len(ids))
	}
	return p
}

// pagedTools maps every tool with the shared paging to its number of entries.
var pagedTools = map[string]int{
	"list_studios": 60, "list_creators": 60, "stash_unmatched": pagingFiles, "cove_unmatched": pagingFiles,
	"stash_import_preview": pagingFiles, "cove_import_preview": pagingFiles, identifyPreviewTool: pagingFiles,
}

func TestMCPPagesHoldEveryEntryOnce(t *testing.T) {
	f := newPagingFixture(t)
	for tool, total := range pagedTools {
		for _, limit := range []int{0, 37} {
			want := limit
			if want == 0 {
				want = pageDefaultLimit
			}
			seen := map[string]bool{}
			var stats map[string]int
			for offset := 0; ; {
				p := f.page(t, tool, map[string]any{"limit": limit, "offset": offset})
				if p.Total != total || p.Offset != offset || p.Limit != want {
					t.Fatalf("%s: page = %+v, want total %d, offset %d, limit %d", tool, p.pageJSON, total, offset, want)
				}
				if stats == nil {
					stats = p.Stats
				} else if !maps.Equal(stats, p.Stats) {
					t.Errorf("%s: stats change with the page: %v, %v", tool, stats, p.Stats)
				}
				ids, _ := p.entries()
				for _, id := range ids {
					if id == "" || seen[id] {
						t.Errorf("%s: %q listed twice or empty", tool, id)
					}
					seen[id] = true
				}
				if offset += p.Count; !p.HasMore {
					break
				}
				if p.Count != want {
					t.Fatalf("%s: a page of %d with more to come", tool, p.Count)
				}
			}
			if len(seen) != total {
				t.Errorf("%s: %d entries over all pages, want %d", tool, len(seen), total)
			}
		}
	}
}

func TestMCPPageBounds(t *testing.T) {
	f := newPagingFixture(t)
	for tool, total := range pagedTools {
		if p := f.page(t, tool, map[string]any{"limit": pageMaxLimit}); p.Count != total || p.HasMore {
			t.Errorf("%s, largest page: %+v", tool, p.pageJSON)
		}
		if p := f.page(t, tool, map[string]any{"limit": 1, "offset": total - 1}); p.Count != 1 || p.HasMore {
			t.Errorf("%s, last entry: %+v", tool, p.pageJSON)
		}
		for _, offset := range []int{total, total + 1000, math.MaxInt32} {
			if p := f.page(t, tool, map[string]any{"offset": offset}); p.Count != 0 || p.HasMore || p.Total != total || p.Offset != offset {
				t.Errorf("%s, offset %d: %+v", tool, offset, p.pageJSON)
			}
		}
		for _, args := range []map[string]any{{"limit": -1}, {"limit": pageMaxLimit + 1}, {"offset": -1}} {
			if je := errorCodeOf(t, f.call(t, tool, args)); je.Code != codeInvalidArgs {
				t.Errorf("%s %v: %+v", tool, args, je)
			}
		}
	}
}

func TestMCPPreviewStatus(t *testing.T) {
	f := newPagingFixture(t)
	for tool, statuses := range map[string]map[string]int{
		"stash_import_preview": {"ambiguous": pagingAmbiguous, "wouldUpdate": pagingFiles - pagingAmbiguous},
		"cove_import_preview":  {"ambiguous": pagingAmbiguous, "wouldUpdate": pagingFiles - pagingAmbiguous},
		identifyPreviewTool:    {"ambiguous": pagingAmbiguous, "matched": pagingFiles - pagingAmbiguous, "unmatched": 0, "skipped": 0},
	} {
		all := f.page(t, tool, nil)
		for status, n := range statuses {
			p := f.page(t, tool, map[string]any{"status": []string{status}, "limit": pageMaxLimit})
			if p.Total != n || p.Count != n || !maps.Equal(p.Stats, all.Stats) || p.Found != all.Found {
				t.Errorf("%s %s: %+v stats %v, want %d entries and stats %v", tool, status, p.pageJSON, p.Stats, n, all.Stats)
			}
			if _, got := p.entries(); slices.ContainsFunc(got, func(s string) bool { return s != status }) {
				t.Errorf("%s %s: lists %v", tool, status, got)
			}
		}
		valid := slices.Sorted(maps.Keys(statuses))
		if p := f.page(t, tool, map[string]any{"status": valid}); p.Total != pagingFiles {
			t.Errorf("%s, every status: %+v", tool, p.pageJSON)
		}
		je := errorCodeOf(t, f.call(t, tool, map[string]any{"status": []string{valid[0], "Matched"}}))
		if je.Code != codeInvalidArgs || !strings.Contains(je.Message, `"Matched"`) || !strings.Contains(je.Message, strings.Join(valid, ", ")) {
			t.Errorf("%s, unknown status: %+v", tool, je)
		}
	}
	// A bad argument costs no request.
	if q, _, _ := f.stash.seen(); len(q) == 0 {
		t.Fatal("the Stash was never asked")
	}
	before, _, _ := f.stash.seen()
	f.call(t, "stash_import_preview", map[string]any{"status": []string{"x"}})
	if after, _, _ := f.stash.seen(); len(after) != len(before) {
		t.Error("an unknown status still asked the Stash")
	}
}

func TestMCPPreviewCapsOtherLists(t *testing.T) {
	f := newPagingFixture(t)
	for _, tool := range []string{"stash_import_preview", "cove_import_preview"} {
		var res struct {
			WouldCreate importWouldCreateJSON
			Truncated   map[string]int
		}
		f.callOK(t, tool, map[string]any{"limit": 1}, &res)
		// The marker tag is created too.
		want := map[string]int{"wouldCreate.tags": pagingFiles - pagingAmbiguous + 1}
		if len(res.WouldCreate.Tags) != previewListMax || !maps.Equal(res.Truncated, want) {
			t.Errorf("%s: %d tags, truncated %v, want %v", tool, len(res.WouldCreate.Tags), res.Truncated, want)
		}
		if p := f.page(t, tool, map[string]any{"filter": "Scene 00"}); p.Truncated != nil {
			t.Errorf("%s: short lists, but truncated = %v", tool, p.Truncated)
		}
	}
}

func TestMCPPreviewCapsTorrentLists(t *testing.T) {
	names, problems := make([]string, 205), make([]torrentProblemJSON, 101)
	failures := make([]importFailureJSON, 300)
	tor := importTorrentsJSON{TorrentProblems: problems, DroppedTags: names, DroppedStudios: names[:100]}
	res := &importResultJSON{Failures: failures, importTorrentsJSON: tor}
	want := truncatedLists{"torrentProblems": 101, "droppedTags": 205, "failures": 300}

	st, cv := newStashPreview(res, nil, 0, 50), newCovePreview(coveResult(res), nil, 0, 50)
	id := newIdentifyPreview(&identifyResultJSON{TorrentProblems: problems}, "movies", nil, 0, 50, true)
	for name, got := range map[string]struct {
		cut              truncatedLists
		tor              importTorrentsJSON
		failures, listed int
	}{
		"stash": {st.Truncated, st.importTorrentsJSON, len(st.Failures), len(st.Scenes)},
		"cove":  {cv.Truncated, cv.importTorrentsJSON, len(cv.Failures), len(cv.Scenes)},
	} {
		if !maps.Equal(got.cut, want) || len(got.tor.TorrentProblems) != 100 || len(got.tor.DroppedTags) != 100 ||
			len(got.tor.DroppedStudios) != 100 || got.failures != 100 || got.listed != 0 {
			t.Errorf("%s: %v, want %v", name, got.cut, want)
		}
	}
	if len(id.TorrentProblems) != 100 || id.Truncated["torrentProblems"] != 101 {
		t.Errorf("identify: %d problems, truncated %v", len(id.TorrentProblems), id.Truncated)
	}
	if len(res.Failures) != 300 || len(res.DroppedTags) != 205 {
		t.Error("the caller's result was changed")
	}
}

func TestMCPImportPreviewTopLimitsWhatIsExamined(t *testing.T) {
	f := newPagingFixture(t)
	for _, tool := range []string{"stash_import_preview", "cove_import_preview"} {
		p := f.page(t, tool, map[string]any{"top": 20, "limit": 5, "offset": 10})
		if p.Stats["total"] != 20 || p.Total != 20 || p.Count != 5 || !p.HasMore {
			t.Errorf("%s: %+v, stats %v", tool, p.pageJSON, p.Stats)
		}
	}
}

func TestMCPIdentifyPreviewTopAndLimit(t *testing.T) {
	f := newPagingFixture(t)
	for _, tc := range []struct {
		args    map[string]any
		count   int
		omitted int // -1: absent
	}{
		{nil, 50, 80},
		{map[string]any{"top": 7}, 7, 123},
		{map[string]any{"top": -3}, 50, 80},
		{map[string]any{"top": 9999}, 130, -1},
		{map[string]any{"limit": 7}, 7, -1},
		{map[string]any{"top": 7, "offset": 126}, 4, -1},
		{map[string]any{"top": 7, "status": []string{"ambiguous"}}, 7, -1},
	} {
		p := f.page(t, identifyPreviewTool, tc.args)
		omitted := -1
		if p.Omitted != nil {
			omitted = *p.Omitted
		}
		if p.Count != tc.count || omitted != tc.omitted || p.Found != pagingFiles {
			t.Errorf("%v: count %d, omitted %d, found %d; want %d and %d", tc.args, p.Count, omitted, p.Found, tc.count, tc.omitted)
		}
	}
	if je := errorCodeOf(t, f.call(t, identifyPreviewTool, map[string]any{"top": 5, "limit": 5})); je.Code != codeInvalidArgs {
		t.Errorf("top and limit together: %+v", je)
	}
}

func TestMCPListFilters(t *testing.T) {
	f := newPagingFixture(t)
	for _, tc := range []struct {
		tool  string
		args  map[string]any
		total int
		first string
	}{
		{"list_studios", map[string]any{"filter": "SHOP 1", "sort": "name", "asc": true}, 10, "https://shop10.example.com"},
		{"list_studios", map[string]any{"sort": "name"}, 60, "https://shop59.example.com"},
		{"list_creators", map[string]any{"name": "person 0"}, 10, "Person 00"},
		{"list_creators", map[string]any{"name": "ALIAS 42"}, 1, "Person 42"},
		{"stash_unmatched", map[string]any{"filter": "Scene 12"}, 10, "120"},
		{"cove_unmatched", map[string]any{"filter": "scene 12"}, 10, "120"},
		{"cove_unmatched", map[string]any{"performer": "Jane Eyre"}, 1, "2"},
	} {
		p := f.page(t, tc.tool, tc.args)
		ids, _ := p.entries()
		if p.Total != tc.total || len(ids) == 0 || ids[0] != tc.first {
			t.Errorf("%s %v: total %d, ids %v; want %d, first %s", tc.tool, tc.args, p.Total, ids, tc.total, tc.first)
		}
	}
	for tool, args := range map[string]map[string]any{
		"list_studios": {"sort": "bogus"}, "stash_unmatched": {"performer": "Nobody"}, "cove_unmatched": {"studio": "Nowhere"},
	} {
		if je := errorCodeOf(t, f.call(t, tool, args)); je.Code != codeInvalidArgs {
			t.Errorf("%s %v: %+v", tool, args, je)
		}
	}
}

func TestMCPListCreatorsWithoutDirectoryOrDatabase(t *testing.T) {
	root := t.TempDir()
	db := filepath.Join(root, "none.db")
	c := &config.Config{OutDir: root, CreatorsDir: filepath.Join(root, "creators.d"), DB: &db}
	f := &mcpFixture{cfg: c, session: connectMCP(t, c)}
	var res creatorsListResult
	f.callOK(t, "list_creators", nil, &res)
	if res.Creators == nil || res.Count != 0 || res.Total == nil || *res.Total != 0 || res.Dir != c.CreatorsDir {
		t.Errorf("result = %+v", res)
	}
	if got := snapshotTree(t, root); len(got) != 1 {
		t.Errorf("created %v", got[1:])
	}
}

func TestMCPCoveUnmatchedWithRefusedToken(t *testing.T) {
	f := newPagingFixture(t)
	f.cfg.Cove.APIToken = "tok-WRONG-9"
	res := f.call(t, "cove_unmatched", nil)
	if je := errorCodeOf(t, res); je.Code != codeConfig || strings.Contains(textOf(res), "WRONG") {
		t.Errorf("error = %+v", je)
	}
}

// snapshotContents is every file below the roots with its contents.
func snapshotContents(t *testing.T, roots []string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, root := range roots {
		for _, p := range snapshotTree(t, root) {
			b, _ := os.ReadFile(p) // a directory reads as empty
			out[p] = string(b)
		}
	}
	return out
}

func TestMCPReadToolsWriteNothingAndHideCredentials(t *testing.T) {
	f := newPagingFixture(t)
	before := snapshotContents(t, f.roots)
	var texts []string
	call := func(tool string, args map[string]any) {
		res := f.call(t, tool, args)
		b, _ := json.Marshal(res)
		texts = append(texts, tool+": "+string(b))
	}
	for tool := range pagedTools {
		call(tool, nil)
		call(tool, map[string]any{"offset": 60, "limit": 7})
		call(tool, map[string]any{"limit": -1})
	}
	call("stash_unmatched", map[string]any{"performer": "Nobody"})
	call("cove_unmatched", map[string]any{"performer": "Nobody"})

	if after := snapshotContents(t, f.roots); !maps.Equal(before, after) {
		t.Error("a file changed")
	}
	queries, _, keys := f.stash.seen()
	for _, q := range queries {
		if strings.Contains(q, "mutation") {
			t.Errorf("Stash was written to: %s", q)
		}
	}
	if !slices.Contains(keys, pagingKey) {
		t.Error("the key never reached the Stash, so the check below proves nothing")
	}
	for _, r := range f.cove.requests() {
		if !strings.HasPrefix(r, "GET ") && !strings.HasSuffix(r, "/find") {
			t.Errorf("Cove was written to: %s", r)
		}
	}

	f.stash.Close()
	f.cove.srv.Close()
	for _, tool := range []string{"stash_unmatched", "cove_unmatched", "stash_import_preview", "cove_import_preview"} {
		call(tool, nil)
	}
	for _, s := range texts {
		if strings.Contains(s, "SECRET") {
			t.Errorf("a credential is in the answer of %.200s", s)
		}
	}
}

func TestMCPPagedToolsAtOnce(t *testing.T) {
	f := newPagingFixture(t)
	want := map[string][]string{}
	args := map[string]any{"offset": 10, "limit": 20}
	for tool := range pagedTools {
		want[tool], _ = f.page(t, tool, args).entries()
	}
	var wg sync.WaitGroup
	for tool := range pagedTools {
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, err := f.session.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
				if err != nil || res.IsError {
					t.Errorf("%s: %v %+v", tool, err, res)
					return
				}
				var p mcpPage
				b, _ := json.Marshal(res.StructuredContent)
				if err := json.Unmarshal(b, &p); err != nil {
					t.Error(err)
				}
				if ids, _ := p.entries(); !slices.Equal(ids, want[tool]) {
					t.Errorf("%s: %v at once, %v alone", tool, ids, want[tool])
				}
			}()
		}
	}
	wg.Wait()
}
