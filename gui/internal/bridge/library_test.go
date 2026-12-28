package bridge

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

const studioA = `{"schemaVersion":1,"studioUrl":"https://a.example/x","scrapedAt":"2026-11-01T10:00:00Z","sceneCount":3,"scenes":[
 {"id":"1","siteId":"alpha","studioUrl":"https://a.example/x","studio":"Alpha Works","title":"Sample scene 1","url":"https://a.example/x/1","date":"2026-10-01T00:00:00Z","performers":["Mara Quill"],"tags":["sample"],"categories":["Short"],"description":"Invented.","duration":600,"lowestPrice":7,"priceHistory":[{"date":"2026-10-02T00:00:00Z","regular":10,"isFree":false,"isOnSale":false,"currency":"USD"},{"date":"2026-10-20T00:00:00Z","regular":10,"discounted":7,"isFree":false,"isOnSale":true,"discountPercent":30,"currency":"USD"}],"scrapedAt":"2026-11-01T10:00:00Z"},
 {"id":"2","siteId":"alpha","studioUrl":"https://a.example/x","studio":"Alpha Works","title":"Sample scene 2","url":"https://a.example/x/2","date":"2026-10-05T00:00:00Z","scrapedAt":"2026-11-01T10:00:00Z"},
 {"id":"3","siteId":"alpha","studioUrl":"https://a.example/x","studio":"Alpha Works","title":"Other title","url":"https://a.example/x/3","scrapedAt":"2026-11-01T10:00:00Z"}]}`

// studioB has a URL that begins with studioA's, to see whether studio matching is exact.
const studioB = `{"schemaVersion":1,"studioUrl":"https://a.example/x2","scrapedAt":"2026-11-02T10:00:00Z","sceneCount":1,"scenes":[
 {"id":"9","siteId":"beta","studioUrl":"https://a.example/x2","studio":"Beta House","title":"Sample scene 9","url":"https://a.example/x2/9","date":"2026-09-01T00:00:00Z","scrapedAt":"2026-11-02T10:00:00Z"}]}`

func keysOf(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func needKeys(t *testing.T, what string, m map[string]any, keys ...string) {
	t.Helper()
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			t.Errorf("%s lacks %q: %v", what, k, m)
		}
	}
}

