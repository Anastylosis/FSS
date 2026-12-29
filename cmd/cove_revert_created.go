package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"

	cove "github.com/Anastylosis/cove-go"

	"github.com/Anastylosis/FSS/match"
)

// changelogCreated is a tag, performer or studio an import created.
type changelogCreated struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

type entityKey struct{ kind, id string }

// entityState is what decides whether a created entity may be deleted.
type entityState struct {
	name   string
	videos int
	others []string // other uses, such as "2 images"
	edited []string // fields set since the bare create
}

// createdInspector is a push target that can say how an entity is used.
type createdInspector interface {
	pushTarget
	inspectCreated(ctx context.Context, k entityKey) (st entityState, found bool, err error)
}

// createdCleanup collects the entities reverted entries may leave unused.
type createdCleanup struct {
	target     createdInspector
	recorded   map[entityKey]string // every creation in the changelog, with its name
	candidates map[entityKey]bool
	freed      map[entityKey]map[string]bool // videos a dry run would take the entity off
	only       map[changelogCreated]bool     // if not nil, nothing else is deleted
}

func newCreatedCleanup(target createdInspector, entries []changelogEntry) *createdCleanup {
	c := &createdCleanup{
		target: target, recorded: map[entityKey]string{},
		candidates: map[entityKey]bool{}, freed: map[entityKey]map[string]bool{},
	}
	for _, e := range entries {
		for _, cr := range e.Created {
			c.recorded[entityKey{cr.Kind, cr.ID}] = cr.Name
		}
	}
	return c
}

// add makes candidates of what e created and of what e added that another
// entry created. A nil receiver does nothing.
func (c *createdCleanup) add(e changelogEntry) {
	if c == nil {
		return
	}
	for _, cr := range e.Created {
		c.candidates[entityKey{cr.Kind, cr.ID}] = true
	}
	for field, kind := range map[string]string{"tags": "tag", "performers": "performer"} {
		for _, id := range e.Changes[field].AddedIDs {
			if k := (entityKey{kind, id}); c.recorded[k] != "" {
				c.candidates[k] = true
			}
		}
	}
	if studio := match.NormalizeName(stringValue(e.Changes["studio"].To)); studio != "" {
		for k, name := range c.recorded {
			if k.kind == "studio" && match.NormalizeName(name) == studio {
				c.candidates[k] = true
			}
		}
	}
}

// addPlanned is add for a dry run, which also has to discount the uses the
// revert would remove.
func (c *createdCleanup) addPlanned(e changelogEntry, in revertInput, current targetScene) {
	if c == nil {
		return
	}
	c.add(e)
	free := func(kind, id string) {
		k := entityKey{kind, id}
		if c.freed[k] == nil {
			c.freed[k] = map[string]bool{}
		}
		c.freed[k][current.ID] = true
	}
	for _, id := range current.TagIDs() {
		if slices.Contains(in.removeTagIDs, id) {
			free("tag", id)
		}
	}
	for _, id := range current.PerformerIDs() {
		if slices.Contains(in.removePerfIDs, id) {
			free("performer", id)
		}
	}
	if current.Studio != nil && (slices.Contains(in.clearFields, "studio_id") ||
		in.scene.StudioID != nil && *in.scene.StudioID != current.Studio.ID) {
		free("studio", current.Studio.ID)
	}
}

// run deletes the candidates nothing uses, or lists them when apply is false.
// failed counts those that could not be checked or deleted.
func (c *createdCleanup) run(ctx context.Context, apply bool, w io.Writer) (done []revertCreatedJSON, failed int) {
	_, _ = fmt.Fprintln(w, "\nCreated by these imports:")
	if len(c.candidates) == 0 {
		_, _ = fmt.Fprintln(w, "  nothing recorded (changelogs of fss 1.37 and older do not say what was created)")
		return nil, 0
	}
	keys := make([]entityKey, 0, len(c.candidates))
	for k := range c.candidates {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].kind != keys[j].kind {
			return keys[i].kind < keys[j].kind
		}
		return c.recorded[keys[i]] < c.recorded[keys[j]]
	})
	for _, k := range keys {
		if ctx.Err() != nil {
			fmt.Fprintln(os.Stderr, "interrupted: the remaining created entities were not checked")
			return done, failed + 1
		}
		label := fmt.Sprintf("%s %q", k.kind, c.recorded[k])
		note := func(status, reason string) {
			done = append(done, revertCreatedJSON{Kind: k.kind, ID: k.id, Name: c.recorded[k], Status: status, Reason: reason})
			if status == "failed" {
				failed++
				return
			}
			if reason != "" {
				reason = ": " + reason
			}
			_, _ = fmt.Fprintf(w, "  %-7s %s%s\n", status, label, reason)
		}
		st, found, err := c.target.inspectCreated(ctx, k)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error checking %s: %v\n", label, err)
			note("failed", err.Error())
			continue
		}
		if !found {
			note("gone", "")
			continue
		}
		if !apply {
			st.videos -= len(c.freed[k])
		}
		if why := st.keepReason(c.recorded[k]); why != "" {
			note("keep", why)
			continue
		}
		if c.only != nil && !c.only[changelogCreated{Kind: k.kind, ID: k.id, Name: c.recorded[k]}] {
			note("keep", "the preview did not list it as one to delete")
			continue
		}
		if !apply {
			note("delete", "")
			continue
		}
		if err := c.delete(ctx, k); err != nil {
			fmt.Fprintf(os.Stderr, "error deleting %s: %v\n", label, err)
			note("failed", err.Error())
			continue
		}
		note("deleted", "")
	}
	return done, failed
}

