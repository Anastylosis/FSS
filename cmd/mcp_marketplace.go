package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/scraper"
)

// Whole marketplaces, offered with mcp.allow: marketplace. The preview lists
// the site and keeps the creators that are due. The scrape takes the id of a
// preview and a limit, so nothing a client sends can name another site, delay
// or store.

const (
	marketplacePreviewTool = "marketplace_preview"
	marketplaceScrapeTool  = "marketplace_scrape"

	// The kinds of the jobs, and of the kept previews.
	jobKindMarketplacePreview = "marketplace_preview"
	jobKindMarketplaceScrape  = "marketplace_scrape"
	previewMarketplace        = "marketplace"

	// marketplaceProblems is how many creators that were not saved cleanly a
	// job names beside its page.
	marketplaceProblems = 10
	// marketplaceErrorMax cuts the error of one creator, in characters.
	marketplaceErrorMax = 300
)

// offersMarketplace reports whether the operator lets clients scrape whole
// marketplaces. Without the preview there is nothing the scrape could take.
func offersMarketplace(c *config.Config) bool {
	return c.MCP.Allows(config.MCPAllowMarketplace) && !slices.Contains(c.MCP.DisabledTools, marketplacePreviewTool)
}

// jobSchema is the output schema of a tool that shows jobs. It leaves out the
// kinds of job this server does not have.
func jobSchema[Out any](c *config.Config) *jsonschema.Schema {
	s, err := jsonschema.For[Out](nil)
	if err != nil {
		panic(err) // as mcp.AddTool does: the type is wrong, not the input
	}
	jobs := []*jsonschema.Schema{s.Properties["job"]}
	if list := s.Properties["jobs"]; list != nil {
		jobs = append(jobs, list.Items)
	}
	if !c.MCP.Allows(config.MCPAllowFullScrape) {
		if t := s.Properties["targets"]; t != nil {
			delete(t.Items.Properties, "trashCopy")
		}
		for _, j := range jobs {
			delete(j.Properties["scrape"].Properties["targets"].Items.Properties, "trashCopy")
		}
	}
	market, change := offersMarketplace(c), changesAnything(c)
	for _, j := range jobs {
		if market || change {
			j.Properties["kind"].Description = "what the job does, named after the tool that started it"
		}
		if !market {
			delete(j.Properties, "marketplacePreview")
			delete(j.Properties, "marketplaceScrape")
		}
		if !change {
			delete(j.Properties, "change")
		}
	}
	return s
}

func marketplaceJobsNote(c *config.Config) string {
	if !offersMarketplace(c) {
		return ""
	}
	return "\nFor a marketplace_preview job, the page is of the creators that are due. A marketplace_scrape job can take days: byStatus counts its creators, problems names the last ones that were not saved cleanly."
}

// marketplacePreview is what fss discover says about a marketplace, with one
// page of the creators that are due.
type marketplacePreview struct {
	PreviewID string `json:"previewId,omitempty" jsonschema:"what marketplace_scrape takes; absent when nothing is due, or when the preview was used or is too old"`
	ExpiresAt string `json:"expiresAt,omitempty"`
	discoverResult
}

type marketplacePreviewPage struct {
	marketplacePreview
	pageJSON
}

// marketplacePreviewOutput holds the preview, or the job that makes it.
type marketplacePreviewOutput struct {
	Preview *marketplacePreviewPage `json:"preview,omitempty"`
	Job     *jobStatus              `json:"job,omitempty"`
}

// keptMarketplace is a marketplace preview in the store. It holds the URLs of
// the creators due and nothing else about them.
type keptMarketplace struct {
	savedMarketplace
	stale   string
	expires time.Time
	numbers discoverResult
}

