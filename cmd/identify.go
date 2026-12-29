package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/identify"
	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/torrent"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
)

var identifyCmd = &cobra.Command{
	Use:   "identify <video-dir>",
	Short: "Match video files against FSS metadata and write NFO sidecar files",
	Long: `Walk a directory of video files, match them against FSS scene metadata,
and write .nfo sidecar files alongside each matched video.

The .nfo files can be picked up by Stash via the community NFO scraper.

A database given with --db may also hold metadata from torrents, stored by
fss import --torrents. It fills the gaps of the scene that fits a video, and
describes videos that no scene fits.

Default is dry-run — shows what would be written. Pass --apply to write.`,
	Args: cobra.ExactArgs(1),
	RunE: runIdentify,
}

func init() {
	rootCmd.AddCommand(identifyCmd)

	addSceneSourceFlags(identifyCmd)
	addFormatFlag(identifyCmd)
	addTorrentsFlag(identifyCmd)
	addPlanFlags(identifyCmd)
	identifyCmd.Flags().String("performers-from", "", "with torrent data, also recognise the performers and aliases of a server: stash or cove (only read, never changed)")
	identifyCmd.Flags().Bool("apply", false, "actually write .nfo files (default is dry-run)")
	identifyCmd.Flags().Bool("force", false, "overwrite existing .nfo files")
	identifyCmd.Flags().Bool("no-report", false, "do not write fss-report.txt")
	identifyCmd.Flags().Bool("poster", false, "download each scene's thumbnail to a -poster file beside the video and reference it from the .nfo (off by default: one network fetch per scene)")
	identifyCmd.Flags().Bool("poster-allow-private", false, "allow poster URLs that resolve to private/loopback IPs (for local media servers); disabled by default to prevent SSRF")
}

type identifyOpts struct {
	src                sourceOpts
	dir                string
	apply              bool
	force              bool
	noReport           bool
	poster             bool
	posterAllowPrivate bool
	// torrents replaces the scene source, or goes with one that src names;
	// storeFlags lists the flags given that only concern stored scenes.
	torrents   []string
	storeFlags []string
	// performersFrom is nil unless --performers-from was given.
	performersFrom *string
	plan           planOpts
	// Plans as values. makePlan returns one with the result of a dry run;
	// planned is one to use instead of matching, all of it or the IDs in only.
	makePlan bool
	planned  *identifyPlanFile
	only     []string // nil means all
	// onFile hears of each file of a plan as soon as it is done.
	onFile func(e identifyPlanEntry, r identify.Result, skip planSkip)
	// prose receives the progress lines of the text output; nil discards them.
	prose io.Writer
}

func identifyOptsFrom(cmd *cobra.Command, dir string) identifyOpts {
	o := identifyOpts{src: sourceOptsFrom(cmd), dir: dir}
	o.apply, _ = cmd.Flags().GetBool("apply")
	o.force, _ = cmd.Flags().GetBool("force")
	o.noReport, _ = cmd.Flags().GetBool("no-report")
	o.poster, _ = cmd.Flags().GetBool("poster")
	o.posterAllowPrivate, _ = cmd.Flags().GetBool("poster-allow-private")
	o.torrents, o.storeFlags = torrentsFrom(cmd)
	if cmd.Flags().Changed("performers-from") {
		from, _ := cmd.Flags().GetString("performers-from")
		o.performersFrom = &from
	}
	o.plan = planOptsFrom(cmd, "no-report", "poster-allow-private")
	return o
}

func runIdentify(cmd *cobra.Command, args []string) error {
	parent := cmd.Context()
	if parent == nil {
		parent = context.Background()
	}
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()

	o := identifyOptsFrom(cmd, args[0])
	asJSON := jsonMode(cmd)
	o.prose = io.Discard
	if !asJSON {
		o.prose = cmd.OutOrStdout()
	}
	res, err := identifyCore(ctx, cfg, o)
	if asJSON {
		if res == nil {
			return emitJSON(cmd, nil, err)
		}
		return emitJSON(cmd, res, err)
	}
	if res != nil {
		renderIdentify(cmd.OutOrStdout(), res, o)
	}
	return err
}

