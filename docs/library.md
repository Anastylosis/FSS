# Using FSS as a Go Library

FSS can be imported as a Go module. The scraper engine, matching, merging, Stash integration, and NFO generation are all available to external code.

## Install

```bash
go get github.com/Anastylosis/FSS@latest # Or use tag for stable release
```

The module path changed from `github.com/Wasylq/FSS` when the repository moved to
the `Anastylosis` organisation. Update the import paths in your code and drop the
old `require` line — GitHub redirects the repository, but Go verifies the module
path declared in `go.mod`, so the old path resolves only for tags up to `v1.28.1`.

## Public Packages

| Package | Import path | Purpose |
|---------|------------|---------|
| `scrapers/all` | `github.com/Anastylosis/FSS/scrapers/all` | Blank-import to register all scrapers |
| `scraper` | `github.com/Anastylosis/FSS/scraper` | Registry API, `StudioScraper` interface, `SceneResult` channel protocol, opt-in `CreatorDirectory` for whole-marketplace discovery |
| `models` | `github.com/Anastylosis/FSS/models` | `Scene`, `PriceSnapshot` — the core data model |
| `match` | `github.com/Anastylosis/FSS/match` | Filename→title matching, cross-site merging, JSON loading |
| `output` | `github.com/Anastylosis/FSS/output` | `WriteJSON`, `WriteCSV`, `Slugify` — write FSS output files |
| `parseutil` | `github.com/Anastylosis/FSS/parseutil` | `ParseDurationColon`, `ParseDurationISO`, `StripOrdinalSuffix`, `OpenGraph`, `TryParseDate`, `ExtractVideoObject`, `ExtractVideoObjects`, `DecodeXML`, `NewXMLDecoder` — shared parsing helpers. `thumbnailUrl` in a VideoObject may be a string or an array; both decode, keeping the first entry. `keywords` and `genre` likewise accept a comma-separated string, a list, or a list of `{name}` objects — a list used to fail the decode and drop the whole VideoObject. `Keywords` stays a joined string; `Genres` is the parsed list. `ExtractVideoObject(s)` also finds VideoObjects inside `@graph`, top-level arrays, ItemLists of direct VideoObjects, a VideoObject under `mainEntity` or `video`, and a list-valued `@type` or a schema.org URL `@type`, reads `director` as a string, object or list (first name), accepts numeric/array scalar fields and raw newlines in strings, and matches the `<script>` tag case- and quote-insensitively. `ParseDurationColon` returns 0 for any non-numeric part or a minute/second part of 60 or more, and rounds a fractional last part (`12:34.5`); `ParseDurationISO` rounds fractional components (`PT1.5M`) and skips a date part (`P1DT2H` gives the time part only). `DecodeXML` converts ISO-8859-1/windows-1252 (any htmlindex label) to UTF-8. `OpenGraph` reads attributes in any order, unquoted values, `name="og:…"`, and ignores `data-content` |
| `nfo` | `github.com/Anastylosis/FSS/nfo` | Kodi-style NFO XML generation |
| `identify` | `github.com/Anastylosis/FSS/identify` | Video directory scan + match + NFO write |

**Registering scrapers:** The individual scraper implementations live under `internal/scrapers/`, but a public aggregator package re-exports them all:

```go
import _ "github.com/Anastylosis/FSS/scrapers/all"  // registers all scrapers
```

This is all you need to populate the registry for scraping from external code.

Each public package has runnable examples in its `example_test.go`. `go test`
verifies their output, so they stay current, and pkg.go.dev renders them under
each package's "Examples" heading
(for instance [`scraper`](https://pkg.go.dev/github.com/Anastylosis/FSS/scraper#pkg-examples) and
[`match`](https://pkg.go.dev/github.com/Anastylosis/FSS/match#pkg-examples)). They run offline. The sections below
explain behaviour and point to the matching example instead of repeating it.

## Quick Start — Scraping

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/Anastylosis/FSS/scraper"
	_ "github.com/Anastylosis/FSS/scrapers/all"
)

func main() {
	ctx := context.Background()

	s, err := scraper.ForURL("https://www.manyvids.com/Profile/1000001/jane-eyre/Store/Videos")
	if err != nil {
		log.Fatal(err)
	}

	ch, err := s.ListScenes(ctx, "https://www.manyvids.com/Profile/1000001/jane-eyre/Store/Videos", scraper.ListOpts{})
	if err != nil {
		log.Fatal(err)
	}

	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			fmt.Printf("%-40s %s\n", r.Scene.Title, r.Scene.URL)
		case scraper.KindError:
			log.Printf("error: %v", r.Err)
		}
	}
}
```

## Quick Start — Matching & Merging

Load FSS JSON output files and match filenames against them; no scraper
registration is needed. The runnable versions are
[`ExampleSceneIndex_Match`](https://pkg.go.dev/github.com/Anastylosis/FSS/match#example-SceneIndex.Match) and
[`ExampleMergeScenes`](https://pkg.go.dev/github.com/Anastylosis/FSS/match#example-MergeScenes), and the
[Matching & Merging](#matching--merging-match) section below shows the loading
calls (`LoadJSONDir`, `LoadJSONFiles`) and the result handling.

## Cost of `scrapers/all`

`scrapers/all` registers every scraper, and that is the only way an external
module can register any. Measured with go1.27 on linux/amd64, built with
`-trimpath -ldflags='-s -w'`:

| Program imports | Binary | Init before `main` |
|---|---|---|
| `scraper` only | 1.5 MB | ~0 |
| one site's scraper package | 5.4 MB | 0.3 ms |
| `scrapers/all` | 10.5 MB | ~8 ms, 9.6 MiB allocated |

Most of a single site's 5.4 MB is the shared HTTP client (TLS fingerprinting,
brotli, zstd), which every scraper needs. So importing one site instead of all of
them would save about 5 MB.

Scrapers compile their regexes on first use, so a program that never calls
`scraper.ForURL` pays only the init above. The first `ForURL` asks every scraper
whether it matches the URL, and that compiles their URL patterns once.

Per-site imports are not offered. Each would be a public package, one for every scraper package under
`internal/scrapers/` (several hundred), and sites are retired and renamed too often to promise those paths stay
stable. If the 5 MB matters to you, open an issue. Per-site packages could be
added without breaking anything.

A fork or a build inside this module can already blank-import individual
packages:

```go
// Only works within the FSS module (forks, custom builds).
_ "github.com/Anastylosis/FSS/internal/scrapers/manyvids"
_ "github.com/Anastylosis/FSS/internal/scrapers/clips4sale"
```

## Registry API

Runnable: [`scrapers/all`](https://pkg.go.dev/github.com/Anastylosis/FSS/scrapers/all#example-package) looks a scraper up by URL and by ID without making a request.

After importing `scrapers/all`, the registry is populated and these functions work:

```go
// Find a scraper by URL.
s, err := scraper.ForURL("https://www.manyvids.com/...")

