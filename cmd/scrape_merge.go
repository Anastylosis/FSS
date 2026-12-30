package cmd

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
)

// sceneKey identifies a scene within a studio. A studio URL can hold scenes
// from more than one site_id (aggregators, multi-brand scrapers), so merge and
// dedup must key on (id, site_id) — id alone collides across sites.
type sceneKey struct{ id, siteID string }

func keyOf(s models.Scene) sceneKey { return sceneKey{id: s.ID, siteID: s.SiteID} }

// traversal reports how a scrape ended, beyond the scenes it produced.
// unseen means the walk may have missed scenes outright (cancelled, or an
// error sent without a scene), which a later run's early stop would hide; a
// scene stored without its detail page is retried by knownLookups instead.
type traversal struct {
	incomplete   bool // fetch errors cost scenes, or the run was cancelled
	unseen       bool
	stoppedEarly bool // the KnownIDs early-stop fired
	failures     failureCounts
	blocked      bool // every error that cost scenes was an HTTP 403 or 429
}

// coverage measures a scrape against what the store already holds. A scraper
// that still works but no longer reaches most of the catalogue — a site that
// drops its pagination, or a parser that only matches one of two card
// templates — looks like a clean success to every other check here.
type coverage struct {
	stored      int // live (not soft-deleted) scenes already in the store
	storedAll   int // every stored scene, soft-deleted included
	seen        int // live stored scenes this scrape re-collected
	dropped     int // stored scenes, live or deleted, this scrape did not re-collect
	fresh       int // distinct scenes this scrape collected, before any carry-forward
	newScenes   int // fresh scenes matching no stored scene, live or deleted
	softDeleted int // scenes this run stamped deleted
	churn       fieldChurn
	filled      store.FieldCounts // fresh scenes with each field filled, before carry-forward

	detailMissing int // live scenes, after the merge, still stored without their detail page

	aged agedLoss // set only by a run whose save can lose scenes
	traversal
}

// fieldChurn counts live stored scenes this scrape re-collected with a
// different non-empty value. A blank is not churn: preserveEnrichment owns it.
type fieldChurn struct {
	title, date, performers int
}

const (
	// coverageCollapseRatio is the share of the stored catalogue a completed
	// traversal must re-see. Below it, a site change is likelier than the
	// catalogue genuinely shrinking that far.
	coverageCollapseRatio = 0.5
	// minStoredForCoverageCheck keeps the ratio off small studios, where one
	// or two scenes swing it past any threshold.
	minStoredForCoverageCheck = 10
	// fieldChurnRatio is the share of re-collected scenes a field may change on
	// in one run. A parser reading the wrong element changes nearly all of
	// them; a site correcting its own data changes a few.
	fieldChurnRatio        = 0.5
	minReseenForChurnCheck = minStoredForCoverageCheck
)

func coverageOf(existing map[sceneKey]models.Scene, seen map[sceneKey]bool, tr traversal) coverage {
	cov := coverage{fresh: len(seen), storedAll: len(existing), traversal: tr}
	for k, s := range existing {
		if !seen[k] {
			cov.dropped++
		}
		if s.DeletedAt != nil {
			continue
		}
		cov.stored++
		if seen[k] {
			cov.seen++
		}
	}
	return cov
}

// collapsed reports a coverage drop worth interrupting for. An incomplete
// traversal or an early stop both explain a small fresh set on their own and
// have their own handling, so neither counts.
func (c coverage) collapsed() bool {
	if c.stored < minStoredForCoverageCheck || c.incomplete || c.stoppedEarly {
		return false
	}
	return float64(c.seen)/float64(c.stored) < coverageCollapseRatio
}

// minLostForSmallCollapse keeps a tiny studio that lost one scene from asking.
const minLostForSmallCollapse = 2

// smallCollapsed is collapsed() for the studios it exempts; only destructive
// saves use it, since an incremental run cannot lose scenes.
func (c coverage) smallCollapsed() bool {
	if c.stored >= minStoredForCoverageCheck || c.incomplete || c.stoppedEarly || c.fresh == 0 {
		return false
	}
	return c.stored-c.seen >= minLostForSmallCollapse && 2*c.seen < c.stored
}

