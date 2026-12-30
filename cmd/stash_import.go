package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/censor"
	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/mediafetch"
	"github.com/Anastylosis/FSS/match"
)

// coverHTTPClient fetches cover images. Plain and pooled: mediafetch drives
// its own retries.
var coverHTTPClient = httpx.NewClient(30 * time.Second)

var stashImportCmd = &cobra.Command{
	Use:   "import",
	Short: "Match FSS JSON scenes against Stash and push metadata",
	Long: `Match FSS JSON scenes against Stash scenes by filename, then push metadata.

Default is dry-run — shows what would change. Pass --apply to actually write to Stash.

With --torrents, the metadata comes from .torrent files instead, matched by the
name and size of each file, and only fills fields that are empty in Stash.`,
	RunE: runStashImport,
}

func init() {
	addFormatFlag(stashImportCmd)
	stashCmd.AddCommand(stashImportCmd)

	addSceneSourceFlags(stashImportCmd)
	addImportTorrentFlags(stashImportCmd)
	addPlanFlags(stashImportCmd)
	stashImportCmd.Flags().String("tag", "", "import marker tag (default from config)")
	stashImportCmd.Flags().Bool("resolution-tags", false, "add resolution tags (4K/FHD/HD Available)")
	stashImportCmd.Flags().Bool("organized", false, "set organized flag on imported scenes")
	stashImportCmd.Flags().Bool("include-stashbox", false, "also process scenes that have StashDB data")
	stashImportCmd.Flags().String("stashbox-tag", "", "tag for stashbox overrides (default from config)")
	stashImportCmd.Flags().Bool("cover", false, "set cover image from FSS thumbnail (also implicitly enabled when 'cover' is in --fields)")
	stashImportCmd.Flags().Bool("cover-allow-private", false, "allow cover URLs that resolve to private/loopback IPs (for local media servers); disabled by default to prevent SSRF when importing third-party JSON")
	stashImportCmd.Flags().Bool("apply", false, "actually write changes (default is dry-run)")
	stashImportCmd.Flags().String("performer", "", "filter Stash scenes by performer name")
	stashImportCmd.Flags().String("studio", "", "filter Stash scenes by studio name")
	stashImportCmd.Flags().String("filter", "", "filter Stash scenes by substring in file path")
	stashImportCmd.Flags().Int("top", 0, "limit number of Stash scenes to process (0 = all)")
	stashImportCmd.Flags().StringSlice("fields", nil, "only update these fields (title,details,date,urls,tags,performers,studio,cover); default: all")
}

// Why an import skipped a scene without torrents; the others are skipReasons.
const (
	skipNoStoredScene = "noStoredScene"
	skipNoFile        = "noFile"
)

func (s *importStats) skip(why string) {
	s.skipped++
	if s.skippedReasons == nil {
		s.skippedReasons = map[string]int{}
	}
	s.skippedReasons[why]++
}

type importStats struct {
	total     int
	matched   int
	updated   int
	skipped   int
	ambiguous int
	upToDate  int
	partial   int // UpdateScene succeeded but one or more Ensure*/cover calls failed
	failed    int // UpdateScene itself failed
	coverKept int // an uploaded cover left alone; not a failure

	skippedReasons map[string]int // by the skip constants

	// Only with --apply-plan.
	changed        int
	alreadyApplied int
}

// importFailure records a per-scene operation that did not complete.
// Ensure* failures inside a scene that still updates result in a "partial"
// stat; UpdateScene failures result in a "failed" stat.
type importFailure struct {
	SceneID  string
	Filename string
	Op       string // e.g. "tag", "performer", "studio", "cover", "update"
	Name     string // the name that failed (tag name, performer name, etc.); empty for "update"
	Err      error
}

type changelogEntry struct {
	// StashSceneID is the scene's id in memory for both targets; on disk a
	// Cove entry keeps it under cove_video_id instead (see sceneKey).
	StashSceneID string                        `json:"stash_scene_id,omitempty"`
	CoveVideoID  string                        `json:"cove_video_id,omitempty"`
	Timestamp    time.Time                     `json:"timestamp"`
	Filename     string                        `json:"filename"`
	MatchedTo    string                        `json:"matched_to"`
	Changes      map[string]changelogFieldDiff `json:"changes"`
	// RevertedAt is set by `stash revert` once the entry has been fully applied.
	RevertedAt *time.Time `json:"reverted_at,omitempty"`
	// Created is what the import created since the previous entry (Cove only).
	Created []changelogCreated `json:"created,omitempty"`
	// Interrupted marks an import of which it is not known what it did: Changes
	// is what it was about to do.
	Interrupted bool `json:"interrupted,omitempty"`

	index int // position in the file as loaded
}

// revertible is false for an entry that a revert can do nothing with: a cover
// cannot be put back.
func (e changelogEntry) revertible() bool {
	for field := range e.Changes {
		if field != "cover" {
			return true
		}
	}
	return false
}

type changelogFieldDiff struct {
	From  any      `json:"from,omitempty"`
	To    any      `json:"to,omitempty"`
	Added []string `json:"added,omitempty"`
	// AddedIDs are the Stash entity IDs the import actually added (tags,
	// performers); revert prefers them over the names in Added.
	AddedIDs []string `json:"added_ids,omitempty"`
	// FromID is the ID of the studio the scene had before (studio only).
	FromID string `json:"from_id,omitempty"`
	// FromFull is the whole previous value where From is a preview (details);
	// nil when it was not recorded.
	FromFull *string `json:"from_full,omitempty"`
	// ToFull is the whole new value where To is a preview, and ToID the studio
	// that was set. They tell whether someone changed the field since.
	ToFull *string `json:"to_full,omitempty"`
	ToID   string  `json:"to_id,omitempty"`
}

type importOpts struct {
	apply             bool
	setCover          bool
	coverAllowPrivate bool
	includeStashbox   bool
	organized         bool
	resolutionTags    bool
	tagName           string
	stashboxTag       string
	allowedFields     map[string]bool
	fieldsList        []string
	performer         string
	studio            string
	pathFilter        string
	top               int
	coverReplace      bool
	coveKeys          bool // changelog entries keyed cove_video_id
	partialDates      bool
	remoteTagOp       string // failure op for the remote override tag; "" is "tag (stashbox)"
	fromTorrents      bool
}

// importProfile is what a target takes from its config section and how its
// import differs: the defaults for flags left unset, among others.
type importProfile struct {
	tag, remoteTag string
	resolutionTags bool
	remoteTagOp    string
	// partialDates reads a stored YYYY or YYYY-MM date as its first day.
	partialDates bool
	coveKeys     bool
}

func stashImportProfile(c *config.Config) importProfile {
	if c == nil {
		return importProfile{}
	}
	return importProfile{tag: c.Stash.Tag, remoteTag: c.Stash.StashboxTag, resolutionTags: c.Stash.ResolutionTags}
}

type stashImportOpts struct {
	src               sourceOpts
	stash             stashOpts
	apply             bool
	cover             bool
	coverAllowPrivate bool
	includeStashbox   bool
	organized         bool
	resolutionTags    *bool // nil: flag absent, config decides
	tag               string
	stashboxTag       string
	fields            []string
	performer         string
	studio            string
	filter            string
	top               int
	coverReplace      bool      // Cove only
	prose             io.Writer // nil discards
	quiet             bool      // collect records only; skip the report sections
	torrents          importTorrentOpts
	plan              planOpts

	// Plans as values. makePlan returns one with the result of a dry run;
	// planned is one to use instead of matching, all of it or the IDs in only.
	makePlan bool
	planned  *importPlanFile
	only     []string // nil means all

	// onScene hears of each scene as soon as it is done.
	onScene func(importSceneJSON, []importFailure)
}

