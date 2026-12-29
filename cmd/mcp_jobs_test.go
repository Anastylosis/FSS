package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const jobsPrefix = "https://mcpjobs.example/"

// jobsCtl steers the scrape of one URL. A held one sends its scenes, closes
// started and goes on when it is released or, unless stuck, cancelled.
type jobsCtl struct {
	hold, stuck bool
	started     chan struct{}
	release     chan struct{}
	panicWith   any
	err         error
}

// jobsScraper sends two scenes and a total for every URL.
type jobsScraper struct {
	mu      sync.Mutex
	ctl     map[string]*jobsCtl
	order   []string
	active  int
	overlap bool
}

var jobsSc = &jobsScraper{ctl: map[string]*jobsCtl{}}

func init() { scraper.Register(jobsSc) }

func (m *jobsScraper) ID() string               { return "mcpjobs" }
func (m *jobsScraper) Patterns() []string       { return nil }
func (m *jobsScraper) MatchesURL(s string) bool { return strings.HasPrefix(s, jobsPrefix) }

func (m *jobsScraper) ListScenes(ctx context.Context, u string, _ scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	m.mu.Lock()
	m.order = append(m.order, u)
	m.active++
	m.overlap = m.overlap || m.active > 1
	ctl := m.ctl[u]
	m.mu.Unlock()
	leave := func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.active--
	}
	if ctl != nil && (ctl.panicWith != nil || ctl.err != nil) {
		leave()
		if ctl.panicWith != nil {
			panic(ctl.panicWith)
		}
		return nil, ctl.err
	}
	ch := make(chan scraper.SceneResult)
	go func() {
		defer close(ch)
		defer leave()
		scene := func(id string) scraper.SceneResult {
			return scraper.Scene(models.Scene{ID: id, SiteID: "mcpjobs", StudioURL: u, Title: id, URL: u + "/" + id})
		}
		// The total is handled once the scene after it has been received.
		for _, r := range []scraper.SceneResult{scene("a"), scraper.Progress(9), scene("b")} {
			ch <- r
		}
		if ctl == nil || !ctl.hold {
			return
		}
		close(ctl.started)
		done := ctx.Done()
		if ctl.stuck {
			done = nil
		}
		select {
		case <-ctl.release:
		case <-done:
		}
	}()
	return ch, nil
}

func (m *jobsScraper) ran() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.order)
}

func jobsControl(t *testing.T, name string, c *jobsCtl) *jobsCtl {
	t.Helper()
	c.started, c.release = make(chan struct{}), make(chan struct{})
	jobsSc.mu.Lock()
	jobsSc.ctl[jobsPrefix+name] = c
	jobsSc.mu.Unlock()
	return c
}

func jobsHold(t *testing.T, name string) *jobsCtl { return jobsControl(t, name, &jobsCtl{hold: true}) }

type jobsFixture struct {
	t    *testing.T
	cfg  *config.Config
	dir  string
	jobs *jobRegistry
	cs   *mcp.ClientSession
}

func newJobsConfig(t *testing.T) *config.Config {
	t.Helper()
	t.Setenv("FSS_NO_NOTICES", "1")
	jobsSc.mu.Lock()
	jobsSc.ctl, jobsSc.order, jobsSc.overlap = map[string]*jobsCtl{}, nil, false
	jobsSc.mu.Unlock()
	return &config.Config{OutDir: t.TempDir(), Output: "json", CreatorsDir: t.TempDir()}
}

func newJobsFixture(t *testing.T, change ...func(*config.Config)) *jobsFixture {
	t.Helper()
	c := newJobsConfig(t)
	for _, f := range change {
		f(c)
	}
	f := &jobsFixture{t: t, cfg: c, dir: c.OutDir, jobs: newJobRegistry()}
	st, ct := mcp.NewInMemoryTransports()
	ss, err := newMCPServerJobs(c, "", f.jobs).Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	if f.cs, err = mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(context.Background(), ct, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = f.cs.Close()
		_ = ss.Close()
		// Hangs if a job's goroutine never ends.
		<-f.jobs.close()
	})
	return f
}

