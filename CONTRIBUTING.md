# Contributing

## Adding a New Scraper

Each site scraper is a self-contained package under `internal/scrapers/<site>/`. The system uses a plugin-based registry — no central config to edit beyond a one-line import.

### 1. Create the package

Create `internal/scrapers/<site>/<site>.go`. Your scraper must implement the `scraper.StudioScraper` interface:

```go
type StudioScraper interface {
    ID() string
    Patterns() []string
    MatchesURL(url string) bool
    ListScenes(ctx context.Context, studioURL string, opts ListOpts) (<-chan SceneResult, error)
}
```

- **`ID()`** — stable lowercase identifier, e.g. `"pornhub"`
- **`Patterns()`** — human-readable URL patterns shown by `fss list-scrapers`, e.g. `"pornhub.com/pornstar/{slug}"`
- **`MatchesURL()`** — returns true if this scraper handles the given URL (use a compiled regex)
- **`ListScenes()`** — starts a goroutine that sends results on a channel, returns the channel immediately

### 2. Register via init()

```go
func init() {
    scraper.Register(New())
}
```

This is called automatically at startup when the package is imported.

### 2a. Regexes compile lazily

Declare package-level patterns with `lazyre.New` (`internal/lazyre`), not
`regexp.MustCompile`. It has the same methods and compiles on first use, so
fss does not compile ~5,000 patterns at startup for every command.
`TestInitAllocationBudget` fails when startup allocation creeps back up, and
`TestEveryLazyRegexpCompiles` catches a bad pattern, which would otherwise
panic mid-scrape. Keep `regexp.MustCompile` only where a `*regexp.Regexp` is
needed, such as a pattern passed to a function that takes one.

### 2b. Host regexes

`MatchesURL` decides which scraper claims a URL, and `scraper.ForURL` returns the
**first** match. A regex that anchors the start but not the end of the host is a
prefix match, so `^https?://(?:www\.)?example\.com` also claims
`https://example.com.evil.invalid/`. Because most scrapers fetch the studio URL
verbatim, that look-alike host's content would be scraped and stored under the
legitimate studio's key.

Terminate the host:

```go
lazyre.New(`^https?://(?:www\.)?example\.com(?:/|$)`)
```

- `\b` is **not** a terminator — there is a word boundary between `com` and
  `.evil`, so the look-alike still matches.
- A regex that continues into a path (`example\.com/videos`) is already
  terminated by the `/`; adding another is wrong.
- In an alternation, each branch that ends at a host needs its own terminator:
  `(?:a\.com(?:/|$)|b\.com/tour/…)`.
- Don't match with `strings.Contains(u, "://"+domain)` — it accepts any host
  that merely contains the domain, and any URL with the domain in its query
  string. Use `scraper.HostMatches(u, domain)`, which compares parsed hosts and
  ignores a leading `www.` on either side.

`TestRegistryMatchesURLTerminatesTheHost` builds a look-alike from every
registered scraper's own advertised host and fails if it matches, so a new
scraper cannot reintroduce this.

### 3. Add a blank import in internal/scrapers/all/all.go

```go
_ "github.com/Anastylosis/FSS/internal/scrapers/<site>"
```

Keep the list alphabetical. This triggers `init()` and registers the scraper. Without this line, the scraper won't be available — neither to the `fss` binary nor to library callers of `scrapers/all`, which both import this package.

### 4. Implement the run() goroutine

The `ListScenes` method launches a goroutine that sends `SceneResult` values on a channel. See `internal/scrapers/pornhub/pornhub.go` for the simplest complete example.

**Use `scraper.Paginate`** for page-numbered pagination — it handles delay, ctx cancellation, progress reporting, KnownIDs early-stop, and scene sending. Your callback just fetches and parses one page:

```go
func (s *Scraper) run(ctx context.Context, studioURL string, opts scraper.ListOpts, out chan<- scraper.SceneResult) {
    // No close(out) here: ListScenes launches run through scraper.Go, which owns it.
    now := time.Now().UTC()

    scraper.Paginate(ctx, opts, "mysite", out, func(ctx context.Context, page int) (scraper.PageResult, error) {
        items, total, err := s.fetchPage(ctx, studioURL, page)
        if err != nil {
            return scraper.PageResult{}, err
        }
        scenes := make([]models.Scene, len(items))
        for i, item := range items {
            scenes[i] = toScene(item, studioURL, now)
        }
        return scraper.PageResult{
            Scenes: scenes,
            Total:  total,                    // set on first page for progress display
            Done:   len(items) == 0,          // or page >= totalPages
        }, nil
    })
}
```

In a mode whose listing is never empty (a studio's full catalogue, not a model, tag, DVD or storefront page), set `PageResult.ExpectScenes: true` and do not set `Done` on an empty page 1, so a parser that stops matching the markup is reported as a parse error instead of an empty studio; see [An empty first page](docs/library.md#an-empty-first-page).

`Paginate`'s known-ID stop ends the walk at the end of the page, never mid-page, and a scraper that skips known IDs without using it must send `scraper.StoppedEarly()` itself (`TestScrapersSkippingKnownIDsReportStoppedEarly`); see [Stopping early on known scenes](docs/architecture.md#stopping-early-on-known-scenes).

A listing walk that feeds a detail pool uses `scraper.Crawl` (§ 4d). For scrapers that can use neither (cursor-based pagination), use the manual loop pattern — every channel send must be wrapped in `select` with `case <-ctx.Done(): return` to prevent goroutine leaks. See `loyalfans` (cursor pagination) for an example. Older pool scrapers such as `manyvids`, `kink` and `nubiles` hand-roll their pool and predate `Crawl`; do not copy that for a new scraper.

**Critical rules:**

- Close `out` exactly once — the consumer blocks on this channel. Launch `run` one of two ways: `scraper.Go(ctx, out, func() { s.run(...) })`, where the helper closes `out` and `run` must not; or `go s.run(...)` with `defer close(out)` as the first line of `run`. Never both. Prefer `scraper.Go` for new scrapers: it also turns a panic into an error result (see [Surviving panics](docs/library.md#surviving-panics)).
- `Paginate` handles ctx cancellation, delay, and progress internally — no manual select needed in the callback

### 4a. Add debug logging

All scrapers must include level-1 debug logging with `scraper.Debugf(1, ...)`. `Paginate` handles page-fetch and total-count logging automatically; add only what it doesn't cover:

```go
// URL mode detection (if your scraper supports multiple URL types):
scraper.Debugf(1, "mysite: scraping model page")

