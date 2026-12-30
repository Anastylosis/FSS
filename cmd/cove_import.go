package cmd

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
)

const coveChangelogName = "fss-cove-changelog.json"

var coveImportCmd = &cobra.Command{
	Use:   "import",
	Short: "Match FSS JSON scenes against Cove videos and push metadata",
	Long: `Match FSS JSON scenes against Cove videos by filename, then push metadata.

Default is dry-run — shows what would change. Pass --apply to actually write to Cove.
Every video an --apply run changes is recorded in fss-cove-changelog.json, so
` + "`fss cove revert`" + ` can undo it.

With --torrents, the metadata comes from .torrent files instead, matched by the
name and size of each file, and only fills fields that are empty in Cove.`,
	RunE: runCoveImport,
}

func init() {
	addFormatFlag(coveImportCmd)
	coveCmd.AddCommand(coveImportCmd)

	addSceneSourceFlags(coveImportCmd)
	addImportTorrentFlags(coveImportCmd)
	addPlanFlags(coveImportCmd)
	f := coveImportCmd.Flags()
	f.String("tag", "", "import marker tag (default from config)")
	f.Bool("resolution-tags", false, "add resolution tags (4K/FHD/HD Available)")
	f.Bool("organized", false, "set organized flag on imported videos")
	f.Bool("include-remote", false, "also process videos linked to a metadata server such as StashDB")
	f.String("remote-tag", "", "tag for videos changed despite a remote link (default from config)")
	f.Bool("cover", false, "set cover image from FSS thumbnail (also implicitly enabled when 'cover' is in --fields)")
	f.Bool("cover-allow-private", false, "allow cover URLs that resolve to private/loopback IPs (for local media servers); disabled by default to prevent SSRF when importing third-party JSON")
	f.Bool("cover-replace", false, "replace a cover already uploaded to Cove, which deletes it for good")
	f.Bool("apply", false, "actually write changes (default is dry-run)")
	f.String("performer", "", "filter Cove videos by performer name")
	f.String("studio", "", "filter Cove videos by studio name")
	f.String("filter", "", "filter Cove videos by substring in file path")
	f.Int("top", 0, "limit number of Cove videos to process (0 = all)")
	f.StringSlice("fields", nil, "only update these fields (title,details,date,urls,tags,performers,studio,cover); default: all")
}

type coveImportOpts struct {
	cove coveOpts
	// imp carries the shared import options. Its stashbox fields hold
	// --include-remote and --remote-tag: the shared code calls any external
	// link "stashbox".
	imp stashImportOpts
}

// coveImportOptsFrom copies flag values without validating them; prose and
// quiet are the caller's to set on imp.
func coveImportOptsFrom(cmd *cobra.Command) coveImportOpts {
	o := coveImportOpts{cove: coveOptsFrom(cmd)}
	fl := cmd.Flags()
	o.imp.src = sourceOptsFrom(cmd)
	o.imp.apply, _ = fl.GetBool("apply")
	o.imp.cover, _ = fl.GetBool("cover")
	o.imp.coverAllowPrivate, _ = fl.GetBool("cover-allow-private")
	o.imp.coverReplace, _ = fl.GetBool("cover-replace")
	o.imp.includeStashbox, _ = fl.GetBool("include-remote")
	o.imp.organized, _ = fl.GetBool("organized")
	if fl.Changed("resolution-tags") {
		v, _ := fl.GetBool("resolution-tags")
		o.imp.resolutionTags = &v
	}
	o.imp.tag, _ = fl.GetString("tag")
	o.imp.stashboxTag, _ = fl.GetString("remote-tag")
	o.imp.fields, _ = fl.GetStringSlice("fields")
	o.imp.performer, _ = fl.GetString("performer")
	o.imp.studio, _ = fl.GetString("studio")
	o.imp.filter, _ = fl.GetString("filter")
	o.imp.top, _ = fl.GetInt("top")
	o.imp.torrents = importTorrentOptsFrom(cmd)
	o.imp.plan = planOptsFrom(cmd, "url", "api-token", "cover-allow-private")
	return o
}