// stashImportOptsFrom copies flag values without validating them; prose and
// quiet are the caller's to set.
func stashImportOptsFrom(cmd *cobra.Command) stashImportOpts {
	var o stashImportOpts
	o.src = sourceOptsFrom(cmd)
	o.stash = stashOptsFrom(cmd)
	o.apply, _ = cmd.Flags().GetBool("apply")
	o.cover, _ = cmd.Flags().GetBool("cover")
	o.coverAllowPrivate, _ = cmd.Flags().GetBool("cover-allow-private")
	o.includeStashbox, _ = cmd.Flags().GetBool("include-stashbox")
	o.organized, _ = cmd.Flags().GetBool("organized")
	if cmd.Flags().Changed("resolution-tags") {
		v, _ := cmd.Flags().GetBool("resolution-tags")
		o.resolutionTags = &v
	}
	o.tag, _ = cmd.Flags().GetString("tag")
	o.stashboxTag, _ = cmd.Flags().GetString("stashbox-tag")
	o.fields, _ = cmd.Flags().GetStringSlice("fields")
	o.performer, _ = cmd.Flags().GetString("performer")
	o.studio, _ = cmd.Flags().GetString("studio")
	o.filter, _ = cmd.Flags().GetString("filter")
	o.top, _ = cmd.Flags().GetInt("top")
	o.torrents = importTorrentOptsFrom(cmd)
	o.plan = planOptsFrom(cmd, "url", "api-key", "cover-allow-private")
	return o
}

func resolveImportOpts(cmd *cobra.Command) (importOpts, error) {
	return resolveImportOptsFrom(cfg, stashImportOptsFrom(cmd))
}

func resolveImportOptsFrom(c *config.Config, in stashImportOpts) (importOpts, error) {
	return resolveImportOptsWith(stashImportProfile(c), in)
}

func resolveImportOptsWith(p importProfile, in stashImportOpts) (importOpts, error) {
	o := importOpts{
		apply:             in.apply,
		coverAllowPrivate: in.coverAllowPrivate,
		includeStashbox:   in.includeStashbox,
		organized:         in.organized,
		tagName:           in.tag,
		stashboxTag:       in.stashboxTag,
		fieldsList:        in.fields,
		performer:         in.performer,
		studio:            in.studio,
		pathFilter:        in.filter,
		top:               in.top,
		coverReplace:      in.coverReplace,
		partialDates:      p.partialDates,
		coveKeys:          p.coveKeys,
		remoteTagOp:       p.remoteTagOp,
		fromTorrents:      in.torrents.used(),
	}
	o.resolutionTags = p.resolutionTags
	if in.resolutionTags != nil {
		o.resolutionTags = *in.resolutionTags
	}
	if o.tagName == "" {
		o.tagName = p.tag
	}
	if o.stashboxTag == "" {
		o.stashboxTag = p.remoteTag
	}

	var err error
	o.allowedFields, err = parseFieldsFlag(o.fieldsList)
	if err != nil {
		return o, err
	}
	o.setCover = resolveCoverEnabled(in.cover, o.allowedFields)
	return o, nil
}

func loadFSSIndexFrom(c *config.Config, src sourceOpts, w io.Writer) (*match.SceneIndex, error) {
	scenes, _, err := loadScenesTo(c, src, w)
	if err != nil {
		return nil, err
	}
	return match.BuildIndex(scenes), nil
}

// changelogDir is where the stashbox changelog is written and where
// `fss stash revert` looks for it. It is deliberately independent of where
// scenes were loaded from: with --db there is no scene directory, but the
// changelog still needs the same stable home revert expects.
func changelogDir(cmd *cobra.Command) string {
	dir, _ := cmd.Flags().GetString("dir")
	return changelogDirFor(cfg, dir)
}

func changelogDirFor(c *config.Config, dir string) string {
	if dir != "" {
		return dir
	}
	if c != nil {
		return c.OutDir
	}
	return "."
}

func queryStashScenes(ctx context.Context, t pushTarget, o importOpts, w io.Writer) ([]targetScene, error) {
	filter := sceneFilter{
		PerformerName: o.performer,
		StudioName:    o.studio,
		PathContains:  o.pathFilter,
	}
	if !o.includeStashbox {
		unmatched := false
		filter.HasExternalID = &unmatched
	}

	label, noun := t.Label(), t.Noun()
	_, _ = fmt.Fprintf(w, "Querying %s %s...", label, noun)
	scenes, _, err := t.ListScenes(ctx, filter, o.top, func(fetched, total int) {
		_, _ = fmt.Fprintf(w, "\rQuerying %s %s... %d / %d", label, noun, fetched, total)
	})
	_, _ = fmt.Fprintln(w)
	if err != nil {
		// A filter naming something the server does not have is a user error
		// worth stating plainly — it used to look identical to "nothing matched".
		var unknown *unknownFilterNameError
		if errors.As(err, &unknown) {
			return nil, withCode(codeInvalidArgs, fmt.Errorf("%w (%s matches names exactly — check spelling and trailing spaces)", err, label))
		}
		return nil, fmt.Errorf("querying %s %s: %w", strings.ToLower(label), noun, err)
	}
	_, _ = fmt.Fprintf(w, "Found %d %s %s to process\n", len(scenes), label, noun)
	return scenes, nil
}

func diffScene(ss targetScene, merged match.MergedScene, o importOpts) (map[string]changelogFieldDiff, []string, []string) {
	allTags := append([]string(nil), merged.Tags...)
	allTags = append(allTags, merged.Categories...)
	allTags = append(allTags, o.tagName)
	if ss.HasExternalID {
		allTags = append(allTags, o.stashboxTag)
	}
	if o.resolutionTags {
		allTags = append(allTags, match.ResolutionTags(merged.Width)...)
	}
	allTags = dedupNames(allTags)

	mergedURLs := match.MergeStrings(ss.URLs, merged.URLs)

	changes := buildChanges(ss, merged, mergedURLs, allTags, o.setCover, o.organized)
	if o.partialDates && partialDateCovers(ss.Date, merged.Date) {
		delete(changes, "date")
	}
	if coverKept(ss, merged, o) {
		delete(changes, "cover")
	}
	if o.allowedFields != nil {
		for field := range changes {
			if !o.allowedFields[field] {
				delete(changes, field)
			}
		}
	}
	return changes, allTags, mergedURLs
}

// sceneResult is what applyScene wrote beyond the failures: the URLs and
// entity IDs it added to the scene, for the changelog. The name slices pair
// with the ID slices by index.
type sceneResult struct {
	failures       []importFailure
	addedURLs      []string
	addedTagIDs    []string
	addedTagNames  []string
	addedPerfIDs   []string
	addedPerfNames []string
	studioID       string // the one set, or ""
}