// Worker pool launch (if applicable; scraper.Crawl logs this itself):
scraper.Debugf(1, "mysite: fetching %d details with %d workers", n, workers)
```

Debug levels by convention: **1** = high-level operations, **2** = HTTP requests (handled by `httpx.Do` automatically), **3** = parsing details.

### 4b. Check for URL filtering modes

Most sites support more than just the main video listing. Check whether the site offers filtered views and add support for each:

- **Model/performer page** (`/model/{slug}`, `/pornstar/{slug}`) — scenes for one performer
- **Channel/series page** (`/channel/{slug}`, `/series/{slug}`) — sub-studio scenes
- **Tag/category page** (`/tag/{slug}`, `/categories/{name}`)

Add each supported URL pattern to `Patterns()` so `fss list-scrapers` shows them. See `kink` (channel/model/tag/series) or `nubiles` (model profile) for examples.

**Pitfall**: model pages often mix videos and galleries — only return video entries.

**`Patterns()` is load-bearing, not documentation.** A scraper that does not recognise
a filtered URL falls through to its whole catalogue and stores the result under the
filtered URL's key: a successful-looking scrape of something else entirely.
`scraper.URLLooksUnhandled` compares the operator's URL with the scraper's own patterns
(`{name}` matches one path segment or query value; a subdomain of the pattern's host
counts as the same site) and `scrape` warns when nothing matches. So a URL form the
scraper handles but does not advertise produces a spurious warning, and one it
advertises but does not handle hides a real problem. `TestEveryPatternMatchesItself`
(in `internal/scrapers/all`) pins that every placeholder-free pattern matches itself. A
scraper whose rows are *defined* by a URL form (a Gamma row carrying its own match
regex exists because that channel or studio path is the filtered view it scrapes) can
implement the opt-in `scraper.URLRecognizer` instead of restating the regex as a
pattern.

**A widened URL pattern claims a namespace; check what else lives there.** YourVids'
bare-slug namespace holds ordinary viewer accounts alongside creator vanity URLs, and
both return HTTP 200, so `MatchesURL` cannot tell them apart offline. Only
`/api/creators/{slug}/videos` can, with a 404. The scraper therefore accepts the bare
form, excludes the site's own top-level pages by name (`reservedPaths`, each verified to
exist: five of nine plausible guesses such as `/about` and `/terms` do not), and rejects
a non-creator at the first request with an error naming the problem. That error is
deliberately **not** a `scraper.AbsentError`: the missing thing is the entire catalogue,
so the run must count as incomplete and stay ineligible for an authoritative delete.

Widen a pattern from the site's own data, as far as the real values need and no further.
LoyalFans' slugs may hold dots, which is where a site's files live, so only interior dots
are accepted and file-like names (`robots.txt`) and the paths its robots.txt and sitemap
index show to be its own (`api`, `search`, `sitemap`, `blog`) stay refused. Clips4Sale's
studio slugs may start with a digit, but its clip URLs put an all-digit clip ID in the same
place, so an all-digit second segment stays refused and such a studio is reached by its
bare `/studio/{id}`.

### 4c. Slicing repeated blocks

Go's regexp is RE2: **no lookahead**. Closing a repeated block with an alternation
that names the next block's opening marker *consumes* that marker, so the scan
resumes past it and every second block is silently dropped — a listing parses at
exactly half its real length and looks fine. Slice between the opening markers
instead:

```go
starts := cardRe.FindAllStringSubmatchIndex(body, -1) // cardRe matches the opener only
for i, m := range starts {
    end := len(body)
    if i+1 < len(starts) {
        end = starts[i+1][0]
    }
    card := body[m[1]:end]
    …
}
```

This only bites when iterating *blocks*. A field extractor whose terminator is a
closing tag or a sibling label is fine, because it runs once per block.

### 4d. Concurrency, pacing and timeouts

A new scraper that walks listing pages and fetches each card's detail page in a worker
pool should use `scraper.Crawl` rather than hand-roll the pool. It applies the rules below
(pacing every request, `WorkerCount`, known scenes skipped before any detail fetch,
`StoppedEarly`, `SceneWithoutDetail` for a failed detail, the end of the walk judged on raw
cards with a repeat guard and a page cap, panic recovery, cancellation) in one tested place;
the callbacks only fetch and parse. See [Listing walks with a detail pool](docs/library.md#listing-walks-with-a-detail-pool-crawl).

- **Size the detail pool with `scraper.WorkerCount(opts, <default>)`.** It returns the
  operator's `--workers` when one was set and the scraper's own default otherwise. A
  pool sized straight from a package constant silently ignores the flag, which is what
  `--workers 1` on a fragile site used to do. A scraper that must cap its concurrency
  independently of the flag (a listing walk that degrades the origin, see
  `sexlikereal.maxPageWorkers`) keeps its own constant and says why.
- **`--workers` sizes the detail pool, not the listing walk.** The usual shape, a serial
  page walk feeding a pool of detail fetches, assumes list pages are cheap and details
  dominate. When that is inverted, `--workers` cannot help and raising it makes things
  worse. Before optimising, *time the live endpoints*, because this is invisible in the
  code: compare median and mean per-page latency, since a fat tail (sexlikereal: median
  0.96 s, mean 28 s) means a serial walk pays every stall end to end. `sexlikereal.go`
  fans the page walk out only when there is no `KnownIDs` early stop to preserve, since
  a parallel walk and an ordered early stop are mutually exclusive.
- **Cap an independent page pool with its own constant, never `opts.Workers`.** Upstream
  stall rates can *rise* with concurrency (sexlikereal: about 17% serial against 47% at
  8-way), so an unbounded fan-out degrades the origin and the scrape together.
  `sexlikereal.maxPageWorkers` is the pattern, with a test asserting `-w 500` still yields
  at most 8 concurrent listing requests.
- **A client timeout must clear the origin's own gateway ceiling.** If a site gives up at
  about 30 s, a 30 s `httpx.NewClient()` timeout races it and cancels responses that were
  about to arrive, turning slow pages into failed ones plus a retry storm. Set the
  timeout above the observed ceiling and let the server decide when to quit.
- **`--delay` paces the whole run, not each goroutine.** A `scraper.Pacer` on the context
  hands out one slot per delay to whichever goroutine asks next. Call
  `scraper.Pace(ctx, delay)` wherever you would have written
  `select { case <-time.After(delay): case <-ctx.Done(): … }`; it returns false when the
  context ended, so the cancellation branch becomes the `if` body. Without a Pacer on the
  context it sleeps in the calling goroutine, so a scraper driven directly as a library
  behaves as before. `Paginate` reserves a slot for page 1 without sleeping, so page 2
  waits a full delay after page 1 starts. **Do not write a bare `time.After(delay)` in a
  scraper:** a pool of N workers each sleeping on its own is what made eight workers at the
  500 ms default hit a site about 16 times a second, which is the traffic shape the delay
  exists to avoid. A scraper that genuinely needs its own cadence says why, in the
  `pacingAllowed` map that `TestScrapersPaceThroughPacer`
  (`internal/scrapers/all/pacing_test.go`) checks.
- **Never override `opts.Delay` with a hardcoded floor.** All delay control comes from the
  config and CLI layer. When a site has a known rate-limit floor, expose it as a
  `RecommendedDelay` constant and call
  `scraper.WarnDelayBelow(siteID, opts.Delay, RecommendedDelay)` at the start of `run()`.
  It prints a one-shot `[warn]` per site per process when the configured delay is lower
  and still honours the operator's choice. `julesjordanutil.RecommendedDelay` and
  `newsensationsutil.RecommendedDelay` are the canonical examples.
- **Before adding a delay, a retry or a disguise to a paginated API, check what its
  page-size parameter accepts.** A bot check that counts requests is beaten by asking for
  fewer, not by going slower: MyDirtyHobby's WAF challenges a client from roughly its
  seventeenth request in a window, and the fix was the API's maximum `pageSize` (300),
  not a delay. It is usually the cheapest fix for both sides.

### 4e. Reporting failures

- **Wrap a parse failure in `scraper.ParseError(url, err)` before sending it as
  `scraper.Error(...)`.** HTTP failures classify themselves; "the page loaded but the
  video block is gone" does not, and unclassified it is indistinguishable from an empty
  page. A parser that quietly returns nothing is also indistinguishable from a site with
  nothing on it, and that difference decides whether an authoritative `Save` may delete
  scenes. Neither annotation is required (plain errors still work and stay conservative),
  but a scraper that annotates gets a far better failure report.
- **`scraper.AbsentError` is for an optional sub-listing that legitimately 404s**, so
  probing for one does not make the whole traversal look incomplete. It is opt-in only and
  never inferred from a status code; see [docs/library.md](docs/library.md#classifying-errors)
  for why. Do not map a 404 on a scene's detail page to it: that is a known scene that went
  uncollected, and `--full`'s authoritative `Save` would then delete it. Swallowing detail
  errors is the bug to fix, and mapping their 404s to absent would turn a loud one into a
  quiet destructive one.
- **When a detail fetch fails and the listing card is still worth saving, send it with
  `scraper.SceneWithoutDetail(scene, err)`** (in a `Paginate` callback, put the error in
  `PageResult.DetailErrors` under the scene's ID). The result carries both the scene,
  marked `DetailMissing` so incremental runs fetch it again, and the error, which `fss
  scrape` reports like any other. Send no second `scraper.Error` for the same failure, and
  never set `DetailMissing` yourself (`TestScrapersMarkDetailMissingThroughConstructor`).
  It is only for that one scene's own page; a failed listing page or batch call stays a
  plain `scraper.Error`.
- **A problem that leaves the scene complete is `scraper.NonFatal(err)`.** The usual case
  is a date the site printed and the scraper cannot read: the scene is sent as usual,
  unmarked, and the problem is reported beside it. From a `Crawl` `Detail` callback return
  the scene with `scraper.NonFatal(scraper.ParseError(url, fmt.Errorf("unreadable date %q",
  raw)))`; in a `Paginate` callback put that error in `PageResult.DetailErrors`; in a
  hand-rolled walk send `scraper.Scene(sc)` and then `scraper.Error(scraper.NonFatal(...))`.
  `fss scrape` prints and counts such an error but does not treat the run as incomplete,
  because nothing went missing; without the wrapper one odd date would stop `--full` and
  `--refresh` from ever pruning. Report it only when the text is there and looks like a
  date: an absent date, or a placeholder without a digit ("TBA"), is not an error. Before
  reporting, make sure the parser accepts every form the site prints (a new error here has
  twice turned out to be a date format or a language the parser did not know).
- The classification rests on `httpx` importing `scraper`, so `scraper` cannot import
  `httpx` and the check is structural (`interface{ FailureKind() FailureKind }`). Do not
  invert that import.

### 4f. Sites with several content languages

`scraper.ListOpts.Language` carries an operator-requested content language, resolved per
target from a creator file's `stores[].language`, then `--site-language` /
`site_languages:`, then `--content-language` / `content_language:`
(`resolveTargetLanguage` in `cmd/scrapetargets.go`). A scraper advertises what it can
serve with the opt-in `scraper.MultiLingual` interface, and `scraper.ResolveLanguage`
decides in `scrapeOne` before anything is fetched.

The asymmetry is deliberate. A site with **no** language dimension ignores the request,
because failing there would break every `--all-creators` run that names a language for one
storefront. A site that **has** one and cannot serve the requested tag fails *that target*
rather than silently storing the wrong language. Three scrapers implement it, each with its
set verified live rather than guessed: `mydirtyhobby` (`user_language`, refuses the rest with
HTTP 422), `defloration` (`?language=`, which serves an unknown value as English instead of
refusing it) and `dorcelclub` (the locale is in the *session*, and `?lang=` is inert). Each
defaults to `en`, because that is what it has always stored: defaulting to a site's own
German or French would rewrite every stored catalogue on the next ordinary scrape.

**Verify before advertising a set.** `staxus`'s `lang=N`, `teencoreclub`'s `lang=` and
`mymemberutil`'s `Accept-Language` all look like language levers and are inert, and
dorcelclub's `?lang=` appeared to work until a session cookie was present. Dorcelclub also
shows the second-order trap: the site redirects a locale path whose language the
`Accept-Language` header contradicts, so a scraper that sets the path but not the header
scrapes English while reporting success. Nothing records a stored scene's language: there is
one catalogue per studio URL, so switching languages rewrites titles and descriptions, and
`preserveEnrichment` does not intervene because those fields are not empty. Keep all of this
apart from `--lang` / `language:`, which is help text only.

### 4g. Marketplaces: listing every creator

A marketplace scraper (many creators, one page each) may implement the opt-in
`scraper.CreatorDirectory` so the site's root URL lists every creator; see
`docs/library.md` § Whole-marketplace discovery for the contract. `yourvids` is the worked
example (`internal/scrapers/yourvids/directory.go`).

- **Claim the root only in `MatchesRootURL`.** Never widen `MatchesURL` to the home page:
  `ForURL`, `check` and `detect` must answer for it as before.
- **Emit the URL the scraper stores under**: rebuild it from a host-anchored match of the
  sitemap `<loc>` in the form `PreferredStudioURL` returns, skip entries that are not
  creators, and send each URL once.
- **Read sitemaps with `internal/scrapers/sitemapwalk`.** It streams each file, paces every
  request, and returns a failed child file as an error after the walk instead of stopping.
  Follow only the child files that list creators, and prefer the sitemap index over a
  hard-coded file name when the site splits large lists into numbered files.
- **Zero creators is an error**, never an empty list, and so is a followed child file that
  parses but yields no creator entry (`Walker.ChildDone`): a file the site lost must not read
  as a shorter list. Count entries read, not new creators.
- **Implement `StudioIdentity(url) string`**, keyed on what is stable (an ID, or the slug
  when there is none), so a studio stored under another spelling is not scraped into a second
  row; `TestDirectoryStudioIdentity` requires it.
- **Every request of a creator's scrape takes one pacer slot**, the first one included
  (`PacerFrom(ctx)` before the first request, `scraper.Pace` after): a marketplace run hands
  the same pacer from one creator to the next. Each package pins it with
  `testutil.AssertOneSlotPerRequest`.
- **Add a replay fixture at `<id>/testdata/directory/`**, trimmed from real responses.
  `TestDirectoryEmitsURLsItsScraperAccepts` (in `internal/scrapers/all`) fails for a
  directory without one, and checks every URL it yields against the scraper's own
  `MatchesURL`.
- **Offering the refresh shortcut is a separate, deliberate step.** A directory may also
  implement `scraper.CreatorActivityLister` (`internal/scrapers/yourvids/activity.go`) when
  the site publishes, in one place, each video's creator and publication date. Gather the
  evidence first and write it down in the probe notes: that the source is regenerated (and
  how often: two copies a day or more apart), that its dates are publication dates in a
  known time zone, that for several creators its video set equals what the scraper collects,
  and what share of entries name no creator. Then add the site's ID to
  `TestCreatorActivityListers` (`internal/scrapers/all`), which lists every implementation,
  add a replay fixture of the source, and make every followed file that holds no entry an
  error. Return an error for anything incomplete; leave a creator with an unreadable date
  out of `Newest`. The skip rule (margin, ceiling, sanity checks) lives in
  `cmd/refresh_shortcut.go` and is shared by every site.

### 5. Build the Scene

Populate `models.Scene` with as many fields as the site provides. Required fields:

| Field | Description |
|-------|-------------|
| `ID` | Unique identifier from the site |
| `SiteID` | Your scraper's `ID()` value |
| `StudioURL` | The input studio URL |
| `Title` | Scene title |
| `URL` | Direct link to the scene |
| `ScrapedAt` | `time.Now().UTC()` |

Optional but recommended: `Date`, `Description`, `Thumbnail`, `Preview`, `Performers`, `Tags`, `Categories`, `Duration`, `Width`, `Height`, `Resolution`, `Format`, `Studio`.

For sites with pricing, call `scene.AddPrice()`:

```go
scene.AddPrice(models.PriceSnapshot{
    Date:            now,
    Regular:         19.99,
    Discounted:      9.99,
    IsFree:          false,
    IsOnSale:        true,
    DiscountPercent: 50,
})
```

For free sites (e.g. Pornhub):

```go
scene.AddPrice(models.PriceSnapshot{Date: now, IsFree: true})
```

### 5a. `*util` package conventions

All `*util` packages use `New(cfg SiteConfig)` as the constructor and an unexported
`cfg SiteConfig` struct field. Follow that pattern for a new one. An external test file
that needs to inject a test client does `s := New(cfg)` and then `s.Client = ts.Client()`
rather than building a struct literal.

**When to extract a `*util` package.** When two or more scrapers look similar, do not
extract a shared package until you have written down each scraper's API shape along these
axes: pagination model (page number plus total, cursor, or empty-page detection), auth
(none, or a session bootstrap), response shape (everything in the list, or list then
detail), worker pool (yes or no), parsing (clean JSON, JSON in HTML, or regex-heavy HTML),
date-sort applicability (does a `KnownIDs` early stop work?) and date format. Extract only
if at least 80% of the columns line up. Surface similarity ("all four hit JSON APIs") is not
enough: `manyvids`, `loyalfans`, `faphouse` and `clips4sale` were proposed for a
`jsonapiutil` and rejected after this comparison. Every axis differed, and clips4sale's
recommended-sort listing makes a `KnownIDs` early stop fundamentally inapplicable.

### 6. Check for an existing platform

Before building a standalone scraper, check [docs/platform-detection.md](docs/platform-detection.md) — your site may belong to an existing `*util` package (Aylo, Gamma, Adult Prime, etc.). If so, you only need a thin wrapper with a site config entry. If no match, build a standalone scraper.

### 7. WordPress sites — use wputil

For WordPress-based sites, the `internal/scrapers/wputil` package provides shared helpers:

- `wputil.FetchSitemap()` / `wputil.FetchAllSitemaps()` — XML sitemap parsing. These and `FetchPage` take a headers map; pass `httpx.BrowserHeaders(ua)` for the usual page-navigation headers
- `wputil.FetchPage()` — fetch a single page
- `wputil.ParseMeta(body, titleSuffix)` — extract OpenGraph, `article:tag`, `article:published_time`, shortlink post ID, JSON-LD `VideoObject` width/height, and `articleSection` categories
- `wputil.RunWorkerPool()` — sitemap discovery + parallel page fetching with a `PageParser` callback
- `wputil.SlugFromURL()`, `wputil.ParseDuration()`, `wputil.VideoWidth()` — utility helpers

See `taratainton` and `momcomesfirst` for examples. Your scraper only needs to implement the site-specific `parsePage` callback and registration.

### 8. Use the shared HTTP layer

All scrapers should use the shared HTTP client:

```go
import "github.com/Anastylosis/FSS/internal/httpx"

