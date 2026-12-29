package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrg/xdg"

	cove "github.com/Anastylosis/cove-go"
)

// importServer is what the --torrents tests need of a fake server, so that
// each runs against Stash and Cove alike.
type importServer interface {
	name() string // the fss command
	http() *httptest.Server
	add(s srvScene)
	get(id int) srvScene
	// know adds a tag, performer or studio.
	know(kind, name string, aliases ...string) int
	known(kind string) []string
	disambiguate(performer int, text string)
}

type srvFile struct {
	path     string
	size     int64
	duration float64
}

type srvScene struct {
	ID                           int
	files                        []srvFile
	Title, Details, Date, Studio string
	Performers, Tags, URLs       []string
	Cover, Organized, External   bool
	clip                         bool // Cove only
}

// stashDB is a stateful fake Stash: the GraphQL operations an import and its
// revert use.
type stashDB struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	next     int
	scenes   map[int]*stashRow
	entities map[string][]*stashEntity // by kind: tag, performer, studio
}

type stashRow struct {
	srvScene
	tags, performers []int
	studio           int
	edits            int
}

type stashEntity struct {
	id      int
	name    string
	aliases []string
	ignored bool
	// disambiguation is for performers.
	disambiguation string
}

// editTime is when a scene was last changed, after n changes.
func editTime(n int) time.Time {
	return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Add(time.Duration(n) * time.Minute)
}

