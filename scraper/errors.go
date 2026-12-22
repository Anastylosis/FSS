package scraper

import (
	"context"
	"errors"
	"fmt"
	"net"
)

// FailureKind classifies why a scrape step failed.
//
// Scrapers report non-fatal failures as [Error] results on the channel, and for
// a long time every one of them was an undifferentiated `error`. Three very
// different situations were reaching the consumer as the same value:
//
//   - the page never arrived — the scenes on it are missing, and a retry
//     might well get them
//   - the page arrived but could not be understood — the scenes on it are
//     also missing, but the site changed and the parser needs fixing
//   - the requested thing is legitimately not there — nothing is missing
//
// The distinction is load-bearing rather than cosmetic. `--full` and
// `--refresh` treat a traversal as authoritative over the studio's whole scene
// set, so an unreached page has to suppress the destructive delete, while an
// optional sub-listing that genuinely 404s must not — inflating the error count
// with expected absences made every such run non-authoritative.
type FailureKind int

const (
	// FailureUnknown is a failure that has not been classified. It is the
	// conservative default: the plain errors scrapers already return land
	// here, and are treated as potentially-missing data exactly as they were
	// before this classification existed.
	FailureUnknown FailureKind = iota

	// FailureTransport means the page never arrived — a network error, a
	// timeout, a cancelled context, or a status that says the server would
	// not serve it. Every HTTP status error counts, 404 and 410 included: the
	// status cannot say whether the missing page mattered.
	FailureTransport

	// FailureParse means the page arrived intact but could not be read: a
	// missing block, a selector that matches nothing, an unparseable date.
	// This is the site-redesign signal, and the one worth acting on — it
	// will not fix itself on a retry.
	FailureParse

	// FailureAbsent means the requested resource is legitimately gone or the
	// listing is genuinely empty. No data is missing, so a traversal that only
	// saw these is still complete. It is never inferred from a status code: a
	// scraper opts in with AbsentError where it knows the resource is optional.
	FailureAbsent
)

// String returns the lowercase name of the failure kind.
func (k FailureKind) String() string {
	switch k {
	case FailureTransport:
		return "transport"
	case FailureParse:
		return "parse"
	case FailureAbsent:
		return "absent"
	case FailureUnknown:
		return "unknown"
	default:
		return fmt.Sprintf("FailureKind(%d)", int(k))
	}
}

// MissingData reports whether a failure of this kind means scenes went
// uncollected, and therefore that a traversal cannot be treated as the studio's
// complete state.
//
// Everything except [FailureAbsent] counts, including [FailureUnknown]: an
// error nobody classified might have cost us a page, and wrongly believing a
// traversal complete is what deletes a catalogue.
func (k FailureKind) MissingData() bool { return k != FailureAbsent }

// ScrapeError annotates an error with a [FailureKind] and the URL it concerns,
// so the cmd layer can tell an unreached page from an absent one without
// pattern-matching on error strings.
//
// Build one with [TransportError], [ParseError] or [AbsentError] rather than
// filling the struct directly.
type ScrapeError struct {
	// Kind is why the step failed.
	Kind FailureKind
	// URL is the page being fetched or parsed, if known.
	URL string
	// Err is the underlying error.
	Err error
}

// Error implements the error interface.
func (e *ScrapeError) Error() string {
	if e.URL == "" {
		return fmt.Sprintf("%s: %v", e.Kind, e.Err)
	}
	return fmt.Sprintf("%s: %s: %v", e.Kind, e.URL, e.Err)
}

// Unwrap returns the underlying error so errors.Is/As see through the
// annotation.
func (e *ScrapeError) Unwrap() error { return e.Err }

// FailureKind reports how this error should be classified. It is what [Classify]
// looks for, and any error type may implement the same method to opt in.
func (e *ScrapeError) FailureKind() FailureKind { return e.Kind }

// TransportError marks err as a page that never arrived. Scrapers rarely need
// this — [Classify] already recognises network errors and httpx status errors —
// but it is here for transports it cannot see into.
func TransportError(url string, err error) error {
	return &ScrapeError{Kind: FailureTransport, URL: url, Err: err}
}

// ParseError marks err as a page that arrived but could not be understood. This
// is the one worth reaching for by hand: a parser that quietly returns nothing
// is indistinguishable from a site with nothing on it, and the difference
// decides whether an authoritative save may delete scenes.
func ParseError(url string, err error) error {
	return &ScrapeError{Kind: FailureParse, URL: url, Err: err}
}

// AbsentError marks err as a resource that is legitimately not there, so it does
// not count against traversal completeness. Use it for optional sub-listings a
// site may simply not have — not as a way to silence a fetch that failed.
func AbsentError(url string, err error) error {
	return &ScrapeError{Kind: FailureAbsent, URL: url, Err: err}
}