func applyScene(ctx context.Context, l *entityLookup, ss targetScene, merged match.MergedScene,
	allTags []string, mergedURLs []string, importTagID string, o importOpts,
) (sceneResult, error) {
	filename := stashFilename(ss)
	mark := len(l.created)
	input := sceneUpdate{ID: ss.ID}
	var sceneFailures []importFailure
	hasStashbox := ss.HasExternalID

	if fieldAllowed(o.allowedFields, "title") && !titleKept(ss, merged) {
		input.Title = strPtr(merged.Title)
	}
	if fieldAllowed(o.allowedFields, "details") && merged.Description != "" {
		input.Details = strPtr(merged.Description)
	}
	if fieldAllowed(o.allowedFields, "date") && !merged.Date.IsZero() && (!o.partialDates || !partialDateCovers(ss.Date, merged.Date)) {
		d := merged.Date.Format("2006-01-02")
		input.Date = &d
	}
	var addURLs, addTagIDs, addPerfIDs []string
	tagName, perfName := map[string]string{}, map[string]string{}
	named := func(m map[string]string, id, name string) {
		if _, ok := m[id]; !ok {
			m[id] = name
		}
	}
	if fieldAllowed(o.allowedFields, "urls") {
		addURLs = diffStrings(ss.URLs, mergedURLs)
	}
	if fieldAllowed(o.allowedFields, "tags") {
		tagIDs := []string{importTagID}
		named(tagName, importTagID, o.tagName)
		if hasStashbox {
			sbTagID, tagErr := l.ensureTag(o.stashboxTag)
			if tagErr != nil {
				op := o.remoteTagOp
				if op == "" {
					op = "tag (stashbox)"
				}
				sceneFailures = append(sceneFailures, importFailure{
					SceneID: ss.ID, Filename: filename, Op: op, Name: o.stashboxTag, Err: tagErr,
				})
			} else {
				tagIDs = append(tagIDs, sbTagID)
				named(tagName, sbTagID, o.stashboxTag)
			}
		}
		for _, t := range allTags {
			tid, tagErr := l.ensureTag(t)
			if tagErr != nil {
				sceneFailures = append(sceneFailures, importFailure{
					SceneID: ss.ID, Filename: filename, Op: "tag", Name: t, Err: tagErr,
				})
				continue
			}
			tagIDs = append(tagIDs, tid)
			named(tagName, tid, t)
		}
		addTagIDs = subtractIDs(dedup(tagIDs), ss.TagIDs())
	}
	if fieldAllowed(o.allowedFields, "performers") {
		var perfIDs []string
		for _, p := range merged.Performers {
			pid, perfErr := l.ensurePerformer(p)
			if perfErr != nil {
				sceneFailures = append(sceneFailures, importFailure{
					SceneID: ss.ID, Filename: filename, Op: "performer", Name: p, Err: perfErr,
				})
				continue
			}
			perfIDs = append(perfIDs, pid)
			named(perfName, pid, p)
		}
		addPerfIDs = subtractIDs(dedup(perfIDs), ss.PerformerIDs())
	}
	if fieldAllowed(o.allowedFields, "studio") && merged.Studio != "" && !keepStashboxStudio(ss) {
		sid, studioErr := l.ensureStudio(merged.Studio)
		if studioErr != nil {
			sceneFailures = append(sceneFailures, importFailure{
				SceneID: ss.ID, Filename: filename, Op: "studio", Name: merged.Studio, Err: studioErr,
			})
		} else {
			input.StudioID = &sid
		}
	}
	if o.organized && fieldAllowed(o.allowedFields, "organized") {
		input.Organized = &o.organized
	}
	if fieldAllowed(o.allowedFields, "cover") && o.setCover && merged.Thumbnail != "" && !coverKept(ss, merged, o) {
		var coverData string
		link := merged.Thumbnail
		if o.fromTorrents {
			link, _, _ = strings.Cut(link, "#") // never sent, but it would be logged
		}
		coverErr := errors.New("the URL signature has expired")
		// DataURI would advise to scrape the studio again.
		if !o.fromTorrents || !mediafetch.Expired(merged.Thumbnail, time.Now()) {
			coverData, coverErr = mediafetch.DataURI(ctx, coverHTTPClient, link, o.coverAllowPrivate)
		}
		if o.fromTorrents {
			coverErr = mediafetch.HideURL(coverErr, link)
		}
		if coverErr != nil {
			sceneFailures = append(sceneFailures, importFailure{
				SceneID: ss.ID, Filename: filename, Op: "cover", Name: shownCover(merged, o), Err: coverErr,
			})
		} else {
			input.CoverImage = &coverData
		}
	}

	if sceneUpdateHasWrites(input) {
		if err := l.target.UpdateScene(ctx, input); err != nil {
			var coverErr *coverUploadError
			if errors.As(err, &coverErr) {
				sceneFailures = append(sceneFailures, importFailure{
					SceneID: ss.ID, Filename: filename, Op: "cover", Name: shownCover(merged, o), Err: coverErr.err,
				})
			} else if applied, verr := l.updateOutcome(ss, err, input, mark); !applied {
				return sceneResult{}, verr
			} else if pending := (*coverPendingError)(nil); errors.As(err, &pending) {
				sceneFailures = append(sceneFailures, importFailure{
					SceneID: ss.ID, Filename: filename, Op: "cover", Name: shownCover(merged, o),
					Err: errors.New("not uploaded: the update's outcome had to be verified first; re-run with --cover"),
				})
			}
		}
	}

	// Tags, performers and URLs are added, never replaced, so what a user
	// added in Stash since the scan survives.
	res := l.addToScene(ctx, ss.ID, filename, sceneAdds{
		urls: addURLs, tagIDs: addTagIDs, perfIDs: addPerfIDs, tagName: tagName, perfName: perfName,
	}, mark)
	res.failures = append(sceneFailures, res.failures...)
	if input.StudioID != nil {
		res.studioID = *input.StudioID
	}
	return res, nil
}

// shownCover is the cover link as it may be printed: a torrent's can hold a
// token of the user.
func shownCover(merged match.MergedScene, o importOpts) string {
	if o.fromTorrents {
		return mediafetch.ShownURL(merged.Thumbnail)
	}
	return merged.Thumbnail
}

// coverKept reports a cover left alone on purpose: the scene already has an
// uploaded one, which an upload would destroy for good.
func coverKept(ss targetScene, merged match.MergedScene, o importOpts) bool {
	return ss.HasCover && !o.coverReplace && o.setCover && merged.Thumbnail != "" && fieldAllowed(o.allowedFields, "cover")
}

// partialDateCovers reports whether a stored YYYY or YYYY-MM date already says
// d: the merge took it as the first day of its period and won, so writing d
// would only invent precision.
func partialDateCovers(stored string, d time.Time) bool {
	if len(stored) == len("2006-01-02") || d.IsZero() {
		return false
	}
	t, ok := parseTargetDate(stored, true)
	return ok && t.Equal(d)
}

