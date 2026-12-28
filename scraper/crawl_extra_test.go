package scraper

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

func TestNonFatal(t *testing.T) {
	if NonFatal(nil) != nil {
		t.Error("NonFatal(nil) != nil")
	}
	inner := ParseError("u", errors.New("bad date"))
	err := NonFatal(inner)
	var se *ScrapeError
	if !errors.Is(err, inner) || !errors.As(err, &se) || !errors.Is(errors.Unwrap(err), inner) || err.Error() != inner.Error() {
		t.Errorf("wrapper is not transparent: %v", err)
	}
	if Classify(err) != FailureParse || Classify(NonFatal(AbsentError("", errors.New("x")))) != FailureAbsent {
		t.Error("NonFatal changed the classification")
	}
}

func TestCrawl_nonFatalDetailError(t *testing.T) {
	inner := ParseError("u", errors.New("bad date"))
	for _, drop := range []bool{false, true} {
		var calls atomic.Int32
		cfg := pagedConfig(&calls, CrawlPage[tcard]{Cards: cards("1"), Done: true})
		cfg.DropOnDetailError = drop
		cfg.Detail = func(_ context.Context, c tcard) (models.Scene, error) {
			return models.Scene{ID: c.id, Title: "full"}, NonFatal(inner)
		}
		got := runCrawl(context.Background(), ListOpts{}, cfg)
		if len(got) != 2 || got[0].Kind != KindScene || got[1].Kind != KindError {
			t.Fatalf("drop=%v: results %+v, want scene then error", drop, got)
		}
		if got[0].Scene.DetailMissing || got[0].Err != nil || got[0].Scene.Title != "full" {
			t.Errorf("drop=%v: scene %+v, want it complete and unmarked", drop, got[0])
		}
		if !errors.Is(got[1].Err, inner) || !IsNonFatal(got[1].Err) || Classify(got[1].Err) != FailureParse {
			t.Errorf("drop=%v: error %v, want the parse error, still marked non-fatal", drop, got[1].Err)
		}
	}
}

func TestCrawl_noRequestSkipsThePacer(t *testing.T) {
	const delay = 40 * time.Millisecond
	for _, tc := range []struct {
		noRequest bool
		slots     int
	}{{true, 1}, {false, 4}} {
		var calls atomic.Int32
		cfg := pagedConfig(&calls, CrawlPage[tcard]{Cards: cards("1", "2", "3"), Done: true})
		var asked atomic.Int32
		cfg.NoRequest = func(tcard) bool { asked.Add(1); return tc.noRequest }
		p := NewPacer(delay)
		start := time.Now()
		got := runCrawl(WithPacer(context.Background(), p), ListOpts{Delay: delay}, cfg)
		if len(sceneIDs(got)) != 3 || asked.Load() != 3 {
			t.Fatalf("noRequest=%v: results %+v, asked %d", tc.noRequest, got, asked.Load())
		}
		p.mu.Lock()
		slots := int((p.next.Sub(start) + delay/2) / delay)
		p.mu.Unlock()
		if slots != tc.slots {
			t.Errorf("noRequest=%v: %d pacer slots, want %d", tc.noRequest, slots, tc.slots)
		}
	}
}

func TestCrawl_noRequestPanicIsAnError(t *testing.T) {
	var calls atomic.Int32
	cfg := pagedConfig(&calls, CrawlPage[tcard]{Cards: cards("1", "2"), Done: true})
	cfg.NoRequest = func(c tcard) bool {
		if c.id == "2" {
			panic("boom")
		}
		return true
	}
	got := runCrawl(context.Background(), ListOpts{}, cfg)
	if ids := sceneIDs(got); len(ids) != 1 || ids[0] != "1" || countKind(got, KindError) != 1 {
		t.Errorf("results %+v, want scene 1 and one error", got)
	}
}

// Each Crawl's first listing request skips the wait only on a fresh pacer, so
// a second Crawl in the same run keeps its spacing.
func TestCrawl_sequentialCrawlsKeepSpacing(t *testing.T) {
	const delay = 40 * time.Millisecond
	ctx := WithPacer(context.Background(), NewPacer(delay))
	var mu sync.Mutex
	var at []time.Time
	start := time.Now()
	for range 2 {
		var calls atomic.Int32
		cfg := pagedConfig(&calls, CrawlPage[tcard]{Raw: 1, Done: true})
		list := cfg.ListPage
		cfg.ListPage = func(ctx context.Context, page int) (CrawlPage[tcard], error) {
			mu.Lock()
			at = append(at, time.Now())
			mu.Unlock()
			return list(ctx, page)
		}
		runCrawl(ctx, ListOpts{Delay: delay}, cfg)
	}
	if len(at) != 2 || at[1].Sub(start) < delay-5*time.Millisecond {
		t.Errorf("listing requests at %v, want them %v apart", at, delay)
	}
}