// Find a scraper by its stable ID (e.g. "manyvids", "clips4sale").
s, err := scraper.ForID("clips4sale")

// List all registered scrapers.
for _, s := range scraper.All() {
    fmt.Printf("%-20s %s\n", s.ID(), s.Patterns())
}
```

Use `fss list-scrapers` (or iterate `scraper.All()`) to see all available IDs and URL patterns.

### Studio URL aliases

Some sites serve one studio at more than one URL — YourVids answers both
`yourvids.com/creators/leina-sex` and the bare `yourvids.com/leina-sex`. Since a
studio is keyed on its URL, storing both spellings would make one creator into
two studios. `scraper.PreferredStudioURL` asks the matching scraper which
spelling to key on:

```go
url := scraper.PreferredStudioURL("https://yourvids.com/leina-sex")
// https://yourvids.com/creators/leina-sex
```

A URL no scraper claims, or one whose scraper expresses no preference, is
returned unchanged. Scrapers opt in by implementing
`scraper.StudioURLCanonicalizer`; most do not, and they need no change.

`scraper.StoreOfProfile` goes further: it names the store that a creator's other pages belong to,
also those no scraper takes, and the URL to scrape it by. Scrapers opt in with
`scraper.ProfileRecognizer`. It only compares addresses and changes no key.

This is a *path* rewrite the scraper vouches for, unlike
`output.CanonicalStudioURL`, which normalises scheme and host generically and
never touches the path. It stays out of `output` for that reason: a path rewrite is
only safe when a scraper vouches that the two forms are the same studio, which is
site knowledge, and `Load`/`Save` must not rewrite paths or existing stores would
become unreadable. The check is structural, like `FailureKind`, so the scrapers that
do not implement it are unaffected. `fss scrape` applies it where it de-duplicates
its targets, so both spellings collapse to one target; `check` and `detect` store
nothing and do not.

### Whole-marketplace discovery

A few scrapers cover a marketplace, a site where many creators each sell from
their own page (YourVids, IWantClips, ManyVids, Clips4Sale, LoyalFans and fanseven today). Such a scraper can implement the opt-in
`scraper.CreatorDirectory` to list every creator on the site from the site's
root URL. `scraper.DirectoryForURL` finds it, without a request:

```go
d, err := scraper.DirectoryForURL("https://yourvids.com/")
if err != nil {
    // no registered scraper lists creators from this URL
}
ctx = scraper.WithPacer(ctx, scraper.NewPacer(d.SuggestedDelay()))
ch, err := d.ListCreators(ctx, scraper.DirectoryOpts{})
var creators []string
for r := range ch {
    if r.Err != nil {
        // the list is incomplete; the stream goes on
        continue
    }
    creators = append(creators, r.URL)
}
// each one is an ordinary studio URL: d.ListScenes(ctx, creators[i], opts)
```

What a caller gets:

- `MatchesRootURL` accepts the home page only, in its usual spellings. The
  scraper's `MatchesURL` never accepts a root URL, so `ForURL` answers for one
  exactly as it does without the interface (`internal/scrapers/all` pins this
  for every implementation).
- `ListCreators` streams one `CreatorResult` per creator, each URL in the form
  the scraper's own `MatchesURL` accepts and stores under, each sent at most
  once per call. Nothing is collected first, so even the largest marketplace
  is never held as results; the implementation keeps only the set of URLs it
  has already sent.
- An `Err` result means the list is incomplete (say, one sitemap file failed).
  It does not end the stream. A site that lists no creators at all is reported
  as an error, never as an empty list.
- Drain the channel promptly and do the scraping afterwards (or spool the
  URLs to disk): the list is read from the network as it is received, so a
  reader that stalls can hit the client's timeout and cut the list short.
- Every request takes one slot of the `Pacer` on the context, the run's first
  one free; without a `Pacer`, `DirectoryOpts.Delay` spaces requests after the
  first. Cancel the context to stop early; the channel is closed either way.
- `CreatorResult.Empty` is set only when the site itself says a creator has
  nothing to sell. No scraper sets it yet.

What it does not do:

- It never scrapes. Each creator is then an ordinary studio for `ListScenes`.
- `SuggestedDelay` is advice. The scraper does not enforce it; the caller
  decides the pacing.
- There is no count ahead of time and no limit option: to know how many
  creators there are, read the stream to its end, and to take the first N,
  cancel the context after N.

## Controlling Scrape Behaviour

`ListOpts` configures how the scraper paginates:

```go
opts := scraper.ListOpts{
    // Number of concurrent detail-page workers (for scrapers that fetch
    // detail pages). Zero uses the scraper's default (usually 4).
    Workers: 2,

    // Delay between requests. On its own this paces each goroutine
    // separately — see scraper.Pacer below to pace the whole run.
    Delay: 500 * time.Millisecond,

    // Incremental mode: stop once these IDs are reached. A scraper that
    // sorts newest-first finishes the page holding the first known scene
    // (skipping it) and then stops, leaving older pages unfetched. The set
    // is keyed on the bare ID, so pass it only for a studio whose scenes
    // share one SiteID; fss withholds it otherwise.
    KnownIDs: map[string]bool{
        "existing-scene-id": true,
    },

    // The same, keyed on (SiteID, ID). When set it decides: opts.Known,
    // Paginate and Crawl match on site ID and ID. fss passes it on every
    // incremental run, also where it withholds KnownIDs. Only a scraper that
    // reads KnownIDs directly ignores it.
    KnownScenes: map[scraper.SceneKey]bool{
        {SiteID: "site-a", ID: "existing-scene-id"}: true,
    },

    // Content language, for the few sites that publish the same catalogue in
    // several. Empty means the scraper's default; a site with one language
    // ignores it.
    Language: "de",
}
```

`KnownScenes` is `KnownIDs` keyed on `scraper.SceneKey` (site ID and scene ID).
`opts.Known(siteID, id)` reports whether a scene is stored: when `KnownScenes` is
set it alone decides, so a scene with the same ID under another site ID is not
known; otherwise it matches the bare ID in `KnownIDs`. Pass the `SiteID` the scene
is sent with, since that is what stored scenes are keyed on. A library caller that
sets only `KnownIDs` gets the bare-ID behaviour everywhere, as before.

`Paginate` and `Crawl` both ask `Known`: `Paginate` with each returned scene's own
`SiteID` and `ID`, `Crawl` with `CrawlConfig.SiteID` and the card ID. So both stop
early on a studio whose stored scenes span several sites, where fss withholds
`KnownIDs`. A `Paginate` scene with an empty `SiteID` is looked up under the empty
site ID and then by bare ID in `KnownIDs`. A scraper whose listing order makes an
early stop unsafe must clear **both** maps in the opts it hands to `Paginate` or
`Crawl`; clearing `KnownIDs` alone no longer disables the stop. Only a hand-rolled
walk that reads `KnownIDs` directly misses `KnownScenes`.

Pass a language the site can actually serve — resolve it first rather than
guessing:

```go
langs := scraper.LanguagesFor(s)          // nil if the site has one language
lang, err := scraper.ResolveLanguage(s, "de")  // "" means the scraper's default
if err != nil {
    // the site publishes in several languages, but not that one
}
```

A scraper advertises its set by implementing `scraper.MultiLingual`
(`Languages() []string`, default first); `scraper.NormalizeLanguage` lowercases
and shape-checks a tag.

### Pacing the whole run

`Delay` alone is honoured by each goroutine separately, so a scraper running a
pool of N detail workers issues bursts of N requests every `Delay`. Attach a
`scraper.Pacer` to the context to give the entire run one schedule — this is
what `fss scrape` does:

```go
ctx = scraper.WithPacer(ctx, scraper.NewPacer(opts.Delay))
ch, err := s.ListScenes(ctx, studioURL, opts)
```

With that in place `Delay` is the run's request spacing regardless of
`Workers`. A zero delay yields a `Pacer` that never blocks. `Paginate` and `Crawl`
both wait for their page-1 slot on the `Pacer`, which costs nothing on a fresh
`Pacer` and keeps the spacing when the scraper made a request before the walk (a
roster, an index, a token) or runs several walks in a row; without a `Pacer` page
1 is not delayed. So a scraper must not pace a walk's page 1 itself when a `Pacer`
is on the context, or that page waits two slots. A request made before the walk
should take its own slot (`if p := scraper.PacerFrom(ctx); p != nil && !p.Wait(ctx)`),
which is free as the run's first request and makes page 1 wait one slot after it.
Both also stop when a page repeats any of
the last eight pages (a CMS that echoes or cycles), not just the previous one,
and then write a `[warn]` line to stderr naming the scraper and the page (`Crawl`
ends quietly on a clamping listing; see below). The
walk is still reported complete: the warning is the only sign.

## Reading Results

`ListScenes` returns a channel of `SceneResult`. Each result carries a `Kind` field — switch on it:

```go
for r := range ch {
    switch r.Kind {
    case scraper.KindTotal:
        // Progress hint (sent once). Use for display, then skip.
    case scraper.KindStoppedEarly:
        // Incremental mode hit a known ID. No more scenes coming.
    case scraper.KindError:
        // Non-fatal error (r.Err). Log and continue.
    case scraper.KindScene:
        // r.Scene is a valid models.Scene. r.Err is set too when the scene
        // was built without its detail page: report it, keep the scene.
    }
}
```

The channel is always closed when the scraper finishes (or is cancelled via context).

### Surviving panics

Runnable: [`ExampleGo`](https://pkg.go.dev/github.com/Anastylosis/FSS/scraper#example-Go) and, for a complete
scraper built on `Go` and `Paginate` against a test server,
[`ExampleStudioScraper`](https://pkg.go.dev/github.com/Anastylosis/FSS/scraper#example-StudioScraper).

A panic in a scraper goroutine terminates the whole process, not just that scrape. `scraper.Go(ctx, out, fn)`
runs `fn` in a goroutine, closes `out` when it returns, and turns a panic into a `KindError` result
(`scraper panicked: <value>`, classified `FailureUnknown`, so the traversal counts as incomplete). The send
respects `ctx`, so a cancelled consumer cannot strand the goroutine. The stack trace is not in the error text;
it is logged at debug level 1 (`-d`).

```go
out := make(chan scraper.SceneResult)
scraper.Go(ctx, out, func() { s.run(ctx, url, opts, out) }) // run must not close out
return out, nil
```

`fn` must not close `out` and must have joined any worker goroutines it started before returning, because
those are not covered. `scraper.Paginate` applies the same recovery to its page callback: a panic there is
reported as `page N: scraper panicked: ...` and ends the walk like any other callback error.

### Classifying errors

Runnable: [`ExampleClassify`](https://pkg.go.dev/github.com/Anastylosis/FSS/scraper#example-Classify).

A `KindError` result is non-fatal, but not every one of them means data went missing.
`scraper.Classify` sorts them into a `FailureKind`:

| Kind | Meaning | Cost |
|------|---------|------|
| `FailureTransport` | the page never arrived — network, timeout, or any HTTP error status (404 included) | scenes missing |
| `FailureParse` | the page arrived but could not be read | scenes missing |
| `FailureAbsent` | an optional resource the scraper was probing isn't there | nothing missing |
| `FailureUnknown` | unclassified | assume scenes missing |

```go
case scraper.KindError:
    if scraper.Classify(r.Err).MissingData() {
        incomplete = true // this traversal is not the site's full state
    }
