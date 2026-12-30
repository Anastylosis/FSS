package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/store"
)

// The tools around fss forget. They work on the store that scrape writes to.

type keptForget struct {
	plan *forgetPlan
	res  forgetResult
}

func (k keptForget) ids() []string {
	var out []string
	for _, s := range k.res.Studios {
		if s.Status == forgetWouldRemove || s.Status == forgetWouldClearMark {
			out = append(out, s.URL)
		}
	}
	return out
}

type forgetPreviewInput struct {
	Studios  []string `json:"studios,omitempty" jsonschema:"studio URLs to forget, as list_studios shows them"`
	Creators []string `json:"creators,omitempty" jsonschema:"creator names as defined in creators.d; every storefront of each that is stored would be forgotten"`
	pageInput
	keptPreviewInput
}

type forgetPreviewResult struct {
	PreviewID string         `json:"previewId"`
	Store     forgetStoreRef `json:"store"`
	Totals    forgetTotals   `json:"totals" jsonschema:"what would be removed, over all pages"`
	Studios   []forgetStudio `json:"studios" jsonschema:"one page; only those with status would_remove or would_clear_mark would be changed"`
	pageJSON
}

type listForgottenInput struct {
	Filter string `json:"filter,omitempty" jsonschema:"only studios whose name or URL contains this text (case-insensitive)"`
	pageInput
}

type forgottenStudio struct {
	Trash       string    `json:"trash" jsonschema:"the trash folder that holds the copy, for restore_studio"`
	ForgottenAt time.Time `json:"forgottenAt"`
	URL         string    `json:"url"`
	Name        string    `json:"name,omitempty"`
	Scenes      int       `json:"scenes"`
	Torrents    int       `json:"torrents,omitempty"`
	Origin      string    `json:"origin" jsonschema:"forget for a studio that was forgotten, full_scrape for a copy made before a full scrape dropped some of its scenes"`
	Status      string    `json:"status" jsonschema:"would_restore, or skipped with the reason"`
	Reason      string    `json:"reason,omitempty"`
}

type listForgottenResult struct {
	Store   forgetStoreRef    `json:"store"`
	Studios []forgottenStudio `json:"studios"`
	// Unreadable names trash folders of this store that cannot be used.
	Unreadable []string `json:"unreadable,omitempty" jsonschema:"trash folders that could not be read, with the reason"`
	pageJSON
}

type restoreInput struct {
	Trash      string   `json:"trash" jsonschema:"the trash folder, as list_forgotten names it"`
	Studios    []string `json:"studios,omitempty" jsonschema:"restore only the studios with these URLs; without it everything in the folder"`
	Background bool     `json:"background,omitempty" jsonschema:"answer at once with a job and work in the background; follow it with job_status, end it with stop_job"`
}

const maxForgetStudios = 500