// In New():
client: httpx.NewClient(30 * time.Second)

// In fetch methods:
resp, err := httpx.Do(ctx, s.client, httpx.Request{
    URL: pageURL,
    Headers: map[string]string{
        "User-Agent": httpx.UserAgentFirefox,
    },
})
```

This gives you connection pooling, automatic retries with backoff (0s/2s/4s), and fail-fast on non-retryable 4xx errors. `httpx.Do()` returns a `*http.Response`: `defer resp.Body.Close()` and read the body with `httpx.DecodeJSON(resp.Body, &v)` or `httpx.ReadBody(resp.Body)`, which are size-limited.

Pick headers to match the request: `BrowserHeaders` describes a page navigation and is wrong on a JSON API call, where `httpx.XHRHeaders(ua, origin)` belongs. `DoJSON`, `DoWithStatus`, `NewLegacyTLSClient` and `NewBrowserTLSClient` each exist for one situation; the cases, and how to diagnose a TLS-fingerprint block, are in [docs/architecture.md](docs/architecture.md#choosing-a-client-and-headers).

### 9. Write tests

Create `internal/scrapers/<site>/<site>_test.go`. Tests should be offline — use `httptest.NewServer` to serve fixture HTML/JSON responses:

```go
func TestParsing(t *testing.T) {
    ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        w.Write(fixtureHTML)
    }))
    defer ts.Close()
    // test against ts.URL
}
```

What to test:

- URL matching (`MatchesURL` with valid and invalid URLs)
- HTML/JSON parsing (page parsing, edge cases, missing fields)
- Pagination (multi-page responses, empty last page)
- `KnownIDs` early stopping

#### Golden fixtures: pin the wire format, not your own struct

If your scraper decodes JSON, add a **golden fixture** — a response captured from
the live API and committed under `testdata/`.

The reason is specific. A test that builds a production type in Go and encodes it
shares the struct tag on both sides of the round trip:

```go
// Renaming `json:"thumb"` to `json:"thumbnail"` on the struct keeps this GREEN,
// while every live scrape silently loses its thumbnails.
body, _ := json.Marshal(apiScene{Thumb: "https://…"})
```

Only a fixture the API produced can catch that. Rules that have earned their place:

- **Capture verbatim.** Slice raw bytes out of the response; do not re-serialise
  through an encoder. Re-encoding normalises key order, escaping (`\/`, `\u0027`)
  and number formatting — exactly what the fixture exists to detect. Add a
  companion `…IsRawCapture` test asserting a distinctive raw form is still present.
- **Trim by whole keys, never by editing values.** Dropping an unused blob to keep
  the file small is fine (`gammautil` drops Algolia's `_highlightResult`); rewriting
  a retained value is not. Say in the comment what was dropped and why.
- **Check for credentials before committing.** This has bitten repeatedly, in three
  different forms: an AWS presigned URL with `AWSAccessKeyId=AKIA…` in a public
  response (`puremature`), JWTs (`ayloutil`, `visitx`), and CSRF tokens in embedded
  page state (`faphouse`, `legsemporium`). Add a `…CarriesNoToken` test asserting
  the markers are absent, so a future re-capture cannot quietly reintroduce one.
- **Document the shapes the fixture pins.** The value is in what a hand-written
  fixture would have got wrong: numeric-looking strings (`"542"` cents, `"148"`
  seconds), objects where a string is expected (`{"en": …}` titles, `created_at`
  as a struct), two ids side by side (`set_id` vs `set_path`, `_id` vs `id`), and
  Elasticsearch's `{"value":…,"relation":"gte"}` total.
- **Mutation-verify it.** Rename a tag in the production struct and confirm the
  golden test fails while the struct-built tests still pass. If nothing fails, the
  fixture is decorative.

A `*util` fixture covers every wrapper that builds its types — pinning
`mymemberutil.VideosPage` covers `rubberpassion`, `rachelsteele` and `kingnoirexxx`
too, so check for that before adding a redundant one.

#### Offline means offline: sitemap fixtures leak to the live site

Pointing the scraper's base URL at `ts.URL` is **not** enough to make a
sitemap-driven test offline. Sitemap fixtures are captured verbatim, so their
`<loc>` entries are absolute URLs on the real site:

```xml
<loc>https://honeytrans.com/scenes/1310/latina-transsexual-returns-to-toy-ass</loc>
```

A scraper that fetches those URLs as given (`sceneRef{url: u.Loc}`) walks
straight out of the test. Overriding `siteBase` / `s.base` redirects only the
sitemap request; every detail fetch that follows still hits production, the
`httptest` handler never serves `detail.html`, and the assertions grade live
markup instead of the fixture.

Such a test passes on a dev machine and fails on a sandboxed CI runner, on a
page nobody touched. It also means a green run tells you nothing about your
parser. Use `testutil.SitemapServer`, which rewrites the fixture's host to the
test server before serving it:

```go
// Rewrites https://honeytrans.com → the test server; serves the sitemap for
// any "sitemap"-ish path and detail for everything else.
srv := testutil.SitemapServer(t, "https://honeytrans.com",
    readFixture(t, "sitemap.xml"), readFixture(t, "detail.html"))
