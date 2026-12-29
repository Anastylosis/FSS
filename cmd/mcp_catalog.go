package cmd

import (
	"context"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
)

const (
	catalogGapsTool  = "catalog_gaps"
	catalogDatesTool = "catalog_date_check"
	findStoresTool   = "find_stores"
)

// catalogScopeInput is sceneSourceInput without include_deleted: these tools
// always read removed listings.
type catalogScopeInput struct {
	FromStudio    []string `json:"from_studio,omitempty" jsonschema:"whose catalogue: a studio URL, a studio name or a sub-brand name (any match)"`
	FromPerformer []string `json:"from_performer,omitempty" jsonschema:"whose catalogue: scenes featuring these performers (any match)"`
	FromCreator   []string `json:"from_creator,omitempty" jsonschema:"whose catalogue: all the stores of these creators, as defined in creators.d (any match)"`
	WholeLibrary  bool     `json:"whole_library,omitempty" jsonschema:"read every video of the library, not only those of the chosen performer or studio; slower, and finds videos that lack that name"`
}

type catalogServerInput struct {
	In string `json:"in,omitempty" jsonschema:"which library: stash or cove; may be left out when the config file sets only one"`
}

func (in catalogServerInput) opts(ctx context.Context, req *mcp.CallToolRequest, page pageInput) (catalogOpts, error) {
	limit, err := checkPage(page.Limit, page.Offset)
	return catalogOpts{server: in.In, limit: limit, offset: page.Offset, report: readProgress(ctx, req)}, err
}

type catalogGapsInput struct {
	catalogScopeInput
	catalogServerInput
	Bucket    []string `json:"bucket,omitempty" jsonschema:"list only these: missing, gone, uncertain, local_only or owned; the counts stay complete"`
	NotLinked bool     `json:"not_linked,omitempty" jsonschema:"list only owned works whose videos have no metadata server entry"`
	pageInput
}

type catalogDatesInput struct {
	catalogScopeInput
	catalogServerInput
	Status []string `json:"status,omitempty" jsonschema:"list only these: later or no_date; the counts stay complete"`
	OneDay bool     `json:"one_day,omitempty" jsonschema:"also report a date that is one day late, which time zones can explain"`
	pageInput
}

type findStoresInput struct {
	catalogServerInput
	Performer string `json:"performer,omitempty" jsonschema:"only this performer, however few videos: a name or an alias on the server"`
	MinVideos int    `json:"min_videos,omitempty" jsonschema:"only performers with at least this many videos without metadata (default 10)"`
	pageInput
}

type catalogGapsPage struct {
	catalogGapsResult
	Truncated truncatedLists `json:"truncated,omitempty"`
}

type catalogDatesPage struct {
	catalogDatesResult
	Truncated truncatedLists `json:"truncated,omitempty"`
}

// readProgress sends a notification for each part read, or is nil when the
// client did not ask for progress. Progress only grows, across all lists.
func readProgress(ctx context.Context, req *mcp.CallToolRequest) catalogProgress {
	token := req.Params.GetProgressToken()
	if token == nil {
		return nil
	}
	var noun string
	var base, last int
	failed := false
	return func(now string, done, total int) {
		if failed || ctx.Err() != nil {
			return
		}
		if now != noun || base+done < last {
			noun, base = now, last
		}
		if base+done == last {
			return
		}
		last = base + done
		nctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		failed = req.Session.NotifyProgress(nctx, &mcp.ProgressNotificationParams{
			ProgressToken: token,
			Message:       fmt.Sprintf("read %d of %d %s", done, total, now),
			Progress:      float64(last),
			Total:         float64(max(base+total, last)),
		}) != nil
	}
}

