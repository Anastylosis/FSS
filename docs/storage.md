# Storage: how FSS holds your data

What FSS actually does with a scrape, which store to use today, how to see
what's inside one, and what has to be true before SQLite becomes the default.

For the field-level model (`schemaVersion`, `firstSeenAt`, `externalIds`, merge
rules), see [metadata.md](metadata.md).

---

## The lifecycle

FSS is three stages, and only the middle one is storage:

```
   scrape                    store                     consume
┌────────────┐        ┌────────────────┐        ┌────────────────────┐
│    site    │───────▶│  Flat (JSON)   │───────▶│ fss stash import   │
│  scrapers  │        │       or       │        │ fss identify (nfo) │
│            │        │  SQLite (--db) │        │ fss export (csv)   │
└────────────┘        └────────────────┘        └────────────────────┘
```

1. **Scrape.** `fss scrape <studio-url>` runs one site scraper and collects
   `models.Scene` values. Three modes: incremental (default, stops early at a
   known ID), `--full`, and `--refresh` (also soft-deletes what vanished).
2. **Store.** The results are merged with what you already had and written.
   This is where the two implementations differ, and nowhere else — both satisfy
   the same `store.Store` contract and the same contract tests.
3. **Consume.** Push metadata into Stash, write `.nfo` sidecars for Kodi/Jellyfin,
   or export CSV for a spreadsheet.

The important consequence: **storage is an implementation detail of stage 2.**
Nothing about a scraper changes when you switch stores.

Every consumer reads either source, so switching stores changes nothing
downstream.

---

## The two stores

|  | Flat (default) | SQLite (`--db`) |
|---|---|---|
| Layout | one `<slug>.json` per studio | one file, all studios |
| Human-readable | yes, directly | via `fss export` or a viewer |
| Concurrent studios | one file each | one database, row-level keys |
| Queryable | no | yes |

Both key a studio on the canonical form of its URL (`store.KeyFor`), so
`http://x.com/` and `https://x.com` are one studio; the URL fetched is still the
one you typed. The flat store's filename is the `Slugify` of that key, and a file saved
under an older spelling is found by reading each file's `studioUrl` and renamed
on first use.

### Measured cost

On the largest real catalogue to hand — **59,254 scenes, a 104 MB studio file** —
one incremental round trip (`Load`, add a single new scene, `Save`):

| | Flat | SQLite |
|---|---|---|
| Load + Save | 2.0 s | **2.2 s** |
| ↳ of which Save | 1.3 s | **0.5 s** |
| ↳ of which Load | 0.7 s | 1.7 s |
| Peak RSS | 964 MB | **634 MB** |
| On disk | **104 MB** | 248 MB |
| Initial ingest | — | 13 s (one-off) |

The two are now within ~25% on wall clock, and SQLite uses a third less memory.

- **Flat** parses and re-marshals the entire file on every save. `encoding/json`
  is fast at that, but it costs *memory*: ~964 MB peak for a 104 MB file. On a
  small VPS that is an OOM waiting to happen, and it grows with the catalogue.
- **SQLite** writes only what changed. `Save` fingerprints each scene
  (`content_hash`) and skips any whose stored fingerprint matches, so an
  incremental scrape touches a handful of rows instead of all 59,254.

The remaining one-off cost is the **initial ingest** (~13 s for 59k scenes),
paid once when you `fss import` an existing catalogue.

### Which should I use today

- **You want to query your data** — scenes by performer across every site, price
  history over time, per-studio counts: `--db`. The flat store cannot answer any
  of these, at all.
- **Large catalogue, or a memory-constrained host:** `--db`. A third less peak
  RSS, and the gap widens as the catalogue grows.
- **You want `fss list-studios` or `--name`:** `--db`. `Flat.UpsertStudio` and
  `Flat.ListStudios` are no-ops — studio tracking only exists in SQLite.
- **A couple of small studios and you want to read the raw file:** flat is
  simpler and there is no reason to move.

---

## Seeing what is inside a database

The common objection to SQLite is "now I need a SQL viewer to see my data."
In practice the opposite is closer to true — a 104 MB JSON file cannot be
opened in most editors, while a database answers a question instantly.

Four ways, no SQL required:

**1. Export it back to files.** The round trip is lossless (bar sub-second
timestamps, which SQLite has never stored):

```bash
fss export --db --out-dir ./data -o json,csv   # every tracked studio
fss export --db --out-dir ./data <studio-url>  # just one
```

**2. List what is tracked.**

```bash
fss list-studios --db
```

