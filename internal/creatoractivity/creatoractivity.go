// Package creatoractivity is how a marketplace directory reports, for the
// whole site at once, when each creator last published. fss uses it for the
// opt-in refresh shortcut (cmd/refresh_shortcut.go); it is internal so that its
// shape can change with that one consumer.
package creatoractivity

import (
	"context"
	"time"
)

// Lister is implemented by a scraper.CreatorDirectory whose site publishes such
// a source. internal/scrapers/all's TestCreatorActivityListers lists them.
type Lister interface {
	// ListCreatorActivity reads the whole source and returns once it is
	// complete. requests is how many requests were made, and is the one value
	// that is valid when err is set: any error means the Activity is
	// incomplete and must not be used. A source that names no creator is an
	// error. Every request takes one slot of the Pacer on ctx when there is
	// one; otherwise requests after the first are spaced by opts.Delay.
	ListCreatorActivity(ctx context.Context, opts Opts) (act Activity, requests int, err error)
}

// Opts controls a read.
type Opts struct {
	// Delay spaces requests when ctx carries no Pacer.
	Delay time.Duration
	// RecentSince is where Recent and RecentUnattributed start counting.
	RecentSince time.Time
}

// Activity is what a Lister read.
type Activity struct {
	// Newest maps a creator URL, in the form ListCreators sends, to the
	// publication time (UTC) of its newest listed video. A creator absent from
	// it is unknown, not idle.
	Newest map[string]time.Time
	// Undated lists the creators left out of Newest because one of their
	// entries had a missing or unreadable date.
	Undated []string
	// Entries counts the video entries read; Unattributed those naming no
	// creator.
	Entries, Unattributed int
	// Recent counts the entries dated after Opts.RecentSince (their newest
	// readable publication date, else their modification time, which is
	// never earlier); RecentUnattributed those of them naming no creator. An
	// entry with neither date is in neither.
	Recent, RecentUnattributed int
}