// parseTargetDate reads a stored date; with partial, YYYY and YYYY-MM count as
// the first day of the period.
func parseTargetDate(s string, partial bool) (time.Time, bool) {
	layouts := []string{"2006-01-02"}
	if partial {
		layouts = append(layouts, "2006-01", "2006")
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// sceneAdds is what step 2 of applyScene means to add, with the name each ID
// was resolved from.
type sceneAdds struct {
	urls, tagIDs, perfIDs []string
	tagName, perfName     map[string]string
}

// readBackTimeout bounds a read-back that runs after the run was cancelled.
const readBackTimeout = 30 * time.Second

// addToScene adds URLs, tags and performers and returns what it put on the
// scene. The lists are first narrowed by a fresh read, so something the user
// added in Stash since the scan is not claimed as the import's; a call that
// failed without a definite refusal is settled by reading the scene back.
func (l *entityLookup) addToScene(ctx context.Context, sceneID, filename string, a sceneAdds, mark int) sceneResult {
	var res sceneResult
	if len(a.urls)+len(a.tagIDs)+len(a.perfIDs) == 0 {
		return res
	}
	created := l.createdKeys(mark)
	fail := func(op string, items []string, nameOf map[string]string, err error) {
		for _, it := range items {
			name, ferr := it, err
			if nameOf != nil {
				name = nameOf[it]
				if created[op+"\x00"+it] {
					ferr = fmt.Errorf("%w (%s %q was created for this scene and has been left in %s)", err, op, name, l.target.Label())
				}
			}
			res.failures = append(res.failures, importFailure{SceneID: sceneID, Filename: filename, Op: op, Name: name, Err: ferr})
		}
	}

	cur, err := readScene(ctx, l.target, sceneID)
	if err != nil {
		err = fmt.Errorf("nothing added: re-reading the scene first: %w", err)
		fail("urls", a.urls, nil, err)
		fail("tag", a.tagIDs, a.tagName, err)
		fail("performer", a.perfIDs, a.perfName, err)
		return res
	}
	urls := diffStrings(cur.URLs, a.urls)
	tagIDs := subtractIDs(a.tagIDs, cur.TagIDs())
	perfIDs := subtractIDs(a.perfIDs, cur.PerformerIDs())

	urlErr := l.target.AddSceneURLs(ctx, urls, sceneID)
	tagErr := l.target.AddSceneTags(ctx, tagIDs, sceneID)
	perfErr := l.target.AddScenePerformers(ctx, perfIDs, sceneID)

	var after targetScene
	var afterErr error
	if l.uncertainOutcome(urlErr) || l.uncertainOutcome(tagErr) || l.uncertainOutcome(perfErr) {
		after, afterErr = l.readBack(ctx, sceneID, func(s targetScene) bool {
			return (!l.uncertainOutcome(urlErr) || len(diffStrings(s.URLs, urls)) == 0) &&
				(!l.uncertainOutcome(tagErr) || len(subtractIDs(tagIDs, s.TagIDs())) == 0) &&
				(!l.uncertainOutcome(perfErr) || len(subtractIDs(perfIDs, s.PerformerIDs())) == 0)
		})
	}
	settle := func(what string, items []string, callErr error, have func(targetScene) []string) (landed, missing []string, err error) {
		switch {
		case callErr == nil:
			return items, nil, nil
		case !l.uncertainOutcome(callErr):
			return nil, items, callErr
		case afterErr != nil:
			return nil, items, fmt.Errorf("%w (outcome unknown: reading the scene back failed: %w; if it was added it is not in the changelog, so revert will not remove it)", callErr, afterErr)
		}
		present := idSet(have(after))
		for _, it := range items {
			if present[it] {
				landed = append(landed, it)
			} else {
				missing = append(missing, it)
			}
		}
		if len(missing) > 0 {
			if ctx.Err() != nil {
				callErr = fmt.Errorf("%w (outcome unknown: if %s still adds it, it is not in the changelog, so revert will not remove it)", callErr, l.target.Label())
			}
			return landed, missing, callErr
		}
		fmt.Fprintf(os.Stderr, "warning: adding %s to scene %s reported %v, but %s applied it\n", what, sceneID, callErr, l.target.Label())
		return landed, nil, nil
	}

	var missing []string
	res.addedURLs, missing, err = settle("urls", urls, urlErr, func(s targetScene) []string { return s.URLs })
	fail("urls", missing, nil, err)
	res.addedTagIDs, missing, err = settle("tags", tagIDs, tagErr, func(s targetScene) []string { return s.TagIDs() })
	fail("tag", missing, a.tagName, err)
	res.addedPerfIDs, missing, err = settle("performers", perfIDs, perfErr, func(s targetScene) []string { return s.PerformerIDs() })
	fail("performer", missing, a.perfName, err)
	for _, id := range res.addedTagIDs {
		res.addedTagNames = append(res.addedTagNames, a.tagName[id])
	}
	for _, id := range res.addedPerfIDs {
		res.addedPerfNames = append(res.addedPerfNames, a.perfName[id])
	}
	return res
}

// uncertainOutcome is true for an error after which the write may or may not
// have landed.
func (l *entityLookup) uncertainOutcome(err error) bool {
	return err != nil && !l.target.DefiniteRefusal(err)
}

func readScene(ctx context.Context, t pushTarget, id string) (targetScene, error) {
	s, found, err := t.GetScene(ctx, id)
	if err == nil && !found {
		err = fmt.Errorf("the scene is no longer in %s", t.Label())
	}
	return s, err
}

// createdKeys returns "kind\x00id" for every entity created since mark.
func (l *entityLookup) createdKeys(mark int) map[string]bool {
	out := map[string]bool{}
	for _, e := range l.created[mark:] {
		out[e.kind+"\x00"+e.id] = true
	}
	return out
}

// sceneUpdateHasWrites reports whether the update sets anything besides the
// ID; tags, performers and URLs go through the additive calls instead.
func sceneUpdateHasWrites(u sceneUpdate) bool {
	return u.Title != nil || u.Details != nil || u.Date != nil || u.StudioID != nil ||
		u.Organized != nil || u.CoverImage != nil
}

// updateOutcome decides what a failed UpdateScene means. A GraphQL or 4xx
// answer is a definite refusal: the entities created for this scene are rolled
// back. Anything else (timeout, reset, 5xx from a proxy) may have been applied,
// so the scene is read back, and entities are removed only when the update is
// verifiably absent, which it never is after a cancel. It returns applied=true when Stash did apply the update.
func (l *entityLookup) updateOutcome(ss targetScene, updateErr error, in sceneUpdate, mark int) (applied bool, err error) {
	sceneID := ss.ID
	if l.target.DefiniteRefusal(updateErr) {
		l.rollbackCreated(mark)
		return false, updateErr
	}
	cur, ferr := l.readBack(l.ctx, sceneID, func(cur targetScene) bool {
		verified, checked := updateApplied(in, ss, cur)
		return verified || !checked
	})
	if ferr == nil {
		if verified, checked := updateApplied(in, ss, cur); checked {
			if verified {
				fmt.Fprintf(os.Stderr, "warning: updating scene %s reported %v, but %s applied it\n", sceneID, updateErr, l.target.Label())
				return true, nil
			}
			if l.ctx.Err() == nil {
				l.rollbackCreated(mark)
				return false, updateErr
			}
		}
	}
	return false, &unknownOutcomeError{fmt.Errorf("%w (outcome unknown: not rolled back, so %s created for this scene were left in %s)", updateErr, l.createdSince(mark), l.target.Label())}
}

// unknownOutcomeError is a failed update that the server may still have
// applied, or may yet apply.
type unknownOutcomeError struct{ err error }

func (e *unknownOutcomeError) Error() string { return e.err.Error() }
func (e *unknownOutcomeError) Unwrap() error { return e.err }

// cancelledWaits are the pauses between the read-backs of a cancelled run: the
// server may still be working on the request it was cut off from.
var cancelledWaits = []time.Duration{200 * time.Millisecond, 300 * time.Millisecond, 500 * time.Millisecond, time.Second, time.Second}

// readBack reads a scene after a write without a clear answer, also when ctx
// was cancelled. It then reads again until landed.
func (l *entityLookup) readBack(ctx context.Context, sceneID string, landed func(targetScene) bool) (targetScene, error) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), readBackTimeout)
	defer cancel()
	s, err := readScene(rctx, l.target, sceneID)
	for _, wait := range cancelledWaits {
		if ctx.Err() == nil || err == nil && landed(s) {
			break
		}
		time.Sleep(wait)
		s, err = readScene(rctx, l.target, sceneID)
	}
	return s, err
}

func (l *entityLookup) createdSince(mark int) string {
	if len(l.created) <= mark {
		return "nothing"
	}
	parts := make([]string, 0, len(l.created)-mark)
	for _, e := range l.created[mark:] {
		parts = append(parts, fmt.Sprintf("%s %q", e.kind, e.name))
	}
	return strings.Join(parts, ", ")
}

// updateApplied compares the fields the update changed from the scanned scene
// with the scene as Stash holds it now. A field the update set to the value it
// already had proves nothing, so checked is false when no changed field can be
// compared (a cover image alone), in which case applied says nothing.
func updateApplied(in sceneUpdate, scanned, cur targetScene) (applied, checked bool) {
	applied = true
	check := func(want *string, before, now string) {
		if want != nil && *want != before {
			checked = true
			applied = applied && *want == now
		}
	}
	check(in.Title, scanned.Title, cur.Title)
	check(in.Details, scanned.Details, cur.Details)
	check(in.Date, scanned.Date, cur.Date)
	check(in.StudioID, studioID(scanned), studioID(cur))
	if in.Organized != nil && *in.Organized != scanned.Organized {
		checked = true
		applied = applied && *in.Organized == cur.Organized
	}
	return applied, checked
}

func studioID(s targetScene) string {
	if s.Studio == nil {
		return ""
	}
	return s.Studio.ID
}

func runStashImport(cmd *cobra.Command, _ []string) error {
	parent := cmd.Context()
	if parent == nil {
		parent = context.Background()
	}
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()

	o := stashImportOptsFrom(cmd)
	o.prose = importProse(cmd)
	o.quiet = jsonMode(cmd)
	res, err := stashImportCore(ctx, cfg, o)
	if !jsonMode(cmd) {
		return err
	}
	if res == nil {
		return emitJSON(cmd, nil, err)
	}
	return emitJSON(cmd, res, err)
}

// importProse is where the import's running commentary goes. Under --format
// json the result carries the same facts, so it is dropped rather than
// interleaved with the document on stdout.
func importProse(cmd *cobra.Command) io.Writer {
	if jsonMode(cmd) {
		return io.Discard
	}
	return os.Stdout
}

func stashImportCore(ctx context.Context, c *config.Config, in stashImportOpts) (*importResultJSON, error) {
	return importCore(ctx, c, pushDest{
		target:      newStashTargetFor(c, in.stash),
		clDir:       changelogDirFor(c, in.src.dir),
		clName:      stashChangelogName,
		clLabel:     "stashbox changelog",
		unreachable: codeStashUnreachable,
		profile:     stashImportProfile(c),
		command:     "stash import",
		server:      stashURLFor(c, in.stash),
	}, in)
}

// pushDest is where an import pushes to and what differs per target.
type pushDest struct {
	target        pushTarget
	clDir, clName string
	clLabel       string // names the changelog in errors
	unreachable   string // JSON error code for a failed ping
	profile       importProfile
	command       string // names the kind of a saved plan
	server        string // the address, which a saved plan is bound to
}