// TestRealLibraryQueries drives ListStudios and Scenes through the bridge against a real fss and a
// database imported from two hand-written studio files. No network is involved.
func TestRealLibraryQueries(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	mod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil || !strings.HasPrefix(string(mod), "module github.com/Anastylosis/FSS\n") {
		t.Skip("fss tree not present")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not on PATH")
	}
	bin := filepath.Join(t.TempDir(), "fss")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command(goBin, "build", "-o", bin, ".")
	build.Dir = root
	build.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOFLAGS=")
	if msg, err := build.CombinedOutput(); err != nil {
		t.Skipf("cannot build fss: %v\n%s", err, msg)
	}

	tmp := t.TempDir()
	dirs := map[string]string{}
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_DIRS"} {
		d := filepath.Join(tmp, strings.ToLower(k))
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv(k, d)
		dirs[k] = d
	}
	work := filepath.Join(tmp, "work")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")

	s := New(Config{
		SettingsPath: filepath.Join(tmp, "settings.json"),
		Locate:       func(string) (string, string, error) { return bin, SourceSetting, nil },
		Logf:         t.Logf,
	})
	ctx := context.Background()

	dbPath := filepath.Join(tmp, "library.db")
	readsCreateNothing(t, s, tmp, filepath.Join(dirs["XDG_CONFIG_HOME"], "fss"), dbPath)

	in := filepath.Join(tmp, "in")
	if err := os.Mkdir(in, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"a.json": studioA, "b.json": studioB} {
		if err := os.WriteFile(filepath.Join(in, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	imp := exec.Command(bin, "import", in)
	if out, err := imp.CombinedOutput(); err != nil {
		t.Fatalf("import: %v\n%s", err, out)
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("configured database not used: %v", err)
	}

	page, err := s.ListStudios(ctx, fssrunner.StudiosQuery{Sort: "name", Asc: true, Limit: 1, Offset: 1})
	if err != nil {
		t.Fatal(err)
	}
	m := keysOf(t, page)
	needKeys(t, "studios page", m, "count", "total", "offset", "limit", "hasMore", "studios")
	if page.Total == nil || *page.Total != 2 || page.Count != 1 || len(page.Studios) != 1 || page.Studios[0].Name != "Beta House" {
		t.Errorf("page = %+v", page)
	}
	needKeys(t, "studio", keysOf(t, page.Studios[0]), "url", "siteId", "name", "lastScrapedAt")
	t.Logf("studio row: %+v (lastScrapedAt set: %v)", page.Studios[0], page.Studios[0].LastScrapedAt != nil)
	if _, ok := keysOf(t, page.Studios[0])["sceneCount"]; ok {
		t.Error("list-studios now reports a scene count; the Library can show it")
	}

	hit, err := s.ListStudios(ctx, fssrunner.StudiosQuery{Filter: "alpha", Sort: "scraped"})
	if err != nil || hit.Total == nil || *hit.Total != 1 {
		t.Errorf("filter by name: %+v %v", hit, err)
	}
	hit, err = s.ListStudios(ctx, fssrunner.StudiosQuery{Filter: "a.example/x2"})
	if err != nil || hit.Total == nil || *hit.Total != 1 {
		t.Errorf("filter by address: %+v %v", hit, err)
	}

	src := fssrunner.SceneSource{UseDB: true, FromStudio: []string{"https://a.example/x"}}
	sc, err := s.Scenes(ctx, fssrunner.ScenesQuery{Source: src, Sort: "title", Asc: true, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	needKeys(t, "scenes page", keysOf(t, sc), "source", "total", "offset", "limit", "count", "hasMore", "scenes")
	if sc.Total != 3 || sc.Count != 2 || !sc.HasMore || sc.Scenes[0].Title != "Other title" {
		t.Errorf("scenes = total %d count %d first %q (studio matching may not be exact)", sc.Total, sc.Count, sc.Scenes[0].Title)
	}

	sc, err = s.Scenes(ctx, fssrunner.ScenesQuery{Source: src, Title: "scene 1", Sort: "date"})
	if err != nil || sc.Total != 1 {
		t.Fatalf("title search: %+v %v", sc, err)
	}
	one := keysOf(t, sc.Scenes[0])
	needKeys(t, "scene", one, "id", "siteId", "studioUrl", "title", "url", "date", "performers", "tags", "categories", "description", "duration", "lowestPrice", "priceHistory", "scrapedAt")
	ph := sc.Scenes[0].PriceHistory
	if len(ph) != 2 {
		t.Fatalf("price history = %+v", ph)
	}
	needKeys(t, "price snapshot", keysOf(t, ph[1]), "date", "regular", "discounted", "isFree", "isOnSale", "discountPercent", "currency")

	none, err := s.Scenes(ctx, fssrunner.ScenesQuery{Source: fssrunner.SceneSource{UseDB: true, FromStudio: []string{"https://nothing.example/"}}})
	if err != nil || none.Total != 0 || len(none.Scenes) != 0 {
		t.Errorf("unknown studio should be an empty page: %+v %v", none, err)
	}
}

// readsCreateNothing: reads never create a database, neither before a config
// exists nor when the configured one has not been created yet. It leaves a
// config naming dbPath behind.
func readsCreateNothing(t *testing.T, s *Service, tmp, cfgDir, dbPath string) {
	t.Helper()
	ctx := context.Background()
	before := treeOf(t, tmp)
	_, err := s.ListStudios(ctx, fssrunner.StudiosQuery{Limit: 10})
	if be := MapError(err); be == nil || be.Code != CodeNotSetUp {
		t.Fatalf("no config: want not_set_up, got %v", err)
	}
	_, err = s.Scenes(ctx, fssrunner.ScenesQuery{Source: fssrunner.SceneSource{UseDB: true, FromStudio: []string{"https://a.example/x"}}})
	if be := MapError(err); be == nil || be.Code != CodeNotSetUp {
		t.Fatalf("scenes, no config: want not_set_up, got %v", err)
	}
	sameTree(t, before, treeOf(t, tmp))

	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte("db: "+filepath.ToSlash(dbPath)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before = treeOf(t, tmp)
	empty, err := s.ListStudios(ctx, fssrunner.StudiosQuery{Limit: 10})
	if err != nil || empty.Total == nil || *empty.Total != 0 || empty.Studios == nil {
		t.Fatalf("configured, not created yet: %+v %v", empty, err)
	}
	noScenes, err := s.Scenes(ctx, fssrunner.ScenesQuery{Source: fssrunner.SceneSource{UseDB: true, FromStudio: []string{"https://a.example/x"}}})
	if err != nil || noScenes.Total != 0 {
		t.Fatalf("scenes, configured, not created yet: %+v %v", noScenes, err)
	}
	sameTree(t, before, treeOf(t, tmp))
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatal("a read created the configured database")
	}
}

// treeOf lists every path under root, so a test can prove a call wrote nothing.
func treeOf(t *testing.T, root string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	err := filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		out[p] = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameTree(t *testing.T, before, after map[string]bool) {
	t.Helper()
	for p := range after {
		if !before[p] {
			t.Errorf("created %s", p)
		}
	}
	for p := range before {
		if !after[p] {
			t.Errorf("removed %s", p)
		}
	}
}
