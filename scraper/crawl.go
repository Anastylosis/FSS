package scraper

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"

	"github.com/Anastylosis/FSS/models"
)

// CrawlPage is one listing page as a [CrawlConfig.ListPage] callback reports it.
type CrawlPage[C any] struct {
	// Cards are the page's cards to enrich, in listing order, after any
	// filtering (unpublished, other studios, duplicates).
	Cards []C
	// Raw is how many cards the page held before parsing and filtering. Zero
	// ends the walk; a page whose cards all filtered out does not, but
	// maxEmptyPages such pages in a row end it with a [ParseError]: the card
	// wrapper still matches and the card parser no longer does. With page 1's
	// ExpectScenes set, a walk that ends (on Done or an empty page) without a
	// single usable card is the same parse error, Done or not. A value below
	// len(Cards) is read as len(Cards).
	Raw int
	// Total is the listing's scene count, for progress; zero if unknown. Only
	// the first nonzero value counts. It is also the evidence for a quiet end
	// on a repeated page (see [CrawlConfig.ClampsPastEnd]): a walk that has
	// handled more than a page's worth of cards fewer than Total warns.
	Total int
	// Done marks the last page.
	Done bool
	// ExpectScenes marks a listing that cannot legitimately be empty, as
	// [PageResult.ExpectScenes] does for Paginate: a walk that ends without one
	// usable card (see Raw), an empty page 1 included, is then reported as a
	// [ParseError], whether or not Done is set. It wins over Done because Done
	// is usually computed from the card count, which an empty page satisfies.
	// Leave it unset on a page where the site itself states that the listing
	// is empty. Only page 1 reads it.
	ExpectScenes bool
}

// CrawlConfig describes a listing walk feeding a detail pool for [Crawl].
type CrawlConfig[C any] struct {
	// SiteID names the scraper in debug output and is the site ID known
	// scenes are looked up under ([ListOpts.Known]).
	SiteID string
	// Workers is the scraper's default detail pool size; `--workers`
	// overrides it through [WorkerCount].
	Workers int
	// MaxPages caps the walk; zero means Paginate's safety cap.
	MaxPages int
	// ListPage fetches and parses listing page n, counted from 1.
	ListPage func(ctx context.Context, page int) (CrawlPage[C], error)
	// CardID returns a card's scene ID, for the known-scene check, the
	// in-walk dedup and the repeat guard.
	CardID func(card C) string
	// Detail fetches a card's detail page and returns the finished scene. On
	// failure it returns the error together with the scene the card alone
	// gives (ID set), which Crawl sends with [SceneWithoutDetail]; a scene
	// with no ID sends the error alone. An error wrapped with [NonFatal] says
	// the scene is complete despite it (a field that would not parse): Crawl
	// sends the scene unmarked, then the error, even with DropOnDetailError.
	// [NonFatal] says which wrapped and joined errors count.
	Detail func(ctx context.Context, card C) (models.Scene, error)
	// NoRequest, when set, reports that Detail makes no request for this card
	// (a site without detail pages, a card without a link). Crawl then calls
	// Detail without taking a pacer slot.
	NoRequest func(card C) bool
	// DropOnDetailError sends only the error when Detail fails, never the
	// listing-only scene.
	DropOnDetailError bool
	// EndOnAllKnownPage ends the walk only after a page whose cards were all
	// known, for listings that pin or bump old scenes on early pages. A card
	// already seen in this walk counts toward "all", but at least one card must
	// be newly known: a page of only a pinned scene seen earlier does not end
	// the walk. By default, as in Paginate, the page holding any newly known
	// card is the last.
	EndOnAllKnownPage bool
	// ClampsPastEnd declares that the listing answers page numbers past its end
	// with its last page again, even when it has a single page: a page
	// identical to the immediately preceding one is then always the quiet end.
	//
	// Without it, that repeat after two different pages is also a quiet end,
	// unless the listing reported a [CrawlPage.Total] and the distinct cards
	// handled so far fall short of it by more than one page's worth (the
	// largest page seen; totals are often pager estimates that overshoot by up
	// to a page). A site that stops honouring the page number part way, or caps
	// anonymous pagination, looks like a clamp, and that shortfall is what
	// tells them apart, so it warns. The second page repeating the first
	// always warns without the flag, since nothing shows the site honours the
	// page number. A repeat of an older page (A,B,A) always warns.
	ClampsPastEnd bool
}

// errNoScene joins a non-fatal Detail error that came without a scene.
var errNoScene = errors.New("no scene was built")

