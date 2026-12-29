package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	cove "github.com/Anastylosis/cove-go"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
)

const coveTestToken = "tok-SECRET-1234"

func (f *fakeCove) target() coveTarget {
	return newCoveTarget(cove.NewClient(f.srv.URL, cove.WithAPIToken(f.token)), f.srv.URL)
}

// shortTarget times out before a hung request answers, leaving its outcome
// unknown.
func (f *fakeCove) shortTarget() coveTarget {
	return newCoveTarget(cove.NewClient(f.srv.URL, cove.WithAPIToken(f.token),
		cove.WithHTTPClient(&http.Client{Timeout: 150 * time.Millisecond})), f.srv.URL)
}

// coveFixture is a Cove with video 7 ("Some Title.mp4", some details and one
// URL) and an FSS source that matches it.
func coveFixture(t *testing.T, scene func(*models.Scene)) (*fakeCove, *config.Config, coveImportOpts) {
	t.Helper()
	f := newFakeCove(t)
	f.token = coveTestToken
	f.addVideo(7, "Some Title.mp4", func(v *fakeVideo) {
		d := "Old details"
		v.Details = &d
		v.URLs = []string{"https://old.example/7"}
	})
	dir := t.TempDir()
	s := models.Scene{
		ID: "1", SiteID: "example", StudioURL: "https://example.com", Title: "Some Title",
		URL: "https://example.com/1", Performers: []string{"Jane"}, Tags: []string{"Tag One"},
		Studio: "Studio X", Description: "New details", Date: time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC),
		ScrapedAt: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	if scene != nil {
		scene(&s)
	}
	writeScenesFile(t, dir, "s.json", "https://example.com", []models.Scene{s})
	c := config.Defaults()
	c.OutDir = dir
	c.Cove.URL = f.srv.URL
	c.Cove.APIToken = coveTestToken
	c.Cove.ResolutionTags = false
	return f, c, coveImportOpts{imp: stashImportOpts{src: sourceOpts{dir: dir}}}
}

func runCoveImportCore(t *testing.T, target pushTarget, c *config.Config, o coveImportOpts) (*coveImportResultJSON, string, error) {
	t.Helper()
	var prose bytes.Buffer
	o.imp.prose = &prose
	var res *coveImportResultJSON
	var err error
	stderr := captureStderr(t, func() { res, err = coveImportCoreOn(context.Background(), c, target, o) })
	return res, prose.String() + stderr, err
}