func (t *changeTools) registerForget(s *mcp.Server) {
	then := untrustedNote
	if offersChange(t.c, forgetTool) {
		then = previewThenApply(forgetTool, "removes them")
	}
	mcp.AddTool(s, &mcp.Tool{
		Name:        forgetPreviewTool,
		Description: "Show what forgetting studios would remove from the store that scrape writes to: their scenes, price history and run history. Name studios by URL or creators by name; there is no way to name them all. It removes nothing." + then,
		Annotations: readOnlyAnnotations("Preview forgetting studios", false),
	}, guard(forgetPreviewTool, func(ctx context.Context, req *mcp.CallToolRequest, in forgetPreviewInput) (*mcp.CallToolResult, forgetPreviewResult, error) {
		out, err := t.previewForget(ctx, req, in)
		return nil, out, mcpToolError(err)
	}))
	if offersChange(t.c, forgetTool) {
		mcp.AddTool(s, &mcp.Tool{
			Name: forgetTool,
			Description: "Remove the studios that a preview from forget_preview lists from the store. " + askFirstNote +
				" Each is first copied to a trash folder, from which restore_studio brings it back until a later fss forget on the command line clears trash older than 30 days. A studio that was scraped or changed since the preview is skipped and listed as changed. Exported files are left alone. The ids for only are the URLs in the preview." + runNote + untrustedNote,
			Annotations: changeAnnotations("Forget studios", true, false),
		}, guard(forgetTool, func(ctx context.Context, req *mcp.CallToolRequest, in changeInput) (*mcp.CallToolResult, changeOutput, error) {
			return actOn(ctx, t, req, forgetTool, forgetPreviewTool, in, keptForget.ids, t.forget)
		}))
	}
	mcp.AddTool(s, &mcp.Tool{
		Name:        listForgottenTool,
		Description: "List the forgotten studios whose copy is still in the trash of this store, the latest first, and whether each can be restored. Copies that full scrapes made before they dropped scenes are listed too, with origin full_scrape. It only reads." + untrustedNote,
		Annotations: readOnlyAnnotations("List forgotten studios", false),
	}, guard(listForgottenTool, func(ctx context.Context, _ *mcp.CallToolRequest, in listForgottenInput) (*mcp.CallToolResult, listForgottenResult, error) {
		out, err := t.listForgotten(ctx, in)
		return nil, out, mcpToolError(err)
	}))
	if offersChange(t.c, restoreTool) {
		mcp.AddTool(s, &mcp.Tool{
			Name: restoreTool,
			Description: "Bring forgotten studios back from a trash folder that list_forgotten names. It only adds: a studio that is in the store now is skipped and never replaced. The copy stays in the trash. Only call this when the user has asked for it." +
				runNote + untrustedNote,
			Annotations: changeAnnotations("Restore forgotten studios", false, false),
		}, guard(restoreTool, t.restore))
	}
}

func (t *changeTools) requireForgetStore() error {
	if mcpDBPath(t.c) != "" || filepath.IsAbs(t.c.OutDir) {
		return nil
	}
	return withCode(codeInvalidArgs, errors.New("this needs an absolute out_dir or a configured db: in the fss config, which is where scrape stores studios"))
}

// forgetToolError says in the tool's words what fss forget says in its own.
func forgetToolError(err error) error {
	if schemaIsOlder(err) {
		return withCode(codeError, errors.New("the database was last used by an older fss, and a preview does not change it: run `fss list-studios` once in a terminal, which upgrades it, and try again"))
	}
	return codedForget(err)
}

func (t *changeTools) previewForget(ctx context.Context, req *mcp.CallToolRequest, in forgetPreviewInput) (forgetPreviewResult, error) {
	show := func(id string, k keptForget, limit int) forgetPreviewResult {
		out := forgetPreviewResult{PreviewID: id, Store: k.res.Store, Totals: k.res.Totals}
		out.Studios, out.pageJSON = pageEntries(k.res.Studios, nil, nil, in.Offset, limit)
		return out
	}
	if in.PreviewID != "" {
		k, limit, err := morePages(t, req, forgetPreviewTool, in.PreviewID, in.pageInput, nil, func(keptForget) []string { return nil })
		if err != nil {
			return forgetPreviewResult{}, err
		}
		return show(in.PreviewID, k, limit), nil
	}
	limit, err := checkPage(in.Limit, in.Offset)
	if err != nil {
		return forgetPreviewResult{}, err
	}
	if n := len(in.Studios) + len(in.Creators); n == 0 || n > maxForgetStudios {
		return forgetPreviewResult{}, withCode(codeInvalidArgs, fmt.Errorf("name 1 to %d studios by URL or creators by name", maxForgetStudios))
	}
	if err := t.requireForgetStore(); err != nil {
		return forgetPreviewResult{}, err
	}
	res, err := forgetCore(ctx, t.c, forgetOpts{urls: in.Studios, creators: in.Creators, makePlan: true})
	if err != nil {
		return forgetPreviewResult{}, forgetToolError(err)
	}
	k := keptForget{res.madePlan, res}
	return show(t.previews().add(forgetPreviewTool, k), k, limit), nil
}

