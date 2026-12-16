package scraper

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

type tcard struct{ id string }

func cards(ids ...string) []tcard {
	cs := make([]tcard, len(ids))
	for i, id := range ids {
		cs[i] = tcard{id}
	}
	return cs
}

// crawlFixture serves pages[n-1] for page n, the last one with Done, and
// counts listing and detail calls.
type crawlFixture struct {
	pages     [][]tcard
	listCalls atomic.Int32
	mu        sync.Mutex
	details   []string
}

func (f *crawlFixture) config() CrawlConfig[tcard] {
	return CrawlConfig[tcard]{
		SiteID:  "site",
		Workers: 2,
		CardID:  func(c tcard) string { return c.id },
		ListPage: func(_ context.Context, page int) (CrawlPage[tcard], error) {
			f.listCalls.Add(1)
			if page > len(f.pages) {
				return CrawlPage[tcard]{}, nil
			}
			return CrawlPage[tcard]{Cards: f.pages[page-1], Done: page == len(f.pages)}, nil
		},
		Detail: func(_ context.Context, c tcard) (models.Scene, error) {
			f.mu.Lock()
			f.details = append(f.details, c.id)
			f.mu.Unlock()
			return models.Scene{ID: c.id, SiteID: "site", Title: "detail " + c.id}, nil
		},
	}
}

func runCrawl(ctx context.Context, opts ListOpts, cfg CrawlConfig[tcard]) []SceneResult {
	out := make(chan SceneResult)
	go func() {
		defer close(out)
		Crawl(ctx, opts, out, cfg)
	}()
	var got []SceneResult
	for r := range out {
		got = append(got, r)
	}
	return got
}

func sceneIDs(rs []SceneResult) []string {
	var ids []string
	for _, r := range rs {
		if r.Kind == KindScene {
			ids = append(ids, r.Scene.ID)
		}
	}
	slices.Sort(ids)
	return ids
}

func countKind(rs []SceneResult, k ResultKind) int {
	n := 0
	for _, r := range rs {
		if r.Kind == k {
			n++
		}
	}
	return n
}

