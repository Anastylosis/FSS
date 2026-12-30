package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The tools that undo imports. The preview has two forms: without ids it lists
// what the changelog could undo, and with ids it is a dry run that is kept.

type keptRevert struct {
	plan *revertPlan
	res  *revertResultJSON
}

type stashRevertInput struct {
	IDs        []string `json:"ids,omitempty" jsonschema:"preview the undo for these scenes, by their id, at most 500; without it the scenes with an import that can be undone are listed"`
	AllImports bool     `json:"all_imports,omitempty" jsonschema:"with ids: undo every recorded import into each scene, not only the latest"`
	Filter     string   `json:"filter,omitempty" jsonschema:"without ids: only list those whose file name or matched title contains this text (case-insensitive)"`
	pageInput
	keptPreviewInput
}

type coveRevertInput struct {
	stashRevertInput
	DeleteCreated bool `json:"delete_created,omitempty" jsonschema:"with ids: also delete the tags, performers and studios that these imports created and that nothing uses and nobody has edited since; the preview lists each one, and a deletion cannot be undone"`
}

// revertableScene is a scene in the changelog.
type revertableScene struct {
	SceneID    string    `json:"sceneId"`
	Filename   string    `json:"filename"`
	MatchedTo  string    `json:"matchedTo,omitempty"`
	ImportedAt time.Time `json:"importedAt"`
	Fields     []string  `json:"fields" jsonschema:"what the latest import that is not undone changed"`
	Imports    int       `json:"imports" jsonschema:"how many recorded imports into it are not undone"`
	// NeedsAll: a plain revert looks at the latest import only.
	NeedsAll bool `json:"needsAllImports,omitempty" jsonschema:"the latest import is undone already, so an earlier one needs all_imports"`
}

type revertPreviewResult struct {
	PreviewID     string              `json:"previewId,omitempty"`
	ChangelogPath string              `json:"changelogPath"`
	Scenes        []revertableScene   `json:"scenes,omitzero" jsonschema:"without ids: a page of what can be undone, the latest import first"`
	Entries       []revertEntryJSON   `json:"entries,omitzero" jsonschema:"with ids: a page of what undoing would do; only entries with status planned would change anything"`
	Full          []fullChange        `json:"full,omitempty" jsonschema:"for the entries of the page, the whole description before and after, which they shorten"`
	Created       []revertCreatedJSON `json:"created,omitempty" jsonschema:"with delete_created: what the imports created; those with status delete would be deleted"`
	pageJSON
}

func (t *changeTools) registerStashRevert(s *mcp.Server) {
	t.registerRevert(s, "Stash", stashRevertPreviewTool, stashRevertTool, stashChangelogName,
		" Of imports made by fss 1.37 or older, only those into scenes linked to a metadata server were recorded for Stash.",
		func(ctx context.Context, o revertOpts, _ bool) (*revertResultJSON, error) {
			return stashRevertCore(ctx, t.c, stashRevertOpts{revertOpts: o})
		})
}

func (t *changeTools) registerCoveRevert(s *mcp.Server) {
	t.registerRevert(s, "Cove", coveRevertPreviewTool, coveRevertTool, coveChangelogName, "",
		func(ctx context.Context, o revertOpts, deleteCreated bool) (*revertResultJSON, error) {
			return coveRevertCore(ctx, t.c, coveRevertOpts{revertOpts: o, deleteCreated: deleteCreated})
		})
}

func (t *changeTools) registerRevert(s *mcp.Server, server, preview, act, changelog, note string,
	core func(ctx context.Context, o revertOpts, deleteCreated bool) (*revertResultJSON, error),
) {
	cove := act == coveRevertTool
	then := ""
	if offersChange(t.c, act) {
		then = previewThenApply(act, "undoes exactly that")
	} else {
		then = untrustedNote
	}
	run := func(ctx context.Context, req *mcp.CallToolRequest, in coveRevertInput) (revertPreviewResult, error) {
		return t.previewRevert(ctx, req, in, preview, changelog, core)
	}
	addPreviewToolFor(s, &mcp.Tool{
		Name: preview,
		Description: "Show which imports into " + server + " can be undone, and what undoing them would do. Without ids it lists the scenes that fss has imported into, from its changelog. With ids it is a dry run for these scenes: it reads them from " +
			server + " and lists what would be put back. It writes nothing. Covers are never put back." + note + then,
		Annotations: readOnlyAnnotations("Preview undoing "+server+" imports", true),
	}, cove, func(in stashRevertInput) coveRevertInput { return coveRevertInput{stashRevertInput: in} }, run)

	if !offersChange(t.c, act) {
		return
	}
	mcp.AddTool(s, &mcp.Tool{
		Name: act,
		Description: "Undo the imports that a preview from " + preview + " lists, in the configured " + server + " server. " + askFirstNote +
			" A scene that has changed since the preview, on the server or in the changelog, is skipped and listed as changed." + runNote + untrustedNote,
		Annotations: changeAnnotations("Undo "+server+" imports", true, true),
	}, guard(act, func(ctx context.Context, req *mcp.CallToolRequest, in changeInput) (*mcp.CallToolResult, changeOutput, error) {
		return actOn(ctx, t, req, act, preview, in,
			func(k keptRevert) []string { return k.plan.ids() },
			func(ctx context.Context, d *changeJob, k keptRevert, only []string) error {
				res, err := core(ctx, revertOpts{sceneIDs: only, apply: true, planned: k.plan, onScene: d.addReverted}, k.plan.deleteCreated)
				if res != nil {
					d.end(func(r *changeJobResult) { r.ChangelogPath, r.Created = res.ChangelogPath, res.Created })
				}
				return nothingDone(res == nil, err)
			})
	}))
}

