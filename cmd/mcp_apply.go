package cmd

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/identify"
	"github.com/Anastylosis/FSS/internal/httpx"
)

// The apply tools, and the previews as they are when the server has one: they
// keep the plan of their dry run, with everything it lists.

type (
	keptStashImport struct {
		plan     *importPlanFile
		res      *importResultJSON
		statuses []string
	}
	keptCoveImport struct {
		plan     *importPlanFile
		res      *coveImportResultJSON
		statuses []string
	}
	keptIdentify struct {
		plan    *identifyPlanFile
		res     *identifyResultJSON
		library string
		dir     string
	}
)

// importChoices are those that make an import do more than the default.
type importChoices struct {
	Cover          bool  `json:"cover,omitempty" jsonschema:"also set the cover image from the scene's thumbnail; a cover cannot be undone"`
	ResolutionTags *bool `json:"resolution_tags,omitempty" jsonschema:"also add a tag for the resolution, such as 4K Available (default: the configured value)"`
	Organized      bool  `json:"organized,omitempty" jsonschema:"also mark what is changed as organized"`
}

func (in importChoices) set(o *stashImportOpts) {
	o.cover, o.resolutionTags, o.organized = in.Cover, in.ResolutionTags, in.Organized
}

type stashImportChoices struct {
	importChoices
	Linked bool `json:"include_stashbox,omitempty" jsonschema:"also import into scenes that are already linked to a metadata server such as StashDB"`
}

type coveImportChoices struct {
	importChoices
	Linked bool `json:"include_remote,omitempty" jsonschema:"also import into videos that are already linked to a metadata server such as StashDB"`
}

type identifyChoices struct {
	Force  bool `json:"force,omitempty" jsonschema:"also replace .nfo files that exist, and with poster also posters; what they held is not kept"`
	Poster bool `json:"poster,omitempty" jsonschema:"also download each scene's thumbnail as a poster beside the video, when the preview is applied"`
}

// The inputs of the previews that are kept, with the torrent arguments and
// without them.
type (
	stashKeptInput struct {
		stashPreviewInput
		stashImportChoices
		keptPreviewInput
	}
	stashKeptTorrentInput struct {
		stashKeptInput
		importTorrentInput
	}
	coveKeptInput struct {
		covePreviewInput
		coveImportChoices
		keptPreviewInput
	}
	coveKeptTorrentInput struct {
		coveKeptInput
		importTorrentInput
	}
	identifyKeptInput struct {
		identifyPreviewInput
		identifyChoices
		keptPreviewInput
	}
	identifyKeptTorrentInput struct {
		identifyKeptInput
		identifyTorrentInput
	}
)

type (
	stashKeptResult struct {
		PreviewID string `json:"previewId"`
		stashPreviewResult
		Full []fullChange `json:"full"`
	}
	coveKeptResult struct {
		PreviewID string `json:"previewId"`
		covePreviewResult
		Full []fullChange `json:"full"`
	}
	identifyKeptResult struct {
		PreviewID string `json:"previewId"`
		identifyPreviewResult
		Full []fullFile `json:"full"`
		// ReplacesNFO counts those of the whole preview.
		ReplacesNFO int `json:"replacesNfo" jsonschema:"how many existing .nfo files the whole preview would replace"`
	}
)

func newIdentifyKept(id string, k keptIdentify, page identifyPreviewResult) identifyKeptResult {
	out := identifyKeptResult{PreviewID: id, identifyPreviewResult: page, Full: k.plan.full(page.Files)}
	for _, e := range k.plan.Entries {
		if e.NFO != nil {
			out.ReplacesNFO++
		}
	}
	return out
}

func previewThenApply(tool, act string) string {
	return " The result has a previewId. Show the user what would change, and only when they clearly agree pass the id to " + tool + ", which " + act +
		"." + undecidedNote + " For another page or other statuses, call this again with preview_id instead of the first arguments: that shows the same preview, and is quick." + fullNote + untrustedNote
}

