# Architecture

This document describes the high-level design of FSS for contributors. For usage, see [usage.md](usage.md). For adding a scraper, see [CONTRIBUTING.md](../CONTRIBUTING.md).

## Overview

```
main.go                      ← blank-imports each scraper to trigger init()
  │
  ├── cmd/scrape.go           ← CLI entry point, orchestrates scraping
  │     │
  │     ├── scraper.ForURL()  ← registry lookup: URL → scraper
  │     │
  │     ├── scraper.ListScenes() → chan SceneResult
  │     │                          ↑ goroutine streams results
  │     │
  │     ├── collectScenes()   ← drains channel, displays progress
  │     │
  │     └── store.Save()      ← persists to JSON or SQLite
  │
  ├── cmd/stash_import.go     ← matches FSS scenes → Stash scenes
  │     ├── match.BuildIndex()
  │     ├── idx.Match()
  │     └── stash.Client.UpdateScene()
  │
  ├── cmd/stash_unmatched.go  ← queries Stash for unmatched scenes (shared with Cove: cmd/unmatched.go)
  ├── cmd/catalog*.go         ← compares the scraped works with a library
  │     └── internal/works    ← groups listings into works, links videos to them
  ├── cmd/stash_revert.go     ← undoes a previous stash import
  ├── cmd/identify.go         ← matches video files → NFO sidecars
  │     └── cmd/identify_torrents.go ← the same, from .torrent files
  └── cmd/version.go          ← prints version and checks for updates
```

## Plugin Registry

**Files:** `scraper/registry.go`, `scraper/interface.go`

Scrapers register themselves at import time — no config, no discovery:

```
init() → scraper.Register(New()) → appends to global slice
main.go blank-imports each scraper package → triggers init()
```

At runtime, `scraper.ForURL(url)` iterates registered scrapers and returns the first whose `MatchesURL()` matches. `scraper.ForID(id)` looks up by stable identifier. `scraper.All()` returns everything (used by `list-scrapers`). See [docs/library.md](library.md) for using these as a Go library.

The `StudioScraper` interface has four methods: `ID()`, `Patterns()`, `MatchesURL()`, and `ListScenes()`. All scrapers implement this directly — there's no base struct or embedding.

## Channel-Based Streaming

**Files:** `scraper/interface.go`, `cmd/scrape.go`

`ListScenes()` returns `<-chan SceneResult` immediately. A background goroutine paginates the site and sends results. Each result carries a `Kind` field (`ResultKind`) that determines which other fields are populated:

| Kind | Meaning |
|------|---------|
| `KindScene` | A scraped scene (`result.Scene`) — the normal case. Also carries `result.Err` when the scene was built without its detail page |
| `KindError` | A non-fatal error (`result.Err`) — logged, scraping continues |
| `KindTotal` | Progress hint (`result.Total`) sent once after the first page |
| `KindStoppedEarly` | Incremental mode hit a known ID — stop signal |

The consumer (`collectScenes()` in `cmd/scrape.go`) switches on `result.Kind` and drains until the channel closes. Prefer the constructor functions: `scraper.Scene(s)`, `scraper.SceneWithoutDetail(s, err)`, `scraper.Error(err)`, `scraper.Progress(n)`, `scraper.StoppedEarly()`. `SceneWithoutDetail` sends a scene saved from the listing alone, marked `DetailMissing`, with the error that cost its detail page; `collectScenes` counts that error like a `KindError` one and keeps the scene. `scraper.Paginate` callbacks ask for it through `PageResult.DetailErrors`.

