package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"

	stash "github.com/Anastylosis/stash-go"

	"github.com/Anastylosis/FSS/match"
)

// entityLookup caches Stash existence checks across scenes so the same tag /
// printMergeConflicts reports scalar fields where the contributing sites
// disagreed, so a dry run shows what the merge chose *against* rather than
// presenting one site's value as if it were uncontested.
func printMergeConflicts(w io.Writer, merged match.MergedScene, label string) {
	for _, c := range mergeConflicts(merged) {
		kept := c.Kept
		if kept == "" {
			kept = "the existing " + label + " value"
		}
		_, _ = fmt.Fprintf(w, "    ~ %s: kept %s, dropped %s\n",
			c.Field, kept, strings.Join(truncateEach(c.Dropped, 40), "; "))
	}
}

func truncateEach(values []string, limit int) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = truncate(v, limit)
	}
	return out
}

// performer / studio name isn't queried multiple times during a dry run, and
// that import and revert resolve names the same way (name, then alias for
// tags). Used to populate the "would create on apply" summary.
//
// Map values: true = exists in Stash, false = does not exist (would be created).
// A name is absent from the map until checkX is called for it.
type entityLookup struct {
	ctx    context.Context
	target pushTarget

	warnings []string // of applyRevert

	tags       map[string]bool
	performers map[string]bool
	studios    map[string]bool

	tagIDs    map[string]string
	perfIDs   map[string]string
	studioIDs map[string]string

	created []createdEntity
	// foldNames lists two spellings of one name once in "would create".
	foldNames bool
}

// createdEntity records an entity ensureX created this run, so a scene whose
// update then fails can take back what only it caused.
type createdEntity struct {
	kind, id, name string
}

// rollbackCreated deletes the entities created since mark and forgets them, so
// a failed scene update leaves no orphaned tag, performer or studio behind.
func (l *entityLookup) rollbackCreated(mark int) {
	if len(l.created) <= mark {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(l.ctx), readBackTimeout)
	defer cancel()
	for i := len(l.created) - 1; i >= mark; i-- {
		e := l.created[i]
		var err error
		switch e.kind {
		case "tag":
			err = l.target.DeleteTag(ctx, e.id)
			delete(l.tags, e.name)
			delete(l.tagIDs, e.name)
		case "performer":
			err = l.target.DeletePerformer(ctx, e.id)
			delete(l.performers, e.name)
			delete(l.perfIDs, e.name)
		case "studio":
			err = l.target.DeleteStudio(ctx, e.id)
			delete(l.studios, e.name)
			delete(l.studioIDs, e.name)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not remove %s %q created for a failed scene update: %v\n", e.kind, e.name, err)
		}
	}
	l.created = l.created[:mark]
}

// newEntityLookup is newTargetLookup for a Stash client.
func newEntityLookup(ctx context.Context, c *stash.Client) *entityLookup {
	return newTargetLookup(ctx, newStashTarget(c, ""))
}

func newTargetLookup(ctx context.Context, t pushTarget) *entityLookup {
	return &entityLookup{
		ctx:        ctx,
		target:     t,
		tags:       map[string]bool{},
		performers: map[string]bool{},
		studios:    map[string]bool{},
		tagIDs:     map[string]string{},
		perfIDs:    map[string]string{},
		studioIDs:  map[string]string{},
	}
}

func (l *entityLookup) findTag(name string) (string, bool, error) {
	if found, seen := l.tags[name]; seen {
		return l.tagIDs[name], found, nil
	}
	id, found, err := l.target.FindTag(l.ctx, name)
	if err == nil && !found {
		id, found, err = l.target.FindTagByAlias(l.ctx, name)
	}
	if err != nil {
		return "", false, err
	}
	l.tags[name], l.tagIDs[name] = found, id
	return id, found, nil
}

func (l *entityLookup) findPerformer(name string) (string, bool, error) {
	if found, seen := l.performers[name]; seen {
		return l.perfIDs[name], found, nil
	}
	id, found, err := l.target.FindPerformer(l.ctx, name)
	if err != nil {
		return "", false, err
	}
	l.performers[name], l.perfIDs[name] = found, id
	return id, found, nil
}

func (l *entityLookup) findStudio(name string) (string, bool, error) {
	if found, seen := l.studios[name]; seen {
		return l.studioIDs[name], found, nil
	}
	id, found, err := l.target.FindStudio(l.ctx, name)
	if err != nil {
		return "", false, err
	}
	l.studios[name], l.studioIDs[name] = found, id
	return id, found, nil
}

func (l *entityLookup) ensureTag(name string) (string, error) {
	if id, found, err := l.findTag(name); err != nil || found {
		return id, err
	}
	id, err := l.target.CreateTag(l.ctx, name)
	if errors.Is(err, errEntityExists) {
		l.tags[name], l.tagIDs[name] = true, id
		return id, nil
	}
	if err == nil {
		l.tags[name], l.tagIDs[name] = true, id
		l.created = append(l.created, createdEntity{"tag", id, name})
	}
	return id, err
}

