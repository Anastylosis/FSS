package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// unmatchedStash is a Stash that filters by path and pages its scenes, and
// records what it was asked.
type unmatchedStash struct {
	*httptest.Server
	mu      sync.Mutex
	scenes  []map[string]any
	queries []string
	pages   []string // "page/per_page" of each scene query
	keys    []string // the ApiKey headers
}

func newUnmatchedStash(t *testing.T, n int) *unmatchedStash {
	t.Helper()
	s := &unmatchedStash{}
	for i := 1; i <= n; i++ {
		name := fmt.Sprintf("Scene %03d.mp4", i)
		sc := map[string]any{"id": fmt.Sprint(i), "title": "", "files": []map[string]any{{"path": "/v/" + name, "basename": name}}}
		if i == 2 {
			sc["title"] = "The <Second> One"
			sc["performers"] = []map[string]any{{"id": "1", "name": "Jane Eyre"}, {"id": "2", "name": "Hester Prynne"}}
		}
		s.scenes = append(s.scenes, sc)
	}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

func (s *unmatchedStash) serve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Query     string
		Variables struct {
			Filter struct {
				Page    int
				PerPage int `json:"per_page"`
			}
			SceneFilter struct {
				Path struct{ Value string }
			} `json:"scene_filter"`
		}
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queries = append(s.queries, req.Query)
	s.keys = append(s.keys, r.Header.Get("ApiKey"))
	var data any = map[string]any{}
	switch {
	case strings.Contains(req.Query, "systemStatus"):
		data = map[string]any{"systemStatus": map[string]any{"status": "OK"}}
	case strings.Contains(req.Query, "findScenes"):
		f := req.Variables.Filter
		s.pages = append(s.pages, fmt.Sprintf("%d/%d", f.Page, f.PerPage))
		hits := []map[string]any{}
		for _, sc := range s.scenes {
			path := sc["files"].([]map[string]any)[0]["path"].(string)
			if strings.Contains(path, strings.Trim(req.Variables.SceneFilter.Path.Value, `"`)) {
				hits = append(hits, sc)
			}
		}
		start := min((f.Page-1)*f.PerPage, len(hits))
		data = map[string]any{"findScenes": map[string]any{"count": len(hits), "scenes": hits[start:min(start+f.PerPage, len(hits))]}}
	case strings.Contains(req.Query, "findTags"):
		data = map[string]any{"findTags": map[string]any{"tags": []any{}}}
	case strings.Contains(req.Query, "findPerformers"):
		data = map[string]any{"findPerformers": map[string]any{"performers": []any{}}}
	case strings.Contains(req.Query, "findStudios"):
		data = map[string]any{"findStudios": map[string]any{"studios": []any{}}}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func (s *unmatchedStash) seen() (queries, pages, keys []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.queries...), append([]string(nil), s.pages...), append([]string(nil), s.keys...)
}

func newUnmatchedCove(t *testing.T, n int) *fakeCove {
	t.Helper()
	f := newFakeCove(t)
	f.token = coveTestToken
	jane := f.addPerformer("Jane Eyre", "")
	for i := 1; i <= n; i++ {
		f.addVideo(i, fmt.Sprintf("Scene %03d.mp4", i), func(v *fakeVideo) {
			if i == 2 {
				title := "The <Second> One"
				v.Title, v.PerfIDs = &title, []int{jane}
			}
		})
	}
	return f
}

// The text goldens were written before these commands gained --offset and
// --format json.
func TestGoldenUnmatched(t *testing.T) {
	st, cv := newUnmatchedStash(t, 3), newUnmatchedCove(t, 3)
	for _, srv := range []struct {
		name string
		args []string
	}{
		{"stash", []string{"stash", "unmatched", "--url", st.URL}},
		{"cove", []string{"cove", "unmatched", "--url", cv.srv.URL, "--api-token", coveTestToken}},
	} {
		for _, tc := range []struct {
			name string
			args []string
		}{
			{"", nil},
			{"_top", []string{"--top", "2"}},
			{"_all", []string{"--top", "0"}},
			{"_none", []string{"--filter", "nothing"}},
		} {
			out, err := runGolden(t, append(append([]string(nil), srv.args...), tc.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			checkGolden(t, srv.name+"_unmatched"+tc.name+".text.golden", out)
		}
		for _, tc := range []struct {
			name string
			args []string
		}{
			{"_offset.text", []string{"--top", "1", "--offset", "1"}},
			{"_past_end.text", []string{"--offset", "9"}},
			{".json", []string{"--format", "json"}},
			{"_offset.json", []string{"--top", "1", "--offset", "1", "--format", "json"}},
			{"_all.json", []string{"--top", "0", "--offset", "2", "--format", "json"}},
			{"_none.json", []string{"--filter", "nothing", "--format", "json"}},
		} {
			out, err := runGolden(t, append(append([]string(nil), srv.args...), tc.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			checkGolden(t, srv.name+"_unmatched"+tc.name+".golden", out)
		}
	}
}

func listUnmatchedCove(t *testing.T, f *fakeCove, args ...string) error {
	t.Helper()
	defer resetAllFlags(rootCmd)
	coveUnmatchedCmd.InheritedFlags() // merges --url and --api-token into Flags()
	if err := coveUnmatchedCmd.ParseFlags(append([]string{"--url", f.srv.URL, "--api-token", coveTestToken}, args...)); err != nil {
		t.Fatal(err)
	}
	return runCoveUnmatched(coveUnmatchedCmd, nil)
}

func TestUnmatchedJSONErrors(t *testing.T) {
	st, cv := newUnmatchedStash(t, 1), newUnmatchedCove(t, 1)
	const dead = "http://127.0.0.1:1"
	stash := []string{"stash", "unmatched", "--api-key", "key-SECRET-1", "--url"}
	cove := []string{"cove", "unmatched", "--api-token", coveTestToken, "--url"}
	for _, tc := range []struct {
		name string
		args []string
		code string
	}{
		{"stash down", append(slices.Clone(stash), dead), codeStashUnreachable},
		{"cove down", append(slices.Clone(cove), dead), codeCoveUnreachable},
		{"cove token refused", []string{"cove", "unmatched", "--url", cv.srv.URL, "--api-token", "tok-WRONG-9"}, codeConfig},
		{"stash performer", append(slices.Clone(stash), st.URL, "--performer", "Nobody"), codeInvalidArgs},
		{"cove performer", append(slices.Clone(cove), cv.srv.URL, "--performer", "Nobody"), codeInvalidArgs},
		{"cove studio", append(slices.Clone(cove), cv.srv.URL, "--studio", "Nowhere", "--offset", "1"), codeInvalidArgs},
		{"stash offset", append(slices.Clone(stash), st.URL, "--offset", "-1"), codeInvalidArgs},
		{"cove offset", append(slices.Clone(cove), cv.srv.URL, "--offset", "-1"), codeInvalidArgs},
	} {
		out, err := runGolden(t, append(tc.args, "--format", "json")...)
		var env struct {
			OK     bool
			Result any
			Error  *jsonError
		}
		if jErr := json.Unmarshal([]byte(out), &env); jErr != nil {
			t.Fatalf("%s: %v\n%s", tc.name, jErr, out)
		}
		if err == nil || env.OK || env.Result != nil || env.Error == nil || env.Error.Code != tc.code {
			t.Errorf("%s: err=%v envelope=%s, want code %s", tc.name, err, out, tc.code)
		}
		if strings.Contains(out, "SECRET") || strings.Contains(out, "WRONG") {
			t.Errorf("%s: the credential is in the output: %s", tc.name, out)
		}
	}
}

func TestUnmatchedOffsetReadsOnlyItsPages(t *testing.T) {
	st, cv := newUnmatchedStash(t, 900), newUnmatchedCove(t, 900)
	if _, err := runGolden(t, "stash", "unmatched", "--url", st.URL, "--top", "50", "--offset", "120"); err != nil {
		t.Fatal(err)
	}
	if _, pages, _ := st.seen(); !slices.Equal(pages, []string{"3/50", "4/50"}) {
		t.Errorf("Stash pages = %v", pages)
	}
	if err := listUnmatchedCove(t, cv, "--top", "50", "--offset", "120", "--format", "json"); err != nil {
		t.Fatal(err)
	}
	// One for the token check, two for the window.
	if n := cv.count("POST /api/videos/find"); n != 3 {
		t.Errorf("Cove was asked %d times for videos", n)
	}
}

func TestFetchWindow(t *testing.T) {
	all := make([]int, 2345)
	for i := range all {
		all[i] = i
	}
	for _, w := range []struct{ offset, limit, requests int }{
		{0, 50, 1}, {100, 50, 1}, {120, 50, 2}, {2300, 50, 1}, {2340, 50, 1}, {2344, 1, 1},
		{2345, 50, 1}, {9999, 50, 1}, {math.MaxInt, 500, 1}, {10, 2000, 3}, {1, 5000, 3},
	} {
		requests := 0
		got, total, err := fetchWindow(w.offset, w.limit, func(page, per int) ([]int, int, error) {
			requests++
			if page < 1 || per < 1 || per > serverMaxPage || (page-1)*per > math.MaxInt32 {
				t.Fatalf("%+v: asked for page %d of %d", w, page, per)
			}
			from, to := pageBounds(len(all), (page-1)*per, per)
			return all[from:to], len(all), nil
		})
		from, to := pageBounds(len(all), w.offset, w.limit)
		if err != nil || total != len(all) || !slices.Equal(got, all[from:to]) || requests != w.requests {
			t.Errorf("%+v: %d items, total %d, %d requests, err %v", w, len(got), total, requests, err)
		}
	}
	boom := errors.New("boom")
	if _, _, err := fetchWindow(0, 5, func(int, int) ([]int, int, error) { return nil, 0, boom }); !errors.Is(err, boom) {
		t.Errorf("err = %v", err)
	}
}
