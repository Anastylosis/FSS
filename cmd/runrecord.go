package cmd

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
)

// countFilled adds one fresh scene to the per-field fill counts.
func countFilled(c *store.FieldCounts, s models.Scene) {
	inc := func(n *int, ok bool) {
		if ok {
			*n++
		}
	}
	inc(&c.Title, strings.TrimSpace(s.Title) != "")
	inc(&c.Date, !s.Date.IsZero())
	inc(&c.Performers, len(s.Performers) > 0)
	inc(&c.Tags, len(s.Tags) > 0)
	inc(&c.Duration, s.Duration > 0)
	inc(&c.Thumbnail, strings.TrimSpace(s.Thumbnail) != "")
	inc(&c.Description, strings.TrimSpace(s.Description) != "")
	inc(&c.Price, len(s.PriceHistory) > 0)
}

// runRecordOf describes one finished target for the run history.
func runRecordOf(ctx context.Context, r scrapeRun, oc *targetOutcome, err error, started time.Time, elapsed time.Duration) store.RunRecord {
	c := oc.cov
	status := targetStatus(ctx, oc, err)
	rec := store.RunRecord{
		SiteID: oc.siteID, Mode: r.mode(), StartedAt: started.UTC().Truncate(time.Second),
		DurationSeconds: elapsed.Round(time.Millisecond).Seconds(), Status: status,
		Complete: !c.incomplete, StoppedEarly: c.stoppedEarly,
		Fresh: c.fresh, Stored: c.stored, Seen: c.seen, New: c.newScenes,
		Failures: store.RunFailures(c.failures), Guards: oc.guards, Filled: c.filled,
	}
	if c.stored > 0 {
		v := float64(c.seen) / float64(c.stored)
		rec.Coverage = &v
	}
	switch {
	case oc.refusal != "":
		rec.Reason = oc.refusal
	case err != nil:
		rec.Reason = toJSONError(err).Code
	case status == statusInterrupted:
		rec.Reason = codeInterrupted
	}
	switch {
	case err != nil:
		rec.ExitCode = exitCodeOf(err)
	case status == statusInterrupted:
		rec.ExitCode = ExitInterrupted
	}
	if err == nil {
		rec.SoftDeleted = c.softDeleted
		if r.full && !c.incomplete {
			rec.Removed = c.dropped
		}
	}
	return rec
}

// record appends the target to the store's run history. A run that never
// reached the scraper says nothing about it and is not recorded; a failed
// write warns and never fails the scrape.
func (r scrapeRun) record(ctx context.Context, st store.Store, tgt scrapeTarget, oc *targetOutcome, err error, started time.Time, elapsed time.Duration) {
	if !oc.haveCov {
		return
	}
	rec := runRecordOf(ctx, r, oc, err, started, elapsed)
	if wErr := st.RecordRun(store.KeyFor(tgt.url), rec); wErr != nil {
		scrapeWarn(ctx, errOf(ctx), levelWarn, "run_history", fmt.Sprintf("warning: could not record the run in the scrape history: %v\n", wErr))
	}
}
