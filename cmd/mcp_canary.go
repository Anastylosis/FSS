package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
)

const (
	testScraperTool          = "test_scraper"
	testScraperDefaultScenes = 20 // as fss check --canary
	testScraperMaxScenes     = 50
)

type testScraperInput struct {
	URL    string `json:"url" jsonschema:"the studio, store or creator page URL to test, as given to scrape"`
	Scenes int    `json:"scenes,omitempty" jsonschema:"stop after this many scenes, 1 to 50 (default 20)"`
}

const testScraperDescription = `Run the real scraper for a URL until it has a few scenes, and report how many of them have each field filled and which fetches failed. Nothing is saved.
Use it when a scrape failed or returned odd data, to see whether the site changed: an error with code "parse", or a fill rate of 0 for a field the site shows, points at a scraper that no longer fits the site; "transport" means pages could not be fetched. To see whether a URL is supported at all, use check_url, which makes no request.
It makes real requests at the configured pace, so it can take a minute or more. Only one test runs at a time per server.`

// testScraperError is a tool error that keeps what the failed test measured.
type testScraperError struct {
	*toolError
	canary *canaryResult
}

func (e *testScraperError) Error() string {
	b, err := json.Marshal(struct {
		*jsonError
		Canary *canaryResult `json:"canary"`
	}{e.je, e.canary})
	if err != nil {
		return e.toolError.Error()
	}
	return string(b)
}

func registerTestScraperTool(s *mcp.Server, c *config.Config) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        testScraperTool,
		Description: testScraperDescription,
		// Not read-only, for the reason detect_platform is not: it fetches
		// from a URL the client chose.
		Annotations: &mcp.ToolAnnotations{
			Title:           "Test a scraper",
			DestructiveHint: boolPtr(false),
			OpenWorldHint:   boolPtr(true),
		},
	}, guard(testScraperTool, testScraperHandler(c, &writeGate{})))
}

func testScraperHandler(c *config.Config, gate *writeGate) func(context.Context, *mcp.CallToolRequest, testScraperInput) (*mcp.CallToolResult, checkResult, error) {
	return func(ctx context.Context, req *mcp.CallToolRequest, in testScraperInput) (*mcp.CallToolResult, checkResult, error) {
		if in.Scenes == 0 {
			in.Scenes = testScraperDefaultScenes
		}
		if in.Scenes < 0 || in.Scenes > testScraperMaxScenes {
			return nil, checkResult{}, mcpToolError(withCode(codeInvalidArgs, fmt.Errorf("scenes must be between 1 and %d, got %d", testScraperMaxScenes, in.Scenes)))
		}
		if refuseMarketplaceRoots(c, []string{in.URL}) != nil {
			hint := ""
			if offersMarketplace(c) {
				hint = "; marketplace_preview lists them"
			}
			return nil, checkResult{}, mcpToolError(withReason(codeUnsupportedURL, "marketplace_root", fmt.Errorf(
				"%s is a whole marketplace, not one studio: give the page of one creator on it%s", normalizeInputURL(in.URL), hint)))
		}
		turn := gate.join()
		defer turn.leave()
		if err := turn.wait(ctx); err != nil {
			return nil, checkResult{}, mcpToolError(&exitError{code: ExitInterrupted, err: err})
		}

		res, err := canaryCore(ctx, c, canaryOpts{url: in.URL, scenes: in.Scenes, onScene: sceneProgress(ctx, req, in.Scenes)})
		if err != nil {
			var te *toolError
			errors.As(mcpToolError(err), &te)
			if res.Canary != nil {
				return nil, checkResult{}, &testScraperError{toolError: te, canary: res.Canary}
			}
			return nil, checkResult{}, te
		}
		return nil, res, nil
	}
}

// sceneProgress sends one progress notification per scene, or is nil when the
// client did not ask for progress.
func sceneProgress(ctx context.Context, req *mcp.CallToolRequest, total int) func(int) {
	token := req.Params.GetProgressToken()
	if token == nil {
		return nil
	}
	failed := false
	return func(n int) {
		if failed || ctx.Err() != nil {
			return
		}
		nctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		failed = req.Session.NotifyProgress(nctx, &mcp.ProgressNotificationParams{
			ProgressToken: token,
			Message:       fmt.Sprintf("%d of %d scenes", n, total),
			Progress:      float64(n),
			Total:         float64(total),
		}) != nil
	}
}
