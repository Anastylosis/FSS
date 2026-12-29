package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	cove "github.com/Anastylosis/cove-go"

	"github.com/Anastylosis/FSS/internal/config"
)

func TestCoveTargetDefiniteRefusal(t *testing.T) {
	tg := coveTarget{}
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"400":            {&cove.HTTPError{StatusCode: 400}, true},
		"401":            {fmt.Errorf("wrapped: %w", &cove.HTTPError{StatusCode: 401}), true},
		"409":            {&cove.HTTPError{StatusCode: 409}, true},
		"not found":      {fmt.Errorf("cove: video 1: %w", cove.ErrNotFound), true},
		"conflict":       {cove.ErrConflict, true},
		"bad id":         {refuse("x"), true},
		"500":            {&cove.HTTPError{StatusCode: 500}, false},
		"502":            {&cove.HTTPError{StatusCode: 502}, false},
		"transport":      {&url.Error{Op: "Put", URL: "http://x", Err: &net.OpError{Op: "read"}}, false},
		"deadline":       {context.DeadlineExceeded, false},
		"decode after 2": {errors.New("cove: decode PUT /api/videos/1: unexpected EOF"), false},
	} {
		if got := tg.DefiniteRefusal(tc.err); got != tc.want {
			t.Errorf("%s: DefiniteRefusal = %v, want %v", name, got, tc.want)
		}
	}
}