```

Then assert the fetches stayed local. `scene.URL` is the URL that was actually
requested, so this is a direct check:

```go
if !strings.HasPrefix(sc.URL, srv.URL) {
    t.Errorf("scene %s fetched %q, which is not the test server", sc.ID, sc.URL)
}
```

`SitemapServer` also fails the test if the fixture no longer contains the host
you passed — otherwise a refreshed fixture would silently turn the rewrite into
a no-op and re-enable live fetches. Scrapers that extract only the slug from
`<loc>` and rebuild it against their base (`joybear`, `producersfun`) are not
exposed to this; ones that follow `u.Loc` directly (`arx`, `kristenbjorn`,
`frenchtwinks`, `lustreality`) are.

A quick way to spot the problem in an existing test: an offline `TestListScenes`
should run in ~0.00s. If it takes hundreds of milliseconds, it is talking to
something.

#### Turning a live failure into an offline fixture: record, trim, replay

`httpx` can record what a scraper fetched and replay it with no network. This
replaces `SitemapServer`'s host rewriting for new tests: replay answers by the
original URL, so absolute `<loc>` URLs from a sitemap work untouched.

1. **Record.** Run the failing scrape into an empty directory:

   ```bash
   FSS_RECORD_DIR=/tmp/rec fss scrape https://example.com/videos
   ```

   Every request through `httpx` becomes one file,
   `example.com_GET_videos_1a2b3c4d.exchange` (`host_METHOD_path_hash`, with
   `_2`, `_3` for repeats of the same request such as a retried 503). The
   format is plain text and the body is raw, so it reads and diffs like the page:

   ```
   # fss exchange v1
   method: GET
   url: https://example.com/videos?page=2&token=REDACTED
   request-header: Accept: text/html
   status: 200
   response-header: Content-Type: text/html

   <html>… raw body …
   ```

   Cookies, `Authorization`, API-key/token headers, `Set-Cookie`, query
   parameters such as `token`, `key`, `signature`, `X-Amz-*`, and the same
   names inside JSON/form request bodies are written as `REDACTED`. Redaction
   is by name: read the files before committing, because a secret in a path
   segment or a response body is not caught. Do not record into a directory
   that already holds recordings; stale files from an earlier run linger.
2. **Trim.** Delete exchanges the test does not need, cut the body down to the
   markup the parser reads, or point several exchanges at one file with
   `body-file: ../detail.html` in place of an inline body.
3. **Commit** the directory under `testdata/` (e.g. `testdata/replay/`).
4. **Replay** in the test; nothing else is needed, no `httptest` server and no
   `s.Client` override:

   ```go
   rt := httpx.ReplayFixtures(t, "testdata/replay")
   s := New()
   ch, _ := s.ListScenes(ctx, "https://example.com", scraper.ListOpts{})
   // ... assertions ...
   rt.AssertAllUsed() // fails for a recording nothing requested
   ```

   An unmatched request fails the test naming its method and URL, and the
   scraper sees an error. `ReplayFixtures` is process-global, so a test that
   uses it must not call `t.Parallel()`. `arx` and `kristenbjorn`
   (`TestListScenes`) are worked examples. In a test, `httpx.RecordTo(t, dir)`
   records the same way.

For live integration smoke tests that hit the real site, use the shared `testutil` helper. Each scraper has an `integration_test.go` like:

```go
//go:build integration

