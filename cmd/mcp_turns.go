package cmd

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxPreviewCalls is how many calls that load the whole store run side by side.
const maxPreviewCalls = 2

// heavyPreviews are the tools that load the whole store, and often a whole
// server library, to answer. They write nothing, so they do not stand in the
// queue of the jobs.
var heavyPreviews = map[string]bool{
	"stash_import_preview": true, "cove_import_preview": true, "identify_preview": true,
	"stash_revert_preview": true, "cove_revert_preview": true,
	"stash_unmatched": true, "cove_unmatched": true,
	catalogGapsTool: true, catalogDatesTool: true, findStoresTool: true,
}

// limitPreviews lets maxPreviewCalls of the heavy previews run at a time. The
// others wait, as long as their caller does.
func limitPreviews() mcp.Middleware {
	slots := make(chan struct{}, maxPreviewCalls)
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			call, ok := req.(*mcp.CallToolRequest)
			if !ok || !heavyPreviews[call.Params.Name] || showsKeptPreview(call.Params.Arguments) {
				return next(ctx, method, req)
			}
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				res := &mcp.CallToolResult{}
				res.SetError(mcpToolError(withCode(codeInterrupted, errors.New("stopped while waiting for other previews to finish"))))
				return res, nil
			}
			defer func() { <-slots }()
			return next(ctx, method, req)
		}
	}
}

// showsKeptPreview tells a call for another page of a preview, which loads
// nothing. The tool itself judges arguments that do not parse.
func showsKeptPreview(args json.RawMessage) bool {
	var in struct {
		PreviewID string `json:"preview_id"`
	}
	return json.Unmarshal(args, &in) == nil && in.PreviewID != ""
}
