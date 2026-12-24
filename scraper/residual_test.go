package scraper

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

// A repeat of the previous page after two different pages is a quiet end
// unless the listing's own total says more than a page is missing.
func TestCrawl_quietEndNeedsTheTotal(t *testing.T) {
	for _, tc := range []struct {
		name  string
		total int
		clamp bool
		warn  bool
	}{
		{"total matches cards seen", 4, false, false},
		{"total within a page", 6, false, false},
		{"total far above", 40, false, true},
		{"no total", 0, false, false},
		{"flag with total far above", 40, true, false},
	} {
		warned := captureWarn(t)
		var calls atomic.Int32
		cfg := pagedConfig(&calls,
			CrawlPage[tcard]{Cards: cards("1", "2"), Total: tc.total},
			CrawlPage[tcard]{Cards: cards("3", "4")},
			CrawlPage[tcard]{Cards: cards("3", "4")})
		cfg.ClampsPastEnd = tc.clamp
		got := runCrawl(context.Background(), ListOpts{}, cfg)
		if len(sceneIDs(got)) != 4 || calls.Load() != 3 || countKind(got, KindError) != 0 {
			t.Errorf("%s: calls %d, results %+v", tc.name, calls.Load(), got)
		}
		if (warned.Len() > 0) != tc.warn {
			t.Errorf("%s: warn = %q, want warning %v", tc.name, warned.String(), tc.warn)
		}
	}
}