```

A joined error is classified leaf by leaf and the most severe kind wins (parse, then
transport, then unclassified, then absent), so an absent probe never hides a page that
went missing. An error that classifies itself decides for everything it wraps.

`MissingData()` is true for everything except `FailureAbsent`, so an unclassified error stays
conservative. This matters for callers doing an authoritative write: a traversal that lost a
page must not be treated as the complete scene set, while an optional sub-listing that 404s
should not block one.

Scrapers annotate their own errors with `scraper.ParseError(url, err)`,
`TransportError`, or `AbsentError`; the returned `*ScrapeError` unwraps to the cause, so
`errors.Is`/`errors.As` still work.

`FailureAbsent` is **opt-in only**. Errors from `httpx` always report missing data, 404
included: a status code cannot say whether the missing resource mattered. A 404 on an
optional sub-listing costs nothing, while a 404 on the detail page of a scene the listing
already returned means a known scene went uncollected. Only the call site knows which,
so downgrade it deliberately with `AbsentError` and never by status alone.

### Scenes without their detail page

A scraper that lists a scene but fails to fetch the scene's own page can still send what
the listing card gave it: `scraper.SceneWithoutDetail(scene, err)` returns a `KindScene`
result whose `Scene.DetailMissing` is true and whose `Err` is the failure. Classify that
`Err` like a `KindError` one: `fss scrape` counts it, and a missing-data kind makes the
traversal incomplete, but the scene is kept. A consumer that ignores `Err` on a
`KindScene` result loses only the warning. Scrapers walking pages with `scraper.Paginate`
set `PageResult.DetailErrors` (scene ID to error) instead, and `Paginate` sends those
scenes with `SceneWithoutDetail`. An entry wrapped in `scraper.NonFatal` means the
opposite: the scene is complete despite the error (a date that would not parse), so
`Paginate` sends it unmarked, then the error, still wrapped, as its own `Error` result, as
`Crawl` does. `scraper.IsNonFatal(err)` tells a consumer of the channel that such an error
cost no data; `fss scrape` reports it without treating the run as incomplete.

What counts as non-fatal, in both helpers: an error whose single-error unwrap chain
(`Unwrap() error`, as `fmt.Errorf` with one `%w` builds) reaches a `NonFatal` wrapper. A
join (`errors.Join`, or `fmt.Errorf` with several `%w`) counts only when every error in
it does, so `errors.Join(detailErr, scraper.NonFatal(badDate))` is a real detail
failure and the scene is marked; a join of `NonFatal` errors alone is non-fatal.

Use it only for a failed fetch of that one scene's page; a failure that could have cost
other scenes (a listing page, a batch call) is a plain `scraper.Error`. `DetailMissing` is
never set any other way in a scraper. `fss scrape` retries such scenes on incremental runs
for 30 days; see [usage.md](usage.md#resume-and-update-behaviour).

### An empty first page

By default an empty page 1 ends a `scraper.Paginate` walk quietly with no scenes, because
`Paginate` cannot tell an empty listing from a parser that stopped matching the markup. A
callback walking a listing that is never empty, such as a studio's full catalogue, sets
`PageResult.ExpectScenes`. Then a page 1 that returns no `Scenes` without `Continue` is
sent as `page 1: parse: ...` (a `ParseError`, so the traversal is incomplete) and the walk
ends. `ExpectScenes` wins over `Done`: callbacks usually compute `Done` from the item count,
which an empty page satisfies, so `Done` cannot mean "the site says it is empty". Page 1 counts as empty only when the callback returned no
scenes at all: a page of scenes that are all in `KnownIDs` is not empty. Only page 1 reads
the field. A page cut short because the context ended (the run was cancelled mid-request)
is not reported: an empty result then says nothing about the markup. `Crawl` applies the
same check to every error it builds from an empty or unparsable page.

The signal is the callback's, not something `Paginate` works out from the URL: a model, tag,
DVD or storefront page can be empty, and so can a listing the operator filtered. Leave the field
unset there, and on a page where the site itself states it has zero scenes (a total of zero
from an API that reports one). A field on `ListOpts` was rejected
because `ListOpts` comes from the caller, which does not know the mode, and a scraper that reuses
its `opts` for a second walk would carry the flag into it. The `pornhub` scraper is the worked
example: it sets the field for an unfiltered `/channels/{slug}` listing only.

In `fss scrape` the error makes the run fail with `scrape failed with 1 error(s) and 0 scenes`,
and nothing is saved. That holds in every mode: on a first scrape the studio is not created with
no scenes, an incremental run leaves the store as it was, and `--full`/`--refresh` fail before the
0-scene refusal, so `--force` cannot empty the studio this way.

### Listing walks with a detail pool (`Crawl`)

Runnable with in-memory callbacks: [`ExampleCrawl`](https://pkg.go.dev/github.com/Anastylosis/FSS/scraper#example-Crawl).

`scraper.Paginate` suits a walk whose page callback returns finished scenes. When each
listing card needs its own detail page, use `scraper.Crawl`: it walks the listing and feeds
each card to a pool of detail workers, streaming page by page. It is generic over the
scraper's card type:

```go
scraper.Crawl(ctx, opts, out, scraper.CrawlConfig[card]{
    SiteID:  s.cfg.SiteID,
    Workers: 4, // default pool; --workers overrides it via WorkerCount
    CardID:  func(c card) string { return c.id },
    ListPage: func(ctx context.Context, page int) (scraper.CrawlPage[card], error) {
        body, err := s.fetchPage(ctx, listingURL(page))
        if err != nil {
            return scraper.CrawlPage[card]{}, err
        }
        return scraper.CrawlPage[card]{
            Cards: parseCards(body),     // after filtering
            Raw:   countCardBlocks(body), // before parsing and filtering
            Total: parseTotal(body),
            Done:  isLastPage(body, page),
        }, nil
    },
    Detail: func(ctx context.Context, c card) (models.Scene, error) {
        sc := c.listingScene()
        body, err := s.fetchPage(ctx, c.url)
        if err != nil {
            return sc, err // the card's scene is kept, marked, with the error
        }
        return enrich(sc, body), nil
    },
})
```

What `Crawl` does, so the callbacks need not:

- **Pacing and pool size.** `scraper.Pace` runs before every listing and detail request
  (page 1 waits only on a `Pacer` that has already handed out a slot; see
  [Pacing the whole run](#pacing-the-whole-run)); the pool is `WorkerCount(opts, Workers)`.
  Do not pace inside the callbacks. When `Detail` makes no request for some cards (a site
  without detail pages, a card without a link), set `NoRequest` to report them: `Crawl`
  then calls `Detail` for those cards without taking a pacer slot.
- **Known scenes.** A card for which `opts.Known(SiteID, id)` is true is skipped before
  any detail request. By default the page is finished and the walk ends there, the
  `Paginate` rule. `EndOnAllKnownPage` instead ends the walk only after a page whose cards
  were all known, for listings that pin or bump old scenes onto early pages; cards already
  seen earlier in the walk count toward "all", but at least one card on the page must be
  newly known, so a page holding only a pinned scene seen before does not end the walk.
  Either way, `StoppedEarly` is sent last whenever a card was skipped, unless the walk
  ended on an error that cost scenes (a listing error, or the parse error below): the run
  is then incomplete for another reason.
- **Duplicates.** A card already seen in this walk, on an earlier page or earlier on the
  same page, is skipped silently: no second detail request, no second scene, and it does
  not count as known. The callbacks need not dedupe.
- **Detail failures.** The error is always reported. When `Detail` returns a scene with
  an ID alongside the error, it is sent with `SceneWithoutDetail`; with no ID, or with
  `DropOnDetailError`, the error goes alone. Nothing is sent for a detail that failed
  because the context ended. A problem that leaves the scene complete (the detail page was
  read but its date would not parse) is returned wrapped in `scraper.NonFatal(err)`: the
  scene is sent unmarked, then the error as its own `Error` result, with or without
  `DropOnDetailError`. The wrapper is transparent, so `errors.Is`/`As` and `Classify` see
  the inner error and a `ParseError` stays a parse error. A join holding any ordinary
  error is a real failure; see [Scenes without their detail page](#scenes-without-their-detail-page).
- **The end of the walk.** A page with no raw cards ends it (`Raw` counts the cards before
  parsing and filtering, so a page that filtered to nothing does not), as do `Done`,
  `MaxPages` and a listing error. So does a repeat, with `Paginate`'s rule: a page whose
  ordered card IDs equal those of one of the last few pages, a CMS clamping past-the-end
  pages or ignoring the page number. A page of only cards seen before, in another order or
  mixed differently, is no repeat and the walk goes on. A page identical to the immediately
  previous one, after the walk has seen two different pages, ends it quietly (a debug line
  only): the site honoured the page number, so it is answering a past-the-end page with its
  last page. A site that stops honouring the page number part way, or caps anonymous
  pagination, looks the same, so the listing's own count decides: when a page reported a
  `Total` and the distinct cards handled so far fall short of it by more than the largest
  page seen (totals are often pager estimates that overshoot by up to a page), the repeat
  prints the `[warn]` line instead. The second page repeating the first looks the same as a
  site ignoring the page number, so it always warns. `ClampsPastEnd` is the scraper stating
  that a repeat of the previous page is the listing's end: it never warns, a one-page
  listing and a short count included. A repeat of an older page (A,B,A) always warns.
  `Paginate` keeps its own rule: every repeat warns.
- **Cards that stop parsing.** A page with raw cards but no usable card is walked past, but
  several such pages in a row end the walk with a `ParseError` ("pages in a row held cards
  but none could be parsed"): the card wrapper still matches and the card parser no longer
  does. Without this a broken parser walked the whole pager and reported 0 scenes and no
  error. A filter that can legitimately drop every card on several consecutive pages needs
  its own handling.
- **Empty catalogues.** `CrawlPage.ExpectScenes` works as `PageResult.ExpectScenes` does,
  and only page 1's value counts: a walk that ends, on `Done` or on an empty page, without
  a single usable card is then a parse error, an empty page 1 with `Done` included. Without
  `ExpectScenes`, such a walk ends quietly.
- **Progress, panics, cancellation.** `Progress` is sent once, from the first page with a
  `Total`. A panic in a callback becomes an `Error` result. On cancel `Crawl` returns
  once its workers have stopped, and every send selects on `ctx`.

Scenes are sent as their detail fetch completes, so with more than one worker they are not
in listing order. `Crawl` blocks until the walk and every worker are done, and does not close
`out`; run it under `scraper.Go`, or `defer close(out)` in the scraper's `run`.

## The Scene Model

Runnable: [`ExampleScene_AddPrice`](https://pkg.go.dev/github.com/Anastylosis/FSS/models#example-Scene.AddPrice) builds a scene, records two prices and reads `LowestPrice`.

`models.Scene` has everything a scraper can extract. Fields vary by site — only `ID`, `SiteID`, `Title`, `URL`, and `ScrapedAt` are guaranteed.

| Group | Fields |
|-------|--------|
| Identity | `ID`, `SiteID`, `StudioURL`, `ExternalIDs` |
| Core | `Title`, `URL`, `Date`, `Description` |
| Media | `Thumbnail`, `Preview` |
| People | `Performers`, `Director`, `Studio` |
| Classification | `Tags`, `Categories` |
| Series | `Series`, `SeriesPart` |
| Technical | `Duration` (seconds), `Resolution`, `Width`, `Height`, `Format` |
| Engagement | `Views`, `Likes`, `Comments` |
| Pricing | `PriceHistory`, `LowestPrice`, `LowestPriceDate` |
| Housekeeping | `FirstSeenAt`, `ScrapedAt`, `DeletedAt`, `DetailMissing` |

Scenes serialize cleanly to JSON (all fields have `json` tags with `omitempty` where appropriate).

`ExternalIDs` maps a metadata database to this scene's ID in it — `(ID, SiteID)` is
site-local, so these are the only keys that identify the same scene across sites. Use the
`models.ExternalStashDB` / `ExternalTPDB` / `ExternalIAFD` / `ExternalIndexxx` constants;
a stashbox instance uses its own site ID as the key.

`FirstSeenAt` is stamped by the store on first write and never moved afterwards, so it
survives re-scrapes. `models.StoreSchemaVersion` is the layout version written into every
`models.StudioFile`; a reader should refuse a file whose version exceeds its own. See
[metadata.md](metadata.md).

## Cancellation

Pass a cancellable context to stop scraping early:

```go
ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
defer cancel()