// NonFatal marks err as a problem reported beside a complete scene rather than
// one that cost the scene its data: a detail page that was read but held, say,
// a date that would not parse. [Crawl] (for a [CrawlConfig.Detail] error) and
// [Paginate] (for a [PageResult.DetailErrors] entry) send the scene unmarked
// and then err, still wrapped, as a separate [Error]; a scraper with its own
// walk sends the scene and then Error(NonFatal(err)) itself. The wrapper is
// transparent: its message is err's, and errors.Is, errors.As and [Classify]
// see err, so a [ParseError] stays a parse error. What the wrapper changes is
// what the caller concludes: [IsNonFatal] reports it, and fss counts and
// prints such an error without treating the run as incomplete, because
// nothing went missing. NonFatal(nil) is nil.
//
// An error counts as non-fatal when its single-error unwrap chain (each step
// an Unwrap() error, as fmt.Errorf with one %w builds) reaches a NonFatal
// wrapper. A join (errors.Join, or fmt.Errorf with several %w) is non-fatal
// only when every error in it is; one ordinary error in it makes the whole a
// real detail failure, so the scene is marked.
func NonFatal(err error) error {
	if err == nil {
		return nil
	}
	return &nonFatalError{err: err}
}

type nonFatalError struct{ err error }

func (e *nonFatalError) Error() string { return e.err.Error() }
func (e *nonFatalError) Unwrap() error { return e.err }

// IsNonFatal reports whether err is a problem beside a complete scene, by
// [NonFatal]'s rule for wrapped and joined errors. A consumer of a result
// channel uses it to tell an error that cost data from one that did not.
func IsNonFatal(err error) bool { return isNonFatal(err) }

// isNonFatal applies [NonFatal]'s rule. errors.As is not used because it finds
// a wrapper anywhere in a join, beside a real failure.
func isNonFatal(err error) bool {
	for err != nil {
		switch e := err.(type) { //nolint:errorlint // walks the chain itself
		case *nonFatalError:
			return true
		case interface{ Unwrap() []error }:
			errs := e.Unwrap()
			for _, inner := range errs {
				if !isNonFatal(inner) {
					return false
				}
			}
			return len(errs) > 0
		case interface{ Unwrap() error }:
			err = e.Unwrap()
		default:
			return false
		}
	}
	return false
}

// nonFatalReport is the error sent beside a scene whose detail error is
// non-fatal. It keeps the wrapper, so the receiver can still tell.
func nonFatalReport(err error) error { return err }

// kinded is implemented by errors that classify themselves. httpx.StatusError
// does, which is how an HTTP status reaches this package: httpx imports scraper
// for debug logging, so the dependency cannot run the other way and the check
// has to be structural rather than a type assertion on the concrete type.
type kinded interface{ FailureKind() FailureKind }

// Classify determines the [FailureKind] of an error.
//
// An error that classifies itself (see [ScrapeError]) decides for its whole
// subtree, so an explicit [AbsentError] around a status error stays absent.
// Joined errors are classified leaf by leaf and the most severe kind wins
// (parse, then transport, then unknown, then absent): one lost page makes the
// traversal incomplete however many optional probes also failed. Cancellation
// and network errors are transport failures. Anything else is
// [FailureUnknown], which callers must treat as possibly-missing data.
//
// A nil error is [FailureUnknown]; callers should not be classifying success.
func Classify(err error) FailureKind {
	if err == nil {
		return FailureUnknown
	}
	return classify(err)
}

// severity orders kinds for Classify; higher beats lower.
func severity(k FailureKind) int {
	switch k {
	case FailureParse:
		return 3
	case FailureTransport:
		return 2
	case FailureUnknown:
		return 1
	}
	return 0
}

func classify(err error) FailureKind {
	if k, ok := err.(kinded); ok { //nolint:errorlint // classify walks the tree itself
		return k.FailureKind()
	}
	switch u := err.(type) { //nolint:errorlint // classify walks the tree itself
	case interface{ Unwrap() []error }:
		worst, seen := FailureAbsent, false
		for _, e := range u.Unwrap() {
			if e == nil {
				continue
			}
			if k := classify(e); !seen || severity(k) > severity(worst) {
				worst, seen = k, true
			}
		}
		if !seen {
			return FailureUnknown
		}
		return worst
	case interface{ Unwrap() error }:
		if inner := u.Unwrap(); inner != nil {
			if k := classify(inner); k != FailureUnknown {
				return k
			}
		}
	}
	var netErr net.Error
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) {
		return FailureTransport
	}
	return FailureUnknown
}