**Critical invariant:** `out` is closed exactly once, and every send is wrapped in `select` with `case <-ctx.Done()` to prevent goroutine leaks on cancellation. Either launch with `go s.run(...)` and make `defer close(out)` the first line of `run`, or launch with `scraper.Go(ctx, out, fn)`, where the helper owns the close and `fn` must not close `out`. New scrapers should prefer `scraper.Go`: it also turns a panic into an error result (see [Surviving panics](library.md#surviving-panics)).

That invariant is enforced, not merely stated, by the checks below — worth knowing because
they fail in places you may not expect:

| Check | What it proves | Scope |
|-------|----------------|-------|
| `internal/scrapers/all/ctxsend_test.go` | every send of a `SceneResult` sits in a `select` with `ctx.Done()` | all send sites, statically |
| `internal/scrapers/all/cancel_test.go` | no scraper hangs when handed an already-dead context | every registered scraper |
| `scraper/paginate_test.go` | `Paginate`'s own sends unblock on cancellation *while a send is blocked* | every scraper built on `Paginate` |

The third matters because most scrapers delegate their whole paging walk to
`scraper.Paginate`, which owns the sends — so mid-flight cancellation is Paginate's
responsibility rather than each scraper's, and proving it once covers all of them.
`scraper.Crawl` owns its sends in the same way. Scrapers that page themselves
(cursor walks, older hand-rolled worker pools) own their sends and can
additionally use `testutil.AssertCancellable` for a runtime check.

`scraper.Crawl` is the `Paginate` counterpart for a listing whose cards each need a detail
page: it walks the listing, feeds the cards to a pool of detail workers, and owns the
sends, the pacing and the `StoppedEarly` signal. The scraper supplies only a page callback
and a detail callback. See [Listing walks with a detail pool](library.md#listing-walks-with-a-detail-pool-crawl).

A subtlety worth internalising if you write a cancellation test: **a buffered channel
makes the test vacuous.** Sends into a buffered channel never block, so the `select`
around them is never exercised, and deleting the `ctx.Done()` case leaves the test green.
Use an unbuffered channel and stop reading from it.

### Stopping early on known scenes

`ListOpts.KnownIDs` lets an incremental run stop once it reaches scenes the store
already holds. **The stop ends the walk at the end of the page, not at the first
stored scene** (`scraper.Paginate`): the page in hand is already paid for, and
listings routinely pin a featured scene at the top or bump a re-published one, so
stopping mid-page hid every new scene behind it. Known scenes are skipped, the
rest of the page is emitted, and `StoppedEarly` follows.

A scraper that skips scenes found in `KnownIDs` without using `Paginate` must send
`scraper.StoppedEarly()` itself, because the coverage checks in `fss scrape` read
that signal; `TestScrapersSkippingKnownIDsReportStoppedEarly` enforces it.
`KnownIDs` is keyed on the bare scene ID, so the cmd layer withholds it when a
studio's stored scenes span more than one `SiteID` (see
[usage.md](usage.md#default--incremental-no-flag)).

`ListOpts.KnownScenes`, keyed by `scraper.SceneKey` (site ID and scene ID), is
set on every incremental run, including for a multi-site studio where
`KnownIDs` is withheld. A scraper that knows each scene's `SiteID` asks
`opts.Known(siteID, id)`, which uses `KnownScenes` when set, so it keeps the
early stop on such a studio. `Paginate` and `Crawl` both ask it (`Paginate`
with each scene's own `SiteID`), and so does every hand-rolled walk: no
scraper indexes `KnownIDs` directly (`TestScrapersAskKnownNotKnownIDs`). A
hand-rolled walk skips a stored card, finishes the page it is on, then ends. The
`StoppedEarly` duty above applies to a scraper that skips through `Known` as
well. A scraper that must NOT stop early (a listing that is not newest-first)
clears both maps before calling `Paginate`
(`TestScrapersClearKnownScenesWithKnownIDs`).

## Store Abstraction

**Files:** `internal/store/interface.go`, `internal/store/flat.go`, `internal/store/sqlite.go`

The `Store` interface decouples scraping from persistence:

```go
type Store interface {
    Lock(key StudioKey) (io.Closer, error)
    LockContext(ctx context.Context, key StudioKey) (io.Closer, error)
    Load(key StudioKey) ([]models.Scene, error)
    Save(key StudioKey, scenes []models.Scene) error
    MarkDeleted(key StudioKey, siteID string, ids []string) error
    Export(format, path string, key StudioKey) error
    UpsertStudio(key StudioKey, studio models.Studio) error
    ListStudios() ([]models.Studio, error)
    Studio(key StudioKey) (*models.Studio, error)
    MarkInFlight(key StudioKey, at time.Time) (bool, error)
    ClearInFlight(key StudioKey) error
    InFlight(key StudioKey) (bool, error)
    InFlightStudios() ([]InFlightMark, error)
    RecordRun(key StudioKey, run RunRecord) error
    Runs() ([]RunRecord, error)
    AckRuns(key StudioKey, ack RunAck) error
    RunAcks() ([]RunAck, error)
    ListStudiosPage(q StudioQuery) ([]models.Studio, int, error)
    Forget(key StudioKey) error
}
```

`Studio` reads one studio row by its key (the primary key; always nil for the flat store), so `fss scrape` checks an existing name per target instead of listing every studio. The in-flight methods keep the mark that makes the next scrape of a cut-off studio walk its whole listing (see `docs/storage.md` § In-flight marks). `Forget` removes everything a studio has in the store, its `fss doctor --ack` acknowledgement and in-flight mark included (a missing `run_acks` or `scrapes_in_flight` table, acknowledgement or mark file is not created for it). The flat store removes the files before the run history. Outside the interface, `SQLite.ForgetRecorded` is `Forget` that writes the studio's `forgotten_studios` row in the same transaction, and `SQLite.Restore` runs one studio's restore in a single transaction (`RestoreTx` offers `Load`, `Save`, `UpsertStudio`, a runs merge and an acknowledgement, each on that transaction, through the same code the public methods use). See `docs/storage.md` § Removing studios and § Restore.

**Studios are addressed by `StudioKey`, not by URL string.** A key is the
canonical form of the studio URL (`output.CanonicalStudioURL`: https, lowercase
host, no default port, fragment or trailing slash), so `http://x.com`,
`https://x.com` and `https://x.com/` are one studio. The type has one unexported
field and is built only by `store.KeyFor(rawURL)`, so a method cannot be reached
with a non-canonical spelling; this used to be a `canonicalKey` call at the top
of every method, and missing one in `UpsertStudio` once orphaned a studios row.
`UpsertStudio` takes the key separately because `models.Studio.URL` is a public
string field; the key overwrites it. `TestStoreMethodsTakeStudioKey` fails if a
new method takes a string where a key belongs. Canonicalisation is idempotent,
so `KeyFor` of a URL read back from the store (`ListStudios`, a studio file's
`studioUrl`) is that URL. Only the key is canonical: scrapers still fetch the
URL the operator typed, and the site-vouched alias rewrite
(`scraper.PreferredStudioURL`) stays in the cmd layer.

Both implementations are held to one suite, `internal/store/contract_test.go`, so
behaviour is identical apart from cost. Scrapers never know which store is active.

`Save` also stamps each scene's `StudioURL` with the key's URL
(`withCanonicalStudioURL`), because the child tables key on the scene's own copy.

`Save` is **authoritative** in both stores: a scene whose `(id, site_id)` is absent
from the passed slice is hard-deleted (in SQLite with its join rows and
`price_history` rows; the flat store rewrites the whole file). The cmd layer
depends on it. `--full` passes only freshly scraped scenes and expects everything
else to disappear, while incremental and `--refresh` pass the merged
existing-plus-fresh set so nothing is dropped.

Soft-delete state is **not sticky across `Save`**: each scene's `DeletedAt` is
written verbatim, so a re-emitted scene with `DeletedAt == nil` revives a prior
soft-delete. That is the "site brought the scene back" path. A caller that wants
to keep a soft-delete must pass the existing scene with its `DeletedAt` intact,
which is what `scrapeRefresh` does.

`FirstSeenAt` is the single exception to verbatim writing — the store preserves
an existing value and stamps an absent one. See [metadata.md](metadata.md).

**The slug is capped at 250 bytes** (`output.maxSlugLen`) so `<slug>.json` and the
`.locks/<slug>.lock` file both stay within the 255-byte filename limit. Without the
cap a long studio URL produced a slug that could not be written at all, and the
scrape failed with `ENAMETOOLONG` on `Save` after running to completion. 250 is
deliberate: a 250-byte slug plus `.json` is exactly 255 and writes fine, so a
lower cap would rename working store files. Do not lower it, and do not change
`Slugify` otherwise: it names the files, so changing it breaks incremental
scrapes of every studio already stored.

**Flat store** (default): one JSON file per studio. The file _is_ the backing
store — `Load()` parses it, `Save()` re-marshals and atomically replaces it. Every
save rewrites the whole file. CSV is written alongside as an export.

**SQLite store** (`--db`): auto-migrates on open: numbered migrations (in
`internal/store/`, applied in order by `migrate` in `sqlite.go`) bring a database up to
`latestSchemaVersion`, which is recorded in the `schema_version` table. A database whose
version is newer than the binary is refused. Scenes, price history, studios and
external IDs live in relational tables; performers, tags and categories are
normalised into global lookup tables with junction tables carrying a `position` column. The legacy JSON columns in
`scenes` are kept but never read or written.

Two things make it more than a swap-in:

- **`Save` is diff-aware.** Each scene is fingerprinted into `content_hash`
  (everything except `scraped_at`/`first_seen_at`), and a scene whose stored
  fingerprint matches skips the row upsert, every relation sync and the
  price-history diff. When only `scraped_at` moved it issues one narrow `UPDATE`.
  Anything writing scene state outside `upsertScene` must clear `content_hash` —
  `MarkDeleted` does, or a soft-delete would never lift.
- **`Load` groups relations in SQL and orders them in Go.** Names come back as
  JSON arrays, one row per scene rather than one per name — a 59k-scene studio
  has 1.4M `scene_tags` rows and crossing `database/sql` that many times cost
  more than the query. `ORDER BY` is deliberately absent: it made SQLite build
  temp B-trees over every row in the studio.
- **The child tables carry covering indexes** leading with `studio_url`
  (migration 8). Their primary keys start with `scene_id`, so a studio filter
  cannot use them, and the trailing columns let the `GROUP BY` stream instead of
  sorting.
- **Large saves share a `saveSession`**, caching prepared statements and entity
  name→id lookups for the lifetime of one `Save`. It must be closed before
  `Commit`, because its statements are bound to the transaction.
  `syncRelationLegacy` is deliberately not converted to it: it is frozen for
  migration 1.

`Export()` regenerates JSON/CSV from the database; `fss import` goes the other
way. `SetMaxOpenConns(1)` because SQLite has no concurrent writers.

Measured trade-offs, and which store to use, are in [storage.md](storage.md).

**Process-level locking:** `Lock(key)` takes an exclusive lock on
`.locks/<slug>.lock` in the store's directory (the output folder, or the
database's folder) so two concurrent `fss scrape` runs of the same URL cannot
race on Load+Save: `flock(2)` on Unix, `LockFileEx` over the whole byte range
on Windows. SQLite's own locking does not replace it — `Load` and `Save` are
separate transactions with the scrape in between, so without the lock two
processes would both load, and the second `Save` would overwrite the first.
`Flat.Lock` is re-entrant within a process (`MarkDeleted` locks internally and
would otherwise self-deadlock). `LockContext(ctx, …)` is what `fss scrape`
uses: the wait polls a non-blocking attempt (`LOCK_NB` /
`LOCKFILE_FAIL_IMMEDIATELY`), so Ctrl+C ends it, and after about a second it
prints `waiting for lock on <studio> (held by another fss)`. `Flat` never holds
its internal mutex while waiting on another process, and closing a handle twice
releases once. The poll loop is shared (`internal/store/lockwait.go`); each OS
supplies only the try-lock and unlock calls. The lock dies with its process on
both. The import changelogs use the same lock.

**A studio's lock file exists only while the studio is locked.** Deleting a
lock file is only safe if every locker can tell it happened, so the protocol
has two halves (`lockStudioFile`, `releaseRemoving` per OS). On release, Unix
deletes the file *while still holding the lock*, then closes; Windows unlocks
and closes first, then deletes, and the delete fails harmlessly while another
fss has the file open (it is opened without `FILE_SHARE_DELETE`), leaving it
for that fss to delete. On acquiring, a locker checks that the file it locked
is still the one at the path (`os.SameFile`); a waiter that opened the file
before its holder deleted it has locked a file no longer in the folder, so it
lets go and starts again on the current one. Without that check a waiter and
a newcomer that created a fresh file would both hold "the" lock
(`TestStudioLockWaiterOnDeletedFileDoesNotJoinNewHolder`). A killed holder's
file is taken over and deleted by the next one. The `.locks` folder itself is
never removed. The fixed lock files (`fss-runs.jsonl.lock`,
`fss-in-flight.jsonl.lock`, `config.yaml.lock`, `<db>.migrate.lock`, the
changelogs) keep the older lock that leaves its file in place.

**SQLite concurrency:** the pragmas travel in the DSN (`busy_timeout=60000`,
`foreign_keys=1`, WAL, `synchronous=NORMAL`, `_txlock=immediate`) so every
pooled connection has them. `_txlock=immediate` matters as much as the timeout:
a deferred transaction that reads first and upgrades after another process
commits fails with `SQLITE_BUSY_SNAPSHOT`, which the busy handler never retries.
Two `fss` processes saving different studios into one database therefore queue
instead of failing and losing the scrape, as long as the holder commits within
60 seconds; a longer wait still fails with `database is locked`. Opening a
database also takes a `<db>.migrate.lock` sidecar lock, so two processes opening
a fresh database cannot both run the migrations. Migrations that need foreign keys off
toggle the pragma on the single pooled connection and now report a failure to
turn it back on. `Load` runs its queries inside one deferred read
transaction, so a concurrent `Save` cannot yield scenes from one state and
relations from another.

## Shared Scraper Packages

`*util` packages eliminate duplication for sites that share a platform. Key examples:

### ayloutil

**File:** `internal/scrapers/ayloutil/`

For Aylo/MindGeek sites (Babes, BangBros, Brazzers, Digital Playground, Mofos, PropertySex, Reality Kings, TransAngels, Twistys). Uses the `/api/2/releases` REST endpoint with `instance_token` cookie. Individual scrapers are thin wrappers supplying site config.

### gammautil

**File:** `internal/scrapers/gammautil/`

For Gamma Entertainment sites (Burning Angel, Evil Angel, Filthy Kings, Gangbang Creampie, Girlfriends Films, Gloryhole Secrets, Lethal Hardcore, Mommy Blows Best, Pure Taboo, Rocco Siffredi, Taboo Heat, Wicked). Uses Algolia search with a rotating API key scraped from the site HTML. Individual scrapers supply a `SiteConfig` and delegate to `gammautil.Scraper.Run()`.

### veutil

**File:** `internal/scrapers/veutil/`

For WordPress video-elements theme sites (BoyfriendSharing, BrattyFamily, GoStuckYourself, HugeCockBreak, LittleFromAsia, MommysBoy, MomXXX, MyBadMILFs, DaughterSwap, PervMom, SisLovesMe, YoungerLoverOfMine). Uses `/wp-json/` API with the `flavor` parameter. Individual scrapers register with site-specific config.

### wputil

**File:** `internal/scrapers/wputil/`

For WordPress-based sites (Anal Therapy, Family Therapy, Mom Comes First, Perfect Girlfriend, Tara Tainton). Provides XML sitemap parsing, OpenGraph/JSON-LD extraction, and a worker pool for parallel page fetching. Individual scrapers implement a `parsePage` callback.

### povrutil

**File:** `internal/scrapers/povrutil/`

For POVR/WankzVR VR platform sites (BrasilVR, MilfVR, TranzVR, WankzVR). Uses the POVR API for scene listing and metadata.

### sexmexutil

**File:** `internal/scrapers/sexmexutil/`

For SexMex Pro CMS sites (Exposed Latinas, SexMex, Trans Queens). Handles the `/es/`/`/en/` locale prefix and HTTP 500 responses with valid HTML (intentional — the CMS returns HTTP 500 with a valid page body on some endpoints).

### scoregrouputil

**File:** `internal/scrapers/scoregrouputil/`

For Score Group sites (50 Plus MILFs). HTML listing + detail page worker pool for dates/tags.

### railwayutil

**File:** `internal/scrapers/railwayutil/`

For Railway/Express/MongoDB platform sites (Smoking Erotica, Smoking Models, Spanking Glamour). Single JSON API call returns all videos in one response, no auth, no dates, performer extraction from title.

### uptimelyutil

**File:** `internal/scrapers/uptimelyutil/`

For Up-Timely CMS platform sites (DAS!, Idea Pocket, Madonna, MOODYZ, S1 NO.1 STYLE). HTML listing + detail page worker pool, Japanese metadata extraction, cross-page dedup.

## HTTP Layer

**File:** `internal/httpx/httpx.go`

All scrapers share a single HTTP transport (`MaxIdleConnsPerHost: 10`) for connection pooling across requests to the same host.

`httpx.Do()` wraps requests with:
- **Retry with backoff**: network errors, 429, 5xx are retried up to 3 times with `attempt * 2s` sleep, or longer when a 429 or 503 carries `Retry-After` (seconds or an HTTP date, capped at 5 minutes). Retry errors are joined with `errors.Join`, so the full attempt chronology is visible in the final message. A POST/PATCH is replayed only when nothing reached the server (dial failure, 429) unless the call sets `Request.Idempotent` — the read-only listing POSTs scrapers make all do. A retry after a written request could apply a mutation twice. Failures no retry can fix (an unverifiable certificate, a redirect loop, an unsupported scheme) fail on the first attempt
- **Fail-fast**: non-retryable 4xx errors return immediately as `*StatusError`
- **Query strings stay out of logs**: a `*url.Error` from the transport quotes the full URL, so `Do` rewrites it through `redactURL` before logging or joining it into the returned error (signed CDN URLs carry credentials in the query)
- **`DoJSON` and 204**: an empty `204 No Content` is a successful answer and leaves the target untouched; an empty `200` is still a malformed body and is retried
- **Proxies**: the shared and legacy-TLS transports honour `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY`. The browser-TLS transport (`NewBrowserTLSClient`) does not: its dialer performs the uTLS handshake itself, so proxying would need a CONNECT tunnel set up before the handshake, which is not implemented. Those sites connect directly even when a proxy variable is set
- **`NewRetryClient(0)`** means no per-attempt timeout, like `NewClient(0)`
- **Centralized UA strings**: `UserAgentFirefox` and `UserAgentChrome` constants, versioned in one place. Overridable via `user_agent` config field (`"firefox"`, `"chrome"`, or a custom string); applied at startup by `httpx.SetDefaultUA()`

`httpx.NewClient(timeout)` creates a client using the shared transport.

**Redirects.** `redirectguard.go` wraps the shared, legacy-TLS and browser-TLS transports. A redirect
that a public address sent goes through a second connection pool, whose dialer refuses non-public
addresses with `netguard.ErrBlocked`; every other request uses the ordinary pool. The address
rules are in `internal/netguard`, shared with `internal/mediafetch`. A scraper that follows redirects
by hand must pass the response on as `Request.RedirectedFrom`, or the guard takes the next hop for a
URL the user named. `AllowPrivateRedirects(ctx)` switches it off for one request. Tests against
`httptest` servers need nothing: loopback to loopback is allowed. See [SECURITY.md](../SECURITY.md#redirects-while-scraping).

### Choosing a client and headers

- **`DoJSON` retries a body that is not JSON at all**, on the same attempt budget
  and backoff ladder as `Do`. That case is a transport failure wearing a parse
  error's clothes: an edge or WAF answering a JSON endpoint with an HTML error
  page under HTTP 200. It is expensive because `Paginate` aborts the whole walk on
  any fetch error, so one blip on page 18 of 22 costs the tail of the catalogue
  (seen on MyDirtyHobby). Well-formed JSON that does not fit the target is the
  server's real answer and is **not** retried. The exhausted error is a
  `*httpx.MalformedJSONError`, which classifies itself as `FailureParse` and quotes
  the first 80 bytes of what arrived, the only record of it once the response is
  gone.
- **`BrowserHeaders` describes a page navigation; use `XHRHeaders` for API calls.**
  `httpx.BrowserHeaders()` sends `Sec-Fetch-Dest: document`,
  `Sec-Fetch-Mode: navigate` and `Sec-Fetch-User: ?1`. On a POST of
  `application/json` that is a combination no browser produces, and a WAF that
  reads it can tell (MyDirtyHobby challenges such a request from the 18th on). Use
  `httpx.XHRHeaders(ua, origin)` for endpoints a page calls with `fetch()`. Some
  existing scrapers still send `BrowserHeaders` on a request with a `Body`, several
  of them genuine form posts; convert one when it shows the symptom, not as a
  sweep.
- **`DoWithStatus`** is for the rare site whose CMS returns a meaningful body on a
  non-2xx status (SexMex answers HTTP 500 with valid HTML on model pages). Same
  transport, network-error retry and level-2 debug logging, but any HTTP status is
  passed through unclassified, and 429/5xx are not retried, because the caller
  asked for the raw response.
- **`NewLegacyTLSClient`** is for a host whose TLS stack Go's default cipher list
  cannot negotiate at all. Zishy offers only DHE, which `crypto/tls` does not
  implement, plus static-RSA key exchange, which Go no longer offers by default.
  It is a separate connection pool naming the RSA suites explicitly. It still
  verifies certificates: it widens key exchange, it does not disable checks. Reach
  for it only after a scraper has been shown to fail with `tls: handshake failure`.
- **`NewBrowserTLSClient`** (`internal/httpx/browsertls.go`) is the mirror case, a
  host that rejects Go's *own* fingerprint. It dials with `utls`, presenting a
  Chrome ClientHello over HTTP/2.

**Diagnosing a fingerprint block.** NaughtyAmerica's AWS load balancer classified
on the TLS ClientHello (JA3/JA4) before reading a header: every Go request got an
identical bare 403, including one to the homepage, with full browser headers, over
HTTP/1.1 or HTTP/2, from any address, while a browser on the same machine loaded
the site. Headers, cookies, delays and retries were all irrelevant, so diagnose by
fingerprint, not by traffic shape: if `curl` and Go both 403 the homepage but a
browser does not, it is the hello. Pornhub is the narrower case: it rejects only
Go's hello, so `curl` gets a 200 while Go gets a 403 dressed as a "Down for
Maintenance" page. A Go-only 403 that `curl` does not reproduce has the same
diagnosis. As of 2026-10-01 NaughtyAmerica no longer rejects Go's hello (the plain
client passed all three of its live tests) and stays on the browser client as a
precaution; Pornhub is the one site that still requires it. When re-testing a block
like this, send the scraper's real headers: a bare `client.Get()` goes out as
`Go-http-client/2.0`, which NaughtyAmerica 403s whatever the hello.

This is not a way around a login, paywall or rate limit. It makes an anonymous
request for public pages look like the browser the site already serves, and
certificates are verified exactly as elsewhere. The maintenance cost is
fingerprint drift: `HelloChrome_Auto` tracks the newest profile the pinned `utls`
carries, so **if a site that worked starts returning 403 again, bump `utls` before
suspecting the scraper.**

The transport is HTTP/2-only on purpose. A browser hello advertises h2, so an
HTTP/1.1 fallback could never be selected, and silently falling back would restore
Go's fingerprint and defeat the point; the dialer refuses a server that does not
negotiate h2. It is the stdlib `http.Transport` in unencrypted-HTTP/2
(prior-knowledge) mode whose `DialContext` performs the uTLS handshake, with a
`browserScheme` wrapper that rewrites `https://` to `http://` for the transport and
restores the caller's request on the response. The indirection exists because
`net/http` negotiates HTTP/2 only over its own `*tls.Conn`: handed a uTLS
connection through `DialTLSContext`, it speaks HTTP/1.1 into an h2 session
(`malformed HTTP response`). It replaced `x/net/http2.Transport`, which x/net 0.59
deprecated, so FSS no longer depends on `x/net`. Two consequences: requests carry
`:scheme: http` over the TLS connection (NaughtyAmerica, Pornhub, Google and httpbin
all accept it), and `resp.TLS` is nil. Do not "simplify" it back to
`DialTLSContext`.

- **Record and replay**: the shared, legacy-TLS and browser-TLS transports each sit under a small `funnel` (`internal/httpx/funnel.go`) that costs one atomic load per request when nothing is enabled. With `FSS_RECORD_DIR` set, every exchange that crosses it (`Do`, `DoJSON`, `DoWithStatus` and clients from `NewClient`, `NewRetryClient`, `NewGraphQLRetryClient`, `NewLegacyTLSClient`, `NewBrowserTLSClient`) is written as one `.exchange` file: method, URL, request headers worth reviewing, request body (or its hash above 4 KiB), status, response headers and the raw response body. Credentials are scrubbed on the way to disk (cookies, `Authorization`, API-key and token headers, `Set-Cookie`, signed or secret query parameters, and the same names inside JSON and form request bodies), and the caller sees the response unchanged. In tests, `httpx.ReplayFixtures(t, dir)` routes every httpx client through a `ReplayTransport` that answers by method, URL and body hash with no network, fails the test naming any unmatched request, and reports recordings never asked for (`AssertAllUsed`). Replay answers by the original URL, so a scraper that follows absolute `<loc>` URLs needs no host rewriting. See `CONTRIBUTING.md` for the workflow.

## Config System

**File:** `internal/config/config.go`

YAML config at the XDG path (`~/.config/fss/config.yaml` on Linux). Loaded once at startup in `rootCmd.PersistentPreRunE`.

Resolution order: CLI flags > config file > hardcoded defaults.

Loading checks the file, but there is no dynamic reload. Unknown keys produce a warning
(a typo such as `dealy:` would otherwise be silently ignored), and `Config.Validate` rejects
negative `workers`, `delay` and `site_delays` values, a newline in a `site_cookies` value
and an unknown `output` format. Scraper IDs named in `site_delays`, `site_cookies` and
`site_languages` are checked against the registry when `scrape` starts. The Stash API key can also come from `FSS_STASH_API_KEY` env var (checked at flag parse time in `cmd/stash.go`).

The stashbox scraper (`internal/scrapers/stashbox`) is the one scraper that reads
config outside the cmd layer: it calls `config.Load()` lazily, once (`sync.Once`),
for its per-instance `stashbox:` entries.

## Command Cores

Every command is split in three (`cmd/core.go` and each command's own file):
`xxxOptsFrom(cmd)` copies flags into an options struct, `xxxCore(ctx, c *config.Config,
opts)` does the work and returns the `--format json` result struct, and `runXxx`
only renders. Cores never read the global `cfg`, never write stdout and never read
stdin, so the MCP server (`fss mcp`) can call them with stdout and stdin as its
protocol channel. Flags whose absence differs from their zero value (`db`, `delay`,
`content-language`, `resolution-tags`, the overrides) are pointers in the options.

`scrapeCore` reports each finished target through `emit`; with `machine` set it
never prompts and writes prose only to `stderr`. Two scrapes may run at once safely
(each opens its own store, and the studio lock serialises the same studio), but
pacing is per scrape, so a server must run one scrape at a time.

`cmd/mcp_jobs.go` holds the MCP server's background jobs and knows nothing about
scraping. A kind of job brings a `jobDetail`, which adds its result to `jobStatus`
under a field named after the kind, and the function that does the work: scraping
(`cmd/mcp_scrape_job.go`), previewing and scraping a marketplace
(`cmd/mcp_marketplace.go`), and the tools that change things (below). The registry also
has the `previewStore`. A marketplace run from MCP is `scrapeCore` with `scrapeOpts.saved`,
the creators its preview found due, in place of a listing; everything after the listing is
the same code. Work that writes goes through the
registry's `writeGate`, jobs and ordinary calls alike. `serveMCP` (`cmd/mcp_serve.go`)
ends the jobs when the client closes stdin or a signal arrives, and gives them a
bounded time to save. A panic is caught only on the job's own goroutine, so a scraper
starts its goroutines with `scraper.Go`.

The MCP tools that return a large list cut it to a page themselves, in
`cmd/mcp_preview.go`, so the commands still print the whole result.
`cmd/golden_test.go` pins every command's text and JSON output, so a refactor that
changes a golden is a behaviour change. Any test that drives `rootCmd` loads config
like a real run, so `cmd/main_test.go` points XDG at a temp directory; without that a
test once wrote into the operator's real database. `fss scenes` is the read side:
it filters, sorts and pages stored scenes from either store.

The two reverts have cores as well (`stashRevertCore`, `coveRevertCore`). They return a
`revertResultJSON` that the commands do not print yet, also when a run is cut off.

### MCP tools that change things

**Files:** `cmd/mcp_change.go`, `cmd/mcp_apply.go`, `cmd/mcp_revert.go`, `cmd/mcp_forget.go`,
`cmd/mcp_previews.go`, `cmd/revert_plan.go`

`registerChangeTools` adds them when their group is in `mcp.allow`, and replaces the three previews
with versions that keep a plan. `jobSchema` leaves out of the job tools what the server does not have. Without a group nothing is replaced;
`TestMCPToolsWithoutAGroupStayAsTheyWere` pins the whole tool list. A tool that only reads must call `refuseUpgrade` before it opens a database;
`TestMCPReadToolsDoNotUpgrade` calls each of them. A preview that loads the whole store belongs in
`heavyPreviews` (`cmd/mcp_turns.go`). The rules for a new one:

- **It acts on a kept preview.** The preview puts a plan and its full result into the
  `previewStore`. The acting tool takes `changeInput` and nothing else, and `actOn` checks it, claims
  the preview and starts the job. Claiming comes before the job, so two calls cannot share a preview.
  `errNothingDone` gives it back.
- **The core compares again.** An import and an identify run use the saved-plan code. A revert has
  `revertPlan`: the changelog entries and the whole scene as the dry run saw them, and the entities it
  would delete. A forget has `forgetPlan`: the fingerprint of each studio, checked again under the
  studio lock. What differs gets the status `changed`. These two exist only as values.
- **It reports while it runs.** The cores call `onScene` or `onFile` after each entry, and `changeJob`
  collects them, so a stopped job still says what it did.

### What passes between the MCP server and its client

**Files:** `cmd/mcp_hide.go`, `cmd/mcp_hide_rules.go`, `cmd/mcp_words.go`

Every call, result, error and progress notification passes `mcpGate`, a middleware of the server, so no
handler has to think of it. It does two things:

- **Argument names.** Cores report errors in the words of the command line. `mcpWords` replaces the
  flags in a message by the arguments of the called tool. It leaves quoted text, addresses, commands
  to type, configured paths and the client's own arguments alone. A message in which more than the
  flag has to change goes into `mcpPhrases`.
- **Hidden names** (`mcp.hide_names`). `mcpHide` has the decisions for each tool: which arguments may be
  used, which fields may leave, and which of them only with a known text. `mcpTexts` lists these
  texts. What is not listed stays inside. That includes a new tool, field, argument and message.

When you add a tool or a field, `TestMCPHideDecisions` fails until `mcpHide` has a decision about it.
The question is always: does this tell a stranger what is in the person's library? Without a
rule in `mcpTexts`, a new error message is replaced by a general one in this mode, so add a rule when
the message helps and holds no name. After ` => ` a rule says what leaves instead.

## Import Changelog

**File:** `cmd/changelog_journal.go`

`changelogWriter` appends to a journal of JSON lines: `intend` before a scene is changed, then
`settle` with what landed, or nothing, or `leave` if the outcome is unknown. The last line of a key
holds. `flush` moves settled entries into the changelog (`foldJournal`). Rules:

- **No change without a line on disk.** An error of `intend` stops the run before the scene.
- **Only settled entries are moved.** An open one may belong to an import that still runs in another
  process. `markReverted` moves the one it stamps.
- **The changelog is written before the journal is removed,** and an entry already in it (same scene,
  same time) is not added again. Readers read the journal first, for the same reason.

## Saved Plans

**Files:** `cmd/plan.go`, `cmd/import_plan.go`, `cmd/identify_plan.go`

`--save-plan` and `--apply-plan` are a thin layer around the cores. `importCore` and
`identifyCore` read or write the file. Below them, `runImportCore` and `runIdentifyCore` know
plans only as values: `makePlan` puts one into the result of a dry run (`madePlan`), and
`planned` with `only` applies one. A caller without files, such as the MCP server, sets
those options, and turns a plan into bytes and back with `encodePlan` and `parsePlan`.

There is one path that writes. An import from a plan compares each entry with a fresh read
of the scene (`planApplier`), turns what is left into a `MergedScene`, and hands it to
`importRun.push` as a direct import does. `identify` runs `identify.RunContext` with a
`Lookup` that answers from the plan.

- **Nothing in a plan is trusted.** `checkPlan` runs before anything else, for plans given
  as values too. IDs must be numbers, paths must stay below the directory, also through links,
  and unknown fields are refused. Any change to the layout therefore needs a new
  `planFormatVersion`. A plan cannot grant `--cover-allow-private`, and the changelog
  folder it names must be the configured one or an existing local one.
- **A value that is already the planned one is no change.** So a run that was cut off can be
  repeated. A value that is neither the old nor the planned one skips the whole entry.
- **New flags are refused beside `--apply-plan`** unless `planOptsFrom` is told otherwise.
- **Two plans may be applied at once** in one process. `changelogMu` and a file lock guard
  the changelog. Nothing guards a scene or a directory, though: between the comparison and the
  write, another run could change the same scene. Two runs that touch the same scenes, or
  the same video directory, must be serialised by the caller.

## Torrent Metadata

**Files:** `internal/torrent/`, `internal/torrentmeta/`, `internal/names/`, `internal/torrentscene/`, `cmd/torrents.go`, `cmd/identify_torrents.go`, `cmd/stash_import_torrents.go`, `cmd/known_performers.go`, `cmd/saved_torrents.go`, `internal/store/torrents.go`

`--torrents` describes videos from `.torrent` files, for `fss identify` and for both
server imports. For what it does, see [identify.md](identify.md#torrents) and
[stash.md](stash.md#importing-from-torrents). The work is split so that only one package
reads files and only one decides:

| Package | Job |
|---------|-----|
| `internal/torrent` | Parses torrents and finds the ones that hold a video, by name and size or by one piece hash |
| `internal/torrentmeta` | Turns a torrent's text, or a file name, into scene fields. No I/O |
| `internal/names` | Finds known performer names in text. Knows nothing about torrents |
| `internal/torrentscene` | Joins the three: picks the torrent, applies the pack rules, and gives a scene or a reason why there is none |
| `internal/videoext` | The one list of video file extensions, shared with `identify` |
| `internal/videoprobe` | Asks `ffprobe` for a video's length, shared with `identify` |

`cmd` adapts the resolver to the public `identify.Lookup` interface, so `identify`
does not import any of the torrent packages. The server imports call the resolver
themselves and keep only the fields that are empty on the server.

With a source of stored scenes, `Resolver.Join` finds the one that belongs to a video,
drops those that contradict the video or the torrent,
merges its sites with `match.MergeScenes`, and only then lets the torrent fill the empty
fields. Torrent data never goes through `MergeScenes`, which would prefer a longer
description or an earlier date.

`knownPerformers` holds a server's performers. Its `settle` decides which names are
written, for the imports and for `fss identify --performers-from` alike, so both give
a video the same performers.

`fss import --torrents` keeps the torrents themselves in the database (see
[storage.md](storage.md#data-from-torrents)), not the fields read from them: which names
a title holds depends on the performers a server knows. `torrentscene.Keep` reduces a
torrent to the names and sizes of its videos and its text, which `torrentmeta.Clean` rid
of links, keys and markup. `FromTorrent` works on the cleaned text for files too, so both
give the same. `NewWithStored` puts files and stored torrents into one `torrent.Set`, and
no later step asks where a torrent came from, except for the piece check, which a stored
torrent cannot do. `TestSplitAnswersLikeAllFiles` compares every split between files and
database with all as files, and lists the differences that this check allows.

Copies of one torrent count once. A copy is known by `Torrent.ID`, a hash of names, sizes
and piece hashes, because the infohash must not be stored. The contents must be part of
it: otherwise the pieces of one torrent could confirm the text of another.
`torrentscene.setCopies` combines the texts of copies. It keeps every copy that adds a
field, so that the result does not depend on the order of the imports.
`internal/store` keeps one opaque JSON value per torrent; `torrentscene.Encode` and
`Decode` define it.

`store.TorrentKey` is a key without a `studios` row, and `ListStudios`, `SceneCounts` and
`LiveSceneRefs` leave it out. New code that lists studios or scenes in SQL must do the
same; otherwise the key could be scraped, exported or counted as a shop.

A plain `fss identify --db` goes by the stored scenes, as it did before torrent data
existed. `Resolver.Complete` therefore keeps the match by file name whatever a torrent
says, and lets the torrent fill gaps only if `Join` would have chosen the same scenes. A
server import needs `--db-torrents`, because a plain `--db` import replaces fields, and
torrent data may only fill them.

Torrents are untrusted input, and they hold the user's tracker token. Three rules
follow:

- The parser keeps neither the tracker addresses nor the comment. It only checks
  whether the cover link is on the same site or holds the infohash, and drops the link
  if so. No exported
  value holds the infohash. Parse errors are fixed texts that never quote the file.
- File size and nesting depth are capped, and a declared length is checked against
  the bytes that are left. A bad torrent is reported and the run goes on.
- A file name from a torrent is only compared, never used to build a path.

`TestIdentifyTorrentsLeakNothing`, `TestImportTorrentsLeakNothing` and
`TestStoredTorrentsLeakNothing` put markers in the
private parts of a torrent and check every kind of output, every request to a
server and the raw database files for them. The parser and the text rules have fuzz targets
that run in CI.

## Operator-Supplied URLs

Every `MatchesURL` regex is anchored on `^https?://`, so a pasted bare host
(`21sextury.com`, `www.21sextury.com/`) would match nothing and report as
unsupported. `cmd.normalizeInputURL` prefixes `https://` when the input names no
scheme; `check`, `detect` and `scrape` all call it on the raw argument before
`scraper.ForURL`, and any new command that takes a site URL must do the same. A URL
that already names a scheme passes through untouched, because http-only sites must
stay addressable: https is only guessed for input that expressed no preference. In
`scrape` the normalised URL is also what gets fetched and what keys the store, so it
is normalised once, at the top of `runScrape`. The normalisation belongs in the cmd
layer, not in scrapers.

## Stash Integration

**Files:** `cmd/stash.go`, `match/match.go`, `match/merge.go`

Three-layer design:

1. **Client**: [stash-go](https://github.com/Anastylosis/stash-go), the shared GraphQL client, with `FindScenes`, `UpdateScene`, `EnsureTag`, `EnsurePerformer`, `EnsureStudio`. `cmd/stash.go`'s `newStashClient` supplies fss's pooled, retrying HTTP client (`httpx.NewGraphQLRetryClient`, 120s per attempt) so Stash queries retry like every other request fss makes; a request whose body contains `mutation` is never replayed after it was written, since a create whose response was lost would otherwise apply twice. `stash import --apply` resolves each tag/performer/studio name once per run (`entityLookup`), and deletes entities it created for a scene whose update then fails. Cover images are fss's own: `internal/mediafetch` validates and encodes them, the client just carries the data URI.

2. **Matcher** (`match.go`): builds a `SceneIndex` from previously-scraped scenes — loaded from JSON files *or* the SQLite store via the shared `loadFSSScenes` in `cmd/scenesource.go` — indexed by normalized title. Matches Stash filenames against the index with two passes (primary + sanitized/noise-stripped). Returns confidence levels: Exact, Substring, Ambiguous, None. Duration filtering rejects false positives.

3. **Merger** (`merge.go`): when a title appears in more than one source (cross-site), combines metadata: union of URLs/performers/tags, earliest date, longest description, highest resolution. Names are deduplicated by canonical key (`NormalizeName`: case-folded, whitespace-collapsed) while keeping the first contributing site's spelling, and per-field provenance is recorded in `MergedScene.Sources`.

The import command (`cmd/stash_import.go`) orchestrates: load index → query Stash → match → merge → dry-run or apply.
