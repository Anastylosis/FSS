package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

// What `fss stash unmatched` and `fss cove unmatched` share.

type unmatchedOpts struct {
	performer, studio, filter string
	top                       int // 0 or less means all
	offset                    int
	prose                     io.Writer // nil discards it
}

func addUnmatchedFlags(cmd *cobra.Command, noun string) {
	addFormatFlag(cmd)
	f := cmd.Flags()
	f.String("performer", "", "filter by performer name")
	f.String("studio", "", "filter by studio name")
	f.String("filter", "", "filter by substring in file path")
	f.Int("top", 10, "limit number of results (0 = all)")
	f.Int("offset", 0, noun+" to skip")
}

func unmatchedOptsFrom(cmd *cobra.Command) unmatchedOpts {
	var o unmatchedOpts
	f := cmd.Flags()
	o.performer, _ = f.GetString("performer")
	o.studio, _ = f.GetString("studio")
	o.filter, _ = f.GetString("filter")
	o.top, _ = f.GetInt("top")
	o.offset, _ = f.GetInt("offset")
	return o
}

// unmatchedScene is one row, without the id: each server's result names its own.
type unmatchedScene struct {
	Filename   string   `json:"filename"`
	Title      string   `json:"title"`
	Performers []string `json:"performers"`
}

func newUnmatchedScene(s targetScene) unmatchedScene {
	out := unmatchedScene{Filename: stashFilename(s), Title: s.Title, Performers: make([]string, len(s.Performers))}
	for i, p := range s.Performers {
		out.Performers[i] = p.Name
	}
	return out
}

func unmatchedCore(ctx context.Context, target pushTarget, unreachable string, o unmatchedOpts) (pageJSON, []targetScene, error) {
	w := o.prose
	if w == nil {
		w = io.Discard
	}
	if _, err := checkPage(0, o.offset); err != nil {
		return pageJSON{}, nil, err
	}
	if err := connectTarget(ctx, target, unreachable, w); err != nil {
		return pageJSON{}, nil, err
	}

	linked := false
	filter := sceneFilter{HasExternalID: &linked, PerformerName: o.performer, StudioName: o.studio, PathContains: o.filter}
	top := max(o.top, 0)
	noun := target.Noun()
	_, _ = fmt.Fprintf(w, "Querying unmatched %s...", noun)
	var scenes []targetScene
	var total int
	var err error
	if o.offset > 0 && top > 0 {
		scenes, total, err = target.ListScenesPage(ctx, filter, o.offset, top)
	} else {
		scenes, total, err = target.ListScenes(ctx, filter, top, func(fetched, count int) {
			_, _ = fmt.Fprintf(w, "\rQuerying unmatched %s... %d / %d", noun, fetched, count)
		})
		scenes = scenes[min(o.offset, len(scenes)):]
	}
	_, _ = fmt.Fprintln(w)
	if err != nil {
		err = fmt.Errorf("querying %s: %w", strings.ToLower(target.Label()), err)
		if unknown := (*unknownFilterNameError)(nil); errors.As(err, &unknown) {
			err = withCode(codeInvalidArgs, err)
		}
		return pageJSON{}, nil, err
	}
	return newPage(total, o.offset, top, len(scenes)), scenes, nil
}

type unmatchedRow struct {
	id string
	unmatchedScene
}

// renderUnmatched prints the table. noun is plural, as pushTarget.Noun.
func renderUnmatched(noun string, page pageJSON, rows []unmatchedRow) {
	one := strings.TrimSuffix(noun, "s")
	if len(rows) == 0 {
		if page.Total > 0 {
			fmt.Printf("No unmatched %s after the first %d: there are %d.\n", noun, page.Offset, page.Total)
			return
		}
		fmt.Printf("No unmatched %s found.\n", noun)
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ID\tFilename\tTitle\tPerformers")
	_, _ = fmt.Fprintln(w, "--\t--------\t-----\t----------")
	for _, r := range rows {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", r.id, r.Filename, r.Title, strings.Join(r.Performers, ", "))
	}
	_ = w.Flush()

	switch {
	case page.Offset > 0:
		fmt.Printf("\nShowing %d to %d of %d unmatched %s(s)\n", page.Offset+1, page.Offset+len(rows), page.Total, one)
	case page.HasMore:
		fmt.Printf("\nShowing %d of %d unmatched %s(s) (use --top 0 for all)\n", len(rows), page.Total, one)
	default:
		fmt.Printf("\n%d unmatched %s(s)\n", page.Total, one)
	}
}