func newStashDB(t *testing.T) *stashDB {
	f := &stashDB{t: t, next: 100, scenes: map[int]*stashRow{}, entities: map[string][]*stashEntity{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *stashDB) name() string           { return "stash" }
func (f *stashDB) http() *httptest.Server { return f.srv }

func (f *stashDB) know(kind, name string, aliases ...string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	f.entities[kind] = append(f.entities[kind], &stashEntity{id: f.next, name: name, aliases: aliases})
	return f.next
}

func (f *stashDB) disambiguate(performer int, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byID("performer", performer).disambiguation = text
}

func (f *stashDB) known(kind string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, e := range f.entities[kind] {
		out = append(out, e.name)
	}
	slices.Sort(out)
	return out
}

func (f *stashDB) named(kind, name string) int {
	for _, e := range f.entities[kind] {
		if e.name == name {
			return e.id
		}
	}
	f.next++
	f.entities[kind] = append(f.entities[kind], &stashEntity{id: f.next, name: name})
	return f.next
}

func (f *stashDB) byID(kind string, id int) *stashEntity {
	for _, e := range f.entities[kind] {
		if e.id == id {
			return e
		}
	}
	return nil
}

func (f *stashDB) add(s srvScene) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row := &stashRow{srvScene: s}
	if old := f.scenes[s.ID]; old != nil {
		row.edits = old.edits + 1
	}
	for _, n := range s.Tags {
		row.tags = append(row.tags, f.named("tag", n))
	}
	for _, n := range s.Performers {
		row.performers = append(row.performers, f.named("performer", n))
	}
	if s.Studio != "" {
		row.studio = f.named("studio", s.Studio)
	}
	f.scenes[s.ID] = row
}

func (f *stashDB) get(id int) srvScene {
	f.mu.Lock()
	defer f.mu.Unlock()
	row := f.scenes[id]
	s := row.srvScene
	s.files, s.Tags, s.Performers, s.Studio = nil, nil, nil, ""
	for _, id := range row.tags {
		s.Tags = append(s.Tags, f.byID("tag", id).name)
	}
	for _, id := range row.performers {
		s.Performers = append(s.Performers, f.byID("performer", id).name)
	}
	if row.studio != 0 {
		s.Studio = f.byID("studio", row.studio).name
	}
	return s
}

func (f *stashDB) sceneJSON(row *stashRow) map[string]any {
	refs := func(kind string, ids []int) []any {
		out := []any{}
		for _, id := range ids {
			out = append(out, map[string]any{"id": strconv.Itoa(id), "name": f.byID(kind, id).name})
		}
		return out
	}
	files := []any{}
	for _, file := range row.files {
		files = append(files, map[string]any{
			"id": "1", "path": file.path, "basename": file.path[strings.LastIndexAny(file.path, `/\`)+1:],
			"size": file.size, "duration": file.duration,
		})
	}
	out := map[string]any{
		"id": strconv.Itoa(row.ID), "title": row.Title, "details": row.Details, "date": row.Date,
		"organized": row.Organized, "files": files, "tags": refs("tag", row.tags), "performers": refs("performer", row.performers),
		"updated_at": editTime(row.edits).Format(time.RFC3339),
		"paths":      map[string]any{"screenshot": "always/set"}, "urls": append([]string{}, row.URLs...),
	}
	if row.studio != 0 {
		out["studio"] = refs("studio", []int{row.studio})[0]
	}
	if row.External {
		out["stash_ids"] = []any{map[string]any{"endpoint": "https://box.test/graphql", "stash_id": "x"}}
	}
	return out
}

func (f *stashDB) serve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	op, data := f.answer(req.Query, req.Variables)
	f.mu.Unlock()
	if op == "" {
		f.t.Errorf("the fake Stash does not know %s", req.Query)
		writeJSON(w, 200, map[string]any{"errors": []any{map[string]any{"message": "unknown"}}})
		return
	}
	writeJSON(w, 200, map[string]any{"data": map[string]any{op: data}})
}

// dig walks nested maps, giving nil where there is nothing.
func dig(v any, path ...string) any {
	for _, k := range path {
		m, _ := v.(map[string]any)
		v = m[k]
	}
	return v
}

func toID(v any) int {
	n, _ := strconv.Atoi(fmt.Sprint(v))
	return n
}

func toIDs(v any) []int {
	list, _ := v.([]any)
	var out []int
	for _, x := range list {
		out = append(out, toID(x))
	}
	return out
}

func pageOf[T any](items []T, filter any) []T {
	page, _ := dig(filter, "page").(float64)
	per, _ := dig(filter, "per_page").(float64)
	if per <= 0 {
		return items
	}
	start := min(int((page-1)*per), len(items))
	return items[start:min(start+int(per), len(items))]
}

func (f *stashDB) answer(q string, vars map[string]any) (string, any) {
	in, _ := vars["input"].(map[string]any)
	for _, kind := range []string{"tag", "performer", "studio"} {
		title := strings.ToUpper(kind[:1]) + kind[1:]
		switch {
		case strings.Contains(q, "find"+title+"s("):
			return "find" + title + "s", f.findEntities(q, kind, vars)
		case strings.Contains(q, "find"+title+"("):
			if e := f.byID(kind, toID(vars["id"])); e != nil {
				out := e.json(kind)
				if kind == "tag" {
					uses := 0
					for _, row := range f.scenes {
						if slices.Contains(row.tags, e.id) {
							uses++
						}
					}
					out["scene_count"], out["image_path"] = uses, "http://stash.test/tag/1/image?t=1&default=true"
				}
				return "find" + title, out
			}
			return "find" + title, nil
		case strings.Contains(q, kind+"Create("):
			return kind + "Create", map[string]any{"id": strconv.Itoa(f.named(kind, in["name"].(string)))}
		case strings.Contains(q, kind+"Destroy("):
			id := toID(vars["id"])
			f.entities[kind] = slices.DeleteFunc(f.entities[kind], func(e *stashEntity) bool { return e.id == id })
			return kind + "Destroy", true
		}
	}
	switch {
	case strings.Contains(q, "systemStatus"):
		return "systemStatus", map[string]any{"status": "OK"}
	case strings.Contains(q, "findScenes("):
		return "findScenes", f.findScenes(vars)
	case strings.Contains(q, "findScene("):
		if row := f.scenes[toID(vars["id"])]; row != nil {
			return "findScene", f.sceneJSON(row)
		}
		return "findScene", nil
	case strings.Contains(q, "bulkSceneUpdate("):
		for _, id := range toIDs(in["ids"]) {
			row := f.scenes[id]
			row.tags = f.bulk(row.tags, in["tag_ids"])
			row.performers = f.bulk(row.performers, in["performer_ids"])
			row.URLs = bulkURLs(row.URLs, in["urls"])
			row.edits++
		}
		return "bulkSceneUpdate", []any{}
	case strings.Contains(q, "sceneUpdate("):
		f.update(in)
		return "sceneUpdate", map[string]any{"id": in["id"]}
	}
	return "", nil
}

func (e *stashEntity) json(kind string) map[string]any {
	field := "aliases"
	if kind == "performer" {
		field = "alias_list"
	}
	out := map[string]any{"id": strconv.Itoa(e.id), "name": e.name, field: append([]string{}, e.aliases...), "ignore_auto_tag": e.ignored}
	if kind == "performer" {
		out["disambiguation"] = e.disambiguation
	}
	return out
}

func (f *stashDB) findEntities(q, kind string, vars map[string]any) any {
	want, byName := vars["v"].(string)
	var out []any
	for _, e := range f.entities[kind] {
		same := func(s string) bool { return strings.EqualFold(s, want) }
		switch {
		case !byName, strings.Contains(q, "{ name:") && same(e.name), strings.Contains(q, "{ aliases:") && slices.ContainsFunc(e.aliases, same):
			out = append(out, e.json(kind))
		}
	}
	if byName {
		return map[string]any{kind + "s": append([]any{}, pageOf(out, vars["f"])...)}
	}
	return map[string]any{"count": len(out), kind + "s": append([]any{}, pageOf(out, vars["filter"])...)}
}

func (f *stashDB) findScenes(vars map[string]any) any {
	filter := vars["scene_filter"]
	var ids []int
	for id := range f.scenes {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var out []any
	for _, id := range ids {
		row := f.scenes[id]
		if want := dig(filter, "id", "value"); want != nil && toID(want) != id {
			continue
		}
		if dig(filter, "is_missing") == "cover" && row.Cover {
			continue
		}
		if p := dig(filter, "path", "value"); p != nil && !strings.Contains(row.files[0].path, strings.Trim(p.(string), `"`)) {
			continue
		}
		switch dig(filter, "stash_id_endpoint", "modifier") {
		case "IS_NULL":
			if row.External {
				continue
			}
		case "NOT_NULL":
			if !row.External {
				continue
			}
		}
		out = append(out, f.sceneJSON(row))
	}
	return map[string]any{"count": len(out), "scenes": append([]any{}, pageOf(out, vars["filter"])...)}
}

func (f *stashDB) bulk(cur []int, spec any) []int {
	mode, _ := dig(spec, "mode").(string)
	return applyMode(slices.Clone(cur), toIDs(dig(spec, "ids")), strings.ToLower(mode))
}

func bulkURLs(cur []string, spec any) []string {
	mode, _ := dig(spec, "mode").(string)
	values, _ := dig(spec, "values").([]any)
	for _, v := range values {
		cur = slices.DeleteFunc(slices.Clone(cur), func(u string) bool { return u == v })
		if mode == "ADD" {
			cur = append(cur, v.(string))
		}
	}
	if len(cur) == 0 {
		return nil
	}
	return cur
}

func (f *stashDB) update(in map[string]any) {
	row := f.scenes[toID(in["id"])]
	row.edits++
	for key, dst := range map[string]*string{"title": &row.Title, "details": &row.Details, "date": &row.Date} {
		if v, ok := in[key]; ok {
			*dst, _ = v.(string)
		}
	}
	if v, ok := in["studio_id"]; ok {
		row.studio = 0
		if v != nil {
			row.studio = toID(v)
		}
	}
	if v, ok := in["organized"]; ok {
		row.Organized, _ = v.(bool)
	}
	if _, ok := in["cover_image"]; ok {
		row.Cover = true
	}
}

// coveDB is fakeCove as an importServer.
type coveDB struct{ *fakeCove }

func (f coveDB) name() string           { return "cove" }
func (f coveDB) http() *httptest.Server { return f.srv }

func (f coveDB) know(kind, name string, aliases ...string) int {
	var id int
	switch kind {
	case "tag":
		id = f.addTag(name)
	case "performer":
		id = f.addPerformer(name, "")
	default:
		id = f.addStudio(name)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch kind {
	case "tag":
		f.tags[id].Aliases = aliases
	case "performer":
		f.performers[id].Aliases = aliases
	default:
		f.studios[id].Aliases = aliases
	}
	return id
}

func (f coveDB) disambiguate(performer int, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.performers[performer].Disambiguation = &text
}

func (f coveDB) known(kind string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	switch kind {
	case "tag":
		for _, e := range f.tags {
			out = append(out, e.Name)
		}
	case "performer":
		for _, e := range f.performers {
			out = append(out, e.Name)
		}
	default:
		for _, e := range f.studios {
			out = append(out, e.Name)
		}
	}
	slices.Sort(out)
	return out
}

func (f coveDB) named(kind, name string) int {
	f.mu.Lock()
	for id, e := range f.tags {
		if kind == "tag" && e.Name == name {
			f.mu.Unlock()
			return id
		}
	}
	for id, e := range f.performers {
		if kind == "performer" && e.Name == name {
			f.mu.Unlock()
			return id
		}
	}
	for id, e := range f.studios {
		if kind == "studio" && e.Name == name {
			f.mu.Unlock()
			return id
		}
	}
	f.mu.Unlock()
	return f.know(kind, name)
}

func (f coveDB) add(s srvScene) {
	var tags, performers []int
	for _, n := range s.Tags {
		tags = append(tags, f.named("tag", n))
	}
	for _, n := range s.Performers {
		performers = append(performers, f.named("performer", n))
	}
	studio := 0
	if s.Studio != "" {
		studio = f.named("studio", s.Studio)
	}
	f.addVideo(s.ID, "", func(v *fakeVideo) {
		str := func(s string) *string {
			if s == "" {
				return nil
			}
			return &s
		}
		v.Title, v.Details, v.Date = str(s.Title), str(s.Details), str(s.Date)
		v.TagIDs, v.PerfIDs, v.Organized = tags, performers, s.Organized
		v.URLs = append([]string{}, s.URLs...)
		if studio != 0 {
			v.StudioID = &studio
		}
		if s.Cover {
			v.ImagePath = str(fmt.Sprintf("/api/videos/%d/image?v=1", s.ID))
		}
		if s.External {
			v.RemoteIDs = []cove.RemoteID{{Endpoint: "https://box.test/graphql", RemoteID: "x"}}
		}
		if s.clip {
			parent := 9999
			v.ParentVideoID = &parent
		}
		v.Files = nil
		for i, file := range s.files {
			v.Files = append(v.Files, cove.VideoFile{
				ID: s.ID*10 + i, Path: file.path, Basename: file.path[strings.LastIndexAny(file.path, `/\`)+1:],
				Size: file.size, Duration: file.duration,
			})
		}
	})
}

func (f coveDB) get(id int) srvScene {
	v := f.video(id)
	s := srvScene{
		ID: id, Title: deref(v.Title), Details: deref(v.Details), Date: deref(v.Date),
		Cover: v.ImagePath != nil, Organized: v.Organized, External: len(v.RemoteIDs) > 0, clip: v.ParentVideoID != nil,
		URLs: append([]string(nil), v.URLs...),
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, id := range v.TagIDs {
		s.Tags = append(s.Tags, f.tags[id].Name)
	}
	for _, id := range v.PerfIDs {
		s.Performers = append(s.Performers, f.performers[id].Name)
	}
	if v.StudioID != nil {
		s.Studio = f.studios[*v.StudioID].Name
	}
	return s
}

// traffic records what a server is asked.
type traffic struct {
	mu   sync.Mutex
	raw  strings.Builder
	keys []string // "tagCreate" or "POST /api/tags"
	// before runs ahead of every request; true answers it with an error.
	before func(key, body string) bool
}

func watch(srv importServer) *traffic {
	tr := &traffic{}
	inner := srv.http().Config.Handler
	srv.http().Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dump, _ := httputil.DumpRequest(r, true)
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		key := r.Method + " " + r.URL.Path
		if srv.name() == "stash" {
			var req struct{ Query string }
			_ = json.Unmarshal(body, &req)
			key = "query"
			if strings.HasPrefix(req.Query, "mutation") {
				key = "mutation"
			}
			for _, op := range strings.FieldsFunc(req.Query, func(r rune) bool { return r < 'A' || r > 'z' }) {
				if strings.HasPrefix(op, "find") || strings.HasSuffix(op, "Create") || strings.HasSuffix(op, "Update") {
					key += " " + op
					break
				}
			}
		}
		tr.mu.Lock()
		tr.raw.Write(dump)
		tr.keys = append(tr.keys, key)
		before := tr.before
		tr.mu.Unlock()
		if before != nil && before(key, string(body)) {
			http.Error(w, `{"message":"no"}`, http.StatusBadRequest)
			return
		}
		inner.ServeHTTP(w, r)
	})
	return tr
}

func (tr *traffic) hook(before func(key, body string) bool) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.before = before
}

func (tr *traffic) count(parts ...string) (n int) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	for _, k := range tr.keys {
		if slices.ContainsFunc(parts, func(p string) bool { return strings.Contains(k, p) }) {
			n++
		}
	}
	return n
}

// writes counts the requests that change something.
func (tr *traffic) writes() (n int) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	for _, k := range tr.keys {
		switch {
		case strings.HasPrefix(k, "query"), strings.HasPrefix(k, "GET "), strings.HasSuffix(k, "/find"):
		default:
			n++
		}
	}
	return n
}

// torrentRig is one server, a folder of torrents, a folder of videos and a
// config whose out_dir holds a store that cannot be read.
type torrentRig struct {
	t                 *testing.T
	srv               importServer
	tr                *traffic
	videos, dir, data string
}

func onBothServers(t *testing.T, test func(t *testing.T, r *torrentRig)) {
	t.Helper()
	for _, make := range []func(t *testing.T) importServer{
		func(t *testing.T) importServer { return newStashDB(t) },
		func(t *testing.T) importServer { return coveDB{newFakeCove(t)} },
	} {
		srv := make(t)
		t.Run(srv.name(), func(t *testing.T) { test(t, newTorrentRig(t, srv)) })
	}
}

func newTorrentRig(t *testing.T, srv importServer) *torrentRig {
	t.Helper()
	isolateXDG(t)
	r := &torrentRig{t: t, srv: srv, tr: watch(srv), videos: t.TempDir(), dir: t.TempDir(), data: t.TempDir()}
	putFile(t, r.data, "broken.json", []byte("{"))
	conf := filepath.Join(xdg.ConfigHome, "fss")
	if err := os.MkdirAll(conf, 0o755); err != nil {
		t.Fatal(err)
	}
	yaml := "out_dir: " + strconv.Quote(r.data) + "\n"
	if err := os.WriteFile(filepath.Join(conf, "config.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *torrentRig) run(args ...string) (stdout, stderr string, err error) {
	r.t.Helper()
	return r.command("import", append([]string{"--torrents", r.dir}, args...)...)
}

func (r *torrentRig) command(sub string, args ...string) (stdout, stderr string, err error) {
	r.t.Helper()
	all := append([]string{r.srv.name(), sub, "--url", r.srv.http().URL}, args...)
	stderr = captureStderr(r.t, func() { stdout, err = runGolden(r.t, all...) })
	if err != nil {
		stderr += err.Error()
	}
	return stdout, stderr, err
}

func (r *torrentRig) mustRun(args ...string) string {
	r.t.Helper()
	out, stderr, err := r.run(args...)
	if err != nil {
		r.t.Fatalf("%v\n%s\n%s", err, out, stderr)
	}
	return out + stderr
}

// torrent writes a torrent of one video, described by a title and tags.
func (r *torrentRig) torrent(seed int64, name, title, cover string, tags ...string) {
	r.t.Helper()
	putTorrent(r.t, r.dir, fmt.Sprintf("t%d.torrent", len(baseNames(globAll(r.t, r.dir)))), bdict{
		"metadata": torrentMeta(title, cover, tags...), "info": torrentInfo("folder", torrentVideo{name, videoBody(seed)}),
	})
}

func globAll(t *testing.T, dir string) []string {
	t.Helper()
	list, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// here is a video on this machine; far is one only the server has.
func (r *torrentRig) here(seed int64, name string) srvFile {
	return srvFile{putFile(r.t, r.videos, name, videoBody(seed)), 3 * testPiece, 600}
}

func far(name string) srvFile { return srvFile{"/server/" + name, 3 * testPiece, 600} }

func (r *torrentRig) changelog() []changelogEntry {
	r.t.Helper()
	entries, err := loadChangelog(r.changelogPath())
	if err != nil {
		r.t.Fatal(err)
	}
	return entries
}

func (r *torrentRig) changelogPath() string {
	if r.srv.name() == "cove" {
		return filepath.Join(r.data, coveChangelogName)
	}
	return filepath.Join(r.data, stashChangelogName)
}
