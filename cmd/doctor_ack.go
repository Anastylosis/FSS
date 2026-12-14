package cmd

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
)

type doctorAckStudio struct {
	StudioURL string   `json:"studioUrl"`
	Flags     []string `json:"flags"`
}

// doctorAckResult is what `fss doctor --ack` returns instead of the checks.
type doctorAckResult struct {
	Acknowledged   []doctorAckStudio `json:"acknowledged"`
	NothingFlagged []string          `json:"nothingFlagged"`
}

func runDoctorAck(cmd *cobra.Command, o doctorOpts) error {
	if prune, _ := cmd.Flags().GetBool("prune"); prune {
		return emitAckError(cmd, withCode(codeInvalidArgs, errors.New("--ack cannot be combined with --prune")))
	}
	o.w = io.Discard
	if !jsonMode(cmd) {
		o.w = cmd.OutOrStdout()
	}
	res, err := doctorAckCore(cfg, o, time.Now())
	if err != nil {
		return emitAckError(cmd, err)
	}
	if jsonMode(cmd) {
		return emitJSON(cmd, res, nil)
	}
	return nil
}

func emitAckError(cmd *cobra.Command, err error) error {
	if jsonMode(cmd) {
		return emitJSON(cmd, doctorAckResult{Acknowledged: []doctorAckStudio{}, NothingFlagged: []string{}}, err)
	}
	return err
}

// doctorAckCore records an acknowledgement for each studio in o.ack. Every
// studio is checked before any is written, so a typo acknowledges nothing.
func doctorAckCore(c *config.Config, o doctorOpts, now time.Time) (doctorAckResult, error) {
	res := doctorAckResult{Acknowledged: []doctorAckStudio{}, NothingFlagged: []string{}}
	st, done, err := runStoreFor(c, true)
	if err != nil {
		return res, withCode(codeConfig, err)
	}
	defer done()
	runs, err := st.Runs()
	if err != nil {
		return res, err
	}
	_, byURL := byStudio(runs)

	type pending struct {
		key   store.StudioKey
		ack   store.RunAck
		flags []string
	}
	var todo []pending
	seen := map[string]bool{}
	for _, raw := range o.ack {
		key := store.KeyFor(raw)
		url := key.String()
		if seen[url] {
			continue
		}
		seen[url] = true
		history := byURL[url] // newest first
		if len(history) == 0 {
			return res, withCode(codeInvalidArgs, fmt.Errorf("no run history for %s: scrape it first, or check the URL against `fss list-studios`", raw))
		}
		oldestFirst := make([]store.RunRecord, len(history))
		for i, r := range history {
			oldestFirst[len(history)-1-i] = r
		}
		flags := studioFlags(oldestFirst)
		if len(flags) == 0 {
			res.NothingFlagged = append(res.NothingFlagged, url)
			continue
		}
		todo = append(todo, pending{key, store.RunAck{Through: history[0].StartedAt, At: now.UTC(), Flags: flags}, flags})
	}
	for _, p := range todo {
		if err := st.AckRuns(p.key, p.ack); err != nil {
			return res, fmt.Errorf("recording acknowledgement for %s: %w", p.key, err)
		}
		res.Acknowledged = append(res.Acknowledged, doctorAckStudio{StudioURL: p.key.String(), Flags: p.flags})
	}

	w := o.w
	if w == nil {
		w = io.Discard
	}
	for _, a := range res.Acknowledged {
		_, _ = fmt.Fprintf(w, "Acknowledged %d flag(s) for %s:\n", len(a.Flags), a.StudioURL)
		for _, f := range a.Flags {
			_, _ = fmt.Fprintf(w, "    %s\n", f)
		}
	}
	for _, u := range res.NothingFlagged {
		_, _ = fmt.Fprintf(w, "Nothing flagged for %s; nothing to acknowledge.\n", u)
	}
	return res, nil
}