ch, _ := s.ListScenes(ctx, url, scraper.ListOpts{})
for r := range ch {
    // ...
    if haveEnough {
        cancel() // scraper stops, channel drains and closes
    }
}
```

All scrapers respect `ctx.Done()` on every page fetch and channel send — every send is guarded by the context, so cancelling lets the scraper goroutine exit even if you stop reading. A scraper you neither cancel nor read to the end stays blocked on its next send.

## Matching & Merging (`match`)

The `match` package provides filename-to-title matching and cross-site scene merging — the same engine used by `fss stash import` and `fss identify`. Runnable: [`ExampleSceneIndex_Match`](https://pkg.go.dev/github.com/Anastylosis/FSS/match#example-SceneIndex.Match), [`ExampleMergeScenes`](https://pkg.go.dev/github.com/Anastylosis/FSS/match#example-MergeScenes), [`ExampleNormalize`](https://pkg.go.dev/github.com/Anastylosis/FSS/match#example-Normalize).

```go
import "github.com/Anastylosis/FSS/match"

// Load scenes from FSS JSON files.
scenes, err := match.LoadJSONFiles([]string{"manyvids.json", "clips4sale.json"})
// or: scenes, err := match.LoadJSONDir("./data")
// Files that are not studio files are skipped with a "[warn]" line on stderr;
// match.LoadJSONFilesReport returns them instead. LoadJSONDir ignores the
// stash-import changelog (fss-stashbox-changelog*.json).