// connectTarget checks that the server answers. unreachable is the JSON error
// code for when it does not.
func connectTarget(ctx context.Context, target pushTarget, unreachable string, w io.Writer) error {
	if err := target.Ping(ctx); err != nil {
		code := unreachable
		if errors.Is(err, errCoveToken) {
			code = codeConfig // the server answered; the token is the problem
		}
		return withCode(code, fmt.Errorf("connecting to %s: %w", strings.ToLower(target.Label()), err))
	}
	_, _ = fmt.Fprintln(w, "Connected to "+target.Label())
	return nil
}

// importCore runs an import against any push target.
func importCore(ctx context.Context, c *config.Config, d pushDest, in stashImportOpts) (*importResultJSON, error) {
	w := in.prose
	if w == nil {
		w = io.Discard
	}
	if err := in.plan.check(d.command, in.apply); err != nil {
		return nil, err
	}
	if in.plan.applying() {
		in.planned, in.only = &importPlanFile{}, in.plan.only
		if err := readPlan(in.plan.apply, d.command, in.planned); err != nil {
			return nil, err
		}
	}
	in.makePlan = in.makePlan || in.plan.saving()
	res, err := runImportCore(ctx, c, d, in, w)
	if res != nil && res.Plan != nil {
		res.Plan.Path = in.plan.apply
	}
	if err != nil || !in.plan.saving() {
		return res, err
	}
	if err := writePlan(in.plan.save, d.command, res.madePlan, &importPlanFile{}); err != nil {
		return res, err
	}
	res.Plan.Path = in.plan.save
	if !in.quiet {
		_, _ = fmt.Fprintf(w, "Plan saved to %s: %d %s to change. Apply it with --apply-plan and --apply.\n", in.plan.save, res.Plan.Entries, d.target.Noun())
	}
	return res, nil
}

// runImportCore is an import without plan files.
func runImportCore(ctx context.Context, c *config.Config, d pushDest, in stashImportOpts, w io.Writer) (*importResultJSON, error) {
	target := d.target
	if in.makePlan && (in.apply || in.planned != nil) {
		return nil, withCode(codeInvalidArgs, errors.New("a plan is made by a dry run that matches"))
	}
	if in.planned != nil {
		return applyImportPlan(ctx, c, d, in, w)
	}
	if err := checkImportTorrentFlags(in); err != nil {
		return nil, withCode(codeInvalidArgs, err)
	}

	if err := connectTarget(ctx, target, d.unreachable, w); err != nil {
		return nil, err
	}

	var idx *match.SceneIndex
	var err error
	if !in.torrents.used() {
		if idx, err = loadFSSIndexFrom(c, in.src, w); err != nil {
			return nil, err
		}
	}

	o, err := resolveImportOptsWith(d.profile, in)
	if err != nil {
		return nil, withCode(codeInvalidArgs, err)
	}
	var saving *importPlanFile
	if in.makePlan {
		if saving, err = newImportPlan(c, d, in, o); err != nil {
			return nil, err
		}
	}
	var tor *torrentImport
	if o.fromTorrents {
		if in.resolutionTags != nil && *in.resolutionTags && !namesSource(in.src) {
			fmt.Fprintln(os.Stderr, "warning: --resolution-tags has no effect with --torrents: a torrent does not say the resolution")
		}
		if tor, err = loadTorrentImport(ctx, c, target, o, in, w); err != nil {
			return nil, interruptedOr(ctx, err)
		}
	}

	scenes, err := queryStashScenes(ctx, target, o, w)
	if err != nil {
		if o.fromTorrents {
			err = interruptedOr(ctx, err)
		}
		return nil, err
	}

	run := newImportRun(ctx, d, in, o, len(scenes), w)
	run.idx, run.tor, run.lookup.foldNames = idx, tor, tor != nil
	if saving != nil {
		run.saver = &importPlanSaver{}
	}
	res, err := run.execute(ctx, d, func(i int) { run.one(ctx, scenes[i]) })
	if saving == nil || err != nil {
		return res, err
	}
	if ctx.Err() != nil {
		return res, &exitError{code: ExitInterrupted, err: errors.New("interrupted: no plan was made")}
	}
	saving.Entries = append(saving.Entries, run.saver.entries...)
	res.madePlan, res.Plan = saving, saving.info(len(saving.Entries))
	return res, nil
}

func newImportRun(ctx context.Context, d pushDest, in stashImportOpts, o importOpts, total int, w io.Writer) *importRun {
	return &importRun{
		o: o, lookup: newTargetLookup(ctx, d.target), clw: &changelogWriter{dir: d.clDir, name: d.clName},
		stats: importStats{total: total}, w: w, quiet: in.quiet, onScene: in.onScene,
	}
}

// execute calls each for every scene, finishes the changelog and reports.
func (r *importRun) execute(ctx context.Context, d pushDest, each func(i int)) (*importResultJSON, error) {
	target, o, w, clw := d.target, r.o, r.w, r.clw
	if !o.apply {
		_, _ = fmt.Fprint(w, "\n--- DRY RUN (pass --apply to write changes) ---\n")
		if o.allowedFields != nil {
			_, _ = fmt.Fprintf(w, "Fields: %s\n", strings.Join(o.fieldsList, ", "))
		}
		_, _ = fmt.Fprintln(w)
	}

	defer func() { _ = clw.flush(ctx) }()
	for i := range r.stats.total {
		if ctx.Err() != nil || r.markerErr != nil || r.clErr != nil {
			break
		}
		records, failures := len(r.records), len(r.failures)
		each(i)
		if r.onScene != nil {
			for _, rec := range r.records[records:] {
				r.onScene(rec, r.failures[failures:])
			}
		}
	}
	r.dropUnusedMarker()
	r.journalLeftovers(ctx)
	stats, failures, tor := r.stats, r.failures, r.tor

	if err := clw.flush(ctx); err != nil && r.clErr == nil {
		r.clErr = err
	}
	if r.clErr != nil {
		return r.result(), r.changelogError(d, stats)
	}

	if r.markerErr != nil {
		var res *importResultJSON
		if stats.updated > 0 {
			res = r.result()
		}
		return res, interruptedOr(ctx, fmt.Errorf("ensuring import tag %q: %w", o.tagName, r.markerErr))
	}

	if !r.quiet {
		if o.apply {
			printFailureSummaryFor(singular(target), failures)
		} else {
			if r.fromPlan != nil {
				printFailureSummaryFor(singular(target), failures)
			}
			printWouldCreateSummaryTo(w, r.lookup)
		}
		printImportSummary(w, o.apply, stats)
		switch {
		case stats.coverKept > 0 && tor != nil:
			_, _ = fmt.Fprintf(w, "Covers kept: %d\n", stats.coverKept)
		case stats.coverKept > 0:
			_, _ = fmt.Fprintf(w, "Covers kept: %d already uploaded (--cover-replace replaces them)\n", stats.coverKept)
		}
		if tor != nil {
			tor.printSummary(w, target.Label())
		}
		if r.fromPlan != nil {
			_, _ = fmt.Fprintf(w, "Plan: %d already applied, %d changed since and left alone\n", stats.alreadyApplied, stats.changed)
		}
	}
	if (o.apply || tor != nil || r.fromPlan != nil) && ctx.Err() != nil {
		return r.result(), &exitError{code: ExitInterrupted, err: errors.New("interrupted"), reported: true}
	}
	if o.apply && stats.failed+stats.partial > 0 {
		return r.result(), &exitError{code: ExitFailure, err: withCode(codeError, applyFailureError(stats)), reported: true}
	}
	return r.result(), nil
}

// interruptedOr returns err, or the error of an interrupted run if ctx ended.
func interruptedOr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return &exitError{code: ExitInterrupted, err: errors.New("interrupted")}
	}
	return err
}

// applyFailureError says why an --apply run exits 1. The Done line has
// already printed, so the message only names the counts.
func applyFailureError(stats importStats) error {
	switch {
	case stats.failed > 0 && stats.partial > 0:
		return fmt.Errorf("%d scene(s) failed to import and %d only partly", stats.failed, stats.partial)
	case stats.failed > 0:
		return fmt.Errorf("%d scene(s) failed to import", stats.failed)
	}
	return fmt.Errorf("%d scene(s) only partly imported", stats.partial)
}

