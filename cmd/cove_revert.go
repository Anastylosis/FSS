package cmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
)

var coveRevertCmd = &cobra.Command{
	Use:   "revert <cove-video-id> [<cove-video-id> ...]",
	Short: "Undo a prior Cove import using the changelog",
	Long: `Undo changes recorded in fss-cove-changelog.json for one or more videos.

Reverts: title, details, date, urls (the added ones), tags (the added ones),
performers (the added ones), studio and organized. Tags and performers are
removed by the Cove ID recorded at import time, after checking that the ID
still names what was recorded. A list that ends up empty is emptied, not left
unchanged.

NOT reverted: cover. Cove deletes an uploaded cover when another is uploaded,
so the original cannot be brought back.

Tags, performers and studios the import created stay in Cove unless
--delete-created is passed, which deletes those that nothing uses and nobody has
edited since. A deletion cannot be undone.

Default is dry-run — pass --apply to actually write changes.`,
	Args: cobra.MinimumNArgs(1),
	RunE: runCoveRevert,
}

func init() {
	coveCmd.AddCommand(coveRevertCmd)

	f := coveRevertCmd.Flags()
	f.String("dir", "", "directory containing fss-cove-changelog.json (default: config out_dir)")
	f.Bool("apply", false, "actually write changes (default is dry-run)")
	f.Bool("all", false, "revert every changelog entry for the video (default: only the most recent)")
	f.Bool("force", false, "revert even when the video's files no longer match the filename recorded in the changelog")
	f.Bool("delete-created", false, "also delete tags, performers and studios the import created, when unused and unedited")
	f.StringSlice("fields", nil, "only revert these fields (title,details,date,urls,tags,performers,studio,organized); default: all revertible")
}

type coveRevertOpts struct {
	cove coveOpts
	revertOpts
	deleteCreated bool
}

func runCoveRevert(cmd *cobra.Command, args []string) error {
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	o := coveRevertOpts{cove: coveOptsFrom(cmd), revertOpts: revertOptsFrom(cmd, args)}
	o.deleteCreated, _ = cmd.Flags().GetBool("delete-created")
	o.prose = os.Stdout
	_, err := coveRevertCore(ctx, cfg, o)
	return err
}

// coveRevertCore is stashRevertCore for Cove.
func coveRevertCore(ctx context.Context, c *config.Config, o coveRevertOpts) (*revertResultJSON, error) {
	return coveRevertCoreOn(ctx, c, newCoveTargetFor(c, o.cove), o)
}

func coveRevertCoreOn(ctx context.Context, c *config.Config, target createdInspector, o coveRevertOpts) (*revertResultJSON, error) {
	allowed, err := parseRevertFields(o.fields)
	if err != nil {
		return nil, withCode(codeInvalidArgs, err)
	}
	path := filepath.Join(changelogDirFor(c, o.dir), coveChangelogName)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no changelog at %s — has `fss cove import --apply` been run with this --dir or out_dir?", path)
	}
	entries, err := loadChangelog(path)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("changelog at %s is empty", path)
	}
	var created *createdCleanup
	if o.deleteCreated {
		created = newCreatedCleanup(target, entries)
		if o.planned != nil {
			created.only = o.planned.deletions()
		}
	}
	return revertOnTarget(ctx, target, path, entries, o.revertOpts, allowed, codeCoveUnreachable, created)
}
