package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
)

var stashRevertCmd = &cobra.Command{
	Use:   "revert <stash-scene-id> [<stash-scene-id> ...]",
	Short: "Undo a prior import using the changelog",
	Long: `Undo changes recorded in fss-stashbox-changelog.json for one or more scenes.

Reverts: title, date, urls (the added ones), tags (the added ones), performers
(the added ones), studio and organized. Tags and performers are removed by the
Stash ID recorded at import time (older changelogs fall back to the name, which
is matched case-insensitively and through tag aliases). A list that ends up
empty is emptied, not left unchanged. A field that was changed since the import
is left as it is; --force reverts it anyway.

fss 1.37 and older recorded only imports with --include-stashbox. Other imports
they made cannot be undone.

NOT reverted (limitations of what the changelog stores):
  - details of an import by fss 1.37 or older: it recorded only a 60-char
    preview.
  - cover: the original cover URL was never recorded.

Default is dry-run — pass --apply to actually write changes.`,
	Args: cobra.MinimumNArgs(1),
	RunE: runStashRevert,
}

func init() {
	stashCmd.AddCommand(stashRevertCmd)

	stashRevertCmd.Flags().String("dir", "", "directory containing fss-stashbox-changelog.json (default: config out_dir)")
	stashRevertCmd.Flags().Bool("apply", false, "actually write changes (default is dry-run)")
	stashRevertCmd.Flags().Bool("all", false, "revert every changelog entry for the scene (default: only the most recent)")
	stashRevertCmd.Flags().Bool("force", false, "revert even when the scene's files no longer match the filename recorded in the changelog, and fields changed since the import")
	stashRevertCmd.Flags().StringSlice("fields", nil, "only revert these fields (title,details,date,urls,tags,performers,studio,organized); default: all revertible")
}

// revertableFields is the subset of validImportFields that revert can actually
// restore. cover is excluded — see stashRevertCmd.Long.
var revertableFields = map[string]bool{
	"title": true, "details": true, "date": true, "urls": true, "tags": true, "performers": true,
	"studio": true, "organized": true,
}

type stashRevertOpts struct {
	stash stashOpts
	revertOpts
}

// revertOpts is what both servers' revert takes.
type revertOpts struct {
	sceneIDs          []string
	fields            []string
	dir               string // of the changelog; "" is the configured one
	apply, all, force bool
	prose             io.Writer // nil discards

	// makePlan returns a plan with the result of a dry run. planned is one to
	// keep to: what differs from it is left alone.
	makePlan bool
	planned  *revertPlan
	// onScene hears of each scene's entries as soon as they are done.
	onScene func([]revertEntryJSON)
}

func revertOptsFrom(cmd *cobra.Command, args []string) revertOpts {
	o := revertOpts{sceneIDs: args}
	fl := cmd.Flags()
	o.dir, _ = fl.GetString("dir")
	o.apply, _ = fl.GetBool("apply")
	o.all, _ = fl.GetBool("all")
	o.force, _ = fl.GetBool("force")
	o.fields, _ = fl.GetStringSlice("fields")
	return o
}

func runStashRevert(cmd *cobra.Command, args []string) error {
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	o := stashRevertOpts{stash: stashOptsFrom(cmd), revertOpts: revertOptsFrom(cmd, args)}
	o.prose = os.Stdout
	_, err := stashRevertCore(ctx, cfg, o)
	return err
}

// stashRevertCore reverts what the changelog records for the given scenes. The
// result holds what was done so far when it returns an error too; it is nil if
// nothing was looked at.
func stashRevertCore(ctx context.Context, c *config.Config, o stashRevertOpts) (*revertResultJSON, error) {
	allowed, err := parseRevertFields(o.fields)
	if err != nil {
		return nil, withCode(codeInvalidArgs, err)
	}
	path := changelogFile(changelogDirFor(c, o.dir))
	entries, err := loadChangelog(path)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("changelog at %s is empty", path)
	}
	target := newStashTarget(stashClientFor(c, o.stash), stashURLFor(c, o.stash))
	return revertOnTarget(ctx, target, path, entries, o.revertOpts, allowed, codeStashUnreachable, nil)
}