func (d *changeJob) addReverted(entries []revertEntryJSON) {
	out := make([]changeEntry, len(entries))
	for i, r := range entries {
		out[i] = changeEntry{ID: r.SceneID, Name: r.Filename, Status: r.Status, Reason: r.Reason,
			Problems: append(slices.Clone(r.NotReverted), r.Notes...)}
		if r.Status == "reverted" || r.Status == "partial" {
			out[i].Fields = r.Changes
		}
		if r.ImportedAt != nil {
			out[i].ImportedAt = jobTime(*r.ImportedAt)
		}
	}
	d.add(out...)
}

const maxRevertIDs = 500

func (t *changeTools) previewRevert(ctx context.Context, req *mcp.CallToolRequest, in coveRevertInput, tool, changelog string,
	core func(context.Context, revertOpts, bool) (*revertResultJSON, error),
) (revertPreviewResult, error) {
	show := func(id string, k keptRevert, limit int) revertPreviewResult {
		out := revertPreviewResult{PreviewID: id, ChangelogPath: k.res.ChangelogPath, Created: k.res.Created}
		out.Entries, out.pageJSON = pageEntries(k.res.Entries, nil, nil, in.Offset, limit)
		out.Full = fullReverts(out.Entries)
		return out
	}
	if in.PreviewID != "" {
		k, limit, err := morePages(t, req, tool, in.PreviewID, in.pageInput, nil, func(keptRevert) []string { return nil })
		if err != nil {
			return revertPreviewResult{}, err
		}
		return show(in.PreviewID, k, limit), nil
	}
	limit, err := checkPage(in.Limit, in.Offset)
	if err != nil {
		return revertPreviewResult{}, err
	}
	switch {
	case in.IDs == nil && (in.AllImports || in.DeleteCreated):
		err = errors.New("all_imports and delete_created need ids: call this without them first, to see what can be undone")
	case in.IDs != nil && in.Filter != "":
		err = errors.New("filter is for the list without ids")
	case in.IDs != nil && (len(in.IDs) == 0 || len(in.IDs) > maxRevertIDs):
		err = fmt.Errorf("ids: name 1 to %d scenes", maxRevertIDs)
	}
	var ids []string
	for _, id := range in.IDs {
		if err == nil && !serverIDRe.MatchString(id) {
			err = fmt.Errorf("ids: %.80q is not the id of a scene", id)
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if err != nil {
		return revertPreviewResult{}, withCode(codeInvalidArgs, err)
	}
	if err := requireStableOutDir(t.c); err != nil {
		return revertPreviewResult{}, err
	}
	path := filepath.Join(t.c.OutDir, changelog)
	entries, err := loadChangelogIfAny(path)
	if err != nil {
		return revertPreviewResult{}, err
	}
	if in.IDs == nil {
		out := revertPreviewResult{ChangelogPath: path}
		out.Scenes, out.pageJSON = pageEntries(revertableScenes(entries, in.Filter), nil, nil, in.Offset, limit)
		return out, nil
	}
	if len(entries) == 0 {
		return revertPreviewResult{}, withCode(codeInvalidArgs, fmt.Errorf("the changelog %s holds nothing, so there is nothing to undo", path))
	}
	res, err := core(ctx, revertOpts{sceneIDs: ids, all: in.AllImports, makePlan: true}, in.DeleteCreated)
	if err == nil {
		err = interruptedOr(ctx, nil)
	}
	if err != nil {
		return revertPreviewResult{}, err
	}
	k := keptRevert{res.madePlan, res}
	return show(t.previews().add(tool, k), k, limit), nil
}

func loadChangelogIfAny(path string) ([]changelogEntry, error) {
	if !changelogExists(path) {
		return nil, nil
	}
	return loadChangelog(path)
}

// revertableScenes lists the scenes with an import that can be undone, the one
// with the latest import first.
func revertableScenes(entries []changelogEntry, filter string) []revertableScene {
	byID := map[string]*revertableScene{}
	filter = strings.ToLower(filter)
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if !e.revertible() {
			continue
		}
		s := byID[e.StashSceneID]
		if s == nil {
			// The latest one, which a plain revert is about.
			s = &revertableScene{SceneID: e.StashSceneID, NeedsAll: e.RevertedAt != nil}
			byID[e.StashSceneID] = s
		}
		if e.RevertedAt != nil {
			continue
		}
		if s.Imports++; s.Imports == 1 {
			s.Filename, s.MatchedTo, s.ImportedAt = e.Filename, e.MatchedTo, e.Timestamp
			s.Fields = slices.Sorted(maps.Keys(e.Changes))
		}
	}
	out := []revertableScene{}
	for _, s := range byID {
		if s.Imports > 0 && (strings.Contains(strings.ToLower(s.Filename), filter) || strings.Contains(strings.ToLower(s.MatchedTo), filter)) {
			out = append(out, *s)
		}
	}
	slices.SortFunc(out, func(a, b revertableScene) int {
		return cmp.Or(b.ImportedAt.Compare(a.ImportedAt), cmp.Compare(len(a.SceneID), len(b.SceneID)), cmp.Compare(a.SceneID, b.SceneID))
	})
	return out
}