// Crawl walks a page-numbered listing and enriches each card in a pool of
// detail workers. It streams: each page's cards go to the pool before the
// next page is fetched. It paces every request with [Pace], sizes the pool
// with [WorkerCount], skips known cards without fetching their detail, sends
// [Progress] once and [StoppedEarly] at the end when it skipped any (unless
// the walk ended on an error that cost scenes), and recovers a panic in a
// callback into an [Error] result. A card already seen in this walk, on an
// earlier page or the same one, is skipped silently.
//
// The walk ends on a page with no raw cards, on Done, at MaxPages, on a
// listing error, after the page that held a known card (see
// EndOnAllKnownPage), after too many pages in a row with no usable card (see
// [CrawlPage.Raw]), and on a page whose ordered card IDs equal one of the
// last few pages', as in Paginate. That repeat is a warning, except a repeat
// of the previous page with [CrawlConfig.ClampsPastEnd] set, or after two
// different pages when no reported [CrawlPage.Total] says more than a page of
// cards is still missing: that is a clamped listing's end. Scenes
// are sent as their detail fetch completes, so with more than one worker they
// do not keep listing order.
//
// The first listing request takes the run's pacer slot without waiting only
// if the pacer has handed out none yet, so a scraper running several Crawls
// in a row keeps its spacing; without a pacer on ctx it is not delayed.
//
// Crawl returns once every worker has stopped and does not close out.
func Crawl[C any](ctx context.Context, opts ListOpts, out chan<- SceneResult, cfg CrawlConfig[C]) {
	maxPages := cfg.MaxPages
	if maxPages <= 0 {
		maxPages = paginateSafetyCap
	}
	workers := WorkerCount(opts, cfg.Workers)
	Debugf(1, "%s: fetching details with %d workers", cfg.SiteID, workers)

	work := make(chan C)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for card := range work {
				if !crawlDetail(ctx, opts, out, cfg, card) {
					return
				}
			}
		}()
	}

	skipped, failed := crawlWalk(ctx, opts, out, cfg, work, maxPages)
	close(work)
	wg.Wait()

	if skipped > 0 && !failed && ctx.Err() == nil {
		select {
		case out <- StoppedEarly():
		case <-ctx.Done():
		}
	}
}

// maxEmptyPages is how many pages in a row may hold raw cards but no usable
// card before the walk ends with a parse error.
const maxEmptyPages = 3

