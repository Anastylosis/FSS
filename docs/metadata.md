# Metadata model & storage

How FSS represents scene metadata, what it guarantees across re-scrapes, and how
the two stores relate.

## The model at a glance

One studio URL is one `StudioFile`, holding a list of `Scene`s. Both are Go types
in the [`models`](../models/scene.go) package, and their JSON form is the file the
flat store writes:

```json
{
  "schemaVersion": 1,
  "studioUrl": "https://example.com/studio",
  "scrapedAt": "2026-02-01T12:00:00Z",
  "sceneCount": 1,
  "scenes": [
    {
      "id": "1001",
      "siteId": "example",
      "studioUrl": "https://example.com/studio",
      "externalIds": { "stashdb": "0ec8a4bd-0000-4000-8000-000000000000" },
      "title": "A Scandal in Bohemia",
      "url": "https://example.com/scenes/1001",
      "date": "2025-03-10T00:00:00Z",
      "performers": ["Irene Adler"],
      "duration": 1800,
      "firstSeenAt": "2026-01-01T12:00:00Z",
      "scrapedAt": "2026-02-01T12:00:00Z"
    }
  ]
}
```

This scene was first stored on 1 January and fetched again on 1 February.

**`StudioFile` fields**

| Field | Meaning |
|---|---|
| `schemaVersion` | layout version of the file; see [Schema versioning](#schema-versioning) |
| `studioUrl` | the studio the file belongs to |
| `scrapedAt` | when a scrape last wrote the file |
| `sceneCount` | number of entries in `scenes` |
| `scenes` | every known scene, including those marked deleted |

**`Scene` fields**

| Group | Fields |
|---|---|
| Identity | `id`, `siteId`, `studioUrl`, `externalIds` |
| Core | `title`, `url`, `date`, `description` |
| Media | `thumbnail`, `preview` |
| People and production | `performers`, `director`, `studio` |
| Classification | `tags`, `categories`, `series`, `seriesPart` |
| Technical | `duration` (seconds), `resolution`, `width`, `height`, `format` |
| Engagement | `views`, `likes`, `comments` |
| Pricing | `priceHistory`, `lowestPrice`, `lowestPriceDate` |
| Lifetime | `firstSeenAt`, `scrapedAt`, `deletedAt`, `detailMissing` |

**Guarantees**

- `id`, `siteId`, `title`, `url` and `scrapedAt` are always filled. Any other
  field may be missing, which means unknown.
- `id` is unique only together with `siteId`, within one studio.
- `firstSeenAt` is set once by the store and never changes.
- A file whose `schemaVersion` is newer than the build understands is refused,
  not guessed at.

**What a re-scrape does to a stored scene**

| Field | Rule |
|---|---|
| `firstSeenAt` | the stored value is kept |
| `scrapedAt` | the new value replaces it |
| `externalIds` | the two maps are combined; for the same database, the new ID wins |
| `priceHistory` | a new entry is added only when the price terms changed |
| `deletedAt` | cleared when the site lists the scene again; set by `--refresh` when it no longer does |
| most other fields | a new non-empty value wins; an empty one keeps the stored value |

`--no-preserve` turns off the last rule and the combining of `externalIds`. The
details, and the exceptions for scenes saved without their own page, are in
[Scene lifetime fields](#scene-lifetime-fields),
[Price history](#price-history) and
[Re-scrapes never blank a field](#re-scrapes-never-blank-a-field).

## Stores

| | Flat (default) | SQLite (`--db`) |
|---|---|---|
| Layout | one `<slug>.json` per studio | one database, all studios |
| Read cost | full parse of the whole file | indexed query per studio |
| Write cost | full rewrite of the whole file | upsert of changed scenes only |
| Queryable across studios | no | yes |

Both implement `store.Store` and are covered by the same contract tests
(`internal/store/contract_test.go`), so behaviour is identical apart from cost.

**`Save` is authoritative over the full scene set** in both stores, but only
SQLite is incremental about honouring that: it fingerprints each scene into
`content_hash` and rewrites only what changed. The flat store re-marshals the
whole JSON file every time.

On a 59k-scene studio that makes SQLite's `Save` ~2.5× faster than flat's and
its peak memory a third lower, at the cost of 2.4× the disk. See
[storage.md](storage.md) for the full measurements.

**Invariant:** anything writing scene state outside `upsertScene` must clear
`content_hash`, or `Save` will skip the row as unchanged. `MarkDeleted` does.

### Moving between them

The SQLite schema is a strict superset of the JSON layout, so the conversion is
just a loop over studio files:

```bash
fss import --db ./out/                     # JSON files → database
fss export --db --out-dir ./out -o json    # database → JSON files
```

A round trip is lossless except for sub-second timestamp precision, which SQLite
has never stored. `import` merges by default and takes `--replace` to make the
file authoritative; see [usage.md](usage.md).

Metadata that `fss import --torrents` stored is not exported. Its scenes have no
`url`, and what is uncertain about them is kept beside them; see
[storage.md](storage.md#data-from-torrents).

Studio rows (`name`, `added_at`) are not in the JSON, so `import` derives them:
site ID and name from the scenes, `added_at` from the earliest `firstSeenAt`.

## Schema versioning

`models.StoreSchemaVersion` is stamped into every `StudioFile` as
`"schemaVersion"`. It exists so a reader can *refuse* a file it does not
understand: `Save` is authoritative and rewrites the whole file, so parsing a
newer layout on a guess would silently drop whatever that layout added.

- Bump it only when a change alters how an **existing** file must be interpreted.
- Do **not** bump for additive optional fields — old readers ignore them, new
  readers see zero values.
- Version `0` means "written before versioning existed". Those files load
  normally and are stamped on the next save.
- A version **greater** than this build's is a hard error naming the file.

SQLite has the equivalent: a `schema_version` table plus numbered migrations in
`internal/store/sqlite.go`, applied when the database is opened. A database whose
version is newer than the build knows is refused at open with an error telling
you to upgrade fss; nothing is read or written. This check exists from fss
1.35.0; an older build opens a newer database and writes to it.

## JSON Schema

[`docs/schema/studio-file.schema.json`](schema/studio-file.schema.json) is a
JSON Schema (draft 2020-12) for the per-studio JSON file, intended for tools and
LLM agents that read FSS output. `required` lists the keys always written, but
only `id`, `siteId`, `title`, `url` and `scrapedAt` are guaranteed non-empty;
other keys are omitted when empty, so absence means unknown. A test in
`models` fails if the schema drifts from the Go structs.

## Scene lifetime fields

| Field | Meaning | Written by |
|---|---|---|
| `firstSeenAt` | when the scene first entered the store | the store, once |
| `scrapedAt` | when the scene was last fetched | the scraper, every run |
| `deletedAt` | soft-delete marker set by `--refresh` | the cmd layer |
| `detailMissing` | the scene was saved from the listing alone, because its own page could not be fetched | the scraper, through `scraper.SceneWithoutDetail`; cleared by the cmd layer |

`Save` writes every field verbatim **except `firstSeenAt`**, which is sticky: an
existing value is never overwritten, and a scene arriving without one is stamped
from its `scrapedAt`. Scrapers do not set it; both stores enforce it, so any
caller of `Save` gets the same behaviour.

It is not recoverable after the fact, which is why it is stamped at write time
rather than derived later. Scenes stored before the field existed were
backfilled from `scraped_at` (SQLite migration 4) or are backfilled on their
next save (flat store). That is an upper bound on the true first sighting, not
a measurement.

`firstSeenAt` is also a CSV column, placed before `scrapedAt`.

`deletedAt` is not sticky. `Save` writes it verbatim, so a scene re-emitted with no
`deletedAt` is revived, which is how a scene the site brings back returns. A caller
that wants to keep a soft-delete passes the stored scene with its `deletedAt`
intact; `--refresh` does.

`detailMissing` is true, and present in the file, only while the stored record
lacks what the scene's own page would have given it. A scraper sets it only
through `scraper.SceneWithoutDetail(scene, err)`, which also carries the error
that cost the detail; the run reports that error like any other fetch error,
so the run is incomplete (status `partial`). How it changes on later runs:

| Fresh scene | Stored scene | Result |
|---|---|---|
| complete | any | the fresh scene, unmarked: the mark is cleared |
| without detail | complete (live or soft-deleted) | not marked. Every field the card left empty comes from the stored record, even under `--no-preserve`, so a missing detail page never blanks stored detail; the card's non-empty values (title, date, thumbnail) win |
| without detail | without detail | stays marked; `--no-preserve` is honoured |
| without detail | none | stored marked |

So a scene can only be marked from its first sighting on, and `firstSeenAt`
dates the mark. Incremental scrapes leave a marked scene out of the known IDs
for 30 days after its `firstSeenAt`, so the scraper sends it, and fetches its
page, again; see [usage.md](usage.md#resume-and-update-behaviour) for what that
reaches and what it does not.

## Price history

`Scene.AddPrice()` records a snapshot and updates `LowestPrice`/`LowestPriceDate`.
`carryOverPriceHistory()` in `cmd/scrape.go` merges history across scrapes by
replaying the whole existing history through `AddPrice`. Because of that replay,
`AddPrice` **drops a snapshot whose terms match the previous one**: price history is
a log of changes, and appending unconditionally grew the stored history without
bound on a repeating cron `--refresh`. Only consecutive repeats collapse, so a price
that changes and returns is still recorded.

A zero effective price counts toward `LowestPrice` only when it is real (`IsFree`,
or `IsOnSale` with `DiscountPercent == 100`); otherwise it means "amount unknown"
and is logged without affecting the lowest. Scrapers for sites that expose no
pricing must not call `AddPrice` at all, since a zero-value snapshot records
nothing.

## Re-scrapes never blank a field

`Save` is authoritative: it writes what it is given and hard-deletes the rest.
That made a parser regression destructive — a site redesign that left the
scraper returning correct IDs but empty tags, performers and descriptions would
replace good stored metadata with nothing on the next `--refresh`.

So a freshly-scraped scene that matches a stored one now inherits every field it
left empty (`preserveEnrichment` in `cmd/scrape.go`). Price history was already
protected this way; the rest of the record now is too. `externalIds` are unioned
rather than replaced, since different sources learn a scene at different times.

Two things this deliberately does *not* do:

- **Detect partial loss.** A scrape returning 2 of 3 tags wins outright. Only
  wholly-empty fields fall back.
- **Catch wrong values.** A parser that returns the *wrong* non-empty value
  passes straight through. That case is the field-churn guard's: a run in
  which more than half of the re-collected scenes changed their title or
  performers prompts before an authoritative save (date changes are reported
  only). See
  [usage.md](usage.md#field-churn-and-all-new-scrapes).
- **Allow genuine removals.** A field the site really emptied stays populated.
  That is the accepted cost; losing a catalogue to a parser bug is worse.

`fss scrape --no-preserve` restores the old behaviour for a real rebuild.

`--performer`/`--studio` are unaffected by any of this. They replace those
fields on every scene a run scrapes *before* the fresh scene reaches
`preserveEnrichment`, and what they write is non-empty, so there is nothing for
the fallback to restore — the operator's value wins over both the site's and the
stored one. See [usage.md](usage.md#relabelling-a-scrape---performer----studio).

## Cross-site identity

`(id, siteId)` is site-local: the same scene scraped from two sites has two
unrelated keys, so matching them falls back to normalising titles. `externalIds`
carries the IDs that *are* shared — a map from metadata database to this scene's
ID in it:

```json
"externalIds": { "stashdb": "0ec8a4bd-…", "tpdb": "…" }
```

Well-known keys are `models.ExternalStashDB`, `ExternalTPDB`, `ExternalIAFD`,
`ExternalIndexxx`. A stashbox instance uses its own site ID, so a second
configured instance (`pmvstash`) contributes its own key.

The stashbox scraper populates its instance's key from the scene UUID it already
returns. Other scrapers should set a key only when the site genuinely publishes
one — a guess is worse than an absent entry.

SQLite stores these in `scene_external_ids`, indexed on `(source, external_id)`
so "which stored scenes are this StashDB UUID" is answerable across every site
and studio.

## Name normalisation in cross-site merges

`Performers`, `Tags` and `Categories` are plain `[]string`, so the display name
*is* the join key everywhere downstream — `fss stash import` looks entities up in
Stash by exact name.

`match.MergeScenes` deduplicates on a canonical key (`NormalizeName`:
case-folded, whitespace-collapsed) while storing the first contributing site's
spelling (`cleanName`: trimmed, internal whitespace collapsed, case untouched).
So `"Irene Adler"` and `"irene  adler"` merge to one entry written as
`Irene Adler`. Which spelling wins follows the order scenes are passed in —
deterministic, but not "best".

Keeping both spellings instead would create two Stash performers for one person,
which is why the key is folded even though the stored value is not.

Scrapers should still avoid emitting stray whitespace; normalising here also
repairs catalogues already on disk, which no scraper fix can do without a full
re-scrape.

### Storefront branding, folded before the store sees it

The merge key above resolves spelling differences. It cannot resolve a credit
that is not a person's name at all: storefronts routinely list *themselves* as
the performer, so a shop trading as `Emma Woodhouse Films` credits `Emma Woodhouse Films`
on every scene. That is a different string from the person's name by any
canonical key, so merging keeps them apart — correctly, since nothing in the
scene says they are the same.

What resolves it is knowing the storefront belongs to that person, which is
exactly what a [creator file](creators.md) records. So a scrape of a listed store
rewrites branding credits to the creator's name in `collectScenes`, before merge,
`preserveEnrichment` or `Save` ever see the scene. A credit counts as branding
when it matches the scene's own `Studio` value — a shop crediting itself fills
both fields with the same string — or a spelling declared in the creator file.

Two properties this relies on:

- It is a **rewrite, not a replacement**. Only the branding credit changes;
  co-stars are stored exactly as published. This is what separates it from
  `--performer`, which replaces the whole list.
- It only affects what a scrape **stores**. Scenes already saved keep the credits
  they were saved with, so folding an existing duplicate needs a `--refresh` of
  that store.

Studios are deliberately left alone — see
[Studios are not merged](creators.md#studios-are-not-merged-and-should-not-be).

## Merge provenance

`MergedScene.Sites` said *which* sites contributed, but not what each one
contributed. Merging picks a winner per scalar field — first non-empty title,
longest description, earliest date, largest duration — and the losing values
were unrecoverable.

`MergedScene.Sources` now maps each scalar field to a `FieldSource`:

```go
type FieldSource struct {
    Site      string   // site ID whose value was kept ("" if it came from Stash)
    Discarded []string // competing values that lost, as "siteID: value"
}
```

Tracked fields: `title`, `description`, `date`, `studio`, `thumbnail`,
`duration`, `resolution`. A field no site supplied has no entry. Identical
values from two sites are agreement, not a conflict, so `Conflicted()` stays
false.

`fss stash import` prints conflicts during a dry run:

```
  ~ date: kept siteb, dropped sitea: 2026-01-05
```

This is what separates a merge from a guess — you can see that two sites
disagreed instead of being shown one value as if it were uncontested.

## Compatibility

Changes to the metadata layout are additive. Concretely:

- **Old files, new binary** — a missing `schemaVersion` reads as 0 and loads;
  `first_seen_at` is backfilled by SQLite migration 4 and on the next save for
  the flat store.
- **New files, old binary** — JSON decoding ignores unknown keys, and both the
  SQLite `SELECT` and `INSERT` name their columns explicitly. fss 1.35.0 and
  newer have the schema check described above and refuse a database migrated by
  a newer build instead of opening it; an older build opens and writes it, so do
  not use one on a migrated database. For flat files, an old build that rewrites a new studio file drops the fields
  it does not know, because `Save` is authoritative. The `schemaVersion` guard
  prevents this from v2 onward; it cannot retroactively teach older builds to
  refuse.
- **`currency` on price snapshots** — an optional field (`"currency"`, omitted
  when empty), so no `schemaVersion` bump. SQLite gains `price_history.currency`
  in migration 11. Existing snapshots stay unlabelled; a snapshot's currency is
  part of its identity, so a scraper that starts reporting one appends a new
  snapshot on its next scrape rather than rewriting history.
- **Run history** — SQLite gains `scrape_runs` in migration 12. fss 1.35.0 and
  newer refuse the migrated database (it is newer than they understand); an
  older build opens it and records no runs. The JSONL file is invisible to an
  older build.
- **`detailMissing` on scenes** — an optional field (omitted when false), so no
  `schemaVersion` bump. SQLite gains `scenes.detail_missing` in migration 13;
  existing rows read as false, and no stored `content_hash` changes, so the
  first save after the migration rewrites nothing. fss 1.35.0 and newer refuse
  the migrated database (it is newer than they understand). An older build
  opens and writes it: a scene it rewrites as complete keeps the mark until this
  build next saves it, which clears it. An older build that rewrites a flat file
  drops the key and loses only the retry hint.
- **CSV** — new columns are appended, never inserted, so positional readers keep
  working. `firstSeenAt`, `externalIds` and `detailMissing` are the last three
  columns.

## Run history

**Release note:** every scrape target is now recorded. With the flat store that
is one JSON line appended to `fss-runs.jsonl` in `out_dir`; with `--db` it is a
row in the `scrape_runs` table (migration 12) instead. `fss doctor` reads it.

Coverage, guards and errors judge one run against the store. What none of them
can see is slow decay: `preserveEnrichment` restores every field a re-collected
scene left empty, so a parser that stops returning tags keeps the catalogue
looking whole, and only the *new* scenes arrive without them. The run record
keeps, per run, what the fresh scenes looked like, so a later run can be
compared with earlier ones.

| Field | Meaning |
|---|---|
| `studioUrl`, `siteId` | The studio (canonical key) and the scraper |
| `mode` | `incremental`, `full` or `refresh` |
| `startedAt`, `durationSeconds` | When the target started, and its wall time |
| `status` | `saved`, `partial`, `refused`, `failed` or `interrupted`, as in the [scrape JSON](json-output.md#scrape) |
| `reason` | The refusal reason (`zero_scenes`, `coverage_collapse`, `all_new`, `field_churn`), or the error code of a failed run |
| `exitCode` | What this target alone would have exited with |
| `complete`, `stoppedEarly` | Whether fetch errors cost scenes, and whether the incremental early stop fired |
| `fresh` | Distinct scenes collected |
| `stored`, `seen`, `coverage` | Live stored scenes before the run, how many were re-collected, and `seen / stored` (absent when nothing was stored) |
| `new` | Fresh scenes the store did not hold |
| `removed`, `softDeleted` | Scenes `--full` dropped and `--refresh` marked deleted; 0 unless the save happened |
| `failures` | Fetch errors by kind: `transport`, `parse`, `absent`, `unknown` |
| `guards` | The save guards that fired, refused or reported |
| `filled` | How many fresh scenes had each field filled: `title`, `date`, `performers`, `tags`, `duration`, `thumbnail`, `description`, `price` (a price snapshot). The fill rate is `filled.<field> / fresh` |

Fill counts are taken from the fresh scenes as scraped, after `--performer` and
creator-file relabelling but before `preserveEnrichment` fills anything in;
counts rather than rates so that 0 of 0 stays distinguishable from 0%.

What is not recorded: a target that never reached its scraper (no scraper
matched, the studio lock could not be taken, the content language was refused).
Those say nothing about the scraper's health.

**Retention.** The newest 50 runs per studio are kept. SQLite trims in the same
transaction as the insert. The flat file is trimmed once per `fss scrape`
process, before its first append, so a run over many targets rewrites it once
rather than once per target; between trims a studio can briefly hold a few more
than 50.

**A marketplace run orders its queue by it.** Creators never scraped
completely with a recorded run that was not `interrupted` come after those never
tried and after the stale ones, oldest attempt first, and a creator cut off
mid-scrape whose latest run (its repair) failed or came back partial goes last
(`SQLite.LastRuns`, one query over each studio's latest run and latest
non-interrupted run), so a creator that always fails never holds the head of
the queue. The block breaker reads the same history: a creator whose previous
non-interrupted run was `failed` or `partial` does not count towards it. See
[usage.md](usage.md#whole-marketplace-scrapes).

**A failed write never fails the scrape.** The record is a side effect: if it
cannot be written, the run prints `warning: could not record the run in the
scrape history: …` and exits as it would have.

**Concurrency.** Appends to `fss-runs.jsonl` take an exclusive lock on the
`fss-runs.jsonl.lock` sidecar (like the stash changelog's), each record is one
`write` of one line, and the trim rewrites through a temp file and a rename. A
line torn by a crash is skipped when read and dropped at the next trim.

**An interrupted run is also marked on the studio.** The run record says how a
run ended, but a killed process writes none, and an incremental run reads no
history before it starts. So beside the record each scrape keeps an in-flight
mark on its studio, set before collecting and cleared when a complete traversal
is saved; the next incremental run of a marked studio walks its whole listing
(the run record's `mode` stays `incremental`). Like the record, a mark that
cannot be written or cleared prints a warning and never fails the scrape. See
[storage.md](storage.md#in-flight-marks).

## Scraping multiple studios

Studios never overwrite each other:

- SQLite keys scenes on `(id, site_id, studio_url)`, and `Save` deletes only
  rows matching the studio URL being saved. Junction and price-history rows are
  studio-qualified too.
- The flat store gives each studio its own file; `Slugify` appends a hash of the
  raw URL so two URLs that sanitize alike still get distinct filenames, and a
  stored-URL mismatch is an error rather than a silent overwrite.
- `performers`, `tags` and `categories` are global tables with `UNIQUE(name)`.
  Sharing them across studios is deliberate deduplication.

The one cross-studio effect is **duplication, not loss**: a scene reachable from
two studio URLs is stored once per URL.