func jobsCall(ctx context.Context, cs *mcp.ClientSession, tool string, args map[string]any, out any) (string, error) {
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return "", err
	}
	if res.IsError {
		return textOf(res), errors.New(textOf(res))
	}
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		return "", err
	}
	return string(b), json.Unmarshal(b, out)
}

func (f *jobsFixture) ok(tool string, args map[string]any, out any) string {
	f.t.Helper()
	raw, err := jobsCall(context.Background(), f.cs, tool, args, out)
	if err != nil {
		f.t.Fatalf("%s: %v", tool, err)
	}
	return raw
}

func (f *jobsFixture) fails(tool string, args map[string]any) jsonError {
	f.t.Helper()
	res, err := f.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil || !res.IsError {
		f.t.Fatalf("%s %v: err=%v res=%+v, want a tool error", tool, args, err, res)
	}
	var je jsonError
	if err := json.Unmarshal([]byte(textOf(res)), &je); err != nil {
		f.t.Fatalf("%s: error text %q: %v", tool, textOf(res), err)
	}
	return je
}

func jobsURLs(names ...string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = jobsPrefix + n
	}
	return out
}

func (f *jobsFixture) start(names ...string) *jobStatus {
	f.t.Helper()
	var out scrapeOutput
	f.ok("scrape", map[string]any{"urls": jobsURLs(names...), "background": true}, &out)
	if out.Job == nil || out.Summary != nil || out.Targets != nil {
		f.t.Fatalf("background answer = %+v", out)
	}
	return out.Job
}

func (f *jobsFixture) status(id string, args map[string]any) jobStatusResult {
	f.t.Helper()
	a := map[string]any{"id": id}
	for k, v := range args {
		a[k] = v
	}
	var out jobStatusResult
	f.ok(jobStatusTool, a, &out)
	if out.Job == nil || out.Job.ID != id || out.Job.Scrape == nil || out.Jobs != nil {
		f.t.Fatalf("status of %s = %+v", id, out)
	}
	return out
}

func (f *jobsFixture) stop(id string) *jobStatus {
	f.t.Helper()
	var out stopJobResult
	f.ok(stopJobTool, map[string]any{"id": id}, &out)
	return out.Job
}

func (f *jobsFixture) awaitEnd(id string) {
	f.t.Helper()
	j, err := f.jobs.find(id)
	if err != nil {
		f.t.Fatal(err)
	}
	<-j.over
}

func scenesOnDisk(t *testing.T, dir, name string) int {
	t.Helper()
	got, err := store.NewFlat(dir, []string{"json"}).Load(store.KeyFor(jobsPrefix + name))
	if err != nil {
		t.Fatal(err)
	}
	return len(got)
}

