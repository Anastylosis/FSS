package scraper

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Anastylosis/FSS/models"
)

// pageKey builds a stable signature from a page's ordered scene IDs, used to
// detect a CMS echoing the same page (see Paginate's repeat-page guard).
func pageKey(scenes []models.Scene) string {
	ids := make([]string, len(scenes))
	for i, sc := range scenes {
		ids[i] = sc.ID
	}
	return idsKey(ids)
}

func idsKey(ids []string) string { return strings.Join(ids, "\x00") }

// recentPages holds the keys of the last repeatWindow pages, for the repeat
// guard Paginate and Crawl share.
type recentPages []string

// repeats reports whether key matches a remembered page, and remembers it if not.
func (r *recentPages) repeats(key string) bool {
	if key != "" && slices.Contains(*r, key) {
		return true
	}
	*r = append(*r, key)
	if len(*r) > repeatWindow {
		*r = (*r)[1:]
	}
	return false
}

// paginateSafetyCap is the maximum number of pages Paginate will fetch before
// stopping unconditionally. It is a backstop against a CMS that never reports
// an end (or a callback that forgets to set Done); set far above any real
// listing so it never trips in normal operation.
const paginateSafetyCap = 100000

// repeatWindow is how many recent page fingerprints the repeat guard remembers,
// enough to catch a CMS that cycles A,B,A,B or echoes its last few pages.
const repeatWindow = 8

var errEmptyFirstPage = errors.New("listing returned no scenes, but this listing is never empty; the site's markup may have changed")

// PageResult is returned by a FetchPage callback to the pagination loop.
type PageResult struct {
	Scenes []models.Scene
	Total  int
	Done   bool
	// Continue tells the loop not to treat an empty Scenes slice as
	// end-of-listing. Set it when a page legitimately yields zero Scenes but
	// more pages may still follow — either because the page's raw items all
	// filtered out (videos-only, dedup, details that failed to fetch), or
	// because pagination walks a fixed list (DVDs, years) where an empty
	// element is not the end. Callbacks that set Continue MUST also set Done at
	// the true end, or the loop will not terminate. Leave it false for the
	// common case where an empty page means the listing is exhausted.
	Continue bool
	// DetailErrors holds, by scene ID, why a scene in Scenes was built
	// without its detail page. Paginate sends each such scene with
	// [SceneWithoutDetail] instead of [Scene]. An entry that is [NonFatal]
	// (by NonFatal's rule for wrapped and joined errors) instead reports a
	// problem beside a complete scene: the scene goes out unmarked with
	// [Scene], followed by the error as a separate [Error], as in [Crawl].
	DetailErrors map[string]error
	// ExpectScenes marks a listing that cannot legitimately be empty, such as
	// a studio's full catalogue. When page 1 returns no Scenes with
	// ExpectScenes set, Paginate sends a [ParseError] for page 1 instead of
	// ending the walk quietly: the parser most likely stopped matching the
	// markup. It wins over Done, which callbacks usually compute from the
	// item count and an empty page satisfies; only Continue suppresses it.
	// Only page 1 reads it. Leave it unset for listings that may be empty (a
	// model, tag, DVD or storefront page), and on a page where the site itself
	// states that there are zero scenes.
	ExpectScenes bool
}

// knownScene is Paginate's known-scene test: the scene's own SiteID and ID
// through [ListOpts.Known], or the bare ID in KnownIDs for a scene that names
// no SiteID, as before KnownScenes existed.
func knownScene(opts ListOpts, sc models.Scene) bool {
	return opts.Known(sc.SiteID, sc.ID) || (sc.SiteID == "" && opts.KnownIDs[sc.ID])
}

