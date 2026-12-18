package scraper

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync"
	"time"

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
	// ExpectScenes set, a walk that reaches Done or an empty page without a
	// single usable card is the same parse error; without it, Done on such a
	// page ends the walk quietly. A value below len(Cards) is read as
	// len(Cards).
	Raw int
	// Total is the listing's scene count, for progress; zero if unknown. Only
	// the first nonzero value counts.
	Total int
	// Done marks the last page.
	Done bool
	// ExpectScenes marks a listing that cannot legitimately be empty, as
	// [PageResult.ExpectScenes] does for Paginate: a page 1 with no raw cards
	// and no Done, or a walk that ends without one usable card (see Raw), is
	// then reported as a [ParseError]. Only page 1 reads it.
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
	// with no ID sends the error alone.
	Detail func(ctx context.Context, card C) (models.Scene, error)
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
	// with its last page again. A page identical to the previous one is then
	// the normal end of the listing and ends the walk quietly. Only a repeat of
	// the immediately preceding page is quiet: a repeat of an older page (A,B,A)
	// still warns. A one-page listing that clamps repeats page 1 on page 2,
	// which looks the same as a site ignoring the page number, so that is quiet
	// too.
	ClampsPastEnd bool
}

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
// last few pages', as in Paginate. That repeat is a warning, except that a
// repeat of the previous page is quiet when [CrawlConfig.ClampsPastEnd] is set. Scenes are sent as their detail
// fetch completes, so with more than one worker they do not keep listing
// order.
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
	expect := false
	sawRaw := false
	empty := 0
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
			PacerFrom(ctx).reserve(time.Now())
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
		raw := max(res.Raw, len(res.Cards))
		if raw == 0 {
			if expect && len(seen) == 0 && (sawRaw || !res.Done) {
				fail(fmt.Errorf("page %d: %w", page, ParseError("", errEmptyFirstPage)))
			}
			return skipped, failed
		}
		sawRaw = true

		if len(res.Cards) == 0 {
			empty++
			if empty >= maxEmptyPages {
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
			last := prevKey
			prevKey = key
			if recent.repeats(key) {
				if cfg.ClampsPastEnd && key == last {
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
			if expect && len(seen) == 0 {
				fail(fmt.Errorf("page %d: %w", page, ParseError("", errEmptyFirstPage)))
			}
			return skipped, failed
		}
	}
}

// crawlDetail enriches one card and sends the result, reporting false once
// ctx has ended.
func crawlDetail[C any](ctx context.Context, opts ListOpts, out chan<- SceneResult, cfg CrawlConfig[C], card C) bool {
	if !Pace(ctx, opts.Delay) {
		return false
	}
	sc, err := callDetail(ctx, cfg.Detail, card)
	if ctx.Err() != nil {
		return false
	}
	res := Scene(sc)
	if err != nil {
		res = Error(err)
		if sc.ID != "" && !cfg.DropOnDetailError {
			res = SceneWithoutDetail(sc, err)
		}
	}
	select {
	case out <- res:
		return true
	case <-ctx.Done():
		return false
	}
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
