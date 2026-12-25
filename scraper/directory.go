package scraper

import (
	"context"
	"fmt"
	"time"
)

// CreatorDirectory is implemented by a marketplace scraper that can list every
// creator on its site, starting from the site's root URL. It is optional: a
// scraper that does not implement it is unaffected, and a root URL of its site
// stays unsupported. See docs/library.md § Whole-marketplace discovery.
//
// The root URL is claimed only through MatchesRootURL; MatchesURL never accepts
// it, so ForURL keeps answering exactly as it does without this interface.
type CreatorDirectory interface {
	StudioScraper

	// MatchesRootURL reports whether url is the marketplace itself (its home
	// page) rather than one creator's page.
	MatchesRootURL(url string) bool

	// ListCreators streams every creator on the site and closes the channel
	// when done. Each CreatorResult carries either a creator URL, in the form
	// this scraper's MatchesURL accepts and stores under, or an error. A URL
	// is sent at most once per call. An error result does not end the stream:
	// it means the list is incomplete. An empty list is reported as an error,
	// never as zero creators. Cancel ctx to stop early; the channel is closed
	// either way. Drain the channel promptly and scrape afterwards: the list is
	// read from the network as it is received, and a reader that stalls may
	// cut it short.
	//
	// Every request takes one slot of the Pacer on ctx when there is one
	// (see WithPacer); otherwise requests after the first are spaced by
	// opts.Delay.
	ListCreators(ctx context.Context, opts DirectoryOpts) (<-chan CreatorResult, error)

	// SuggestedDelay is the delay between requests this scraper recommends for
	// a whole-marketplace run. It is advice for the caller: the scraper never
	// enforces it.
	SuggestedDelay() time.Duration
}

// DirectoryOpts controls a CreatorDirectory listing.
type DirectoryOpts struct {
	// Delay spaces requests when ctx carries no Pacer. Zero means no delay.
	Delay time.Duration
}

// CreatorResult is one item sent on the channel ListCreators returns. Exactly
// one of URL and Err is set.
type CreatorResult struct {
	// URL is the creator's studio URL, accepted by the scraper's MatchesURL.
	URL string
	// Empty reports that the site says this creator has nothing to sell, so a
	// caller may skip the scrape. It is set only on the site's own definite
	// answer; false means unknown, not "has videos".
	Empty bool
	// Err is a failure that left the list incomplete, such as one sitemap file
	// that could not be read. Classify reads it like a scrape error.
	Err error
}

// CreatorActivityLister is implemented by a CreatorDirectory whose site
// publishes, in one place for the whole site, when each creator last published
// a video. It is optional and separate from ListCreators because reading it
// usually costs far more than the creator list. A caller may use it to leave
// out creators with nothing newer than their last scrape. See docs/library.md
// § Whole-marketplace discovery.
type CreatorActivityLister interface {
	CreatorDirectory

	// ListCreatorActivity reads the site's whole activity source and returns
	// once it is complete. Any error means the result is incomplete and must
	// not be used; a source that names no creator is an error. Every request
	// takes one slot of the Pacer on ctx when there is one; otherwise requests
	// after the first are spaced by opts.Delay.
	ListCreatorActivity(ctx context.Context, opts DirectoryOpts) (CreatorActivity, error)
}

// CreatorActivity is what a CreatorActivityLister read.
type CreatorActivity struct {
	// Newest maps a creator URL, in the form ListCreators sends, to the
	// publication time (UTC) of the newest video the source lists for that
	// creator. A creator absent from it is unknown, not idle: the source may
	// list some videos without naming their creator.
	Newest map[string]time.Time
	// Undated lists the creators left out of Newest because one of their
	// entries had a missing or unreadable date.
	Undated []string
	// Requests is how many requests the read made.
	Requests int
	// Entries counts the video entries read; Unattributed counts those that
	// name no creator.
	Entries, Unattributed int
}

// DirectoryForURL returns the registered scraper whose MatchesRootURL accepts
// url, or an error if none does. Like ForURL, the first match in registration
// order wins. It makes no request.
func DirectoryForURL(url string) (CreatorDirectory, error) {
	var chosen CreatorDirectory
	var others []string
	for _, s := range registered {
		d, ok := s.(CreatorDirectory)
		if !ok || !d.MatchesRootURL(url) {
			continue
		}
		if chosen == nil {
			chosen = d
		} else {
			others = append(others, s.ID())
		}
	}
	if chosen == nil {
		return nil, fmt.Errorf("no creator directory registered for URL: %s", url)
	}
	if len(others) > 0 {
		Debugf(1, "registry: root URL %q matched %d directories; using %q, also matched by %v",
			url, len(others)+1, chosen.ID(), others)
	}
	return chosen, nil
}