func (t *changeTools) registerStashImport(s *mcp.Server) {
	torrents, note := offersTorrents(t.c, t.sceneDB), ""
	if torrents {
		note = importTorrentsNote + torrentFoldersNote(t.c)
	}
	const preview = "stash_import_preview"
	addPreviewToolFor(s, &mcp.Tool{
		Name: preview,
		Description: "Dry-run matching scraped scenes to files in a Stash server and show what an import would change. It only reads from Stash and writes nothing." +
			previewThenApply(stashApplyTool, "makes those changes") + note,
		Annotations: readOnlyAnnotations("Preview Stash import", true),
	}, torrents, func(in stashKeptInput) stashKeptTorrentInput {
		return stashKeptTorrentInput{stashKeptInput: in}
	}, func(ctx context.Context, req *mcp.CallToolRequest, in stashKeptTorrentInput) (stashKeptResult, error) {
		show := func(id string, k keptStashImport, limit int) stashKeptResult {
			page := newStashPreview(k.res, in.Status, in.Offset, limit)
			ids := make([]string, len(page.Scenes))
			for i, s := range page.Scenes {
				ids[i] = s.StashSceneID
			}
			return stashKeptResult{id, page, k.plan.full(ids)}
		}
		if in.PreviewID != "" {
			k, limit, err := morePages(t, req, preview, in.PreviewID, in.pageInput, in.Status, func(k keptStashImport) []string { return k.statuses })
			if err != nil {
				return stashKeptResult{}, err
			}
			return show(in.PreviewID, k, limit), nil
		}
		o, limit, err := t.keptImportOpts(in.stashPreviewInput, in.importTorrentInput, in.importChoices, in.Linked)
		if err != nil {
			return stashKeptResult{}, err
		}
		res, err := stashImportCore(ctx, t.c, o)
		if err == nil {
			err = interruptedOr(ctx, nil)
		}
		if err == nil {
			err = checkPlan(res.madePlan, "stash import")
		}
		if err != nil {
			return stashKeptResult{}, err
		}
		k := keptStashImport{res.madePlan, res, statusesOf(o)}
		return show(t.previews().add(preview, k), k, limit), nil
	})
	mcp.AddTool(s, &mcp.Tool{
		Name:        stashApplyTool,
		Description: applyImportDescription("stash_import_preview", "Stash", stashRevertPreviewTool) + untrustedNote,
		Annotations: changeAnnotations("Import into Stash", true, true),
	}, guard(stashApplyTool, func(ctx context.Context, req *mcp.CallToolRequest, in changeInput) (*mcp.CallToolResult, changeOutput, error) {
		return actOn(ctx, t, req, stashApplyTool, preview, in,
			func(k keptStashImport) []string { return importPlanIDs(k.plan) },
			func(ctx context.Context, d *changeJob, k keptStashImport, _ []string) error {
				res, err := stashImportCore(ctx, t.c, applyOpts(d, k.plan, in.Only))
				return d.endImport(res, err)
			})
	}))
}

func (t *changeTools) registerCoveImport(s *mcp.Server) {
	torrents, note := offersTorrents(t.c, t.sceneDB), ""
	if torrents {
		note = importTorrentsNote + torrentFoldersNote(t.c)
	}
	const preview = "cove_import_preview"
	addPreviewToolFor(s, &mcp.Tool{
		Name: preview,
		Description: "Dry-run matching scraped scenes to files in a Cove server and show what an import would change. It only reads from Cove and writes nothing." +
			previewThenApply(coveApplyTool, "makes those changes") + note,
		Annotations: readOnlyAnnotations("Preview Cove import", true),
	}, torrents, func(in coveKeptInput) coveKeptTorrentInput {
		return coveKeptTorrentInput{coveKeptInput: in}
	}, func(ctx context.Context, req *mcp.CallToolRequest, in coveKeptTorrentInput) (coveKeptResult, error) {
		show := func(id string, k keptCoveImport, limit int) coveKeptResult {
			page := newCovePreview(k.res, in.Status, in.Offset, limit)
			ids := make([]string, len(page.Scenes))
			for i, s := range page.Scenes {
				ids[i] = s.CoveVideoID
			}
			return coveKeptResult{id, page, k.plan.full(ids)}
		}
		if in.PreviewID != "" {
			k, limit, err := morePages(t, req, preview, in.PreviewID, in.pageInput, in.Status, func(k keptCoveImport) []string { return k.statuses })
			if err != nil {
				return coveKeptResult{}, err
			}
			return show(in.PreviewID, k, limit), nil
		}
		o, limit, err := t.keptImportOpts(stashPreviewInput(in.covePreviewInput), in.importTorrentInput, in.importChoices, in.Linked)
		if err != nil {
			return coveKeptResult{}, err
		}
		res, err := coveImportCore(ctx, t.c, coveImportOpts{imp: o})
		if err == nil {
			err = interruptedOr(ctx, nil)
		}
		if err == nil {
			err = checkPlan(res.madePlan, "cove import")
		}
		if err != nil {
			return coveKeptResult{}, err
		}
		k := keptCoveImport{res.madePlan, res, statusesOf(o)}
		return show(t.previews().add(preview, k), k, limit), nil
	})
	mcp.AddTool(s, &mcp.Tool{
		Name:        coveApplyTool,
		Description: applyImportDescription("cove_import_preview", "Cove", coveRevertPreviewTool) + untrustedNote,
		Annotations: changeAnnotations("Import into Cove", true, true),
	}, guard(coveApplyTool, func(ctx context.Context, req *mcp.CallToolRequest, in changeInput) (*mcp.CallToolResult, changeOutput, error) {
		return actOn(ctx, t, req, coveApplyTool, preview, in,
			func(k keptCoveImport) []string { return importPlanIDs(k.plan) },
			func(ctx context.Context, d *changeJob, k keptCoveImport, _ []string) error {
				res, err := coveImportCore(ctx, t.c, coveImportOpts{imp: applyOpts(d, k.plan, in.Only)})
				if res == nil {
					return d.endImport(nil, err)
				}
				return d.endImport(&importResultJSON{ChangelogPath: res.ChangelogPath}, err)
			})
	}))
}

