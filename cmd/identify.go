package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/identify"
	"github.com/Anastylosis/FSS/match"
)

var identifyCmd = &cobra.Command{
	Use:   "identify <video-dir>",
	Short: "Match video files against FSS metadata and write NFO sidecar files",
	Long: `Walk a directory of video files, match them against FSS scene metadata,
and write .nfo sidecar files alongside each matched video.

The .nfo files can be picked up by Stash via the community NFO scraper.

Default is dry-run — shows what would be written. Pass --apply to write.`,
	Args: cobra.ExactArgs(1),
	RunE: runIdentify,
}

func init() {
	rootCmd.AddCommand(identifyCmd)

	addSceneSourceFlags(identifyCmd)
	identifyCmd.Flags().Bool("apply", false, "actually write .nfo files (default is dry-run)")
	identifyCmd.Flags().Bool("force", false, "overwrite existing .nfo files")
	identifyCmd.Flags().Bool("no-report", false, "do not write fss-report.txt")
	identifyCmd.Flags().Bool("poster", false, "download each scene's thumbnail to a -poster file beside the video and reference it from the .nfo (off by default: one network fetch per scene)")
	identifyCmd.Flags().Bool("poster-allow-private", false, "allow poster URLs that resolve to private/loopback IPs (for local media servers); disabled by default to prevent SSRF")
}

func runIdentify(cmd *cobra.Command, args []string) error {
	videoDir := args[0]

	absDir, err := filepath.Abs(videoDir)
	if err != nil {
		return fmt.Errorf("resolving video directory: %w", err)
	}

	// --- load FSS scenes ---
	fmt.Print("Loading FSS scenes...")
	fssScenes, src, err := loadFSSScenes(cmd)
	if err != nil {
		fmt.Println()
		return err
	}
	fmt.Printf(" from %s\n", src)
	fmt.Printf("Loaded %d FSS scenes\n", len(fssScenes))

	idx := match.BuildIndex(fssScenes)

	// --- find videos ---
	fmt.Printf("Scanning %s for video files...\n", absDir)
	videos, err := identify.FindVideos(absDir)
	if err != nil {
		return fmt.Errorf("scanning video directory: %w", err)
	}
	if len(videos) == 0 {
		return fmt.Errorf("no video files found in %s", absDir)
	}
	fmt.Printf("Found %d video files\n", len(videos))

	// --- match and write ---
	apply, _ := cmd.Flags().GetBool("apply")
	force, _ := cmd.Flags().GetBool("force")
	noReport, _ := cmd.Flags().GetBool("no-report")
	poster, _ := cmd.Flags().GetBool("poster")
	posterAllowPrivate, _ := cmd.Flags().GetBool("poster-allow-private")

	parent := cmd.Context()
	if parent == nil {
		parent = context.Background()
	}
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()

	results := identify.RunContext(ctx, videos, idx, identify.Options{
		Apply:              apply,
		Force:              force,
		Poster:             poster,
		PosterAllowPrivate: posterAllowPrivate,
	})

	// --- print results ---
	if !apply {
		fmt.Println("\n--- DRY RUN (pass --apply to write .nfo files) ---")
	}
	fmt.Println()

	var postersSaved, posterFailed int
	for _, r := range results {
		rel, _ := filepath.Rel(absDir, r.VideoPath)
		if rel == "" {
			rel = r.VideoPath
		}

		if r.Skipped {
			fmt.Printf("  SKIP       %-50s  (%s)\n", rel, r.SkipReason)
			continue
		}

		if r.Scene == nil {
			continue
		}

		fmt.Printf("  %-10s %-50s  →  %q", r.Confidence, rel, r.Scene.Title)
		if len(r.Scene.Sites) > 0 {
			fmt.Printf(" (%s)", r.Scene.Sites[0])
		}
		fmt.Println()

		switch {
		case r.PosterError != nil:
			posterFailed++
			fmt.Printf("             no poster: %v\n", r.PosterError)
		case r.PosterPath != "":
			postersSaved++
		}
	}

	stats := identify.Summarize(results)
	fmt.Println()
	if poster && apply {
		fmt.Printf("%d poster(s) saved, %d unavailable\n", postersSaved, posterFailed)
	} else if poster {
		fmt.Println("(--poster downloads nothing during a dry run)")
	}
	if apply {
		fmt.Printf("%d matched and written, %d unmatched, %d skipped, %d ambiguous\n",
			stats.Matched, stats.Unmatched, stats.Skipped, stats.Ambiguous)
	} else {
		fmt.Printf("Dry-run: %d would match, %d unmatched, %d skipped, %d ambiguous\n",
			stats.Matched, stats.Unmatched, stats.Skipped, stats.Ambiguous)
	}

	if ctx.Err() != nil {
		// A partial report would read as a complete one.
		fmt.Printf("Interrupted: %d of %d video files processed\n", len(results), len(videos))
		return &exitError{code: ExitInterrupted, err: errors.New("interrupted")}
	}

	// --- write report ---
	if apply && !noReport {
		if err := identify.WriteReport(absDir, results); err != nil {
			return fmt.Errorf("writing report: %w", err)
		}
	}

	return nil
}