// Build a title index.
idx := match.BuildIndex(scenes)

// Match a filename (duration in seconds, 0 = unknown).
result := idx.Match("Fostering the Bully.mp4", 605.0)

switch result.Confidence {
case match.MatchExact:
    fmt.Println("Exact match:", result.Scenes[0].Title)
case match.MatchSubstring:
    fmt.Println("Substring match:", result.Scenes[0].Title)
case match.MatchAmbiguous:
    fmt.Printf("Ambiguous: %d candidates\n", result.Candidates)
case match.MatchNone:
    fmt.Println("No match")
}

// Merge cross-site scenes into a single metadata record.
merged := match.MergeScenes(result.Scenes, time.Time{})
fmt.Println(merged.Title, merged.URLs, merged.Performers)
```

**Key types:** `SceneIndex`, `MatchResult`, `MatchConfidence`, `MergedScene`, `FieldSource`.

`MergeScenes` normalises performer, tag, category and studio names — surrounding
whitespace removed, internal runs collapsed — and drops entries that reduce to nothing.
This is not cosmetic: `fss stash import` looks entities up in Stash **by name**, so an
untrimmed `"Irene Adler "` both survives as a second performer and creates a duplicate in
Stash. Deduplication is by a case-folded key, while the stored value keeps the first
contributing site's spelling.

`MergedScene.Sources` records provenance per scalar field:

```go
merged := match.MergeScenes(result.Scenes, time.Time{})
if src := merged.Sources["date"]; src.Conflicted() {
    fmt.Printf("kept %s's date, dropped %v\n", src.Site, src.Discarded)
}
```

Tracked fields are `title`, `description`, `date`, `studio`, `thumbnail`, `duration` and
`resolution`. `FieldSource.Site` is the site whose value was kept (empty when the value
came from outside the scene set, e.g. an existing Stash date) and `Discarded` lists the
competing values as `"siteID: value"`.

## NFO Generation (`nfo`)

The `nfo` package generates Kodi-style `.nfo` XML files from merged scene metadata. Runnable: [`ExampleMarshal`](https://pkg.go.dev/github.com/Anastylosis/FSS/nfo#example-Marshal) prints the XML for a merged scene.

```go
import "github.com/Anastylosis/FSS/nfo"

