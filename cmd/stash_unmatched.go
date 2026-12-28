package cmd

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

var stashUnmatchedCmd = &cobra.Command{
	Use:   "unmatched",
	Short: "List Stash scenes with no StashDB metadata",
	RunE:  runStashUnmatched,
}

func init() {
	stashCmd.AddCommand(stashUnmatchedCmd)

	stashUnmatchedCmd.Flags().String("performer", "", "filter by performer name")
	stashUnmatchedCmd.Flags().String("studio", "", "filter by studio name")
	stashUnmatchedCmd.Flags().String("filter", "", "filter by substring in file path")
	stashUnmatchedCmd.Flags().Int("top", 10, "limit number of results (0 = all)")
}

func runStashUnmatched(cmd *cobra.Command, _ []string) error {
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	performer, _ := cmd.Flags().GetString("performer")
	studio, _ := cmd.Flags().GetString("studio")
	pathFilter, _ := cmd.Flags().GetString("filter")
	top, _ := cmd.Flags().GetInt("top")

	target := newStashTarget(newStashClient(cmd), stashURL(cmd))
	unmatched := false
	return listUnmatched(ctx, target, sceneFilter{
		HasExternalID: &unmatched,
		PerformerName: performer,
		StudioName:    studio,
		PathContains:  pathFilter,
	}, top)
}

// listUnmatched prints the target's scenes matching filter, the first top of
// them or all when top is 0.
func listUnmatched(ctx context.Context, target pushTarget, filter sceneFilter, top int) error {
	label, noun := target.Label(), target.Noun()
	one := singular(target)
	if err := target.Ping(ctx); err != nil {
		return fmt.Errorf("connecting to %s: %w", strings.ToLower(label), err)
	}
	fmt.Println("Connected to " + label)

	fmt.Printf("Querying unmatched %s...", noun)
	scenes, total, err := target.ListScenes(ctx, filter, top, func(fetched, count int) {
		fmt.Printf("\rQuerying unmatched %s... %d / %d", noun, fetched, count)
	})
	fmt.Println()
	if err != nil {
		return fmt.Errorf("querying %s: %w", strings.ToLower(label), err)
	}

	if len(scenes) == 0 {
		fmt.Printf("No unmatched %s found.\n", noun)
		return nil
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ID\tFilename\tTitle\tPerformers")
	_, _ = fmt.Fprintln(w, "--\t--------\t-----\t----------")
	for _, s := range scenes {
		filename := stashFilename(s)
		perfs := make([]string, len(s.Performers))
		for i, p := range s.Performers {
			perfs[i] = p.Name
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", s.ID, filename, s.Title, strings.Join(perfs, ", "))
	}
	_ = w.Flush()

	if top > 0 && total > len(scenes) {
		fmt.Printf("\nShowing %d of %d unmatched %s(s) (use --top 0 for all)\n", len(scenes), total, one)
	} else {
		fmt.Printf("\n%d unmatched %s(s)\n", total, one)
	}
	return nil
}
