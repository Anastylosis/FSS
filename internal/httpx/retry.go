package httpx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

// NewRetryClient returns an http.Client that retries the way Do does — network
// errors, 429 and 5xx, with the same jittered backoff — for libraries that take
// an *http.Client and drive the request themselves.
//
// timeout bounds each attempt rather than the sequence, so a retried request
// gets the full budget every time. A zero or negative timeout means none, as
// for NewClient. Non-retryable responses, 4xx included, come
// back untouched with their body intact.
//
// Only idempotent requests are replayed after the request was written: a POST
// is retried only when nothing reached the server (a dial failure, or 429).
func NewRetryClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: &retryTransport{
			base:     sharedTransport,
			attempts: 3,
			timeout:  timeout,
		},
		CheckRedirect: sameHostRedirect,
	}
}

// NewRetryClientFor is NewRetryClient for one named server: a refused
// cross-host redirect tells the operator to check that server's URL.
func NewRetryClientFor(timeout time.Duration, server string) *http.Client {
	c := NewRetryClient(timeout)
	c.CheckRedirect = sameHostRedirectFor(server)
	return c
}

// NewGraphQLRetryClient is NewRetryClient for a GraphQL endpoint: a POST whose
// body is a query is replayed like a GET, one containing "mutation" is not.
func NewGraphQLRetryClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: &retryTransport{
			base:       sharedTransport,
			attempts:   3,
			timeout:    timeout,
			idempotent: graphQLQuery,
		},
		CheckRedirect: sameHostRedirect,
	}
}

// sameHostRedirect refuses a redirect to another origin so custom headers such
// as Stash's ApiKey, which net/http would forward, never leave the host. A
// same-host path redirect and an http to https upgrade are allowed.
func sameHostRedirect(req *http.Request, via []*http.Request) error {
	return sameHostRedirectFor("Stash")(req, via)
}

func sameHostRedirectFor(server string) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		first := via[0].URL
		if req.URL.Hostname() != first.Hostname() || !samePort(first, req.URL) {
			return fmt.Errorf("refusing redirect to another host (%s); check the %s URL", req.URL.Host, server)
		}
		return nil
	}
}

func samePort(from, to *url.URL) bool {
	if from.Scheme == "http" && to.Scheme == "https" && from.Port() == "" && to.Port() == "" {
		return true
	}
	return portOf(from) == portOf(to)
}

func portOf(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

// RedactError returns err with the query string of every *url.Error URL in its
// message masked, keeping the chain for errors.Is and errors.As.
func RedactError(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	out := msg
	var walk func(error)
	walk = func(e error) {
		// The walk visits every node itself, so no errors.As here.
		if ue, ok := e.(*url.Error); ok && ue.URL != "" { //nolint:errorlint
			if r := redactURL(ue.URL); r != ue.URL {
				out = strings.ReplaceAll(out, ue.URL, r)
			}
		}
		switch x := e.(type) { //nolint:errorlint
		case interface{ Unwrap() []error }:
			for _, c := range x.Unwrap() {
				walk(c)
			}
		case interface{ Unwrap() error }:
			if c := x.Unwrap(); c != nil {
				walk(c)
			}
		}
	}
	walk(err)
	if out == msg {
		return err
	}
	return &redactedError{msg: out, err: err}
}

type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }

func idempotentMethod(m string) bool {
	switch m {
	case "", http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodPut, http.MethodDelete, http.MethodTrace:
		return true
	}
	return false
}

// requestNotSent reports an error that proves the server never saw the request.
func requestNotSent(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// graphQLQuery reports whether req may be replayed: any non-POST, or a POST
// whose body has no "mutation" (an unreadable body counts as a mutation).
func graphQLQuery(req *http.Request) bool {
	if idempotentMethod(req.Method) {
		return true
	}
	if req.GetBody == nil {
		return false
	}
	rc, err := req.GetBody()
	if err != nil {
		return false
	}
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(io.LimitReader(rc, 4<<20))
	if err != nil {
		return false
	}
	return !bytes.Contains(bytes.ToLower(b), []byte("mutation"))
}

type retryTransport struct {
	base     http.RoundTripper
	attempts int
	timeout  time.Duration
	// idempotent decides whether a request may be replayed after it was
	// written; nil falls back to the method.
	idempotent func(*http.Request) bool
	sleep      func(ctx context.Context, d time.Duration) error // nil uses the default backoff
}

func (t *retryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	sleep := t.sleep
	if sleep == nil {
		sleep = defaultBackoffSleep
	}

	replayable := idempotentMethod(req.Method)
	if t.idempotent != nil {
		replayable = t.idempotent(req)
	}

	var attemptErrs []error
	var retryAfter time.Duration
	for attempt := 0; attempt < t.attempts; attempt++ {
		if attempt > 0 {
			wait := max(jitter(time.Duration(attempt)*backoffBase), retryAfter)
			retryAfter = 0
			if err := sleep(req.Context(), wait); err != nil {
				return nil, errors.Join(append(attemptErrs, err)...)
			}
		}

		body, err := replayBody(req, attempt)
		if err != nil {
			return nil, errors.Join(append(attemptErrs, err)...)
		}

		ctx, cancel := req.Context(), context.CancelFunc(func() {})
		if t.timeout > 0 {
			ctx, cancel = context.WithTimeout(ctx, t.timeout)
		}
		attemptReq := req.Clone(ctx)
		attemptReq.Body = body

		resp, err := t.base.RoundTrip(attemptReq)
		if err != nil {
			cancel()
			scraper.Debugf(2, "  error: %v", err)
			attemptErrs = append(attemptErrs, fmt.Errorf("attempt %d: %w", attempt+1, err))
			if permanentNetErr(err) || (!replayable && !requestNotSent(err)) {
				return nil, errors.Join(attemptErrs...)
			}
			continue
		}

		last := attempt == t.attempts-1 || (!replayable && resp.StatusCode != http.StatusTooManyRequests)
		if last || (resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < 500) {
			resp.Body = &cancelOnClose{ReadCloser: resp.Body, cancel: cancel}
			return resp, nil
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
			retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
		}
		drainAndClose(resp)
		cancel()
		attemptErrs = append(attemptErrs, fmt.Errorf("attempt %d: %w", attempt+1, &StatusError{StatusCode: resp.StatusCode}))
	}
	return nil, errors.Join(attemptErrs...)
}

// replayBody returns the body to send. The first attempt consumes the caller's
// reader; later ones need GetBody, which http.NewRequest supplies for the
// in-memory bodies this is used with.
func replayBody(req *http.Request, attempt int) (io.ReadCloser, error) {
	if req.Body == nil {
		return nil, nil
	}
	if attempt == 0 {
		return req.Body, nil
	}
	if req.GetBody == nil {
		return nil, errors.New("request body cannot be replayed")
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, fmt.Errorf("rewinding request body: %w", err)
	}
	return body, nil
}

// cancelOnClose releases the attempt's context once the caller is done with the
// body — cancelling any earlier would cut the read short.
type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}
