package testutil

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

// RequestCounter counts requests a test server answered.
type RequestCounter struct{ n atomic.Int64 }

// Hit records one request.
func (c *RequestCounter) Hit() { c.n.Add(1) }

// Count is the number of requests recorded.
func (c *RequestCounter) Count() int { return int(c.n.Load()) }

// AssertOneSlotPerRequest runs run under a run-wide pacer that an earlier
// request has already used, as in a marketplace run or the second target of
// a site, and fails unless run took exactly one pacer slot per request the
// counter saw.
//
// Pacer is concrete, so the slots are read off its schedule: slot k falls at
// start+k*delay, so a last Wait after run returns at start+(slots+1)*delay.
// delay must comfortably exceed one loopback round trip.
func AssertOneSlotPerRequest(t *testing.T, delay time.Duration, requests *RequestCounter, run func(ctx context.Context)) {
	t.Helper()
	p := scraper.NewPacer(delay)
	ctx := scraper.WithPacer(context.Background(), p)
	start := time.Now()
	p.Wait(ctx)
	before := requests.Count()
	run(ctx)
	p.Wait(ctx)
	slots := int((time.Since(start)+delay/2)/delay) - 1
	if n := requests.Count() - before; slots != n || n == 0 {
		t.Errorf("%d requests took %d pacer slots, want one slot each", n, slots)
	}
}

// Drain reads ch to its end and returns the errors it carried.
func Drain(ch <-chan scraper.SceneResult) []error {
	var errs []error
	for r := range ch {
		if r.Err != nil && r.Kind == scraper.KindError {
			errs = append(errs, r.Err)
		}
	}
	return errs
}
