# Your library against the stores

`fss catalog` compares two things: what the stores published, from the scenes you have
scraped, and what your Stash or Cove library holds. It answers three questions:

- [`fss catalog gaps`](#gaps): what did this creator publish that I do not have?
- [`fss catalog dates`](#dates): which of my videos carry a later date than a store gives?
- [`fss catalog stores`](#stores): which stores should I scrape for the performers whose
  videos still lack metadata?

All three only read. They change nothing on the server, in the database or on disk, they
fetch no page from a store, and they ask no metadata server such as StashDB. The MCP server
offers them as `catalog_gaps`, `catalog_date_check` and `find_stores`; see [mcp.md](mcp.md).

```bash
fss catalog gaps --from-creator "Jane Roe"
fss catalog gaps --from-creator "Jane Roe" --not-linked     # owned, but without metadata
fss catalog dates --from-performer "Jane Roe" --in cove
fss catalog stores --min-videos 50
```

## What the commands share

**Which library.** `--in stash` or `--in cove`. It can be left out when the config file sets
only one of the two. The address and the key come from the config file or the environment, as
for the imports ([stash.md](stash.md), [cove.md](cove.md)).

**Which scenes.** The shared [scene sources](usage.md#scene-sources-fss-stash-import-fss-identify-fss-compare-fss-creators-suggest):
the JSON files in `out_dir`, or the database with `--db`. Listings marked as removed are always
read, so there is no `--include-deleted`.

**How much.** `--limit` (default 50, 0 for all) and `--offset`. The counts always cover
everything.

**Which videos are read.** When the server knows the name in `--from-performer`,
`--from-studio` or `--from-creator` (as a performer, else as a studio, aliases of the creator
included), only its videos are read. Otherwise the whole library is. A video without that
performer or studio is then not seen, and its work looks missing. The result says when this
can be the case, and `--whole-library` reads everything.

## Gaps

```bash
fss catalog gaps --from-studio "Example Studio" --bucket missing --limit 0
```

`--from-studio`, `--from-performer` or `--from-creator` is required. A work that several
stores list counts once, with all its listings, their prices and dates. Each is in one bucket:

| Bucket | Meaning |
|---|---|
| `missing` | Not in the library, and at least one store still lists it |
| `gone` | Not in the library, and every listing is marked as removed |
| `uncertain` | A video may be this work, or may not. The reason and the candidates are given |
| `local_only` | A video in the library that fits no known listing |
| `owned` | A video in the library is this work |

`--bucket` lists only some of them. `--not-linked` lists the owned works none of whose videos
has an entry on a metadata server.

**The list is only as good as the catalogue.** The result shows when each store was last
scraped. It warns about a store that was never scraped, whose last scrape was cut off (or is
running now), or whose last scrape failed.

**Gone is what the store recorded, not a guess.** Only `fss scrape --refresh` marks a listing
as removed, and a `--full` scrape drops it, so it is no longer known at all. A store that is
only scraped incrementally never shows a removal.

**`local_only` needs a scope the server understands.** It is not computed when the scope is the
address of a store, a performer within certain stores, or a name the server does not have. The
result then says why.

## Dates

```bash
fss catalog dates --from-creator "Jane Roe"
fss catalog dates --status no_date --limit 0
```

A video is `later` when its date is after the earliest date any store gives for the same work,
and `no_date` when it has none and a store does. Every store's date is listed as evidence. The
scope can be left out, which compares the whole library with everything scraped.

- Dates are compared as days in UTC. One day of difference is only counted, as time zones
  explain it; `--one-day` lists those too.
- Cove can hold only a year, or a year and a month. Such a date is late only when all of the
  days it can mean are.
- A listing without a date is no evidence, and neither is a date in 1970 or before.
- A video whose match is uncertain is counted and not compared.
- One store can have several listings of a work, such as two formats. If the video carries the
  address of one, only that one counts for this store. The other stores count as usual.

A store's date is when the clip appeared there. The earliest one known to you can still be later
than the real release, if an older store was never scraped.

## Stores

```bash
fss catalog stores
fss catalog stores --performer "Jane Roe"
```

Takes the performers with at least `--min-videos` videos (default 10) that are not linked to a
metadata server, most first, or the one in `--performer`. For each it lists the addresses the
server has on the performer and on those videos:

| Status | Meaning |
|---|---|
| `scraped` | You have scraped this store, perhaps under another spelling of its address |
| `supported` | `fss scrape` can read it, and it is not in your data. For a creator's profile page the address to scrape is given with it |
| `unsupported` | No scraper takes it |

A profile page counts as the store it belongs to where fss knows the site's addresses, for example
at ManyVids and iWantClips. When the address lacks a part that the store's address needs, it shows
up as `unsupported` unless you have scraped that store.

Links to a single video and to the main page of a marketplace are left out and counted. An
address does not always say what it is. It counts as a single video when it is a listing you
have scraped, has a word such as `video` with something after it, or holds two ids. An address
found on one video only, at a site where fss cannot tell pages apart, does as well. The main
page of a studio's own site is a store, as that is what `fss scrape` takes. Pages that are no
store, such as a social network, show up as `unsupported`.

`--json`, `--dir` and `--db` say where to look for what was scraped.

## How works are matched

Nothing is compared by similarity: two titles are the same after the steps below, or they are
not.

**Listings of one work** are joined when they are the same listing (site and scene id), name the
same entry of a metadata server, or have the same title and durations that do not contradict it.
Before titles are compared:

- HTML entities are decoded, twice; case, accents, punctuation, spaces and apostrophes go;
- format, resolution and quality words at the end go, such as `(.wmv)`, `FULL HD`, `720p_25` or
  `4k60`;
- part numbers are written one way, so `Pt. II` is `Part 2`. They are never dropped: part 1 and
  part 2 are two works, and so are `Party` and `Party 2`;
- emoji go, in whatever form a store writes them. In scripts where a mark is a vowel or makes
  another letter, such as Hindi, Thai or Japanese, it stays.

| Durations | |
|---|---|
| Within 15 seconds, or a quarter of a very short clip | They agree |
| Within 60 seconds, at a store that gives every duration in whole minutes | They agree |
| Within 10%, and at most two minutes | They do not contradict each other: another intro, say |
| Anything else | Two works with one title |
| One is unknown | A title of several words is enough to join two listings, a short one is not |

**Two ids in one store are two works**, as a store sells many clips called `Custom Video`. They are
joined only when both durations are known and within 15 seconds, as with two formats of one clip.
When a store has two that could be the listing of another store, the one with the closest duration
is taken. If they fit equally well, or a duration is missing, all stay apart. Once one of them is
owned, the others are `uncertain` with `same_title`. A title of more than 50 listings joins nothing.

A duration never matches anything by itself. Without a single creator or studio as the scope, a
title joins two stores only when both belong to one creator in `creators.d` or share a performer
or studio name. Listings that are audio or files (Clips4Sale calls these `OTHER`) are left out
and counted.

**A video is a work** when, in this order:

1. it carries the address of one of its listings. The id in the address counts, so a slug that
   changed does not matter;
2. it has its title, with or without the performer's name in front, and an agreeing duration;
3. it has no title, and its file name is the title, with or without a date and the performer's
   name in front, with an agreeing duration. A short name, such as `Halloween.mp4`, needs more: it
   must be all of the title, no other work may have that title, and a performer or the studio must
   be the same. Chinese, Japanese and Korean characters count for more than a letter.

Anything short of that is `uncertain`:

| Reason | |
|---|---|
| `duration_differs` | The address, title or file name fits, the duration does not |
| `duration_unknown` | The title or file name fits, and one side has no duration |
| `several_works` | More than one work fits, or the video carries addresses of several |
| `other_people` | The title fits, and the duration does or is unknown, but the video names other performers and another studio |
| `step_prefix` | The titles differ only in "step" before a family word, which some stores add |
| `similar_title` | The durations agree, and the titles differ only in how a part is written (`Party 2` and `Party Part 2`, `Part 1 of 2` and `Part 1`, `II` and `2` at the end) or in accents of Cyrillic, Greek, Arabic or Hebrew. Also for a work when the video is another work's by such a title |
| `short_name` | The file name is the title and the durations agree, but the name is too short to be sure |
| `other_title` | The file name fits, but the video has another title |
| `same_title` | Another listing of this title is owned, and durations do not tell whether it is the same work |
| `title_inside` | The durations agree, and the title is a part of the video's title or file name |
| `hidden_title` | The store starred out part of the title. The candidates only have a duration that fits, and no other performers |
| `common_title` | More than 50 listings have this title, so it names no work |

Stores that give no durations therefore end up with many `uncertain` works, unless your videos
carry their addresses. `fss stash import` and `fss cove import` add those.