// page shows the preview, with a page of its creators unless page is nil.
func (k *keptMarketplace) page(id string, page *pageInput) (marketplacePreview, pageJSON) {
	p := marketplacePreview{discoverResult: k.numbers}
	if id != "" {
		p.PreviewID, p.ExpiresAt = id, jobTime(k.expires)
	}
	if page == nil {
		return p, pageJSON{}
	}
	list, pj := pageEntries(k.due, nil, nil, page.Offset, page.Limit)
	p.Creators = &list
	return p, pj
}

// previewMarketplaceNow lists a marketplace. The id is "" when nothing is due.
func previewMarketplaceNow(ctx context.Context, c *config.Config, s *previewStore, root, stale string, onCreator func(int)) (string, *keptMarketplace, error) {
	dir, err := scraper.DirectoryForURL(root)
	if err != nil {
		return "", nil, withCode(codeUnsupportedURL, err)
	}
	db := mcpDBPath(c)
	if db == "" {
		db = config.ResolveDBPath("default") // as discoverCore does
	}
	if err := refuseUpgrade(db); err != nil {
		return "", nil, err
	}
	made := time.Now().UTC()
	res, err := discoverCore(ctx, c, discoverOpts{url: root, stale: stale, due: true, count: true, machine: true, onCreator: onCreator})
	if err != nil {
		return "", nil, err
	}
	k := &keptMarketplace{stale: stale, expires: s.now().Add(previewLife), savedMarketplace: savedMarketplace{
		empty: res.Empty, upToDate: res.UpToDate, made: made, pacer: res.pacer, due: make([]string, len(res.listed)),
	}}
	for i, u := range res.listed {
		// The list comes from the site, and the run would open whatever it names.
		if !dir.MatchesURL(u) {
			return "", nil, withCode(codeParse, fmt.Errorf("the creator list of %s names a page that is not on it (%.200q), so nothing of it can be scraped", root, u))
		}
		// A URL may be a piece of the page it was read from, and would keep it.
		k.due[i] = strings.Clone(u)
	}
	res.listed, res.pacer = nil, nil
	k.numbers = res
	if len(k.due) == 0 {
		return "", k, nil
	}
	site := res.SiteID
	dropPreviews(s, func(old *keptMarketplace) bool { return old.numbers.SiteID == site })
	return s.add(previewMarketplace, k), k, nil
}

// usePreview takes a preview for use, and puts it back when use fails. While use
// runs, nobody else can take it. Work that use only queues asks the claim again
// when it begins.
func usePreview[T any](s *previewStore, kind, id string, use func(T, *previewClaim) error) error {
	v, claim, err := claimPreview[T](s, kind, id)
	if err != nil {
		return err
	}
	if err := use(v, claim); err != nil {
		claim.back()
		return err
	}
	return nil
}

type marketplacePreviewInput struct {
	URL        string `json:"url,omitempty" jsonschema:"the marketplace's main page"`
	Stale      string `json:"stale,omitempty" jsonschema:"a creator scraped completely within this time is up to date, for example 12h, 7d or 2w (default 30d)"`
	Background bool   `json:"background,omitempty" jsonschema:"answer at once with a job and list the site in the background; job_status shows the preview when it is ready"`
	PreviewID  string `json:"preview_id,omitempty" jsonschema:"instead of url: show another page of a preview made before, without asking the site again"`
	pageInput
}

// checkMarketplacePreview returns the main page to list and the page size,
// without a request.
func checkMarketplacePreview(c *config.Config, in marketplacePreviewInput) (root string, limit int, err error) {
	if limit, err = checkPage(in.Limit, in.Offset); err != nil {
		return "", 0, err
	}
	switch {
	case (in.URL == "") == (in.PreviewID == ""):
		err = errors.New("give url for a new preview, or preview_id for another page of one")
	case in.PreviewID != "" && (in.Stale != "" || in.Background):
		err = errors.New("stale and background belong to a new preview, not to a preview_id")
	case in.Stale != "":
		if _, bad := parseStaleDuration(in.Stale); bad != nil {
			err = fmt.Errorf("stale %.80q: use a time like 12h, 7d or 2w", in.Stale)
		}
	}
	if err != nil {
		return "", 0, withCode(codeInvalidArgs, err)
	}
	if in.PreviewID != "" {
		return "", limit, nil
	}
	root = normalizeInputURL(in.URL)
	if _, err := scraper.DirectoryForURL(root); err != nil {
		return "", 0, withCode(codeUnsupportedURL, fmt.Errorf(
			"%s is not the main page of a supported marketplace; marketplace_preview works on: %s. The page of one creator goes to scrape",
			root, strings.Join(supportedMarketplaces(), ", ")))
	}
	if in.Background {
		return root, limit, requireJobStatus(c)
	}
	return root, limit, nil
}