// Paginate runs a page-numbered pagination loop, handling delay, context
// cancellation, progress reporting, KnownIDs early-stop, and scene
// sending. The caller provides a FetchPage callback that fetches and
// parses a single page; everything else is handled by the loop.
//
// FetchPage receives the 1-based page number and returns a PageResult.
// Set PageResult.Total on the first page for progress display. Set
// PageResult.Done to true when there are no more pages (e.g. items <
// pageSize, page >= totalPages). An empty Scenes slice also stops the
// loop, unless PageResult.Continue is set — see PageResult.Continue for
// pages that yield zero scenes but are not the end of the listing. An empty
// page 1 is an error only when the callback sets PageResult.ExpectScenes, and
// then whether or not it also sets Done, and not when ctx ended while the
// page was being fetched.
//
// Page 1 waits for the run's pacer only if the pacer has already handed out a
// slot (a request before the walk, or an earlier walk), so it keeps its
// spacing from that request; on a fresh pacer, and without a pacer on ctx, it
// is not delayed. Later pages wait through [Pace].
//
// A scene is known, and skipped, when [ListOpts.Known] reports its own
// SiteID and ID: with KnownScenes set that map alone decides, so a scene
// with the same ID on another site is not known; with only KnownIDs set the
// bare ID decides, as it always has. A scene with an empty SiteID is looked
// up under the empty site ID and, failing that, by bare ID in KnownIDs. To
// walk a listing whose order makes an early stop unsafe, clear both
// KnownIDs and KnownScenes in the opts passed here.
//
// The siteID string is used only for debug log messages.
//
// Paginate does NOT call defer close(out) — the caller's run() must
// still do that, since some scrapers do additional work after the
// pagination loop returns (e.g. worker pool teardown).
//
// Two guards bound the loop against CMSes that never report an end: a hard
// page cap (paginateSafetyCap) and repeat-page detection (a page whose scene
// IDs match one of the last few pages is the CMS echoing or cycling, so the
// loop stops). Both prevent an unbounded --full crawl when a callback forgets
// to set Done.
func Paginate(ctx context.Context, opts ListOpts, siteID string, out chan<- SceneResult,
	fetchPage func(ctx context.Context, page int) (PageResult, error),
) {
	progressSent := false
	var recentKeys recentPages
	for page := 1; ; page++ {
		if ctx.Err() != nil {
			return
		}
		if page > paginateSafetyCap {
			Debugf(1, "%s: reached %d-page safety cap, stopping", siteID, paginateSafetyCap)
			return
		}
		if page == 1 {
			if p := PacerFrom(ctx); p != nil && !p.Wait(ctx) {
				return
			}
		} else if !Pace(ctx, opts.Delay) {
			return
		}
		Debugf(1, "%s: fetching page %d", siteID, page)

		result, err := callFetch(ctx, page, fetchPage)
		if err != nil {
			select {
			case out <- Error(fmt.Errorf("page %d: %w", page, err)):
			case <-ctx.Done():
			}
			return
		}
		// A page built while the run was being cancelled may hold scenes whose
		// detail fetch was cut short; nothing from it is sent.
		if ctx.Err() != nil {
			return
		}

		// An empty Scenes slice ends the loop unless the callback asked to keep
		// going (a page that filtered to zero, or a fixed-list walk with an
		// empty element). Such callbacks signal the true end via Done.
		if len(result.Scenes) == 0 && !result.Continue {
			// A page cut short by cancel is not evidence of changed markup.
			if page == 1 && result.ExpectScenes && ctx.Err() == nil {
				select {
				case out <- Error(fmt.Errorf("page %d: %w", page, ParseError("", errEmptyFirstPage))):
				case <-ctx.Done():
				}
			}
			return
		}

		// Repeat-page detection: a CMS that ignores the page parameter echoes
		// the same scenes forever, or cycles between a few. If this page's
		// ordered scene IDs match any recent page's exactly, stop rather than loop. Comparing the whole
		// set (not just the first ID) avoids a false stop on listings that pin
		// one scene at the top of every page. (Skipped for empty Continue
		// pages, which carry no IDs to compare.)
		if len(result.Scenes) > 0 {
			if recentKeys.repeats(pageKey(result.Scenes)) {
				Debugf(1, "%s: page %d repeats a recent page's scenes, stopping", siteID, page)
				_, _ = fmt.Fprintf(warnWriter, "[warn] %s: page %d repeats the scenes of an earlier page, so the walk stopped there; "+
					"the site may be ignoring the page number, and scenes past this page were not fetched.\n", siteID, page)
				return
			}
		}

		if !progressSent && result.Total > 0 {
			progressSent = true
			Debugf(1, "%s: %d total scenes", siteID, result.Total)
			select {
			case out <- Progress(result.Total):
			case <-ctx.Done():
				return
			}
		}

		// The page in hand is already paid for, so a stored scene ends the
		// *walk*, not the page: listings routinely pin a featured scene at the
		// top or bump a re-published one, and stopping at the first known ID
		// hid every new scene behind it. Skipping known scenes and stopping at
		// the end of the page costs at most one page of sends and cannot
		// truncate a page.
		hitKnown := false
		for _, sc := range result.Scenes {
			if knownScene(opts, sc) {
				hitKnown = true
				continue
			}
			res := Scene(sc)
			var report error
			if derr, ok := result.DetailErrors[sc.ID]; ok {
				if isNonFatal(derr) {
					report = nonFatalReport(derr)
				} else {
					res = SceneWithoutDetail(sc, derr)
				}
			}
			select {
			case out <- res:
			case <-ctx.Done():
				return
			}
			if report != nil {
				select {
				case out <- Error(report):
				case <-ctx.Done():
					return
				}
			}
		}
		if hitKnown {
			Debugf(1, "%s: page %d reached stored scenes, stopping", siteID, page)
			select {
			case out <- StoppedEarly():
			case <-ctx.Done():
			}
			return
		}

		if result.Done {
			return
		}
	}
}
