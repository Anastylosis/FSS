package httpx

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// ReplayTransport answers requests from recorded exchanges, with no network.
// It matches on method, URL and request body, so a scraper that fetches the
// absolute live URLs from a sitemap needs no host rewriting.
//
// It lives in httpx rather than a test package because the exchange format has
// exactly one writer and one reader, and keeping them side by side stops them
// drifting; nothing production code calls reaches it, so the linker drops it.
type ReplayTransport struct {
	tb      TB
	mu      sync.Mutex
	entries map[string][]*replayEntry
	hits    map[string]int
}

type replayEntry struct {
	file string
	ex   *Exchange
	used bool
}

// UnmatchedError is returned for a request no recording answers.
type UnmatchedError struct {
	Method, URL string
}

func (e *UnmatchedError) Error() string {
	return fmt.Sprintf("httpx replay: no recorded exchange for %s %s", e.Method, e.URL)
}

// NewReplayTransport loads every *.exchange file under dir. An unreadable or
// malformed file, or an empty directory, fails the test: a fixture directory
// that silently serves nothing would pass for the wrong reason.
func NewReplayTransport(tb TB, dir string) *ReplayTransport {
	tb.Helper()
	r := &ReplayTransport{tb: tb, entries: map[string][]*replayEntry{}, hits: map[string]int{}}
	files, err := filepath.Glob(filepath.Join(dir, "*"+exchangeSuffix))
	if err != nil || len(files) == 0 {
		tb.Fatalf("httpx replay: no %s files in %s", exchangeSuffix, dir)
	}
	sort.Strings(files)
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			tb.Fatalf("httpx replay: %v", err)
		}
		ex, err := ParseExchange(data, filepath.Dir(f))
		if err != nil {
			tb.Fatalf("httpx replay: %s: %v", f, err)
		}
		k := ex.Key()
		r.entries[k] = append(r.entries[k], &replayEntry{file: filepath.Base(f), ex: ex})
	}
	for _, es := range r.entries {
		sort.SliceStable(es, func(i, j int) bool { return es[i].ex.Sequence < es[j].ex.Sequence })
	}
	return r
}

// ReplayFixtures loads dir and routes every httpx client through it until the
// test ends. Tests using it must not run in parallel.
func ReplayFixtures(tb TB, dir string) *ReplayTransport {
	tb.Helper()
	r := NewReplayTransport(tb, dir)
	InstallTransport(tb, r)
	return r
}

// RoundTrip serves the next recorded answer for the request; repeats of one
// request walk its sequence and then stay on the last, so a recorded retry
// ladder replays in order.
func (r *ReplayTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	var body []byte
	if req.Body != nil && req.Body != http.NoBody {
		b, err := io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return nil, err
		}
		body = b
	}
	u, _, sha := NormalizeRequest(req.URL.String(), req.Header.Get("Content-Type"), body)
	key := requestKey(req.Method, u, sha)

	r.mu.Lock()
	es := r.entries[key]
	if len(es) == 0 {
		r.mu.Unlock()
		r.fail(req.Method, u)
		return nil, &UnmatchedError{Method: req.Method, URL: u}
	}
	n := min(r.hits[key], len(es)-1)
	r.hits[key]++
	e := es[n]
	e.used = true
	r.mu.Unlock()

	return &http.Response{
		Status:        fmt.Sprintf("%d %s", e.ex.Status, http.StatusText(e.ex.Status)),
		StatusCode:    e.ex.Status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        e.ex.Header.Clone(),
		Body:          io.NopCloser(bytes.NewReader(e.ex.Body)),
		ContentLength: int64(len(e.ex.Body)),
		Request:       req,
	}, nil
}

// fail reports from whatever goroutine the scraper made the request on; a
// request outliving its test would make Errorf panic, which must not take the
// whole test binary down with it.
func (r *ReplayTransport) fail(method, u string) {
	defer func() { _ = recover() }()
	r.tb.Errorf("httpx replay: unmatched request %s %s (no network is allowed; record it or fix the fixture)", method, u)
}

// Unused lists the recordings no request ever asked for.
func (r *ReplayTransport) Unused() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, es := range r.entries {
		for _, e := range es {
			if !e.used {
				out = append(out, e.file)
			}
		}
	}
	sort.Strings(out)
	return out
}

// AssertAllUsed fails the test for every recording that was never requested,
// which is how a fixture that outlived the code path it covered gets noticed.
func (r *ReplayTransport) AssertAllUsed() {
	r.tb.Helper()
	for _, f := range r.Unused() {
		r.tb.Errorf("httpx replay: recording %s was never requested", f)
	}
}
