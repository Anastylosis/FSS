package cmd

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
)

// Thresholds for reading the run history. See docs/usage.md#fss-doctor.
const (
	// fillDropPoints is how far a field's fill rate may fall against the
	// studio's earlier runs before doctor flags it.
	fillDropPoints = 0.30
	// minFillSample is the fewest fresh scenes a fill rate is computed over;
	// small incremental runs are pooled until they reach it.
	minFillSample = 10
	// historyWindow is how many earlier runs a baseline is drawn from.
	historyWindow = 5
	// failingStreak is how many incomplete, failed or refused runs in a row
	// make a studio worth looking at.
	failingStreak = 3
	maxFlagsShown = 10
)

// runHistoryFor reads the active store's run history: the configured database,
// or out_dir's run log.
func runHistoryFor(c *config.Config) ([]store.RunRecord, error) {
	db, _, err := openConfiguredDB(c)
	if err != nil {
		return nil, nil // the SQLite check already reports this
	}
	if db != nil {
		defer func() { _ = db.Close() }()
		return db.Runs()
	}
	dir := "."
	if c != nil && c.OutDir != "" {
		dir = c.OutDir
	}
	return store.NewFlat(dir, nil).Runs()
}

// byStudio groups runs per studio, newest first, studios in first-seen order.
func byStudio(runs []store.RunRecord) ([]string, map[string][]store.RunRecord) {
	var order []string
	m := map[string][]store.RunRecord{}
	for _, r := range runs {
		if _, ok := m[r.StudioURL]; !ok {
			order = append(order, r.StudioURL)
		}
		m[r.StudioURL] = append([]store.RunRecord{r}, m[r.StudioURL]...)
	}
	return order, m
}

// pool takes runs, newest first, until they hold at least minFillSample fresh
// scenes or historyWindow runs, and returns the rest.
func pool(runs []store.RunRecord) (store.FieldCounts, int, []store.RunRecord) {
	var sum store.FieldCounts
	fresh, used := 0, 0
	for used < len(runs) && used < historyWindow && fresh < minFillSample {
		sum.Add(runs[used].Filled)
		fresh += runs[used].Fresh
		used++
	}
	return sum, fresh, runs[used:]
}

// fillRateDrops compares each studio's recent fill rates with the runs before
// them, pooling small runs so a two-scene incremental cannot decide alone.
func fillRateDrops(runs []store.RunRecord) []string {
	order, m := byStudio(runs)
	var out []string
	for _, url := range order {
		var withScenes []store.RunRecord
		for _, r := range m[url] {
			if r.Fresh > 0 {
				withScenes = append(withScenes, r)
			}
		}
		recent, rn, rest := pool(withScenes)
		if rn < minFillSample {
			continue
		}
		if len(rest) > historyWindow {
			rest = rest[:historyWindow]
		}
		base, bn := sumAll(rest)
		if bn < minFillSample {
			continue
		}
		var drops []string
		rf, bf := recent.Fields(), base.Fields()
		for i := range rf {
			now, was := float64(rf[i].N)/float64(rn), float64(bf[i].N)/float64(bn)
			// The epsilon keeps a drop of exactly fillDropPoints unflagged.
			if was-now > fillDropPoints+1e-9 {
				drops = append(drops, fmt.Sprintf("%s %d%% (was %d%%)", rf[i].Name, int(now*100), int(was*100)))
			}
		}
		if len(drops) > 0 {
			out = append(out, url+": "+strings.Join(drops, ", "))
		}
	}
	return out
}

func sumAll(runs []store.RunRecord) (store.FieldCounts, int) {
	var sum store.FieldCounts
	n := 0
	for _, r := range runs {
		sum.Add(r.Filled)
		n += r.Fresh
	}
	return sum, n
}

// shrinkingCounts flags a studio whose latest complete traversal collected
// under half the median of the ones before it. Only complete runs without an
// early stop are compared: those are the ones that walked the catalogue.
func shrinkingCounts(runs []store.RunRecord) []string {
	order, m := byStudio(runs)
	var out []string
	for _, url := range order {
		var walks []int
		for _, r := range m[url] {
			if r.Complete && !r.StoppedEarly && r.Fresh > 0 {
				walks = append(walks, r.Fresh)
			}
		}
		if len(walks) < 2 {
			continue
		}
		prev := append([]int(nil), walks[1:min(len(walks), historyWindow+1)]...)
		sort.Ints(prev)
		med := prev[len(prev)/2]
		if len(prev)%2 == 0 {
			med = (prev[len(prev)/2-1] + prev[len(prev)/2]) / 2
		}
		if med >= minStoredForCoverageCheck && float64(walks[0]) < coverageCollapseRatio*float64(med) {
			out = append(out, fmt.Sprintf("%s: %d scenes on the last complete run, median %d before", url, walks[0], med))
		}
	}
	return out
}

// failingStreaks flags a studio whose latest failingStreak runs all came back
// incomplete, failed or refused. Interrupted runs are the operator's doing and
// are skipped rather than counted.
func failingStreaks(runs []store.RunRecord) []string {
	order, m := byStudio(runs)
	var out []string
	for _, url := range order {
		n := 0
		var reasons []string
		for _, r := range m[url] {
			if r.Status == statusInterrupted {
				continue
			}
			if r.Status != statusPartial && r.Status != statusFailed && r.Status != statusRefused {
				break
			}
			n++
			label := r.Status
			if r.Reason != "" {
				label += " (" + r.Reason + ")"
			}
			reasons = append(reasons, label)
			if n == failingStreak {
				break
			}
		}
		if n == failingStreak {
			out = append(out, fmt.Sprintf("%s: last %d runs %s", url, n, strings.Join(reasons, ", ")))
		}
	}
	return out
}

// historyDetail renders one history check's verdict for doctor.
func historyDetail(flags []string, studios int, okText string) (string, bool) {
	if len(flags) == 0 {
		return fmt.Sprintf("%d studio(s), %s", studios, okText), true
	}
	shown := flags
	if len(shown) > maxFlagsShown {
		shown = shown[:maxFlagsShown]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d of %d studio(s)", len(flags), studios)
	for _, f := range shown {
		b.WriteString("\n    " + f)
	}
	if n := len(flags) - len(shown); n > 0 {
		fmt.Fprintf(&b, "\n    … and %d more", n)
	}
	return b.String(), false
}