func waitGoroutines(t *testing.T, before int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before {
		if time.Now().After(deadline) {
			t.Fatalf("goroutines: %d before, %d after", before, runtime.NumGoroutine())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCrawl_walksEveryPage(t *testing.T) {
	f := &crawlFixture{pages: [][]tcard{cards("1", "2"), cards("3")}}
	got := runCrawl(context.Background(), ListOpts{}, f.config())
	if ids := sceneIDs(got); !slices.Equal(ids, []string{"1", "2", "3"}) {
		t.Errorf("scenes = %v", ids)
	}
	if n := countKind(got, KindStoppedEarly) + countKind(got, KindError); n != 0 {
		t.Errorf("got %d stop/error results, want 0", n)
	}
	if f.listCalls.Load() != 2 {
		t.Errorf("listing calls = %d, want 2", f.listCalls.Load())
	}
}

func TestCrawl_streamsPagesIntoPool(t *testing.T) {
	started := make(chan struct{})
	var once sync.Once
	cfg := CrawlConfig[tcard]{
		SiteID: "site", Workers: 1,
		CardID: func(c tcard) string { return c.id },
		ListPage: func(ctx context.Context, page int) (CrawlPage[tcard], error) {
			if page == 2 {
				select {
				case <-started:
				case <-time.After(2 * time.Second):
					return CrawlPage[tcard]{}, errors.New("page 1's detail did not start before page 2 was listed")
				}
				return CrawlPage[tcard]{Cards: cards("2"), Done: true}, nil
			}
			return CrawlPage[tcard]{Cards: cards("1")}, nil
		},
		Detail: func(_ context.Context, c tcard) (models.Scene, error) {
			once.Do(func() { close(started) })
			return models.Scene{ID: c.id}, nil
		},
	}
	got := runCrawl(context.Background(), ListOpts{}, cfg)
	for _, r := range got {
		if r.Err != nil {
			t.Error(r.Err)
		}
	}
	if ids := sceneIDs(got); !slices.Equal(ids, []string{"1", "2"}) {
		t.Errorf("scenes = %v", ids)
	}
}

func TestCrawl_knownSkippedBeforeDetailAndPageFinished(t *testing.T) {
	f := &crawlFixture{pages: [][]tcard{cards("1", "2", "3"), cards("4")}}
	got := runCrawl(context.Background(), ListOpts{KnownIDs: map[string]bool{"1": true}}, f.config())
	if ids := sceneIDs(got); !slices.Equal(ids, []string{"2", "3"}) {
		t.Errorf("scenes = %v, want the rest of the page", ids)
	}
	if slices.Contains(f.details, "1") {
		t.Error("detail fetched for a known scene")
	}
	if len(f.details) != 2 {
		t.Errorf("detail calls = %v, want 2", f.details)
	}
	if f.listCalls.Load() != 1 {
		t.Errorf("listing calls = %d, want 1", f.listCalls.Load())
	}
	if got[len(got)-1].Kind != KindStoppedEarly || countKind(got, KindStoppedEarly) != 1 {
		t.Errorf("want one StoppedEarly, last; got %+v", got)
	}
}

func TestCrawl_knownScenesKeyedOnSiteID(t *testing.T) {
	f := &crawlFixture{pages: [][]tcard{cards("1", "2"), cards("3")}}
	opts := ListOpts{KnownScenes: map[SceneKey]bool{{SiteID: "site", ID: "2"}: true}}
	got := runCrawl(context.Background(), opts, f.config())
	if ids := sceneIDs(got); !slices.Equal(ids, []string{"1"}) || countKind(got, KindStoppedEarly) != 1 {
		t.Errorf("scenes = %v, results %+v", ids, got)
	}

	f = &crawlFixture{pages: [][]tcard{cards("1", "2"), cards("3")}}
	opts = ListOpts{KnownScenes: map[SceneKey]bool{{SiteID: "other", ID: "2"}: true}, KnownIDs: map[string]bool{"2": true}}
	got = runCrawl(context.Background(), opts, f.config())
	if ids := sceneIDs(got); len(ids) != 3 || countKind(got, KindStoppedEarly) != 0 {
		t.Errorf("another site's scene counted as known: %v", ids)
	}
}

func TestCrawl_endOnAllKnownPage(t *testing.T) {
	f := &crawlFixture{pages: [][]tcard{cards("9", "1"), cards("2"), cards("8", "7"), cards("3")}}
	cfg := f.config()
	cfg.EndOnAllKnownPage = true
	opts := ListOpts{KnownIDs: map[string]bool{"9": true, "8": true, "7": true}}
	got := runCrawl(context.Background(), opts, cfg)
	if ids := sceneIDs(got); !slices.Equal(ids, []string{"1", "2"}) {
		t.Errorf("scenes = %v", ids)
	}
	if f.listCalls.Load() != 3 {
		t.Errorf("listing calls = %d, want 3", f.listCalls.Load())
	}
	if countKind(got, KindStoppedEarly) != 1 {
		t.Error("want StoppedEarly")
	}

	// A skipped scene on a walk that ran to its last page still reports it.
	f = &crawlFixture{pages: [][]tcard{cards("1", "9")}}
	cfg = f.config()
	cfg.EndOnAllKnownPage = true
	got = runCrawl(context.Background(), opts, cfg)
	if countKind(got, KindStoppedEarly) != 1 {
		t.Error("want StoppedEarly after skipping a known scene")
	}
}

func TestCrawl_pacesListingAndDetail(t *testing.T) {
	const delay = 15 * time.Millisecond
	f := &crawlFixture{pages: [][]tcard{cards("1", "2"), cards("3", "4")}}
	var mu sync.Mutex
	var last time.Time
	cfg := f.config()
	cfg.Workers = 4
	detail := cfg.Detail
	cfg.Detail = func(ctx context.Context, c tcard) (models.Scene, error) {
		mu.Lock()
		last = time.Now()
		mu.Unlock()
		return detail(ctx, c)
	}
	ctx := WithPacer(context.Background(), NewPacer(delay))
	start := time.Now()
	runCrawl(ctx, ListOpts{Delay: delay}, cfg)
	// Six requests, the first unpaced: five slots one delay apart.
	if got := last.Sub(start); got < 5*delay-2*time.Millisecond {
		t.Errorf("last request %v after start, want at least %v", got, 5*delay)
	}
}

func TestCrawl_poolSizedByWorkerCount(t *testing.T) {
	for _, tc := range []struct{ flag, def, want int }{{0, 3, 3}, {2, 3, 2}} {
		var inflight, peak atomic.Int32
		ids := make([]string, 8)
		for i := range ids {
			ids[i] = fmt.Sprint(i)
		}
		f := &crawlFixture{pages: [][]tcard{cards(ids...)}}
		cfg := f.config()
		cfg.Workers = tc.def
		cfg.Detail = func(_ context.Context, c tcard) (models.Scene, error) {
			n := inflight.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			deadline := time.Now().Add(300 * time.Millisecond)
			for inflight.Load() < int32(tc.want) && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			time.Sleep(5 * time.Millisecond)
			inflight.Add(-1)
			return models.Scene{ID: c.id}, nil
		}
		runCrawl(context.Background(), ListOpts{Workers: tc.flag}, cfg)
		if peak.Load() != int32(tc.want) {
			t.Errorf("workers flag %d default %d: peak %d, want %d", tc.flag, tc.def, peak.Load(), tc.want)
		}
	}
}

func TestCrawl_detailFailure(t *testing.T) {
	fail := errors.New("detail 500")
	newCfg := func(listing bool) CrawlConfig[tcard] {
		f := &crawlFixture{pages: [][]tcard{cards("1", "2")}}
		cfg := f.config()
		cfg.Detail = func(_ context.Context, c tcard) (models.Scene, error) {
			if c.id == "2" {
				if !listing {
					return models.Scene{}, fail
				}
				return models.Scene{ID: "2", Title: "from card"}, fail
			}
			return models.Scene{ID: c.id}, nil
		}
		return cfg
	}

	got := runCrawl(context.Background(), ListOpts{}, newCfg(true))
	var marked int
	for _, r := range got {
		if r.Kind == KindScene && r.Scene.ID == "2" {
			marked++
			if !r.Scene.DetailMissing || !errors.Is(r.Err, fail) {
				t.Errorf("listing-only scene = %+v, want marked with the error", r)
			}
		}
	}
	if marked != 1 || countKind(got, KindError) != 0 {
		t.Errorf("want one marked scene and no separate error, got %+v", got)
	}

	got = runCrawl(context.Background(), ListOpts{}, newCfg(false))
	if ids := sceneIDs(got); !slices.Equal(ids, []string{"1"}) || countKind(got, KindError) != 1 {
		t.Errorf("scene without ID: got %+v, want scene 1 and one error", got)
	}

	cfg := newCfg(true)
	cfg.DropOnDetailError = true
	got = runCrawl(context.Background(), ListOpts{}, cfg)
	if ids := sceneIDs(got); !slices.Equal(ids, []string{"1"}) || countKind(got, KindError) != 1 {
		t.Errorf("drop: got %+v, want scene 1 and one error", got)
	}
}

func TestCrawl_endsOnRawCountNotParsedCards(t *testing.T) {
	var calls atomic.Int32
	cfg := CrawlConfig[tcard]{
		SiteID: "site", Workers: 1,
		CardID: func(c tcard) string { return c.id },
		ListPage: func(_ context.Context, page int) (CrawlPage[tcard], error) {
			calls.Add(1)
			switch page {
			case 1:
				return CrawlPage[tcard]{Raw: 3}, nil // every card filtered out
			case 2:
				return CrawlPage[tcard]{Cards: cards("5"), Raw: 3}, nil
			}
			return CrawlPage[tcard]{}, nil
		},
		Detail: func(_ context.Context, c tcard) (models.Scene, error) { return models.Scene{ID: c.id}, nil },
	}
	got := runCrawl(context.Background(), ListOpts{}, cfg)
	if ids := sceneIDs(got); !slices.Equal(ids, []string{"5"}) {
		t.Errorf("scenes = %v", ids)
	}
	if calls.Load() != 3 {
		t.Errorf("listing calls = %d, want 3", calls.Load())
	}
}

func TestCrawl_repeatGuard(t *testing.T) {
	var warned bytes.Buffer
	warnWriter = &warned
	t.Cleanup(func() { warnWriter = os.Stderr })

	var calls atomic.Int32
	cfg := CrawlConfig[tcard]{
		SiteID: "site", Workers: 1,
		CardID: func(c tcard) string { return c.id },
		ListPage: func(_ context.Context, page int) (CrawlPage[tcard], error) {
			calls.Add(1)
			if page == 1 {
				return CrawlPage[tcard]{Cards: cards("1", "2")}, nil
			}
			return CrawlPage[tcard]{Cards: cards("3", "4")}, nil // clamped to the last page
		},
		Detail: func(_ context.Context, c tcard) (models.Scene, error) { return models.Scene{ID: c.id}, nil },
	}
	got := runCrawl(context.Background(), ListOpts{}, cfg)
	if ids := sceneIDs(got); len(ids) != 4 {
		t.Errorf("scenes = %v", ids)
	}
	if calls.Load() != 3 {
		t.Errorf("listing calls = %d, want 3", calls.Load())
	}
	if !strings.Contains(warned.String(), "page 3 repeats") {
		t.Errorf("warning = %q", warned.String())
	}
}

func TestCrawl_pageCap(t *testing.T) {
	var calls atomic.Int32
	cfg := CrawlConfig[tcard]{
		SiteID: "site", Workers: 1, MaxPages: 3,
		CardID: func(c tcard) string { return c.id },
		ListPage: func(_ context.Context, page int) (CrawlPage[tcard], error) {
			calls.Add(1)
			return CrawlPage[tcard]{Cards: cards(fmt.Sprint(page))}, nil
		},
		Detail: func(_ context.Context, c tcard) (models.Scene, error) { return models.Scene{ID: c.id}, nil },
	}
	got := runCrawl(context.Background(), ListOpts{}, cfg)
	if calls.Load() != 3 || len(sceneIDs(got)) != 3 {
		t.Errorf("listing calls = %d, scenes %v", calls.Load(), sceneIDs(got))
	}
}

func TestCrawl_expectScenesOnEmptyFirstPage(t *testing.T) {
	for _, tc := range []struct {
		expect, done bool
		wantErr      bool
	}{{true, false, true}, {false, false, false}, {true, true, false}} {
		cfg := CrawlConfig[tcard]{
			SiteID: "site",
			CardID: func(c tcard) string { return c.id },
			ListPage: func(context.Context, int) (CrawlPage[tcard], error) {
				return CrawlPage[tcard]{ExpectScenes: tc.expect, Done: tc.done}, nil
			},
			Detail: func(context.Context, tcard) (models.Scene, error) { return models.Scene{}, nil },
		}
		got := runCrawl(context.Background(), ListOpts{}, cfg)
		if gotErr := countKind(got, KindError) == 1; gotErr != tc.wantErr {
			t.Errorf("expect=%v done=%v: results %+v", tc.expect, tc.done, got)
		}
		if tc.wantErr && Classify(got[0].Err) != FailureParse {
			t.Errorf("error %v classifies as %v, want parse", got[0].Err, Classify(got[0].Err))
		}
	}
}

func TestCrawl_progressOnceFirst(t *testing.T) {
	cfg := CrawlConfig[tcard]{
		SiteID: "site", Workers: 1,
		CardID: func(c tcard) string { return c.id },
		ListPage: func(_ context.Context, page int) (CrawlPage[tcard], error) {
			return CrawlPage[tcard]{Cards: cards(fmt.Sprint(page)), Total: 40 + page, Done: page == 2}, nil
		},
		Detail: func(_ context.Context, c tcard) (models.Scene, error) { return models.Scene{ID: c.id}, nil },
	}
	got := runCrawl(context.Background(), ListOpts{}, cfg)
	if got[0].Kind != KindTotal || got[0].Total != 41 || countKind(got, KindTotal) != 1 {
		t.Errorf("results %+v, want one Progress(41) first", got)
	}
}

func TestCrawl_listingErrorEndsWalk(t *testing.T) {
	cfg := CrawlConfig[tcard]{
		SiteID: "site", Workers: 1,
		CardID: func(c tcard) string { return c.id },
		ListPage: func(_ context.Context, page int) (CrawlPage[tcard], error) {
			if page == 2 {
				return CrawlPage[tcard]{}, errors.New("503")
			}
			return CrawlPage[tcard]{Cards: cards("1")}, nil
		},
		Detail: func(_ context.Context, c tcard) (models.Scene, error) { return models.Scene{ID: c.id}, nil },
	}
	got := runCrawl(context.Background(), ListOpts{}, cfg)
	if countKind(got, KindError) != 1 || len(sceneIDs(got)) != 1 {
		t.Errorf("results %+v", got)
	}
}

func TestCrawl_panicsBecomeErrors(t *testing.T) {
	before := runtime.NumGoroutine()
	f := &crawlFixture{pages: [][]tcard{cards("1", "2", "3")}}
	cfg := f.config()
	cfg.Detail = func(_ context.Context, c tcard) (models.Scene, error) {
		if c.id == "2" {
			panic("bad markup")
		}
		return models.Scene{ID: c.id}, nil
	}
	got := runCrawl(context.Background(), ListOpts{}, cfg)
	if ids := sceneIDs(got); !slices.Equal(ids, []string{"1", "3"}) {
		t.Errorf("scenes = %v", ids)
	}
	if countKind(got, KindError) != 1 {
		t.Errorf("results %+v, want one panic error", got)
	}

	cfg.ListPage = func(context.Context, int) (CrawlPage[tcard], error) { panic("listing") }
	got = runCrawl(context.Background(), ListOpts{}, cfg)
	if len(got) != 1 || got[0].Kind != KindError || !strings.Contains(got[0].Err.Error(), "panicked") {
		t.Errorf("results %+v, want one panic error", got)
	}
	waitGoroutines(t, before)
}

func TestCrawl_cancelMidListing(t *testing.T) {
	before := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &crawlFixture{pages: [][]tcard{cards("1", "2")}}
	cfg := f.config()
	cfg.ListPage = func(ctx context.Context, page int) (CrawlPage[tcard], error) {
		if page == 2 {
			cancel()
			<-ctx.Done()
			return CrawlPage[tcard]{}, ctx.Err()
		}
		return CrawlPage[tcard]{Cards: f.pages[0]}, nil
	}
	out := make(chan SceneResult)
	done := make(chan struct{})
	go func() {
		defer close(done)
		Crawl(ctx, ListOpts{}, out, cfg)
	}()
	// Read nothing: Crawl must still return.
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Crawl did not return after cancel")
	}
	waitGoroutines(t, before)
}

func TestCrawl_cancelMidDetail(t *testing.T) {
	before := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ids := make([]string, 10)
	for i := range ids {
		ids[i] = fmt.Sprint(i)
	}
	inDetail := make(chan struct{}, 10)
	cfg := CrawlConfig[tcard]{
		SiteID: "site", Workers: 3,
		CardID: func(c tcard) string { return c.id },
		ListPage: func(_ context.Context, page int) (CrawlPage[tcard], error) {
			return CrawlPage[tcard]{Cards: cards(ids...), Done: true}, nil
		},
		Detail: func(ctx context.Context, c tcard) (models.Scene, error) {
			inDetail <- struct{}{}
			<-ctx.Done()
			return models.Scene{ID: c.id, Title: "card only"}, ctx.Err()
		},
	}
	out := make(chan SceneResult)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(out)
		Crawl(ctx, ListOpts{}, out, cfg)
	}()
	<-inDetail
	cancel()
	var got []SceneResult
	for r := range out {
		got = append(got, r)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Crawl did not return after cancel")
	}
	if countKind(got, KindScene) != 0 {
		t.Errorf("scenes sent after cancel: %+v", got)
	}
	waitGoroutines(t, before)
}
