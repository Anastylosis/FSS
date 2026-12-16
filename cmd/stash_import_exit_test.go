package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const exitTestScenes = `[
 {"id":"7","title":"","stash_ids":[{"endpoint":"e","stash_id":"s"}],"files":[{"path":"/v/Some Title.mp4","basename":"Some Title.mp4"}]},
 {"id":"8","title":"","stash_ids":[{"endpoint":"e","stash_id":"s"}],"files":[{"path":"/w/Some Title.mp4","basename":"Some Title.mp4"}]}]`

// exitStashServer answers like a Stash holding two matching scenes; failOp
// names the mutation that errors.
func exitStashServer(t *testing.T, failOp string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Query string `json:"query"`
		}
		_ = json.Unmarshal(body, &req)
		q := req.Query
		w.Header().Set("Content-Type", "application/json")
		// A failing bulk update fails only the tag add, so the performers
		// still land and there is something to put in the changelog.
		if failOp != "" && strings.Contains(q, failOp) && (failOp != "bulkSceneUpdate" || strings.Contains(string(body), "tag_ids")) {
			_, _ = fmt.Fprint(w, `{"errors":[{"message":"boom"}]}`)
			return
		}
		resp := `{}`
		switch {
		case strings.Contains(q, "systemStatus"):
			resp = `{"systemStatus":{"status":"OK"}}`
		case strings.Contains(q, "findScenes"):
			resp = fmt.Sprintf(`{"findScenes":{"count":2,"scenes":%s}}`, exitTestScenes)
		case strings.Contains(q, "findTags"):
			resp = `{"findTags":{"tags":[]}}`
		case strings.Contains(q, "tagCreate"):
			resp = `{"tagCreate":{"id":"t1"}}`
		case strings.Contains(q, "findPerformers"):
			resp = `{"findPerformers":{"performers":[]}}`
		case strings.Contains(q, "performerCreate"):
			resp = `{"performerCreate":{"id":"p1"}}`
		case strings.Contains(q, "findStudios"):
			resp = `{"findStudios":{"studios":[]}}`
		case strings.Contains(q, "bulkSceneUpdate"):
			resp = `{"bulkSceneUpdate":[{"id":"7"}]}`
		case strings.Contains(q, "findScene("):
			resp = `{"findScene":{"id":"7"}}`
		case strings.Contains(q, "sceneUpdate"):
			resp = `{"sceneUpdate":{"id":"7"}}`
		}
		_, _ = fmt.Fprintf(w, `{"data":%s}`, resp)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestStashImportApplyExitsNonZeroOnPartialAndFailed(t *testing.T) {
	cases := []struct {
		name, failOp string
		wantErr      bool
		partial, bad int
	}{
		{"clean", "", false, 0, 0},
		{"partial", "bulkSceneUpdate", true, 2, 0},
		{"failed", "sceneUpdate(", true, 0, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, o := importCoreFixture(t)
			c.Stash.URL = exitStashServer(t, tc.failOp).URL
			var prose bytes.Buffer
			o.prose, o.apply, o.quiet = &prose, true, true
			res, err := stashImportCore(context.Background(), c, o)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want error: %v\n%s", err, tc.wantErr, prose.String())
			}
			if res == nil || res.Stats.Partial != tc.partial || res.Stats.Failed != tc.bad {
				t.Fatalf("stats = %+v, want every scene processed (partial %d, failed %d)", res, tc.partial, tc.bad)
			}
			if !tc.wantErr {
				return
			}
			if exitCodeOf(err) != ExitFailure || !isReported(err) {
				t.Errorf("exit code %d reported %v", exitCodeOf(err), isReported(err))
			}
			var env bytes.Buffer
			writeEnvelope(&env, "stash import", res, err)
			var got struct {
				OK    bool `json:"ok"`
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if e := json.Unmarshal(env.Bytes(), &got); e != nil {
				t.Fatal(e)
			}
			if got.OK || got.Error.Code != codeError {
				t.Errorf("envelope ok=%v code=%q, want ok false and %q", got.OK, got.Error.Code, codeError)
			}
			if tc.partial > 0 {
				if _, e := os.Stat(filepath.Join(c.OutDir, "fss-stashbox-changelog.json")); e != nil {
					t.Errorf("changelog not written for a partial run: %v", e)
				}
			}
		})
	}
}