func coveChangelog(t *testing.T, dir string) []changelogEntry {
	t.Helper()
	entries, err := loadChangelog(filepath.Join(dir, coveChangelogName))
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestCoveImportDryRunWritesNothing(t *testing.T) {
	f, c, o := coveFixture(t, nil)
	res, prose, err := runCoveImportCore(t, f.target(), c, o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Apply || res.Stats.Matched != 1 || len(res.Scenes) != 1 || res.Scenes[0].CoveVideoID != "7" {
		t.Fatalf("res = %+v", res)
	}
	wc := res.WouldCreate
	if !reflect.DeepEqual(wc.Performers, []string{"Jane"}) || !reflect.DeepEqual(wc.Studios, []string{"Studio X"}) ||
		!reflect.DeepEqual(wc.Tags, []string{"Tag One", "fss_import"}) {
		t.Errorf("wouldCreate = %+v", wc)
	}
	for _, r := range f.requests() {
		if !strings.HasPrefix(r, "GET ") && !strings.HasSuffix(r, "/find") {
			t.Errorf("dry run wrote: %s", r)
		}
	}
	for _, want := range []string{"Connected to Cove", "Querying Cove videos", "/video/7", "details: Old details → New details"} {
		if !strings.Contains(prose, want) {
			t.Errorf("prose lacks %q:\n%s", want, prose)
		}
	}
	if _, err := os.Stat(filepath.Join(c.OutDir, coveChangelogName)); !os.IsNotExist(err) {
		t.Errorf("dry run wrote a changelog: %v", err)
	}
}

func TestCoveImportApplyJournalsAndRevertRestores(t *testing.T) {
	f, c, o := coveFixture(t, nil)
	keep := f.addTag("Kept")
	f.mu.Lock()
	f.videos[7].TagIDs = []int{keep}
	f.mu.Unlock()
	o.imp.apply = true
	res, out, err := runCoveImportCore(t, f.target(), c, o)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if res.Stats.Updated != 1 || res.Stats.Partial+res.Stats.Failed != 0 {
		t.Fatalf("stats = %+v failures = %+v", res.Stats, res.Failures)
	}
	v := f.video(7)
	if deref(v.Title) != "Some Title" || deref(v.Details) != "New details" || deref(v.Date) != "2025-01-02" || v.StudioID == nil {
		t.Errorf("video = %+v", v.Video)
	}
	if !reflect.DeepEqual(v.URLs, []string{"https://old.example/7", "https://example.com/1"}) {
		t.Errorf("urls = %v: the existing one must survive the replace", v.URLs)
	}
	if len(v.TagIDs) != 3 || len(v.PerfIDs) != 1 {
		t.Errorf("tags = %v performers = %v", v.TagIDs, v.PerfIDs)
	}
	puts := f.bodiesOf("PUT /api/videos/7")
	if len(puts) < 2 || !strings.Contains(puts[len(puts)-1], `"urls":["https://old.example/7","https://example.com/1"]`) {
		t.Errorf("url write = %v, want the whole list replaced", puts)
	}

	// No remote id, still journaled, with the whole previous details, keyed
	// by cove_video_id.
	raw, err := os.ReadFile(filepath.Join(c.OutDir, coveChangelogName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"cove_video_id": "7"`)) || bytes.Contains(raw, []byte("stash_scene_id")) {
		t.Errorf("changelog keys:\n%s", raw)
	}
	entries := coveChangelog(t, c.OutDir)
	if len(entries) != 1 || entries[0].StashSceneID != "7" {
		t.Fatalf("changelog = %+v", entries)
	}
	d := entries[0].Changes["details"]
	if d.FromFull == nil || *d.FromFull != "Old details" {
		t.Errorf("details entry = %+v", d)
	}
	if res.ChangelogPath != filepath.Join(c.OutDir, coveChangelogName) {
		t.Errorf("changelogPath = %q", res.ChangelogPath)
	}

	stdout := captureStdout(t, func() {
		if err := printCoveRevert(context.Background(), c, f.target(), coveRevertOpts{revertOpts: revertOpts{sceneIDs: []string{"7"}, apply: true}}); err != nil {
			t.Error(err)
		}
	})
	v = f.video(7)
	if v.Title != nil || deref(v.Details) != "Old details" || v.Date != nil || v.StudioID != nil {
		t.Errorf("after revert video = %+v\n%s", v.Video, stdout)
	}
	if !reflect.DeepEqual(v.URLs, []string{"https://old.example/7"}) || !reflect.DeepEqual(v.TagIDs, []int{keep}) || len(v.PerfIDs) != 0 {
		t.Errorf("after revert urls=%v tags=%v perfs=%v", v.URLs, v.TagIDs, v.PerfIDs)
	}
	if !strings.Contains(stdout, `details: "New details" → "Old details"`) {
		t.Errorf("revert plan:\n%s", stdout)
	}
	if e := coveChangelog(t, c.OutDir); e[0].RevertedAt == nil {
		t.Error("entry not stamped reverted")
	}
}

func TestCoveRevertClearsDetailsThatWereEmpty(t *testing.T) {
	f, c, o := coveFixture(t, nil)
	f.mu.Lock()
	f.videos[7].Details = nil
	f.mu.Unlock()
	o.imp.apply = true
	o.imp.fields = []string{"details"}
	if _, out, err := runCoveImportCore(t, f.target(), c, o); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if deref(f.video(7).Details) != "New details" {
		t.Fatal("details not written")
	}
	captureStdout(t, func() {
		if err := printCoveRevert(context.Background(), c, f.target(), coveRevertOpts{revertOpts: revertOpts{sceneIDs: []string{"7"}, apply: true, fields: []string{"details"}}}); err != nil {
			t.Error(err)
		}
	})
	if v := f.video(7); v.Details != nil {
		t.Errorf("details = %q, want cleared", *v.Details)
	}
	bodies := f.bodiesOf("PUT /api/videos/7")
	if last := bodies[len(bodies)-1]; !strings.Contains(last, `"details":""`) {
		t.Errorf("clear body = %s", last)
	}
}

func TestCoveRevertFieldsAndMissingChangelog(t *testing.T) {
	f, c, _ := coveFixture(t, nil)
	err := printCoveRevert(context.Background(), c, f.target(), coveRevertOpts{revertOpts: revertOpts{sceneIDs: []string{"7"}}})
	if err == nil || !strings.Contains(err.Error(), "fss cove import --apply") {
		t.Errorf("missing changelog: %v", err)
	}
	err = printCoveRevert(context.Background(), c, f.target(), coveRevertOpts{revertOpts: revertOpts{sceneIDs: []string{"7"}, fields: []string{"cover"}}})
	if err == nil || toJSONError(err).Code != codeInvalidArgs || !strings.Contains(err.Error(), "details") {
		t.Errorf("--fields cover: %v", err)
	}
}

func TestCoveImportRefusedUpdateRollsBackCreated(t *testing.T) {
	f, c, o := coveFixture(t, nil)
	f.failOn["PUT /api/videos/7"] = 400
	f.failBody = "bad date"
	o.imp.apply = true
	res, _, err := runCoveImportCore(t, f.target(), c, o)
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != ExitFailure {
		t.Fatalf("err = %v, want exit 1", err)
	}
	if res.Stats.Failed != 1 || res.Scenes[0].Status != "failed" {
		t.Fatalf("res = %+v", res)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.performers) != 0 || len(f.studios) != 0 {
		t.Errorf("left behind: performers=%v studios=%v", f.performers, f.studios)
	}
	for _, tag := range f.tags {
		if tag.Name != "fss_import" {
			t.Errorf("tag %q left behind", tag.Name)
		}
	}
}

func TestCoveImportCreateRaceAdoptsAndNeverDeletesIt(t *testing.T) {
	f, c, o := coveFixture(t, nil)
	f.raceCreate["Jane"] = true
	f.failOn["PUT /api/videos/7"] = 400
	o.imp.apply = true
	if _, _, err := runCoveImportCore(t, f.target(), c, o); err == nil {
		t.Fatal("want the refused update to fail the run")
	}
	f.mu.Lock()
	var jane int
	for id, p := range f.performers {
		if p.Name == "Jane" {
			jane = id
		}
	}
	f.mu.Unlock()
	if jane == 0 {
		t.Fatal("the performer someone else made was deleted by the rollback")
	}
	if n := f.count("DELETE /api/performers/" + strconv.Itoa(jane)); n != 0 {
		t.Errorf("DELETE of the adopted performer sent %d times", n)
	}
	if f.count("DELETE /api/studios/") != 1 {
		t.Errorf("the studio this run created was not rolled back: %v", f.requests())
	}
}

func TestCoveCreateConflictUnresolvedKeepsError(t *testing.T) {
	f := newFakeCove(t)
	f.failOn["POST /api/tags"] = 409
	_, err := f.target().CreateTag(context.Background(), "x")
	if !errors.Is(err, cove.ErrConflict) {
		t.Errorf("err = %v, want the conflict", err)
	}
}

func TestCoveImportUncertainUpdateIsReadBack(t *testing.T) {
	for _, applied := range []bool{true, false} {
		t.Run(strconv.FormatBool(applied), func(t *testing.T) {
			f, c, o := coveFixture(t, nil)
			f.hangOn["PUT /api/videos/7"] = 400 * time.Millisecond
			f.hangNoOp = !applied
			o.imp.apply = true
			o.imp.fields = []string{"title", "performers"}
			res, out, _ := runCoveImportCore(t, f.shortTarget(), c, o)
			time.Sleep(450 * time.Millisecond) // let the hung handler finish
			if applied {
				if res.Stats.Updated != 1 || !strings.Contains(out, "Cove applied it") {
					t.Errorf("stats = %+v\n%s", res.Stats, out)
				}
				return
			}
			if res.Stats.Failed != 1 {
				t.Errorf("stats = %+v", res.Stats)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.performers) != 0 {
				t.Errorf("verifiably absent update left performers: %v", f.performers)
			}
		})
	}
}

func TestCoveImportUncertainTagAddIsReadBack(t *testing.T) {
	f, c, o := coveFixture(t, nil)
	f.hangOn["POST /api/videos/bulk"] = 400 * time.Millisecond
	o.imp.apply = true
	o.imp.fields = []string{"tags"}
	res, out, err := runCoveImportCore(t, f.shortTarget(), c, o)
	time.Sleep(450 * time.Millisecond)
	if err != nil || res.Stats.Updated != 1 || !strings.Contains(out, "Cove applied it") {
		t.Fatalf("err=%v stats=%+v\n%s", err, res.Stats, out)
	}
	if e := coveChangelog(t, c.OutDir); len(e[0].Changes["tags"].AddedIDs) != 2 {
		t.Errorf("tags recorded = %+v", e[0].Changes["tags"])
	}
}

func pngServer(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDRfake"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCoveImportCoverKeptUnlessReplaceAsked(t *testing.T) {
	img := pngServer(t)
	for _, replace := range []bool{false, true} {
		t.Run(strconv.FormatBool(replace), func(t *testing.T) {
			f, c, o := coveFixture(t, func(s *models.Scene) { s.Thumbnail = img.URL + "/t.png" })
			f.mu.Lock()
			p := "/api/videos/7/image?v=0"
			f.videos[7].ImagePath = &p
			f.mu.Unlock()
			o.imp.apply, o.imp.cover, o.imp.coverAllowPrivate, o.imp.coverReplace = true, true, true, replace
			o.imp.fields = []string{"cover"}
			res, _, err := runCoveImportCore(t, f.target(), c, o)
			uploads := f.count("POST /api/videos/7/image")
			if replace {
				if err != nil || uploads != 1 || res.Stats.Updated != 1 {
					t.Errorf("err=%v uploads=%d stats=%+v", err, uploads, res.Stats)
				}
				if f.count("PUT /api/videos/7") != 0 {
					t.Error("a cover-only update sent a scalar PUT")
				}
				return
			}
			if err != nil || uploads != 0 || res.Stats.Partial != 0 || len(res.Failures) != 0 ||
				res.Stats.CoverKept != 1 || res.Stats.UpToDate != 1 {
				t.Errorf("err=%v uploads=%d res=%+v", err, uploads, res)
			}
		})
	}
}

func TestCoveImportCoverUploadedWhenNoneYet(t *testing.T) {
	img := pngServer(t)
	f, c, o := coveFixture(t, func(s *models.Scene) { s.Thumbnail = img.URL + "/t.png" })
	o.imp.apply, o.imp.cover, o.imp.coverAllowPrivate = true, true, true
	if _, out, err := runCoveImportCore(t, f.target(), c, o); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !bytes.Contains(f.covers[7], []byte("PNG")) {
		t.Errorf("cover body = %q", f.covers[7])
	}
}

func TestCoveImportCoverUploadFailureIsPartial(t *testing.T) {
	img := pngServer(t)
	f, c, o := coveFixture(t, func(s *models.Scene) { s.Thumbnail = img.URL + "/t.png" })
	f.failOn["POST /api/videos/7/image"] = 415
	o.imp.apply, o.imp.cover, o.imp.coverAllowPrivate = true, true, true
	res, _, _ := runCoveImportCore(t, f.target(), c, o)
	if res.Stats.Partial != 1 || res.Failures[0].Op != "cover" {
		t.Fatalf("res = %+v", res)
	}
	if deref(f.video(7).Title) != "Some Title" || len(f.video(7).PerfIDs) != 1 {
		t.Error("the scalar update or the adds were lost to a cover failure")
	}
	if f.count("DELETE ") != 0 {
		t.Errorf("a cover failure rolled back entities: %v", f.requests())
	}
}

func TestCoveApplySceneNeverSendsBlankTitle(t *testing.T) {
	f := newFakeCove(t)
	f.addVideo(7, "a.mp4", nil)
	tg := f.target()
	ss, _, err := tg.GetScene(context.Background(), "7")
	if err != nil {
		t.Fatal(err)
	}
	o := importOpts{apply: true, allowedFields: map[string]bool{"title": true, "details": true}}
	res, err := applyScene(context.Background(), newTargetLookup(context.Background(), tg), ss,
		match.MergedScene{Title: "   ", Description: " "}, nil, nil, "", o)
	if err != nil || len(res.failures) != 0 {
		t.Fatalf("err=%v failures=%v", err, res.failures)
	}
	if n := f.count("PUT "); n != 0 {
		t.Errorf("sent %d PUTs: %v", n, f.bodiesOf("PUT /api/videos/7"))
	}
}

func TestCoveImportNoFilePaths(t *testing.T) {
	f, c, o := coveFixture(t, nil)
	f.blankPaths = true
	_, _, err := runCoveImportCore(t, f.target(), c, o)
	if !errors.Is(err, cove.ErrNoFilePaths) || !strings.Contains(err.Error(), "permission") {
		t.Errorf("err = %v", err)
	}
}

func TestCoveImportUnknownFilterIsInvalidArgs(t *testing.T) {
	for _, set := range []func(*coveImportOpts){
		func(o *coveImportOpts) { o.imp.performer = "Nobody" },
		func(o *coveImportOpts) { o.imp.studio = "Nowhere" },
	} {
		f, c, o := coveFixture(t, nil)
		f.addPerformer("Nobody", "the singer") // disambiguated: never a match
		set(&o)
		_, _, err := runCoveImportCore(t, f.target(), c, o)
		if err == nil || toJSONError(err).Code != codeInvalidArgs {
			t.Errorf("err = %v, want invalid_args", err)
		}
	}
}

func TestCoveImportFiltersByName(t *testing.T) {
	f, c, o := coveFixture(t, nil)
	pid := f.addPerformer("Ann", "")
	f.addVideo(8, "Other.mp4", func(v *fakeVideo) { v.PerfIDs = []int{pid} })
	o.imp.performer = "ann"
	res, _, err := runCoveImportCore(t, f.target(), c, o)
	if err != nil || res.Stats.Total != 1 {
		t.Fatalf("err=%v stats=%+v", err, res.Stats)
	}
	body := f.bodiesOf("POST /api/videos/find")
	// body[0] is the connect probe.
	if !strings.Contains(body[len(body)-1], `"performersCriterion":{"value":[`+strconv.Itoa(pid)+`]`) {
		t.Errorf("find body = %s", body[len(body)-1])
	}
}

func TestCoveImportUnreachable(t *testing.T) {
	_, c, o := coveFixture(t, nil)
	c.Cove.URL = "http://127.0.0.1:1"
	_, err := coveImportCore(context.Background(), c, o)
	if err == nil || toJSONError(err).Code != codeCoveUnreachable {
		t.Errorf("err = %v", err)
	}
}

func TestCoveImportSkipsRemoteUnlessIncluded(t *testing.T) {
	f, c, o := coveFixture(t, nil)
	f.mu.Lock()
	f.videos[7].RemoteIDs = []cove.RemoteID{{Endpoint: "https://stashdb.org/graphql", RemoteID: "x"}}
	sid := 0
	f.mu.Unlock()
	sid = f.addStudio("StashDB Studio")
	f.mu.Lock()
	f.videos[7].StudioID = &sid
	f.mu.Unlock()

	res, _, err := runCoveImportCore(t, f.target(), c, o)
	if err != nil || res.Stats.Total != 0 {
		t.Fatalf("err=%v stats=%+v, want the linked video left out", err, res.Stats)
	}
	o.imp.includeStashbox, o.imp.apply = true, true
	res, out, err := runCoveImportCore(t, f.target(), c, o)
	if err != nil || res.Stats.Updated != 1 {
		t.Fatalf("err=%v stats=%+v\n%s", err, res.Stats, out)
	}
	v := f.video(7)
	if v.StudioID == nil || *v.StudioID != sid {
		t.Error("the linked video's studio was moved")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var names []string
	for _, id := range v.TagIDs {
		names = append(names, f.tags[id].Name)
	}
	if !strings.Contains(strings.Join(names, ","), "fss_remote_override") {
		t.Errorf("tags = %v, want the remote override tag", names)
	}
}

func TestCoveImportPartialStoredDate(t *testing.T) {
	for _, tc := range []struct {
		stored, fss, want string
		change            bool
	}{
		{"2023", "2023-05-06", "2023", false},
		{"2023-05", "2023-05-20", "2023-05", false},
		{"2023-05", "2022-12-01", "2022-12-01", true},
		{"2023-06-01", "2023-05-06", "2023-05-06", true},
	} {
		t.Run(tc.stored+"_"+tc.fss, func(t *testing.T) {
			d, _ := time.Parse("2006-01-02", tc.fss)
			f, c, o := coveFixture(t, func(s *models.Scene) { s.Date = d })
			stored := tc.stored
			f.mu.Lock()
			f.videos[7].Date = &stored
			f.mu.Unlock()
			o.imp.apply = true
			o.imp.fields = []string{"date", "title"}
			res, _, err := runCoveImportCore(t, f.target(), c, o)
			if err != nil {
				t.Fatal(err)
			}
			if got := deref(f.video(7).Date); got != tc.want {
				t.Errorf("date = %q, want %q", got, tc.want)
			}
			_, has := res.Scenes[0].Changes["date"]
			if has != tc.change {
				t.Errorf("date change reported = %v, want %v", has, tc.change)
			}
		})
	}
}

// The token reaches Cove only in the Authorization header: not in prose, JSON
// or the changelog, even when Cove echoes it in an image URL.
func TestCoveImportNeverLeaksToken(t *testing.T) {
	f, _, _ := coveFixture(t, nil)
	f.mu.Lock()
	p := "/api/videos/7/image?v=0&access_token=" + coveTestToken
	f.videos[7].ImagePath = &p
	f.mu.Unlock()
	f.failOn["POST /api/videos/bulk"] = 400
	f.failBody = "refused for " + coveTestToken
	dir := t.TempDir()
	writeScenesFile(t, dir, "s.json", "https://example.com", []models.Scene{{
		ID: "1", SiteID: "example", StudioURL: "https://example.com", Title: "Some Title",
		URL: "https://example.com/1", Performers: []string{"Jane"}, Studio: "S", Description: "D",
		ScrapedAt: time.Now().UTC(),
	}})
	t.Setenv("FSS_COVE_API_TOKEN", coveTestToken)
	for _, format := range []string{"text", "json"} {
		var stdout string
		stderr := captureStderr(t, func() {
			stdout, _ = runGolden(t, "cove", "import", "--dir", dir, "--url", f.srv.URL, "--apply", "--format", format)
		})
		for name, s := range map[string]string{"stdout": stdout, "stderr": stderr} {
			if strings.Contains(s, coveTestToken) {
				t.Errorf("%s %s holds the token:\n%s", format, name, s)
			}
		}
		if format == "json" && !strings.Contains(stdout, `"coveVideoId":"7"`) {
			t.Errorf("json lacks coveVideoId:\n%s", stdout)
		}
		if !strings.Contains(stdout+stderr, "refused for") {
			t.Errorf("%s: the echoing failure was not reported:\n%s\n%s", format, stdout, stderr)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, coveChangelogName))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(coveTestToken)) {
		t.Errorf("changelog holds the token:\n%s", data)
	}
}

func TestCoveImportJSONIsTheStashShapeWithCoveVideoID(t *testing.T) {
	f, c, o := coveFixture(t, nil)
	res, _, err := runCoveImportCore(t, f.target(), c, o)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res)
	if !bytes.Contains(b, []byte(`"coveVideoId":"7"`)) || bytes.Contains(b, []byte("stashSceneId")) {
		t.Errorf("json = %s", b)
	}
}

func TestCoveUnmatchedLists(t *testing.T) {
	f, _, _ := coveFixture(t, nil)
	f.addVideo(8, "Linked.mp4", func(v *fakeVideo) { v.RemoteIDs = []cove.RemoteID{{Endpoint: "e", RemoteID: "r"}} })
	out := captureStdout(t, func() {
		if err := listUnmatchedCove(t, f, "--top", "10"); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, "Some Title.mp4") || strings.Contains(out, "Linked.mp4") || !strings.Contains(out, "1 unmatched video(s)") {
		t.Errorf("out:\n%s", out)
	}
}

func TestCoveImportOptsFromCopiesFlags(t *testing.T) {
	defer resetAllFlags(rootCmd)
	c := coveImportCmd
	c.InheritedFlags() // merges --url and --api-token into c.Flags()
	for k, v := range map[string]string{
		"apply": "true", "cover": "true", "cover-replace": "true", "include-remote": "true", "tag": "t",
		"remote-tag": "rt", "performer": "P", "studio": "S", "filter": "f", "top": "3", "fields": "title,tags",
		"dir": "/x", "url": "http://h", "api-token": "k", "resolution-tags": "false",
	} {
		setFlag(t, c, k, v)
	}
	o := coveImportOptsFrom(c)
	i := o.imp
	if !i.apply || !i.cover || !i.coverReplace || !i.includeStashbox || i.tag != "t" || i.stashboxTag != "rt" ||
		i.performer != "P" || i.studio != "S" || i.filter != "f" || i.top != 3 || len(i.fields) != 2 ||
		i.src.dir != "/x" || i.resolutionTags == nil || *i.resolutionTags ||
		o.cove.url != "http://h" || o.cove.apiToken != "k" || !o.cove.tokenOnCommandLine {
		t.Errorf("opts = %+v", o)
	}
}

func TestCoveImportProfileFromConfig(t *testing.T) {
	c := config.Defaults()
	c.Cove.Tag, c.Cove.RemoteTag, c.Cove.ResolutionTags = "ct", "crt", false
	c.Stash.Tag = "st"
	o, err := resolveImportOptsWith(coveImportProfile(c), stashImportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if o.tagName != "ct" || o.stashboxTag != "crt" || o.resolutionTags || !o.journalAll || !o.partialDates || o.remoteTagOp != "tag (remote)" {
		t.Errorf("opts = %+v", o)
	}
}

// A kept cover is a note, not a failure, and a re-run whose only would-be
// change is that cover journals nothing, so a plain revert still finds the
// import itself.
func TestCoveKeptCoverIsANoteAndNotJournaled(t *testing.T) {
	img := pngServer(t)
	f, c, o := coveFixture(t, func(s *models.Scene) { s.Thumbnail = img.URL + "/t.png" })
	o.imp.apply, o.imp.cover, o.imp.coverAllowPrivate = true, true, true
	if _, out, err := runCoveImportCore(t, f.target(), c, o); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, apply := range []bool{false, true} {
		o.imp.apply = apply
		res, out, err := runCoveImportCore(t, f.target(), c, o)
		if err != nil || res.Stats.Partial+res.Stats.Failed != 0 || len(res.Failures) != 0 ||
			res.Stats.CoverKept != 1 || res.Stats.UpToDate != 1 {
			t.Fatalf("re-run apply=%v: err=%v res=%+v", apply, err, res)
		}
		for _, want := range []string{"cover kept: already uploaded (--cover-replace replaces it, and Cove deletes the old one)", "Covers kept: 1"} {
			if !strings.Contains(out, want) {
				t.Errorf("apply=%v prose lacks %q:\n%s", apply, want, out)
			}
		}
	}
	if f.count("POST /api/videos/7/image") != 1 {
		t.Error("the kept cover was uploaded again")
	}
	if e := coveChangelog(t, c.OutDir); len(e) != 1 {
		t.Fatalf("changelog has %d entries, want 1", len(e))
	}
	captureStdout(t, func() {
		if err := printCoveRevert(context.Background(), c, f.target(), coveRevertOpts{revertOpts: revertOpts{sceneIDs: []string{"7"}, apply: true}}); err != nil {
			t.Error(err)
		}
	})
	if v := f.video(7); v.Title != nil || len(v.PerfIDs) != 0 || deref(v.Details) != "Old details" {
		t.Errorf("plain revert left the import: %+v", v.Video)
	}
}

// A cover whose scalar update timed out but verifiably landed was never sent:
// that is a partial "cover", not silence.
func TestCoveImportCoverAfterUncertainUpdateIsReported(t *testing.T) {
	img := pngServer(t)
	f, c, o := coveFixture(t, func(s *models.Scene) { s.Thumbnail = img.URL + "/t.png" })
	f.hangOn["PUT /api/videos/7"] = 400 * time.Millisecond
	o.imp.apply, o.imp.cover, o.imp.coverAllowPrivate = true, true, true
	o.imp.fields = []string{"title", "cover"}
	res, out, _ := runCoveImportCore(t, f.shortTarget(), c, o)
	time.Sleep(450 * time.Millisecond)
	if res.Stats.Partial != 1 || len(res.Failures) != 1 || res.Failures[0].Op != "cover" ||
		!strings.Contains(res.Failures[0].Error, "re-run with --cover") {
		t.Fatalf("res = %+v\n%s", res, out)
	}
	if f.count("POST /api/videos/7/image") != 0 {
		t.Error("cover uploaded after all")
	}
}

func TestCoveProseSaysVideos(t *testing.T) {
	f, c, o := coveFixture(t, nil)
	_, out, err := runCoveImportCore(t, f.target(), c, o)
	if err != nil || !strings.Contains(out, "Querying Cove videos...") || !strings.Contains(out, "Found 1 Cove videos to process") ||
		strings.Contains(out, "Cove scenes") {
		t.Errorf("err=%v\n%s", err, out)
	}
	list := captureStdout(t, func() { _ = listUnmatchedCove(t, f, "--top", "0") })
	if !strings.Contains(list, "Querying unmatched videos...") || !strings.Contains(list, "1 unmatched video(s)") {
		t.Errorf("unmatched:\n%s", list)
	}
}

func TestCoveClientNamesCoveOnARefusedRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://elsewhere.invalid/", http.StatusFound)
	}))
	defer srv.Close()
	err := newCoveTargetFor(nil, coveOpts{url: srv.URL}).Ping(context.Background())
	if err == nil || !strings.Contains(err.Error(), "check the Cove URL") {
		t.Errorf("err = %v", err)
	}
}