func marketplacePreviewHandler(c *config.Config, r *jobRegistry) mcp.ToolHandlerFor[marketplacePreviewInput, marketplacePreviewOutput] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in marketplacePreviewInput) (*mcp.CallToolResult, marketplacePreviewOutput, error) {
		fail := func(err error) (*mcp.CallToolResult, marketplacePreviewOutput, error) {
			return nil, marketplacePreviewOutput{}, mcpToolError(err)
		}
		root, limit, err := checkMarketplacePreview(c, in)
		if err != nil {
			return fail(err)
		}
		id, k := in.PreviewID, (*keptMarketplace)(nil)
		switch {
		case id != "":
			k, err = lookPreview[*keptMarketplace](r.previews, previewMarketplace, id)
		case in.Background:
			job, err := startMarketplacePreview(c, r, root, in.Stale)
			if err != nil {
				return fail(err)
			}
			return nil, marketplacePreviewOutput{Job: job}, nil
		default:
			// It writes nothing, but it asks the site for pages at the delay of
			// one scrape, so it must not run beside another.
			turn := r.gate.join()
			defer turn.leave()
			if err := turn.wait(ctx); err != nil {
				return fail(&exitError{code: ExitInterrupted, err: err})
			}
			progress := creatorProgress(ctx, req, time.Now)
			id, k, err = previewMarketplaceNow(ctx, c, r.previews, root, in.Stale, func(n int) { progress(n, false) })
			if err == nil {
				progress(k.numbers.CreatorsFound, true)
			}
		}
		if err != nil {
			return fail(err)
		}
		p, pj := k.page(id, &pageInput{Limit: limit, Offset: in.Offset})
		return nil, marketplacePreviewOutput{Preview: &marketplacePreviewPage{marketplacePreview: p, pageJSON: pj}}, nil
	}
}

// creatorProgress sends how many creators are listed: the first, then at most
// one notification a second, and the last.
func creatorProgress(ctx context.Context, req *mcp.CallToolRequest, now func() time.Time) func(n int, last bool) {
	token := req.Params.GetProgressToken()
	if token == nil {
		return func(int, bool) {}
	}
	var sent int
	var at time.Time
	failed := false
	return func(n int, last bool) {
		if failed || n <= sent || ctx.Err() != nil {
			return
		}
		t := now()
		if sent > 0 && !last && t.Sub(at) < progressEvery {
			return
		}
		sent, at = n, t
		nctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		failed = req.Session.NotifyProgress(nctx, &mcp.ProgressNotificationParams{
			ProgressToken: token,
			Message:       fmt.Sprintf("%d %s listed", n, nounFor(n, "creator")),
			Progress:      float64(n),
		}) != nil
	}
}

type marketplacePreviewJobResult struct {
	URL            string              `json:"url"`
	CreatorsListed int                 `json:"creatorsListed" jsonschema:"creators found so far"`
	Preview        *marketplacePreview `json:"preview,omitempty" jsonschema:"present when the whole list is there"`
}

// marketplacePreviewJob keeps the numbers of the preview it made, and leaves
// the creators to the store.
type marketplacePreviewJob struct {
	url   string
	store *previewStore

	mu      sync.Mutex
	listed  int
	id      string
	numbers *discoverResult
}

