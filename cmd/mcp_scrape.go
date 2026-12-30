package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/scraper"
)

type scrapeInput struct {
	URLs          []string `json:"urls,omitempty" jsonschema:"studio, store or creator page URLs to scrape"`
	Creators      []string `json:"creators,omitempty" jsonschema:"creator names as defined in creators.d; every storefront of each is scraped"`
	Workers       int      `json:"workers,omitempty" jsonschema:"scenes fetched in parallel per studio (default: the configured value)"`
	Language      string   `json:"content_language,omitempty" jsonschema:"language to scrape content in, for sites that offer several (default: the configured value)"`
	SiteLanguages []string `json:"site_languages,omitempty" jsonschema:"per-scraper content language as SITE_ID=LANG, overriding content_language"`
	Background    bool     `json:"background,omitempty" jsonschema:"answer at once with a job and scrape in the background; follow it with job_status, end it with stop_job"`

	mode string // set by fullScrapeInput; "" is incremental
}

// scrapeOutput holds the summary and targets of an ordinary call, or the job of
// a background one.
type scrapeOutput struct {
	Summary *scrapeSummaryResult `json:"summary,omitempty"`
	Targets []scrapeTargetResult `json:"targets,omitzero"`
	Job     *jobStatus           `json:"job,omitempty"`
}

// scrapeToolError is a tool error that also carries what was done before the
// failure: the SDK drops the result when a handler returns an error, so the
// per-target results travel in the error text.
type scrapeToolError struct {
	*toolError
	out scrapeOutput
}

func (e *scrapeToolError) Error() string {
	b, err := json.Marshal(struct {
		*jsonError
		scrapeOutput
	}{e.je, e.out})
	if err != nil {
		return e.toolError.Error()
	}
	return string(b)
}

const (
	scrapeIntro = `Scrape studio or store URLs, or every storefront of named creators from creators.d, and save the scenes to the operator's configured output directory (and database, if one is configured).
`
	scrapeIncrementalOnly = `This is incremental only: it adds new scenes and updates existing ones, and never deletes anything.`
	scrapeUsage           = ` The first run for a studio fetches its whole catalogue, which can take many minutes; later runs only fetch what is new.
Use background: true for a first run, for several studios, or whenever the client may give up on a long call: the call then answers at once with a job, job_status shows how it goes and stop_job ends it. Background jobs end when the client closes the server.
Only one scrape runs at a time per server; a second one waits for the first, in the background or not. Use check_url first to see whether a URL is supported.
Without background it returns a summary and one result per target (status saved, partial, failed, refused, interrupted or skipped, scenesSaved, files written). If the call is cancelled, the running target is saved as far as it got and the call fails with code "interrupted"; the error text still lists the per-target results.`
)

const maxScrapeWorkers = 16

// clampWorkers keeps 0, which means the scraper default.
func clampWorkers(n int) int { return min(max(n, 0), maxScrapeWorkers) }

func registerScrapeTool(s *mcp.Server, c *config.Config, jobs *jobRegistry) {
	full := c.MCP.Allows(config.MCPAllowFullScrape)
	t := &mcp.Tool{
		Name:         "scrape",
		Description:  scrapeIntro + scrapeIncrementalOnly + scrapeUsage,
		OutputSchema: jobSchema[scrapeOutput](c),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Scrape studios",
			DestructiveHint: boolPtr(full),
			IdempotentHint:  false,
			OpenWorldHint:   boolPtr(true),
		},
	}
	h := scrapeHandler(c, jobs)
	if full {
		t.Description = scrapeIntro + scrapeModes + scrapeUsage
		mcp.AddTool(s, t, guard("scrape", withScrapeMode(h)))
	} else {
		mcp.AddTool(s, t, guard("scrape", h))
	}
	registerJobTools(s, c, jobs)
}

// requireScrapeDestination refuses a scrape that would write relative to
// wherever the client launched the server: with no database, out_dir must be
// an absolute path.
func requireScrapeDestination(c *config.Config) error {
	if mcpDBPath(c) != "" || filepath.IsAbs(c.OutDir) {
		return nil
	}
	return withCode(codeInvalidArgs, errors.New("scrape needs an absolute out_dir or a configured db: in the fss config; a relative out_dir would write wherever the client started the server"))
}