// identifyCore matches the videos under o.dir and, with o.apply, writes the
// sidecars. It never prompts. An interrupted run returns its partial result
// with an ExitInterrupted error and writes no report.
func identifyCore(ctx context.Context, c *config.Config, o identifyOpts) (*identifyResultJSON, error) {
	w := o.prose
	if w == nil {
		w = io.Discard
	}
	absDir, err := filepath.Abs(o.dir)
	if err != nil {
		return nil, withCode(codeError, fmt.Errorf("resolving video directory: %w", err))
	}

	if err := o.plan.check("identify", o.apply); err != nil {
		return nil, err
	}
	if o.plan.applying() {
		o.planned, o.only = &identifyPlanFile{}, o.plan.only
		if err := readPlan(o.plan.apply, "identify", o.planned); err != nil {
			return nil, err
		}
	}
	o.makePlan = o.makePlan || o.plan.saving()
	res, err := runIdentifyCore(ctx, c, o, absDir, w)
	if res != nil && res.Plan != nil {
		res.Plan.Path = o.plan.apply
	}
	if err != nil || !o.plan.saving() {
		return res, err
	}
	if err := writePlan(o.plan.save, "identify", res.madePlan, &identifyPlanFile{}); err != nil {
		return res, err
	}
	res.Plan.Path = o.plan.save
	return res, nil
}

// runIdentifyCore is identifyCore without plan files.
func runIdentifyCore(ctx context.Context, c *config.Config, o identifyOpts, absDir string, w io.Writer) (*identifyResultJSON, error) {
	if o.makePlan && (o.apply || o.planned != nil) {
		return nil, withCode(codeInvalidArgs, errors.New("a plan is made by a dry run that matches"))
	}
	if o.planned != nil {
		return applyIdentifyPlan(ctx, o, absDir, w)
	}

	if err := checkPerformersFrom(o); err != nil {
		return nil, withCode(codeInvalidArgs, err)
	}

	var (
		src    sceneSource
		idx    *match.SceneIndex
		lookup identify.Lookup
		tor    identifyTorrents
		err    error
	)
	if len(o.torrents) > 0 {
		tor, err = loadTorrents(ctx, w, c, o)
		src = tor.src
		if tor.lookup != nil {
			lookup = tor.lookup
		}
		if err != nil && ctx.Err() != nil {
			res := buildIdentifyResult(absDir, src, o, nil, nil)
			res.absDir, res.Interrupted = absDir, true
			return res, &exitError{code: ExitInterrupted, err: errors.New("interrupted")}
		}
		if err != nil {
			return nil, err
		}
	} else {
		var fssScenes []models.Scene
		var saved []*torrent.Torrent
		fssScenes, src, saved, err = loadWithSaved(c, o.src, w)
		if err != nil {
			return nil, err
		}
		switch {
		case len(saved) > 0:
			if tor, err = lookupSaved(ctx, w, c, o, fssScenes, saved); err != nil {
				return nil, interruptedOr(ctx, err)
			}
			lookup = tor.lookup
		case o.performersFrom != nil:
			return nil, withCode(codeInvalidArgs, fmt.Errorf("--performers-from needs --torrents: %w", &noTorrentDataError{src.desc}))
		default:
			idx = match.BuildIndex(fssScenes)
		}
	}

	_, _ = fmt.Fprintf(w, "Scanning %s for video files...\n", absDir)
	videos, err := identify.FindVideos(absDir)
	if err != nil {
		code := codeError
		if errors.Is(err, fs.ErrNotExist) {
			code = codeInvalidArgs
		}
		return nil, withCode(code, fmt.Errorf("scanning video directory: %w", err))
	}
	if len(videos) == 0 {
		return nil, withCode(codeError, fmt.Errorf("no video files found in %s", absDir))
	}
	_, _ = fmt.Fprintf(w, "Found %d video files\n", len(videos))

	results := identify.RunContext(ctx, videos, idx, identify.Options{
		Apply:              o.apply,
		Force:              o.force,
		Poster:             o.poster,
		PosterAllowPrivate: o.posterAllowPrivate,
		Lookup:             lookup,
	})

	if tor.lookup != nil && tor.lookup.storedFirst {
		tor.lookup.restoreMatches(results)
	}
	res := buildIdentifyResult(absDir, src, o, videos, results)
	res.raw = results
	res.absDir = absDir
	res.TorrentProblems, res.PerformersFrom = tor.problems, tor.performersFrom
	if tor.lookup != nil {
		res.addJoined(tor.lookup)
	}
	if o.makePlan && ctx.Err() == nil {
		var torrentCover map[string]bool
		if tor.lookup != nil {
			torrentCover = tor.lookup.torrentCover
		}
		addIdentifyPlan(o, res, torrentCover)
	}
	return finishIdentify(ctx, res, results, o)
}