package <site>

import (
    "testing"
    "github.com/Anastylosis/FSS/internal/scrapers/testutil"
)

// liveStudioURL — pick a stable studio. Update if it 404s.
const liveStudioURL = "https://example.com/profile/123/some-name"

func TestLive<Site>(t *testing.T) {
    testutil.SkipIfPlaceholder(t, liveStudioURL)
    testutil.RunLiveScrape(t, New(), liveStudioURL, 2)
}
```

`testutil.RunLiveScrape` fetches the first 2 scenes, validates each via `testutil.ValidateScene` (non-empty `ID`/`Title`/`URL`/`Date`, plausible `Duration`, etc.), and logs the first scene's full struct so you can eyeball field mappings on `-v`. `SkipIfPlaceholder` skips cleanly when `liveStudioURL` still contains `REPLACE-ME` — use it for new scrapers until you find a stable URL.

#### A dead site skips; a broken scraper fails

A scrape that returns nothing is either a scraper that broke or a site that
stopped serving, and the suite is only a useful health signal if it tells the
two apart. When `RunLiveScrape` collects no scenes it decides which it is
before failing:

- **The scrape's own errors come first.** They name the URL the scraper could
  not fetch, which is often not the studio URL — HumiliationPOV's front page
  answers 200 while the WordPress REST API underneath it 500s. Errors that are
  *all* site-side (HTTP 5xx, a domain that does not resolve, a refused
  connection) skip the test. A single error that is not — a parse failure, a
  4xx — keeps the whole run a failure.
- **With no errors at all**, the scraper walked a page and found nothing in it,
  which is usually a parser regression. The studio URL is then probed directly,
  and only an unreachable host, a 5xx, or a redirect onto a *different* domain
  (a parked or rebranded site) skips.

Two deliberate exclusions. **A 4xx never skips** — it is far more often a URL
the scraper built wrongly than a site that has gone away. **A timeout never
skips** either: it is as likely to be a client deadline set below the origin's
own ceiling, which is our bug to fix, not the site's.

The check runs *only after* a scrape has already failed, never as a gate before
one. That ordering matters — some CMSes serve real content under a 5xx (SexMex
does), and pre-checking the status would skip scrapers that work perfectly well.

A skip means the scraper is **untested, not known-good**. Re-run when the site
is back rather than reading the skip as a pass.

The classification has a few more cases, each added after a real site needed it:

- A 4xx never skips, with one exception. When every error is a 4xx *and* the studio page's
  own `<title>` is a maintenance notice (Heyzo answers 「メンテナンスのお知らせ」 under 403
  on every path), the run skips (`underMaintenance`). Likewise when the site's home page
  answers 404 or 410 (`homePageGone`), which a wrong scraper URL cannot cause.
- A parse failure skips only when the home page has stopped being a page at all: a few bytes
  of plain text with no markup (`placeholderHome`; VR Allure answers every path with just
  `vrallure.com`).
- A run whose errors were *all* timeouts falls through to the same probe and lets the site
  answer. A host that alternates between refusing and hanging used to fail on the hanging
  runs and skip on the refusing ones.
- A CMS serving its licence-expiry page under HTTP 200 also skips (`cmsOutage`): the status
  cannot say the tour is gone, and a vendor-wide expiry takes several tours down at once.

**The probe must ask the way a scraper does**, through `httpx` with `BrowserHeaders`. A bare
client sending only a User-Agent is not the request the site answered a moment earlier, and
the difference decides verdicts: Score Group's CDN resets the HTTP/2 stream for a header set
that thin, so many of its sites reported "the site could not be reached" and skipped, while
every one of them returned 200 to the same probe with browser headers and was in fact failing
for a reason of our own (see [docs/platform-detection.md](docs/platform-detection.md)). A
probe that fails for its own reasons excuses the scraper from a verdict it should have faced.

`RunLiveScrape` leaves `Workers` unset, so each scraper uses its own default: pinning a
number throttled the live tests below it once `scraper.WorkerCount` made the flag real.

A table-driven live test that calls `t.Parallel()` per row fans out to `-parallel`'s width
against one origin. For a network whose sites share a CDN that is a burst, so bound it with
`testutil.NewGate(n)`: `t.Parallel()` then `gate.Enter(t)` as the subtest's first two lines.

Run all of them:

```bash
make smoke              # all scrapers + Stash
make smoke-one SCRAPER=<site>   # one scraper
make smoke-stash        # Stash integration only
```

These are **never run in CI** (Cloudflare blocks shared GitHub-runner IP ranges, and they hit live sites / local services). They're a manual pre-release check.

#### Stash integration tests

The Stash integration tests (`cmd/stash_integration_test.go`) verify fss's Stash layer — client construction, the flag-to-filter mapping, and the lookups `import` and `revert` make — against your real Stash instance. They are **read-only**: nothing is created, updated or deleted. The GraphQL client itself is tested in [stash-go](https://github.com/Anastylosis/stash-go), which has its own read-only live suite.

```bash
# Default: connects to http://localhost:9999, no auth
make smoke-stash

