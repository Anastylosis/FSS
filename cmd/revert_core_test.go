package cmd

import (
	"context"
	"os"

	"github.com/Anastylosis/FSS/internal/config"
)

// printCoveRevert is coveRevertCoreOn as the command calls it.
func printCoveRevert(ctx context.Context, c *config.Config, target createdInspector, o coveRevertOpts) error {
	o.prose = os.Stdout
	_, err := coveRevertCoreOn(ctx, c, target, o)
	return err
}

// revertScene reverts one scene and returns the counts.
func revertScene(ctx context.Context, target pushTarget, lookup *entityLookup, path, sceneID string,
	ordered []changelogEntry, allowed map[string]bool, apply, force bool, created *createdCleanup,
) (applied, failed, matched int, err error) {
	r := &revertRun{target: target, lookup: lookup, path: path, allowed: allowed, apply: apply, force: force, created: created, w: os.Stdout, res: &revertResultJSON{}}
	err = r.scene(ctx, sceneID, ordered)
	return r.res.Applied, r.res.Failed, r.res.Matched, err
}