// finishIdentify writes the report on results, and turns what went wrong into
// the error of the run.
func finishIdentify(ctx context.Context, res *identifyResultJSON, results []identify.Result, o identifyOpts) (*identifyResultJSON, error) {
	absDir := res.absDir
	if ctx.Err() != nil {
		// A partial report would read as a complete one.
		res.Interrupted = true
		return res, &exitError{code: ExitInterrupted, err: errors.New("interrupted")}
	}

	if o.apply && !o.noReport {
		if err := identify.WriteReport(absDir, results); err != nil {
			// A read-only directory fails both writes; name the .nfo failures first.
			if n := res.Stats.Failed; n > 0 {
				return res, withCode(codeError, fmt.Errorf("%d .nfo file(s) could not be written; writing report: %w", n, err))
			}
			return res, withCode(codeError, fmt.Errorf("writing report: %w", err))
		}
		if n := res.Stats; n.Unmatched+n.Ambiguous+n.Skipped+n.Failed+n.Changed > 0 {
			res.ReportPath = filepath.Join(absDir, "fss-report.txt")
		}
	}
	if n := res.Stats.Failed; n > 0 {
		return res, withCode(codeError, fmt.Errorf("%d .nfo file(s) could not be written", n))
	}
	return res, nil
}

func renderIdentify(w io.Writer, res *identifyResultJSON, o identifyOpts) {
	if !o.apply {
		_, _ = fmt.Fprintln(w, "\n--- DRY RUN (pass --apply to write .nfo files) ---")
	}
	_, _ = fmt.Fprintln(w)

	var postersSaved, posterFailed int
	for i, r := range res.raw {
		joined := res.joinedAt(i)
		rel, _ := filepath.Rel(res.absDir, r.VideoPath)
		if rel == "" {
			rel = r.VideoPath
		}

		switch {
		case r.Failed:
			_, _ = fmt.Fprintf(w, "  FAILED     %-50s  (write error: %v)\n", rel, r.WriteError)
		case r.Skipped:
			_, _ = fmt.Fprintf(w, "  %-10s %-50s  (%s)\n", res.skipLabel(i), rel, r.SkipReason)
			joined.render(w)
			renderPerformersToCheck(w, r.PossiblePerformers, r.AmbiguousPerformers)
			continue
		case r.Scene == nil:
			if r.Confidence == match.MatchAmbiguous && r.Reason != "" {
				_, _ = fmt.Fprintf(w, "  %-10s %-50s  (%s)\n", r.Confidence, rel, r.Reason)
				joined.render(w)
				renderPerformersToCheck(w, r.PossiblePerformers, r.AmbiguousPerformers)
			}
			continue
		case r.Method != "", joined.StoredMatch != "":
			renderLookupMatch(w, rel, r)
			joined.render(w)
		default:
			_, _ = fmt.Fprintf(w, "  %-10s %-50s  →  %q", r.Confidence, rel, r.Scene.Title)
			if len(r.Scene.Sites) > 0 {
				_, _ = fmt.Fprintf(w, " (%s)", r.Scene.Sites[0])
			}
			_, _ = fmt.Fprintln(w)
		}
		renderPerformersToCheck(w, r.PossiblePerformers, r.AmbiguousPerformers)
		if i < len(res.Files) && res.Files[i].ID != "" {
			_, _ = fmt.Fprintf(w, "             id: %s\n", res.Files[i].ID)
		}

		switch {
		case r.PosterError != nil:
			posterFailed++
			_, _ = fmt.Fprintf(w, "             no poster: %v\n", r.PosterError)
		case r.PosterPath != "":
			postersSaved++
		}
	}

	stats := res.Stats
	poster := o.poster || res.poster
	_, _ = fmt.Fprintln(w)
	if poster && o.apply {
		_, _ = fmt.Fprintf(w, "%d poster(s) saved, %d unavailable\n", postersSaved, posterFailed)
	} else if poster {
		_, _ = fmt.Fprintln(w, "(--poster downloads nothing during a dry run)")
	}
	if o.apply {
		_, _ = fmt.Fprintf(w, "%d matched and written, %d unmatched, %d skipped, %d ambiguous",
			stats.Matched, stats.Unmatched, stats.Skipped, stats.Ambiguous)
		if stats.Failed > 0 {
			_, _ = fmt.Fprintf(w, ", %d failed", stats.Failed)
		}
		_, _ = fmt.Fprintln(w)
	} else {
		_, _ = fmt.Fprintf(w, "Dry-run: %d would match, %d unmatched, %d skipped, %d ambiguous\n",
			stats.Matched, stats.Unmatched, stats.Skipped, stats.Ambiguous)
	}
	switch {
	case res.Plan != nil && o.plan.applying():
		_, _ = fmt.Fprintf(w, "Plan: %d already applied, %d changed since and left alone\n", stats.AlreadyApplied, stats.Changed)
	case res.Plan != nil:
		_, _ = fmt.Fprintf(w, "Plan saved to %s: %d .nfo files to write. Apply it with --apply-plan and --apply.\n", res.Plan.Path, res.Plan.Entries)
	}
	if res.Interrupted {
		_, _ = fmt.Fprintf(w, "Interrupted: %d of %d video files processed\n", res.Processed, res.Found)
	}
}
