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

// The clock is simulated: reading it takes 100 ns, and it moves in steps.
func TestLinear(t *testing.T) {
	for _, step := range []time.Duration{100, 500 * time.Microsecond, 15625 * time.Microsecond} {
		for _, unit := range []time.Duration{time.Microsecond, 30 * time.Microsecond, time.Millisecond, 20 * time.Millisecond} {
			for offset := range 8 {
				for _, quadratic := range []bool{false, true} {
					now := step * time.Duration(offset) / 8
					clock := func() time.Duration {
						now += 100
						return now.Truncate(step)
					}
					r := &recorder{TB: t}
					linear(r, "", 10, func(n int) func() {
						return func() {
							if quadratic {
								n *= n
							}
							now += time.Duration(n) * unit
						}
					}, step, clock)
					// Work that is short beside the step passes either way.
					sure := 100*unit >= 2*step
					if r.failed && !quadratic || !r.failed && quadratic && sure {
						t.Errorf("step %v, unit %v, offset %d, quadratic %t: failed = %t", step, unit, offset, quadratic, r.failed)
					}
				}
			}
		}
	}
	Linear(t, "sleep", 1, func(n int) func() { return func() { time.Sleep(time.Duration(n) * time.Millisecond) } })
}