func TestMCPJobLifeCycle(t *testing.T) {
	f := newJobsFixture(t)
	mid := jobsHold(t, "mid")
	job := f.start("first", "mid", "last")
	if job.Kind != jobKindScrape || job.State != jobRunning || job.CreatedAt == "" || job.StartedAt == "" || job.EndedAt != "" {
		t.Errorf("started job = %+v", job)
	}
	if !slices.Equal(job.Scrape.URLs, jobsURLs("first", "mid", "last")) || job.Scrape.TargetsTotal != 3 {
		t.Errorf("scrape = %+v", job.Scrape)
	}
	<-mid.started

	st := f.status(job.ID, nil)
	s := st.Job.Scrape
	if st.Job.State != jobRunning || s.TargetsDone != 1 || s.ScenesSaved != 2 || s.Summary != nil || st.Job.EndedAt != "" {
		t.Errorf("while running: %+v %+v", st.Job, s)
	}
	if s.CurrentTarget == nil || s.CurrentTarget.URL != jobsPrefix+"mid" || s.CurrentTarget.ScenesTotal != 9 {
		t.Errorf("current target = %+v", s.CurrentTarget)
	}
	if st.Total != 1 || st.Count != 1 || st.Limit != pageDefaultLimit || len(s.Targets) != 1 || s.Targets[0].Status != statusSaved || s.Targets[0].Mode != "incremental" {
		t.Errorf("targets while running: %+v %+v", st.pageJSON, s.Targets)
	}

	close(mid.release)
	f.awaitEnd(job.ID)
	st = f.status(job.ID, nil)
	s = st.Job.Scrape
	if st.Job.State != jobDone || st.Job.EndedAt == "" || st.Job.Error != nil || s.CurrentTarget != nil {
		t.Errorf("after the end: %+v %+v", st.Job, s)
	}
	if s.TargetsDone != 3 || s.ScenesSaved != 6 || s.Summary == nil || s.Summary.Saved != 3 || s.Summary.Interrupted {
		t.Errorf("result: %+v summary %+v", s, s.Summary)
	}
	for _, n := range []string{"first", "mid", "last"} {
		if got := scenesOnDisk(t, f.dir, n); got != 2 {
			t.Errorf("%s: %d scenes on disk", n, got)
		}
	}

	page := f.status(job.ID, map[string]any{"limit": 2, "offset": 1})
	if got := page.Job.Scrape.Targets; page.Total != 3 || page.Count != 2 || page.HasMore || len(got) != 2 || got[0].URL != jobsPrefix+"mid" {
		t.Errorf("second page: %+v %+v", page.pageJSON, got)
	}
	if page = f.status(job.ID, map[string]any{"limit": 1}); !page.HasMore || page.Count != 1 {
		t.Errorf("first page: %+v", page.pageJSON)
	}
	if page = f.status(job.ID, map[string]any{"offset": 99}); page.Total != 3 || page.Count != 0 || page.HasMore {
		t.Errorf("past the end: %+v", page.pageJSON)
	}
	for _, args := range []map[string]any{{"limit": -1}, {"limit": pageMaxLimit + 1}, {"offset": -1}} {
		args["id"] = job.ID
		if je := f.fails(jobStatusTool, args); je.Code != codeInvalidArgs {
			t.Errorf("%v: %+v", args, je)
		}
	}
}

func TestMCPScrapeWithoutBackgroundKeepsItsShape(t *testing.T) {
	f := newJobsFixture(t)
	for _, args := range []map[string]any{{"urls": jobsURLs("plain")}, {"urls": jobsURLs("plain"), "background": false}} {
		raw := map[string]json.RawMessage{}
		f.ok("scrape", args, &raw)
		if len(raw) != 2 || raw["summary"] == nil || raw["targets"] == nil {
			t.Errorf("%v: fields %v", args, raw)
		}
	}
}

func TestMCPJobValidationFailsTheCall(t *testing.T) {
	f := newJobsFixture(t)
	for _, tc := range []struct {
		name string
		args map[string]any
		code string
	}{
		{"nothing", nil, codeInvalidArgs},
		{"unsupported URL", map[string]any{"urls": []string{"https://no-scraper.test/x"}}, codeUnsupportedURL},
		{"one unsupported URL among good ones", map[string]any{"urls": []string{jobsPrefix + "good", "https://no-scraper.test/x"}}, codeUnsupportedURL},
		{"marketplace", map[string]any{"urls": []string{"https://yourvids.com"}}, codeUnsupportedURL},
		{"bad language", map[string]any{"urls": jobsURLs("good"), "content_language": "not a language!"}, codeInvalidArgs},
		{"unknown site", map[string]any{"urls": jobsURLs("good"), "site_languages": []string{"no-such-site=de"}}, codeInvalidArgs},
	} {
		if tc.args == nil {
			tc.args = map[string]any{}
		}
		tc.args["background"] = true
		if je := f.fails("scrape", tc.args); je.Code != tc.code {
			t.Errorf("%s: %+v, want %s", tc.name, je, tc.code)
		}
	}
	if je := f.fails("scrape", map[string]any{"creators": []string{"Nobody Here"}, "background": true}); !strings.Contains(je.Message, "Nobody Here") && !strings.Contains(je.Message, "creator") {
		t.Errorf("unknown creator: %+v", je)
	}
	f.cfg.OutDir = "."
	if je := f.fails("scrape", map[string]any{"urls": jobsURLs("good"), "background": true}); je.Code != codeInvalidArgs || !strings.Contains(je.Message, "out_dir") {
		t.Errorf("no destination: %+v", je)
	}
	var list jobStatusResult
	f.ok(jobStatusTool, nil, &list)
	if list.Total != 0 || list.Jobs == nil || len(jobsSc.ran()) != 0 {
		t.Errorf("a rejected call left a job or scraped: %+v %v", list, jobsSc.ran())
	}
}

