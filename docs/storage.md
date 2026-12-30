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

Commands that only read the database (`list-studios`, `creators`, `export`,
`doctor` without `--prune` or `--ack`, and the scene-source loader) open it
read-only: they never create the file, take no `.migrate.lock` and change
none of its data. On a database no scrape is writing, they leave the directory
and the file as they found them, with no `-wal` or `-shm` file behind, and a
database in a directory you cannot write to can still be read. A reader that
closes after a scrape (or after a killed one) may, like any SQLite connection,
move that scrape's already-committed changes from the `-wal` into the file and
remove the sidecars. A database older than the
running build is the one exception; the first read after an upgrade migrates
it, as a scrape would. A newer one is refused with a message to upgrade fss.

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

For a large database, page it in SQL instead: `fss list-studios --db --sort name --asc --limit 50 --offset 100 --filter milk`. A database that does not exist yet lists as empty in `list-studios` and is not created by it; `scenes --db` on one is an error (`ok: false`, exit 1), and `export` on one is an `invalid_args` error. None of these, nor `creators` or `doctor`, creates a database. `scrape` and `import` create one, and so may `forget --restore --apply`, which writes to the database.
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

### Migration 13 adds `scenes.detail_missing`

Adds a `detail_missing INTEGER NOT NULL DEFAULT 0` column; no rows are
rewritten, and existing scenes read back as complete. `content_hash` includes
the mark only when it is set, so existing hashes stay valid and no scene is
re-saved; a scene whose mark is later cleared changes hash and is rewritten.
The migration checks `pragma_table_info` first, so a replay is harmless.
fss 1.35.0 and newer refuse the migrated database; an older build opens and
writes it without knowing the column, so do not use one on it. `Save` compares
the stored mark as well as the hash, so a mark such a build left on a scene it
rewrote as complete is cleared by the next save. What the mark means, and when it is
set and cleared, is in [metadata.md](metadata.md#scene-lifetime-fields).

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
so it adds no schema version and a build without the feature still opens the
database (it ignores the table, and the `SQLite` check does not require it). An
acknowledgement keeps the flags' text and the start time of the studio's newest
run at that moment; doctor treats a flag as acknowledged while it reads the same
and no later run is `partial`, `failed` or `refused`.

### In-flight marks

A scrape cut off mid-studio has saved that studio's newest scenes only, and an
ordinary incremental run would stop early at them and never reach the older
ones. So every scrape marks its studio "in flight", under the studio lock,
before it starts collecting, and clears the mark when it ends with a complete
traversal saved. SQLite keeps the marks in a `scrapes_in_flight` table
(`studio_url`, `since`), the flat store in `fss-in-flight.jsonl` in `out_dir`
(one JSON object per studio, rewritten atomically under
`fss-in-flight.jsonl.lock`, and removed when it empties; its `.jsonl` extension
keeps it out of every `*.json` scan). The table is created by the first mark,
like `run_acks`: no schema version is added (the schema stays 13), the
`SQLite` check does not require it, and a build without the feature opens the
database and ignores the table. Reads, `fss forget` and a clear never create
the table, the file or its lock; a read-only open of a database without the
table sees no marks.

What a run does with the mark. The rule behind every row: the mark stays only
while the store may hold scenes newer than a gap, which an incremental run's
early stop would hide. A missing scene newer than everything stored is fetched
by the next incremental run anyway.

| Run outcome | Mark afterwards |
|---|---|
| Saved, traversal complete (an early stop at a known scene counts as complete; so does a run with 0 scenes) | cleared |
| Saved, a scene's own detail page failed (the scene is stored `detailMissing`) | cleared: incremental runs retry such scenes for 30 days |
| Saved, interrupted (Ctrl-C, SIGTERM) or an error cost scenes outright (a listing page failed, or a scene was sent as an error alone), and the run stored at least one scene the store did not hold | kept |
| The same, but the run stored no new scene | as it was before the run |
| Killed (SIGKILL, crash, power loss) | kept: nothing clears it |
| Nothing saved: failed before any scene, a refusal (0-scene `--full`, a declined guard), a save error | as it was before the run |
| The mark could not be written (a warning says so) | as it was before the run: the run reads it instead, repairs a marked studio, and never clears it |

The mark is set and its previous state read in one step under the mark's own
lock (the flat file's `.lock`, or one `INSERT … ON CONFLICT DO NOTHING`), so
two scrapes of different studios never read the flat file outside that lock.

The next run of a marked studio, if it is incremental, walks the studio's whole
listing: it passes the scraper no known scenes, so nothing stops early. It
keeps the incremental merge, so a stored scene the walk does not see is kept,
not dropped or soft-deleted; only `--full` and `--refresh` do that, and on a
marked studio they run as usual and clear the mark when complete.
`fss list-studios` shows the mark, and `fss doctor` lists marked studios as a
warning.

The mark does not travel with `fss export` or `fss import`: a database built by
import starts unmarked, and so does a flat store exported from a database.
`fss forget` deletes a studio's mark with it (in the same transaction on
SQLite) but records it in the trash entry (`inFlight`, the mark's time), and
restore sets it again, so a cut-off studio that was forgotten and restored is
still repaired by its next run. A trash entry without the field restores
unmarked, as every trash did before; the manifest version stays 1, and a build
that does not know the field ignores it. A mark that appeared after the forget
(the studio was absent) is cleared by the restore.

A studio with only a mark (a scrape killed before its first save: no studio
row, no file) can be forgotten like any other. A dry run says "only an
interrupted-scrape mark; --apply clears it" and changes nothing; `--apply`
clears the mark under the studio lock and writes no trash, since there is
nothing to restore. `--all` does the same for every such mark, also when they
are all the store holds. A studio stored again between the preview and the
clear keeps its mark: the scrape that stored it may be the cut-off one, and
without the mark its next run would stop early at the stored scenes. It is
reported as not removed, and the command exits 1.

### Data from torrents

`fss import --torrents` keeps what `.torrent` files say about videos (see
[usage.md](usage.md#keeping-the-metadata-of-torrents)). Only SQLite can hold it.

Each torrent is one row of the table `torrents`, which is created on first use, like
`run_acks`:

| Column | Holds |
|---|---|
| `id` | a SHA-256 hash of the torrent's name, the names and sizes of its files, the piece length and the piece hashes |
| `data` | JSON: the names and sizes of its videos, whether it is a pack (more than one video), and for each copy its creation date and metadata: title, tags, description, cover link and length. For a pack, only its name, title and tags |

Torrents with the same `id` hold the same files, so they are copies of one torrent and
share a row. Other fields, such as `source` or `private`, make no difference. Torrents
with other contents or another piece length have rows of their own, even if all names and
sizes are the same.

The fullest copy describes the torrent. Copies are compared by whether the title names
the scene, then by description, cover, number of tags and length. If they are equal, the
one created last wins, then a fixed order of their texts. What that copy lacks comes from
the next one that has it, so a poorer copy never removes anything. Copies that add
nothing are not stored. The order of the imports does not matter.

A row that cannot be read, for example after a disk error, is left out with a warning that
names its `id`. An import keeps such a row as it is, unless one of the torrents has the
same `id` and replaces it. `forget` and `forget --restore` keep it byte by byte.

The text is stored after links, keys, hashes and markup were removed from it, and is
read again on every use. So performers that a server knows, and later rules, apply to
torrents stored before. Nothing uncertain is decided when it is stored.

The `id` is not the infohash and cannot be used to find the torrent. The database holds
no tracker address, page link, comment, infohash or name of a `.torrent` file. The name
of a torrent with one video is not stored either, only that of the video. A name that is
not valid UTF-8 is stored, and compared, with `\ufffd` for the invalid parts.

The names of video files are the exception to the cleaning: they are stored as they are,
because a video is recognised by its exact name. If a file name holds a link or a hash,
the database holds it too. What FSS reads from the name is cleaned before it is used.

No schema version is added (the schema stays 13). An fss that does not know the
table still opens the database, and neither reads nor deletes the torrent data.

To lock, forget and restore the data, FSS uses the reserved URL
`https://torrents.invalid`. It is not a studio, and has no row in `studios`:

| Command | What it does with torrent data |
|---|---|
| `list-studios`, `scenes`, `compare`, `creators suggest`, `scrape --stale` | Leave it out |
| `scrape` | Has no scraper for the URL, so nothing is fetched. A scrape of a studio, or `import --replace` of its file, does not touch the torrent data |
| `export` | Leaves it out, and refuses the URL when it is named: a studio file cannot hold it. Copy the database to move it |
| `import <file>` | Refuses a studio file with this URL |
| `doctor` | Leaves it out of the comparison with the JSON files and of the search for duplicates. `--prune` does not touch it |
| `forget https://torrents.invalid`, `forget --all` | Remove it, after a copy went to the trash |
| `forget --restore` | Brings it back, if no torrent data is stored by then |

An fss older than this table can restore a trash folder that holds torrent data, but
brings back only an empty studio with the reserved URL. A newer one ignores that studio,
so it can still restore the data from the same folder.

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

A database last written by fss 1.28.1 or older (schema 2 or lower) runs
migration 9 for the first time on upgrade. Since fss 1.37.0 migration 9 itself
keeps only the winning row's performers, tags, categories and external IDs, as
above; before that, such a database kept the union, because migration 9 had
already canonicalised every URL and migration 10 found no collision left to
repair. Price history is still merged from every variant. Databases that
already ran migration 9 are not touched again. A database written by each
released schema is checked in under
`internal/store/testdata/migrations/` and migrated by
`TestMigrationFromReleasedSchemas`.

A database stamped with a schema version newer than the binary knows is refused
with "upgrade fss" (by fss 1.35.0 and newer; older builds have no such check), mirroring the flat store's refusal of a newer file: an older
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

Only *missing from the database* fails the check, except for a studio
`fss forget` removed whose JSON files in out_dir are exactly the ones the forget
left there (a forget without `--files` keeps exports): those are listed as a
note instead ("forgotten on <date>; its file <name> was left in <out_dir> when
the studio was removed and may hold scenes that are not in the removal backup;
run `fss import` on it …, or delete it if you no longer need it"; "its files …
were left … on them … delete them" for several), and the check passes. The note
proves only that each file is unchanged since the forget; a file from an earlier
flat-store scrape can hold scenes the database never had, so the note does not
say the file is safe to delete. The forget records, for each such file, its name and the SHA-256 of its
content; doctor notes a studio only when every file naming it in out_dir is one
of those names with the same hash. A file written or rewritten since (a scrape
with `--db=` into out_dir, say) or a second file naming the studio keeps it
failing as missing from the database. With `--files` no file is recorded. The database records forgotten
studios in a `forgotten_studios` table created on first use, like `run_acks`
and for the same reason (no migration, so older builds still open the
database). `fss forget` writes the row in the same transaction as the delete,
with the name of its trash folder and the files it leaves, so the row exists exactly when the delete
happened and the note outlives the trash, which is swept after 30 days.
`UpsertStudio` deletes the row in the same transaction as the upsert, and
`Save` deletes it in the save transaction whenever it stores scenes, so a
scrape, an import or a restore of the studio ends the note; a restore that fails writes nothing, so the row stays as
it was. A table of the earlier, unreleased shape is read as empty and replaced
by the next forget. A
forgotten studio's row is the one place `TestForgetSQLiteLeavesNothingBehind`
finds the studio's URL, and the test exempts that table by name. A studio present in the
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

`db:` accepts these values:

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

[Data from torrents](#data-from-torrents) is the exception: it exists only in the
database and is not exported.

`import` keys on each file's own `studioUrl`, never the filename — `Slugify` is
lossy and its hash suffix is not reversible. Files are processed oldest-first by
modification time so a re-scrape wins over the original it sits beside, and two
files describing one studio are reported rather than silently resolved. It also derives the `studios` row,
which JSON does not carry, from the scenes themselves.

An export carries the studio's real `last_scraped_at` as the file's `scrapedAt`
(the zero time for a studio never scraped, which import reads back as "never
scraped"), and a studio with no scenes exports `"scenes": []`. Exporting then
importing therefore does not mark every studio as just scraped. Files written by
older builds, which stamped the export time, still import.

Nothing in the database schema needed to change to support this: it is a strict
superset of the JSON layout.

A new database file is created with mode 0600, like the flat store's files, and
SQLite gives its `-wal` and `-shm` sidecars the same mode; an existing database
keeps whatever mode it has. A save that finds the database busy even after the
60 s busy timeout is retried a few times with a short backoff before it fails.
Read-only code opens an existing database with `store.OpenSQLiteExisting`, which
never creates it, takes no lock file and does not migrate: it refuses a database
older than the build (run a scrape or `fss import` against it once) or newer.
Its connection refuses writes but is opened read-write, because only such a
connection takes part in WAL locking properly and removes the `-wal` and `-shm`
files when it is the last to close; a `mode=ro` connection creates them and
cannot remove them. While a scrape writes, a reader sees the last committed
state and never blocks the writer. In a directory it cannot write, it reads
through existing sidecars, or with no `-wal` file present opens the file
`immutable`: safe unless a user who can write there starts a scrape during
the read. A database file it may not write (mode 0400) is still read, but
SQLite then leaves `-wal` and `-shm` behind.
`fss forget --restore` reads the `--all` database copy with `store.OpenSQLiteImmutable`, the same without any `-wal`/`-shm` file; a copy at an older schema version is read through a migrated temporary copy.

---

## Removing studios: `fss forget`

`fss forget` removes studios from whichever store is active, and is a dry run
until `--apply` (full reference in [usage.md](usage.md#fss-forget-studio-url-)).
The undo does not copy the database. Before the first delete, every studio being
removed is written as an ordinary studio JSON file, the format `fss export`
writes, into `forgotten/<timestamp>/` under fss's data directory (the directory
of the default database), and synced to disk, along with each directory that
had to be created for the trash folder. `fss forget --restore --apply` puts
those studios back into the same store, but only the ones that are absent from
it now (see below). Copying the whole database
before each forget was the first design and was dropped: on a marketplace-sized
database it is slow, doubles disk use, and a second forget would overwrite the
undo for the first. Only `--all` copies the database, with `VACUUM INTO` (cancellable, and a
partial copy is removed), and after the deletes it runs `VACUUM` so the file
shrinks; that last step is best effort and only warns when it fails.

What a forget deletes, per store:

| Store | Removed | Kept |
|---|---|---|
| SQLite | `scenes`, `scene_performers`, `scene_tags`, `scene_categories`, `scene_external_ids`, `price_history` and `scrape_runs` rows for the studio, its `run_acks` and `scrapes_in_flight` rows if those tables exist, `torrents` for [torrent data](#data-from-torrents), and its `studios` row, in one transaction; then names no studio uses any more (`PruneVocabulary`) | the database file, other studios, shared names |
| Flat | every `*.json` whose `studioUrl` is the studio (all spellings), its `fss-runs.jsonl` lines, its `fss-run-acks.jsonl` line and its `fss-in-flight.jsonl` line (a missing file is not created) | CSVs (unless `--files`), files that name no studio |

No foreign key reaches the `studios` row, and `price_history` and `scrape_runs`
have none at all, so each table is deleted explicitly; the junction tables would
also follow `scenes` through their cascade foreign keys (migration 10), and are
deleted by `studio_url` as well so that a database whose keys were lost keeps no
orphans. `TestForgetSQLiteLeavesNothingBehind` checks every table the database
has, so a table added later is covered without editing the test.

The studio's lock file is not part of what forget removes: it lives in
`.locks` and disappears when the studio's lock is released, as after a scrape
(see [architecture.md](architecture.md) § Store Abstraction). Versions before 1.37.0 kept
`<studio>.lock` files next to the studio files and the database instead, and
never deleted them; nothing uses those any more, and they can be deleted while
no fss is running.

A studio is removed under its studio lock, after comparing it with what went
into the trash; a scrape that saved in between is re-trashed first. So an
interrupted run, or a crash, leaves each studio either fully present or removed
with its trash: one SQLite transaction per studio, and on the flat store one
file removal (variant files first, the canonical file last, so an older variant
is never left for `Load` to promote). The flat store removes the files before
the run history, so a kill between them leaves a studio that restore still sees
as present and whose runs are still there to merge; the other order lost the
runs of a studio restore then skipped.

### A dry run only reads

A dry run, of a forget, `--all` or `--restore`, opens the database the way
read-only commands do (`store.OpenSQLiteExisting`, see Moving between stores):
no migration, no lock file, no `-wal`/`-shm` left behind, and a database that
does not exist is an error, not a new file. It creates no trash folder, writes
no `removed.log`, and probes free space with a filesystem query that creates
nothing. A dry run of the JSON store only reads `out_dir`.

Unlike the read-only commands, a dry run does not fall back to migrating a
database older than this fss. It stops with an error that says `--apply`
upgrades it first. Reading the old schema as it is would be wrong: before
migration 12 there is no `scrape_runs` table, and until migrations 9 and 10
have run some studio URLs are not canonical, so the counts would fail or name
the wrong studios.
Migrating a temporary copy would write a file as large as the database, and a
copy of a database another fss is writing can be torn. The one exception is
the preview `--all --apply` shows before asking for `DELETE`: it belongs to a
run that writes, so it opens the database as that run will, migration
included. `TestForgetDryRunLeavesAnOldSchemaAlone` and the other tests in
`cmd/forget_dryrun_test.go` pin this.

### Restore

Restore is not an import merge. Merging a trashed studio over one that was
scraped since would roll it back (old titles, old soft-delete state, hard-deleted
scenes returning), so a studio is restored only when the store holds nothing of
it: no `studios` row and no scenes (SQLite), no file under its names and none
naming it (flat). Anything else is `skipped` with a reason and the command for
merging by hand. Run history does not count as "present"; it is merged by
`StartedAt`, so a run recorded after the delete does not block the restore and
nothing is added twice.

A studio that had scenes but no `studios` row comes back with a `studios` row,
because restore goes through the import path, which writes one.

A restore writes the studio only after proving it absent, under its lock.

On SQLite each studio is restored in one transaction, taken under the studio
lock: the absence check (no `studios` row, no scenes), the `studios` row, the
scenes through the import path with all their relations and price history, the
runs merge, the acknowledgement, the studio's interrupted-scrape mark (cleared
first, so a mark made while the studio was absent goes, then set again only when
the trashed entry carried one) and the deletion of the studio's
`forgotten_studios` row, committed once. Everything is read from the trash
first (the JSON files, or for an `--all` trash the database copy), so a file
that cannot be read fails the studio before anything is written. A failure or a
kill at any point leaves the database as it was before the restore began, so
there is nothing to undo and nothing to redo, and the next restore finds the
studio absent. The transaction is `SQLite.Restore`, which runs the same save,
studio-row, runs and acknowledgement code the public methods run, on the
caller's transaction.

On the flat store a restore first appends `restoring <time> <url>` to
`restoring.log` in the trash folder (synced), and `restored <url>` when the
studio is done. It writes only the names that hold no file. If a write fails,
the files this restore created are removed again, each only while it is still
the trashed copy, and the line is cleared when nothing of the studio is left.
If the process is killed instead, the line stays, and the next restore finishes
that studio, but only when every file under the studio's names is byte for byte
its trashed copy (an empty file counts as absent, as a killed write without hard
links leaves one) and no other file names the studio. That check, not the line,
is what makes it safe: finishing writes no file that is already there, merges
runs by start time and puts the acknowledgement back only if there is none, so
a line left over from an older restore cannot overwrite anything. A line that
cannot be cleared after a successful restore is reported as a `warning`. The
directory listing the presence check uses is re-read under the studio lock, so
a file written while the restore waited for the lock counts.

On the flat store the trashed files are written back byte for byte under their
original names (canonical file first, atomic write, fsync, mtime kept), so a
stale variant cannot overwrite the canonical file and `scrapedAt` is not
re-stamped. A file is never replaced: it is written to a temporary name and
hard-linked into place, which fails if the name now exists; a file that appears
after the absence check therefore counts as the studio being present, the
restore undoes what it wrote and skips the studio. Where the filesystem has no
hard links (FAT, some network shares, a non-NTFS Windows volume) the file is
created exclusively (`O_EXCL`) and copied instead, with the same result. The
studio's acknowledgement is put back only if none exists, checked and written
under the acknowledgement file's lock, so one made during the restore stays. The
in-flight mark goes first, right after the `restoring` line and before any file:
a mark made since the forget is cleared, and the trashed one is set again when
the entry carried one. A restore killed after its files are back therefore
leaves the studio marked, and a scrape run before the next restore is still a
repair. A restore that fails and removes what it wrote clears the mark with its
line, so it leaves no mark on an absent studio. A studio file with zero scenes
comes back too.

A full scrape over MCP that would drop scenes writes the same kind of folder under the studio's
lock, just before its save, with `reason: full_scrape` in the manifest and the entry marked `removed`.
The studio is still in the store, so restore skips it until it is forgotten. A build that does not
know `reason` treats the folder like a forget, which is as safe: it never replaces a studio either.

The manifest carries what restore needs to be safe. `removed.log` in the trash
folder gets one line per studio, durably, just before its delete begins (a
manifest rewrite per studio would be quadratic for `--all`), and a `done <url>`
line once the delete has finished; the final manifest marks entries `removed`,
and restore skips any that are not marked, so a forget that was killed part-way
is never restored over studios it did not reach. A studio with a start line and
no `done` line is uncertain, since the kill may have come before the delete: a
later forget could since have removed it with newer data, and restoring the older
trash would bring back stale scenes. On SQLite the `forgotten_studios` row
settles it: it is written in the delete's transaction and names the trash
folder, `UpsertStudio` and a `Save` that stores scenes delete it and a later forget replaces it, so a row
naming this trash, with the studio absent, proves this forget deleted it and
nothing stored it since. Restore then restores it, checking the row again
inside its transaction. Without such a row, and always on the flat store,
restore skips it with the manual-merge command. On
`--all`, a studio that changed after the database copy is trashed again as JSON
and marked `retrashed`; restore then uses that JSON alone and never the older
copy. Restore refuses a manifest with a newer `version` than it reads and any
path in it that leaves the trash folder. A studio's run history is read under
its lock in the delete step, and the SQLite fingerprint includes the run count
and newest run id, so a run recorded during a forget is in the trash.
`fss scrape` records its run before it releases the studio lock for the same
reason.

A studio's `fss doctor --ack` acknowledgement (`run_acks`, `fss-run-acks.jsonl`)
is deleted with the studio and kept in the manifest (`ack`), including for
`--all`, where it is read from the database copy. A change to it between the
trash write and the delete re-trashes the studio like any other change. Restore
puts it back unless one exists by then.

After `--all`, `VACUUM` is followed by `PRAGMA wal_checkpoint(TRUNCATE)` with a
250 ms busy timeout on its own connection. The pragma returns a `(busy, log,
checkpointed)` row rather than an error when a reader holds an old snapshot; a
busy row, or a file that is not smaller than before, is reported as a warning
(`reclaimError`) and never as reclaimed space. The database copy in the trash is
never changed: it is opened immutable, and when a newer fss restores a trash
written before a schema change, it migrates a temporary copy of it instead.