// registerCatalogTools adds the questions of `fss catalog`. They only read.
func registerCatalogTools(s *mcp.Server, c *config.Config, sceneDB string) {
	scoped := func(in catalogScopeInput, o *catalogOpts) error {
		src, err := sceneSourceInput{FromStudio: in.FromStudio, FromPerformer: in.FromPerformer, FromCreator: in.FromCreator}.opts(c, sceneDB)
		o.src, o.whole = src, in.WholeLibrary
		return err
	}
	mcp.AddTool(s, &mcp.Tool{
		Name:        catalogGapsTool,
		Description: "Compare what a studio, performer or creator published with what the Stash or Cove library holds: which works are owned, missing, gone from every store or uncertain, and which videos fit no known listing. Use it for \"what am I missing\" and \"what do I own that has no metadata\". Give from_studio, from_performer or from_creator. It is only as good as the scraped catalogue: read stores and notices first. It only reads.",
		Annotations: readOnlyAnnotations("Find gaps in the library", true),
	}, guard(catalogGapsTool, func(ctx context.Context, req *mcp.CallToolRequest, in catalogGapsInput) (*mcp.CallToolResult, catalogGapsPage, error) {
		o, err := in.opts(ctx, req, in.pageInput)
		if err == nil {
			err = scoped(in.catalogScopeInput, &o)
		}
		if err != nil {
			return nil, catalogGapsPage{}, mcpToolError(err)
		}
		res, err := catalogGapsCore(ctx, c, catalogGapsOpts{catalogOpts: o, buckets: in.Bucket, notLinked: in.NotLinked})
		if err != nil {
			return nil, catalogGapsPage{}, mcpToolError(err)
		}
		out := catalogGapsPage{catalogGapsResult: *res, Truncated: truncatedLists{}}
		out.Stores = capList(out.Truncated, "stores", res.Stores)
		return nil, out, nil
	}))
	mcp.AddTool(s, &mcp.Tool{
		Name:        catalogDatesTool,
		Description: "Find videos of the Stash or Cove library dated later than the earliest date any store gives for the same work, and videos without a date where a store has one, with each store's date as evidence. Use it to check release dates before correcting them. It reports and changes nothing.",
		Annotations: readOnlyAnnotations("Check library dates", true),
	}, guard(catalogDatesTool, func(ctx context.Context, req *mcp.CallToolRequest, in catalogDatesInput) (*mcp.CallToolResult, catalogDatesPage, error) {
		o, err := in.opts(ctx, req, in.pageInput)
		if err == nil {
			err = scoped(in.catalogScopeInput, &o)
		}
		if err != nil {
			return nil, catalogDatesPage{}, mcpToolError(err)
		}
		res, err := catalogDatesCore(ctx, c, catalogDatesOpts{catalogOpts: o, status: in.Status, oneDay: in.OneDay})
		if err != nil {
			return nil, catalogDatesPage{}, mcpToolError(err)
		}
		out := catalogDatesPage{catalogDatesResult: *res, Truncated: truncatedLists{}}
		out.Stores = capList(out.Truncated, "stores", res.Stores)
		return nil, out, nil
	}))
	mcp.AddTool(s, &mcp.Tool{
		Name:        findStoresTool,
		Description: "List store and profile pages the Stash or Cove library itself knows for performers with many videos without metadata, each marked as scraped, supported or unsupported. Use it to decide what to scrape next. It fetches none of the pages.",
		Annotations: readOnlyAnnotations("Find stores to scrape", true),
	}, guard(findStoresTool, func(ctx context.Context, req *mcp.CallToolRequest, in findStoresInput) (*mcp.CallToolResult, catalogStoresResult, error) {
		o, err := in.opts(ctx, req, in.pageInput)
		if err == nil {
			o.src, err = sceneSourceInput{}.opts(c, sceneDB)
		}
		if err != nil {
			return nil, catalogStoresResult{}, mcpToolError(err)
		}
		if in.MinVideos == 0 {
			in.MinVideos = defaultMinVideos
		}
		res, err := catalogStoresCore(ctx, c, catalogStoresOpts{catalogOpts: o, performer: in.Performer, minVideos: in.MinVideos})
		if err != nil {
			return nil, catalogStoresResult{}, mcpToolError(err)
		}
		return nil, *res, nil
	}))
}