# Custom URL and/or API key
FSS_STASH_URL=http://192.168.1.50:9999 make smoke-stash
FSS_STASH_URL=http://192.168.1.50:9999 FSS_STASH_API_KEY=yourkey make smoke-stash
```

If Stash isn't reachable, all tests skip gracefully — no failures.

### 10. Update docs

- Add a row to [docs/scrapers.md](docs/scrapers.md) with the site name, URL pattern, platform, and notes.
- Run `go test ./internal/scrapers/all/...`. `TestReadmeScraperCount` and `TestSitesMdInSync` rewrite the site count in `README.md` and regenerate [docs/sites.md](docs/sites.md) from the registry; the first run fails to tell you they changed, so commit both files.

### 10a. Retiring a scraper

Keep its `docs/scrapers.md` rows. Strike every cell through (`~~…~~`) and open the notes
cell with `**Retired YYYY-MM-DD** — <reason>`, so the table stays a record of what fss once
covered, and add the studio to *Studios deliberately not covered* too. `TestSitesInSync`
(`internal/retired`) parses those rows into `internal/retired/sites.go` (hosts from the link
and the patterns cell, the date, the first sentence of the reason), so `fss check` and
`fss scrape` report the site as retired instead of offering a support request. Run the test
and commit the regenerated file.

### 11. Verify

```bash
go build ./...                           # compiles
go vet ./...                             # static analysis
go test -race -count=1 ./...             # all tests pass
go build -o fss . && ./fss list-scrapers # new scraper appears
```

`make ci` runs every CI gate that can run locally, and is worth running before pushing to master: `make lint` (go vet plus `golangci-lint`), the offline-isolated test run, the build, vet and public-package tests with go.mod's minimum Go, a Windows `go vet`, the AUR `.SRCINFO` and Dockerfile Go-version checks, `govulncheck ./...` (skipped with a message when it is not installed) and the fuzz targets against their seed corpora. `make lint` fails with the rebuild command when the installed `golangci-lint` is older than the version pinned in `.github/workflows/ci.yml`; `GOLINT=<path>` points it at another binary.

#### Registry-wide checks your scraper must satisfy

Several tests in `internal/scrapers/all` run against **every** registered scraper, so a
new one can fail tests in a package you never touched. What they check, and what a
failure means:

| Test | Requires | Typical fix |
|------|----------|-------------|
| `TestRegistryIDsAreWellFormed` | `ID()` is lowercase `[a-z0-9-]+` and unique | the ID becomes a store filename and a config key — no spaces, dots or capitals |
| `TestRegistryPatternsArePresent` | `Patterns()` non-empty, no blank entries | a blank entry usually means a derivation like `strings.TrimPrefix(base, …)` returned `""` |
| `TestRegistryPatternsAreNotGlued` | a bare-host pattern is not run into a path | you concatenated a path onto `SiteBase` without a leading `/`, giving `example.comtour/…` |
| `TestRegistryMatchesURLIsNotOverBroad` | `MatchesURL` rejects `example.com` and friends | anchor the regex (`^https?://…`) and escape dots (`\.`) |
| `TestScrapersExitOnCancelledContext` | the channel closes on an already-dead context | check `ctx.Err()` before the first fetch |
| `TestScraperSendsAreGuardedByContext` | every send on a `scraper.SceneResult` channel (matched by type, whatever the variable is called) is in a `select` with a context's `Done()` | see [architecture.md](docs/architecture.md#channel-based-streaming) |
| `TestSitesMdInSync` | `docs/sites.md` matches the registry | **it rewrites the file and fails once** — just commit the regenerated `docs/sites.md` |

The over-broad check is the one worth understanding rather than just satisfying:
`scraper.ForURL` returns the **first** registered match, so a loose regex takes over every
scraper after it in registration order. The scrape then appears to work and quietly
produces a different studio's catalogue.

`ForURL` does notice the ambiguity — but it reports it via `Debugf(1, …)`, so nothing is
printed unless the user passes `-d`. If a URL is scraping the wrong site, run
`fss scrape <url> -d` and look for `registry: … also matched by [...]`.

Go's RE2 has no negative lookahead, so where two scrapers legitimately overlap (a network
catch-all and its sub-studios), registration **order** is how the overlap is resolved —
register the specific ones first. `bronetwork` is the worked example: its sub-studios live
at `thebronetwork.com/categories/<slug>`, and until they were registered ahead of the
network catch-all, pasting a sub-studio URL scraped the entire network.

### Reference implementations

| Scraper | Complexity | Good example of |
|---------|-----------|-----------------|
| `pornhub` | Simple | HTML scraping, minimal fields, free content |
| `momcomesfirst` | Simple | WordPress site using `wputil` shared package, JSON-LD VideoObject |
| `babes` | Simple | Thin wrapper around `ayloutil` for an Aylo/Juan site |
| `digitalplayground` | Simple | Thin wrapper around `ayloutil` for an Aylo/Juan site |
| `mofos` | Simple | Thin wrapper around `ayloutil` for an Aylo/Juan site |
| `realitykings` | Simple | Thin wrapper around `ayloutil` for an Aylo/Juan site |
| `tabooheat` | Simple | Thin wrapper around `gammautil` for a Gamma Entertainment site |
| `naughtyamerica` | Medium | Open JSON API, paginated, multi-domain (several sister sites), VR support, thumbnail URL construction from trailer paths |
| `nubiles` | Medium | EdgeCms HTML scraping, 20+ network domains, hand-rolled detail page worker pool (predates `Crawl`), model/category URL filtering |
| `bangbros` | Medium | Aylo/Juan REST API with slug-to-ID resolution for `/websites/` and `/category/` URLs, uses `ayloutil` |
| `brazzers` | Medium | Aylo/Juan REST API, instance token auth, multi-filter URL parsing, series support, uses `ayloutil` |
| `loyalfans` | Medium | POST-based JSON API, cursor pagination (`page_token`), session init, owner filtering |
| `apclips` | Medium | HTML scraping, listing + detail pages for dates/tags, price tracking |
| `faphouse` | Medium | HTML listing + detail pages with embedded JSON (`view-state-data`), model/studio URL types, price tracking |
| `apovstory` | Medium | PHP tour site, HTML listing + detail pages, category extraction |
| `manyvids` | Medium | JSON API, pricing, hand-rolled detail-page worker pool (predates `Crawl`) |
| `clips4sale` | Medium | Multi-page HTML, categories, pricing |
| `iwantclips` | Medium | JSON API, double HTML-unescaping |
| `mydirtyhobby` | Medium | JSON API with auth headers |
| `taratainton` | Medium | WordPress/sitemap-driven discovery, HTML meta parsing, hand-rolled worker pool (predates `Crawl`), uses `wputil` |
| `missax` | Medium | HTML scraping, hand-rolled listing + detail page worker pool (predates `Crawl`), no API |
| `puretaboo` | Medium | Algolia search API, session API key extraction, rich structured JSON, uses `gammautil` |
| `adultprimeutil` | Medium | `scraper.Crawl` worked example: launched with `scraper.Go`, `ExpectScenes` on an unfiltered walk, listing fields set before the detail fetch |
| `scoregrouputil` | Medium | `scraper.Crawl` worked example with `ExpectScenes` and a single-page model URL; `Run` closes `out` itself |
| `mymemberutil` | Medium | `scraper.Crawl` worked example: `EndOnAllKnownPage`, synchronous `Run` the caller launches and closes |
| `rachelsteele` | Medium | MyMember.site SaaS platform, JSON list API + HTML detail pages, JSON-LD keywords parsing |

---

## Changing an existing scraper

### Adding a new field to `models.Scene`

