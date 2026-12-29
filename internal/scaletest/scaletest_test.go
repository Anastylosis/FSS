package scaletest

import (
	"testing"
	"time"
)

type recorder struct {
	testing.TB
	failed bool
}

func (r *recorder) Helper()               {}
func (r *recorder) Logf(string, ...any)   {}
func (r *recorder) Errorf(string, ...any) { r.failed = true }

func TestLinear(t *testing.T) {
	for name, c := range map[string]struct {
		steps  func(n int) int
		failed bool
	}{
		"linear":    {func(n int) int { return n }, false},
		"quadratic": {func(n int) int { return n * n }, true},
	} {
		r := &recorder{TB: t}
		Linear(r, name, 10, func(n int) func() {
			return func() { time.Sleep(time.Duration(c.steps(n)) * 50 * time.Microsecond) }
		})
		if r.failed != c.failed {
			t.Errorf("%s: failed = %t", name, r.failed)
		}
	}
}