For a large database, page it in SQL instead: `fss list-studios --db --sort name --asc --limit 50 --offset 100 --filter milk`. A database that does not exist yet lists as empty and is not created by `list-studios`, `scenes --db` or `creators`; only `scrape` and `import` create one.
On a synthetic 135,000-studio database a page takes about 30 ms sorted by name and 70-90 ms by added or last-scraped, so no index backs these sorts; reaching 100,000 rows deep by name costs about 300 ms.

**3. Export CSV and open it in a spreadsheet.** `-o csv` gives one row per
scene with every field as a column — the most approachable view there is.

**4. Use a viewer if you want one.** The database is a single ordinary file:

- [DB Browser for SQLite](https://sqlitebrowser.org/) — free GUI, all platforms
- `sqlite3 ~/.local/share/fss/fss.db` — the official CLI
- [Datasette](https://datasette.io/) — browse and query in a web UI

The schema is small and readable: `scenes`, `studios`, `price_history`,
`scene_external_ids`, plus `performers`/`tags`/`categories` and their junction
tables. See [usage.md](usage.md#sqlite) for the full column list and
[example queries](usage.md#example-queries) covering studios, following a
performer across sites, tags, price history and what changed since a date.

---

## How the SQLite store stays fast

Four things carry the performance in the table above. Each is easy to undo by
accident, so they are written down rather than left to be rediscovered.

**`Save` writes only what changed.** Each scene is fingerprinted into
`content_hash`; a scene whose stored fingerprint matches skips the row upsert,
all three relation syncs and the price-history diff. When only `scraped_at`
moved, it issues one narrow `UPDATE`.

Two properties make that correct:

- The hash is computed over the **stored** representation, using the same
  `timeStr` conversions as the writer. Hashing in-memory values would make a
  freshly scraped scene (nanosecond timestamps) differ from the same scene
  loaded back (second precision), and nothing would ever be skipped.
- `ScrapedAt` and `FirstSeenAt` are excluded — the first changes on every scrape
  by definition, and the second is store-owned and never changes once set.
- Performer, tag and category lists are hashed with blank and repeated names
  dropped, as `syncRelation` stores them. A scene scraped with `["a","a",""]`
  loads back as `["a"]`; hashing the raw list meant it never matched and took
  the full write path on every run. Hashes of already-clean scenes are unchanged.
- Price history loads ordered by `(date, id)` in Go rather than by SQL, so two
  snapshots recorded in the same second keep their insertion order.

> **Invariant:** anything writing scene state outside `upsertScene` must
> invalidate `content_hash`. `MarkDeleted` sets it to `''` for exactly this
> reason — without that, re-saving a soft-deleted scene with `DeletedAt == nil`
> would be skipped and the delete would never lift.

**`Load` groups relations in SQL and orders them in Go.** A 59k-scene studio has
1.4M `scene_tags` rows; returning one driver row per name put ~70% of `Load` in
`database/sql`'s `Rows.Next`. The query now aggregates names into JSON arrays,
one row per scene, and the ordering is applied in Go from the stored `position`.

Do not add `ORDER BY` back to these queries: it makes SQLite build temp B-trees
over every row in the studio to order lists that are a handful of entries each.

**The child tables are indexed by `(studio_url, scene_id, site_id, position, …)`**
(migration 8). Their primary keys start with `scene_id`, so a `studio_url`
predicate cannot use them; without an index every `Load` scans the whole table.
The index leads with `studio_url` for the filter and continues with the grouping
columns so the `GROUP BY` streams instead of building a temp B-tree — with a
narrow `studio_url`-only index the aggregate is *slower* than returning flat
rows (0.72 s vs 0.46 s), and with the covering index it is faster (0.33 s).

That is the opposite of the right answer before the query grouped, which is why
migration 8 supersedes migration 7's narrow indexes. The cost is real: on a
40-studio database the covering indexes add ~29 MB to ~303 MB, almost all of it
`idx_scene_tags_studio` over those 1.4M rows.

**Large saves share a `saveSession`** (`internal/store/savesession.go`), caching
prepared statements by SQL text and entity name→id lookups. Without it a first
ingest spent a third of its CPU re-parsing SQL (33% in `sqlite3_prepare_v2`, 48%
cumulative in `Tx.QueryRow` resolving the same names) and resolved every
performer/tag/category name with its own round trip; the session took a 59k-scene
ingest from 54 s to 13 s. Its statements are bound to
the transaction, so the session is closed before `Commit`. `syncRelationLegacy`
is deliberately not converted; it is frozen for migration 1.

### Migration 12 adds `scrape_runs`

Creates the run-history table and its `(studio_url, id)` index; nothing
existing is touched, and `CREATE … IF NOT EXISTS` makes a replay harmless. The
flat store keeps the same history as `fss-runs.jsonl` in `out_dir`. What a run
record holds, and how it is bounded, is in
[metadata.md](metadata.md#run-history); what `fss doctor` makes of it is in
[usage.md](usage.md#fss-doctor).

`fss doctor --ack` stores which flags an operator has seen, per studio: a
`run_acks` table in SQLite, `fss-run-acks.jsonl` in `out_dir` for the flat store.
The table is created by the first acknowledgement, not by a numbered migration,
so the schema version stays 12 and a build without the feature still opens the
database (it ignores the table, and the `SQLite` check does not require it). An
acknowledgement keeps the flags' text and the start time of the studio's newest
run at that moment; doctor treats a flag as acknowledged while it reads the same
and no later run is `partial`, `failed` or `refused`.

### Migration 11 adds `price_history.currency`

Adds a `currency TEXT NOT NULL DEFAULT ''` column; no rows are rewritten.
`content_hash` includes the currency only when it is set, so existing hashes
stay valid and no scene is re-saved. See [compare.md](compare.md).

`fss import` merges a file's price history with the stored one as a set (a
snapshot already stored, to the second, is not added again) and replays the
result in date order, so re-importing a file or round-tripping through
`export`/`import` no longer duplicates snapshots.

### Migration 10 repairs migration 9

> **Release note.** Migration 10 runs once on every existing database the first
> time it is opened (about 12 s on a 136k-scene database), rebuilding the four
> junction tables. Afterwards the first scrape of each studio rewrites every
> scene's relations once, as though `content_hash` were new. Stored studio URLs
> change only if they ended in more than one slash or repeated a default port
> (`:443:443`); path encoding is never touched.

Migration 9 rebuilt the four junction tables (`scene_performers`, `scene_tags`,
`scene_categories`, `scene_external_ids`) without their
`FOREIGN KEY ... ON DELETE CASCADE` clause, so `Save`'s hard delete left orphan
rows behind and `fss doctor` / `--prune` counted them as references. It also
copied each merged scene's `content_hash` verbatim, and the survivor received the
union of every colliding variant's tags and performers; because the hash still
matched, re-saving the correct content was skipped and the union never healed.

Migration 10:

- rebuilds the four tables with their foreign keys and the migration-8 covering
  indexes, dropping rows whose scene or entity no longer exists (and orphan
  `price_history` rows);
- sets `content_hash = ''` on **every** scene. Merged scenes cannot be told apart
  after the fact, and the cost is one rewrite per scene on the next save of its
  studio. A scene a re-scrape does not touch keeps the union until a `--full` or
  `--refresh` reaches it;
- re-canonicalises stored URLs that change on a second pass, merging collisions
  like migration 9 except that a colliding scene keeps only the winning (newest)
  row's performers, tags, categories and external IDs, not the union
  (`CanonicalStudioURL` was not idempotent for URLs such as `https://x.com/a//`;
  it now is, pinned by `FuzzCanonicalStudioURLIdempotent`).

A database stamped with a schema version newer than the binary knows is refused
with "upgrade fss", mirroring the flat store's refusal of a newer file: an older
binary's `Save` would otherwise write rows the newer schema's invariants forbid.
`fss doctor` checks that the junction tables still carry their cascade keys, so a
future table rebuild cannot drop them silently.

Three reflection tests keep a new `models.Scene` field from being silently
dropped: every exported field must reach `sceneContentHash` and survive a SQLite
round trip, be restored by `preserveEnrichment`, and show up in the CSV, or sit
on that test's explicit exclusion list with a reason.

## What is still not optimised

**Single-studio `Load` (1.7 s for 59k scenes)** is still ~2.5× the flat store's
0.7 s. What remains is SQLite executing the query — `sqlite3VdbeExec` is 46% of
the profile — plus decoding the grouped JSON. There is no obvious next step that
does not trade correctness for speed.

One structural option is left: reorder the junction primary keys to lead with
`studio_url`. The PK index would then serve both the filter and the grouping,
the separate `idx_scene_*_studio` indexes could be dropped entirely, and the
~29 MB they cost would come back. It needs a table rebuild of the junction
tables, which is why it has not been done for a ~20% gain on one query.

## Which store is the default, and why it stays that way

**The flat store is the default, and it is staying that way.** SQLite is a
first-class opt-in, not a pending replacement.

An earlier plan was to flip the default to SQLite over two releases, and v1.29.0
shipped a `[notice]` announcing it. That notice is gone and the plan is retired,
for three reasons:

- Every benefit of SQLite is already available today by setting `db:`. Flipping
  the default gives nothing to anyone who has already chosen.
- It would not simplify anything. The flat store stays supported either way, so
  both code paths remain; the usual reward for changing a default — deleting the
  old one — was never on the table.
- It would introduce a failure mode that otherwise does not exist: a studio that
  lives only as JSON becomes invisible to `stash import` and `identify` the
  moment those commands read from the database instead.

What replaces it is a plain statement of what each store is for, below.

### Which one you want

**Flat** is for a handful of studios you scrape by hand and might want to read
with `less`. It is the simplest thing that works, and there is no reason to move
off it if that is your situation.

**SQLite** is for a library that is large, scheduled, or queried. Concretely:
you have enough scenes that a whole-file rewrite per save costs real memory, you
run scrapes from cron, or you want to ask questions that span studios.

**New features may be SQLite-only, and some already are.** `--stale`, `--name`
and `fss list-studios` do nothing useful without a database — `Flat.UpsertStudio`
and `Flat.ListStudios` are deliberate no-ops. That is not a gap waiting to be
filled. Studio-level tracking and cross-studio queries are what a database is
for, and reimplementing them over a directory of JSON files would be building a
worse database by hand.

Everything that reads *scenes* works on both, and that is the line: `fss compare`,
`identify`, `stash import` and `creators suggest` all go through one loader and
do not care which store you use.

### Checking a migration worked

`fss doctor` compares the two stores whenever a database is configured. It
reports which store is *active* — distinct from whether a database merely
exists — and names any studio that lives only as JSON. Scene counts compare live (not soft-deleted) scenes on both sides:

```
  active store           ok    (SQLite)
  store contents         FAIL  (12 studio(s) in JSON, 11 in the database
    only in JSON (1):
      https://example.com/studio/4021/jane-eyre
      run `fss import` to bring these into the database)
```

Only *missing from the database* fails the check. A studio present in the
database but not on disk is normal after exporting or tidying JSON away, and a
scene-count mismatch is reported so it can be re-imported. An unreadable studio
file is reported separately — `fss import` cannot fix a corrupt file, so
counting it as "absent" would send you after the wrong remedy.

The `SQLite` check also names any table a migrated database lacks, such as a
`scrape_runs` that migration 12 should have created.

### One flag, every case

There is no `--store` selector and no `--no-db`. `--db` carries every case,
because "not passed" and "passed as empty" are distinguished:

| | Result |
|---|---|
| *(no `--db`)* | the config's `db:` decides |
| `--db=""` | no database, explicitly — overrides the config |
| `--db` | the database named in `db:`, or the default location |
| `--db=/path` | exactly that file |

`--no-db` was rejected as a double negative that strands every script already
passing `--db`. A `--store files|sqlite` selector was rejected as redundant:
`--output` is a different axis (which *files* to produce, not where data
*lives*), and the one case `--store` would have covered — saying "JSON this
time" when `db:` is set — is `--db=""`.

Two details keep that table true. `resolveDBPath` tells "flag not passed" from
"passed as empty" with `Flags().Changed("db")`, mirroring `config.DBSetting`. And
`Config.DB` is a `*string` on purpose: an absent `db:` key and an explicit
`db: ""` must stay distinguishable, because a bare `--db` means "the configured
database" and has to tell "no database configured" from "configured as none". Read
it through `cfg.DBSetting() (value string, set bool)`, never the field.
`Config.Notices` is a `*bool` for the same reason.

A configured `db:` says where `scrape` writes and must not change where anything
*reads*; `TestLoadFSSScenesConfiguredDBDoesNotOverrideJSON` pins this for the
commands that read through `loadFSSScenes`.

### Choosing where the database lives

`db:` accepts three kinds of value:

| Value | Meaning |
|---|---|
| absent | not configured — the flat store |
| `""` | flat store, explicitly |
| `"default"` | the XDG data path, `~/.local/share/fss/fss.db` |
| any path | exactly that file, absolute or **relative to the working directory** |

So `db: "./fss.db"` keeps the database next to your JSON output rather than
under `~/.local/share`, which is what you want for a self-contained directory or
a bind-mounted container volume. The same values work as `--db=<value>`, and a
bare `--db` uses whatever you configured — it only falls back to the XDG path
when `db:` is unset.

---

## Moving between stores

Both directions already work and are lossless:

```bash
fss import --db ./data/                  # JSON files → database (merges)
fss import --db --replace ./data/        # JSON files → database (authoritative)
fss export --db --out-dir ./data -o json # database → JSON files
```

`import` keys on each file's own `studioUrl`, never the filename — `Slugify` is
lossy and its hash suffix is not reversible. Files are processed oldest-first by
modification time so a re-scrape wins over the original it sits beside, and two
files describing one studio are reported rather than silently resolved. It also derives the `studios` row,
which JSON does not carry, from the scenes themselves.

Nothing in the database schema needed to change to support this: it is a strict
superset of the JSON layout.
