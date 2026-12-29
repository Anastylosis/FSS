package cmd

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
)

var stashUnmatchedCmd = &cobra.Command{
	Use:   "unmatched",
	Short: "List Stash scenes with no StashDB metadata",
	RunE:  runStashUnmatched,
}

func init() {
	stashCmd.AddCommand(stashUnmatchedCmd)
	addUnmatchedFlags(stashUnmatchedCmd, "scenes")
}

type stashUnmatchedOpts struct {
	stash stashOpts
	unmatchedOpts
}

type stashUnmatchedScene struct {
	StashSceneID string `json:"stashSceneId"`
	unmatchedScene
}

type stashUnmatchedResult struct {
	pageJSON
	Scenes []stashUnmatchedScene `json:"scenes"`
}

func stashUnmatchedOptsFrom(cmd *cobra.Command) stashUnmatchedOpts {
	return stashUnmatchedOpts{stash: stashOptsFrom(cmd), unmatchedOpts: unmatchedOptsFrom(cmd)}
}

func stashUnmatchedCore(ctx context.Context, c *config.Config, o stashUnmatchedOpts) (stashUnmatchedResult, error) {
	page, scenes, err := unmatchedCore(ctx, newStashTargetFor(c, o.stash), codeStashUnreachable, o.unmatchedOpts)
	res := stashUnmatchedResult{pageJSON: page, Scenes: make([]stashUnmatchedScene, len(scenes))}
	for i, s := range scenes {
		res.Scenes[i] = stashUnmatchedScene{s.ID, newUnmatchedScene(s)}
	}
	return res, err
}

func runStashUnmatched(cmd *cobra.Command, _ []string) error {
	ctx, stop := signal.NotifyContext(cmdContext(cmd), os.Interrupt, syscall.SIGTERM)
	defer stop()
	o := stashUnmatchedOptsFrom(cmd)
	o.prose = importProse(cmd)
	res, err := stashUnmatchedCore(ctx, cfg, o)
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
		rows[i] = unmatchedRow{s.StashSceneID, s.unmatchedScene}
	}
	renderUnmatched(stashTarget{}.Noun(), res.pageJSON, rows)
	return nil
}
