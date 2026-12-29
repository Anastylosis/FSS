// Package scaletest checks in tests that work does not grow faster than its
// input. It compares two sizes on the same machine, so that a slow one, the race
// detector and coverage make no difference.
package scaletest

import (
	"testing"
	"time"
)

const (
	growth = 8
	limit  = 30 // linear work takes 8 times as long, quadratic 64 times
	rounds = 5
)

// Linear fails when work on 8*n takes far more than 8 times as long as on n.
// prepare is not timed; it returns the work, which must be repeatable.
func Linear(t testing.TB, name string, n int, prepare func(n int) (work func())) {
	t.Helper()
	small, large := time.Duration(1<<62), time.Duration(1<<62)
	for range rounds { // a busy machine only ever adds time
		small = min(small, timed(prepare(n)))
		large = min(large, timed(prepare(growth*n)))
		if large <= limit*small {
			t.Logf("%s: %v for %d, %v for %d", name, small, n, large, growth*n)
			return
		}
	}
	t.Errorf("%s: %v for %d, but %v for %d", name, small, n, large, growth*n)
}

func timed(work func()) time.Duration {
	start := time.Now()
	work()
	return time.Since(start)
}