mov := nfo.FromMergedScene(merged) // merged is a match.MergedScene
data, err := nfo.Marshal(mov)
os.WriteFile("scene.nfo", data, 0o644)
```

**Key types:** `Movie`, `Thumb`, `Actor`.

## Identify (`identify`)

The `identify` package scans a directory of video files, matches them against an FSS scene index, and optionally writes `.nfo` sidecar files. Runnable: [`ExampleRun`](https://pkg.go.dev/github.com/Anastylosis/FSS/identify#example-Run) does a dry run over a temporary directory.

```go
import "github.com/Anastylosis/FSS/identify"

videos, _ := identify.FindVideos("/path/to/videos")
results := identify.Run(videos, idx, identify.Options{
    Apply: true,  // write .nfo files (false = dry-run)
    Force: false, // don't overwrite existing .nfo
})
stats := identify.Summarize(results)
fmt.Printf("%d matched, %d unmatched\n", stats.Matched, stats.Unmatched)
```

Each `Result` carries `Matched`, the stored scenes merged into `Scene`, so a caller
can name them by studio URL and scene ID. A `.nfo` that could not be written
sets `Failed` and `WriteError` (it is not `Skipped`), `Stats.Failed` counts
those files, and `WriteReport` lists them.

`RunContext` is the same with cancellation, which `Options.Poster` needs since it
performs network fetches:

```go
results := identify.RunContext(ctx, videos, idx, identify.Options{
    Apply:  true,
    Poster: true, // download thumbnails to <basename>-poster.<ext> beside each video
})
for _, r := range results {
    if r.PosterError != nil {
        fmt.Printf("%s: no poster (%v)\n", r.VideoPath, r.PosterError)
    }
}
```

`Poster` is off by default — it is one request per matched scene. Without it a
scene's `<thumb>` stays a remote URL, and scraped CDN URLs are usually signed and
short-lived. Either way `<thumb>` is only written when the image is really there:
`nfo.FromMergedScene` drops a thumbnail whose signed expiry has already passed,
and a failed poster download drops it too rather than falling back to the URL.

Set `Options.Lookup` to recognise videos by something other than their file name
and a scene index. The index is then not used and may be nil, and ffprobe is not
run. `fss identify --torrents` works this way; its torrent reader is internal, so
an importer supplies its own `Lookup`:

```go
type byFolder struct{}