func (c *createdCleanup) delete(ctx context.Context, k entityKey) error {
	var err error
	switch k.kind {
	case "tag":
		err = c.target.DeleteTag(ctx, k.id)
	case "performer":
		err = c.target.DeletePerformer(ctx, k.id)
	case "studio":
		err = c.target.DeleteStudio(ctx, k.id)
	default:
		return fmt.Errorf("unknown kind %q", k.kind)
	}
	if errors.Is(err, cove.ErrNotFound) {
		return nil
	}
	return err
}

func (st entityState) keepReason(recorded string) string {
	uses := st.others
	if st.videos > 0 {
		uses = append([]string{fmt.Sprintf("%d video(s)", st.videos)}, uses...)
	}
	switch {
	case st.name != recorded:
		return fmt.Sprintf("now named %q", st.name)
	case len(uses) > 0:
		return "used by " + strings.Join(uses, ", ")
	case len(st.edited) > 0:
		return "edited since: " + strings.Join(st.edited, ", ")
	}
	return ""
}

func (t coveTarget) inspectCreated(ctx context.Context, k entityKey) (entityState, bool, error) {
	id, err := coveID(k.id)
	if err != nil {
		return entityState{}, false, err
	}
	var entity any
	var filter cove.VideoFilter
	switch k.kind {
	case "tag":
		entity, err = t.c.GetTag(ctx, id)
		filter.Criteria = map[string]any{"tagsCriterion": map[string]any{"value": []int{id}, "modifier": "includes"}}
	case "performer":
		entity, err = t.c.GetPerformer(ctx, id)
		filter.PerformerIDs = []int{id}
	case "studio":
		var studio *cove.Studio
		if studio, err = t.c.GetStudio(ctx, id); err == nil {
			studio.PerformerCount = 0 // only the performers of its videos, which count themselves
		}
		entity = studio
		filter.StudioIDs = []int{id}
	default:
		return entityState{}, false, refuse("unknown kind %q", k.kind)
	}
	if errors.Is(err, cove.ErrNotFound) {
		return entityState{}, false, nil
	}
	if err != nil {
		return entityState{}, false, err
	}
	st := describeEntity(entity)
	// The count on the entity is derived, so ask the videos as well.
	_, total, err := t.c.FindVideos(ctx, filter, cove.ListOptions{PerPage: 1})
	if err != nil {
		return entityState{}, false, err
	}
	st.videos = max(st.videos, total)
	return st, true, nil
}

// describeEntity reads a cove Tag, Performer or Studio, or a stash Tag, by field,
// so a field a later version adds counts as a use or an edit instead of being overlooked.
func describeEntity(entity any) entityState {
	var st entityState
	v := reflect.Indirect(reflect.ValueOf(entity))
	for i := range v.NumField() {
		f, field := v.Field(i), v.Type().Field(i)
		if !field.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		use, isCount := strings.CutSuffix(strings.Replace(name, "_count", "Count", 1), "Count")
		switch {
		case field.Name == "Name":
			st.name = f.String()
		case field.Name == "ID" || field.Name == "CreatedAt" || field.Name == "UpdatedAt":
		case field.Name == "VideoCount":
			st.videos = int(f.Int())
		case isCount && f.CanInt():
			if f.Int() > 0 {
				st.others = append(st.others, fmt.Sprintf("%d %s(s)", f.Int(), use))
			}
		case f.IsZero(), (f.Kind() == reflect.Slice || f.Kind() == reflect.Map) && f.Len() == 0:
		default:
			st.edited = append(st.edited, name)
		}
	}
	return st
}