func runCoveImport(cmd *cobra.Command, _ []string) error {
	parent := cmd.Context()
	if parent == nil {
		parent = context.Background()
	}
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()

	o := coveImportOptsFrom(cmd)
	o.imp.prose = importProse(cmd)
	o.imp.quiet = jsonMode(cmd)
	res, err := coveImportCore(ctx, cfg, o)
	if !jsonMode(cmd) {
		return err
	}
	if res == nil {
		return emitJSON(cmd, nil, err)
	}
	return emitJSON(cmd, res, err)
}

func coveImportCore(ctx context.Context, c *config.Config, in coveImportOpts) (*coveImportResultJSON, error) {
	return coveImportCoreOn(ctx, c, newCoveTargetFor(c, in.cove), in)
}

func coveImportCoreOn(ctx context.Context, c *config.Config, target pushTarget, in coveImportOpts) (*coveImportResultJSON, error) {
	res, err := importCore(ctx, c, pushDest{
		target:      target,
		clDir:       changelogDirFor(c, in.imp.src.dir),
		clName:      coveChangelogName,
		clLabel:     "changelog",
		unreachable: codeCoveUnreachable,
		profile:     coveImportProfile(c),
		command:     "cove import",
		server:      coveURLFor(c, in.cove),
	}, in.imp)
	return coveResult(res), err
}

// The --format json result of `fss cove import`: the Stash result with the
// scene id under coveVideoId.

type coveImportResultJSON struct {
	Apply          bool                   `json:"apply"`
	Stats          coveImportStatsJSON    `json:"stats"`
	Scenes         []coveImportSceneJSON  `json:"scenes"`
	WouldCreate    *importWouldCreateJSON `json:"wouldCreate,omitempty"`
	Failures       []importFailureJSON    `json:"failures"`
	ChangelogPath  string                 `json:"changelogPath,omitempty"`
	Plan           *planInfoJSON          `json:"plan,omitempty"`
	madePlan       *importPlanFile
	SkippedReasons map[string]int `json:"skippedReasons,omitempty"`
	importTorrentsJSON
}

type coveImportStatsJSON struct {
	importStatsJSON
	CoverKept int `json:"coverKept"`
}

type coveImportSceneJSON struct {
	CoveVideoID     string                     `json:"coveVideoId"`
	Filename        string                     `json:"filename"`
	MatchedTo       string                     `json:"matchedTo,omitempty"`
	Status          string                     `json:"status"`
	Candidates      int                        `json:"candidates,omitempty"`
	CandidateScenes []candidateSceneJSON       `json:"candidateScenes,omitempty"`
	Changes         map[string]importFieldJSON `json:"changes,omitempty"`
	Conflicts       []importConflictJSON       `json:"conflicts,omitempty"`
	CoverKept       bool                       `json:"coverKept,omitempty"`
	NotInPlan       []string                   `json:"notInPlan,omitempty"`

	// Set only with --torrents; Reason also with --apply-plan.
	Method              string   `json:"method,omitempty"`
	Reason              string   `json:"reason,omitempty"`
	PossiblePerformers  []string `json:"possiblePerformers,omitempty"`
	AmbiguousPerformers []string `json:"ambiguousPerformers,omitempty"`
	joinedJSON
}

func coveResult(r *importResultJSON) *coveImportResultJSON {
	if r == nil {
		return nil
	}
	out := &coveImportResultJSON{
		Apply: r.Apply, Stats: coveImportStatsJSON{r.Stats, r.CoverKept}, WouldCreate: r.WouldCreate,
		Failures: r.Failures, ChangelogPath: r.ChangelogPath, Plan: r.Plan, madePlan: r.madePlan, SkippedReasons: r.SkippedReasons,
		Scenes: make([]coveImportSceneJSON, len(r.Scenes)), importTorrentsJSON: r.importTorrentsJSON,
	}
	for i, s := range r.Scenes {
		out.Scenes[i] = coveImportSceneJSON{
			CoveVideoID: s.StashSceneID, Filename: s.Filename, MatchedTo: s.MatchedTo, Status: s.Status,
			Candidates: s.Candidates, CandidateScenes: s.CandidateScenes, Changes: s.Changes, Conflicts: s.Conflicts, CoverKept: s.CoverKept, NotInPlan: s.NotInPlan,
			Method: s.Method, Reason: s.Reason, PossiblePerformers: s.PossiblePerformers, AmbiguousPerformers: s.AmbiguousPerformers,
			joinedJSON: s.joinedJSON,
		}
	}
	return out
}
