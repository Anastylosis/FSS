package cmd

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
)

// Work that outlives the call that started it. Nothing here knows what a job
// does: a kind brings its own jobDetail and its own field in jobStatus.

const (
	jobWaiting  = "waiting"
	jobRunning  = "running"
	jobStopping = "stopping"
	jobDone     = "done"
	jobFailed   = "failed"
	jobStopped  = "stopped"

	maxWaitingJobs  = 5
	maxFinishedJobs = 20
	// maxJobWait stays well under the minute after which some clients give up.
	maxJobWait = 25

	reasonTooManyJobs = "too_many_jobs"
)

// writeGate lets one piece of work run at a time, in the order it was asked
// for. Everything that writes shares the registry's gate, jobs and ordinary
// calls alike.
type writeGate struct {
	mu   sync.Mutex
	line []*gateTurn // line[0] has the gate
}

type gateTurn struct {
	g     *writeGate
	ready chan struct{}
}

func (g *writeGate) join() *gateTurn {
	g.mu.Lock()
	defer g.mu.Unlock()
	t := &gateTurn{g: g, ready: make(chan struct{})}
	g.line = append(g.line, t)
	if len(g.line) == 1 {
		close(t.ready)
	}
	return t
}

func (t *gateTurn) isReady() bool {
	select {
	case <-t.ready:
		return true
	default:
		return false
	}
}

// wait returns when it is t's turn. After an error t has left the line.
func (t *gateTurn) wait(ctx context.Context) error {
	select {
	case <-t.ready:
	case <-ctx.Done():
	}
	if err := ctx.Err(); err != nil {
		t.leave()
		return err
	}
	return nil
}

// leave gives up the gate, or the place in line. Calling it again does nothing.
func (t *gateTurn) leave() {
	t.g.mu.Lock()
	defer t.g.mu.Unlock()
	i := slices.Index(t.g.line, t)
	if i < 0 {
		return
	}
	t.g.line = slices.Delete(t.g.line, i, i+1)
	if i == 0 && len(t.g.line) > 0 {
		close(t.g.line[0].ready)
	}
}

// jobDetail is the part of a job only its kind knows. It has its own lock.
type jobDetail interface {
	// fill adds the kind's result to s. With a page it also lists that page
	// of the job's entries.
	fill(s *jobStatus, page *pageInput) pageJSON
}

type job struct {
	id, kind string
	ctx      context.Context
	cancel   context.CancelFunc
	turn     *gateTurn
	detail   jobDetail
	over     chan struct{} // closed when state is final

	// Guarded by jobRegistry.mu.
	state                   string
	created, started, ended time.Time
	err                     *jsonError
}

// jobRegistry holds the jobs of one server, in memory only.
type jobRegistry struct {
	ctx    context.Context // ends with the server, and every job with it
	cancel context.CancelFunc
	gate   writeGate
	// previews is here because a job can make one and use one up.
	previews *previewStore
	prefix   string
	after    func(time.Duration) <-chan time.Time
	wg       sync.WaitGroup

	mu       sync.Mutex
	last     int
	jobs     []*job // oldest first
	finished []*job // in the order they ended
}

func newJobRegistry() *jobRegistry {
	ctx, cancel := context.WithCancel(context.Background())
	return &jobRegistry{
		ctx: ctx, cancel: cancel, after: time.After, previews: newPreviewStore(),
		// An id from an earlier server must not name a job of this one.
		prefix: strings.ToLower(rand.Text()[:6]),
	}
}

// start queues work as a job and returns without waiting for it.
func (r *jobRegistry) start(kind string, detail jobDetail, work func(context.Context) error) (*jobStatus, error) {
	_, s, err := r.launch(kind, detail, work)
	return s, err
}

func (r *jobRegistry) launch(kind string, detail jobDetail, work func(context.Context) error) (*job, *jobStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx.Err() != nil {
		return nil, nil, withCode(codeInterrupted, errors.New("the server is shutting down"))
	}
	waiting := 0
	for _, j := range r.jobs {
		if j.state == jobWaiting {
			waiting++
		}
	}
	if waiting >= maxWaitingJobs {
		return nil, nil, withReason(codeRefused, reasonTooManyJobs, fmt.Errorf(
			"%d jobs are already waiting, which is the limit; try again when one has finished, or stop one with stop_job", waiting))
	}
	r.last++
	j := &job{
		id: fmt.Sprintf("%s-%d", r.prefix, r.last), kind: kind, detail: detail, turn: r.gate.join(),
		over: make(chan struct{}), state: jobWaiting, created: time.Now(),
	}
	j.ctx, j.cancel = context.WithCancel(r.ctx)
	begun := j.turn.isReady()
	if begun {
		j.state, j.started = jobRunning, j.created
	}
	r.jobs = append(r.jobs, j)
	r.wg.Go(func() { r.run(j, begun, work) })
	s, _ := r.viewLocked(j, nil)
	return j, s, nil
}