// revertResultJSON is the outcome of a revert.
type revertResultJSON struct {
	Apply         bool   `json:"apply"`
	ChangelogPath string `json:"changelogPath"`
	// Matched counts the entries with something left to revert, Failed those
	// that failed, were refused or were reverted only in part.
	Matched     int                 `json:"matched"`
	Applied     int                 `json:"applied"`
	Failed      int                 `json:"failed"`
	Entries     []revertEntryJSON   `json:"entries"`
	Created     []revertCreatedJSON `json:"created,omitempty"` // only with --delete-created
	Interrupted bool                `json:"interrupted,omitempty"`

	madePlan *revertPlan // with makePlan
}

type revertEntryJSON struct {
	SceneID    string     `json:"sceneId"`
	Filename   string     `json:"filename,omitempty"`
	ImportedAt *time.Time `json:"importedAt,omitempty"`
	// Status is planned, reverted, partial, failed, nothingToRevert,
	// alreadyReverted or refused (another file by now). noEntry and notFound
	// are about the scene: not in the changelog, or not on the server. So is
	// changed: it is not what the planned dry run saw.
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	// Changes describes what is reverted, NotReverted what is not, and Notes
	// what turned out to be done or gone already.
	Changes     []string `json:"changes,omitempty"`
	NotReverted []string `json:"notReverted,omitempty"`
	Notes       []string `json:"notes,omitempty"`

	details *planText // whole, where Changes shortens it
}

type revertCreatedJSON struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"` // delete (dry run), deleted, keep, gone or failed
	Reason string `json:"reason,omitempty"`
}

// revertRun reverts scenes on one server.
type revertRun struct {
	target  pushTarget
	lookup  *entityLookup
	path    string // of the changelog
	allowed map[string]bool
	apply   bool
	force   bool
	created *createdCleanup // nil without --delete-created
	w       io.Writer
	res     *revertResultJSON
	planned *revertPlan // see revertOpts
	saver   *revertPlan // nil without makePlan
}

// revertOnTarget reverts the given scenes' changelog entries on target,
// printing the plan and outcome to o.prose. With created set it then deletes
// what the imports created and nothing uses any more.
func revertOnTarget(ctx context.Context, target pushTarget, path string, entries []changelogEntry,
	o revertOpts, allowed map[string]bool, unreachable string, created *createdCleanup,
) (*revertResultJSON, error) {
	w := o.prose
	if w == nil {
		w = io.Discard
	}
	if err := target.Ping(ctx); err != nil {
		return nil, withCode(unreachable, fmt.Errorf("connecting to %s: %w", strings.ToLower(target.Label()), err))
	}
	_, _ = fmt.Fprintln(w, "Connected to "+target.Label())

	if !o.apply {
		_, _ = fmt.Fprint(w, "\n--- DRY RUN (pass --apply to write changes) ---\n\n")
	}

	res := &revertResultJSON{Apply: o.apply, ChangelogPath: path, Entries: []revertEntryJSON{}}
	defer func() { res.Interrupted = ctx.Err() != nil }()
	run := &revertRun{
		target: target, lookup: newTargetLookup(ctx, target), path: path, allowed: allowed,
		apply: o.apply, force: o.force, created: created, w: w, res: res, planned: o.planned,
	}
	if o.makePlan {
		run.saver = &revertPlan{all: o.all, deleteCreated: created != nil}
	}
	if o.planned != nil {
		return run.fromPlan(ctx, entries, o)
	}
	for _, sceneID := range o.sceneIDs {
		matches := entriesForScene(entries, sceneID)
		if len(matches) == 0 {
			fmt.Fprintf(os.Stderr, "warning: no changelog entries for %s %s\n", singular(target), sceneID)
			res.Entries = append(res.Entries, revertEntryJSON{SceneID: sceneID, Status: "noEntry"})
			continue
		}
		if err := run.scene(ctx, sceneID, revertOrder(matches, o.all)); err != nil {
			return res, err
		}
	}

	var cleanupFailed int
	if created != nil {
		res.Created, cleanupFailed = created.run(ctx, o.apply, w)
	}
	if run.saver != nil {
		run.saver.created = res.Created
		res.madePlan = run.saver
	}

	_, _ = fmt.Fprintln(w)
	if o.apply {
		_, _ = fmt.Fprintf(w, "Done: %d entries matched, %d applied, %d failed\n", res.Matched, res.Applied, res.Failed)
		if res.Failed > 0 {
			return res, fmt.Errorf("%d entr(ies) failed or were skipped; not everything was reverted", res.Failed)
		}
	} else {
		_, _ = fmt.Fprintf(w, "Dry-run: %d entries would be reverted\n", res.Matched)
	}
	if cleanupFailed > 0 {
		return res, fmt.Errorf("%d created entit(ies) could not be checked or deleted; run the same command again", cleanupFailed)
	}
	return res, nil
}

