// Package scraper defines the interface for site scrapers and a global registry.
//
// Each supported site implements [StudioScraper] and registers itself via
// [Register] in an init() function. Consumers look up scrapers with [ForURL]
// or [ForID], then call [StudioScraper.ListScenes] to stream results.
//
// Scraper packages live under internal/scrapers/ and must be blank-imported
// to trigger registration.
package scraper

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Anastylosis/FSS/models"
)

// StudioScraper is implemented once per supported site.
// Adding a new site means creating internal/scrapers/<site>/<site>.go,
// implementing this interface, and calling scraper.Register in an init().
type StudioScraper interface {
	// ID returns a stable lowercase identifier for this scraper (e.g. "manyvids").
	ID() string

	// Patterns returns the URL patterns this scraper handles.
	// Used by `fss list-scrapers` and as documentation. A scraper may declare
	// multiple patterns (different URL formats, shared-platform sites, etc.).
	Patterns() []string

	// MatchesURL returns true if this scraper can handle the given studio URL.
	MatchesURL(url string) bool

	// ListScenes fetches all scenes for the given studio URL and sends each
	// result down the returned channel. The channel is closed when done.
	// Implementations should respect ctx cancellation.
	ListScenes(ctx context.Context, studioURL string, opts ListOpts) (<-chan SceneResult, error)
}

// ListOpts controls scraping behaviour passed in from the CLI/config.
type ListOpts struct {
	// Workers sets the number of concurrent detail-page fetchers for scrapers
	// that use a worker pool. Zero uses the scraper's default (typically 4).
	Workers int
	// KnownIDs, when non-empty, signals the scraper to stop pagination once it
	// has met an ID already in the set. Paginate finishes the page in hand
	// (known scenes skipped, the rest emitted) and then stops; it never stops
	// mid-page. Used for incremental runs where content is sorted newest-first
	// and trailing pages are already stored. Keyed on the bare ID, so the cmd
	// layer withholds it for studios whose stored scenes span several site IDs.
	// [ListOpts.Known] reads it only when KnownScenes is nil; a library caller
	// that sets only KnownIDs keeps the bare-ID behaviour everywhere.
	KnownIDs map[string]bool
	// KnownScenes is KnownIDs keyed on site ID and ID, the pair a stored scene
	// is identified by. The cmd layer sets it on every incremental run, also
	// for a studio whose stored scenes span several site IDs, where KnownIDs is
	// withheld. When set it is authoritative: [ListOpts.Known], and with it
	// [Paginate] and [Crawl], match on site ID and ID, and KnownIDs counts only
	// for a Paginate scene with an empty SiteID. Only a scraper that reads
	// KnownIDs directly misses it. A scraper that must walk the whole listing
	// clears both maps before handing opts to Paginate or Crawl.
	KnownScenes map[SceneKey]bool
	// Delay is the duration to sleep between page fetches (and between detail
	// fetches for scrapers that use a worker pool). Zero means no delay.
	Delay time.Duration
	// Cookie is an operator-supplied Cookie header value for this site, in
	// `name=value; name2=value2` form. Empty means send none.
	//
	// It exists for hosts that will not answer an anonymous request — an age
	// gate the site sets from a button, a members area, or a bot check the
	// operator's own browser has already passed. The operator satisfies the
	// requirement themselves and hands the resulting cookie to fss; fss does
	// not obtain, refresh or work around one. A scraper that has no use for it
	// ignores it, which is all but a few of them.
	Cookie string
	// Language is the content language the operator asked for, as a lowercase
	// tag ("de"). Empty means the scraper's own default. Resolved against
	// MultiLingual before the run starts, so a scraper receives either one of
	// its own languages or "".
	Language string
}

// SceneKey identifies a scene within a studio: the scraper's site ID and the
// scene ID.
type SceneKey struct {
	SiteID string
	ID     string
}

// Known reports whether the scene is already stored. When KnownScenes is set
// it alone decides, on site ID and ID, so the same ID under another site ID is
// not known. Otherwise it matches the bare ID in KnownIDs on any site ID.
// Pass the SiteID the scene will be sent with: that is what stored scenes are
// keyed on.
func (o ListOpts) Known(siteID, id string) bool {
	if o.KnownScenes != nil {
		return o.KnownScenes[SceneKey{SiteID: siteID, ID: id}]
	}
	return o.KnownIDs[id]
}

// ResultKind identifies what a SceneResult carries.
type ResultKind int

const (
	// KindScene indicates the result carries a valid Scene. Err is set too
	// when the scene was built without its detail page (see
	// [SceneWithoutDetail]); report it, but keep the scene.
	KindScene ResultKind = iota
	// KindError indicates a non-fatal error. Log and continue.
	KindError
	// KindTotal is a progress hint sent once after the first page.
	KindTotal
	// KindStoppedEarly signals the scraper hit a known ID and stopped pagination.
	KindStoppedEarly
)

func (k ResultKind) String() string {
	switch k {
	case KindScene:
		return "Scene"
	case KindError:
		return "Error"
	case KindTotal:
		return "Total"
	case KindStoppedEarly:
		return "StoppedEarly"
	default:
		return fmt.Sprintf("ResultKind(%d)", int(k))
	}
}

// SceneResult is a single item sent on the channel returned by ListScenes.
// Use the Kind field to determine which other fields are populated.
// Prefer the constructor functions [Scene], [SceneWithoutDetail], [Error],
// [Progress], [StoppedEarly].
type SceneResult struct {
	Kind  ResultKind
	Scene models.Scene
	Err   error
	Total int
}

// Scene constructs a SceneResult carrying a scraped scene.
func Scene(s models.Scene) SceneResult {
	return SceneResult{Kind: KindScene, Scene: s}
}

// SceneWithoutDetail constructs a SceneResult carrying a scene built from the
// listing alone because fetching its own detail page failed with err. The
// scene is marked [models.Scene.DetailMissing], so incremental scrapes fetch
// it again, and the result carries err for the caller to report.
//
// Use it only when the failed request was that one scene's own page. A
// failure that could have produced other scenes (a listing page, a batch API
// call) is a plain [Error]. Send no second Error for the same failure.
func SceneWithoutDetail(s models.Scene, err error) SceneResult {
	if err == nil {
		err = errors.New("detail page not fetched")
	}
	s.DetailMissing = true
	return SceneResult{Kind: KindScene, Scene: s, Err: err}
}

// Error constructs a SceneResult carrying a non-fatal error.
func Error(err error) SceneResult {
	return SceneResult{Kind: KindError, Err: err}
}

// Progress constructs a SceneResult carrying a total-scenes hint.
func Progress(total int) SceneResult {
	return SceneResult{Kind: KindTotal, Total: total}
}

// StoppedEarly constructs a SceneResult signalling early pagination stop.
func StoppedEarly() SceneResult {
	return SceneResult{Kind: KindStoppedEarly}
}

// WorkerCount resolves how many parallel fetchers a scraper's detail pool
// should run: the operator's `--workers` when they set one, the scraper's own
// default otherwise.
//
// It exists because `--workers` was silently ignored by every scraper that
// sized its pool from a package constant — `--workers 1` on a fragile site
// still ran the hardcoded four, and raising it never helped. A scraper with a
// reason to cap its concurrency independently of the flag (a listing walk that
// degrades the origin, say) should keep its own constant and say so, rather
// than reading the flag and ignoring it.
func WorkerCount(opts ListOpts, def int) int {
	if opts.Workers > 0 {
		return opts.Workers
	}
	if def > 0 {
		return def
	}
	return 1
}
