# Stash Integration

FSS can push scraped metadata into a local [Stash](https://stashapp.cc/) instance, matching scenes by filename against FSS JSON output. It can also take the metadata from the `.torrent` files the videos came from; see [Importing from torrents](#importing-from-torrents).

Needs Stash 0.32 or newer; tested against 0.32.1. An older Stash rejects FSS's queries (`Cannot query field "production_date" on type "Scene"`), and `fss doctor` reports it as too old.

## Workflow

1. Scrape studios as usual: `fss scrape <url>` — produces JSON files
2. Download videos and add them to Stash (outside FSS)
3. List unmatched scenes: `fss stash unmatched`
4. Import metadata: `fss stash import --dir ./data` (dry-run first, then `--apply`)

## Connecting to Stash

By default, FSS connects to `http://localhost:9999`. Override with `--url` or the `stash.url` config key.

If your Stash instance requires authentication, provide an API key via:
- `--api-key` flag
- `FSS_STASH_API_KEY` environment variable
- `stash.api_key` config key

Precedence: flag > env var > config.

FSS does not follow a redirect from Stash to a different host or port, so the API key is never sent elsewhere; point `--url` at the final address. Same-host redirects and an `http` to `https` upgrade on default ports still work.

## CLI flags

All `fss stash` subcommands support the global `-d` flag for debug output (stackable: `-d`, `-dd`, `-ddd`).

### `fss stash unmatched`

Lists Stash scenes that have no StashDB metadata (`stash_id_count == 0`).

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--url` | string | `http://localhost:9999` | Stash server URL |
| `--api-key` | string | _(empty)_ | Stash API key (also: `FSS_STASH_API_KEY` env var) |
| `--performer` | string | _(none)_ | Filter by performer name |
| `--studio` | string | _(none)_ | Filter by studio name |
| `--filter` | string | _(none)_ | Filter by substring in file path |
| `--top` | int | `10` | Limit number of results; 0 = all |
| `--offset` | int | `0` | Skip this many results, for paging together with `--top` |
| `--format` | string | `text` | `json` for one JSON document on stdout. See [json-output.md](json-output.md#stash-unmatched) |

### `fss stash import`

Matches FSS JSON scenes against Stash scenes by filename and pushes metadata. **Dry-run by default** — pass `--apply` to write changes.

Pass `--format json` for a machine-readable result on stdout (matched scenes, per-field changes, would-create entities, failures); see [json-output.md](json-output.md#stash-import).

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--url` | string | `http://localhost:9999` | Stash server URL |
| `--api-key` | string | _(empty)_ | Stash API key (also: `FSS_STASH_API_KEY` env var) |
| `--dir` | string | config `out_dir` | Directory to scan — loads every `*.json` file in it |
| `--json` | []string | _(none)_ | Load only these specific JSON files (overrides `--dir`) |
| `--db` | string | _(from config)_ | Load scenes from the SQLite store instead of JSON. Cannot be combined with `--json`/`--dir` |
| `--from-studio` | []string | _(none)_ | Only use scenes from these studios — URL, studio name, or sub-brand. Repeatable |
| `--include-deleted` | bool | false | Also use scenes a `--refresh` marked as removed from the site (skipped by default) |
| `--from-performer` | []string | _(none)_ | Only use scenes featuring these performers. Repeatable |
| `--from-creator` | []string | _(none)_ | Only use scenes from this creator's storefronts, as defined in `creators.d`. Repeatable |
| `--creators-dir` | string | _(from config)_ | Directory of creator YAML files |
| `--torrents` | []string | _(none)_ | Use the metadata in `.torrent` files instead of FSS scenes: a folder, searched recursively, or one file. Repeatable. With `--json`, `--dir` or `--db`, the scenes there are preferred and the torrents complete them. Only empty fields are filled (see [Importing from torrents](#importing-from-torrents)) |
| `--db-torrents` | bool | `false` | With `--db`, use the torrent data that `fss import --torrents` stored there, as `--torrents` would (see [Torrent data in the database](#torrent-data-in-the-database)) |
| `--torrent-new-tags` | bool | `false` | With `--torrents` or `--db-torrents`, create the torrent tags Stash does not have. By default they are left out |
| `--tag` | string | `fss_import` | Import marker tag applied to every matched scene |
| `--resolution-tags` | bool | from config | Add resolution tags (`4K Available`, `Full HD Available`, `HD Available`) |
| `--organized` | bool | `false` | Set the organized flag on imported scenes |
| `--include-stashbox` | bool | `false` | Also process scenes that already have StashDB data |
| `--stashbox-tag` | string | `fss_stashbox_override` | Tag applied to modified StashDB scenes for tracking |
| `--cover` | bool | `false` | Download and set cover image from FSS thumbnail (also implicitly enabled when `cover` is in `--fields`) |
| `--cover-allow-private` | bool | `false` | Allow cover URLs that resolve to private/loopback IPs (for personal media servers) |
| `--fields` | []string | _(all)_ | Only update these fields: `title`,`details`,`date`,`urls`,`tags`,`performers`,`studio`,`cover`,`organized` |
| `--apply` | bool | `false` | Actually write changes to Stash |
| `--save-plan` | string | _(none)_ | Also save the outcome of this dry run to a file, to be applied with `--apply-plan` (see [Saved plans](#saved-plans)). Not with `--apply` |
| `--apply-plan` | string | _(none)_ | Work from a file written by `--save-plan` instead of matching again. Shows what would be done, and does it with `--apply` |
| `--only` | []string | _(none)_ | With `--apply-plan`, only these entries: the IDs that the saving run shows, separated by commas |
| `--performer` | string | _(none)_ | Filter Stash scenes by performer name |
| `--studio` | string | _(none)_ | Filter Stash scenes by studio name |
| `--filter` | string | _(none)_ | Filter Stash scenes by substring in file path |
| `--top` | int | `0` | Limit number of Stash scenes to process; 0 = all |

## Listing unmatched scenes

```bash
fss stash unmatched
fss stash unmatched --performer "Jane Eyre"
fss stash unmatched --studio "Some Studio"
fss stash unmatched --filter "glamourSpanking"
fss stash unmatched --top 50 --offset 100               # the third page of 50
fss stash unmatched --top 0 --format json               # all of them, for a script
```

Lists scenes in Stash with `stash_id_count == 0` (no StashDB metadata), ordered by path. Output is a table with ID, filename, title, and performers. With `--offset`, only the pages of Stash's list that are needed are read. The MCP server offers the same list as `stash_unmatched`; see [mcp.md](mcp.md), also for letting an assistant import and undo imports.

## Importing metadata

```bash
# Dry-run — shows what would change, writes nothing
fss stash import --dir ./data

# Apply changes
fss stash import --dir ./data --apply

# Load specific JSON files instead of a directory
fss stash import --json studio-a.json --json studio-b.json --apply

# Import with cover images from FSS thumbnails
fss stash import --dir ./data --cover --apply

# Filter by performer and add resolution tags
fss stash import --dir ./data --performer "Jane Eyre" --resolution-tags --apply

# Only update tags, URLs, and date (only if earlier)
fss stash import --dir ./data --fields tags,urls,date --apply

# Only add tags and URLs, leave everything else untouched
fss stash import --dir ./data --fields tags,urls --apply

# Only process the first 50 Stash scenes (useful for testing)
fss stash import --dir ./data --top 50
```

**Choosing a source:** `--dir` loads every `*.json` file in a directory and pools all studios into one index — what you want when you've scraped a performer from multiple sites (e.g. ManyVids + Clips4Sale) and want cross-site merging. `--json` narrows that to specific files. `--db` reads the SQLite store, pooling every tracked studio the same way.

With **nothing specified**, the configured `out_dir` is scanned for JSON — a `db:` entry in your config does not change that, since it describes where `fss scrape` writes rather than where this command reads. Pass `--db` explicitly to use the database. Every run prints the source it resolved to.

To narrow the pool without splitting files, use `--from-studio` / `--from-performer` — these work on any source, including `--dir`.

**`--fields`:** By default, all detected changes are applied. Pass `--fields` with a comma-separated list to restrict which fields are updated. Unselected fields are left untouched in Stash, and changes to unselected fields are hidden from dry-run output. For example, `--fields date,tags,urls` will only update the release date (which already uses earliest-date logic, so it only changes when a earlier date is found), add new tags, and add new URLs — title, details, performers, studio, and cover are left as-is.

**Dry-run preview of new entities:** at the end of a dry-run, FSS prints a deduplicated, alphabetically-sorted list of every tag, performer, and studio that would be *created* in Stash on `--apply` (i.e. doesn't yet exist by name or alias). This catches the "fresh Stash silently grows 80 new tags" surprise. Existence checks are cached across scenes — the same tag is never queried twice. Example tail of a dry-run:

```
Would create on apply:
  + tag       "4K Available"
  + tag       "Female Domination"
  + performer "New Performer Name"
  + studio    "Some Studio"

Dry-run: 12 would match, 38 already up-to-date, 5 skipped, 0 ambiguous
```

## Saved plans

`--save-plan` keeps the outcome of a dry run, and `--apply-plan` writes exactly that, without matching again:

```bash
fss stash import --save-plan plan.json
fss stash import --apply-plan plan.json --only 42,87 --apply
```

The IDs for `--only` are those of the Stash scenes. FSS reads each scene again before it writes. If someone changed a field that the plan is about, the scene is skipped and listed as `CHANGED`. `fss stash revert` works as after a direct import. The rules are in [usage.md](usage.md#saved-plans).

If a scene had no stored cover when the plan was saved, its cover is set as long as there is still none. So a cover that could not be fetched is tried again when you apply the plan again. If the scene had a cover, Stash cannot tell whether it is still the old one. The new one is then set only if the scene was not edited since the plan was made, and a failed one is not tried again: the scene is listed as `APPLIED` with a note, and you need a new plan.

## Importing from torrents

`--torrents` fills in scenes from the `.torrent` files the videos came from, instead of from scraped scenes or [together with them](#together-with-scraped-scenes).

```bash
# Dry run: what would be written
fss stash import --torrents /path/to/torrents

# Write it, with covers
fss stash import --torrents /path/to/torrents --cover --apply

# Also create the tags Stash does not have
fss stash import --torrents /path/to/torrents --torrent-new-tags --apply
```

What is read from a torrent, how packs are handled and what is never stored or printed is described in [identify.md](identify.md#torrents). FSS does not contact a tracker. This section covers what is different on a server.

### Only empty fields are filled

Nothing that is already in Stash is replaced. Just before writing, FSS reads the scene again, so a field you filled in during the run is kept too.

| Field | Filled when |
|-------|-------------|
| Title | It is empty, or is only the name of the scene's file |
| Details, date, studio | It is empty |
| Performers | The scene has none |
| Tags | The scene has none, apart from the import marker and the StashDB override tag |
| Cover | With `--cover` or `cover` in `--fields`, and Stash has no cover for the scene |

**Covers Stash generated count as covers.** If Stash made a cover from the video, the torrent's cover is not used, and the output says `cover kept: there already is one`.

**Short descriptions are left out.** A text of fewer than 12 words that does not stand under a heading such as "Description" is not used as details.

The import marker (`--tag`) is added only to a scene that gets something else as well.

### Tags, performers and studios

- **Tags that Stash does not have are left out**, and the closing lines of the output list them. Aliases count as having the tag. `--torrent-new-tags` creates the missing ones instead. The import marker is created in any case, when the first scene needs it.
- **Performers** are compared with the names and aliases in Stash. An alias links the existing performer. A name or alias that two performers share is listed as `ambiguous performers, not written`. A performer with "Ignore Auto Tag" set is only listed as possible, and so is one with a disambiguation, because the name alone does not say which person is meant. If only the spaces differ (`Mary Jane Doe` and `MaryJane Doe`), the existing performer is used. A certain name that Stash does not have is created.
- **A name that may be an ordinary phrase is only listed as possible.** When only Stash says that some words are a performer, the title has to use them as a name. An alias `Scarlet Thread` is not taken from the title "The Scarlet Thread", and a one-word alias such as `Angel` counts only among the performers before the title, not as a tag. [identify.md](identify.md#performers-from-stash-or-cove) has the rules.
- **A performer's name is never written as a tag**, also when the performer is only possible or ambiguous.
- **Studios** are found by name or alias, with case, spaces and punctuation ignored, so `QuillFeather` finds `Quill Feather`. A name that fits several studios is not written. A studio in the torrent's title that Stash does not have is created. **A studio known only from a site tag** (`quillfeather.com`) **is never created**; it is used only if Stash already has it.

The dry run lists everything that `--apply` would create. Two spellings of one name are listed once.

FSS reads all performers and studios before it starts. If Stash lists fewer of them than it counts, FSS reads the list once more, and then stops with an error, because a missing performer would be created again.

### How a scene is matched

Every file of a scene is compared, not only the primary one. If its files match torrents that disagree, the scene is `AMBIGUOUS`.

| Method | Condition |
|--------|-----------|
| `EXACT` | A file in the torrent has the same name and the same size |
| `PIECE` | The size is the same but the name is not. FSS can read the video on this machine, and a piece of it agrees with the checksum in the torrent |
| `SIZE` | The size is the same but the name is not, and FSS cannot read the video here. Something else has to confirm it, as described below |

So a renamed file is accepted in two cases. FSS opens a path that Stash reports only if a file of the same size exists at that path on the machine where `fss` runs; network addresses such as `\\server\share` are never opened, and on Windows only paths with a drive letter are. If it can open the file, only the checksum decides.

If Stash runs elsewhere, for example in a container with other paths, FSS accepts the file by `SIZE` only when exactly one file in all the torrents has that size, and one of these holds:

- The length in Stash agrees with the length in the torrent's description, within 2 seconds, or within 60 seconds if the description gives only minutes. If the two lengths differ, the file is refused.
- One of them is unknown, and the file's name has a performer of the torrent and at least two words and half of the words of its title.

A length such as `1:06` is not used, because it may mean hours or minutes. `45:10`, `1:06:00` and `66 min` are clear.

Otherwise the scene is `UNVERIFIED`, and nothing is written.

### Together with scraped scenes

Name a source of scraped scenes to prefer the shop's data and let the torrents complete it:

```bash
fss stash import --torrents /path/to/torrents --json studio.json
fss stash import --torrents /path/to/torrents --db --from-studio "Quill Feather" --apply
```

How a torrent and a scraped scene are joined, and when a scraped scene is refused, is described in [identify.md](identify.md#together-with-scraped-scenes). In short: a scraped value wins over the torrent's. A scraped scene with another length, date or other performers is not used, and one whose title is only part of the file name needs a length that agrees. If several scraped scenes could be meant, nothing is written. The file name looked up is that of the scene's primary file, and its length is the one Stash reports.

On a server these rules are added:

- **The run still only fills empty fields**, with scraped data too. That is stricter than an import without `--torrents`, which replaces a title or an earlier date and adds to the lists. A scene without a torrent, shown as `STORED`, is treated in the same way. For the usual import, run it without `--torrents`.
- **URLs** come only from scraped scenes, and are added if the scene has none.
- **Scraped tags that Stash does not have are created**, as in an import without `--torrents`; `--torrent-new-tags` is only about the torrents' tags. Categories are written as tags, and `--resolution-tags` works for scenes that have no tags of their own.
- **Performers of scraped scenes** are compared with Stash by the rules above, so an ambiguous one is listed and not written.
- A scene the torrents leave `UNVERIFIED` gets the scraped data alone if a scraped scene fits its file name.

Only a source you name with `--json`, `--dir` or `--db` is read, never the configured `out_dir` or database. With `--dir`, the changelog is written to that directory, so pass the same `--dir` to `fss stash revert`.

### Torrent data in the database

`fss import --torrents` keeps the metadata of torrents in the database, so the `.torrent` files are no longer needed (see [usage.md](usage.md#keeping-the-metadata-of-torrents)). `--db-torrents` uses it:

```bash
fss import --db --torrents /path/to/torrents
fss stash import --db --db-torrents            # dry run
fss stash import --db --db-torrents --apply
```

The run then follows the rules of this section: scraped scenes in the database are preferred, only empty fields are filled, and every change is recorded in the changelog. A database without torrent data is an error.

**An import with `--db` alone ignores the stored torrent data.** Such an import replaces titles and earlier dates, while torrent data may only fill gaps, so FSS uses it only when you ask.

The data has no checksums, so a renamed file is never matched by `PIECE`, only by `SIZE` with the evidence above. With `--torrents` as well, the files and the stored torrents count as one collection.

### Other flags

`--from-studio`, `--from-performer`, `--from-creator`, `--creators-dir` and `--include-deleted` need `--json`, `--dir` or `--db`. `--resolution-tags` has no effect with torrents alone. `--fields`, `--top`, `--studio`, `--performer`, `--filter` and `--include-stashbox` work as usual; with `--include-stashbox`, a scene that has StashDB data also gets only its empty fields filled.

An `--apply` run records every scene it changes in the changelog, with or without StashDB data, so [`fss stash revert`](#reverting-an-import) can undo it. A cover is the exception: revert does not remove it, and a scene that got nothing but a cover is not recorded. The output and the changelog show a cover link without its query, which may hold a token.

## Scene sources and filters

Scenes can come from JSON files or the SQLite store; see
[Scene sources](usage.md#scene-sources-fss-stash-import-fss-identify-fss-compare-fss-creators-suggest) for the
precedence rules and how `--from-studio` resolves. A `db:` entry in config does
not change where `stash import` reads: it is the default for `scrape` only, and
the database is read when you pass `--db`.

**`--from-*` and `--studio`/`--performer` are different filters.**
`--from-studio`/`--from-performer` narrow the **FSS metadata** used for matching.
`--studio`/`--performer` narrow which **Stash scenes** are queried. They apply to
opposite sides of the match, and combine as AND — a scene is updated only if it
passes both.

One consequence worth knowing: `--from-studio` does not reduce how many Stash
scenes are walked, so restricting the metadata to one sub-brand will report
everything else as `unmatched`. Pair it with `--studio`/`--filter` if you want a
quiet run.

`--studio` and `--performer` are matched by Stash **exactly**. A name Stash does
not have is now an error naming the value, rather than a run that finds zero
scenes and exits 0.

## Matching strategy

FSS matches Stash scenes to FSS scenes by comparing each Stash scene's filename (minus extension) against FSS scene titles. Both sides are normalized: camelCase boundaries split into words (e.g. `SunnyDayAtTheBeach` → `sunny day at the beach`), format suffixes stripped (e.g. `(FULL HD)`, `(mp4)`, `(mov)`), lowercased, accents on Latin letters folded (`é` → `e`), non-alphanumeric characters replaced with spaces, trimmed. Letters and combining marks of other scripts are kept as they are (Japanese voiced kana, Cyrillic `й`, Thai and Indic vowel signs).

**Multi-pass matching** — returns the first hit:

1. **Primary index** — match normalized filename against normalized titles:
   - Exact match (filename == title)
   - Substring match: all title words present in filename as whole words, and title covers >=50% of filename words
2. **Sanitized index** — strip noise words (e.g. "step") from both filename and titles, then retry exact + substring. This handles cases where studios add "step-" prefixes that aren't in the filename.
3. **Trailing-number index** — strip the last numeric token from both filename and titles, then retry exact + substring with **no word-count minimum**. This pass **only fires when the Stash file has a known duration**, since duration is the sole guard against false positives. Designed for sites like SpankingGlamour where FSS titles use a per-performer sequence number (`Hester Prynne 1`) but the filename uses a site-wide episode number (`[SpankingGlamour] - Hester Prynne - 044.mp4`) — different numbering systems that passes 1–2 can never reconcile. Dropping the word-count minimum also lets single-word performer names like `Marsha` match.

**Duration filtering:** When the file's duration is known, candidates where the FSS scene duration differs by more than `max(10% of file duration, 30 seconds)` are rejected. This reduces false positives when multiple scenes have similar titles. In pass 3, duration is required on both sides: without a file duration the pass is skipped entirely, and an FSS scene with no duration is never matched by it (passes 1–2 still accept scenes with an unknown duration).

**Word order:** A substring match accepts the title's words in any order only when a known runtime on both sides agrees. When either runtime is unknown, the title must appear in the filename as one unbroken phrase.

**Sequence numbers:** In every pass, a scene is rejected when its title and the filename number the same thing differently: `Day 1` never matches `Day 2`. This covers `part`/`pt`, `vol`/`volume`, `chapter`, `day`, `night` and `week`, ignoring leading zeros and dates in the filename. A filename that is the whole title with another trailing number (`Garden Party 3` and `Garden Party 2`) is rejected too, so a per-performer sequence is reconciled in pass 3 only when the filename has something else in it, such as a site name.

**Disambiguation:** When multiple distinct titles match as substrings, the longest (most specific) title wins. If two titles tie in length, the match is flagged as ambiguous and skipped. The same holds when a substring hit yields several scenes that conflict on date (more than 36h) or duration: they are different scenes sharing a title, so the match is ambiguous rather than merged. Scenes carrying different IDs for the same `ExternalIDs` source (e.g. `stashdb`) are always different; equal IDs always agree.

**The same work in a second store:** creators often put a clip into another store months later. Scenes with one title and dates further apart are therefore still merged when they come from different stores, have a performer in common and are equally long, to within 2 seconds. A store that gives whole minutes rounds up, so `16:00` also fits `15:53`, but then the dates may be at most 180 days apart. The scene gets the links of all stores and the earliest date. Two listings of one store are never merged this way.

**Thumbnails:** when merging, the first thumbnail whose signed URL has not expired wins over an expired one from an earlier site.

**Performance:** The index uses a rarest-word inverted lookup — each title is filed under its least-frequent word — so the subset check runs against a small bucket rather than scanning all titles on every match.

Match confidence levels:

| Level | Meaning |
|-------|---------|
| **EXACT** | Normalized filename equals normalized title |
| **SUBSTR** | All title words are present in the filename. When multiple titles match, the longest (most specific) wins |
| **AMBIGUOUS** | Several scenes fit equally well — skipped. The first five are listed below it. If they are one work in several stores that could not be merged, limit the import to one store with `--from-studio <url>`; the links of the others are then not added |
| **SKIP** | No match found |

Dry-run output shows the confidence level for each match so you can verify before applying.

## Cross-site merging

When the same scene title appears in multiple FSS JSON files (e.g. scraped from both ManyVids and Clips4Sale), FSS merges them:

| Field | Strategy |
|-------|----------|
| URLs | Union of all site URLs |
| Date | Earliest non-zero date across all FSS sources AND the existing Stash date |
| Title | First non-empty, preferring one the store has not censored with asterisks. A censored title never replaces an uncensored one already on the scene |
| Description | Longest non-empty; runs of 3+ spaces are converted to newlines |
| Cover image | First available thumbnail URL; downloaded and pushed as base64 (only when `--cover` is passed) |
| Performers | Union (deduplicated case- and whitespace-insensitively; the first site's spelling is kept) |
| Tags | Union (deduplicated case- and whitespace-insensitively; the first site's spelling is kept) |
| Categories | Union, deduplicated the same way |
| Duration | Maximum |
| Resolution | Highest available |

Format suffix stripping means that Clips4Sale scenes listed as separate formats (e.g. `"Title (FULL HD)"`, `"Title (mp4)"`, `"Title (mov)"`) are merged together, combining tags from all versions.

### Name whitespace

Performer, tag, category and studio names are trimmed before deduplication, and entries
that trim to nothing are dropped.

Some site APIs return names with stray whitespace — Aylo serves some performer
names with a trailing space, such as `"Irene Adler "` — and every step here compares
these strings exactly. Untrimmed, the same
performer arriving from two sites survives as two entries, and because `import` looks
performers, tags and studios up in Stash **by name**, `--apply` creates a duplicate
performer instead of matching the existing one.

Trimming happens during the merge rather than only in the scrapers, so catalogues already
written to disk are repaired without a re-scrape.

Case is folded for deduplication only. Performer, tag and category names that differ
only in case or spacing (`JOI` and `joi`) are one entry, and the first contributing
site's spelling is the one written to Stash. Keeping both spellings was tried and
dropped: `import` looks entities up in Stash by exact name, so it created two Stash
entities for one performer or tag. The dry run records where each field came from
(`~ field: kept <site>, dropped <site: value>`). Matching, `--from-studio` filtering
and merging all use the same key (`match.NormalizeName`), so they agree.

## Cover image fetching

Cover updates are opt-in (they're expensive and replace existing covers). Two equivalent ways to enable them:

- `--cover` — the original toggle.
- `--fields cover` — listing `cover` explicitly in the field allowlist also implicitly enables it. So `--fields tags,urls,cover --apply` works without needing `--cover` too.

The reverse (`--cover --fields title`) still skips cover, because `--fields` is a hard allowlist.

When enabled, FSS downloads each scene's `thumbnail` URL from the FSS JSON and pushes it to Stash as base64. To prevent SSRF when importing third-party JSON dumps, the URL is validated:

- Scheme must be `http` or `https`. `file://`, `gopher://`, `data:`, etc. are rejected.
- Host must not resolve to a non-public address: the IANA special-purpose ranges (RFC1918, loopback, link-local, CGNAT `100.64.0.0/10`, benchmarking, multicast, reserved, ULA, IPv4-mapped/compatible/translated forms, and the newer documentation and discard ranges). NAT64 addresses (`64:ff9b::/96`, `64:ff9b:1::/48`) are judged by the IPv4 address embedded in their last 32 bits, so DNS64 networks work while `64:ff9b::7f00:1` stays blocked. The check runs again on the address actually dialled, and on every redirect hop, so redirects and DNS rebinding cannot reach those ranges either. A policy refusal is never retried. This stops a malicious JSON from coercing FSS to fetch from `localhost`, cloud metadata services (`169.254.169.254`), or your internal network.
- Response body is capped at 10 MiB and must sniff as JPEG, PNG, WebP, GIF or AVIF (the stored type is always the sniffed one, never the server header). A bad cover is reported as a cover failure and skipped; the scene update still goes ahead. The same rules apply to `identify --poster`.

If you legitimately host cover images on your own LAN (e.g. a media server at `192.168.1.50`), pass `--cover-allow-private` to bypass the IP check. The scheme and size cap still apply.

> Note: your local Stash URL (`--url http://localhost:9999`) is *not* affected by these checks — they apply only to the cover image fetch, not to the GraphQL endpoint.

## Tags

Every matched scene receives:

1. **Import marker tag** — `fss_import` by default (configurable via `--tag`). Applied to all imported scenes. FSS creates it when the first scene needs it, so a run that changes nothing leaves no new tag in Stash. If every update fails, FSS deletes the tag it created, unless something else uses or changed it by then, or Stash does not say. If it cannot be created, the run stops before any scene is changed.
2. **FSS scene tags** — all tags and categories from the merged FSS scene, created in Stash if they don't exist.
3. **Resolution tag** (when `--resolution-tags` is set) — only the single highest applicable tag is added:
   - `4K Available` if width >= 3840
   - `Full HD Available` if width >= 1920 (and < 3840)
   - `HD Available` if width >= 1280 (and < 1920)

All tags are **additive** — existing Stash tags are never removed. Tag names are resolved against Stash aliases — e.g., if "Female Domination" is an alias for "Femdom" in your Stash instance, the existing "Femdom" tag is used instead of creating a duplicate.

## Failure handling in apply mode

When `--apply` runs, per-scene operations can fail in these ways:

- **Update failed:** the underlying `sceneUpdate` GraphQL mutation errored — nothing was written for that scene. Counted as `failed` in the summary.
- **Partial:** the scene was updated, but one or more `EnsureTag` / `EnsurePerformer` / `EnsureStudio` calls, the cover image download, or adding the tags, performers or URLs to the scene failed. The scene has the fields that did succeed; missing pieces are reported, each failed add naming only the tags, performers or URLs that call was adding. A tag or performer created for the scene and then not attached stays in Stash, and its failure line says so. Counted as `partial`.

A run with `--apply` that ends with at least one `partial` or `failed` scene exits 1 (in `--format json`, `ok` is `false` with `error.code: "error"`, and `result` is still filled in). Every scene is still processed first, the output and per-scene statuses are unchanged, and the changelog still records what was added. A dry run is unaffected. An interrupted run (Ctrl-C) exits 3, also when a scene failed before; see [Exit codes](usage.md#exit-codes).

After the loop a grouped failure summary is written to **stderr** (so it stays out of the way of pipes). Each scene appears once with a list of which operations failed and why:

```
Failures (3 operations across 2 scenes):
  scene 42 (mom-fucks-daughters-ex.mp4):
    - tag "Female Domination": stash api: timeout reading from upstream
    - performer "Jane Eyre": alias collision
  scene 87 (joi-countdown.mp4):
    - cover "https://cdn.example/cover.jpg": rejecting cover URL: host "cdn.example" is a private/loopback IP
```

The final stats line includes both new counters:

```
Done: 102 matched, 100 updated, 2 partial, 0 failed, 38 already up-to-date, 5 skipped, 0 ambiguous
```

Re-running the import after fixing the underlying issue (e.g. transient Stash hiccup) will reach those scenes again because `buildChanges` still detects the missing fields.

## StashDB override tracking

By default, scenes with existing StashDB metadata are skipped entirely. Pass `--include-stashbox` to also process them.

A scene with StashDB data that `--include-stashbox` modifies is tagged with `fss_stashbox_override` (configurable via `--stashbox-tag`), so you can filter for it in Stash's UI.

## Changelog

An import with `--apply` records every scene it changes, with or without StashDB data, so that [`fss stash revert`](#reverting-an-import) can undo it. A scene that gets nothing but a cover is not recorded, since revert cannot take a cover away. fss 1.37 and older recorded only scenes with StashDB data.

A JSON entry is appended to `fss-stashbox-changelog.json` in the `--dir` directory (or `out_dir` from config, default `.`), recording:

- Which Stash scene was modified
- Which FSS scene it was matched to
- What fields changed and their before/after values, with the full previous details in `from_full`

The changelog location is resolved **independently of where scenes came from**, so `--db` does not move it: `fss stash revert` still finds it in the same place.

Entries are only ever added, so the history of several imports accumulates. While an import runs, it keeps a journal beside the changelog, `fss-stashbox-changelog.json.journal`. Each scene is written there before it is changed, and again with what really landed. At the end of the run the entries move into the changelog in one atomic replace, and the journal disappears. Both files are guarded by a lock file (`fss-stashbox-changelog.json.lock`), so concurrent imports do not lose each other's entries.

- **An import that is killed** can still be undone. `fss stash revert` reads the journal too, and the next import moves its entries. For the scene that was being changed at that moment, and for one whose outcome could not be found out, the entry holds what was planned and is marked `"interrupted": true`. Reverting it undoes the part that landed.
- **If the journal cannot be written,** for example because the disk is full, the next scene is not touched, the import stops and the command exits non-zero.

Every rewrite keeps every field and value of every entry, including fields it does not understand, so a field a newer fss added survives a later import or revert. Only the formatting can change: the file is re-indented, `<`, `>` and `&` inside strings are written as the JSON escapes `\u003c`, `\u003e` and `\u0026`, and the entry `revert` stamps has its keys written in alphabetical order. **An older fss does not:** builds before the `reverted_at` marker read each entry into a fixed structure and write that back, which drops `reverted_at` (and any other field they do not know) from every entry whenever they append to or rewrite the changelog. Do not run an older fss against a changelog a newer one has touched; if you do, `revert` may apply an entry again.

Tags, performers and URLs are added to the scene with Stash's add-only calls, after the scalar fields (title, details, date, studio, organized, cover) are written in one update. Anything you added in Stash since the scan stays, because the import never sends the scene's full lists. The cost is that the two steps are not atomic: if an add fails, the scalar fields are already written, the scene is reported as partial, and the tags, performers or URLs that failed are not recorded in the changelog. If the scalar update times out or the connection drops, fss reads the scene back: when Stash applied it the import carries on, when it verifiably did not, the tags, performers and studio created for that scene are deleted, and when the read-back also fails nothing is deleted and the error lists what was left in Stash. After Ctrl-C, Stash may still be working on the update, so fss reads the scene again for about 3 seconds. If nothing has changed by then, the outcome is reported as unknown and nothing is deleted. Only fields the update actually changes count as evidence: an update that set the title to the title the scene already had, plus a new cover, has nothing to compare, so its outcome is reported unknown rather than applied.

The changelog records only what this import put on the scene. Just before the adds, fss reads the scene again and leaves out every URL, tag and performer it already has, so one you added in Stash since the scan is neither sent nor recorded, and `revert` cannot remove it. An add that fails without a definite answer from Stash (a timeout, a dropped connection, or Ctrl-C) is settled by reading the scene back, even after Ctrl-C: what is on the scene then is recorded, the rest is reported as failed. After Ctrl-C it is read for up to about 3 seconds, and the outcome of the rest is unknown. If that read-back fails too, nothing from that add is recorded and the failure says the outcome is unknown. If the read before the adds fails, nothing is added and the scene is partial. What remains is a short window: something you add in Stash between that read and the add (or, for an add settled by a read-back, before the read-back), and which the import was also adding, is recorded as the import's.

Names are compared the way Stash resolves them: case- and whitespace-insensitively, and tags also through aliases. A scene that already has `JOI` is not "missing" `joi`, so it is reported up to date, gets no new changelog entry, and `revert` can never strip a tag or performer the scene had before the import. Tag and performer entries record the Stash entity IDs actually added (`added_ids`), with `added` holding the name each was added under, position for position; `urls.added` likewise holds only the URLs actually added. Entries written before this pairing list the planned names in `added`, in no particular relation to `added_ids`. Studio entries record the previous studio (`from_id`), and a studio that could not be looked up or created is not recorded, since nothing was written for it. A tag and a category of the same name are listed once. Scene filenames come from the `basename` Stash reports, so a Windows Stash server's paths match on a Linux or macOS fss.

Example entry:

```json
{
  "stash_scene_id": "42",
  "timestamp": "2026-04-23T12:00:00Z",
  "filename": "scene.mp4",
  "matched_to": "Fostering the Bully",
  "changes": {
    "date": { "from": "2026-02-01", "to": "2026-01-01" },
    "urls": { "added": ["https://manyvids.com/..."] },
    "tags": { "added": ["JOI", "4K Available"], "added_ids": ["12", "40"] },
    "studio": { "from": "Old Studio", "to": "Acme", "from_id": "9" }
  }
}
```

## Reverting an import

`fss stash revert <scene-id>` undoes a previous import using the changelog. Like `import`, it's dry-run by default — pass `--apply` to actually write.

```bash
# Show what would be reverted for scene 42
fss stash revert 42

# Actually undo the most recent changelog entry for scenes 42 and 87
fss stash revert 42 87 --apply

# Undo every entry for scene 42 (e.g. multiple imports re-applied to it)
fss stash revert 42 --all --apply

# Only revert tags and URLs, leave the title/date alone
fss stash revert 42 --fields tags,urls --apply
```

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--dir` | string | config `out_dir` | Directory containing `fss-stashbox-changelog.json` |
| `--apply` | bool | `false` | Actually write changes (default is dry-run) |
| `--all` | bool | `false` | Revert every changelog entry for each scene; default reverts only the most recent, passing over one that changed only the cover |
| `--force` | bool | `false` | Revert even if the scene's files no longer include the filename recorded in the changelog, and also fields that were changed since the import |
| `--fields` | []string | _(all revertable)_ | Restrict to these fields: `title`, `details`, `date`, `urls`, `tags`, `performers`, `studio`, `organized` |

**What can be reverted (and what can't):**

| Field | Revertable? | How |
|-------|-------------|-----|
| `title` | ✓ | Restored to the original value recorded in the changelog |
| `date` | ✓ | Restored to the original value |
| `urls` | ✓ | The URLs added by the import are removed one by one; URLs you added manually stay |
| `tags` | ✓ | Tags added by the import are removed by recorded ID, once the ID is checked to still name a recorded tag (older changelogs without IDs: by name, case-insensitive and through aliases) |
| `performers` | ✓ | Performers added by the import are removed by recorded ID, checked the same way (older changelogs without IDs: by name) |
| `studio` | ✓ | The previous studio is restored by recorded ID, once the ID is checked to still name it. A scene that had no studio has its studio cleared |
| `organized` | ✓ | Set back to unorganized |
| `details` | ✓ | Restored in full. An import by fss 1.37 or older recorded only a shortened preview, so its details can't be restored: skipped with a warning. |
| `cover` | ✗ | The original cover URL was never recorded. Skipped with a warning. A cover added by a `--torrents` import stays on the scene. |

A list or field that the revert empties (the last URL, tag or performer; a title or date that was empty or only spaces before) is genuinely emptied. If a recorded tag or performer was deleted in Stash since the import, there is nothing to remove. With `--all`, if re-reading the scene after one entry fails, the remaining older entries for that scene are not applied against stale state and the run exits non-zero. A revert never adds anything — only sets/restores values and removes additions.

**Later edits stay.** A title, date, details or studio that is neither what the import wrote nor what was there before was changed by someone since. It is left as it is and printed as `not reverted: ...`; the rest of the entry is reverted, the entry is counted as failed (the run exits non-zero) and is not stamped `reverted_at`. `--force` puts back the old value anyway. For the details of an import by fss 1.37 or older, only a change in the first 57 characters is noticed.

**Same scene check.** Entries are keyed by Stash scene ID, which a rebuilt database or a second Stash instance can reuse for a different video. Before writing, revert compares the filename recorded in the entry with the basenames of all the scene's files; on a mismatch that entry is skipped with a message, counted as failed (so the run exits non-zero), and nothing is written. `--force` reverts it anyway. Entries with no recorded filename cannot be checked and proceed.

The filename check does not notice the *same* file in a rebuilt or mirrored database: the scene matches, but the recorded tag, performer and studio IDs may now belong to other entities, or to none. So with `--apply`, each recorded ID is looked up first and used only if that entity's name, or one of its aliases, is still one of the names the entry recorded (case ignored). One that is not is left alone and printed as `not reverted: ...`; the rest of the entry is still reverted, the entry is counted as failed (the run exits non-zero) and is not stamped `reverted_at`. A recorded tag or performer that no longer exists has nothing to remove: it is printed as a `note:` and does not fail the entry. A recorded previous studio that no longer exists is not restored, and is reported and counted like a mismatch. Title, date, organized and URLs carry no IDs, so in such a database they rest on the filename check alone, and older entries without IDs are still matched by name. The dry run makes none of these lookups, so its plan lists the recorded IDs unchecked.

**Reverted marker.** An entry that was fully applied (no `--fields` filter) is stamped `reverted_at` in the changelog. A later `revert` skips it with a note, and `--all` skips every stamped entry, so a second run cannot undo an import twice. A `--fields` revert does not stamp, because the rest of the entry is still unreverted. The marker is an optional field; builds older than it ignore it and drop it when they rewrite the changelog (see above).

Re-running revert after a manual fix is safe; if the previous values are already in place, the corresponding changes simply don't apply.