1. **`models/scene.go`** — add the field with a JSON tag. Make it optional (`omitempty`); bump `models.StoreSchemaVersion` only if existing files would have to be read differently (see [docs/metadata.md](docs/metadata.md)).
2. **The scraper** — populate the field in `toScene()` (or the equivalent mapping function).
3. **`output/output.go`** — *append* the column name to `CSVHeaders` and the value to `sceneToRow()`. Never insert in the middle: positional CSV readers depend on the order.
4. **SQLite** (`internal/store/sqlite.go`) — add a new numbered migration (`ALTER TABLE scenes ADD COLUMN …`), write the column in `upsertScene` and read it in `Load`. Also add the field to `sceneContentHash` in `internal/store/contenthash.go`, or `Save` will treat a scene whose only change is this field as unchanged and skip it.
5. **Docs** — add the field to the data model and CSV tables in [docs/usage.md](docs/usage.md), and to [docs/metadata.md](docs/metadata.md) if it changes what the store records.

### Adding a new URL pattern to an existing scraper

Update `Patterns()` to return the new pattern and `MatchesURL()` to recognise it, then add a test case to `TestMatchesURL`. Both matter: `fss scrape` compares a URL against `Patterns()` and warns when none matches, because an unrecognised filtered URL falls through to the whole catalogue and gets stored under the filtered URL's key.

## Translations

The CLI's help text is translatable. A language is one flat JSON file under
`internal/i18n/locales/`, keyed on the English source string, and no Go is
involved: copy `en.json`, fill in what you're sure of, leave the rest
as `""` (empty falls back to English), run `make test`, open a PR.

Translating in the browser works too:
<https://hosted.weblate.org/projects/fss/help-text/> writes the catalog and
opens the pull request for you.

Reword an English help string and you change a key, orphaning its
translations — `make i18n-extract` regenerates the template and the test
suite names every catalog that went stale.

Full rules and the resolution order in [docs/translations.md](docs/translations.md).

---

## Cutting a release

Releases are tagged with `vMAJOR.MINOR.PATCH`. Pushing the tag triggers `.github/workflows/release.yml`, which builds the cross-platform binaries and `.deb`/`.rpm` packages automatically and then **pauses for manual approval** before publishing.

### Steps

```bash
git tag -a v1.7.0 -m "v1.7.0"
git push origin v1.7.0
```

The tag's annotation is rendered as a callout at the **top of the release page**,
above the commit list — use it for what the commits cannot say on their own:

```bash
git tag -a v1.7.1 -m "maintenance release only, no new scrapers

Existing scrapers are unaffected; no config or store changes."
git push origin v1.7.1
```

The first line becomes the bold heading and the rest the body. A lightweight tag
(`git tag v1.7.1`) simply omits the callout — it has no message of its own, and
the commit it points at is not a release note. Signed tags (`git tag -s`) are
fine; the signature block is stripped.

Every release also opens a linked **Discussion** in the *Announcements* category,
seeded with the release body, so users have somewhere to reply that is not an
issue. Two consequences worth knowing:

- The category is named in `release.yml`. Renaming or deleting *Announcements* on
  GitHub breaks the release job — and it breaks it late, after the binaries are
  built and the smoke gate is approved.
- A release's discussion cannot be changed once created, so re-running the
  `release` job for a tag that already published will fail at that step. Cut a new
  patch tag rather than re-running it. (This does not affect the `aur`,
  `homebrew` and `docker` jobs, which are still safe to re-run on their own.)

The same message is shown by `fss version` when it reports an available update,
so it reaches users who never open the release page. It is read back out of the
release body's leading blockquote rather than from the tag object, which keeps
the update check to a single request — see `releaseNote` in `cmd/version.go`. If
you ever change how the callout is rendered above, check that parser: its failure
mode is to show no annotation at all rather than to show it wrongly, so a
mismatch is silent.

Then go to the **Actions → Release** run on GitHub, click *Review deployments*, tick `manual-smoke-gate`, and approve. Once the `release` job finishes, three jobs run automatically: `aur` publishes to the AUR (with one retry on transient SSH failure), `homebrew` renders the formula into the tap, and `docker` builds and pushes the image to `ghcr.io`. All three sit behind the single approval gate — if one fails you can re-run *just that job* from the Actions UI without re-cutting the GitHub Release.

### What the release produces

| Artifact | Platforms |
|----------|-----------|
| `.tar.gz` binaries | linux/amd64, linux/arm64, darwin/amd64, darwin/arm64 |
| `.zip` binary | windows/amd64 |
| `.deb` package | linux/amd64, linux/arm64 |
| `.rpm` package | linux/amd64, linux/arm64 |
| AUR `fss` package | auto-published after release |
| Homebrew formula (`brew install anastylosis/tap/fss`) | darwin and linux, amd64 and arm64; auto-published after release |
| Docker image (`ghcr.io/anastylosis/fss`) | linux/amd64, linux/arm64 |

The `.deb`/`.rpm` packages are built by [nfpm](https://nfpm.goreleaser.com/) using `nfpm.yaml`. To test locally:

```bash
go install github.com/goreleaser/nfpm/v2/cmd/nfpm@latest
GOOS=linux GOARCH=amd64 go build -o dist/fss .
GOARCH=amd64 VERSION=1.7.0 nfpm package --packager deb --target dist/
```

### Approver checklist

Before clicking approve, confirm:

- [ ] `make smoke` (scrapers + Stash integration) passed locally — CI cannot run these because Cloudflare blocks shared GitHub runner IP ranges and Stash is a local service.
- [ ] The release notes (the tag annotation, shown at the top of the release page, plus the generated commit list) accurately describe user-visible changes. There is no CHANGELOG file.
- [ ] No known regressions in any of the high-severity checks you track.
- [ ] The new binary's `fss version` shows the expected tag when run locally.

The gate is a **trust-me** check — nothing verifies that you actually ran the smoke tests. Its only job is to force a pause-and-think before a release goes public.

### CI tool version pins

These pins live inside `run:` shell strings (not `go.mod`) so Dependabot can't bump them automatically — review them when you cut a release. They now live in `Anastylosis/.github`, as input defaults on the reusable workflows, and a repo overrides one by passing the input rather than by editing a `go install` line:

| Tool | Pin | Input | Reusable workflow |
|------|-----|-------|-------------------|
| `gotestsum` | `v1.13.0` | `gotestsum-version` | `go-ci.yml` (test job) |
| `golangci-lint` | `v2.15.0` (set in this repo's `ci.yml`) | `golangci-lint-version` | `go-ci.yml` (lint job) |
| `govulncheck` | `v1.3.0` | `govulncheck-version` | `go-ci.yml` (vulncheck job) |
| `nfpm` | `v2.46.3` | `nfpm-version` | `go-release.yml` (build job) |

The linter must be built with a Go at least as new as go.mod's `toolchain` line, or it refuses the module; that is why this repo overrides the shared default. `make lint` reads the pin from `ci.yml`.

Bump the default in the shared repo when every project should move together; pass the input from this repo's caller when only FSS should. Check the upstream changelog for breaking format changes — `gotestsum` in particular produces the `junit.xml` uploaded to Codecov. (The coverage summary reads `coverage.out` directly, so it is unaffected by `gotestsum`'s output format.)

The actions themselves (`actions/checkout`, `codecov/codecov-action`, …) are pinned to exact patch versions in the shared workflows, not to moving major tags, so an unrelated `v7.x` release cannot turn CI red. One Dependabot PR in `Anastylosis/.github` bumps them for every repo at once; nothing needs changing here, because this repo's workflows reference `…@v1`, a major tag that is re-pointed as the shared workflows move.

### Cross-platform testing

The `Test` job runs on Linux only. `Cross-build` compiles for darwin and windows
but runs nothing, so a separate **`Test (windows-latest)` / `Test (macos-latest)`**
matrix job executes the suite on the other two platforms.

This is not belt-and-braces. Several invariants are stated in terms of POSIX
behaviour and have a different — sometimes absent — meaning elsewhere:

- `internal/store/flock_windows.go` implements the process lock with
  `LockFileEx`; its tests (`flock_windows_test.go`) are only ever executed by
  this job.
- `output.atomicWriteFile` depends on rename-over-existing, whose failure modes
  differ on Windows when the destination is open.
- The 250-byte `Slugify` cap is derived from the POSIX 255-byte *filename* limit;
  Windows constrains the whole path instead.

The job runs **without `-race`** on purpose: races are OS-independent and the
Linux job already covers them, while requiring the race detector would pull in a
C toolchain dependency on the Windows image for no benefit to the bug class this
job exists to find.

### CodeQL and dependency review

- **CodeQL** — taint analysis of *this repository's own code*, weekly and on every
  push/PR. `govulncheck` and Trivy both look at dependencies; neither reads our
  code. Findings land in the Security tab. CodeQL's Go pack is weaker than its
  JS/Java packs, so treat a quiet run as weak evidence rather than proof.

  It runs from GitHub's **default setup**, configured in Settings → Code security,
  not from a workflow in this repository. There is deliberately no `codeql.yml`:
  GitHub rejects the SARIF upload from an advanced workflow while default setup is
  enabled (`CodeQL analyses from advanced configurations cannot be processed when
  the default setup is enabled`), and default setup already covers Go with the same
  query suite plus `actions`, `python` and `ruby`. Adding a workflow means turning
  default setup off first — worth it only for something it cannot express, such as
  the `security-extended` suite, custom queries or path filters.
- **`dependency-review.yml`** — blocks a PR that adds a dependency with a
  high-or-worse advisory. It only fires on `pull_request`, so it does nothing while
  the maintainer pushes straight to master; it is in place so the first outside
  contribution gets reviewed on arrival.

### CI security checks

`govulncheck` runs on every CI build but is **informational only** — it never fails the pipeline, and there is no release-time gate that fails on findings.

Why: the Go vulnerability database reports findings against the Go toolchain itself (not just third-party deps), so a "fail on any finding" policy would force a Go toolchain bump every time a new Go point release lands — even for low-severity issues that don't affect this codebase. The trade-off is intentional: vulnerabilities surface as workflow warnings, and the maintainer decides when to bump `go.mod` and the runtime.

When triaging a new govulncheck warning:

1. Read the finding in the CI logs (`Vulncheck (informational)` job) — note the GO-YYYY-NNNN ID and which symbol triggers it.
2. If it's a `stdlib` finding, decide whether the call path is actually reachable in this codebase (govulncheck's symbol-level analysis already filters most of these).
3. Bump `go.mod`'s `go` directive and re-run `go mod tidy`. The next workflow run should clear the warning.
4. If you can't bump immediately, link the issue ID in a TODO so a future release can clear it.