func (l *entityLookup) ensurePerformer(name string) (string, error) {
	if id, found, err := l.findPerformer(name); err != nil || found {
		return id, err
	}
	id, err := l.target.CreatePerformer(l.ctx, name)
	if errors.Is(err, errEntityExists) {
		l.performers[name], l.perfIDs[name] = true, id
		return id, nil
	}
	if err == nil {
		l.performers[name], l.perfIDs[name] = true, id
		l.created = append(l.created, createdEntity{"performer", id, name})
	}
	return id, err
}

func (l *entityLookup) ensureStudio(name string) (string, error) {
	if id, found, err := l.findStudio(name); err != nil || found {
		return id, err
	}
	id, err := l.target.CreateStudio(l.ctx, name)
	if errors.Is(err, errEntityExists) {
		l.studios[name], l.studioIDs[name] = true, id
		return id, nil
	}
	if err == nil {
		l.studios[name], l.studioIDs[name] = true, id
		l.created = append(l.created, createdEntity{"studio", id, name})
	}
	return id, err
}

// checkTag, checkPerformer and checkStudio look a name up for a dry run. A
// failure is printed, and returned the first time.
func (l *entityLookup) checkTag(name string) error {
	if _, seen := l.tags[name]; seen {
		return nil
	}
	if _, _, err := l.findTag(name); err != nil {
		fmt.Fprintf(os.Stderr, "warning: looking up tag %q: %v\n", name, err)
		l.tags[name] = true // treat as existing so it doesn't appear in the would-create list
		return err
	}
	return nil
}

func (l *entityLookup) checkPerformer(name string) error {
	if _, seen := l.performers[name]; seen {
		return nil
	}
	if _, _, err := l.findPerformer(name); err != nil {
		fmt.Fprintf(os.Stderr, "warning: looking up performer %q: %v\n", name, err)
		l.performers[name] = true
		return err
	}
	return nil
}

func (l *entityLookup) checkStudio(name string) error {
	if _, seen := l.studios[name]; seen {
		return nil
	}
	if _, _, err := l.findStudio(name); err != nil {
		fmt.Fprintf(os.Stderr, "warning: looking up studio %q: %v\n", name, err)
		l.studios[name] = true
		return err
	}
	return nil
}

// printWouldCreateSummary writes a sorted, grouped list of entities that
// would be created in Stash on `--apply`. No-op if nothing would be created.
func printWouldCreateSummary(l *entityLookup) { printWouldCreateSummaryTo(os.Stdout, l) }

func printWouldCreateSummaryTo(w io.Writer, l *entityLookup) {
	tags := l.wouldCreate(l.tags)
	perfs := l.wouldCreate(l.performers)
	studios := l.wouldCreate(l.studios)

	if len(tags) == 0 && len(perfs) == 0 && len(studios) == 0 {
		return
	}

	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, "Would create on apply:")
	for _, t := range tags {
		_, _ = fmt.Fprintf(w, "  + tag       %q\n", t)
	}
	for _, p := range perfs {
		_, _ = fmt.Fprintf(w, "  + performer %q\n", p)
	}
	for _, s := range studios {
		_, _ = fmt.Fprintf(w, "  + studio    %q\n", s)
	}
}

func (l *entityLookup) wouldCreate(m map[string]bool) []string {
	names := wouldCreateNames(m)
	if l.foldNames {
		return dedupNames(names)
	}
	// The servers find a name in any case, so the first spelling is made and
	// the next one finds it.
	seen := map[string]bool{}
	return slices.DeleteFunc(names, func(n string) bool {
		k := strings.ToLower(strings.TrimSpace(n))
		if seen[k] {
			return true
		}
		seen[k] = true
		return false
	})
}

func wouldCreateNames(m map[string]bool) []string {
	var out []string
	for name, exists := range m {
		if !exists {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// printFailureSummary writes a grouped, scene-by-scene report of all per-scene
// failures collected during apply mode. No-op if there are no failures.
// Output goes to stderr so it stays out of the way when piping.
func printFailureSummary(failures []importFailure) { printFailureSummaryFor("scene", failures) }

// printFailureSummaryFor names each scene by noun ("scene", "video").
func printFailureSummaryFor(noun string, failures []importFailure) {
	if len(failures) == 0 {
		return
	}

	bySceneID := make(map[string][]importFailure)
	var sceneOrder []string
	for _, f := range failures {
		if _, seen := bySceneID[f.SceneID]; !seen {
			sceneOrder = append(sceneOrder, f.SceneID)
		}
		bySceneID[f.SceneID] = append(bySceneID[f.SceneID], f)
	}

	fmt.Fprintln(os.Stderr)
	fmt.Fprintf(os.Stderr, "Failures (%d operations across %d %ss):\n", len(failures), len(bySceneID), noun)
	for _, id := range sceneOrder {
		fs := bySceneID[id]
		fmt.Fprintf(os.Stderr, "  %s %s (%s):\n", noun, id, fs[0].Filename)
		for _, f := range fs {
			if f.Name != "" {
				fmt.Fprintf(os.Stderr, "    - %s %q: %v\n", f.Op, f.Name, f.Err)
			} else {
				fmt.Fprintf(os.Stderr, "    - %s: %v\n", f.Op, f.Err)
			}
		}
	}
}
