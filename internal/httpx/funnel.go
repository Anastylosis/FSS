package httpx

import (
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
)

// RecordEnv names the environment variable that turns on recording: every
// exchange that crosses an httpx transport is written to that directory. See
// docs/architecture.md and CONTRIBUTING.md.
const RecordEnv = "FSS_RECORD_DIR"

// TB is the part of testing.TB the test helpers here use. Naming it keeps the
// testing package out of the fss binary, which links httpx.
type TB interface {
	Helper()
	Cleanup(func())
	Errorf(format string, args ...any)
	Fatal(args ...any)
	Fatalf(format string, args ...any)
}

// funnelState is what the funnel consults on each request. A nil pointer is the
// normal case and costs one atomic load.
type funnelState struct {
	rec      *recorder
	override http.RoundTripper
}

var funnelHooks atomic.Pointer[funnelState]

// funnel sits on top of every transport httpx hands out (shared, legacy-TLS,
// browser-TLS), so recording and replay see exactly the requests the scrapers
// make, whichever entry point built the client.
type funnel struct{ next http.RoundTripper }

func (f *funnel) RoundTrip(req *http.Request) (*http.Response, error) {
	if st := funnelHooks.Load(); st != nil {
		if st.override != nil {
			return st.override.RoundTrip(req)
		}
		if st.rec != nil {
			return st.rec.roundTrip(f.next, req)
		}
	}
	return f.next.RoundTrip(req)
}

// CloseIdleConnections lets http.Client.CloseIdleConnections reach the pool.
func (f *funnel) CloseIdleConnections() {
	if c, ok := f.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

func init() {
	if dir := os.Getenv(RecordEnv); dir != "" {
		funnelHooks.Store(&funnelState{rec: newRecorder(dir)})
		fmt.Fprintf(os.Stderr, "fss: recording HTTP exchanges to %s (credentials are redacted; review before sharing)\n", dir)
	}
}

// RecordTo records every exchange to dir until the test ends. It is for tests
// of the recorder itself and for capturing a fixture from a test run.
func RecordTo(tb TB, dir string) {
	tb.Helper()
	prev := funnelHooks.Swap(&funnelState{rec: newRecorder(dir)})
	tb.Cleanup(func() { funnelHooks.Store(prev) })
}

// InstallTransport routes every httpx client through rt until the test ends,
// so scrapers that build their own clients run against a replay with no
// network. It is process-global: tests that install one must not run in
// parallel, and a second install while one is active fails the test.
func InstallTransport(tb TB, rt http.RoundTripper) {
	tb.Helper()
	if st := funnelHooks.Load(); st != nil && st.override != nil {
		tb.Fatal("httpx: a replay transport is already installed")
	}
	prev := funnelHooks.Swap(&funnelState{override: rt})
	tb.Cleanup(func() { funnelHooks.Store(prev) })
}