### API stability

The exported API of the eight public packages is checked in as `api/<package>.txt`, one sorted line per exported symbol. `TestAPISnapshot` (part of `make test`) fails with a diff when the code and the files disagree; run `make api` to regenerate them and commit the result with the change. `make api-compat` (part of `make ci`) compares the working tree with the last release tag and fails on a removed symbol or a changed signature, field type or struct tag. An addition passes, and so does a changed constant value (the type is still compared). List a deliberate break in `api/except.txt` as `package | key | reason`, only when the break is intended and the release note says so; the entry is dead weight after the next tag. The Makefile skips it when git has no tag; with a tag set, a ref that does not resolve fails the check.

### AUR and Homebrew

Packaging files live in `packaging/`:

- `packaging/aur/PKGBUILD` — Arch Linux AUR package. **Automatically published** to the AUR after the GitHub Release is created (via the `KSXGitHub/github-actions-deploy-aur` action in the shared release workflow). Requires the `AUR_SSH_PRIVATE_KEY` secret.
- `packaging/homebrew/fss.rb` — template for the Homebrew formula. **Automatically published**: the `homebrew` job fills in the version and the four tarball checksums from `SHA256SUMS` and commits the result to [`Anastylosis/homebrew-tap`](https://github.com/Anastylosis/homebrew-tap) as `Formula/fss.rb`. Requires the `HOMEBREW_TAP_SSH_KEY` secret (a write deploy key on the tap repo). Edit the template here, never the rendered formula in the tap — the next release overwrites it.

Every release artifact also carries a SLSA v1 build attestation (`actions/attest-build-provenance` in the `release` job), verifiable with `gh attestation verify <file> --owner Anastylosis`. `SHA256SUMS` proves a download arrived intact; the attestation is what proves it came from this pipeline, since the checksums are generated by the same job that builds the binaries.

Both AUR and Homebrew support system-level updates (`yay -Syu` / `brew upgrade`). For `.deb`/`.rpm` auto-updates via `apt upgrade`/`dnf upgrade`, a hosted package repository (e.g. Packagecloud, Cloudsmith, or Gemfury) is needed — see `docs/enhancements.md`.

### One-time setup (per maintainer / per fork)

The `manual-smoke-gate` environment must exist in the GitHub repository before the workflow can pause on it. To create it:

1. Repository → **Settings → Environments → New environment**, name it `manual-smoke-gate`.
2. Under **Deployment protection rules**, tick *Required reviewers* and add yourself (and any co-maintainers).
3. Save. No environment secrets are needed.

Without this, the release workflow will fail with `Environment "manual-smoke-gate" not found` on the first tag push. Environment protection rules with required reviewers are free for public repositories.

## Cutting a GUI release

The desktop app in `gui/` has its own version line. It is released by tag, with `.github/workflows/gui-release.yml`, and separately from fss.

### Steps

1. **Release fss first when the app's minimum fss version rises.** The app bundles the newest stable fss release (`vX.Y.Z`, never a pre-release or a `gui/` tag), and `MinFssVersion` in `gui/internal/bridge/service.go` is the oldest fss it accepts. If the newest fss release is older than that minimum, the workflow stops on a tag push, so the fss release has to exist before the GUI tag.
2. **Try it without publishing.** In **Actions → GUI release**, click *Run workflow* and enter a version such as `0.0.0-dryrun`. This builds all four assets and `SHA256SUMS` on every platform and uploads them as workflow artifacts. It creates no release.
3. **Tag and push.**

   ```bash
   git tag -s gui/v1.0.0 -m "gui/v1.0.0"
   git push origin gui/v1.0.0
   ```

   The tag must be `gui/vMAJOR.MINOR.PATCH`, with an optional `-suffix` (a suffix makes it a pre-release). A `gui/` tag does not match the `v*` pattern, so it does not start the fss release workflow.

### What the workflow does

- Builds the app on Linux, Windows and macOS runners, stamping the version into the binary.
- Downloads the fss release binaries and checks them against that release's `SHA256SUMS`. It bundles them unchanged, so `fss version --update` keeps working inside the app. On macOS the two architectures are joined into one binary.
- Packages `fss-gui-<version>-windows-amd64-setup.exe`, `fss-gui-<version>-windows-amd64.zip`, `fss-gui-<version>-darwin-universal.zip` and `fss-gui-<version>-linux-amd64.tar.gz`, checks each one, and writes `SHA256SUMS`.
- Attests the build provenance of every file and publishes the release, titled "FSS GUI <version>".

There is no approval gate, so the release is public as soon as the workflow finishes. Nothing is code-signed. The notes tell users about the SmartScreen and Gatekeeper prompts, which [docs/gui.md](docs/gui.md) walks through.

The release is deliberately **not marked Latest** (`--latest=false`). The repository's "Latest release" must stay the newest fss release, because the install instructions and the repository's *Latest* link send people to fss. Never edit a GUI release to make it Latest.
