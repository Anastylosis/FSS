package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	stash "github.com/Anastylosis/stash-go"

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

Default is dry-run — shows what would change. Pass --apply to actually write to Stash.`,
	RunE: runStashImport,
}

func init() {
	addFormatFlag(stashImportCmd)
	stashCmd.AddCommand(stashImportCmd)

	addSceneSourceFlags(stashImportCmd)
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

type importStats struct {
	total     int
	matched   int
	updated   int
	skipped   int
	ambiguous int
	upToDate  int
	partial   int // UpdateScene succeeded but one or more Ensure*/cover calls failed
	failed    int // UpdateScene itself failed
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
	StashSceneID string                        `json:"stash_scene_id"`
	Timestamp    time.Time                     `json:"timestamp"`
	Filename     string                        `json:"filename"`
	MatchedTo    string                        `json:"matched_to"`
	Changes      map[string]changelogFieldDiff `json:"changes"`
	// RevertedAt is set by `stash revert` once the entry has been fully applied.
	RevertedAt *time.Time `json:"reverted_at,omitempty"`

	index int // position in the file as loaded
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
	prose             io.Writer // nil discards
	quiet             bool      // collect records only; skip the report sections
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
	return o
}

func resolveImportOpts(cmd *cobra.Command) (importOpts, error) {
	return resolveImportOptsFrom(cfg, stashImportOptsFrom(cmd))
}

func resolveImportOptsFrom(c *config.Config, in stashImportOpts) (importOpts, error) {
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
	}
	if in.resolutionTags != nil {
		o.resolutionTags = *in.resolutionTags
	} else if c != nil {
		o.resolutionTags = c.Stash.ResolutionTags
	}
	if c != nil {
		if o.tagName == "" {
			o.tagName = c.Stash.Tag
		}
		if o.stashboxTag == "" {
			o.stashboxTag = c.Stash.StashboxTag
		}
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
	_, _ = fmt.Fprint(w, "Loading FSS scenes...")
	scenes, source, err := loadScenes(c, src)
	if err != nil {
		_, _ = fmt.Fprintln(w)
		return nil, err
	}
	_, _ = fmt.Fprintf(w, " from %s\n", source)
	_, _ = fmt.Fprintf(w, "Loaded %d FSS scenes\n", len(scenes))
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

func queryStashScenes(ctx context.Context, client *stash.Client, o importOpts, w io.Writer) ([]stash.Scene, error) {
	filter := stash.SceneFilter{
		PerformerName: o.performer,
		StudioName:    o.studio,
		PathContains:  o.pathFilter,
	}
	if !o.includeStashbox {
		unmatched := false
		filter.HasStashID = &unmatched
	}

	_, _ = fmt.Fprint(w, "Querying Stash scenes...")
	var scenes []stash.Scene
	var err error
	if o.top > 0 {
		scenes, _, err = client.FindScenes(ctx, filter, 1, o.top)
	} else {
		scenes, err = client.FindAllScenes(ctx, filter, func(fetched, total int) {
			_, _ = fmt.Fprintf(w, "\rQuerying Stash scenes... %d / %d", fetched, total)
		})
	}
	_, _ = fmt.Fprintln(w)
	if err != nil {
		// A filter naming something Stash does not have is a user error worth
		// stating plainly — it used to look identical to "nothing matched".
		if errors.Is(err, stash.ErrPerformerNotFound) || errors.Is(err, stash.ErrStudioNotFound) {
			return nil, withCode(codeInvalidArgs, fmt.Errorf("%w (Stash matches names exactly — check spelling and trailing spaces)", err))
		}
		return nil, fmt.Errorf("querying stash scenes: %w", err)
	}
	_, _ = fmt.Fprintf(w, "Found %d Stash scenes to process\n", len(scenes))
	return scenes, nil
}

func diffScene(ss stash.Scene, merged match.MergedScene, o importOpts) (map[string]changelogFieldDiff, []string, []string) {
	allTags := append([]string(nil), merged.Tags...)
	allTags = append(allTags, merged.Categories...)
	allTags = append(allTags, o.tagName)
	if ss.HasStashID() {
		allTags = append(allTags, o.stashboxTag)
	}
	if o.resolutionTags {
		allTags = append(allTags, match.ResolutionTags(merged.Width)...)
	}
	allTags = dedupNames(allTags)

	mergedURLs := match.MergeStrings(ss.URLs, merged.URLs)

	changes := buildChanges(ss, merged, mergedURLs, allTags, o.setCover, o.organized)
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
}

func applyScene(ctx context.Context, l *entityLookup, ss stash.Scene, merged match.MergedScene,
	allTags []string, mergedURLs []string, importTagID string, o importOpts,
) (sceneResult, error) {
	client := l.client
	filename := stashFilename(ss)
	mark := len(l.created)
	input := stash.SceneUpdate{ID: ss.ID}
	var sceneFailures []importFailure
	hasStashbox := ss.HasStashID()

	if fieldAllowed(o.allowedFields, "title") {
		input.Title = strPtr(merged.Title)
	}
	if fieldAllowed(o.allowedFields, "details") && merged.Description != "" {
		input.Details = strPtr(merged.Description)
	}
	if fieldAllowed(o.allowedFields, "date") && !merged.Date.IsZero() {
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
				sceneFailures = append(sceneFailures, importFailure{
					SceneID: ss.ID, Filename: filename, Op: "tag (stashbox)", Name: o.stashboxTag, Err: tagErr,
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
	if fieldAllowed(o.allowedFields, "cover") && o.setCover && merged.Thumbnail != "" {
		coverData, coverErr := mediafetch.DataURI(ctx, coverHTTPClient, merged.Thumbnail, o.coverAllowPrivate)
		if coverErr != nil {
			sceneFailures = append(sceneFailures, importFailure{
				SceneID: ss.ID, Filename: filename, Op: "cover", Name: merged.Thumbnail, Err: coverErr,
			})
		} else {
			input.CoverImage = &coverData
		}
	}

	if sceneUpdateHasWrites(input) {
		if err := client.UpdateScene(ctx, input); err != nil {
			if applied, verr := l.updateOutcome(ss, err, input, mark); !applied {
				return sceneResult{}, verr
			}
		}
	}

	// Tags, performers and URLs are added, never replaced, so what a user
	// added in Stash since the scan survives.
	res := l.addToScene(ctx, ss.ID, filename, sceneAdds{
		urls: addURLs, tagIDs: addTagIDs, perfIDs: addPerfIDs, tagName: tagName, perfName: perfName,
	}, mark)
	res.failures = append(sceneFailures, res.failures...)
	return res, nil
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
					ferr = fmt.Errorf("%w (%s %q was created for this scene and has been left in Stash)", err, op, name)
				}
			}
			res.failures = append(res.failures, importFailure{SceneID: sceneID, Filename: filename, Op: op, Name: name, Err: ferr})
		}
	}

	cur, err := readScene(ctx, l.client, sceneID)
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

	urlErr := l.client.AddSceneURLs(ctx, urls, sceneID)
	tagErr := l.client.AddSceneTags(ctx, tagIDs, sceneID)
	perfErr := l.client.AddScenePerformers(ctx, perfIDs, sceneID)

	var after *stash.Scene
	var afterErr error
	if uncertainOutcome(urlErr) || uncertainOutcome(tagErr) || uncertainOutcome(perfErr) {
		// A cancelled run must still learn what landed.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), readBackTimeout)
		after, afterErr = readScene(rctx, l.client, sceneID)
		cancel()
	}
	settle := func(what string, items []string, callErr error, have func(*stash.Scene) []string) (landed, missing []string, err error) {
		switch {
		case callErr == nil:
			return items, nil, nil
		case !uncertainOutcome(callErr):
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
			return landed, missing, callErr
		}
		fmt.Fprintf(os.Stderr, "warning: adding %s to scene %s reported %v, but Stash applied it\n", what, sceneID, callErr)
		return landed, nil, nil
	}

	var missing []string
	res.addedURLs, missing, err = settle("urls", urls, urlErr, func(s *stash.Scene) []string { return s.URLs })
	fail("urls", missing, nil, err)
	res.addedTagIDs, missing, err = settle("tags", tagIDs, tagErr, func(s *stash.Scene) []string { return s.TagIDs() })
	fail("tag", missing, a.tagName, err)
	res.addedPerfIDs, missing, err = settle("performers", perfIDs, perfErr, func(s *stash.Scene) []string { return s.PerformerIDs() })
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
func uncertainOutcome(err error) bool {
	return err != nil && !definiteStashRefusal(err)
}

func readScene(ctx context.Context, c *stash.Client, id string) (*stash.Scene, error) {
	s, found, err := c.FindScene(ctx, id)
	if err == nil && !found {
		err = errors.New("the scene is no longer in Stash")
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
func sceneUpdateHasWrites(u stash.SceneUpdate) bool {
	return u.Title != nil || u.Details != nil || u.Date != nil || u.StudioID != nil ||
		u.Organized != nil || u.CoverImage != nil
}

// updateOutcome decides what a failed UpdateScene means. A GraphQL or 4xx
// answer is a definite refusal: the entities created for this scene are rolled
// back. Anything else (timeout, reset, 5xx from a proxy) may have been applied,
// so the scene is read back, and entities are removed only when the update is
// verifiably absent. It returns applied=true when Stash did apply the update.
func (l *entityLookup) updateOutcome(ss stash.Scene, updateErr error, in stash.SceneUpdate, mark int) (applied bool, err error) {
	sceneID := ss.ID
	if definiteStashRefusal(updateErr) {
		l.rollbackCreated(mark)
		return false, updateErr
	}
	cur, found, ferr := l.client.FindScene(l.ctx, sceneID)
	if ferr == nil && found {
		if verified, checked := updateApplied(in, ss, *cur); checked {
			if verified {
				fmt.Fprintf(os.Stderr, "warning: updating scene %s reported %v, but Stash applied it\n", sceneID, updateErr)
				return true, nil
			}
			l.rollbackCreated(mark)
			return false, updateErr
		}
	}
	return false, fmt.Errorf("%w (outcome unknown: not rolled back, so %s created for this scene were left in Stash)", updateErr, l.createdSince(mark))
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

// definiteStashRefusal is true when Stash answered and said no.
func definiteStashRefusal(err error) bool {
	var api *stash.APIError
	if errors.As(err, &api) {
		return true
	}
	var httpErr *stash.HTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode >= 400 && httpErr.StatusCode < 500
}

// updateApplied compares the fields the update changed from the scanned scene
// with the scene as Stash holds it now. A field the update set to the value it
// already had proves nothing, so checked is false when no changed field can be
// compared (a cover image alone), in which case applied says nothing.
func updateApplied(in stash.SceneUpdate, scanned, cur stash.Scene) (applied, checked bool) {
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

func studioID(s stash.Scene) string {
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
	w := in.prose
	if w == nil {
		w = io.Discard
	}

	client := stashClientFor(c, in.stash)
	if err := client.Ping(ctx); err != nil {
		return nil, withCode(codeStashUnreachable, fmt.Errorf("connecting to stash: %w", err))
	}
	_, _ = fmt.Fprintln(w, "Connected to Stash")

	idx, err := loadFSSIndexFrom(c, in.src, w)
	if err != nil {
		return nil, err
	}

	o, err := resolveImportOptsFrom(c, in)
	if err != nil {
		return nil, withCode(codeInvalidArgs, err)
	}

	stashScenes, err := queryStashScenes(ctx, client, o, w)
	if err != nil {
		return nil, err
	}

	if !o.apply {
		_, _ = fmt.Fprint(w, "\n--- DRY RUN (pass --apply to write changes) ---\n")
		if o.allowedFields != nil {
			_, _ = fmt.Fprintf(w, "Fields: %s\n", strings.Join(o.fieldsList, ", "))
		}
		_, _ = fmt.Fprintln(w)
	}

	lookup := newEntityLookup(ctx, client)
	var importTagID string
	if o.apply && fieldAllowed(o.allowedFields, "tags") {
		importTagID, err = lookup.ensureTag(o.tagName)
		if err != nil {
			return nil, fmt.Errorf("ensuring import tag %q: %w", o.tagName, err)
		}
	}

	clw := &changelogWriter{dir: changelogDirFor(c, in.src.dir)}
	defer func() { _ = clw.flush() }()
	run := &importRun{
		o: o, idx: idx, lookup: lookup, clw: clw, importTagID: importTagID,
		stashBase: stashURLFor(c, in.stash), stats: importStats{total: len(stashScenes)},
		w: w, quiet: in.quiet,
	}

	for _, ss := range stashScenes {
		if ctx.Err() != nil {
			break
		}
		run.one(ctx, ss)
	}
	stats, failures := run.stats, run.failures

	if err := clw.flush(); err != nil {
		return run.result(), fmt.Errorf("stashbox changelog not written: %w (changes already applied to Stash are NOT recorded, so revert cannot undo them)", err)
	}

	if !run.quiet {
		if o.apply {
			printFailureSummary(failures)
		} else {
			printWouldCreateSummaryTo(w, lookup)
		}
		printImportSummary(w, o.apply, stats)
	}
	if o.apply && stats.failed+stats.partial > 0 {
		return run.result(), &exitError{code: ExitFailure, err: withCode(codeError, applyFailureError(stats)), reported: true}
	}
	if o.apply && ctx.Err() != nil {
		return run.result(), &exitError{code: ExitInterrupted, err: errors.New("interrupted"), reported: true}
	}
	return run.result(), nil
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
	o           importOpts
	idx         *match.SceneIndex
	lookup      *entityLookup
	clw         *changelogWriter
	importTagID string
	stashBase   string
	stats       importStats
	failures    []importFailure
	w           io.Writer
	quiet       bool // --format json: no prose, collect records
	records     []importSceneJSON
}

// one matches, merges and diffs a single Stash scene, then either prints the
// dry-run plan or applies it and records the changelog entry.
func (r *importRun) one(ctx context.Context, ss stash.Scene) {
	filename := stashFilename(ss)
	if filename == "" {
		r.stats.skipped++
		return
	}

	var fileDuration float64
	if pf := ss.PrimaryFile(); pf != nil {
		fileDuration = pf.Duration
	}
	result := r.idx.Match(filename, fileDuration)

	switch result.Confidence {
	case match.MatchNone:
		r.stats.skipped++
		return
	case match.MatchAmbiguous:
		r.stats.ambiguous++
		_, _ = fmt.Fprintf(r.w, "  AMBIGUOUS  %-50s  →  %d candidates, skipped\n\n", truncate(filename, 50), result.Candidates)
		r.records = append(r.records, importSceneJSON{
			StashSceneID: ss.ID, Filename: filename, Status: "ambiguous", Candidates: result.Candidates,
		})
		return
	}

	var existingDate time.Time
	if ss.Date != "" {
		existingDate, _ = time.Parse("2006-01-02", ss.Date)
	}

	merged := match.MergeScenes(result.Scenes, existingDate)
	sites := strings.Join(merged.Sites, " + ")
	_, _ = fmt.Fprintf(r.w, "  %-10s %-50s  →  %q (%s)\n", result.Confidence, truncate(filename, 50), merged.Title, sites)
	_, _ = fmt.Fprintf(r.w, "           %s/scenes/%s\n", r.stashBase, ss.ID)

	changes, allTags, mergedURLs := diffScene(ss, merged, r.o)
	changes = dropAlreadyPresent(changes, ss, r.lookup)
	if len(changes) == 0 {
		r.stats.upToDate++
		return
	}

	r.stats.matched++
	rec := newSceneRecord(ss.ID, filename, merged, changes)

	if !r.o.apply {
		rec.Status = "wouldUpdate"
		r.records = append(r.records, rec)
		fields := make([]string, 0, len(changes))
		for field := range changes {
			fields = append(fields, field)
		}
		sort.Strings(fields)
		for _, field := range fields {
			diff := changes[field]
			if len(diff.Added) > 0 {
				_, _ = fmt.Fprintf(r.w, "    %s: +%v\n", field, diff.Added)
			} else {
				_, _ = fmt.Fprintf(r.w, "    %s: %v → %v\n", field, diff.From, diff.To)
			}
		}
		if !r.quiet {
			printMergeConflicts(r.w, merged)
		}
		if fieldAllowed(r.o.allowedFields, "tags") {
			for _, t := range allTags {
				r.lookup.checkTag(t)
			}
		}
		if fieldAllowed(r.o.allowedFields, "performers") {
			for _, p := range merged.Performers {
				r.lookup.checkPerformer(p)
			}
		}
		if fieldAllowed(r.o.allowedFields, "studio") && merged.Studio != "" && !keepStashboxStudio(ss) {
			r.lookup.checkStudio(merged.Studio)
		}
		_, _ = fmt.Fprintln(r.w)
		return
	}

	applied, updateErr := applyScene(ctx, r.lookup, ss, merged, allTags, mergedURLs, r.importTagID, r.o)
	sceneFailures := applied.failures
	if updateErr != nil {
		r.stats.failed++
		r.failures = append(r.failures, importFailure{
			SceneID: ss.ID, Filename: filename, Op: "update", Err: updateErr,
		})
		rec.Status = "failed"
		r.records = append(r.records, rec)
		return
	}

	rec.Status = "updated"
	if len(sceneFailures) > 0 {
		r.stats.partial++
		r.failures = append(r.failures, sceneFailures...)
		rec.Status = "partial"
		rec.Changes = jsonChanges(reconcileChanges(changes, sceneFailures))
	}
	r.records = append(r.records, rec)

	if ss.HasStashID() {
		// Record what actually landed, not the planned diff, so a later
		// revert doesn't strip what the import never put there.
		recorded := recordAddedIDs(reconcileChanges(changes, sceneFailures), applied)
		if len(recorded) > 0 {
			r.clw.add(changelogEntry{
				StashSceneID: ss.ID,
				Timestamp:    time.Now().UTC(),
				Filename:     filename,
				MatchedTo:    merged.Title,
				Changes:      recorded,
			})
		}
	}

	r.stats.updated++
}

// dropAlreadyPresent removes from a diff the tags, performers and studio that
// the scene already has under a different spelling (a tag alias, or a name
// differing only in case Stash resolves to the same entity).
func dropAlreadyPresent(changes map[string]changelogFieldDiff, ss stash.Scene, l *entityLookup) map[string]changelogFieldDiff {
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
func stashFilename(ss stash.Scene) string {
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

func buildChanges(ss stash.Scene, merged match.MergedScene, mergedURLs []string, newTags []string, setCover, organized bool) map[string]changelogFieldDiff {
	changes := map[string]changelogFieldDiff{}

	// Emit an "organized" change only when --organized is set and the scene
	// isn't already organized — otherwise an already-up-to-date scene has an
	// empty diff and applyScene (the only place input.Organized is set) is
	// skipped, making the flag a silent no-op.
	if organized && !ss.Organized {
		changes["organized"] = changelogFieldDiff{From: ss.Organized, To: true}
	}

	if merged.Title != "" && merged.Title != ss.Title {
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
func keepStashboxStudio(ss stash.Scene) bool {
	return ss.HasStashID() && ss.Studio != nil && ss.Studio.Name != ""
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

const changelogFlushEvery = 20

// changelogWriter batches entries and writes them every few scenes, so a crash
// partway through a long --apply loses at most one batch rather than the run.
type changelogWriter struct {
	dir     string
	pending []changelogEntry
	wrote   bool
}

func changelogFile(dir string) string { return filepath.Join(dir, "fss-stashbox-changelog.json") }

func (w *changelogWriter) add(e changelogEntry) {
	w.pending = append(w.pending, e)
	if len(w.pending) >= changelogFlushEvery {
		if err := w.flush(); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not write stashbox changelog (will retry): %v\n", err)
		}
	}
}

func (w *changelogWriter) flush() error {
	if len(w.pending) == 0 {
		return nil
	}
	if err := appendChangelog(w.dir, w.pending); err != nil {
		return err
	}
	w.pending = nil
	w.wrote = true
	return nil
}

// changelogMu serialises writers within one process; the file lock covers
// other processes.
var changelogMu sync.Mutex

// appendChangelog adds entries to the changelog under a file lock, creating the
// directory and replacing the file atomically.
func appendChangelog(dir string, entries []changelogEntry) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("creating changelog directory %s: %w", dir, err)
	}
	path := changelogFile(dir)

	changelogMu.Lock()
	defer changelogMu.Unlock()
	unlock, err := lockChangelog(path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()

	// Raw entries, so fields written by a newer build survive the rewrite.
	var existing []json.RawMessage
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// First run — no existing changelog, start fresh.
	case err != nil:
		return fmt.Errorf("reading changelog %s: %w", path, err)
	default:
		if err := json.Unmarshal(data, &existing); err != nil {
			backup := filepath.Join(dir, fmt.Sprintf("fss-stashbox-changelog.corrupt-%s.json", time.Now().UTC().Format("20060102-150405")))
			if renameErr := os.Rename(path, backup); renameErr != nil {
				return fmt.Errorf("changelog %s is corrupt and could not be backed up to %s: %w", path, backup, renameErr)
			}
			fmt.Fprintf(os.Stderr, "warning: changelog %s was corrupt (%v); backed up to %s and starting fresh\n", path, err, backup)
			existing = nil
		}
	}

	for _, e := range entries {
		raw, err := json.Marshal(e)
		if err != nil {
			return err
		}
		existing = append(existing, raw)
	}
	out, err := json.MarshalIndent(existing, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, out, 0o600)
}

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