// agedLoss is what a run did not see again of the live scenes that were already
// stored at some time. Zero when nothing is wrong.
type agedLoss struct {
	known, gone int
	since       time.Time // the latest FirstSeenAt among them; zero on old data
}

// minAgedLossShare is the part of all live scenes that has to be missing for an
// aged loss: a few of the first scenes of a large store are ordinary removals.
const minAgedLossShare = 0.05

// agedLossOf looks at the live scenes by when they entered the store. Junk that
// a site added later counts towards collapsed()'s ratio and can hide that
// everything stored before it is gone, so the ratio has to hold for the scenes
// known at every earlier time as well. Of the times at which it does not, the
// one with the most missing scenes is reported.
func agedLossOf(existing map[sceneKey]models.Scene, seen map[sceneKey]bool) agedLoss {
	type entry struct {
		at   time.Time
		seen bool
	}
	live := make([]entry, 0, len(existing))
	for k, s := range existing {
		if s.DeletedAt == nil {
			live = append(live, entry{s.FirstSeenAt, seen[k]})
		}
	}
	slices.SortFunc(live, func(a, b entry) int { return a.at.Compare(b.at) })
	var worst agedLoss
	gone := 0
	for i, e := range live {
		if !e.seen {
			gone++
		}
		if i+1 < len(live) && live[i+1].at.Equal(e.at) {
			continue
		}
		known := i + 1
		if gone >= minStoredForCoverageCheck && float64(gone) >= minAgedLossShare*float64(len(live)) &&
			float64(known-gone)/float64(known) < coverageCollapseRatio && gone > worst.gone {
			worst = agedLoss{known: known, gone: gone, since: e.at}
		}
	}
	return worst
}

// agedCollapsed is collapsed() for the scenes known at an earlier time.
func (c coverage) agedCollapsed() bool {
	return c.aged.gone > 0 && !c.incomplete && !c.stoppedEarly
}

// onlyAgedCollapsed reports a collapse that the ratio over all scenes hides.
func (c coverage) onlyAgedCollapsed() bool {
	return c.agedCollapsed() && !c.collapsed() && !c.smallCollapsed()
}

func (a agedLoss) String() string {
	if a.since.IsZero() {
		return fmt.Sprintf("%d of the %d oldest stored scenes", a.gone, a.known)
	}
	return fmt.Sprintf("%d of the %d stored scenes known since %s or longer", a.gone, a.known, a.since.UTC().Format(time.DateOnly))
}

// churnedFields names the fields that changed on more than fieldChurnRatio of
// the re-collected scenes, with their counts, in a fixed order.
func (c coverage) churnedFields() []string {
	if c.seen < minReseenForChurnCheck || c.incomplete {
		return nil
	}
	var out []string
	for _, f := range []struct {
		name string
		n    int
	}{{"title", c.churn.title}, {"date", c.churn.date}, {"performers", c.churn.performers}} {
		if float64(f.n)/float64(c.seen) > fieldChurnRatio {
			out = append(out, fmt.Sprintf("%s in %d of %d (%d%%)", f.name, f.n, c.seen, f.n*100/c.seen))
		}
	}
	return out
}

// churnBlocks reports field churn worth asking about. Dates only report:
// several scrapers derive them from "3 days ago" against the scrape time, so
// they move on every run of a working scraper.
func (c coverage) churnBlocks() bool {
	if c.seen < minReseenForChurnCheck || c.incomplete {
		return false
	}
	return float64(c.churn.title)/float64(c.seen) > fieldChurnRatio ||
		float64(c.churn.performers)/float64(c.seen) > fieldChurnRatio
}

// allNew reports a catalogue-sized set of scenes none of which the store knows:
// the scraper probably changed how it derives IDs. A smaller unknown set is a
// collapse, not drift, and has its own guard.
func (c coverage) allNew() bool {
	if c.stored < minStoredForCoverageCheck || c.incomplete || c.stoppedEarly || c.fresh == 0 {
		return false
	}
	return c.newScenes == c.fresh && float64(c.fresh) >= coverageCollapseRatio*float64(c.stored)
}

func (c coverage) percent() int {
	if c.stored == 0 {
		return 0
	}
	return int(float64(c.seen) / float64(c.stored) * 100)
}

// absentPolicy is what a run does with stored scenes it did not re-collect.
type absentPolicy int

