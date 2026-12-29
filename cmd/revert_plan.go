package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
)

// revertPlan is what a dry run of a revert saw, so that a later run does that
// and nothing else. It exists only as a value.
type revertPlan struct {
	all, deleteCreated bool
	scenes             []revertPlanScene
	created            []revertCreatedJSON
}

type revertPlanScene struct {
	id      string
	entries []changelogEntry // in the order they are reverted
	scene   targetScene
}

// add records a scene of which something can be reverted, or whose entries
// were, but left created entities to delete.
func (p *revertPlan) add(id string, entries []changelogEntry, scene targetScene, shown []revertEntryJSON) {
	useful := func(e revertEntryJSON) bool {
		return e.Status == "planned" && len(e.Changes) > 0 ||
			p.deleteCreated && slices.Contains([]string{"planned", "alreadyReverted", "nothingToRevert"}, e.Status)
	}
	if slices.ContainsFunc(shown, useful) {
		p.scenes = append(p.scenes, revertPlanScene{id, entries, scene})
	}
}

func (p *revertPlan) ids() []string {
	out := make([]string, len(p.scenes))
	for i, s := range p.scenes {
		out[i] = s.id
	}
	return out
}

// deletions is what the dry run listed as to be deleted.
func (p *revertPlan) deletions() map[changelogCreated]bool {
	out := map[changelogCreated]bool{}
	for _, c := range p.created {
		if c.Status == "delete" {
			out[changelogCreated{Kind: c.Kind, ID: c.ID, Name: c.Name}] = true
		}
	}
	return out
}

// differs says what is not as the dry run saw it, or "".
func (p *revertPlan) differs(id string, entries []changelogEntry, now targetScene) string {
	i := slices.IndexFunc(p.scenes, func(s revertPlanScene) bool { return s.id == id })
	if i < 0 {
		return "it was not in the preview"
	}
	if !sameEntries(p.scenes[i].entries, entries) {
		return "the changelog has other entries for it now"
	}
	was := p.scenes[i].scene
	var fields []string
	for _, f := range []struct {
		name     string
		was, now any
	}{
		{"title", was.Title, now.Title}, {"details", was.Details, now.Details}, {"date", was.Date, now.Date},
		{"studio", was.Studio, now.Studio}, {"urls", was.URLs, now.URLs}, {"tags", was.Tags, now.Tags},
		{"performers", was.Performers, now.Performers}, {"organized", was.Organized, now.Organized}, {"files", was.Files, now.Files},
		{"link to a metadata server", was.HasExternalID, now.HasExternalID},
	} {
		if !reflect.DeepEqual(f.was, f.now) {
			fields = append(fields, f.name)
		}
	}
	return strings.Join(fields, ", ")
}

// sameEntries compares what the changelog file holds, not the place in it.
func sameEntries(a, b []changelogEntry) bool {
	x, errX := json.Marshal(a)
	y, errY := json.Marshal(b)
	return errX == nil && errY == nil && string(x) == string(y)
}

func (r *revertRun) changed(sceneID, why string) {
	r.res.Entries = append(r.res.Entries, revertEntryJSON{SceneID: sceneID, Status: "changed", Reason: "changed since the preview was made: " + why})
}

// revertGrace is how long a scene that is being reverted may take to finish
// after the run was told to stop.
const revertGrace = 20 * time.Second

// finishing returns a context that outlives ctx by d.
func finishing(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	out, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-time.After(d):
			cancel()
		case <-out.Done():
		}
	})
	return out, func() { stop(); cancel() }
}

// fromPlan reverts the scenes of o that are as the plan has them. A stop takes
// effect between two scenes, so that none is left half reverted.
func (r *revertRun) fromPlan(ctx context.Context, entries []changelogEntry, o revertOpts) (*revertResultJSON, error) {
	whole, cancel := finishing(ctx, revertGrace)
	defer cancel()
	r.lookup = newTargetLookup(whole, r.target)
	for _, id := range o.sceneIDs {
		if ctx.Err() != nil {
			break
		}
		first := len(r.res.Entries)
		if matches := entriesForScene(entries, id); len(matches) == 0 {
			r.changed(id, "the changelog has no entry for it any more")
		} else if err := r.scene(whole, id, revertOrder(matches, o.planned.all)); err != nil {
			r.res.Entries = append(r.res.Entries, revertEntryJSON{SceneID: id, Status: "failed", Reason: err.Error()})
			r.res.Failed++
		}
		if o.onScene != nil {
			o.onScene(slices.Clone(r.res.Entries[first:]))
		}
	}
	if ctx.Err() != nil {
		return r.res, &exitError{code: ExitInterrupted, err: errors.New("interrupted")}
	}
	var undeleted int
	if r.created != nil {
		r.res.Created, undeleted = r.created.run(ctx, o.apply, r.w)
	}
	switch {
	case ctx.Err() != nil:
		return r.res, &exitError{code: ExitInterrupted, err: errors.New("interrupted")}
	case r.res.Failed > 0:
		return r.res, fmt.Errorf("%d entr(ies) failed or were skipped; not everything was reverted", r.res.Failed)
	case undeleted > 0:
		return r.res, fmt.Errorf("%d created entit(ies) could not be checked or deleted", undeleted)
	}
	return r.res, nil
}
