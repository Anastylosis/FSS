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
	// ends the walk; a page whose cards all filtered out does not. A value
	// below len(Cards) is read as len(Cards).
	Raw int
	// Total is the listing's scene count, for progress; zero if unknown.
	Total int
	// Done marks the last page.
	Done bool
	// ExpectScenes marks a listing that cannot legitimately be empty, as
	// [PageResult.ExpectScenes] does for Paginate: a page 1 with no raw cards
	// and no Done is then reported as a [ParseError].
	// Only page 1 reads it.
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
	// CardID returns a card's scene ID, for the known-scene check and the
	// repeat guard.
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
	// known, for listings that pin or bump old scenes on early pages. By
	// default, as in Paginate, the page holding any known card is the last.
	EndOnAllKnownPage bool
}

// Crawl walks a page-numbered listing and enriches each card in a pool of
// detail workers. It streams: each page's cards go to the pool before the
// next page is fetched. It paces every request with [Pace], sizes the pool
// with [WorkerCount], skips known cards without fetching their detail, sends
// [Progress] once and [StoppedEarly] at the end when it skipped any, and
// recovers a panic in a callback into an [Error] result.
//
// The walk ends on a page with no raw cards, on Done, on a page whose cards
// were all seen earlier in this walk, at MaxPages, on a listing error, and
// after the page that held a known card (see EndOnAllKnownPage). Scenes are
// sent as their detail fetch completes, so with more than one worker they
// do not keep listing order.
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

	skipped := crawlWalk(ctx, opts, out, cfg, work, maxPages)
	close(work)
	wg.Wait()

	if skipped > 0 && ctx.Err() == nil {
		select {
		case out <- StoppedEarly():
		case <-ctx.Done():
		}
	}
}

// crawlWalk runs the listing walk and reports how many known cards it skipped.
func crawlWalk[C any](ctx context.Context, opts ListOpts, out chan<- SceneResult, cfg CrawlConfig[C], work chan<- C, maxPages int) (skipped int) {
	defer func() {
		if r := recover(); r != nil {
			Debugf(1, "panic in crawl walk: %v\n%s", r, debug.Stack())
			select {
			case out <- Error(panicError(r)):
			case <-ctx.Done():
			}
		}
	}()

	progressSent := false
	seen := map[string]bool{}
	for page := 1; ; page++ {
		if ctx.Err() != nil {
			return skipped
		}
		if page > maxPages {
			Debugf(1, "%s: reached %d-page cap, stopping", cfg.SiteID, maxPages)
			return skipped
		}
		if page == 1 {
			PacerFrom(ctx).reserve(time.Now())
		} else if !Pace(ctx, opts.Delay) {
			return skipped
		}
		Debugf(1, "%s: fetching page %d", cfg.SiteID, page)

		res, err := cfg.ListPage(ctx, page)
		if err != nil {
			if ctx.Err() == nil {
				select {
				case out <- Error(fmt.Errorf("page %d: %w", page, err)):
				case <-ctx.Done():
				}
			}
			return skipped
		}
		raw := max(res.Raw, len(res.Cards))
		if raw == 0 {
			if page == 1 && res.ExpectScenes && !res.Done {
				select {
				case out <- Error(fmt.Errorf("page %d: %w", page, ParseError("", errEmptyFirstPage))):
				case <-ctx.Done():
				}
			}
			return skipped
		}

		if len(res.Cards) > 0 {
			repeat := true
			for _, c := range res.Cards {
				if !seen[cfg.CardID(c)] {
					repeat = false
					break
				}
			}
			if repeat {
				Debugf(1, "%s: page %d repeats cards already seen, stopping", cfg.SiteID, page)
				_, _ = fmt.Fprintf(warnWriter, "[warn] %s: page %d repeats the scenes of an earlier page, so the walk stopped there; "+
					"the site may be ignoring the page number, and scenes past this page were not fetched.\n", cfg.SiteID, page)
				return skipped
			}
		}

		if !progressSent && res.Total > 0 {
			progressSent = true
			Debugf(1, "%s: %d total scenes", cfg.SiteID, res.Total)
			select {
			case out <- Progress(res.Total):
			case <-ctx.Done():
				return skipped
			}
		}

		known := 0
		for _, c := range res.Cards {
			id := cfg.CardID(c)
			seen[id] = true
			if opts.Known(cfg.SiteID, id) {
				known++
				continue
			}
			select {
			case work <- c:
			case <-ctx.Done():
				return skipped
			}
		}
		skipped += known

		if known > 0 && (!cfg.EndOnAllKnownPage || known == len(res.Cards)) {
			Debugf(1, "%s: page %d reached stored scenes, stopping", cfg.SiteID, page)
			return skipped
		}
		if res.Done {
			return skipped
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