func TestCoveTargetRejectsNonNumericIDs(t *testing.T) {
	f := newFakeCove(t)
	tg := f.target()
	ctx := context.Background()
	for name, err := range map[string]error{
		"get":     func() error { _, _, err := tg.GetScene(ctx, "abc"); return err }(),
		"update":  tg.UpdateScene(ctx, sceneUpdate{ID: "7x", Title: strPtr("t")}),
		"studio":  tg.UpdateScene(ctx, sceneUpdate{ID: "7", StudioID: strPtr("s")}),
		"addTags": tg.AddSceneTags(ctx, []string{"1", "two"}, "7"),
		"delete":  tg.DeleteTag(ctx, ""),
		"clear":   tg.ClearSceneFields(ctx, "-1", "title"),
	} {
		if err == nil || !tg.DefiniteRefusal(err) || !strings.Contains(err.Error(), "not a Cove id") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if n := len(f.requests()); n != 0 {
		t.Errorf("sent %d requests for bad ids", n)
	}
}

func TestCoveTargetClearSceneFields(t *testing.T) {
	f := newFakeCove(t)
	f.addVideo(7, "a.mp4", nil)
	tg := f.target()
	if err := tg.ClearSceneFields(context.Background(), "7", "title", "details", "date", "studio_id"); err != nil {
		t.Fatal(err)
	}
	body := f.bodiesOf("PUT /api/videos/7")[0]
	for _, want := range []string{`"title":""`, `"details":""`, `"clearFields":["date","studioId"]`} {
		if !strings.Contains(body, want) {
			t.Errorf("body %s lacks %s", body, want)
		}
	}
	if err := tg.ClearSceneFields(context.Background(), "7", "code"); err == nil || !tg.DefiniteRefusal(err) {
		t.Errorf("unknown field: %v", err)
	}
}

func TestCoveTargetUpdateDropsBlanksAndSkipsEmptyCalls(t *testing.T) {
	f := newFakeCove(t)
	f.addVideo(7, "a.mp4", nil)
	tg := f.target()
	ctx := context.Background()
	blank := "  "
	if err := tg.UpdateScene(ctx, sceneUpdate{ID: "7", Title: &blank, Details: strPtr(""), Date: strPtr("")}); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{
		tg.AddSceneURLs(ctx, nil, "7"), tg.RemoveSceneURLs(ctx, nil, "7"),
		tg.AddSceneTags(ctx, nil, "7"), tg.RemoveScenePerformers(ctx, []string{}, "7"),
	} {
		if err != nil {
			t.Error(err)
		}
	}
	if r := f.requests(); len(r) != 0 {
		t.Errorf("requests = %v, want none", r)
	}
	org := true
	if err := tg.UpdateScene(ctx, sceneUpdate{ID: "7", Title: &blank, Organized: &org}); err != nil {
		t.Fatal(err)
	}
	if b := f.bodiesOf("PUT /api/videos/7"); len(b) != 1 || strings.Contains(b[0], "title") {
		t.Errorf("bodies = %v", b)
	}
	if err := tg.UpdateScene(ctx, sceneUpdate{ID: "7", URLs: []string{"u"}}); err == nil {
		t.Error("a list in UpdateScene was accepted")
	}
}

func TestCoveTargetFindAndGet(t *testing.T) {
	f := newFakeCove(t)
	tid := f.addTag("Outdoor")
	f.mu.Lock()
	f.tags[tid].Aliases = []string{"outside"}
	f.mu.Unlock()
	f.addPerformer("Jo", "singer")
	sid := f.addStudio("Studio")
	tg := f.target()
	ctx := context.Background()

	if id, ok, err := tg.FindTag(ctx, "outdoor"); err != nil || !ok || id != fmt.Sprint(tid) {
		t.Errorf("FindTag = %q %v %v", id, ok, err)
	}
	if id, ok, err := tg.FindTagByAlias(ctx, "Outside"); err != nil || !ok || id != fmt.Sprint(tid) {
		t.Errorf("FindTagByAlias = %q %v %v", id, ok, err)
	}
	if _, ok, err := tg.FindPerformer(ctx, "Jo"); err != nil || ok {
		t.Errorf("FindPerformer matched a disambiguated performer: %v %v", ok, err)
	}
	if _, ok, err := tg.FindStudio(ctx, "nope"); err != nil || ok {
		t.Errorf("FindStudio = %v %v", ok, err)
	}
	if name, aliases, ok, err := tg.GetTag(ctx, fmt.Sprint(tid)); err != nil || !ok || name != "Outdoor" || !reflect.DeepEqual(aliases, []string{"outside"}) {
		t.Errorf("GetTag = %q %v %v %v", name, aliases, ok, err)
	}
	if _, _, ok, err := tg.GetStudio(ctx, "999"); err != nil || ok {
		t.Errorf("GetStudio missing = %v %v", ok, err)
	}
	if name, _, ok, _ := tg.GetStudio(ctx, fmt.Sprint(sid)); !ok || name != "Studio" {
		t.Errorf("GetStudio = %q %v", name, ok)
	}
	if _, ok, err := tg.GetScene(ctx, "999"); err != nil || ok {
		t.Errorf("GetScene missing = %v %v", ok, err)
	}
	if got := tg.SceneURL("7"); got != f.srv.URL+"/video/7" {
		t.Errorf("SceneURL = %q", got)
	}
}

func TestCoveTargetPingKeepsTheError(t *testing.T) {
	err := newCoveTarget(cove.NewClient("http://127.0.0.1:1"), "").Ping(context.Background())
	if err == nil || !strings.Contains(err.Error(), "127.0.0.1:1") {
		t.Errorf("err = %v", err)
	}
}

func TestFromCoveVideo(t *testing.T) {
	title, date, studio, sing, img := "T", "2023", "S", "singer", "/img"
	sid, primary := 4, 2
	v := &cove.Video{
		ID: 9, Title: &title, Date: &date, StudioID: &sid, StudioName: &studio, TagIDs: []int{1, 2},
		Performers: []cove.PerformerRef{{ID: 5, Name: "Jo", Disambiguation: &sing}, {ID: 6, Name: "Ann"}},
		RemoteIDs:  []cove.RemoteID{{Endpoint: "e", RemoteID: "r"}}, ImagePath: &img, PrimaryFileID: &primary,
		Files: []cove.VideoFile{{ID: 1, Basename: "other.mp4"}, {ID: 2, Path: "/m/main.mp4", Basename: "main.mp4", Duration: 3}},
	}
	got := fromCoveVideo(v, map[int]string{1: "One"})
	want := targetScene{
		ID: "9", Title: "T", Date: "2023", Studio: &targetEntity{ID: "4", Name: "S"},
		Tags:          []targetEntity{{ID: "1", Name: "One"}, {ID: "2"}},
		Performers:    []targetEntity{{ID: "5", Name: "Jo (singer)"}, {ID: "6", Name: "Ann"}},
		Files:         []targetFile{{Path: "/m/main.mp4", Basename: "main.mp4", Duration: 3}, {Basename: "other.mp4"}},
		HasExternalID: true, HasCover: true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if s := fromCoveVideo(&cove.Video{ID: 1}, nil); s.HasCover || s.Studio != nil || s.Files != nil {
		t.Errorf("empty video = %+v", s)
	}
}

func TestDecodeDataURI(t *testing.T) {
	data, mime, err := decodeDataURI("data:image/png;base64,aGVsbG8=")
	if err != nil || mime != "image/png" || string(data) != "hello" {
		t.Errorf("got %q %q %v", data, mime, err)
	}
	for _, bad := range []string{"http://x", "data:image/png,hello", "data:;base64,aGk=", "data:image/png;base64,!!"} {
		if _, _, err := decodeDataURI(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// The token has three sources with a defined precedence, and only one typed on
// the command line earns the shell-history warning.
func TestCoveAPITokenPrecedence(t *testing.T) {
	c := &config.Config{Cove: config.CoveConfig{APIToken: "from-config"}}
	t.Setenv("FSS_COVE_API_TOKEN", "from-env")
	apiTokenFlagOnce = sync.Once{}
	var got string
	stderr := captureStderr(t, func() {
		got = coveAPITokenFor(c, coveOpts{apiToken: "from-flag", tokenOnCommandLine: true})
	})
	if got != "from-flag" || !strings.Contains(stderr, "--api-token is visible") ||
		!strings.Contains(stderr, "FSS_COVE_API_TOKEN") || strings.Contains(stderr, "from-flag") {
		t.Errorf("flag: %q, stderr %q", got, stderr)
	}
	if got := coveAPITokenFor(c, coveOpts{}); got != "from-env" {
		t.Errorf("env: %q", got)
	}
	t.Setenv("FSS_COVE_API_TOKEN", "")
	if got := coveAPITokenFor(c, coveOpts{}); got != "from-config" {
		t.Errorf("config: %q", got)
	}
	if got := coveAPITokenFor(nil, coveOpts{}); got != "" {
		t.Errorf("nil config: %q", got)
	}
}

func TestCoveURLPrefersFlagOverConfig(t *testing.T) {
	c := &config.Config{Cove: config.CoveConfig{URL: "http://localhost:5073"}}
	if got := coveURLFor(c, coveOpts{}); got != "http://localhost:5073" {
		t.Errorf("config: %q", got)
	}
	if got := coveURLFor(c, coveOpts{url: "http://127.0.0.1:1"}); got != "http://127.0.0.1:1" {
		t.Errorf("flag: %q", got)
	}
}

// A 502 from a restarting Cove is retried, as for Stash.
func TestCoveClientRetries(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, `{"version":"1.8.0"}`)
	}))
	defer srv.Close()
	if err := newCoveTargetFor(nil, coveOpts{url: srv.URL}).Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The 502, the retried status, then the authenticated probe.
	if got := attempts.Load(); got != 3 {
		t.Errorf("attempts = %d, want 3", got)
	}
}

// Status is anonymous, so a bad token must fail on the authenticated probe.
func TestCoveTargetPingProvesTheToken(t *testing.T) {
	f := newFakeCove(t)
	f.token = coveTestToken
	for _, tok := range []string{"", "wrong-" + coveTestToken} {
		err := newCoveTarget(cove.NewClient(f.srv.URL, cove.WithAPIToken(tok)), f.srv.URL).Ping(context.Background())
		if !errors.Is(err, errCoveToken) {
			t.Fatalf("token %q: err = %v", tok, err)
		}
		if !strings.Contains(err.Error(), "401") || (tok != "" && strings.Contains(err.Error(), tok)) {
			t.Errorf("err = %v", err)
		}
	}
	if err := f.target().Ping(context.Background()); err != nil {
		t.Errorf("good token: %v", err)
	}
}

func TestCoveImportBadTokenIsNotConnected(t *testing.T) {
	_, c, o := coveFixture(t, nil)
	c.Cove.APIToken = "wrong"
	var res *coveImportResultJSON
	var err error
	out := captureStdout(t, func() { res, err = coveImportCore(context.Background(), c, o) })
	if res != nil || !errors.Is(err, errCoveToken) || strings.Contains(out, "Connected") {
		t.Errorf("res=%v err=%v out=%q", res, err, out)
	}
	if toJSONError(err).Code != codeConfig {
		t.Error("a rejected token is a config problem, not an unreachable server")
	}
}