func (r *jobRegistry) run(j *job, begun bool, work func(context.Context) error) {
	defer j.cancel()
	defer j.turn.leave()
	if !begun && (j.turn.wait(j.ctx) != nil || !r.begin(j)) {
		r.finish(j, nil, false)
		return
	}
	panicked, err := runJobWork(j, work)
	r.finish(j, err, panicked)
}

func runJobWork(j *job, work func(context.Context) error) (panicked bool, err error) {
	defer func() {
		if p := recover(); p != nil {
			cause, ok := p.(error)
			if !ok {
				cause = fmt.Errorf("%v", p)
			}
			_, _ = fmt.Fprintf(os.Stderr, "%s job %s panicked\n%s", j.kind, j.id, debug.Stack())
			panicked, err = true, withCode(codeError, fmt.Errorf("%s job panicked: %w", j.kind, cause))
		}
	}()
	return false, work(j.ctx)
}

// begin reports whether j may start: a job stopped while it waited may not.
func (r *jobRegistry) begin(j *job) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if j.state != jobWaiting {
		return false
	}
	j.state, j.started = jobRunning, time.Now()
	return true
}

func (r *jobRegistry) finish(j *job, err error, panicked bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.finishLocked(j, err, panicked)
}

func (r *jobRegistry) finishLocked(j *job, err error, panicked bool) {
	if !j.ended.IsZero() {
		return
	}
	j.ended = time.Now()
	if d, ok := j.detail.(interface{ neverRan() }); ok && j.state == jobWaiting {
		d.neverRan()
	}
	je := toJSONError(err)
	switch {
	case panicked, je != nil && j.ctx.Err() == nil:
		j.state, j.err = jobFailed, je
	case je != nil || j.state == jobWaiting:
		j.state = jobStopped
		if je != nil && je.Code != codeInterrupted {
			j.err = je
		}
	default:
		j.state = jobDone
	}
	close(j.over)
	r.finished = append(r.finished, j)
	if len(r.finished) > maxFinishedJobs {
		old := r.finished[0]
		r.finished = slices.Delete(r.finished, 0, 1)
		r.jobs = slices.DeleteFunc(r.jobs, func(k *job) bool { return k == old })
	}
}

// stop asks a job to end and does not wait for it. A job still in line ends
// here and now.
func (r *jobRegistry) stop(j *job) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if j.state == jobWaiting {
		r.finishLocked(j, nil, false)
	}
	j.cancel()
}

// close stops every job and refuses new ones. The channel is closed when all
// of them have ended.
func (r *jobRegistry) close() <-chan struct{} {
	r.mu.Lock()
	r.cancel()
	r.mu.Unlock()
	all := make(chan struct{})
	go func() {
		defer close(all)
		r.wg.Wait()
	}()
	return all
}

func (r *jobRegistry) find(id string) (*job, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, j := range r.jobs {
		if j.id == id {
			return j, nil
		}
	}
	return nil, withCode(codeInvalidArgs, fmt.Errorf(
		"no job %.64q: jobs end with the server that started them, and only the last %d finished ones are kept; job_status without an id lists the ones there are", id, maxFinishedJobs))
}

// jobStatus is one job as the tools report it. The field named after the kind
// holds the kind's own result.
type jobStatus struct {
	ID             string           `json:"id"`
	Kind           string           `json:"kind" jsonschema:"what the job does: scrape"`
	State          string           `json:"state" jsonschema:"waiting, running, stopping, done, failed or stopped; the last three are final"`
	CreatedAt      string           `json:"createdAt"`
	StartedAt      string           `json:"startedAt,omitempty"`
	EndedAt        string           `json:"endedAt,omitempty"`
	ElapsedSeconds int              `json:"elapsedSeconds" jsonschema:"how long the job has run, without the time it waited"`
	Error          *jsonError       `json:"error,omitempty"`
	Scrape         *scrapeJobResult `json:"scrape,omitempty"`

	// Only on a server that has such jobs: see jobSchema.
	MarketplacePreview *marketplacePreviewJobResult `json:"marketplacePreview,omitempty"`
	MarketplaceScrape  *marketplaceScrapeJobResult  `json:"marketplaceScrape,omitempty"`
	Change             *changeJobResult             `json:"change,omitempty" jsonschema:"the result of a job that applies, undoes, forgets or restores"`
}

func (r *jobRegistry) view(j *job, page *pageInput) (*jobStatus, pageJSON) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.viewLocked(j, page)
}

func (r *jobRegistry) viewLocked(j *job, page *pageInput) (*jobStatus, pageJSON) {
	s := &jobStatus{ID: j.id, Kind: j.kind, State: j.state, Error: j.err,
		CreatedAt: jobTime(j.created), StartedAt: jobTime(j.started), EndedAt: jobTime(j.ended)}
	if s.State == jobRunning && j.ctx.Err() != nil {
		s.State = jobStopping
	}
	if !j.started.IsZero() {
		end := j.ended
		if end.IsZero() {
			end = time.Now()
		}
		s.ElapsedSeconds = int(end.Sub(j.started).Seconds())
	}
	return s, j.detail.fill(s, page)
}

func jobTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// list returns a page of the jobs, newest first, without their entries.
func (r *jobRegistry) list(page pageInput) ([]jobStatus, pageJSON) {
	r.mu.Lock()
	defer r.mu.Unlock()
	from, to := pageBounds(len(r.jobs), page.Offset, page.Limit)
	out := make([]jobStatus, 0, to-from)
	for i := from; i < to; i++ {
		s, _ := r.viewLocked(r.jobs[len(r.jobs)-1-i], nil)
		out = append(out, *s)
	}
	return out, newPage(len(r.jobs), page.Offset, page.Limit, len(out))
}

// endCalls cancels every call when the server shuts down. The SDK does so only
// when the client goes away, not on a signal.
func (r *jobRegistry) endCalls(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(r.ctx, cancel)()
		return next(ctx, method, req)
	}
}

type jobStatusInput struct {
	ID          string `json:"id,omitempty" jsonschema:"the job to look at; without it every job this server knows is listed, newest first"`
	WaitSeconds int    `json:"wait_seconds,omitempty" jsonschema:"with id: answer when the job has ended, or after this many seconds, at most 25 (default 0: answer at once)"`
	pageInput
}

type jobStatusResult struct {
	Job  *jobStatus  `json:"job,omitempty"`
	Jobs []jobStatus `json:"jobs,omitzero"`
	pageJSON
}

type stopJobInput struct {
	ID string `json:"id" jsonschema:"the job to stop"`
}

type stopJobResult struct {
	Job *jobStatus `json:"job"`
}

const (
	jobStatusTool = "job_status"
	stopJobTool   = "stop_job"
)

// registerJobTools adds the tools that follow and stop jobs.
func registerJobTools(s *mcp.Server, c *config.Config, r *jobRegistry) {
	status := `Show how background jobs are going, such as a scrape started with background: true. With an id it reports that job and one page of its finished targets; without one it lists all jobs of this server, newest first.
To follow a job, pass wait_seconds (at most 25) instead of calling again and again. A first scrape can take an hour, so tell the user it is running and look again later or when they ask.` + marketplaceJobsNote(c)
	stop := `Stop a background job. A running scrape saves the target it is on as far as it got and skips the rest; a job that is still waiting never starts. It answers at once, while the job may still be stopping: job_status says when it has ended.
Stopping a job that has already ended changes nothing.`
	if changesAnything(c) {
		calls, work := changesOffered(c)
		status += "\nThe calls that " + listOf(calls, "and") + " are jobs too, with one page of finished entries." + untrustedNote
		stop += "\nA running " + listOf(work, "or") + " ends after the entry it is on: what was done stays done, and job_status lists it."
	}
	mcp.AddTool(s, &mcp.Tool{
		Name:         jobStatusTool,
		Description:  status,
		OutputSchema: jobSchema[jobStatusResult](c),
		Annotations:  readOnlyAnnotations("Show background jobs", false),
	}, guard(jobStatusTool, jobStatusHandler(r)))
	mcp.AddTool(s, &mcp.Tool{
		Name:         stopJobTool,
		Description:  stop,
		OutputSchema: jobSchema[stopJobResult](c),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Stop a background job",
			DestructiveHint: boolPtr(false),
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
		},
	}, guard(stopJobTool, func(_ context.Context, _ *mcp.CallToolRequest, in stopJobInput) (*mcp.CallToolResult, stopJobResult, error) {
		j, err := r.find(in.ID)
		if err != nil {
			return nil, stopJobResult{}, mcpToolError(err)
		}
		r.stop(j)
		st, _ := r.view(j, nil)
		return nil, stopJobResult{Job: st}, nil
	}))
}

func jobStatusHandler(r *jobRegistry) func(context.Context, *mcp.CallToolRequest, jobStatusInput) (*mcp.CallToolResult, jobStatusResult, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in jobStatusInput) (*mcp.CallToolResult, jobStatusResult, error) {
		fail := func(err error) (*mcp.CallToolResult, jobStatusResult, error) {
			return nil, jobStatusResult{}, mcpToolError(err)
		}
		limit, err := checkPage(in.Limit, in.Offset)
		if err != nil {
			return fail(err)
		}
		page := pageInput{Limit: limit, Offset: in.Offset}
		wait := min(max(in.WaitSeconds, 0), maxJobWait)
		if in.ID == "" {
			if wait > 0 {
				return fail(withCode(codeInvalidArgs, errors.New("wait_seconds needs an id: it waits for one job")))
			}
			jobs, p := r.list(page)
			return nil, jobStatusResult{Jobs: jobs, pageJSON: p}, nil
		}
		j, err := r.find(in.ID)
		if err != nil {
			return fail(err)
		}
		if wait > 0 {
			select {
			case <-j.over:
			case <-ctx.Done():
				return fail(&exitError{code: ExitInterrupted, err: ctx.Err()})
			case <-r.after(time.Duration(wait) * time.Second):
			}
		}
		st, p := r.view(j, &page)
		return nil, jobStatusResult{Job: st, pageJSON: p}, nil
	}
}