func applyImportDescription(preview, server, revert string) string {
	return "Make the changes that a preview from " + preview + " lists in the configured " + server + " server. " + askFirstNote +
		" A scene that has changed on the server since the preview is skipped and listed as changed. What was imported can be looked up and undone with " + revert + "." + runNote
}

// morePages is a preview call with preview_id.
func morePages[T any](t *changeTools, req *mcp.CallToolRequest, tool, id string, page pageInput, status []string, valid func(T) []string) (T, int, error) {
	var zero T
	if err := checkMorePages(req); err != nil {
		return zero, 0, err
	}
	k, err := lookPreview[T](t.previews(), tool, id)
	if err != nil {
		return zero, 0, err
	}
	limit, err := checkPreview(page, status, valid(k))
	if err != nil {
		return zero, 0, err
	}
	return k, limit, nil
}

// actOn checks a call of a tool that takes changeInput and runs work on the
// preview it names. The preview is taken as soon as the call is accepted, so a
// second call finds none, and given back if nothing came of it.
func actOn[T any](ctx context.Context, t *changeTools, req *mcp.CallToolRequest, tool, preview string, in changeInput,
	entries func(T) []string, work func(ctx context.Context, d *changeJob, kept T, only []string) error,
) (*mcp.CallToolResult, changeOutput, error) {
	fail := func(err error) (*mcp.CallToolResult, changeOutput, error) {
		return nil, changeOutput{}, mcpToolError(err)
	}
	seen, err := lookPreview[T](t.previews(), preview, in.PreviewID)
	if err != nil {
		return fail(err)
	}
	only, err := pickOnly(in.Only, entries(seen))
	if err != nil {
		return fail(err)
	}
	kept, back, err := claimPreview[T](t.previews(), preview, in.PreviewID)
	if err != nil {
		return fail(err)
	}
	return t.run(ctx, req, change{
		tool: tool, background: in.Background, previewID: in.PreviewID, total: len(only), back: back,
		work: func(ctx context.Context, d *changeJob) error { return work(ctx, d, kept, only) },
	})
}

func (t *changeTools) keptImportOpts(in stashPreviewInput, tor importTorrentInput, choices importChoices, linked bool) (stashImportOpts, int, error) {
	o, limit, err := importPreviewOpts(t.c, t.sceneDB, in, tor)
	if err == nil {
		err = requireStableOutDir(t.c)
	}
	choices.set(&o)
	o.includeStashbox, o.makePlan = linked, true
	return o, limit, err
}

func statusesOf(o stashImportOpts) []string {
	if o.torrents.used() {
		return importTorrentStatuses
	}
	return importPreviewStatuses
}

func importPlanIDs(p *importPlanFile) []string {
	out := make([]string, len(p.Entries))
	for i, e := range p.Entries {
		out[i] = e.ID
	}
	return out
}

func applyOpts(d *changeJob, plan *importPlanFile, only []string) stashImportOpts {
	return stashImportOpts{apply: true, planned: plan, only: only, quiet: true, onScene: d.addScene}
}

func (d *changeJob) addScene(r importSceneJSON, failures []importFailure) {
	e := changeEntry{ID: r.StashSceneID, Name: r.Filename, Status: r.Status, Reason: r.Reason}
	if r.Status == "updated" || r.Status == "partial" {
		e.Fields = slices.Sorted(maps.Keys(r.Changes))
	}
	for _, f := range failures {
		what := f.Op
		if f.Name != "" && f.Op != "cover" { // that is a link
			what = fmt.Sprintf("%s %q", f.Op, f.Name)
		}
		e.Problems = append(e.Problems, what+": "+httpx.RedactError(f.Err).Error())
	}
	d.add(e)
}

// endImport ends the result of an import. Without one, nothing was changed.
func (d *changeJob) endImport(res *importResultJSON, err error) error {
	if res != nil {
		d.end(func(r *changeJobResult) { r.ChangelogPath = res.ChangelogPath })
	}
	return nothingDone(res == nil, err)
}