func TestMCPJobCreatorWithAClosedStore(t *testing.T) {
	f := newJobsFixture(t)
	yaml := "name: Pat Example\nstores:\n  - url: https://no-scraper.test/pat\n  - url: " + jobsPrefix + "pat\n"
	if err := os.WriteFile(filepath.Join(f.cfg.CreatorsDir, "pat.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	var out scrapeOutput
	f.ok("scrape", map[string]any{"creators": []string{"Pat Example"}, "background": true}, &out)
	f.awaitEnd(out.Job.ID)
	st := f.status(out.Job.ID, nil)
	s := st.Job.Scrape
	if st.Job.State != jobFailed || st.Job.Error == nil || st.Job.Error.Code != codeUnsupportedURL ||
		s.TargetsTotal != 2 || s.Summary.Saved != 1 || s.Summary.Failed != 1 || !slices.Equal(s.Creators, []string{"Pat Example"}) {
		t.Errorf("job = %+v scrape = %+v", st.Job, s)
	}
}

// Jobs and an ordinary call take the gate one at a time, in order.
func TestMCPJobsShareTheGateWithCalls(t *testing.T) {
	f := newJobsFixture(t)
	one := jobsHold(t, "one")
	a := f.start("one")
	<-one.started
	b := f.start("two")
	if b.State != jobWaiting || b.StartedAt != "" {
		t.Errorf("second job = %+v", b)
	}
	called := make(chan error, 1)
	go func() {
		var out scrapeOutput
		_, err := jobsCall(context.Background(), f.cs, "scrape", map[string]any{"urls": jobsURLs("call")}, &out)
		called <- err
	}()
	for inLine(f.jobs) < 3 {
		runtime.Gosched()
	}
	c := f.start("three")
	if got := jobsSc.ran(); !slices.Equal(got, jobsURLs("one")) {
		t.Errorf("ran %v while the first job had the gate", got)
	}
	close(one.release)
	if err := <-called; err != nil {
		t.Fatal(err)
	}
	for _, j := range []*jobStatus{a, b, c} {
		f.awaitEnd(j.ID)
		if st := f.status(j.ID, nil); st.Job.State != jobDone {
			t.Errorf("job = %+v", st.Job)
		}
	}
	if got := jobsSc.ran(); !slices.Equal(got, jobsURLs("one", "two", "call", "three")) || jobsSc.overlap {
		t.Errorf("order %v, overlap %v", got, jobsSc.overlap)
	}

	var list jobStatusResult
	raw := f.ok(jobStatusTool, map[string]any{"limit": 2}, &list)
	if list.Total != 3 || list.Count != 2 || !list.HasMore || list.Jobs[0].ID != c.ID || list.Jobs[1].ID != b.ID {
		t.Errorf("list = %+v", list)
	}
	if strings.Contains(raw, `"targets":[`) {
		t.Errorf("the list carries targets: %s", raw)
	}
}

func inLine(r *jobRegistry) int {
	r.gate.mu.Lock()
	defer r.gate.mu.Unlock()
	return len(r.gate.line)
}

func TestMCPStopJobWhileWaiting(t *testing.T) {
	f := newJobsFixture(t)
	first := jobsHold(t, "first")
	a := f.start("first")
	<-first.started
	b := f.start("never")
	if got := f.stop(b.ID); got.State != jobStopped || got.StartedAt != "" || got.EndedAt == "" || got.Scrape.TargetsDone != 0 {
		t.Errorf("stopped = %+v", got)
	}
	c := f.start("after")
	close(first.release)
	f.awaitEnd(a.ID)
	f.awaitEnd(c.ID)
	if got := jobsSc.ran(); !slices.Equal(got, jobsURLs("first", "after")) {
		t.Errorf("ran %v", got)
	}
	if st := f.status(b.ID, nil); st.Job.State != jobStopped || st.Job.Error != nil {
		t.Errorf("job = %+v", st.Job)
	}
}

func TestMCPStopJobWhileRunning(t *testing.T) {
	f := newJobsFixture(t)
	cut := jobsHold(t, "cut")
	job := f.start("whole", "cut", "never")
	<-cut.started
	if got := f.stop(job.ID); got.State != jobStopping && got.State != jobStopped {
		t.Errorf("state after stop = %q", got.State)
	}
	f.awaitEnd(job.ID)
	st := f.status(job.ID, nil)
	s := st.Job.Scrape
	if st.Job.State != jobStopped || st.Job.Error != nil || !s.Summary.Interrupted || s.Summary.Saved != 1 || s.Summary.Skipped != 1 {
		t.Errorf("job = %+v summary = %+v", st.Job, s.Summary)
	}
	var got []string
	for _, r := range s.Targets {
		got = append(got, r.Status)
	}
	if !slices.Equal(got, []string{statusSaved, statusInterrupted, statusSkipped}) {
		t.Errorf("statuses = %v", got)
	}
	if n := scenesOnDisk(t, f.dir, "cut"); n != 2 {
		t.Errorf("partial save: %d scenes", n)
	}

	before := f.status(job.ID, nil)
	if again := f.stop(job.ID); again.State != jobStopped || again.EndedAt != before.Job.EndedAt {
		t.Errorf("a second stop changed the job: %+v", again)
	}
	done := f.start("next")
	f.awaitEnd(done.ID)
	if got := f.stop(done.ID); got.State != jobDone {
		t.Errorf("stopping a finished job made it %q", got.State)
	}
}

func TestMCPStopJobDoesNotWaitForASlowStop(t *testing.T) {
	f := newJobsFixture(t)
	slow := jobsControl(t, "slow", &jobsCtl{hold: true, stuck: true})
	job := f.start("slow")
	<-slow.started
	if got := f.stop(job.ID); got.State != jobStopping || got.EndedAt != "" {
		t.Errorf("job = %+v", got)
	}
	if st := f.status(job.ID, nil); st.Job.State != jobStopping {
		t.Errorf("state = %q", st.Job.State)
	}
	close(slow.release)
	f.awaitEnd(job.ID)
	if st := f.status(job.ID, nil); st.Job.State != jobStopped || st.Job.Scrape.ScenesSaved != 2 {
		t.Errorf("job = %+v", st.Job)
	}
}

func TestMCPJobPanicEndsOnlyTheJob(t *testing.T) {
	f := newJobsFixture(t)
	jobsControl(t, "boom", &jobsCtl{panicWith: "kaboom"})
	job := f.start("fine", "boom", "never")
	f.awaitEnd(job.ID)
	st := f.status(job.ID, nil)
	if e := st.Job.Error; st.Job.State != jobFailed || e == nil || e.Code != codeError || !strings.Contains(e.Message, "kaboom") {
		t.Errorf("job = %+v error = %+v", st.Job, st.Job.Error)
	}
	if s := st.Job.Scrape; s.TargetsDone != 1 || s.CurrentTarget != nil || s.Summary != nil {
		t.Errorf("scrape = %+v", s)
	}
	next := f.start("after-panic")
	f.awaitEnd(next.ID)
	if st := f.status(next.ID, nil); st.Job.State != jobDone {
		t.Errorf("the next job = %+v", st.Job)
	}
}

func TestMCPJobLimits(t *testing.T) {
	f := newJobsFixture(t)
	first := jobsHold(t, "first")
	f.start("first")
	<-first.started
	var waiting []*jobStatus
	for i := range maxWaitingJobs {
		waiting = append(waiting, f.start(fmt.Sprintf("w%d", i)))
	}
	je := f.fails("scrape", map[string]any{"urls": jobsURLs("over"), "background": true})
	if je.Code != codeRefused || je.Reason != reasonTooManyJobs {
		t.Errorf("one job too many: %+v", je)
	}
	f.stop(waiting[0].ID)
	last := f.start("fits")
	close(first.release)
	f.awaitEnd(last.ID)
	if slices.Contains(jobsSc.ran(), jobsPrefix+"over") {
		t.Error("the refused job ran")
	}
}

func TestMCPFinishedJobsAreKeptUpToALimit(t *testing.T) {
	f := newJobsFixture(t)
	start := func(work func(context.Context) error) string {
		j, err := f.jobs.start("test", &scrapeJob{}, work)
		if err != nil {
			t.Fatal(err)
		}
		return j.ID
	}
	release := make(chan struct{})
	running := start(func(context.Context) error { <-release; return nil })
	var stopped []string
	for range maxFinishedJobs + 1 {
		id := start(func(context.Context) error { return errors.New("a stopped job ran") })
		j, err := f.jobs.find(id)
		if err != nil {
			t.Fatal(err)
		}
		f.jobs.stop(j)
		stopped = append(stopped, id)
	}
	if je := f.fails(jobStatusTool, map[string]any{"id": stopped[0]}); je.Code != codeInvalidArgs {
		t.Errorf("oldest finished job: %+v", je)
	}
	if st := f.status(stopped[1], nil); st.Job.State != jobStopped || st.Job.Kind != "test" {
		t.Errorf("job = %+v", st.Job)
	}
	// The job that ends last stays, though it was started first.
	close(release)
	f.awaitEnd(running)
	if st := f.status(running, nil); st.Job.State != jobDone {
		t.Errorf("job = %+v", st.Job)
	}
	f.fails(jobStatusTool, map[string]any{"id": stopped[1]})
	var list jobStatusResult
	f.ok(jobStatusTool, nil, &list)
	if list.Total != maxFinishedJobs {
		t.Errorf("%d jobs kept, want %d", list.Total, maxFinishedJobs)
	}
}

func TestMCPJobUnknownIDs(t *testing.T) {
	f := newJobsFixture(t)
	job := f.start("x")
	f.awaitEnd(job.ID)
	other := newJobRegistry()
	for _, id := range []string{" ", "1", job.ID + " ", strings.ToUpper(job.ID), "../../etc/passwd", "a\x00b\n{\"x\":1}", strings.Repeat("é", 100000), other.prefix + "-1"} {
		for _, tool := range []string{jobStatusTool, stopJobTool} {
			je := f.fails(tool, map[string]any{"id": id})
			if je.Code != codeInvalidArgs || !strings.Contains(je.Message, "end with the server") || len(je.Message) > 600 {
				t.Errorf("%s: %s, %d bytes: %.200s", tool, je.Code, len(je.Message), je.Message)
			}
		}
	}
	f.fails(stopJobTool, map[string]any{"id": ""})
}

func TestMCPJobStatusWaits(t *testing.T) {
	f := newJobsFixture(t)
	asked, fire := make(chan time.Duration), make(chan time.Time)
	f.jobs.after = func(d time.Duration) <-chan time.Time {
		asked <- d
		return fire
	}
	held := jobsHold(t, "held")
	job := f.start("held")
	<-held.started
	wait := func(ctx context.Context) chan string {
		state := make(chan string, 1)
		go func() {
			var out jobStatusResult
			if _, err := jobsCall(ctx, f.cs, jobStatusTool, map[string]any{"id": job.ID, "wait_seconds": 9999}, &out); err != nil {
				state <- "error"
				return
			}
			state <- out.Job.State
		}()
		return state
	}

	got := wait(context.Background())
	if d := <-asked; d != maxJobWait*time.Second {
		t.Errorf("waits %s, want the cap of %d seconds", d, maxJobWait)
	}
	fire <- time.Time{}
	if s := <-got; s != jobRunning {
		t.Errorf("state after the wait = %q", s)
	}

	// Giving up a waiting call leaves the job alone.
	ctx, cancel := context.WithCancel(context.Background())
	got = wait(ctx)
	<-asked
	cancel()
	if s := <-got; s != "error" {
		t.Errorf("cancelled wait = %q", s)
	}
	if st := f.status(job.ID, nil); st.Job.State != jobRunning {
		t.Errorf("state after a cancelled wait = %q", st.Job.State)
	}

	got = wait(context.Background())
	<-asked
	close(held.release)
	if s := <-got; s != jobDone {
		t.Errorf("state when the job ended = %q", s)
	}
	f.status(job.ID, map[string]any{"wait_seconds": -5})
	if je := f.fails(jobStatusTool, map[string]any{"wait_seconds": 5}); je.Code != codeInvalidArgs {
		t.Errorf("wait without an id: %+v", je)
	}
}

func TestMCPJobShowsNoSecrets(t *testing.T) {
	const marker = "MARKER-SECRET"
	f := newJobsFixture(t, func(c *config.Config) {
		c.SiteCookies = map[string]string{"mcpjobs": "session=" + marker}
		c.Stash.APIKey = marker
		c.Cove.APIToken = marker
	})
	secret := &url.Error{Op: "Get", URL: "https://api.example/list?key=" + marker, Err: errors.New("refused")}
	jobsControl(t, "err", &jobsCtl{err: secret})
	jobsControl(t, "panic", &jobsCtl{panicWith: fmt.Errorf("lost: %w", secret)})
	for _, name := range []string{"err", "panic"} {
		job := f.start(name)
		f.awaitEnd(job.ID)
		var out jobStatusResult
		raw := f.ok(jobStatusTool, map[string]any{"id": job.ID}, &out)
		if out.Job.State != jobFailed || out.Job.Error == nil || strings.Contains(raw, marker) {
			t.Errorf("%s: %s", name, raw)
		}
	}
}

func TestMCPJobsWriteNothingToStdout(t *testing.T) {
	f := newJobsFixture(t)
	jobsControl(t, "boom", &jobsCtl{panicWith: "kaboom"})
	out := captureStdout(t, func() {
		for _, n := range []string{"quiet", "boom"} {
			f.awaitEnd(f.start(n).ID)
		}
		f.ok(jobStatusTool, nil, &jobStatusResult{})
	})
	if out != "" {
		t.Errorf("stdout got %q", out)
	}
}

func TestMCPJobToolAnnotations(t *testing.T) {
	f := newJobsFixture(t)
	res, err := f.cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, tool := range res.Tools {
		a := tool.Annotations
		switch tool.Name {
		case jobStatusTool, stopJobTool:
			seen++
			if a.ReadOnlyHint != (tool.Name == jobStatusTool) || *a.DestructiveHint || *a.OpenWorldHint {
				t.Errorf("%s annotations = %+v", tool.Name, a)
			}
		}
	}
	if seen != 2 {
		t.Errorf("%d job tools offered", seen)
	}
}

func TestMCPBackgroundNeedsJobStatus(t *testing.T) {
	f := newJobsFixture(t, func(c *config.Config) { c.MCP.DisabledTools = []string{jobStatusTool} })
	if je := f.fails("scrape", map[string]any{"urls": jobsURLs("x"), "background": true}); je.Code != codeInvalidArgs {
		t.Errorf("error = %+v", je)
	}
	f.ok("scrape", map[string]any{"urls": jobsURLs("x")}, &scrapeOutput{})
}
