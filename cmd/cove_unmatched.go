package cmd

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
)

var coveUnmatchedCmd = &cobra.Command{
	Use:   "unmatched",
	Short: "List Cove videos not linked to a metadata server such as StashDB",
	RunE:  runCoveUnmatched,
}

func init() {
	coveCmd.AddCommand(coveUnmatchedCmd)
	addUnmatchedFlags(coveUnmatchedCmd, "videos")
}

type coveUnmatchedOpts struct {
	cove coveOpts
	unmatchedOpts
}

type coveUnmatchedScene struct {
	CoveVideoID string `json:"coveVideoId"`
	unmatchedScene
}

type coveUnmatchedResult struct {
	pageJSON
	Scenes []coveUnmatchedScene `json:"scenes"`
}

func coveUnmatchedOptsFrom(cmd *cobra.Command) coveUnmatchedOpts {
	return coveUnmatchedOpts{cove: coveOptsFrom(cmd), unmatchedOpts: unmatchedOptsFrom(cmd)}
}

func coveUnmatchedCore(ctx context.Context, c *config.Config, o coveUnmatchedOpts) (coveUnmatchedResult, error) {
	page, scenes, err := unmatchedCore(ctx, newCoveTargetFor(c, o.cove), codeCoveUnreachable, o.unmatchedOpts)
	res := coveUnmatchedResult{pageJSON: page, Scenes: make([]coveUnmatchedScene, len(scenes))}
	for i, s := range scenes {
		res.Scenes[i] = coveUnmatchedScene{s.ID, newUnmatchedScene(s)}
	}
	return res, err
}

func runCoveUnmatched(cmd *cobra.Command, _ []string) error {
	ctx, stop := signal.NotifyContext(cmdContext(cmd), os.Interrupt, syscall.SIGTERM)
	defer stop()
	o := coveUnmatchedOptsFrom(cmd)
	o.prose = importProse(cmd)
	res, err := coveUnmatchedCore(ctx, cfg, o)
	switch {
	case jsonMode(cmd) && err != nil:
		return emitJSON(cmd, nil, err)
	case jsonMode(cmd):
		return emitJSON(cmd, res, nil)
	case err != nil:
		return err
	}
	rows := make([]unmatchedRow, len(res.Scenes))
	for i, s := range res.Scenes {
		rows[i] = unmatchedRow{s.CoveVideoID, s.unmatchedScene}
	}
	renderUnmatched(coveTarget{}.Noun(), res.pageJSON, rows)
	return nil
}
