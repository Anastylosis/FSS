package cmd

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
)

var coveUnmatchedCmd = &cobra.Command{
	Use:   "unmatched",
	Short: "List Cove videos not linked to a metadata server such as StashDB",
	RunE:  runCoveUnmatched,
}

func init() {
	coveCmd.AddCommand(coveUnmatchedCmd)

	f := coveUnmatchedCmd.Flags()
	f.String("performer", "", "filter by performer name")
	f.String("studio", "", "filter by studio name")
	f.String("filter", "", "filter by substring in file path")
	f.Int("top", 10, "limit number of results (0 = all)")
}

type coveUnmatchedOpts struct {
	cove                         coveOpts
	performer, studio, pathMatch string
	top                          int
}

func coveUnmatchedOptsFrom(cmd *cobra.Command) coveUnmatchedOpts {
	o := coveUnmatchedOpts{cove: coveOptsFrom(cmd)}
	fl := cmd.Flags()
	o.performer, _ = fl.GetString("performer")
	o.studio, _ = fl.GetString("studio")
	o.pathMatch, _ = fl.GetString("filter")
	o.top, _ = fl.GetInt("top")
	return o
}

func runCoveUnmatched(cmd *cobra.Command, _ []string) error {
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	o := coveUnmatchedOptsFrom(cmd)
	return coveUnmatchedCoreOn(ctx, newCoveTargetFor(cfg, o.cove), o)
}

// coveUnmatchedCoreOn prints the list to stdout, as stash unmatched does.
func coveUnmatchedCoreOn(ctx context.Context, target pushTarget, o coveUnmatchedOpts) error {
	unlinked := false
	return listUnmatched(ctx, target, sceneFilter{
		HasExternalID: &unlinked,
		PerformerName: o.performer,
		StudioName:    o.studio,
		PathContains:  o.pathMatch,
	}, o.top)
}