func (byFolder) Lookup(ctx context.Context, videoPath string) (identify.Found, error) {
    title := filepath.Base(filepath.Dir(videoPath))
    return identify.Found{
        Status: identify.FoundScene,
        Scene:  &match.MergedScene{Title: title},
        Method: "folder",
    }, nil
}

results := identify.RunContext(ctx, videos, nil, identify.Options{Lookup: byFolder{}})
```

- `Lookup` is called once per video, but not for one that is skipped because of
  its `.nfo`.
- `Found.Status` is `FoundScene`, `FoundAmbiguous`, `FoundUnusable` (recognised,
  but too little is known; the file is skipped) or `FoundNothing`. Any other value
  means `FoundNothing`. A scene without a title is skipped.
- An error skips that video with the error as the reason, unless `ctx` has ended:
  then the run stops.
- `Method`, `Reason`, `PossiblePerformers` and `AmbiguousPerformers` are copied to
  the `Result`. For a skipped file the reason is in `SkipReason` instead. The names
  are only reported, never written to the `.nfo`.
- Every match has the confidence `MatchExact`, and `Result.Matched` is empty.

- `Found.KeepName` makes a later video with the same `.nfo` name count as skipped even
  if this one has no scene, as a run without a `Lookup` does. `Found.ScrapedCover` says
  that the cover link comes from a scraped studio: an expired one is then reported with
  the advice to scrape again. Otherwise errors do not show the link.

**Key types:** `Result`, `Options`, `Stats`, `Lookup`, `Found`, `FoundStatus`.

## Stash Client

Talking to Stash is [stash-go](https://github.com/Anastylosis/stash-go), a
separate module — fss used to carry its own copy, and the client is useful to
anything that talks to a Stash server, not just to fss.

```go
import stash "github.com/Anastylosis/stash-go"

client := stash.NewClient("http://localhost:9999", stash.WithAPIKey(key))

scenes, total, err := client.FindScenes(ctx, stash.SceneFilter{
    PerformerName: "Jane Eyre",
}, 1, 25)
```

See that repository's docs for the full API. Two things are fss's rather than
the library's:

- `cmd/stash.go`'s `newStashClient` passes `httpx.NewRetryClient`, so Stash
  requests retry and pool connections like everything else fss does. The
  library's own default is a plain client with no retry.
- Cover images are fetched by `internal/mediafetch`, which validates the URL
  against SSRF, caps the size and rejects an already-expired signed link. The
  library takes the finished data URI and does not fetch anything itself.
  `mediafetch.Fetch` is the one hardened downloader: `stash import`'s cover
  (`mediafetch.DataURI`) and `identify`'s poster both go through it, so there is no
  second unprotected fetch path. `mediafetch.Expired(url, now)` decides offline that a
  signed URL has lapsed, and is deliberately conservative: it returns false for anything
  it cannot decode, since a false positive would discard a working URL. Image downloading
  is always opt-in behind a flag, never default, because it is one request per scene
  against hosts a scrape is already rate-limiting.

## Output Files (`output`)

`CanonicalStudioURL` reduces a studio URL to its storage identity — https scheme,
lowercase host, no default port, fragment or trailing slash — so that
`http://x.com`, `https://x.com` and `https://x.com/` are one studio. It is
identity only: the URL passed to a scraper must stay as the operator typed it,
because http-only sites exist.