func TestIsNonFatal(t *testing.T) {
	hard := errors.New("detail 503")
	bad := ParseError("u", errors.New("bad date"))
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"plain", NonFatal(bad), true},
		{"wrapped", fmt.Errorf("scene 1: %w", NonFatal(bad)), true},
		{"joined with a hard error", errors.Join(hard, NonFatal(bad)), false},
		{"wrapped join with a hard error", fmt.Errorf("x: %w", errors.Join(NonFatal(bad), hard)), false},
		{"two %w, one hard", fmt.Errorf("%w; %w", NonFatal(bad), hard), false},
		{"joined NonFatals", errors.Join(NonFatal(bad), fmt.Errorf("y: %w", NonFatal(bad))), true},
		{"ordinary", hard, false},
		{"NonFatal inside a parse error", ParseError("u", NonFatal(hard)), true},
	} {
		if got := isNonFatal(tc.err); got != tc.want {
			t.Errorf("%s: isNonFatal = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCrawl_nonFatalOnlyOnTheLinearChain(t *testing.T) {
	hard := errors.New("detail 503")
	bad := ParseError("u", errors.New("bad date"))
	for _, tc := range []struct {
		name   string
		err    error
		marked bool
	}{
		{"plain", NonFatal(bad), false},
		{"wrapped", fmt.Errorf("scene: %w", NonFatal(bad)), false},
		{"joined with a hard error", errors.Join(hard, NonFatal(bad)), true},
		{"joined NonFatals", errors.Join(NonFatal(bad), NonFatal(bad)), false},
	} {
		var calls atomic.Int32
		cfg := pagedConfig(&calls, CrawlPage[tcard]{Cards: cards("1"), Done: true})
		cfg.Detail = func(_ context.Context, c tcard) (models.Scene, error) {
			return models.Scene{ID: c.id, Title: "t"}, tc.err
		}
		got := runCrawl(context.Background(), ListOpts{}, cfg)
		if tc.marked {
			if len(got) != 1 || got[0].Kind != KindScene || !got[0].Scene.DetailMissing || !errors.Is(got[0].Err, hard) {
				t.Errorf("%s: results %+v, want one marked scene carrying the whole error", tc.name, got)
			}
			continue
		}
		if len(got) != 2 || got[0].Scene.DetailMissing || got[0].Err != nil || got[1].Kind != KindError || !errors.Is(got[1].Err, bad) {
			t.Errorf("%s: results %+v, want an unmarked scene then the error", tc.name, got)
		}
	}
}

func TestPaginate_nonFatalDetailErrors(t *testing.T) {
	hard := errors.New("detail 503")
	bad := ParseError("u", errors.New("bad date"))
	got := runPaginate(t, ListOpts{}, func(context.Context, int) (PageResult, error) {
		return PageResult{
			Scenes: []models.Scene{scene("a"), scene("b"), scene("c")},
			DetailErrors: map[string]error{
				"a": NonFatal(bad),
				"b": errors.Join(hard, NonFatal(bad)),
			},
			Done: true,
		}, nil
	})
	if len(got) != 4 {
		t.Fatalf("results %+v, want 4", got)
	}
	if a := got[0]; a.Kind != KindScene || a.Scene.ID != "a" || a.Scene.DetailMissing || a.Err != nil {
		t.Errorf("a = %+v, want an unmarked scene", a)
	}
	// The wrapper stays on, so the receiver can tell nothing went missing.
	if e := got[1]; e.Kind != KindError || !errors.Is(e.Err, bad) || !IsNonFatal(e.Err) || Classify(e.Err) != FailureParse {
		t.Errorf("after a = %+v, want the parse error, still marked non-fatal", e)
	}
	if b := got[2]; b.Scene.ID != "b" || !b.Scene.DetailMissing || !errors.Is(b.Err, hard) {
		t.Errorf("b = %+v, want a marked scene", b)
	}
	if c := got[3]; c.Scene.ID != "c" || c.Scene.DetailMissing || c.Err != nil {
		t.Errorf("c = %+v, want a plain scene", c)
	}
}

// A page 1 cut short by cancel is not reported as a markup change.
func TestPaginate_cancelDuringFirstPageIsNoParseError(t *testing.T) {
	for range 20 {
		ctx, cancel := context.WithCancel(context.Background())
		out := make(chan SceneResult, 10)
		Paginate(ctx, ListOpts{}, "test", out, func(context.Context, int) (PageResult, error) {
			cancel()
			return PageResult{ExpectScenes: true}, nil
		})
		close(out)
		if got := collectResults(out); len(got) != 0 {
			t.Fatalf("results %+v, want none", got)
		}
	}
}

func TestCrawl_cancelDuringFirstPageIsNoParseError(t *testing.T) {
	for _, tc := range []struct {
		page     CrawlPage[tcard]
		cancelOn int
	}{
		{CrawlPage[tcard]{ExpectScenes: true}, 1},
		{CrawlPage[tcard]{ExpectScenes: true, Raw: 3, Done: true}, 1},
		{CrawlPage[tcard]{Raw: 3}, maxEmptyPages},
	} {
		for range 20 {
			ctx, cancel := context.WithCancel(context.Background())
			cfg := pagedConfig(new(atomic.Int32))
			cfg.ListPage = func(_ context.Context, page int) (CrawlPage[tcard], error) {
				if page == tc.cancelOn {
					cancel()
				}
				return tc.page, nil
			}
			out := make(chan SceneResult, 10)
			Crawl(ctx, ListOpts{}, out, cfg)
			close(out)
			if got := collectResults(out); len(got) != 0 {
				t.Errorf("page %+v: results %+v, want none", tc.page, got)
				break
			}
		}
	}
}

// Page 1 of a second walk on one pacer keeps its spacing; a lone walk's first
// request is not delayed.
func TestPaginate_firstPageWaitsOnAUsedPacer(t *testing.T) {
	const delay = 60 * time.Millisecond
	ctx := WithPacer(context.Background(), NewPacer(delay))
	var at []time.Time
	start := time.Now()
	for range 2 {
		out := make(chan SceneResult, 10)
		Paginate(ctx, ListOpts{Delay: delay}, "test", out, func(_ context.Context, page int) (PageResult, error) {
			at = append(at, time.Now())
			return PageResult{Scenes: []models.Scene{scene(fmt.Sprint(len(at)))}, Done: true}, nil
		})
	}
	if len(at) != 2 {
		t.Fatalf("fetched %d pages, want 2", len(at))
	}
	if first := at[0].Sub(start); first > delay/2 {
		t.Errorf("first request delayed %v", first)
	}
	if gap := at[1].Sub(at[0]); gap < delay*9/10 {
		t.Errorf("second walk's page 1 came %v after the first, want >= %v", gap, delay)
	}

	// No pacer: page 1 is not delayed even with a delay set.
	start = time.Now()
	runPaginate(t, ListOpts{Delay: time.Second}, func(context.Context, int) (PageResult, error) {
		if d := time.Since(start); d > 200*time.Millisecond {
			t.Errorf("page 1 without a pacer delayed %v", d)
		}
		return PageResult{Done: true}, nil
	})
}

// Paginate and Crawl send a non-fatal error still wrapped, so the receiver
// can tell it from one that cost data.
func TestNonFatalErrorsArriveMarked(t *testing.T) {
	bad := NonFatal(ParseError("https://example.com/s/1", errors.New("unreadable date")))
	collect := func(ch <-chan SceneResult) (scenes int, errs []error) {
		for r := range ch {
			switch r.Kind {
			case KindScene:
				scenes++
				if r.Err != nil {
					t.Errorf("scene %s is marked: %v", r.Scene.ID, r.Err)
				}
			case KindError:
				errs = append(errs, r.Err)
			}
		}
		return scenes, errs
	}
	check := func(name string, scenes int, errs []error) {
		if scenes != 1 || len(errs) != 1 || !IsNonFatal(errs[0]) || Classify(errs[0]) != FailureParse {
			t.Errorf("%s: scenes=%d errs=%v, want one scene and one non-fatal parse error", name, scenes, errs)
		}
	}

	out := make(chan SceneResult)
	go func() {
		defer close(out)
		Paginate(context.Background(), ListOpts{}, "s", out, func(context.Context, int) (PageResult, error) {
			return PageResult{
				Scenes:       []models.Scene{{ID: "1", SiteID: "s", Title: "One"}},
				DetailErrors: map[string]error{"1": bad},
				Done:         true,
			}, nil
		})
	}()
	scenes, errs := collect(out)
	check("Paginate", scenes, errs)

	out = make(chan SceneResult)
	go func() {
		defer close(out)
		Crawl(context.Background(), ListOpts{}, out, CrawlConfig[string]{
			SiteID: "s",
			CardID: func(c string) string { return c },
			ListPage: func(context.Context, int) (CrawlPage[string], error) {
				return CrawlPage[string]{Cards: []string{"1"}, Raw: 1, Done: true}, nil
			},
			Detail: func(_ context.Context, c string) (models.Scene, error) {
				return models.Scene{ID: c, SiteID: "s", Title: "One"}, bad
			},
		})
	}()
	scenes, errs = collect(out)
	check("Crawl", scenes, errs)

	if IsNonFatal(ParseError("u", errors.New("x"))) || IsNonFatal(nil) {
		t.Error("IsNonFatal is true for an ordinary or nil error")
	}
}

// A callback that returns after the run was cancelled may hand back scenes
// whose detail fetch was cut short: Paginate sends none of them.
func TestPaginate_dropsThePageBuiltDuringCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	out := make(chan SceneResult, 8)
	Paginate(ctx, ListOpts{}, "s", out, func(context.Context, int) (PageResult, error) {
		cancel()
		return PageResult{Scenes: []models.Scene{{ID: "1", SiteID: "s", Title: "half-built"}}, Done: true}, nil
	})
	close(out)
	for r := range out {
		t.Errorf("got %+v after cancel, want nothing", r.Kind)
	}
}

// A Detail that returns no scene with a non-fatal error lost the scene: the
// error must not read as "nothing went missing".
func TestCrawl_nonFatalWithoutASceneIsALoss(t *testing.T) {
	out := make(chan SceneResult, 4)
	Crawl(context.Background(), ListOpts{}, out, CrawlConfig[string]{
		SiteID: "s",
		CardID: func(c string) string { return c },
		ListPage: func(context.Context, int) (CrawlPage[string], error) {
			return CrawlPage[string]{Cards: []string{"1"}, Raw: 1, Done: true}, nil
		},
		Detail: func(context.Context, string) (models.Scene, error) {
			return models.Scene{}, NonFatal(ParseError("u", errors.New("unreadable date")))
		},
	})
	close(out)
	n := 0
	for r := range out {
		n++
		if r.Kind != KindError || IsNonFatal(r.Err) {
			t.Errorf("got %v (non-fatal=%v), want one ordinary error", r.Kind, IsNonFatal(r.Err))
		}
	}
	if n != 1 {
		t.Errorf("got %d results, want 1", n)
	}
}