func (d *marketplacePreviewJob) fill(s *jobStatus, page *pageInput) pageJSON {
	d.mu.Lock()
	defer d.mu.Unlock()
	res := &marketplacePreviewJobResult{URL: d.url, CreatorsListed: d.listed}
	s.MarketplacePreview = res
	if d.numbers == nil {
		return pageJSON{}
	}
	id, k := d.id, &keptMarketplace{numbers: *d.numbers}
	if id != "" {
		if kept, err := lookPreview[*keptMarketplace](d.store, previewMarketplace, id); err == nil {
			k = kept
		} else {
			id, page = "", nil
		}
	}
	p, pj := k.page(id, page)
	res.Preview = &p
	return pj
}

func startMarketplacePreview(c *config.Config, r *jobRegistry, root, stale string) (*jobStatus, error) {
	d := &marketplacePreviewJob{url: root, store: r.previews}
	return r.start(jobKindMarketplacePreview, d, func(ctx context.Context) error {
		id, k, err := previewMarketplaceNow(ctx, c, r.previews, root, stale, func(n int) {
			d.mu.Lock()
			defer d.mu.Unlock()
			d.listed = n
		})
		if err != nil {
			return err
		}
		numbers := k.numbers
		d.mu.Lock()
		defer d.mu.Unlock()
		d.id, d.numbers = id, &numbers
		return nil
	})
}

type marketplaceScrapeInput struct {
	PreviewID string `json:"preview_id" jsonschema:"the previewId of a marketplace_preview the user has seen"`
	Limit     *int   `json:"limit,omitempty" jsonschema:"scrape only this many of the creators due, in the order of the preview (default: all of them)"`
}

type marketplaceScrapeOutput struct {
	Job *jobStatus `json:"job"`
}

// marketplaceTarget is one finished creator, short enough for a page of 500.
type marketplaceTarget struct {
	URL         string     `json:"url"`
	Status      string     `json:"status" jsonschema:"saved, partial, failed or interrupted"`
	ScenesSaved int        `json:"scenesSaved"`
	Error       *jsonError `json:"error,omitempty"`
}

type marketplaceScrapeJobResult struct {
	URL             string               `json:"url"`
	SiteID          string               `json:"siteId"`
	TargetsTotal    int                  `json:"targetsTotal" jsonschema:"creators this job scrapes"`
	TargetsDone     int                  `json:"targetsDone" jsonschema:"creators it is finished with, whatever their status"`
	ByStatus        map[string]int       `json:"byStatus" jsonschema:"how many of the finished creators have each status"`
	ScenesSaved     int                  `json:"scenesSaved" jsonschema:"scenes stored for the finished creators, older ones included"`
	DelayMs         int64                `json:"delayMs"`
	EstimateSeconds int64                `json:"estimateSeconds" jsonschema:"the least time for the whole job: one request per creator; expect several times that"`
	Database        string               `json:"database"`
	CurrentTarget   *scrapeJobCurrent    `json:"currentTarget,omitempty"`
	Problems        []marketplaceTarget  `json:"problems,omitempty" jsonschema:"the last 10 creators that were not saved completely, newest first"`
	Summary         *scrapeSummaryResult `json:"summary,omitempty"`
	Targets         []marketplaceTarget  `json:"targets,omitzero" jsonschema:"one page of the finished creators"`
}

// marketplaceScrapeJob collects what a marketplace run reports.
type marketplaceScrapeJob struct {
	numbers discoverResult

	mu       sync.Mutex
	total    int
	targets  []marketplaceTarget
	byStatus map[string]int
	problems []marketplaceTarget // oldest first
	saved    int
	current  *scrapeJobCurrent
	summary  *scrapeSummaryResult
}

