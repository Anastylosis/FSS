package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cove "github.com/Anastylosis/cove-go"
)

// fakeCove is an in-memory Cove REST server: the subset of endpoints cove-go
// calls, with hooks for failures, delays and create races.
type fakeCove struct {
	t   *testing.T
	srv *httptest.Server

	mu         sync.Mutex
	token      string
	next       int
	videos     map[int]*fakeVideo
	tags       map[int]*cove.Tag
	performers map[int]*cove.Performer
	studios    map[int]*cove.Studio
	covers     map[int][]byte
	log        []string // "METHOD /path" for every authorised request
	bodies     map[string][]string

	failOn      map[string]int           // "METHOD /path" -> status
	failBody    string                   // message for failOn answers
	hangOn      map[string]time.Duration // delay the answer, after applying the write
	hangNoOp    bool                     // a delayed write is not applied at all
	raceCreate  map[string]bool          // name made by "someone else" just before our create
	blankPaths  bool                     // withhold file paths
	staleCounts bool                     // entities claim no videos use them
}

type fakeVideo struct {
	cove.Video
	PerfIDs []int
}

func newFakeCove(t *testing.T) *fakeCove {
	f := &fakeCove{
		t: t, next: 100,
		videos: map[int]*fakeVideo{}, tags: map[int]*cove.Tag{}, performers: map[int]*cove.Performer{},
		studios: map[int]*cove.Studio{}, covers: map[int][]byte{}, bodies: map[string][]string{},
		failOn: map[string]int{}, hangOn: map[string]time.Duration{}, raceCreate: map[string]bool{},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeCove) addVideo(id int, basename string, mod func(v *fakeVideo)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := &fakeVideo{Video: cove.Video{ID: id, URLs: []string{}, Files: []cove.VideoFile{{
		ID: id * 10, Path: "/media/" + basename, Basename: basename, Duration: 600,
	}}}}
	if mod != nil {
		mod(v)
	}
	v.UpdatedAt = editTime(0)
	if old := f.videos[id]; old != nil {
		v.UpdatedAt = old.UpdatedAt.Add(time.Minute)
	}
	f.videos[id] = v
}

func (f *fakeCove) addTag(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	f.tags[f.next] = &cove.Tag{ID: f.next, Name: name}
	return f.next
}

func (f *fakeCove) addPerformer(name, disambiguation string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	p := &cove.Performer{ID: f.next, Name: name}
	if disambiguation != "" {
		p.Disambiguation = &disambiguation
	}
	f.performers[f.next] = p
	return f.next
}

func (f *fakeCove) addStudio(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	f.studios[f.next] = &cove.Studio{ID: f.next, Name: name}
	return f.next
}

func (f *fakeCove) video(id int) fakeVideo {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := *f.videos[id]
	v.URLs = append([]string(nil), v.URLs...)
	v.TagIDs = append([]int(nil), v.TagIDs...)
	v.PerfIDs = append([]int(nil), v.PerfIDs...)
	return v
}

func (f *fakeCove) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.log...)
}

func (f *fakeCove) count(prefix string) int {
	n := 0
	for _, r := range f.requests() {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

func (f *fakeCove) bodiesOf(key string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.bodies[key]...)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeCove) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	key := r.Method + " " + path
	if key == "GET /api/system/status" {
		writeJSON(w, 200, map[string]any{"version": cove.TestedCoveVersion, "authEnabled": f.token != ""})
		return
	}
	if f.token != "" && r.Header.Get("Authorization") != "Bearer "+f.token {
		writeJSON(w, 401, map[string]string{"code": "UNAUTHORIZED", "message": "missing or bad token"})
		return
	}
	body, _ := io.ReadAll(r.Body)

	f.mu.Lock()
	f.log = append(f.log, key)
	f.bodies[key] = append(f.bodies[key], string(body))
	status, fail := f.failOn[key]
	hang := f.hangOn[key]
	f.mu.Unlock()

	if fail {
		writeJSON(w, status, map[string]string{"code": "REFUSED", "message": f.failBody})
		return
	}
	if hang > 0 && f.hangNoOp {
		time.Sleep(hang)
		writeJSON(w, 504, map[string]string{"message": "late"})
		return
	}

	f.mu.Lock()
	status, out := f.route(r, path, body)
	f.mu.Unlock()
	// Applied, but answered too late for the client to know.
	time.Sleep(hang)
	if status == 0 {
		w.WriteHeader(204)
		return
	}
	writeJSON(w, status, out)
}

func idAfter(path, prefix string) (int, string, bool) {
	rest, ok := strings.CutPrefix(path, prefix)
	if !ok {
		return 0, "", false
	}
	idPart, tail, _ := strings.Cut(rest, "/")
	id, err := strconv.Atoi(idPart)
	return id, tail, err == nil
}

