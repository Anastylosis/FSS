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

// coveRevertableFields adds details to what Stash can revert: a Cove import
// records the whole previous value.
var coveRevertableFields = map[string]bool{
	"title": true, "details": true, "date": true, "urls": true, "tags": true,
	"performers": true, "studio": true, "organized": true,
}

type coveRevertOpts struct {
	cove              coveOpts
	dir               string
	apply, all, force bool
	deleteCreated     bool
	fields            []string
	videoIDs          []string
}

func coveRevertOptsFrom(cmd *cobra.Command, args []string) coveRevertOpts {
	o := coveRevertOpts{cove: coveOptsFrom(cmd), videoIDs: args}
	fl := cmd.Flags()
	o.dir, _ = fl.GetString("dir")
	o.apply, _ = fl.GetBool("apply")
	o.all, _ = fl.GetBool("all")
	o.force, _ = fl.GetBool("force")
	o.deleteCreated, _ = fl.GetBool("delete-created")
	o.fields, _ = fl.GetStringSlice("fields")
	return o
}

func runCoveRevert(cmd *cobra.Command, args []string) error {
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	o := coveRevertOptsFrom(cmd, args)
	return coveRevertCoreOn(ctx, cfg, newCoveTargetFor(cfg, o.cove), o)
}

// coveRevertCoreOn prints the plan and outcome to stdout, as stash revert does.
func coveRevertCoreOn(ctx context.Context, c *config.Config, target createdInspector, o coveRevertOpts) error {
	allowed, err := parseRevertFieldsIn(o.fields, coveRevertableFields)
	if err != nil {
		return withCode(codeInvalidArgs, err)
	}
	path := filepath.Join(changelogDirFor(c, o.dir), coveChangelogName)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("no changelog at %s — has `fss cove import --apply` been run with this --dir or out_dir?", path)
	}
	entries, err := loadChangelog(path)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return fmt.Errorf("changelog at %s is empty", path)
	}
	var created *createdCleanup
	if o.deleteCreated {
		created = newCreatedCleanup(target, entries)
	}
	return revertOnTarget(ctx, target, path, entries, o.videoIDs, allowed, o.apply, o.all, o.force, created)
}
