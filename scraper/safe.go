package scraper

import (
	"context"
	"fmt"
	"runtime/debug"
)

// Go runs fn in a new goroutine that owns out: it closes out when fn returns,
// and a panic in fn is recovered and sent as an [Error] result instead of
// killing the process. The send honours ctx, so a consumer that stopped
// reading cannot keep the goroutine alive once ctx is cancelled.
//
// fn must not close out itself, and must have stopped every goroutine that
// sends on out before it returns. A panic in a goroutine fn started is not
// recovered; use Go there too. The recovered error classifies as
// [FailureUnknown], so a traversal that hit one is never treated as complete.
func Go(ctx context.Context, out chan<- SceneResult, fn func()) {
	go func() {
		defer close(out)
		defer func() {
			if r := recover(); r != nil {
				Debugf(1, "panic in scraper goroutine: %v\n%s", r, debug.Stack())
				select {
				case out <- Error(panicError(r)):
				case <-ctx.Done():
				}
			}
		}()
		fn()
	}()
}

// panicError flattens the panic value with %v rather than wrapping it, so a
// panicking error value cannot make Classify read it as a transport failure.
func panicError(r any) error {
	return fmt.Errorf("scraper panicked: %v", r)
}

// callFetch calls fetchPage, turning a panic into an error.
func callFetch(ctx context.Context, page int,
	fetchPage func(ctx context.Context, page int) (PageResult, error),
) (res PageResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			Debugf(1, "panic in page callback: %v\n%s", r, debug.Stack())
			res, err = PageResult{}, panicError(r)
		}
	}()
	return fetchPage(ctx, page)
}