const (
	absentDrop       absentPolicy = iota // --full: authoritative, unreached scenes are dropped
	absentKeep                           // incremental: merge, unreached scenes stay as stored
	absentSoftDelete                     // --refresh: unreached live scenes are stamped deleted
)

// mergeOutcome is the result of folding one run's fresh scenes into the
// stored ones.
type mergeOutcome struct {
	scenes       []models.Scene
	cov          coverage
	newCount     int // fresh scenes not previously stored
	carried      int // unreached scenes kept despite absentDrop, because the traversal was incomplete
	newlyDeleted int // scenes soft-deleted by this run
}

// mergeRun is the one place the three scrape modes differ: the absent policy.
// An incomplete traversal never drops or soft-deletes, since an unreached scene
// may simply not have been fetched.
func mergeRun(existing, fresh []models.Scene, tr traversal, policy absentPolicy, preserve bool, now time.Time, cr churnRules) mergeOutcome {
	existingByKey := make(map[sceneKey]models.Scene, len(existing))
	for _, s := range existing {
		existingByKey[keyOf(s)] = s
	}

	out := mergeOutcome{scenes: make([]models.Scene, 0, len(fresh)+len(existing))}
	seen := make(map[sceneKey]bool, len(fresh))
	var churn fieldChurn
	var filled store.FieldCounts
	for _, s := range fresh {
		k := keyOf(s)
		if seen[k] {
			continue // duplicate (id, site_id) from pagination overlap
		}
		seen[k] = true
		countFilled(&filled, s)
		if prev, ok := existingByKey[k]; ok {
			if prev.DeletedAt == nil {
				cr.count(&churn, s, prev)
			}
			s = carryOver(s, prev, preserve)
		} else {
			out.newCount++
		}
		out.scenes = append(out.scenes, s)
	}

	for _, s := range existing {
		if seen[keyOf(s)] {
			continue
		}
		switch {
		case policy == absentDrop && !tr.incomplete:
			continue
		case policy == absentDrop:
			out.carried++
		case policy == absentSoftDelete && !tr.incomplete && s.DeletedAt == nil:
			t := now
			s.DeletedAt = &t
			out.newlyDeleted++
		}
		out.scenes = append(out.scenes, s)
	}

	out.cov = coverageOf(existingByKey, seen, tr)
	if policy != absentKeep {
		out.cov.aged = agedLossOf(existingByKey, seen)
	}
	out.cov.newScenes = out.newCount
	out.cov.churn = churn
	out.cov.filled = filled
	out.cov.softDeleted = out.newlyDeleted
	for _, s := range out.scenes {
		if s.DetailMissing && s.DeletedAt == nil {
			out.cov.detailMissing++
		}
	}
	return out
}

// churnRules says how to compare a re-collected scene with its stored copy.
// Operator relabelling is not churn: --performer replaces every credit, and a
// creator file folds branding on the fresh side only, so it is applied to the
// stored side too.
type churnRules struct {
	skipPerformers bool
	canon          func(studio string, names []string) []string
}

func (cr churnRules) count(c *fieldChurn, fresh, stored models.Scene) {
	if a, b := match.NormalizeName(fresh.Title), match.NormalizeName(stored.Title); a != "" && b != "" && a != b {
		c.title++
	}
	if !fresh.Date.IsZero() && !stored.Date.IsZero() && fresh.Date.UTC().Format(time.DateOnly) != stored.Date.UTC().Format(time.DateOnly) {
		c.date++
	}
	if cr.skipPerformers {
		return
	}
	prev := stored.Performers
	if cr.canon != nil {
		prev = cr.canon(stored.Studio, prev)
	}
	if a, b := nameSet(fresh.Performers), nameSet(prev); a != "" && b != "" && a != b {
		c.performers++
	}
}

