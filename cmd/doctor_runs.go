package cmd

import (
	"fmt"
	"path/filepath"
	"slices"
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

// runStore is the part of a store that holds the run history.
type runStore interface {
	Runs() ([]store.RunRecord, error)
	AckRuns(key store.StudioKey, ack store.RunAck) error
	RunAcks() ([]store.RunAck, error)
	InFlightStudios() ([]store.InFlightMark, error)
}

// runStoreFor opens the active store's run history: the configured database,
// or out_dir's run log. The returned func closes it.
func runStoreFor(c *config.Config, write bool) (runStore, func(), error) {
	st, _, done, err := openRunStore(c, write)
	return st, done, err
}

// openRunStore is runStoreFor that also names what it opened, for doctor's
// history section.
func openRunStore(c *config.Config, write bool) (runStore, string, func(), error) {
	db, path, err := openConfiguredDB(c, write)
	if err != nil {
		return nil, "", nil, err
	}
	if db == nil && path != "" {
		return nil, "", nil, fmt.Errorf("the database %s does not exist yet", path)
	}
	if db != nil {
		return db, "the database " + path, func() { _ = db.Close() }, nil
	}
	dir := "."
	if c != nil && c.OutDir != "" {
		dir = c.OutDir
	}
	return store.NewFlat(dir, nil), filepath.Join(dir, store.RunLogName), func() {}, nil
}

// runHistoryFor reads the active store's run history and acknowledgements,
// and names where it read them.
func runHistoryFor(c *config.Config) ([]store.RunRecord, []store.RunAck, string, error) {
	st, src, done, err := openRunStore(c, false)
	if err != nil {
		return nil, nil, "", nil // the SQLite check already reports this
	}
	defer done()
	runs, err := st.Runs()
	if err != nil {
		return nil, nil, src, err
	}
	acks, err := st.RunAcks()
	return runs, acks, src, err
}

// interruptedScrapes is the detail of the "interrupted scrapes" check and
// the marks themselves, and whether to show it: only when a studio is marked
// or the marks are unreadable. An unopenable store shows nothing, since the
// SQLite check already reports it.
func interruptedScrapes(c *config.Config) (string, []store.InFlightMark, bool) {
	st, _, done, err := openRunStore(c, false)
	if err != nil {
		return "", nil, false
	}
	defer done()
	marks, err := st.InFlightStudios()
	if err != nil {
		return err.Error(), nil, true
	}
	if len(marks) == 0 {
		return "", nil, false
	}
	return interruptedDetail(marks), marks, true
}

// interruptedDetail lists the marked studios with the command that repairs each.
func interruptedDetail(marks []store.InFlightMark) string {
	lines := make([]string, len(marks))
	for i, m := range marks {
		lines[i] = fmt.Sprintf("%s (since %s): fss scrape %s", m.StudioURL, m.Since.UTC().Format("2006-01-02 15:04"), m.StudioURL)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d studio(s) whose last scrape was cut off and may hold only their newest scenes; the next scrape of each walks its whole listing", len(marks))
	writeFlags(&b, "", lines)
	return b.String()
}

func badRunStatus(status string) bool {
	return status == statusPartial || status == statusFailed || status == statusRefused
}

// acknowledged reports whether a flag is covered by an acknowledgement: it was
// standing when the studio was acknowledged, and no run has failed, come back
// partial or been refused since. Runs before that moment were what the operator
// looked at; a flag that changes wording has changed underneath them.
func acknowledged(runs []store.RunRecord, acks []store.RunAck) func(flag string) bool {
	byURL := map[string]store.RunAck{}
	for _, a := range acks {
		byURL[a.StudioURL] = a
	}
	reopened := map[string]bool{}
	for _, r := range runs {
		if a, ok := byURL[r.StudioURL]; ok && r.StartedAt.After(a.Through) && badRunStatus(r.Status) {
			reopened[r.StudioURL] = true
		}
	}
	return func(flag string) bool {
		url, _, _ := strings.Cut(flag, ": ")
		return !reopened[url] && slices.Contains(byURL[url].Flags, flag)
	}
}

// studioFlags lists every flag standing against the studio's runs.
func studioFlags(runs []store.RunRecord) []string {
	var out []string
	out = append(out, fillRateDrops(runs)...)
	out = append(out, shrinkingCounts(runs)...)
	return append(out, failingStreaks(runs)...)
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
			if !badRunStatus(r.Status) {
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

// historyDetail renders one history check's verdict for doctor. Flags covered
// by an acknowledgement are listed after the open ones and do not fail it; the
// second result is those, for the JSON check.
func historyDetail(flags []string, studios int, okText string, covered func(string) bool) (string, bool, []string) {
	var open, acked []string
	for _, f := range flags {
		if covered != nil && covered(f) {
			acked = append(acked, f)
		} else {
			open = append(open, f)
		}
	}
	var b strings.Builder
	if len(open) == 0 {
		if len(acked) == 0 {
			return fmt.Sprintf("%d studio(s), %s", studios, okText), true, nil
		}
		fmt.Fprintf(&b, "%d studio(s), %d acknowledged", studios, len(acked))
	} else {
		fmt.Fprintf(&b, "%d of %d studio(s)", len(open), studios)
		writeFlags(&b, "", open)
	}
	writeFlags(&b, "acknowledged: ", acked)
	return b.String(), len(open) == 0, acked
}

func writeFlags(b *strings.Builder, prefix string, flags []string) {
	shown := flags
	if len(shown) > maxFlagsShown {
		shown = shown[:maxFlagsShown]
	}
	for _, f := range shown {
		b.WriteString("\n    " + prefix + f)
	}
	if n := len(flags) - len(shown); n > 0 {
		fmt.Fprintf(b, "\n    … and %d more", n)
	}
}
