package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
}

type scrapeOutput struct {
	Summary scrapeSummaryResult  `json:"summary"`
	Targets []scrapeTargetResult `json:"targets"`
}

// scrapeGate lets one scrape run at a time per server; a channel, not a
// mutex, so a waiting caller can give up when its request is cancelled.
type scrapeGate chan struct{}

func (g scrapeGate) acquire(ctx context.Context) error {
	select {
	case g <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g scrapeGate) release() { <-g }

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

const scrapeDescription = `Scrape studio or store URLs, or every storefront of named creators from creators.d, and save the scenes to the operator's configured output directory (and database, if one is configured).
This is incremental only: it adds new scenes and updates existing ones, and never deletes anything. The first run for a studio fetches its whole catalogue, which can take many minutes; later runs only fetch what is new.
Only one scrape runs at a time per server; a second call waits for the first. Use check_url first to see whether a URL is supported.
Returns a summary and one result per target (status saved, partial, failed, refused, interrupted or skipped, scenesSaved, files written). If the call is cancelled, the running target is saved as far as it got and the call fails with code "interrupted"; the error text still lists the per-target results.`

const maxScrapeWorkers = 16

// clampWorkers keeps 0, which means the scraper default.
func clampWorkers(n int) int { return min(max(n, 0), maxScrapeWorkers) }

func registerScrapeTool(s *mcp.Server, c *config.Config) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "scrape",
		Description: scrapeDescription,
		Annotations: &mcp.ToolAnnotations{
			Title:           "Scrape studios",
			DestructiveHint: boolPtr(false),
			IdempotentHint:  false,
			OpenWorldHint:   boolPtr(true),
		},
	}, guard("scrape", scrapeHandler(c, make(scrapeGate, 1))))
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

func scrapeHandler(c *config.Config, gate scrapeGate) func(context.Context, *mcp.CallToolRequest, scrapeInput) (*mcp.CallToolResult, scrapeOutput, error) {
	return func(ctx context.Context, req *mcp.CallToolRequest, in scrapeInput) (*mcp.CallToolResult, scrapeOutput, error) {
		if err := refuseMarketplaceRoots(in.URLs); err != nil {
			return nil, scrapeOutput{}, mcpToolError(err)
		}
		if err := requireScrapeDestination(c); err != nil {
			return nil, scrapeOutput{}, mcpToolError(err)
		}
		if err := gate.acquire(ctx); err != nil {
			return nil, scrapeOutput{}, mcpToolError(&exitError{code: ExitInterrupted, err: err})
		}
		defer gate.release()

		out := scrapeOutput{Targets: []scrapeTargetResult{}}
		total := 0 // unknown for creators; the SDK omits a zero total
		if len(in.Creators) == 0 {
			total = len(in.URLs)
		}
		progressFailed := false
		token := req.Params.GetProgressToken()
		o := scrapeOpts{
			urls:          in.URLs,
			creators:      in.Creators,
			workers:       clampWorkers(in.Workers),
			siteLanguages: in.SiteLanguages,
			machine:       true,
			stderr:        os.Stderr,
			emit: func(typ string, _ bool, result any, _ *jsonError) {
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
			},
		}
		if in.Language != "" {
			o.contentLanguage = &in.Language
		}
		sum, err := scrapeCore(ctx, c, o)
		out.Summary = sum
		if err != nil {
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

// refuseMarketplaceRoots keeps whole-marketplace runs out of MCP: they need a
// person to read the warning and answer it. It makes no request.
func refuseMarketplaceRoots(urls []string) error {
	for _, u := range urls {
		u = normalizeInputURL(u)
		if _, err := scraper.DirectoryForURL(u); err == nil {
			return withReason(codeUnsupportedURL, "marketplace_root", fmt.Errorf(
				"%s is a whole marketplace, not one studio; the scrape tool does not scrape every creator of a marketplace. Run `fss scrape %s` in a terminal, which shows the size of the run and asks first", u, u))
		}
	}
	return nil
}