func scrapeToolOpts(in scrapeInput) scrapeOpts {
	o := scrapeOpts{
		urls:          in.URLs,
		creators:      in.Creators,
		workers:       clampWorkers(in.Workers),
		siteLanguages: in.SiteLanguages,
		full:          in.mode == modeFull,
		refresh:       in.mode == modeRefresh,
		trashDropped:  in.mode == modeFull,
		machine:       true,
		stderr:        os.Stderr,
	}
	if in.Language != "" {
		o.contentLanguage = &in.Language
	}
	return o
}

func scrapeHandler(c *config.Config, jobs *jobRegistry) func(context.Context, *mcp.CallToolRequest, scrapeInput) (*mcp.CallToolResult, scrapeOutput, error) {
	return func(ctx context.Context, req *mcp.CallToolRequest, in scrapeInput) (*mcp.CallToolResult, scrapeOutput, error) {
		if err := refuseMarketplaceRoots(c, in.URLs); err != nil {
			return nil, scrapeOutput{}, mcpToolError(err)
		}
		if err := requireScrapeDestination(c); err != nil {
			return nil, scrapeOutput{}, mcpToolError(err)
		}
		if in.Background {
			if err := requireJobStatus(c); err != nil {
				return nil, scrapeOutput{}, mcpToolError(err)
			}
			job, err := startScrapeJob(ctx, c, jobs, in)
			if err != nil {
				return nil, scrapeOutput{}, mcpToolError(err)
			}
			return nil, scrapeOutput{Job: job}, nil
		}
		turn := jobs.gate.join()
		defer turn.leave()
		if err := turn.wait(ctx); err != nil {
			return nil, scrapeOutput{}, mcpToolError(&exitError{code: ExitInterrupted, err: err})
		}

		out := scrapeOutput{Targets: []scrapeTargetResult{}}
		total := 0 // unknown for creators; the SDK omits a zero total
		if len(in.Creators) == 0 {
			total = len(in.URLs)
		}
		progressFailed := false
		token := req.Params.GetProgressToken()
		o := scrapeToolOpts(in)
		o.emit = func(typ string, _ bool, result any, _ *jsonError) {
			if typ != lineTarget {
				return
			}
			r, ok := result.(scrapeTargetResult)
			if !ok {
				return
			}
			out.Targets = append(out.Targets, r)
			if token == nil || progressFailed || ctx.Err() != nil {
				return
			}
			nctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if err := req.Session.NotifyProgress(nctx, &mcp.ProgressNotificationParams{
				ProgressToken: token,
				Message:       fmt.Sprintf("%s %s (%d scenes saved)", r.URL, r.Status, r.ScenesSaved),
				Progress:      float64(len(out.Targets)),
				Total:         float64(total),
			}); err != nil {
				progressFailed = true
			}
		}
		sum, err := scrapeCore(ctx, c, o)
		out.Summary = &sum
		if err = explainRefusal(in.mode, sum, err); err != nil {
			var te *toolError
			errors.As(mcpToolError(err), &te)
			if len(out.Targets) > 0 {
				return nil, scrapeOutput{}, &scrapeToolError{toolError: te, out: out}
			}
			return nil, scrapeOutput{}, te
		}
		return nil, out, nil
	}
}

func requireJobStatus(c *config.Config) error {
	if slices.Contains(c.MCP.DisabledTools, jobStatusTool) {
		return withCode(codeInvalidArgs, errors.New("background needs the job_status tool, which mcp.disabled_tools switches off"))
	}
	return nil
}

// refuseMarketplaceRoots keeps whole-marketplace runs out of the tools that
// take one studio: they need a person to see the size of the run and agree to
// it. It makes no request.
func refuseMarketplaceRoots(c *config.Config, urls []string) error {
	for _, u := range urls {
		u = normalizeInputURL(u)
		if _, err := scraper.DirectoryForURL(u); err == nil {
			if offersMarketplace(c) {
				return withReason(codeUnsupportedURL, "marketplace_root", fmt.Errorf(
					"%s is a whole marketplace, not one studio. Use marketplace_preview, which shows the size of the run, and then marketplace_scrape if the user agrees", u))
			}
			return withReason(codeUnsupportedURL, "marketplace_root", fmt.Errorf(
				"%s is a whole marketplace, not one studio; the scrape tool does not scrape every creator of a marketplace. Run `fss scrape %s` in a terminal, which shows the size of the run and asks first", u, u))
		}
	}
	return nil
}