func printImportSummary(w io.Writer, apply bool, stats importStats) {
	_, _ = fmt.Fprintln(w)
	if apply {
		_, _ = fmt.Fprintf(w, "Done: %d matched, %d updated, %d partial, %d failed, %d already up-to-date, %d skipped, %d ambiguous\n",
			stats.matched, stats.updated, stats.partial, stats.failed, stats.upToDate, stats.skipped, stats.ambiguous)
	} else {
		_, _ = fmt.Fprintf(w, "Dry-run: %d would match, %d already up-to-date, %d skipped, %d ambiguous\n",
			stats.matched, stats.upToDate, stats.skipped, stats.ambiguous)
	}
}

// importRun carries the state one stash import accumulates across scenes.
type importRun struct {
	journaled   int             // how many of lookup.created the changelog already has
	unjournaled *changelogEntry // the last applied scene without an entry
	o           importOpts
	idx         *match.SceneIndex // nil with tor
	tor         *torrentImport    // nil without torrents
	lookup      *entityLookup
	clw         *changelogWriter
	clErr       error // the changelog could not be written: the run stops
	markerErr   error // the import marker could not be created: the run stops
	markerMade  bool  // by this run
	unsure      bool  // an update may have landed after all
	stats       importStats
	failures    []importFailure
	w           io.Writer
	quiet       bool // --format json: no prose, collect records
	records     []importSceneJSON
	onScene     func(importSceneJSON, []importFailure) // may be nil

	saver    *importPlanSaver // nil without --save-plan
	fromPlan *planApplier     // nil without --apply-plan
	planInfo *planInfoJSON    // of the applied plan
}

// changelogError says what a run did that stopped because the changelog could
// not be written.
func (r *importRun) changelogError(d pushDest, stats importStats) error {
	switch {
	case stats.updated+stats.failed == 0:
		return errNothingDone{withCode(codeError, fmt.Errorf("%s not written: %w (nothing was changed, since it could not be undone)", d.clLabel, r.clErr))}
	case len(r.clw.pending) > 0:
		return withCode(codeError, fmt.Errorf("%s not written: %w (the import stopped; what the last scene got is recorded only as it was planned)", d.clLabel, r.clErr))
	default:
		return withCode(codeError, fmt.Errorf("%s not written: %w (the import stopped; what it did is recorded, in %s or in the journal beside it)", d.clLabel, r.clErr, r.clw.name))
	}
}

// one matches, merges and diffs a single Stash scene, then either prints the
// dry-run plan or applies it and records the changelog entry.
func (r *importRun) one(ctx context.Context, ss targetScene) {
	if r.tor != nil {
		r.oneTorrent(ctx, ss)
		return
	}
	filename := stashFilename(ss)
	if filename == "" {
		r.stats.skip(skipNoFile)
		return
	}

	var fileDuration float64
	if pf := ss.PrimaryFile(); pf != nil {
		fileDuration = pf.Duration
	}
	result := r.idx.Match(filename, fileDuration)

	switch result.Confidence {
	case match.MatchNone:
		r.stats.skip(skipNoStoredScene)
		return
	case match.MatchAmbiguous:
		r.stats.ambiguous++
		_, _ = fmt.Fprintf(r.w, "  AMBIGUOUS  %-50s  →  %d candidates, skipped\n", truncate(filename, 50), result.Candidates)
		printCandidates(r.w, result.Undecided)
		_, _ = fmt.Fprintln(r.w)
		r.records = append(r.records, importSceneJSON{
			StashSceneID: ss.ID, Filename: filename, Status: "ambiguous", Candidates: result.Candidates,
			CandidateScenes: candidateScenes(result.Undecided),
		})
		return
	}

	existingDate, _ := parseTargetDate(ss.Date, r.o.partialDates)

	merged := match.MergeScenes(result.Scenes, existingDate)
	sites := strings.Join(merged.Sites, " + ")
	_, _ = fmt.Fprintf(r.w, "  %-10s %-50s  →  %q (%s)\n", result.Confidence, truncate(filename, 50), merged.Title, sites)
	_, _ = fmt.Fprintf(r.w, "           %s\n", r.lookup.target.SceneURL(ss.ID))

	kept := coverKept(ss, merged, r.o)
	if kept {
		r.stats.coverKept++
		_, _ = fmt.Fprintf(r.w, "    cover kept: already uploaded (--cover-replace replaces it, and %s deletes the old one)\n", r.lookup.target.Label())
	}
	changes, allTags, mergedURLs := diffScene(ss, merged, r.o)
	changes = dropAlreadyPresent(changes, ss, r.lookup)
	if len(changes) == 0 {
		r.stats.upToDate++
		return
	}

	r.stats.matched++
	rec := newSceneRecord(ss.ID, filename, merged, changes)
	rec.CoverKept = kept
	r.push(ctx, pushPlan{ss: ss, merged: merged, changes: changes, allTags: allTags, mergedURLs: mergedURLs, rec: rec, o: r.o})
}

// pushPlan is what to change on one scene. Its o may allow fewer fields than
// the run's.
type pushPlan struct {
	ss                  targetScene
	merged              match.MergedScene
	changes             map[string]changelogFieldDiff
	allTags, mergedURLs []string
	rec                 importSceneJSON
	o                   importOpts
	failures            []importFailure // from planning
	torrentCover        bool            // the cover link comes from a torrent
}

// push prints the plan of a dry run, or applies it and records the changelog
// entry.
func (r *importRun) push(ctx context.Context, p pushPlan) {
	ss, merged, changes, allTags, rec := p.ss, p.merged, p.changes, p.allTags, p.rec
	filename := rec.Filename
	if !r.o.apply {
		rec.Status = "wouldUpdate"
		r.records = append(r.records, rec)
		printFieldChanges(r.w, changes)
		if !r.quiet {
			printMergeConflicts(r.w, merged, r.lookup.target.Label())
		}
		note := func(op, name string, err error) {
			if err != nil && r.tor != nil {
				r.failures = append(r.failures, importFailure{SceneID: ss.ID, Filename: filename, Op: op, Name: name, Err: err})
			}
		}
		if fieldAllowed(p.o.allowedFields, "tags") {
			for _, t := range allTags {
				note("tag", t, r.lookup.checkTag(t))
			}
		}
		if fieldAllowed(p.o.allowedFields, "performers") {
			for _, name := range merged.Performers {
				note("performer", name, r.lookup.checkPerformer(name))
			}
		}
		if fieldAllowed(p.o.allowedFields, "studio") && merged.Studio != "" && !keepStashboxStudio(ss) {
			note("studio", merged.Studio, r.lookup.checkStudio(merged.Studio))
		}
		if r.saver != nil {
			r.records[len(r.records)-1].NotInPlan = r.saver.add(r, p)
		}
		_, _ = fmt.Fprintln(r.w)
		return
	}

	planned := wholeValues(changes, ss, merged, "")
	if fieldAllowed(p.o.allowedFields, "tags") {
		// The markers are not part of the shown changes.
		d := planned["tags"]
		markers := []string{r.o.tagName}
		if ss.HasExternalID {
			markers = append(markers, r.o.stashboxTag)
		}
		for _, name := range markers {
			if !slices.ContainsFunc(ss.Tags, func(t targetEntity) bool { return sameName(t.Name, name) }) {
				d.Added = append(slices.Clone(d.Added), name)
			}
		}
		if len(d.Added) > 0 {
			planned["tags"] = d
		}
	}
	if e := r.entry(ss.ID, filename, rec.MatchedTo, planned); e.revertible() {
		if r.clErr = r.clw.intend(ctx, e); r.clErr != nil {
			return
		}
	}
	settle := func(e *changelogEntry) {
		if err := r.clw.settle(ctx, e); err != nil {
			r.clErr = err
		}
	}

	var importTagID string
	if fieldAllowed(p.o.allowedFields, "tags") {
		n := len(r.lookup.created)
		if importTagID, r.markerErr = r.lookup.ensureTag(r.o.tagName); r.markerErr != nil {
			settle(nil)
			return
		}
		r.markerMade = r.markerMade || len(r.lookup.created) > n
	}

	applied, updateErr := applyScene(ctx, r.lookup, ss, merged, allTags, p.mergedURLs, importTagID, p.o)
	sceneFailures := append(p.failures, applied.failures...)
	if updateErr != nil {
		r.stats.failed++
		r.failures = append(r.failures, p.failures...)
		r.failures = append(r.failures, importFailure{
			SceneID: ss.ID, Filename: filename, Op: "update", Err: updateErr,
		})
		rec.Status = "failed"
		r.records = append(r.records, rec)
		if unknown := (*unknownOutcomeError)(nil); errors.As(updateErr, &unknown) {
			r.unsure = true
			intent := r.entry(ss.ID, filename, rec.MatchedTo, planned)
			r.withCreated(&intent)
			if err := r.clw.leave(ctx, intent); err != nil {
				r.clErr = err
			}
		} else {
			settle(nil)
		}
		return
	}

	rec.Status = "updated"
	if len(sceneFailures) > 0 {
		r.stats.partial++
		r.failures = append(r.failures, sceneFailures...)
		rec.Status = "partial"
		rec.Changes = jsonChanges(r.landed(changes, sceneFailures))
	}
	r.records = append(r.records, rec)
	if r.tor != nil || r.fromPlan != nil {
		printFieldChanges(r.w, r.landed(changes, sceneFailures))
		_, _ = fmt.Fprintln(r.w)
	}

	// Record what actually landed, not the planned diff, so a later
	// revert doesn't strip what the import never put there.
	recorded := wholeValues(recordAddedIDs(r.landed(changes, sceneFailures), applied), ss, merged, applied.studioID)
	e := r.entry(ss.ID, filename, rec.MatchedTo, recorded)
	if e.revertible() {
		r.withCreated(&e)
		settle(&e)
	} else {
		settle(nil)
		e.Changes = map[string]changelogFieldDiff{}
		r.unjournaled = &e
	}

	r.stats.updated++
}