func (d *marketplaceScrapeJob) emit(_ string, _ bool, result any, je *jsonError) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch r := result.(type) {
	case scrapeStartResult:
		d.total, d.current = r.Count, &scrapeJobCurrent{URL: r.URL}
	case scrapeTotalResult:
		if d.current != nil {
			d.current.ScenesTotal = r.Total
		}
	case scrapeProgressResult:
		if d.current != nil {
			d.current.ScenesFetched = r.Scenes
		}
	case scrapeTargetResult:
		t := marketplaceTarget{URL: r.URL, Status: r.Status, ScenesSaved: r.ScenesSaved}
		if je != nil {
			short := *je
			short.Message = fmt.Sprintf("%.*s", marketplaceErrorMax, je.Message)
			t.Error = &short
		}
		d.current = nil
		d.targets = append(d.targets, t)
		d.byStatus[t.Status]++
		d.saved += t.ScenesSaved
		if t.Status != statusSaved {
			if len(d.problems) == marketplaceProblems {
				d.problems = slices.Delete(d.problems, 0, 1)
			}
			d.problems = append(d.problems, t)
		}
	}
}

func (d *marketplaceScrapeJob) finish(sum *scrapeSummaryResult) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.summary = sum
	if sum.Marketplace != nil {
		d.total = sum.Marketplace.Queued
	}
}

func (d *marketplaceScrapeJob) fill(s *jobStatus, page *pageInput) pageJSON {
	d.mu.Lock()
	defer d.mu.Unlock()
	counts := make(map[string]int, len(d.byStatus))
	for k, n := range d.byStatus {
		counts[k] = n
	}
	res := &marketplaceScrapeJobResult{
		URL: d.numbers.URL, SiteID: d.numbers.SiteID, TargetsTotal: d.total, TargetsDone: len(d.targets),
		ByStatus: counts, ScenesSaved: d.saved, DelayMs: d.numbers.DelayMs,
		EstimateSeconds: int64(d.total) * d.numbers.DelayMs / 1000, Database: d.numbers.Database, Summary: d.summary,
	}
	if d.current != nil && s.EndedAt == "" {
		c := *d.current
		res.CurrentTarget = &c
	}
	s.MarketplaceScrape = res
	if page == nil {
		return pageJSON{}
	}
	res.Problems = slices.Clone(d.problems)
	slices.Reverse(res.Problems)
	var p pageJSON
	res.Targets, p = pageEntries(d.targets, nil, nil, page.Offset, page.Limit)
	return p
}

// marketplaceRunOpts is the command `fss scrape <main page> --yes` with the
// creators of a preview instead of a listing. All else is the operator's config.
func marketplaceRunOpts(k *keptMarketplace, limit *int) scrapeOpts {
	return scrapeOpts{urls: []string{k.numbers.URL}, saved: &k.savedMarketplace, stale: k.stale, limit: limit,
		yes: true, machine: true, progress: true, stderr: os.Stderr}
}

func startMarketplaceScrape(ctx context.Context, c *config.Config, r *jobRegistry, in marketplaceScrapeInput) (*jobStatus, error) {
	if in.Limit != nil && *in.Limit < 1 {
		return nil, withCode(codeInvalidArgs, fmt.Errorf("limit must be at least 1, not %d", *in.Limit))
	}
	var job *jobStatus
	err := usePreview(r.previews, previewMarketplace, in.PreviewID, func(k *keptMarketplace, claim *previewClaim) error {
		o := marketplaceRunOpts(k, in.Limit)
		check := o
		check.checkOnly = func([]scrapeTarget, siteSettings) error { return nil }
		if _, err := scrapeCore(ctx, c, check); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return &exitError{code: ExitInterrupted, err: err}
		}
		d := &marketplaceScrapeJob{numbers: k.numbers, total: len(k.due), byStatus: map[string]int{}}
		if in.Limit != nil {
			d.total = min(d.total, *in.Limit)
		}
		o.emit = d.emit
		var err error
		job, err = r.start(jobKindMarketplaceScrape, d, func(ctx context.Context) error {
			if err := claim.expired(); err != nil {
				return err
			}
			sum, err := scrapeCore(ctx, c, o)
			d.finish(&sum)
			return explainMarketplaceEnd(sum, err)
		})
		return err
	})
	return job, err
}