// scene reverts one scene's entries in order and adds them to the result. A
// scene that cannot be fetched is an error; one that no longer exists is
// skipped.
func (r *revertRun) scene(ctx context.Context, sceneID string, ordered []changelogEntry) error {
	target, w, res := r.target, r.w, r.res
	one := singular(target)
	current, found, err := target.GetScene(ctx, sceneID)
	if err != nil {
		return fmt.Errorf("fetching scene %s: %w", sceneID, err)
	}
	if !found {
		fmt.Fprintf(os.Stderr, "warning: %s %s not found in %s, skipping\n", one, sceneID, target.Label())
		res.Entries = append(res.Entries, revertEntryJSON{SceneID: sceneID, Status: "notFound"})
		return nil
	}
	if r.planned != nil {
		if why := r.planned.differs(sceneID, ordered, current); why != "" {
			r.changed(sceneID, why)
			return nil
		}
	}
	if r.saver != nil {
		first, now := len(res.Entries), current
		defer func() { r.saver.add(sceneID, ordered, now, res.Entries[first:]) }()
	}

	// revertOrder applies the entries newest-first. Each entry is computed
	// against the current (possibly already partially reverted) state.
	for i, entry := range ordered {
		_, _ = fmt.Fprintf(w, "%s %s (%s) [entry %s]:\n", one, sceneID, entry.Filename, entry.Timestamp.Format("2006-01-02T15:04:05Z"))
		at := entry.Timestamp
		res.Entries = append(res.Entries, revertEntryJSON{SceneID: sceneID, Filename: entry.Filename, ImportedAt: &at})
		rec := &res.Entries[len(res.Entries)-1]
		if entry.RevertedAt != nil {
			_, _ = fmt.Fprintf(w, "  already reverted at %s, skipping\n", entry.RevertedAt.Format("2006-01-02T15:04:05Z"))
			rec.Status = "alreadyReverted"
			r.created.add(entry)
			continue
		}
		if !r.force && !filenameMatches(entry.Filename, current) {
			why := fmt.Sprintf("the changelog recorded %q but %s %s now has %s", entry.Filename, one, sceneID, quoteList(sceneBasenames(current)))
			_, _ = fmt.Fprintf(w, "  skipped: %s (pass --force to revert anyway)\n", why)
			rec.Status, rec.Reason = "refused", why
			res.Failed++
			continue
		}
		res.Matched++
		input, plan, skipped := computeRevert(entry, current, r.allowed, r.force)
		if len(plan) == 0 && len(skipped) == 0 && len(input.kept) == 0 {
			_, _ = fmt.Fprintln(w, "  nothing to revert")
			rec.Status = "nothingToRevert"
			r.created.add(entry)
			continue
		}
		for _, line := range plan {
			_, _ = fmt.Fprintf(w, "  %s\n", line)
		}
		for _, s := range skipped {
			_, _ = fmt.Fprintf(w, "  (skipped) %s\n", s)
		}
		rec.Status, rec.Changes, rec.NotReverted = "planned", plan, skipped
		switch {
		case input.scene.Details != nil:
			rec.details = &planText{current.Details, *input.scene.Details}
		case slices.Contains(input.clearFields, "details"):
			rec.details = &planText{current.Details, ""}
		}
		if entry.Interrupted {
			rec.Notes = append(rec.Notes, "this import was interrupted: the changelog holds what it was about to do")
			_, _ = fmt.Fprintf(w, "  note: %s\n", rec.Notes[0])
		}

		if !r.apply {
			rec.NotReverted = append(rec.NotReverted, input.kept...)
			for _, s := range input.kept {
				_, _ = fmt.Fprintf(w, "  not reverted: %s\n", s)
			}
			r.created.addPlanned(entry, input, current)
			current = afterRevert(current, input)
			continue
		}

		notReverted, gone, err := verifyRevert(ctx, target, &input)
		notReverted = append(input.kept, notReverted...)
		for _, s := range gone {
			_, _ = fmt.Fprintf(w, "  note: %s\n", s)
		}
		for _, s := range notReverted {
			_, _ = fmt.Fprintf(w, "  not reverted: %s\n", s)
		}
		rec.Notes = append(rec.Notes, gone...)
		rec.NotReverted = append(rec.NotReverted, notReverted...)
		if err == nil {
			r.lookup.warnings = nil
			err = applyRevert(ctx, r.lookup, input, current)
			rec.Notes = append(rec.Notes, r.lookup.warnings...)
		}
		if err != nil {
			// Later entries compose on top of this one, so reverting them
			// against stale state would undo the wrong thing. Other scenes are
			// independent.
			fmt.Fprintf(os.Stderr, "error reverting %s %s: %v\n", one, sceneID, err)
			rec.Status, rec.Reason = "failed", err.Error()
			res.Failed++
			break
		}
		rec.Status = "reverted"
		res.Applied++
		r.created.add(entry)
		if len(notReverted) > 0 {
			// Left unstamped: part of the entry is still on the scene.
			rec.Status = "partial"
			res.Failed++
		} else if r.allowed == nil {
			if err := markReverted(ctx, r.path, entry); err != nil {
				note := fmt.Sprintf("was reverted but the changelog entry could not be marked: %v (a second revert would apply it again)", err)
				fmt.Fprintf(os.Stderr, "warning: %s %s %s\n", one, sceneID, note)
				rec.Notes = append(rec.Notes, note)
			}
		}

		refreshed, ok, err := target.GetScene(ctx, sceneID)
		if err != nil || !ok {
			if i < len(ordered)-1 {
				fmt.Fprintf(os.Stderr, "error: re-fetching %s %s after reverting: %v — not reverting its older entries against stale state\n", one, sceneID, err)
				rec.Notes = append(rec.Notes, "older entries were not reverted: the scene could not be read again")
				res.Failed++
			}
			break
		}
		current = refreshed
	}
	return nil
}