func (r *importRun) entry(id, filename, matchedTo string, changes map[string]changelogFieldDiff) changelogEntry {
	e := changelogEntry{Timestamp: time.Now().UTC(), Filename: filename, MatchedTo: matchedTo, Changes: changes}
	if r.o.coveKeys {
		e.CoveVideoID = id
	} else {
		e.StashSceneID = id
	}
	return e
}

// dropUnusedMarker deletes the import marker again if no scene got it, unless
// someone else uses it by now. Whatever else was created for a failed scene is
// gone by then.
func (r *importRun) dropUnusedMarker() {
	if !r.markerMade || r.stats.updated > 0 || r.unsure {
		return
	}
	i := slices.IndexFunc(r.lookup.created, func(e createdEntity) bool { return e.kind == "tag" && e.name == r.o.tagName })
	if i < 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.lookup.ctx), readBackTimeout)
	defer cancel()
	kept, err := r.lookup.target.TagKept(ctx, r.lookup.created[i].id, r.o.tagName)
	if err != nil {
		kept = "asking whether it is in use failed: " + err.Error()
	}
	if kept != "" {
		fmt.Fprintf(os.Stderr, "warning: the tag %q, which this run created, is kept: %s\n", r.o.tagName, kept)
		return
	}
	r.lookup.rollbackCreated(0)
}

// withCreated adds the entities created since the last entry.
func (r *importRun) withCreated(e *changelogEntry) {
	if r.o.coveKeys {
		for _, cr := range r.lookup.created[r.journaled:] {
			e.Created = append(e.Created, changelogCreated{Kind: cr.kind, ID: cr.id, Name: cr.name})
		}
		r.journaled = len(r.lookup.created)
	}
}

// journalLeftovers records what the last scenes created when none of them got
// an entry, so that --delete-created finds it.
func (r *importRun) journalLeftovers(ctx context.Context) {
	if r.o.coveKeys && r.unjournaled != nil && len(r.lookup.created) > r.journaled {
		r.withCreated(r.unjournaled)
		if err := r.clw.settle(ctx, r.unjournaled); err != nil {
			r.clErr = err
		}
	}
}

// wholeValues adds what a later revert needs to put the old details back, and
// to tell whether someone changed the details or the studio since.
func wholeValues(changes map[string]changelogFieldDiff, ss targetScene, merged match.MergedScene, studioID string) map[string]changelogFieldDiff {
	out := maps.Clone(changes)
	if d, ok := out["details"]; ok {
		d.FromFull, d.ToFull = &ss.Details, &merged.Description
		out["details"] = d
	}
	if d, ok := out["studio"]; ok {
		d.ToID = studioID
		out["studio"] = d
	}
	return out
}

func printFieldChanges(w io.Writer, changes map[string]changelogFieldDiff) {
	fields := make([]string, 0, len(changes))
	for field := range changes {
		fields = append(fields, field)
	}
	sort.Strings(fields)
	for _, field := range fields {
		diff := changes[field]
		if len(diff.Added) > 0 {
			_, _ = fmt.Fprintf(w, "    %s: +%v\n", field, diff.Added)
		} else {
			_, _ = fmt.Fprintf(w, "    %s: %v → %v\n", field, diff.From, diff.To)
		}
	}
}

// landed is reconcileChanges without "cover" when the cover failed: a
// cover-only entry would otherwise become the newest one a plain revert picks,
// and hide the import behind it.
func (r *importRun) landed(changes map[string]changelogFieldDiff, failures []importFailure) map[string]changelogFieldDiff {
	out := reconcileChanges(changes, failures)
	if _, ok := out["cover"]; !ok || !hasOp(failures, "cover") {
		return out
	}
	kept := make(map[string]changelogFieldDiff, len(out))
	for field, diff := range out {
		if field != "cover" {
			kept[field] = diff
		}
	}
	return kept
}

func hasOp(failures []importFailure, op string) bool {
	for _, f := range failures {
		if f.Op == op {
			return true
		}
	}
	return false
}

// dropAlreadyPresent removes from a diff the tags, performers and studio that
// the scene already has under a different spelling (a tag alias, or a name
// differing only in case Stash resolves to the same entity).
func dropAlreadyPresent(changes map[string]changelogFieldDiff, ss targetScene, l *entityLookup) map[string]changelogFieldDiff {
	if len(changes) == 0 {
		return changes
	}
	haveTags := idSet(ss.TagIDs())
	havePerfs := idSet(ss.PerformerIDs())
	for field, diff := range changes {
		switch field {
		case "tags":
			diff.Added = filterNames(diff.Added, func(n string) bool {
				id, found, err := l.findTag(n)
				return err == nil && found && haveTags[id]
			})
		case "performers":
			diff.Added = filterNames(diff.Added, func(n string) bool {
				id, found, err := l.findPerformer(n)
				return err == nil && found && havePerfs[id]
			})
		case "studio":
			if ss.Studio != nil {
				if id, found, err := l.findStudio(stringValue(diff.To)); err == nil && found && id == ss.Studio.ID {
					delete(changes, field)
				}
			}
			continue
		default:
			continue
		}
		if len(diff.Added) == 0 {
			delete(changes, field)
		} else {
			changes[field] = diff
		}
	}
	return changes
}

// filterNames returns names with every element for which drop returns true removed.
func filterNames(names []string, drop func(string) bool) []string {
	var out []string
	for _, n := range names {
		if !drop(n) {
			out = append(out, n)
		}
	}
	return out
}

func idSet(ids []string) map[string]bool {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// recordAddedIDs replaces the planned URL, tag and performer additions with
// what applyScene actually put on the scene, so revert removes exactly those.
// Names and IDs pair by index. A list field that gained nothing is dropped.
func recordAddedIDs(changes map[string]changelogFieldDiff, applied sceneResult) map[string]changelogFieldDiff {
	out := make(map[string]changelogFieldDiff, len(changes))
	for field, diff := range changes {
		switch field {
		case "urls", "tags", "performers":
			continue
		}
		out[field] = diff
	}
	if len(applied.addedURLs) > 0 {
		out["urls"] = changelogFieldDiff{Added: applied.addedURLs}
	}
	if len(applied.addedTagIDs) > 0 {
		out["tags"] = changelogFieldDiff{Added: applied.addedTagNames, AddedIDs: applied.addedTagIDs}
	}
	if len(applied.addedPerfIDs) > 0 {
		out["performers"] = changelogFieldDiff{Added: applied.addedPerfNames, AddedIDs: applied.addedPerfIDs}
	}
	return out
}

// stashFilename is the primary file's basename as Stash reports it; the path
// is split on both separators only when Stash sent no basename, since a
// Windows server's paths do not split on a Unix client's separator.
func stashFilename(ss targetScene) string {
	pf := ss.PrimaryFile()
	if pf == nil {
		return ""
	}
	if pf.Basename != "" {
		return pf.Basename
	}
	p := pf.Path
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		p = p[i+1:]
	}
	return p
}