func notFound() (int, any) { return 404, map[string]string{"title": "Not Found"} }

func (f *fakeCove) route(r *http.Request, path string, body []byte) (int, any) {
	switch {
	case r.Method == "POST" && path == "/api/videos/find":
		return f.findVideos(body)
	case r.Method == "POST" && path == "/api/videos/bulk":
		return f.bulk(body)
	case r.Method == "GET" && path == "/api/tags/lookup":
		out := []cove.Tag{}
		for _, t := range f.tags {
			out = append(out, *t)
		}
		return 200, out
	case r.Method == "POST" && strings.HasSuffix(path, "/find"):
		return f.findEntities(strings.TrimSuffix(path, "/find"), body)
	case strings.HasPrefix(path, "/api/videos/"):
		id, tail, ok := idAfter(path, "/api/videos/")
		v := f.videos[id]
		if !ok || v == nil {
			return notFound()
		}
		switch {
		case tail == "image" && r.Method == "POST":
			f.covers[id] = body
			img := fmt.Sprintf("/api/videos/%d/image?v=1&access_token=%s", id, f.token)
			v.ImagePath = &img
			v.UpdatedAt = v.UpdatedAt.Add(time.Minute)
			return 0, nil
		case tail == "" && r.Method == "GET":
			return 200, f.full(v)
		case tail == "" && r.Method == "PUT":
			return f.put(v, body)
		}
	case r.Method == "POST" && (path == "/api/tags" || path == "/api/performers" || path == "/api/studios"):
		return f.create(path, body)
	default:
		for _, kind := range []string{"/api/tags/", "/api/performers/", "/api/studios/"} {
			if id, _, ok := idAfter(path, kind); ok {
				return f.entity(r.Method, kind, id)
			}
		}
	}
	return notFound()
}

// list renders a video as a list result: tag ids only, no tag names.
func (f *fakeCove) list(v *fakeVideo) cove.Video {
	out := v.Video
	out.Tags = nil
	out.TagIDs = append([]int{}, v.TagIDs...)
	out.Performers = nil
	for _, id := range v.PerfIDs {
		p := f.performers[id]
		out.Performers = append(out.Performers, cove.PerformerRef{ID: p.ID, Name: p.Name, Disambiguation: p.Disambiguation})
	}
	if v.StudioID != nil {
		if s := f.studios[*v.StudioID]; s != nil {
			out.StudioName = &s.Name
		}
	}
	if v.ImagePath != nil {
		img := *v.ImagePath
		if !strings.Contains(img, "access_token") {
			img += "&access_token=" + f.token
		}
		out.ImagePath = &img
	}
	out.Files = append([]cove.VideoFile(nil), v.Files...)
	if f.blankPaths {
		for i := range out.Files {
			out.Files[i].Path, out.Files[i].Basename = "", ""
		}
	}
	return out
}

func (f *fakeCove) full(v *fakeVideo) cove.Video {
	out := f.list(v)
	for _, id := range v.TagIDs {
		if t := f.tags[id]; t != nil {
			out.Tags = append(out.Tags, cove.Tag{ID: t.ID, Name: t.Name})
		}
	}
	return out
}