// crawlWalk runs the listing walk. It reports how many known cards it skipped,
// and failed when it ended on an error that cost scenes.
func crawlWalk[C any](ctx context.Context, opts ListOpts, out chan<- SceneResult, cfg CrawlConfig[C], work chan<- C, maxPages int) (skipped int, failed bool) {
	fail := func(err error) {
		failed = true
		select {
		case out <- Error(err):
		case <-ctx.Done():
		}
	}
	defer func() {
		if r := recover(); r != nil {
			Debugf(1, "panic in crawl walk: %v\n%s", r, debug.Stack())
			fail(panicError(r))
		}
	}()

	progressSent := false
	prevKey := ""
	keyed := 0
	expect := false
	empty := 0
	total, pageSize := 0, 0
	var recent recentPages
	seen := map[string]bool{}
	for page := 1; ; page++ {
		if ctx.Err() != nil {
			return skipped, failed
		}
		if page > maxPages {
			Debugf(1, "%s: reached %d-page cap, stopping", cfg.SiteID, maxPages)
			return skipped, failed
		}
		if page == 1 {
			if p := PacerFrom(ctx); p != nil && !p.Wait(ctx) {
				return skipped, failed
			}
		} else if !Pace(ctx, opts.Delay) {
			return skipped, failed
		}
		Debugf(1, "%s: fetching page %d", cfg.SiteID, page)

		res, err := cfg.ListPage(ctx, page)
		if err != nil {
			if ctx.Err() == nil {
				err = fmt.Errorf("page %d: %w", page, err)
				fail(err)
				// An absent sub-listing loses nothing, so a known-scene stop
				// before it still stands.
				failed = Classify(err).MissingData()
			}
			return skipped, failed
		}
		if page == 1 {
			expect = res.ExpectScenes
		}
		if total == 0 {
			total = max(res.Total, 0)
		}
		raw := max(res.Raw, len(res.Cards))
		pageSize = max(pageSize, raw)
		if raw == 0 {
			// A page cut short by cancel is not evidence of changed markup.
			if expect && len(seen) == 0 && ctx.Err() == nil {
				fail(fmt.Errorf("page %d: %w", page, ParseError("", errEmptyFirstPage)))
			}
			return skipped, failed
		}

		if len(res.Cards) == 0 {
			empty++
			if empty >= maxEmptyPages {
				if ctx.Err() != nil {
					return skipped, failed
				}
				fail(fmt.Errorf("page %d: %w", page, ParseError("", fmt.Errorf("%d pages in a row held cards but none could be parsed", empty))))
				return skipped, failed
			}
		} else {
			empty = 0
			ids := make([]string, len(res.Cards))
			for i, c := range res.Cards {
				ids[i] = cfg.CardID(c)
			}
			key := idsKey(ids)
			last, before := prevKey, keyed
			prevKey = key
			keyed++
			if recent.repeats(key) {
				short := total > 0 && len(seen)+pageSize < total
				if key == last && (cfg.ClampsPastEnd || before >= 2 && !short) {
					Debugf(1, "%s: page %d repeats the previous page, the listing's end", cfg.SiteID, page)
					return skipped, failed
				}
				Debugf(1, "%s: page %d repeats a recent page, stopping", cfg.SiteID, page)
				_, _ = fmt.Fprintf(warnWriter, "[warn] %s: page %d repeats the scenes of an earlier page, so the walk stopped there; "+
					"the site may be ignoring the page number, and scenes past this page were not fetched.\n", cfg.SiteID, page)
				return skipped, failed
			}
		}

		if !progressSent && res.Total > 0 {
			progressSent = true
			Debugf(1, "%s: %d total scenes", cfg.SiteID, res.Total)
			select {
			case out <- Progress(res.Total):
			case <-ctx.Done():
				return skipped, failed
			}
		}

		known, already := 0, 0
		for _, c := range res.Cards {
			id := cfg.CardID(c)
			if seen[id] {
				already++
				continue
			}
			seen[id] = true
			if opts.Known(cfg.SiteID, id) {
				known++
				continue
			}
			select {
			case work <- c:
			case <-ctx.Done():
				return skipped, failed
			}
		}
		skipped += known

		if known > 0 && (!cfg.EndOnAllKnownPage || known+already == len(res.Cards)) {
			Debugf(1, "%s: page %d reached stored scenes, stopping", cfg.SiteID, page)
			return skipped, failed
		}
		if res.Done {
			if expect && len(seen) == 0 && ctx.Err() == nil {
				fail(fmt.Errorf("page %d: %w", page, ParseError("", errEmptyFirstPage)))
			}
			return skipped, failed
		}
	}
}

// crawlDetail enriches one card and sends the result, reporting false once
// ctx has ended.
func crawlDetail[C any](ctx context.Context, opts ListOpts, out chan<- SceneResult, cfg CrawlConfig[C], card C) bool {
	send := func(res SceneResult) bool {
		select {
		case out <- res:
			return true
		case <-ctx.Done():
			return false
		}
	}
	noRequest, err := callNoRequest(cfg.NoRequest, card)
	if err != nil {
		return send(Error(err))
	}
	if !noRequest && !Pace(ctx, opts.Delay) {
		return false
	}
	sc, err := callDetail(ctx, cfg.Detail, card)
	if ctx.Err() != nil {
		return false
	}
	switch {
	case err == nil:
		return send(Scene(sc))
	case isNonFatal(err) && sc.ID == "":
		// Nothing was built, so this is not a problem beside a complete
		// scene: joined with an ordinary error it counts as a loss.
		return send(Error(errors.Join(err, errNoScene)))
	case isNonFatal(err):
		if !send(Scene(sc)) {
			return false
		}
		return send(Error(nonFatalReport(err)))
	case sc.ID != "" && !cfg.DropOnDetailError:
		return send(SceneWithoutDetail(sc, err))
	default:
		return send(Error(err))
	}
}

func callNoRequest[C any](noRequest func(C) bool, card C) (skip bool, err error) {
	if noRequest == nil {
		return false, nil
	}
	defer func() {
		if r := recover(); r != nil {
			Debugf(1, "panic in no-request callback: %v\n%s", r, debug.Stack())
			skip, err = false, panicError(r)
		}
	}()
	return noRequest(card), nil
}

func callDetail[C any](ctx context.Context, detail func(context.Context, C) (models.Scene, error), card C) (sc models.Scene, err error) {
	defer func() {
		if r := recover(); r != nil {
			Debugf(1, "panic in detail callback: %v\n%s", r, debug.Stack())
			sc, err = models.Scene{}, panicError(r)
		}
	}()
	return detail(ctx, card)
}