// dedupNames drops names whose canonical key was already seen, keeping the first spelling.
func dedupNames(names []string) []string {
	seen := make(map[string]bool, len(names))
	out := make([]string, 0, len(names))
	for _, n := range names {
		k := match.NormalizeName(n)
		if !seen[k] {
			seen[k] = true
			out = append(out, n)
		}
	}
	return out
}

// titleKept reports whether the existing title stays because the scraped one is
// censored and the existing one is not.
func titleKept(ss targetScene, merged match.MergedScene) bool {
	return ss.Title != "" && censor.Masked(merged.Title) && !censor.Masked(ss.Title)
}

func buildChanges(ss targetScene, merged match.MergedScene, mergedURLs []string, newTags []string, setCover, organized bool) map[string]changelogFieldDiff {
	changes := map[string]changelogFieldDiff{}

	// Emit an "organized" change only when --organized is set and the scene
	// isn't already organized — otherwise an already-up-to-date scene has an
	// empty diff and applyScene (the only place input.Organized is set) is
	// skipped, making the flag a silent no-op.
	if organized && !ss.Organized {
		changes["organized"] = changelogFieldDiff{From: ss.Organized, To: true}
	}

	if merged.Title != "" && merged.Title != ss.Title && !titleKept(ss, merged) {
		changes["title"] = changelogFieldDiff{From: ss.Title, To: merged.Title}
	}
	if merged.Description != "" && merged.Description != ss.Details {
		changes["details"] = changelogFieldDiff{From: truncate(ss.Details, 60), To: truncate(merged.Description, 60)}
	}

	if !merged.Date.IsZero() {
		newDate := merged.Date.Format("2006-01-02")
		if newDate != ss.Date {
			changes["date"] = changelogFieldDiff{From: ss.Date, To: newDate}
		}
	}

	addedURLs := diffStrings(ss.URLs, mergedURLs)
	if len(addedURLs) > 0 {
		changes["urls"] = changelogFieldDiff{Added: addedURLs}
	}

	if setCover && merged.Thumbnail != "" {
		changes["cover"] = changelogFieldDiff{To: truncate(merged.Thumbnail, 60)}
	}

	existingTagNames := make(map[string]bool, len(ss.Tags))
	for _, t := range ss.Tags {
		existingTagNames[match.NormalizeName(t.Name)] = true
	}
	var addedTags []string
	for _, t := range newTags {
		if !existingTagNames[match.NormalizeName(t)] {
			addedTags = append(addedTags, t)
		}
	}
	if len(addedTags) > 0 {
		changes["tags"] = changelogFieldDiff{Added: addedTags}
	}

	existingPerfNames := make(map[string]bool, len(ss.Performers))
	for _, p := range ss.Performers {
		existingPerfNames[match.NormalizeName(p.Name)] = true
	}
	var addedPerfs []string
	for _, p := range merged.Performers {
		if !existingPerfNames[match.NormalizeName(p)] {
			addedPerfs = append(addedPerfs, p)
		}
	}
	if len(addedPerfs) > 0 {
		changes["performers"] = changelogFieldDiff{Added: addedPerfs}
	}

	if merged.Studio != "" && !keepStashboxStudio(ss) {
		existingStudio, existingStudioID := "", ""
		if ss.Studio != nil {
			existingStudio, existingStudioID = ss.Studio.Name, ss.Studio.ID
		}
		if match.NormalizeName(merged.Studio) != match.NormalizeName(existingStudio) {
			changes["studio"] = changelogFieldDiff{From: existingStudio, To: merged.Studio, FromID: existingStudioID}
		}
	}

	return changes
}

// keepStashboxStudio reports whether a scene's studio must be left alone: it is
// linked to a stash-box, which is the authority on which studio a scene
// belongs to, and it already has one. Storefront data only names the selling
// account - a creator's LoyalFans account "Tara Tainton TV" is not a studio -
// so --include-stashbox may add titles, URLs and tags but must not move the
// scene out of the studio StashDB put it in.
func keepStashboxStudio(ss targetScene) bool {
	return ss.HasExternalID && ss.Studio != nil && ss.Studio.Name != ""
}

// reconcileChanges returns the planned diff without what failed. Tag/performer
// names whose Ensure* or add failed (captured in failures) are dropped from
// their Added lists, and a field whose Added list empties is removed entirely.
// A failed URL add drops the urls field, and a failed studio lookup the studio
// field, since nothing was written for it. Other scalars are written by
// UpdateScene, so they pass through unchanged. The input map is not mutated.
func reconcileChanges(changes map[string]changelogFieldDiff, failures []importFailure) map[string]changelogFieldDiff {
	failedTags := map[string]bool{}
	failedPerfs := map[string]bool{}
	urlsFailed, studioFailed := false, false
	for _, f := range failures {
		switch {
		case f.Op == "urls":
			urlsFailed = true
		case f.Op == "studio":
			studioFailed = true
		case strings.HasPrefix(f.Op, "tag"): // "tag" and "tag (stashbox)"
			failedTags[f.Name] = true
		case f.Op == "performer":
			failedPerfs[f.Name] = true
		}
	}
	if len(failedTags) == 0 && len(failedPerfs) == 0 && !urlsFailed && !studioFailed {
		return changes
	}

	out := make(map[string]changelogFieldDiff, len(changes))
	for field, diff := range changes {
		switch field {
		case "urls":
			if urlsFailed {
				continue
			}
		case "studio":
			if studioFailed {
				continue
			}
		case "tags":
			diff.Added = dropNames(diff.Added, failedTags)
			if len(diff.Added) == 0 {
				continue
			}
		case "performers":
			diff.Added = dropNames(diff.Added, failedPerfs)
			if len(diff.Added) == 0 {
				continue
			}
		}
		out[field] = diff
	}
	return out
}

// dropNames returns names with any element present in drop filtered out,
// preserving order. The input slice is not mutated.
func dropNames(names []string, drop map[string]bool) []string {
	if len(drop) == 0 {
		return names
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		if !drop[n] {
			out = append(out, n)
		}
	}
	return out
}

func diffStrings(existing, merged []string) []string {
	set := make(map[string]bool, len(existing))
	for _, s := range existing {
		set[s] = true
	}
	var added []string
	for _, s := range merged {
		if !set[s] {
			added = append(added, s)
		}
	}
	return added
}

const stashChangelogName = "fss-stashbox-changelog.json"

func changelogFile(dir string) string { return filepath.Join(dir, stashChangelogName) }

// writeFileAtomic writes via a temp file in the same directory and renames it
// over path, so a crash leaves either the old file or the new one.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".fss-tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, perm); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func dedup(ss []string) []string {
	seen := make(map[string]bool, len(ss))
	out := make([]string, 0, len(ss))
	for _, s := range ss {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func strPtr(s string) *string { return &s }

func truncate(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit-3]) + "..."
}

var validImportFields = map[string]bool{
	"title": true, "details": true, "date": true, "urls": true,
	"tags": true, "performers": true, "studio": true, "cover": true,
	"organized": true,
}

func parseFieldsFlag(fields []string) (map[string]bool, error) {
	if len(fields) == 0 {
		return nil, nil
	}
	m := make(map[string]bool, len(fields))
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if !validImportFields[f] {
			return nil, fmt.Errorf("unknown field %q (valid: title,details,date,urls,tags,performers,studio,cover,organized)", f)
		}
		m[f] = true
	}
	return m, nil
}

func fieldAllowed(allowed map[string]bool, field string) bool {
	return allowed == nil || allowed[field]
}

// resolveCoverEnabled returns the effective value for the cover-update toggle,
// implicitly enabling it when --fields explicitly lists "cover" so the user
// doesn't have to pass both --cover and --fields cover. The reverse case
// (--cover with --fields not listing cover) still skips cover, because the
// fields filter is a hard allowlist.
func resolveCoverEnabled(setCoverFlag bool, allowedFields map[string]bool) bool {
	if setCoverFlag {
		return true
	}
	return allowedFields != nil && allowedFields["cover"]
}
