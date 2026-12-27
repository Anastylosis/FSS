package cmd

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Anastylosis/FSS/internal/creatoractivity"
	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/output"
	"github.com/Anastylosis/FSS/scraper"
)

// The refresh shortcut (opt-in, --refresh-shortcut): a creator past the window
// whose newest video in the site's activity source (YourVids' video sitemap)
// predates its last scrape is skipped as unchanged. See docs/usage.md §
// Whole-marketplace scrapes.
const (
	// shortcutMargin: the newest video must predate the stamp by this much. It
	// covers a video published while its creator was being scraped (the stamp
	// is taken at the end), a listing that shows a video later than its date,
	// and the sitemap's daily regeneration.
	shortcutMargin = 7 * 24 * time.Hour
	// shortcutCeiling: a creator last scraped this long ago is visited anyway,
	// for what the sitemap cannot show: deletions, edits, unattributed videos.
	shortcutCeiling = 90 * 24 * time.Hour
	// shortcutFreshWithin: the newest video on the whole site must be this
	// recent, or the source has stopped being regenerated.
	shortcutFreshWithin = 3 * 24 * time.Hour
	// shortcutMinShare of the listed creators must appear in the source.
	shortcutMinShare = 0.8
	// shortcutMaxUnattributed is the largest share of entries naming no creator.
	shortcutMaxUnattributed = 0.1
	// shortcutMaxRecentUnattributed is the largest share of the entries dated
	// within the ceiling that may name no creator: each could be a skipped
	// creator's new video.
	shortcutMaxRecentUnattributed = 0.01
)

// Reasons the shortcut was not used, pinned in JSON.
const (
	shortcutFailed      = "failed"
	shortcutImplausible = "implausible"
	shortcutStale       = "stale"
	// shortcutUnattributed: too many recent videos name no creator.
	shortcutUnattributed = "unattributed"
)