The `output` package writes FSS-format JSON and CSV files, and provides URL-to-filename slugification. Runnable: [`ExampleSlugify`](https://pkg.go.dev/github.com/Anastylosis/FSS/output#example-Slugify), [`ExampleWriteCSV`](https://pkg.go.dev/github.com/Anastylosis/FSS/output#example-WriteCSV) and [`ExampleEscapeCSVFormula`](https://pkg.go.dev/github.com/Anastylosis/FSS/output#example-EscapeCSVFormula).

```go
import (
    "github.com/Anastylosis/FSS/models"
    "github.com/Anastylosis/FSS/output"
)

// Write scenes as JSON (atomic file replacement — safe on crash).
sf := models.StudioFile{
    StudioURL:  "https://www.manyvids.com/...",
    ScrapedAt:  time.Now().UTC(),
    SceneCount: len(scenes),
    Scenes:     scenes,
}
output.WriteJSON(sf, "studio.json")

// Write scenes as CSV.
output.WriteCSV(scenes, "studio.csv")

// Generate a safe filename from a URL.
slug := output.Slugify("https://www.manyvids.com/Profile/1000001/jane-eyre/Store/Videos")
// → "www-manyvids-com-profile-1000001-jane-eyre-store-videos-0e51b52b"
```

**Key functions:** `WriteJSON`, `WriteCSV`, `Slugify`, `EscapeCSVFormula` (the
spreadsheet formula guard `WriteCSV` applies, for callers writing their own CSV). **Key var:** `CSVHeaders` (column order).

`Slugify` appends a short hash of the full URL, so two URLs that sanitize to the same
stem never collide, and the result is **capped at 250 bytes** — `<slug>.json` must fit
the 255-byte filename limit. Only the human-readable prefix is truncated; the hash is
taken over the whole URL, so uniqueness is unaffected.

`SweepStaleTempFiles(dir, maxAge)` removes `.fss-tmp-*` orphans left by a SIGKILL, OOM
kill or power loss between `os.CreateTemp` and the deferred `os.Remove` inside the atomic
writer. `fss scrape` calls it once at the start with a 10-minute floor, so it never races
a concurrent live writer.

`WriteCSV` prefixes `'` to any cell beginning `=`, `+`, `-`, `@`, tab or CR. Scene titles
and descriptions are scraped, so they are attacker-controlled, and spreadsheets evaluate
such cells as formulas on open. The guard lives in `WriteCSV` rather than in the row
builder so a new column cannot bypass it.

## Parsing helpers (`parseutil`)

The `parseutil` package exposes the parsing primitives FSS's own scrapers
share. Public so external callers can reuse the same logic — the helpers
are stable enough that duplicating them would just diverge. Runnable
examples for each helper are on [pkg.go.dev](https://pkg.go.dev/github.com/Anastylosis/FSS/parseutil#pkg-examples).

```go
import "github.com/Anastylosis/FSS/parseutil"

// Video duration strings commonly emitted on adult sites.
parseutil.ParseDurationColon("30:00")    // → 1800 (seconds)
parseutil.ParseDurationColon("01:02:03") // → 3723
parseutil.ParseDurationISO("PT1H2M3S")   // → 3723
parseutil.ParseDurationISO("PT30M")      // → 1800

// English ordinal suffixes — strip before time.Parse against a bare-day
// layout like "2 January 2006".
parseutil.StripOrdinalSuffix("8th May 2026")       // → "8 May 2026"
parseutil.StripOrdinalSuffix("22nd September 2024") // → "22 September 2024"

// OpenGraph metadata — pulls every `<meta property="og:*" content="…">`
// pair into a map. Handles both attribute orderings; values are raw,
// caller decides on html.UnescapeString.
og := parseutil.OpenGraph(htmlBody)
title := og["og:title"]
image := og["og:image"]
```

```go
// Lenient XML — sitemaps and feeds routinely carry an unescaped `&`
err := parseutil.DecodeXML(body, &urlset)
```

`DecodeXML` is `xml.Unmarshal` with strict mode off, and returns its error. Sitemaps in the wild carry
unescaped `&` in titles, which strict `encoding/xml` rejects outright — one bare
ampersand costs the whole document rather than the entry containing it. Input
that parses strictly parses identically here. `NewXMLDecoder(r)` returns the
same lenient decoder over a reader, for a document too large to hold in memory:
read it token by token and `DecodeElement` one entry at a time.

The duration parsers return 0 for empty or unparseable input.
`StripOrdinalSuffix` only touches digit-then-suffix runs, so plain
words containing `st`/`nd`/`rd`/`th` (e.g. `"northwest"`) are safe.
`OpenGraph` returns a non-nil empty map when no tags are present;
repeated `og:foo` tags collapse to the last occurrence in source order.

## API stability

The public packages are the eight in the table above: `scrapers/all`, `scraper`,
`models`, `match`, `output`, `parseutil`, `nfo` and `identify`. Nothing under
`internal/` is part of the API, however useful it looks: those packages (every
site scraper, `httpx`, the stores, `mediafetch`) are unimportable from another
module and change without notice. The same goes for the `fss` command's own
packages.

fss is a command-line tool first and a library second. The library is kept
small and changes are additive where possible, but the exported API is not
frozen. A change that would break an importer's build is called out in the
release notes for the release that carries it. Pin a release tag rather than
`@latest` if you depend on a particular shape, and read the notes when you
upgrade.

The exported API of the public packages is recorded in the `api/` directory, so
every change to it shows up as a diff in the commit that makes it.

Two things are deliberately outside that: which scrapers are registered, and
what they return. Sites are added, renamed and retired, and a scraper's
`ID()` and URL patterns follow the site, so look scrapers up with
`scraper.ForURL` rather than relying on a fixed list.

## Dependency cost

What an import pulls into your build, by package. This was checked with
`go list -deps`; no test pins it, so re-check it when it matters.

- `scraper`, `models`, `output` and `parseutil` use only the standard library
  and this module. In particular `scraper` does not import `internal/httpx`
  (the check that classifies errors is structural for that reason), the stores
  or any scraper.
- `match`, `nfo` and `identify` also depend on `internal/mediafetch`, the
  hardened image downloader, which brings in the shared HTTP client and with it
  `utls` and the compression libraries it needs (brotli, zstd). Importing
  `match` alone is enough to pull them in.
- `scrapers/all` adds everything the scrapers need on top: the HTTP client's
  dependencies as above, a YAML parser and the XDG directory lookup (the
  Stashbox scraper reads the user's config), and the `golang.org/x` modules
  they use.
- The SQLite driver (`modernc.org/sqlite`) is **not** pulled in by any of the
  eight public packages. It belongs to the store, which is internal.

If you write your own scraper and only need the registry, the `scraper`
interface and the `models.Scene` type, import `scraper` and `models` and skip
`scrapers/all`: the build then has no third-party modules at all. See
[`ExampleStudioScraper`](https://pkg.go.dev/github.com/Anastylosis/FSS/scraper#example-StudioScraper) for a scraper
written that way, and [Cost of `scrapers/all`](#cost-of-scrapersall) for
measured binary sizes.