// nameSet is an order- and duplicate-insensitive key for a name list.
func nameSet(names []string) string {
	keys := make([]string, 0, len(names))
	seen := map[string]bool{}
	for _, n := range names {
		if k := match.NormalizeName(n); k != "" && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return strings.Join(keys, "\x00")
}

// carryOver folds a stored scene into the freshly-scraped one that replaces it:
// price history is always replayed, and unless the operator opted out, fields
// the fresh scrape returned empty fall back to the stored value.
//
// A scene sent without its detail page never blanks a stored one that has its
// detail, even under --no-preserve, and the merged record is not marked: it
// has the stored detail fields.
func carryOver(fresh, existing models.Scene, preserve bool) models.Scene {
	if fresh.DetailMissing && !existing.DetailMissing {
		preserve = true
		fresh.DetailMissing = false
	}
	if preserve {
		fresh = preserveEnrichment(fresh, existing)
	}
	return carryOverPriceHistory(fresh, existing)
}

// preserveEnrichment restores fields that the fresh scrape left empty from the
// stored scene.
//
// Save is authoritative, so without this a parser that breaks on a site redesign
// and starts returning blank tags, performers or descriptions silently replaces
// good stored metadata with nothing on the next --refresh. Price history had
// this protection; nothing else did.
//
// The trade is deliberate: a field the site genuinely emptied stays populated
// here. Losing a whole catalogue's metadata to a parser regression is the worse
// failure, and `--no-preserve` exists for a real rebuild. Only wholly-empty
// fields are restored — a scrape returning 2 of 3 tags still wins outright.
func preserveEnrichment(fresh, existing models.Scene) models.Scene {
	keepStr := func(f, e string) string {
		if f == "" {
			return e
		}
		return f
	}
	keepInt := func(f, e int) int {
		if f == 0 {
			return e
		}
		return f
	}
	keepSlice := func(f, e []string) []string {
		if len(f) == 0 {
			return e
		}
		return f
	}

	fresh.Title = keepStr(fresh.Title, existing.Title)
	fresh.URL = keepStr(fresh.URL, existing.URL)
	fresh.Description = keepStr(fresh.Description, existing.Description)
	fresh.Thumbnail = keepStr(fresh.Thumbnail, existing.Thumbnail)
	fresh.Preview = keepStr(fresh.Preview, existing.Preview)
	fresh.Director = keepStr(fresh.Director, existing.Director)
	fresh.Studio = keepStr(fresh.Studio, existing.Studio)
	fresh.Series = keepStr(fresh.Series, existing.Series)
	fresh.Resolution = keepStr(fresh.Resolution, existing.Resolution)
	fresh.Format = keepStr(fresh.Format, existing.Format)

	fresh.SeriesPart = keepInt(fresh.SeriesPart, existing.SeriesPart)
	fresh.Duration = keepInt(fresh.Duration, existing.Duration)
	fresh.Width = keepInt(fresh.Width, existing.Width)
	fresh.Height = keepInt(fresh.Height, existing.Height)
	fresh.Views = keepInt(fresh.Views, existing.Views)
	fresh.Likes = keepInt(fresh.Likes, existing.Likes)
	fresh.Comments = keepInt(fresh.Comments, existing.Comments)

	fresh.Performers = keepSlice(fresh.Performers, existing.Performers)
	fresh.Tags = keepSlice(fresh.Tags, existing.Tags)
	fresh.Categories = keepSlice(fresh.Categories, existing.Categories)

	if fresh.Date.IsZero() {
		fresh.Date = existing.Date
	}

	// External IDs accumulate across scrapes — different sources learn the
	// scene at different times — so union rather than replace.
	for source, id := range existing.ExternalIDs {
		if fresh.ExternalIDs == nil {
			fresh.ExternalIDs = map[string]string{}
		}
		if _, ok := fresh.ExternalIDs[source]; !ok {
			fresh.ExternalIDs[source] = id
		}
	}

	return fresh
}

// carryOverPriceHistory replays the existing scene's price history plus every
// fresh snapshot through AddPrice so LowestPrice is recomputed correctly.
// When the fresh scene has no price data (e.g. site stopped returning pricing),
// existing history is preserved so no data is lost.
//
// Each scraper today emits at most one snapshot per scrape, but the function
// must not bake that assumption in — if a scraper starts emitting multiple
// snapshots (backfill, multi-tier pricing, batched updates), every one of them
// should land in the carried-over history.
func carryOverPriceHistory(fresh, existing models.Scene) models.Scene {
	freshSnaps := fresh.PriceHistory
	fresh.PriceHistory = nil
	fresh.LowestPrice = 0
	fresh.LowestPriceDate = nil
	for _, snap := range existing.PriceHistory {
		fresh.AddPrice(snap)
	}
	for _, snap := range freshSnaps {
		fresh.AddPrice(snap)
	}
	return fresh
}