func (t *changeTools) forget(ctx context.Context, d *changeJob, k keptForget, only []string) error {
	keys := make([]store.StudioKey, len(only))
	for i, u := range only {
		keys[i] = store.KeyFor(u)
	}
	res, err := forgetCore(ctx, t.c, forgetOpts{apply: true, planned: k.plan, keys: keys})
	touched := slices.ContainsFunc(res.Studios, func(s forgetStudio) bool {
		return s.Status == forgetRemoved || s.Status == forgetPartlyRemoved || s.Status == forgetMarkCleared
	})
	if err != nil && !touched {
		return errNothingDone{codedForget(err)}
	}
	for _, s := range res.Studios {
		if s.Status == forgetWouldRemove || s.Status == forgetWouldClearMark { // the run ended before it
			s.Status = forgetNotRemoved
		}
		d.add(changeEntry{ID: s.URL, Name: s.Name, Status: s.Status, Reason: s.Error, Scenes: s.Scenes})
	}
	if res.Trash != "" {
		d.end(func(r *changeJobResult) { r.Trash = filepath.Base(res.Trash) })
	}
	return codedForget(err)
}

func (t *changeTools) listForgotten(ctx context.Context, in listForgottenInput) (listForgottenResult, error) {
	out := listForgottenResult{Studios: []forgottenStudio{}}
	limit, err := checkPage(in.Limit, in.Offset)
	if err != nil {
		return out, err
	}
	if err := t.requireForgetStore(); err != nil {
		return out, err
	}
	if out.Store, err = currentStoreRef(t.c, forgetOpts{}); err != nil {
		return out, err
	}
	var all []forgottenStudio
	filter := strings.ToLower(in.Filter)
	for _, f := range listTrash(forgetTrashRoot()) {
		if ctx.Err() != nil {
			return out, interruptedOr(ctx, nil)
		}
		if !f.Complete || !sameStore(f.Store, out.Store) {
			continue
		}
		res, err := restoreCore(ctx, t.c, forgetOpts{restoreName: f.Name})
		if schemaIsOlder(err) {
			return out, forgetToolError(err)
		}
		if err != nil {
			out.Unreadable = append(out.Unreadable, fmt.Sprintf("%s: %v", f.Name, err))
			continue
		}
		counts := map[string]trashStudio{}
		if man, err := readManifest(f.Path); err == nil {
			for _, e := range man.Studios {
				counts[e.URL] = e
			}
		}
		for _, r := range res.Restore.Studios {
			if strings.Contains(strings.ToLower(r.URL), filter) || strings.Contains(strings.ToLower(r.Name), filter) {
				all = append(all, forgottenStudio{
					Trash: f.Name, Origin: cmp.Or(f.Reason, "forget"), ForgottenAt: f.CreatedAt, URL: r.URL, Name: r.Name, Status: r.Status, Reason: r.Reason,
					Scenes: counts[r.URL].Scenes, Torrents: counts[r.URL].TorrentCount,
				})
			}
		}
	}
	out.Studios, out.pageJSON = pageEntries(all, nil, nil, in.Offset, limit)
	return out, nil
}

func (t *changeTools) restore(ctx context.Context, req *mcp.CallToolRequest, in restoreInput) (*mcp.CallToolResult, changeOutput, error) {
	fail := func(err error) (*mcp.CallToolResult, changeOutput, error) {
		return nil, changeOutput{}, mcpToolError(err)
	}
	if in.Trash == "" || in.Studios != nil && len(in.Studios) == 0 {
		return fail(withCode(codeInvalidArgs, errors.New("name the trash folder, and at least one studio if you name any: list_forgotten shows them")))
	}
	if err := t.requireForgetStore(); err != nil {
		return fail(err)
	}
	o := forgetOpts{restoreName: in.Trash, restoreOnly: in.Studios}
	dry, err := restoreCore(ctx, t.c, o)
	if err != nil {
		return fail(forgetToolError(err))
	}
	o.apply = true
	return t.run(ctx, req, change{
		tool: restoreTool, background: in.Background, total: len(dry.Restore.Studios),
		work: func(ctx context.Context, d *changeJob) error {
			res, err := restoreCore(ctx, t.c, o)
			d.end(func(r *changeJobResult) { r.Trash = in.Trash })
			for _, s := range res.Restore.Studios {
				if s.Status == forgetWouldRestore { // the run ended before it
					s.Status = forgetFailed
				}
				e := changeEntry{ID: s.URL, Name: s.Name, Status: s.Status, Reason: s.Reason + s.Error, Scenes: s.Scenes}
				if s.Warning != "" {
					e.Problems = []string{s.Warning}
				}
				d.add(e)
			}
			return codedForget(err)
		},
	})
}