func (t *changeTools) registerIdentify(s *mcp.Server) {
	torrents, note := offersTorrents(t.c, t.sceneDB), ""
	if torrents {
		note = " With torrents, the metadata comes from .torrent files instead of scraped scenes, or together with them." + torrentFoldersNote(t.c)
	}
	addPreviewToolFor(s, &mcp.Tool{
		Name: identifyPreviewTool,
		Description: "Dry-run matching the video files in one of the operator's configured libraries against scraped scenes, and show which scene each file would be matched to. It writes nothing. The result lists file names under the library." +
			previewThenApply(identifyApplyTool, "writes an .nfo file beside each matched video") + note,
		Annotations: readOnlyAnnotations("Preview video identification", torrents),
	}, torrents, func(in identifyKeptInput) identifyKeptTorrentInput {
		return identifyKeptTorrentInput{identifyKeptInput: in}
	}, func(ctx context.Context, req *mcp.CallToolRequest, in identifyKeptTorrentInput) (identifyKeptResult, error) {
		if in.PreviewID != "" {
			k, limit, err := morePages(t, req, identifyPreviewTool, in.PreviewID, in.pageInput, in.Status, func(keptIdentify) []string { return identifyPreviewStatuses })
			if err != nil {
				return identifyKeptResult{}, err
			}
			return newIdentifyKept(in.PreviewID, k, newIdentifyPreview(k.res, k.library, in.Status, in.Offset, limit, false)), nil
		}
		limit, topOnly, err := identifyPage(in.identifyPreviewInput)
		if err != nil {
			return identifyKeptResult{}, err
		}
		o, err := identifyPreviewOpts(t.c, t.sceneDB, in.sceneSourceInput, in.identifyTorrentInput)
		if err != nil {
			return identifyKeptResult{}, err
		}
		name, dir, err := identifyLibrary(t.c, in.Library)
		if err != nil {
			return identifyKeptResult{}, err
		}
		o.dir, o.force, o.poster, o.noReport, o.makePlan = dir, in.Force, in.Poster, false, true
		res, err := identifyCore(ctx, t.c, o)
		if err != nil {
			return identifyKeptResult{}, identifyPreviewError(err)
		}
		if err := checkPlan(res.madePlan, "identify"); err != nil {
			return identifyKeptResult{}, err
		}
		k := keptIdentify{res.madePlan, res, name, dir}
		return newIdentifyKept(t.previews().add(identifyPreviewTool, k), k, newIdentifyPreview(res, name, in.Status, in.Offset, limit, topOnly)), nil
	})
	mcp.AddTool(s, &mcp.Tool{
		Name: identifyApplyTool,
		Description: "Write the .nfo files that a preview from identify_preview lists, beside the videos in the configured library, with posters if the preview was made with poster, and the report fss-report.txt at the top of the library. No video is touched. " +
			askFirstNote + " A video or .nfo that has changed since the preview is skipped and listed as changed. There is no undo: an .nfo that was replaced with force is gone." + runNote + untrustedNote,
		Annotations: changeAnnotations("Write .nfo files", true, true),
	}, guard(identifyApplyTool, func(ctx context.Context, req *mcp.CallToolRequest, in changeInput) (*mcp.CallToolResult, changeOutput, error) {
		return actOn(ctx, t, req, identifyApplyTool, identifyPreviewTool, in,
			func(k keptIdentify) []string {
				out := make([]string, len(k.plan.Entries))
				for i, e := range k.plan.Entries {
					out[i] = e.ID
				}
				return out
			},
			func(ctx context.Context, d *changeJob, k keptIdentify, _ []string) error {
				res, err := identifyCore(ctx, t.c, identifyOpts{dir: k.dir, apply: true, planned: k.plan, only: in.Only, onFile: d.addFile})
				if res != nil {
					d.end(func(r *changeJobResult) { r.ReportPath = res.ReportPath })
				}
				return nothingDone(res == nil, err)
			})
	}))
}

func (d *changeJob) addFile(p identifyPlanEntry, r identify.Result, skip planSkip) {
	e := changeEntry{ID: p.ID, Name: p.File, Status: "written", Fields: []string{"nfo"}}
	switch {
	case skip.status != "":
		e.Status, e.Reason, e.Fields = skip.status, skip.reason, nil
	case r.Failed:
		e.Status, e.Reason, e.Fields = "failed", r.WriteError.Error(), nil
	}
	if r.PosterPath != "" {
		e.Fields = append(e.Fields, "poster")
	}
	if r.PosterError != nil {
		e.Problems = []string{"poster: " + httpx.RedactError(r.PosterError).Error()}
	}
	d.add(e)
}