// sceneBasenames lists the basename of every file the scene has.
func sceneBasenames(s targetScene) []string {
	var out []string
	for _, f := range s.Files {
		name := f.Basename
		if name == "" {
			name = f.Path
			if i := strings.LastIndexAny(name, `/\`); i >= 0 {
				name = name[i+1:]
			}
		}
		if name != "" {
			out = append(out, name)
		}
	}
	return out
}

// filenameMatches reports whether the scene still has the file the entry was
// recorded for. An entry with no recorded filename cannot be checked.
func filenameMatches(recorded string, s targetScene) bool {
	if recorded == "" {
		return true
	}
	for _, n := range sceneBasenames(s) {
		if n == recorded {
			return true
		}
	}
	return false
}

func quoteList(ss []string) string {
	if len(ss) == 0 {
		return "no files"
	}
	q := make([]string, len(ss))
	for i, s := range ss {
		q[i] = fmt.Sprintf("%q", s)
	}
	return strings.Join(q, ", ")
}

// markReverted stamps the entry in the changelog file. It edits the raw JSON,
// so fields this build does not know about survive.
func markReverted(ctx context.Context, path string, e changelogEntry) error {
	unlock, err := lockChangelog(ctx, path)
	if err != nil {
		return err
	}
	defer unlock()
	raws, err := foldJournal(path, func(raw json.RawMessage) bool { return rawIsEntry(raw, e) })
	if err != nil {
		return err
	}
	// The file is append-only, so the position loadChangelog saw still holds
	// unless another tool rewrote it; fall back to a search by identity.
	idx := -1
	for i := range raws {
		if rawIsEntry(raws[i], e) && (idx < 0 || i == e.index) {
			idx = i
		}
	}
	if idx < 0 {
		return errors.New("entry no longer in the changelog")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raws[idx], &fields); err != nil {
		return err
	}
	stamp, err := json.Marshal(time.Now().UTC())
	if err != nil {
		return err
	}
	fields["reverted_at"] = stamp
	if raws[idx], err = json.Marshal(fields); err != nil {
		return err
	}
	return writeChangelogRaw(path, raws)
}

// sceneKey is the entry's scene id, under whichever key its file uses.
func (e changelogEntry) sceneKey() string {
	if e.StashSceneID != "" {
		return e.StashSceneID
	}
	return e.CoveVideoID
}

func rawIsEntry(raw json.RawMessage, e changelogEntry) bool {
	var got changelogEntry
	if json.Unmarshal(raw, &got) != nil {
		return false
	}
	return got.sceneKey() == e.sceneKey() && got.Timestamp.Equal(e.Timestamp) && got.Filename == e.Filename
}

// parseRevertFields validates the --fields list against the revertable set.
// Returns nil to mean "all revertable fields".
func parseRevertFields(fields []string) (map[string]bool, error) {
	if len(fields) == 0 {
		return nil, nil
	}
	out := make(map[string]bool, len(fields))
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if !revertableFields[f] {
			valid := make([]string, 0, len(revertableFields))
			for k := range revertableFields {
				valid = append(valid, k)
			}
			sort.Strings(valid)
			return nil, fmt.Errorf("--fields: %q is not revertable (valid: %s)", f, strings.Join(valid, ","))
		}
		out[f] = true
	}
	return out, nil
}

// revertOrder returns the changelog entries to apply for a scene, in the order
// they must be applied. The changelog is stored oldest-first; scalar reverts
// (title/date) write each entry's `From` value, so the OLDEST entry's From must
// be applied LAST to win — i.e. iterate newest-first. Two imports (title A→B,
// then B→C) reverted with --all must end at A, not the intermediate B. Additive
// subtractions (urls/tags/performers) are order-independent, so newest-first is
// correct for them too. When `all` is false only the most recent entry with
// something to revert applies; newer ones are kept if they created something.
func revertOrder(matches []changelogEntry, all bool) []changelogEntry {
	if len(matches) == 0 {
		return nil
	}
	if !all {
		var bare []changelogEntry
		for i := len(matches) - 1; i >= 0; i-- {
			if matches[i].revertible() {
				return append(bare, matches[i])
			}
			if len(matches[i].Created) > 0 {
				bare = append(bare, matches[i])
			}
		}
		return matches[len(matches)-1:]
	}
	out := make([]changelogEntry, len(matches))
	for i, e := range matches {
		out[len(matches)-1-i] = e
	}
	return out
}

func entriesForScene(entries []changelogEntry, sceneID string) []changelogEntry {
	var out []changelogEntry
	for _, e := range entries {
		if e.StashSceneID == sceneID {
			out = append(out, e)
		}
	}
	return out
}

// revertInput packages the scene update plus the name-keyed deletion lists
// that need ID resolution before the update can be issued.
type revertInput struct {
	scene           sceneUpdate
	removeTagNames  []string
	removePerfNames []string
	removeTagIDs    []string
	removePerfIDs   []string
	removeURLs      []string
	studioName      string
	studioFromName  string // the recorded name of the studio scene.StudioID restores
	clearFields     []string
	// kept says which fields stay as they are, since someone changed them after
	// the import.
	kept []string
}

// computeRevert builds the scene update for a single changelog entry.
// Returns the input, a human-readable plan (one line per field), and a list
// of skipped fields (with reason) that the caller should print as warnings. A
// field that is as it was before the import is left out, and one that is
// neither that nor what the import wrote is kept, unless force is set.
func computeRevert(entry changelogEntry, current targetScene, allowed map[string]bool, force bool) (revertInput, []string, []string) {
	in := revertInput{scene: sceneUpdate{ID: current.ID}}
	var plan, skipped []string

	allow := func(field string) bool {
		return allowed == nil || allowed[field]
	}
	mine := func(field, shown string, isOld, isNew bool) bool {
		if !isOld && !isNew && !force {
			in.kept = append(in.kept, fmt.Sprintf("%s: changed since the import, left as it is: %q", field, shown))
		}
		return !isOld && (isNew || force)
	}

	for field, diff := range entry.Changes {
		from, to := stringValue(diff.From), stringValue(diff.To)
		switch field {
		case "title":
			if !allow(field) || !mine(field, current.Title, sameText(current.Title, from), sameText(current.Title, to)) {
				continue
			}
			if strings.TrimSpace(from) == "" {
				in.clearFields = append(in.clearFields, "title")
				plan = append(plan, fmt.Sprintf("title: %q → (empty)", current.Title))
				continue
			}
			in.scene.Title = &from
			plan = append(plan, fmt.Sprintf("title: %q → %q", current.Title, from))

		case "date":
			if !allow(field) || !mine(field, current.Date, sameText(current.Date, from), sameText(current.Date, to)) {
				continue
			}
			if strings.TrimSpace(from) == "" {
				in.clearFields = append(in.clearFields, "date")
				plan = append(plan, fmt.Sprintf("date: %q → (empty)", current.Date))
				continue
			}
			in.scene.Date = &from
			plan = append(plan, fmt.Sprintf("date: %q → %q", current.Date, from))

		case "urls":
			if !allow(field) {
				continue
			}
			if len(diff.Added) == 0 {
				continue
			}
			in.removeURLs = diff.Added
			plan = append(plan, fmt.Sprintf("urls: -%v", diff.Added))

		case "tags":
			if !allow(field) {
				continue
			}
			if len(diff.Added) == 0 {
				continue
			}
			in.removeTagNames, in.removeTagIDs = diff.Added, diff.AddedIDs
			plan = append(plan, fmt.Sprintf("tags: -%v", diff.Added))

		case "performers":
			if !allow(field) {
				continue
			}
			if len(diff.Added) == 0 {
				continue
			}
			in.removePerfNames, in.removePerfIDs = diff.Added, diff.AddedIDs
			plan = append(plan, fmt.Sprintf("performers: -%v", diff.Added))

		case "studio":
			var id, name string
			if current.Studio != nil {
				id, name = current.Studio.ID, current.Studio.Name
			}
			isOld, isNew := id == diff.FromID && (id != "" || sameName(name, from)), id != "" && id == diff.ToID
			if diff.FromID == "" {
				isOld = sameName(name, from)
			}
			if diff.ToID == "" {
				isNew = sameName(name, to)
			}
			if !allow(field) || !mine(field, name, isOld, isNew) {
				continue
			}
			switch {
			case diff.FromID != "":
				id := diff.FromID
				in.scene.StudioID = &id
				in.studioFromName = from
			case strings.TrimSpace(from) != "":
				in.studioName = from
			default:
				in.clearFields = append(in.clearFields, "studio_id")
			}
			plan = append(plan, fmt.Sprintf("studio: %q → %q", name, from))

		case "organized":
			if !allow(field) || !current.Organized {
				continue
			}
			o := false
			in.scene.Organized = &o
			plan = append(plan, "organized: true → false")

		case "details":
			if diff.FromFull == nil {
				skipped = append(skipped, "details: only a 60-char preview was recorded; can't restore original")
				continue
			}
			from = *diff.FromFull
			isNew := sameText(truncate(current.Details, 60), to)
			if diff.ToFull != nil {
				isNew = sameText(current.Details, *diff.ToFull)
			}
			if !allow(field) || !mine(field, truncate(current.Details, 60), sameText(current.Details, from), isNew) {
				continue
			}
			if strings.TrimSpace(from) == "" {
				in.clearFields = append(in.clearFields, "details")
				plan = append(plan, fmt.Sprintf("details: %q → (empty)", truncate(current.Details, 60)))
				continue
			}
			in.scene.Details = &from
			plan = append(plan, fmt.Sprintf("details: %q → %q", truncate(current.Details, 60), truncate(from, 60)))

		case "cover":
			skipped = append(skipped, "cover: original URL was never recorded; can't restore")
		}
	}

	// Sort plan/skipped lines for stable output regardless of map iteration order.
	sort.Strings(plan)
	sort.Strings(skipped)
	sort.Strings(in.kept)
	return in, plan, skipped
}

// sameText compares what a server may have trimmed.
func sameText(a, b string) bool {
	clean := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }
	return clean(a) == clean(b)
}

func sameName(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

// afterRevert is what the scene is like once in is applied, as far as an older
// entry of it depends on that.
func afterRevert(s targetScene, in revertInput) targetScene {
	set := func(dst *string, src *string) {
		if src != nil {
			*dst = *src
		}
	}
	set(&s.Title, in.scene.Title)
	set(&s.Details, in.scene.Details)
	set(&s.Date, in.scene.Date)
	if in.scene.Organized != nil {
		s.Organized = *in.scene.Organized
	}
	if in.scene.StudioID != nil {
		s.Studio = &targetEntity{ID: *in.scene.StudioID, Name: in.studioFromName}
	} else if in.studioName != "" {
		s.Studio = &targetEntity{Name: in.studioName}
	}
	for _, f := range in.clearFields {
		switch f {
		case "title":
			s.Title = ""
		case "details":
			s.Details = ""
		case "date":
			s.Date = ""
		case "studio_id":
			s.Studio = nil
		}
	}
	return s
}

// stringValue extracts a string from an `any` field that came back via JSON.
// JSON unmarshalling into `any` produces string for JSON strings, so this is
// the common case. Returns "" for nil or non-string types.
func stringValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// subtractStrings returns `from` with any element of `remove` filtered out.
// Order of `from` is preserved.
func subtractStrings(from, remove []string) []string {
	if len(remove) == 0 {
		return from
	}
	skip := make(map[string]bool, len(remove))
	for _, s := range remove {
		skip[s] = true
	}
	out := make([]string, 0, len(from))
	for _, s := range from {
		if !skip[s] {
			out = append(out, s)
		}
	}
	return out
}

// subtractIDs is identical to subtractStrings but named for readability at
// call sites that work with Stash entity IDs.
func subtractIDs(from, remove []string) []string {
	return subtractStrings(from, remove)
}

// verifyRevert drops from in every recorded tag, performer and studio ID that
// no longer belongs to an entity of the recorded name: a changelog can outlive
// its database, and a rebuilt or mirrored Stash reuses IDs for other entities.
// It returns a line for each one left alone, and one for each recorded tag or
// performer that no longer exists, which has nothing left to remove.
func verifyRevert(ctx context.Context, t pushTarget, in *revertInput) (notReverted, gone []string, err error) {
	label := t.Label()
	byID := func(get func(context.Context, string) (string, []string, bool, error)) func(string) (string, []string, bool, error) {
		return func(id string) (string, []string, bool, error) { return get(ctx, id) }
	}
	check := func(kind string, ids, names []string, find func(string) (string, []string, bool, error)) ([]string, error) {
		var keep []string
		for _, id := range ids {
			name, aliases, found, err := find(id)
			if err != nil {
				return nil, err
			}
			switch {
			case !found:
				gone = append(gone, fmt.Sprintf("%s %s (recorded as %s) no longer exists in %s; nothing to remove", kind, id, quoteNames(names), label))
			case namedAs(names, name, aliases):
				keep = append(keep, id)
			default:
				notReverted = append(notReverted, fmt.Sprintf("%s %s is now %q in %s, not %s as recorded; left on the scene",
					kind, id, name, label, quoteNames(names)))
			}
		}
		return keep, nil
	}
	if len(in.removeTagIDs) > 0 {
		if in.removeTagIDs, err = check("tag", in.removeTagIDs, in.removeTagNames, byID(t.GetTag)); err != nil {
			return notReverted, gone, err
		}
		// Never fall back to the names: they may now name other tags.
		in.removeTagNames = nil
	}
	if len(in.removePerfIDs) > 0 {
		if in.removePerfIDs, err = check("performer", in.removePerfIDs, in.removePerfNames, byID(t.GetPerformer)); err != nil {
			return notReverted, gone, err
		}
		in.removePerfNames = nil
	}
	if in.scene.StudioID != nil {
		id := *in.scene.StudioID
		name, aliases, found, err := t.GetStudio(ctx, id)
		if err != nil {
			return notReverted, gone, err
		}
		switch {
		case !found:
			in.scene.StudioID = nil
			notReverted = append(notReverted, fmt.Sprintf("studio %s (%q) no longer exists in %s; studio left as is", id, in.studioFromName, label))
		case !namedAs([]string{in.studioFromName}, name, aliases):
			in.scene.StudioID = nil
			notReverted = append(notReverted, fmt.Sprintf("studio %s is now %q in %s, not %q as recorded; studio left as is", id, name, label, in.studioFromName))
		}
	}
	return notReverted, gone, nil
}

// namedAs reports whether an entity called name, or carrying one of aliases,
// is one of the recorded names. Case is folded, as Stash does for names.
func namedAs(recorded []string, name string, aliases []string) bool {
	for _, r := range recorded {
		if r == "" {
			continue
		}
		if strings.EqualFold(r, name) {
			return true
		}
		for _, a := range aliases {
			if strings.EqualFold(r, a) {
				return true
			}
		}
	}
	return false
}

func quoteNames(names []string) string {
	if len(names) == 1 {
		return fmt.Sprintf("%q", names[0])
	}
	return fmt.Sprintf("any of %q", names)
}

// applyRevert writes one computed revert: scalars through a scene update,
// emptied fields through ClearSceneFields, and URLs, tags and performers
// through the bulk REMOVE mutations, which leave anything else on the scene
// alone and so need no fresh read of it.
func applyRevert(ctx context.Context, l *entityLookup, in revertInput, current targetScene) error {
	tagIDs := in.removeTagIDs
	if len(tagIDs) == 0 && len(in.removeTagNames) > 0 {
		ids, err := lookupIDs(in.removeTagNames, l.findTag)
		if err != nil {
			return err
		}
		tagIDs = ids
	}
	perfIDs := in.removePerfIDs
	if len(perfIDs) == 0 && len(in.removePerfNames) > 0 {
		ids, err := lookupIDs(in.removePerfNames, l.findPerformer)
		if err != nil {
			return err
		}
		perfIDs = ids
	}
	if in.studioName != "" {
		id, found, err := l.findStudio(in.studioName)
		if err != nil {
			return err
		}
		if !found {
			warning := fmt.Sprintf("studio %q no longer exists in %s, leaving the current studio", in.studioName, l.target.Label())
			fmt.Fprintln(os.Stderr, "warning: "+warning)
			l.warnings = append(l.warnings, warning)
		} else {
			in.scene.StudioID = &id
		}
	}

	if sceneUpdateHasChanges(in.scene) {
		if err := l.target.UpdateScene(ctx, in.scene); err != nil {
			return err
		}
	}
	if len(in.clearFields) > 0 {
		if err := l.target.ClearSceneFields(ctx, current.ID, in.clearFields...); err != nil {
			return err
		}
	}
	if err := l.target.RemoveSceneURLs(ctx, in.removeURLs, current.ID); err != nil {
		return err
	}
	if err := l.target.RemoveSceneTags(ctx, tagIDs, current.ID); err != nil {
		return err
	}
	return l.target.RemoveScenePerformers(ctx, perfIDs, current.ID)
}

func sceneUpdateHasChanges(u sceneUpdate) bool {
	return u.Title != nil || u.Details != nil || u.Date != nil || u.StudioID != nil || u.Organized != nil
}

func lookupIDs(names []string, find func(string) (string, bool, error)) ([]string, error) {
	var ids []string
	for _, n := range names {
		id, found, err := find(n)
		if err != nil {
			return nil, err
		}
		if found {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// resolveExistingTagIDs returns the Stash IDs for tags whose names (or
// aliases) are in the list. Names with no matching tag are dropped.
func resolveExistingTagIDs(ctx context.Context, t pushTarget, names []string) ([]string, error) {
	return lookupIDs(names, newTargetLookup(ctx, t).findTag)
}

func resolveExistingPerfIDs(ctx context.Context, t pushTarget, names []string) ([]string, error) {
	return lookupIDs(names, newTargetLookup(ctx, t).findPerformer)
}