// refreshShortcut is the JSON account of a shortcut that was tried; absent
// when it was not (no flag, no creator it could skip, a site without one).
type refreshShortcut struct {
	Used     bool   `json:"used"`
	Requests int    `json:"requests"`
	Reason   string `json:"reason,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

// dueQueue is what a marketplace run would do now.
type dueQueue struct {
	due                          []scrapeTarget
	upToDate, unchanged, repairs int
	shortcut                     *refreshShortcut
}

// identityOf compares spellings the way adoptStoredSpellings does.
func (m *marketplace) identityOf(u string) string {
	if idf, ok := m.dir.(studioIdentifier); ok {
		if id := idf.StudioIdentity(u); id != "" {
			return id
		}
	}
	return output.CanonicalStudioURL(u)
}

// shortcutCandidates are the creators the shortcut could skip: stamped, not
// cut off, past the window and under the ceiling. Keyed by identity.
func (m *marketplace) shortcutCandidates(creators []scrapeTarget, q queueState, now time.Time) map[string]time.Time {
	out := map[string]time.Time{}
	for _, t := range creators {
		when, ok, marked, _ := q.creator(t.url)
		if !ok || marked {
			continue
		}
		if age := now.Sub(when); age >= m.window && age < shortcutCeiling {
			out[m.identityOf(t.url)] = when
		}
	}
	return out
}

// unchangedCreators reads the activity source when some creator could be
// skipped, and returns the identities it clears. A source that failed or
// looks wrong clears nobody; only an interrupt is an error.
func (m *marketplace) unchangedCreators(ctx context.Context, creators []scrapeTarget, q queueState, now time.Time) (map[string]bool, *refreshShortcut, error) {
	lister, ok := m.dir.(creatoractivity.Lister)
	if !ok || !m.shortcut {
		return nil, nil, nil
	}
	cands := m.shortcutCandidates(creators, q, now)
	if len(cands) == 0 {
		return nil, nil, nil
	}
	if m.progress != nil {
		_, _ = fmt.Fprintf(m.progress, "Reading the video sitemap of %s to skip creators with nothing new ...\n", m.root)
	}
	act, requests, err := lister.ListCreatorActivity(scraper.WithPacer(ctx, m.pacer),
		creatoractivity.Opts{Delay: m.delay, RecentSince: now.Add(-shortcutCeiling)})
	if ctx.Err() != nil {
		return nil, nil, &exitError{code: ExitInterrupted, err: errors.New("interrupted while reading the video sitemap; nothing was scraped")}
	}
	sc := &refreshShortcut{Requests: requests}
	if err != nil {
		sc.Reason, sc.Detail = shortcutFailed, httpx.RedactError(err).Error()
		return nil, sc, nil
	}
	newest := make(map[string]time.Time, len(act.Newest))
	listed := make(map[string]bool, len(act.Newest)+len(act.Undated))
	var latest time.Time
	for u, at := range act.Newest {
		id := m.identityOf(u)
		if at.After(newest[id]) {
			newest[id] = at
		}
		listed[id] = true
		if at.After(latest) {
			latest = at
		}
	}
	for _, u := range act.Undated {
		id := m.identityOf(u)
		listed[id] = true
		delete(newest, id) // one bad date makes the creator unknown
	}
	present := 0
	for _, t := range creators {
		if listed[m.identityOf(t.url)] {
			present++
		}
	}
	switch {
	case len(newest) == 0:
		sc.Reason, sc.Detail = shortcutImplausible, "no creator in the video sitemap has a readable date"
	case float64(present) < shortcutMinShare*float64(len(creators)):
		sc.Reason = shortcutImplausible
		sc.Detail = fmt.Sprintf("the video sitemap names %s of the %s creators listed, fewer than %d%%",
			groupDigits(present), groupDigits(len(creators)), int(shortcutMinShare*100))
	case act.Entries > 0 && float64(act.Unattributed) > shortcutMaxUnattributed*float64(act.Entries):
		sc.Reason = shortcutImplausible
		sc.Detail = fmt.Sprintf("%s of its %s entries name no creator, more than %d%%",
			groupDigits(act.Unattributed), groupDigits(act.Entries), int(shortcutMaxUnattributed*100))
	case now.Sub(latest) > shortcutFreshWithin:
		sc.Reason = shortcutStale
		sc.Detail = fmt.Sprintf("its newest video is from %s, more than %s ago, so it is no longer being updated",
			latest.Format("2006-01-02"), humanAge(shortcutFreshWithin))
	case float64(act.RecentUnattributed) > shortcutMaxRecentUnattributed*float64(act.Recent):
		sc.Reason = shortcutUnattributed
		sc.Detail = fmt.Sprintf("%s of the %s entries dated within the last %d days name no creator, more than %d%%",
			groupDigits(act.RecentUnattributed), groupDigits(act.Recent), int(shortcutCeiling/(24*time.Hour)), int(shortcutMaxRecentUnattributed*100))
	}
	if sc.Reason != "" {
		return nil, sc, nil
	}
	sc.Used = true
	out := map[string]bool{}
	for id, stamp := range cands {
		if at, ok := newest[id]; ok && at.Before(stamp.Add(-shortcutMargin)) {
			out[id] = true
		}
	}
	return out, sc, nil
}

// shortcutLine is the warning's account of the shortcut, "" when not tried.
func shortcutLine(sc *refreshShortcut, unchanged int) string {
	switch {
	case sc == nil:
		return ""
	case sc.Used && unchanged == 0:
		return fmt.Sprintf("       refresh shortcut: the site's video sitemap (%d requests) clears none of the creators\n"+
			"                         past the window; all of them are visited.\n", sc.Requests)
	case sc.Used:
		return fmt.Sprintf("       refresh shortcut: the site's video sitemap (%d requests) lists no video newer than the last\n"+
			"                         scrape for %s past the window; they are skipped.\n"+
			"                         With --refresh-shortcut a creator whose new video the site lists without naming them\n"+
			"                         is not visited until its last scrape is %d days old.\n",
			sc.Requests, groupDigits(unchanged)+" "+nounFor(unchanged, "creator"), int(shortcutCeiling/(24*time.Hour)))
	}
	return fmt.Sprintf("       refresh shortcut: not used (%s): %s;\n"+
		"                         every creator past the window is due.\n", sc.Reason, sc.Detail)
}