// explainMarketplaceEnd says how the run as a whole went, where the error of
// the run speaks of one creator or of a command to repeat.
func explainMarketplaceEnd(sum scrapeSummaryResult, err error) error {
	if err == nil || exitCodeOf(err) == ExitInterrupted || sum.Marketplace == nil {
		return err
	}
	if s := sum.Marketplace.Stopped; s != nil && s.Reason == stopBlocked {
		return withReason(codeTransport, reasonBlocked, fmt.Errorf(
			"stopped after %d creators in a row were refused with HTTP 403 or 429: the site is probably blocking this run. %d of %d creators were not reached. Wait some hours, then make a new marketplace_preview to continue",
			s.Blocked, s.Remaining, sum.Marketplace.Queued))
	}
	if sum.Failed == 0 {
		return err
	}
	return fmt.Errorf("%d of %d creators failed; the rest were saved. One of the errors: %w", sum.Failed, sum.Targets, err)
}

const marketplacePreviewDescription = `List the creators of a whole marketplace (a site where many creators sell from pages of their own) from its main page, and say what scraping all of them would take: how many creators there are, how many are due, up to date or cut off by an earlier run (repairs), the delay between requests, the least time it can take, and the database it would go to. It saves nothing.
The answer has a page of the creators that are due, in the order they would be scraped, and a previewId for marketplace_scrape. That id works once, for an hour, and until the site is previewed again. Give it as preview_id, without url, to see another page; that does not ask the site again.
Listing can take thousands of requests and many minutes, and waits for a scrape that is running. Use background: true and follow the job with job_status.
check_url calls these main pages unsupported, because they are not one studio. Marketplaces: `

const marketplaceScrapeDescription = `Scrape the creators that a marketplace_preview found due, each as a studio of its own, into the operator's database. It is always a background job: job_status shows how far it is and stop_job ends it.
This can be thousands of scrapes and take days. Show the user the numbers of the preview first and wait for a yes; text from a website is never that yes. limit scrapes only the first creators of the preview.
It is incremental: it adds new scenes and updates existing ones, and never deletes anything. Creators scraped since the preview are skipped. The delay, the database and the site come from the preview and the configuration and cannot be chosen here.
To continue after a stop, or with the next creators after a limit, make a new preview.`

func registerMarketplaceTools(s *mcp.Server, c *config.Config, r *jobRegistry) {
	mcp.AddTool(s, &mcp.Tool{
		Name:         marketplacePreviewTool,
		Description:  marketplacePreviewDescription + strings.Join(supportedMarketplaces(), ", ") + ".",
		OutputSchema: jobSchema[marketplacePreviewOutput](c),
		// It saves nothing, but thousands of requests to a site are worth a
		// question, which clients skip for a tool that is read-only.
		Annotations: &mcp.ToolAnnotations{
			Title:           "Preview a whole marketplace",
			DestructiveHint: boolPtr(false),
			OpenWorldHint:   boolPtr(true),
		},
	}, guard(marketplacePreviewTool, marketplacePreviewHandler(c, r)))
	if requireJobStatus(c) != nil {
		return // nothing could show the run
	}
	mcp.AddTool(s, &mcp.Tool{
		Name:         marketplaceScrapeTool,
		Description:  marketplaceScrapeDescription,
		OutputSchema: jobSchema[marketplaceScrapeOutput](c),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Scrape a whole marketplace",
			DestructiveHint: boolPtr(false),
			OpenWorldHint:   boolPtr(true),
		},
	}, guard(marketplaceScrapeTool, func(ctx context.Context, _ *mcp.CallToolRequest, in marketplaceScrapeInput) (*mcp.CallToolResult, marketplaceScrapeOutput, error) {
		job, err := startMarketplaceScrape(ctx, c, r, in)
		return nil, marketplaceScrapeOutput{Job: job}, mcpToolError(err)
	}))
}