func (f *fakeCove) findVideos(body []byte) (int, any) {
	var q struct {
		FindFilter struct {
			Page, PerPage int
		} `json:"findFilter"`
		ObjectFilter struct {
			PathCriterion       *struct{ Value string } `json:"pathCriterion"`
			PerformersCriterion *struct{ Value []int }  `json:"performersCriterion"`
			StudiosCriterion    *struct{ Value []int }  `json:"studiosCriterion"`
			TagsCriterion       *struct{ Value []int }  `json:"tagsCriterion"`
			RemoteIDCount       *struct {
				Modifier string
			} `json:"remoteIdCountCriterion"`
		} `json:"objectFilter"`
	}
	if err := json.Unmarshal(body, &q); err != nil {
		return 400, map[string]string{"message": err.Error()}
	}
	of := q.ObjectFilter
	var ids []int
	for id := range f.videos {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	var items []cove.Video
	for _, id := range ids {
		v := f.videos[id]
		if of.PathCriterion != nil && !strings.Contains(strings.ToLower(v.Files[0].Path), strings.ToLower(of.PathCriterion.Value)) {
			continue
		}
		if of.RemoteIDCount != nil && (len(v.RemoteIDs) > 0) != (of.RemoteIDCount.Modifier == "greaterThan") {
			continue
		}
		if of.PerformersCriterion != nil && !anyIn(v.PerfIDs, of.PerformersCriterion.Value) {
			continue
		}
		if of.StudiosCriterion != nil && (v.StudioID == nil || !anyIn([]int{*v.StudioID}, of.StudiosCriterion.Value)) {
			continue
		}
		if of.TagsCriterion != nil && !anyIn(v.TagIDs, of.TagsCriterion.Value) {
			continue
		}
		items = append(items, f.list(v))
	}
	total := len(items)
	start := (q.FindFilter.Page - 1) * q.FindFilter.PerPage
	if start > len(items) {
		start = len(items)
	}
	end := min(start+q.FindFilter.PerPage, len(items))
	return 200, map[string]any{"totalCount": total, "items": append([]cove.Video{}, items[start:end]...)}
}

func anyIn(have, want []int) bool {
	for _, h := range have {
		for _, w := range want {
			if h == w {
				return true
			}
		}
	}
	return false
}

func (f *fakeCove) findEntities(kind string, body []byte) (int, any) {
	var q struct {
		FindFilter   struct{ Page, PerPage int } `json:"findFilter"`
		ObjectFilter struct {
			Name             string                  `json:"name"`
			AliasesCriterion *struct{ Value string } `json:"aliasesCriterion"`
		} `json:"objectFilter"`
	}
	_ = json.Unmarshal(body, &q)
	match := func(name string, aliases []string) bool {
		if a := q.ObjectFilter.AliasesCriterion; a != nil {
			for _, al := range aliases {
				if strings.Contains(strings.ToLower(al), strings.ToLower(a.Value)) {
					return true
				}
			}
			return false
		}
		return strings.Contains(strings.ToLower(name), strings.ToLower(q.ObjectFilter.Name))
	}
	var items []any
	switch kind {
	case "/api/tags":
		for _, id := range slices.Sorted(maps.Keys(f.tags)) {
			t := f.tags[id]
			if match(t.Name, t.Aliases) {
				items = append(items, t)
			}
		}
	case "/api/performers":
		for _, id := range slices.Sorted(maps.Keys(f.performers)) {
			p := f.performers[id]
			if match(p.Name, p.Aliases) {
				items = append(items, p)
			}
		}
	case "/api/studios":
		for _, id := range slices.Sorted(maps.Keys(f.studios)) {
			s := f.studios[id]
			if match(s.Name, s.Aliases) {
				items = append(items, s)
			}
		}
	}
	total := len(items)
	if per := q.FindFilter.PerPage; per > 0 {
		start := min((q.FindFilter.Page-1)*per, total)
		items = items[start:min(start+per, total)]
	}
	return 200, map[string]any{"totalCount": total, "items": append([]any{}, items...)}
}

func (f *fakeCove) taken(kind, name, disambiguation string) bool {
	switch kind {
	case "/api/tags":
		for _, t := range f.tags {
			if strings.EqualFold(t.Name, name) {
				return true
			}
			for _, a := range t.Aliases {
				if strings.EqualFold(a, name) {
					return true
				}
			}
		}
	case "/api/performers":
		for _, p := range f.performers {
			d := ""
			if p.Disambiguation != nil {
				d = *p.Disambiguation
			}
			if strings.EqualFold(p.Name, name) && strings.EqualFold(d, disambiguation) {
				return true
			}
		}
	case "/api/studios":
		for _, s := range f.studios {
			if strings.EqualFold(s.Name, name) {
				return true
			}
		}
	}
	return false
}

func (f *fakeCove) insert(kind, name, disambiguation string) any {
	f.next++
	switch kind {
	case "/api/tags":
		f.tags[f.next] = &cove.Tag{ID: f.next, Name: name}
		return f.tags[f.next]
	case "/api/performers":
		p := &cove.Performer{ID: f.next, Name: name}
		if disambiguation != "" {
			p.Disambiguation = &disambiguation
		}
		f.performers[f.next] = p
		return p
	default:
		f.studios[f.next] = &cove.Studio{ID: f.next, Name: name}
		return f.studios[f.next]
	}
}

func (f *fakeCove) create(kind string, body []byte) (int, any) {
	var in struct {
		Name           string `json:"name"`
		Disambiguation string `json:"disambiguation"`
	}
	_ = json.Unmarshal(body, &in)
	if f.raceCreate[in.Name] {
		delete(f.raceCreate, in.Name)
		f.insert(kind, in.Name, in.Disambiguation)
	}
	if strings.TrimSpace(in.Name) == "" {
		return 400, map[string]string{"message": "name required"}
	}
	if f.taken(kind, in.Name, in.Disambiguation) {
		return 409, map[string]string{"code": "NAME_CONFLICT", "message": "name taken"}
	}
	return 201, f.insert(kind, in.Name, in.Disambiguation)
}

func (f *fakeCove) entity(method, kind string, id int) (int, any) {
	var v any
	var ok bool
	switch kind {
	case "/api/tags/":
		v, ok = f.tags[id]
	case "/api/performers/":
		v, ok = f.performers[id]
	case "/api/studios/":
		v, ok = f.studios[id]
	}
	if !ok {
		return notFound()
	}
	switch method {
	case "GET":
		return 200, f.counted(v)
	case "DELETE":
		delete(f.tags, id)
		delete(f.performers, id)
		delete(f.studios, id)
		for _, vid := range f.videos {
			vid.TagIDs = without(vid.TagIDs, id)
			vid.PerfIDs = without(vid.PerfIDs, id)
		}
		return 0, nil
	}
	return 405, map[string]string{"message": "method"}
}

// counted is the entity with its video count, unless staleCounts is set.
func (f *fakeCove) counted(entity any) any {
	uses := func(has func(v *fakeVideo) bool) (n int) {
		for _, v := range f.videos {
			if !f.staleCounts && has(v) {
				n++
			}
		}
		return n
	}
	switch e := entity.(type) {
	case *cove.Tag:
		out := *e
		out.VideoCount = uses(func(v *fakeVideo) bool { return anyIn(v.TagIDs, []int{e.ID}) })
		return out
	case *cove.Performer:
		out := *e
		out.VideoCount = uses(func(v *fakeVideo) bool { return anyIn(v.PerfIDs, []int{e.ID}) })
		return out
	case *cove.Studio:
		out := *e
		out.VideoCount = uses(func(v *fakeVideo) bool { return v.StudioID != nil && *v.StudioID == e.ID })
		return out
	}
	return entity
}

func without(ids []int, id int) []int {
	var out []int
	for _, x := range ids {
		if x != id {
			out = append(out, x)
		}
	}
	return out
}

func (f *fakeCove) put(v *fakeVideo, body []byte) (int, any) {
	var in map[string]json.RawMessage
	if err := json.Unmarshal(body, &in); err != nil {
		return 400, map[string]string{"message": err.Error()}
	}
	str := func(key string, dst **string) {
		raw, ok := in[key]
		if !ok || string(raw) == "null" {
			return
		}
		var s string
		_ = json.Unmarshal(raw, &s)
		if strings.TrimSpace(s) == "" {
			*dst = nil
			return
		}
		*dst = &s
	}
	v.UpdatedAt = v.UpdatedAt.Add(time.Minute)
	str("title", &v.Title)
	str("details", &v.Details)
	str("date", &v.Date)
	if raw, ok := in["organized"]; ok {
		_ = json.Unmarshal(raw, &v.Organized)
	}
	if raw, ok := in["studioId"]; ok && string(raw) != "null" {
		var id int
		_ = json.Unmarshal(raw, &id)
		if f.studios[id] == nil {
			return 400, map[string]string{"message": "no such studio"}
		}
		v.StudioID = &id
	}
	if raw, ok := in["urls"]; ok {
		var urls []string
		_ = json.Unmarshal(raw, &urls)
		v.URLs = urls
	}
	if raw, ok := in["clearFields"]; ok {
		var fields []string
		_ = json.Unmarshal(raw, &fields)
		for _, c := range fields {
			switch c {
			case "date":
				v.Date = nil
			case "studioId":
				v.StudioID = nil
			}
		}
	}
	return 200, f.full(v)
}

func (f *fakeCove) bulk(body []byte) (int, any) {
	var in struct {
		IDs           []int  `json:"ids"`
		TagIDs        []int  `json:"tagIds"`
		TagMode       string `json:"tagMode"`
		PerformerIDs  []int  `json:"performerIds"`
		PerformerMode string `json:"performerMode"`
	}
	_ = json.Unmarshal(body, &in)
	n := 0
	for _, id := range in.IDs {
		v := f.videos[id]
		if v == nil {
			continue
		}
		n++
		v.TagIDs = applyMode(v.TagIDs, in.TagIDs, in.TagMode)
		v.PerfIDs = applyMode(v.PerfIDs, in.PerformerIDs, in.PerformerMode)
		v.UpdatedAt = v.UpdatedAt.Add(time.Minute)
	}
	return 200, map[string]int{"updated": n}
}

func applyMode(cur, ids []int, mode string) []int {
	switch mode {
	case "add":
		for _, id := range ids {
			if !anyIn(cur, []int{id}) {
				cur = append(cur, id)
			}
		}
	case "remove":
		for _, id := range ids {
			cur = without(cur, id)
		}
	}
	return cur
}
