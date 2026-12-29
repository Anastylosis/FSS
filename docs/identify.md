# Identify — NFO Sidecar Files

FSS can match a directory of video files against scraped metadata and write `.nfo` sidecar files alongside each matched video. The `.nfo` files can be picked up by Stash via the [community NFO scraper](https://github.com/stashapp/CommunityScrapers/tree/master/scrapers/nfo), or by any media manager that reads Kodi-style NFO metadata.

It can also take the metadata from the `.torrent` files the videos came from. See [Torrents](#torrents).

## Workflow

1. Scrape studios as usual: `fss scrape <url>` — produces JSON files
2. Point `fss identify` at a directory of video files and the JSON metadata
3. Review the dry-run output
4. Run again with `--apply` to write `.nfo` files
5. In Stash: run the **Identify** task with the NFO scraper as a source to bulk-import the metadata

## Quick start

```bash
# Dry-run — see what would match
fss identify /path/to/videos --json studio.json

# Write .nfo files
fss identify /path/to/videos --json studio.json --apply

# Cross-site merge: load multiple JSON files for richer metadata
fss identify /path/to/videos --json manyvids.json --json clips4sale.json --apply

# Load all JSON files from a directory
fss identify /path/to/videos --dir ./data --apply

# Overwrite existing .nfo files
fss identify /path/to/videos --json studio.json --apply --force

# Suppress the report file
fss identify /path/to/videos --json studio.json --apply --no-report

# Use the metadata in .torrent files instead of scraped scenes
fss identify /path/to/videos --torrents /path/to/torrents

# Prefer the scraped scenes, and complete them from the torrents
fss identify /path/to/videos --torrents /path/to/torrents --json studio.json
```

## Flags

### `fss identify <video-dir>`

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--json` | []string | _(none)_ | Specific FSS JSON files to load |
| `--dir` | string | config `out_dir` | Directory of FSS JSON files (loads all `*.json`) |
| `--db` | string | _(from config)_ | Load scenes from the SQLite store instead of JSON. Cannot be combined with `--json`/`--dir` |
| `--from-studio` | []string | _(none)_ | Only match against scenes from these studios — URL, studio name, or sub-brand. Repeatable |
| `--from-performer` | []string | _(none)_ | Only match against scenes featuring these performers. Repeatable |
| `--from-creator` | []string | _(none)_ | Only match against scenes from this creator's storefronts, as defined in `creators.d`. Repeatable |
| `--creators-dir` | string | _(from config)_ | Directory of creator YAML files |
| `--include-deleted` | bool | `false` | Also match scenes a `--refresh` marked as removed from the site (skipped by default) |
| `--torrents` | []string | _(none)_ | Use the metadata in `.torrent` files instead of FSS scenes: a folder, searched recursively, or one file. Repeatable. With `--json`, `--dir` or `--db`, the scenes there are preferred and the torrents complete them (see [Torrents](#torrents)) |
| `--performers-from` | string | _(none)_ | With torrent data, also recognise the performers and aliases of a server: `stash` or `cove`. The server is only read (see [Performers from Stash or Cove](#performers-from-stash-or-cove)) |
| `--apply` | bool | `false` | Actually write `.nfo` files (default is dry-run) |
| `--save-plan` | string | _(none)_ | Also save the outcome of this dry run to a file, to be applied with `--apply-plan` (see [Saved plans](#saved-plans)). Not with `--apply` |
| `--apply-plan` | string | _(none)_ | Work from a file written by `--save-plan` instead of matching again. Shows what would be done, and does it with `--apply` |
| `--only` | []string | _(none)_ | With `--apply-plan`, only these entries: the IDs that the saving run shows, separated by commas |
| `--force` | bool | `false` | Overwrite existing `.nfo` files |
| `--no-report` | bool | `false` | Do not write `fss-report.txt` |
| `--poster` | bool | `false` | Download each matched scene's thumbnail beside the video and reference it from the `.nfo` (see [Posters and expiring thumbnails](#posters-and-expiring-thumbnails)) |
| `--poster-allow-private` | bool | `false` | Allow poster URLs that resolve to private/loopback IPs, for local media servers; off by default to prevent SSRF |

The positional argument `<video-dir>` is required — the directory of video files to scan.

Scene sources work exactly as in `fss stash import` — same flags, same
precedence, same filter semantics. See
[Scene sources](usage.md#scene-sources-fss-stash-import-fss-identify-fss-compare-fss-creators-suggest) for the
full rules.

In short: `--json` loads specific files, `--dir` loads every `*.json` in a
directory, `--db` reads the SQLite store. With **nothing specified**, the
configured `out_dir` is scanned for JSON — a `db:` entry in your config does not
change that. Every run prints which source it resolved to.

## Video discovery

The video directory is scanned **recursively**. A subdirectory fss cannot read (`lost+found`, `@eaDir`, a stale mount) is skipped with a warning; symlinked directories inside the tree are not followed (a symlink given as the directory argument itself is resolved). Files are identified by extension:

`.mp4`, `.mkv`, `.avi`, `.wmv`, `.mov`, `.flv`, `.webm`, `.m4v`, `.mpg`, `.mpeg`, `.ts`

No magic-byte sniffing — extension-based detection is fast, works on network shares, and is consistent across platforms.

## Duration filtering

If `ffprobe` (part of FFmpeg) is installed and on `PATH`, `fss identify` probes each video file for its duration (giving up after 30 seconds, so a hung network share cannot stall the run) and uses it to disambiguate same-title scenes. This is optional — matching works without it, but duration filtering reduces false positives when multiple scenes share similar titles.

Install FFmpeg to enable this:

```bash
# Debian/Ubuntu
sudo apt install ffmpeg

# macOS
brew install ffmpeg

# Windows (winget)
winget install FFmpeg
```

## Matching

The same multi-pass matching engine used by `fss stash import` matches each video filename against FSS scene titles. See [stash.md — Matching strategy](stash.md#matching-strategy) for details.

When multiple JSON files are loaded, **cross-site merging** applies: if the same scene title appears in both ManyVids and Clips4Sale JSON files, the metadata is merged — URLs are unioned, the earliest date is picked, performers and tags are combined. Categories are written as NFO `<tag>`s too, after the tags, the same set `fss stash import` sends.

## Torrents

`--torrents` describes the videos from `.torrent` files instead of scraped scenes, or [together with them](#together-with-scraped-scenes). It suits videos you downloaded with a torrent client and still have the `.torrent` files of. To send the same metadata straight to a server, see [stash.md](stash.md#importing-from-torrents) and [cove.md](cove.md#importing-from-torrents).

```bash
# Dry run: what would be written
fss identify /path/to/videos --torrents /path/to/torrents

# Write the .nfo files
fss identify /path/to/videos --torrents /path/to/torrents --apply

# Several folders, or single files
fss identify /path/to/videos --torrents /path/to/torrents --torrents /path/to/one.torrent
```

A folder is searched recursively for `*.torrent`; symlinked folders inside it are not followed. A path to a file is read whatever its extension. Copies of one torrent count once. A torrent that cannot be read, or is larger than 16 MB, is skipped with a warning. If no torrent with a video is left, the command fails.

The torrent files are only read. FSS does not contact a tracker, download or seed anything, or look a scene up online.

A standard torrent holds only file names, sizes and checksums. Some trackers add a non-standard `metadata` block with a title, description, tags and a cover link, and most of what is described below comes from that block. Without it, FSS can use only the file name.

### How a video is matched

A torrent's title never decides which video it belongs to. Only the file itself does:

| Method | Condition |
|--------|-----------|
| `EXACT` | A file in the torrent has the same name and the same size. The contents are not checked |
| `PIECE` | The size is the same but the name is not. FSS reads one piece of the video, near its middle, and compares it with the checksum in the torrent |

So a renamed video still matches. A video that was re-encoded, remuxed or edited does not, because its size changed. A renamed video also stays unmatched when the torrent has no checksum that covers only that file: the file is very small, or the torrent is in the v2-only format.

A torrent that holds one video is preferred to a pack that holds the same file. If two different single-video torrents have the file, the video is `AMBIGUOUS` and nothing is written. At most 16 pieces of a video are compared, so a video that shares its exact size with many files may stay unmatched.

`ffprobe` is not used with `--torrents`, unless scraped scenes are given too.

### What is taken from a torrent with one video

When a rule is not sure about a field, the field stays empty.

| Field | Rule |
|-------|------|
| Title | The torrent's title without the studio, performers, date, resolution, codec and release group. If fewer than two words are left, the original title is kept |
| Studio | The `[Studio]` at the start of the title, or a name directly followed by a date (`Studio - 24.03.02 - ...`), or a site that is among the tags, if the title names it or it is the only one. A category in brackets is not a studio |
| Performers | Names in the title that are also among the torrent's tags |
| Date | A full date in the title: `2024-03-02`, `2024.03.02`, `24.03.02` or `March 2, 2024` |
| Tags | The torrent's tags, with dots and underscores turned into spaces, minus those listed below |
| Description | The text under a heading such as "Description", or else the longest passage of prose with at least 12 words |
| Cover | The cover link, if it is an `http` or `https` address that is not on the tracker's own site and has no passkey, user or infohash in it. Parameters that do not choose a picture size or sign the link are removed |

Some results of these rules:

- **A store is not a studio.** `[ManyVids: Hester Prynne]` gives the studio `Hester Prynne`, and `[ManyVids]` alone gives none. Notes such as `[Uncut]` or `[Part 2]` are not studios either.
- **Links, keys and hashes are removed** from every text, tags and file names included.
- **A studio known only from a site tag** is written as the tag has it, for example `quillfeather` for `quillfeather.com`.
- **A year alone is not a date.** It is ignored, and stays in the title.
- **Two different dates give no date.** So does an impossible date, or one more than a day after the torrent was made. A short date such as `24.03.02` is read as year, month, day, and is dropped when reading it day first or month first gives a later date that is also possible (`02.03.24`).
- **Some tags are dropped:** performers, the studio, sites and stores, dates, and tags about the file, such as resolution, codec, container and frame rate. A tag of two or three words that FSS does not know is dropped too, because it is usually a performer the title does not name.
- **The description is cleaned.** Markup, images, sentences with links, technical details and remarks about the upload are removed. It is cut at 5000 characters. If no prose is left, there is no description. A shorter text without a heading is left out too, because it is usually a remark about the file.

### Packs

A torrent with more than one video is a pack, and so is one whose video comes with a disc image or a larger archive. Its title, description, tags, date and cover describe the whole pack, so they are never copied to a file. Each video is described **by its file name only**. The pack's name, title and tags help to recognise a performer or site in the file name, but nothing is written that the file name does not say.

The file name must give a title of at least two words **and** a studio, a performer or a date. A single word in brackets counts as a studio only if the pack's title or tags confirm it. Otherwise the video is skipped: `in a pack, and the file name says too little`. A file name never gives tags, a description or a cover.

If several packs have the file, their descriptions must agree. Otherwise the video is `AMBIGUOUS`.

A single-video torrent without the `metadata` block is treated in the same way. It has no tags to recognise a performer by, so its file name needs a studio or a date.

FSS uses the file name in the torrent, so renaming the video does not change the result.

### Performers to check

A name that may be a performer, but is not certain, is listed under the video as `possible performers, not written`. Examples are a place that is among the tags (`New York`), a name in the title that stands next to a known performer but is not among the tags, a surname that is also a category word (`Hester Bondage`), and a single first name when a tag has a longer name that starts with it. Such names never reach the `.nfo`; add them yourself if they are right, or let FSS look them up as described next.

### Performers from Stash or Cove

`--performers-from stash` or `--performers-from cove` loads the names and aliases of every performer on that server before the videos are matched:

```bash
fss identify /path/to/videos --torrents /path/to/torrents --performers-from stash
```

FSS then decides about performers as `fss stash import --torrents` and `fss cove import --torrents` do:

- A performer the server has is recognised, also when the surname is a category word.
- An alias is written as the server's main name.
- A name whose words are only joined differently is the same performer: `Mary Jane Doe` finds `MaryJane Doe`. If the server has both spellings, the exact one is used.
- A name or alias that two performers share is listed as `ambiguous performers, not written`.
- A performer with a disambiguation is only listed as possible, because the name alone does not say which person is meant.
- A performer with "Ignore Auto Tag" set in Stash is only listed as possible. Cove has no such setting.
- A tag that is a name or an alias of a listed performer is not written, also when the performer is only possible or ambiguous.
- A name the server does not have is treated as without the flag.

Names and aliases can be ordinary phrases. So a performer that only the server knows is certain in these cases, and otherwise only possible:

- **A name of two or more words** is one of the torrent's tags, or stands in the title while no other part of the title lists the performers. In "Hester Prynne - My Lucky Star Tonight", a performer called Lucky Star is only possible. It does not count when it is the whole title, or the part after the performers ("Hester Prynne - Scarlet Thread"), when it follows "the" or "a", or when the words are a category ("Red Hair Adventure").
- **A name of one word** stands where the performers are listed, before the title: "Angel - Some Long Title" or "Hester Prynne, Angel - Some Long Title". As a tag, or elsewhere in the title, it is only possible.

An alias in the middle of the title is only possible, too, unless it is one of the tags. One that is a whole part of the title counts only at the front ("Scarlet Thread - Some Long Title"), and never when its words are a category. If two parts of a title are each the main name of a performer, both are only possible.

The address and the key come from the config file or the environment, as for `fss stash` and `fss cove`: `stash.url` with `stash.api_key` or `FSS_STASH_API_KEY`, and `cove.url` with `cove.api_token` or `FSS_COVE_API_TOKEN`. `fss identify` has no flags for them. The key is never printed.

The server is only read, on a run with `--apply` too, and nothing about your torrents or videos is sent to it. If it does not answer, refuses the key or cannot list its performers, the command stops with an error before any `.nfo` is written.

### Example

```
$ fss identify /videos --torrents /torrents
Loading torrents... from /torrents
Scanning /videos for video files...
Found 6 video files

--- DRY RUN (pass --apply to write .nfo files) ---

  SKIP       0042.mp4                                            (in a pack, and the file name says too little)
  EXACT      [Quill And Feather] Hester Prynne - A Letter Home (2023-01-09).mp4  →  "A Letter Home" (Quill And Feather, 2023-01-09, Hester Prynne)
             described by its file name only
  AMBIGUOUS  double.mp4                                          (several torrents have this file)
  EXACT      exact.mp4                                           →  "The Scarlet Thread" (Quillfeather, 2024-03-02, Hester Prynne, Arthur Dimmesdale)
  PIECE      renamed.mp4                                         →  "Walk in the Forest" (Quillfeather, 2024-04-05, Hester Prynne)
             possible performers, not written: Pearl Prynne

Dry-run: 3 would match, 1 unmatched, 1 skipped, 1 ambiguous
```

After the title come the studio, the date and the performers. An unmatched video is only counted here; the report file and `--format json` name it.

### Together with scraped scenes

A torrent knows which file it is, but a shop usually has the better title, date and description. Name a source of scraped scenes to use both:

```bash
fss identify /path/to/videos --torrents /path/to/torrents --json studio.json
fss identify /path/to/videos --torrents /path/to/torrents --db --from-studio "Quill Feather"
```

Only a source you name with `--json`, `--dir` or `--db` is read. The configured `out_dir` and database are not, and `--from-studio`, `--from-performer`, `--from-creator`, `--creators-dir` and `--include-deleted` need one of the three. They choose among the scraped scenes and do not affect the torrents.

**A scraped value wins**, field by field (one date is an exception, see below), also when the torrent has a longer description or an earlier date. The torrent only fills fields the scraped scene leaves empty. Lists are not mixed: the torrent's performers or tags are used only if the scraped scene has none. Its categories count as tags.

FSS looks for the scraped scene by the video's file name, as without `--torrents` (see [Matching](#matching)), and by the title from the torrent, which must be the same. It then compares each scene it finds with the video:

1. **A scene that contradicts what is known is never used**, whatever else agrees. That is so if one of these is known on both sides and differs:
   - the length, by more than 2 seconds, or 60 seconds if one of the two is in whole minutes. The video's length is used if `ffprobe` is installed, otherwise the one in the torrent's description
   - the date, by more than a day
   - the performers, if both sides name some and not one is the same. Known aliases count
2. **If a remaining scene has something that agrees, only such scenes are used.** That can be the length, or, if the whole title is the same, the date or a performer. A performer does not count when the title is nothing but the performer's name.
3. **Otherwise a scene found by the file name is used only if its title is the whole title** of the torrent or of the file name. If its title is only a part, it may be another part or a sequel. A title that is only a performer's name does not count, and neither does a scene found only by the torrent's title.

Shops release a scene again under a new date. So a different date alone is accepted if a performer is the same and the lengths are within 2 seconds, neither in whole minutes. The date then comes from the torrent.

If no scene is left, the torrent is used alone, and the output says why the scraped scene was left out. If the scenes that are left are not one scene on several sites, the video is `AMBIGUOUS`.

These rules are for a video whose torrent is certain. Without one, or with an `UNVERIFIED` one, the file name decides alone, as without `--torrents`.

What happens to a video depends on what was found:

| Torrent | Scraped scene | Result |
|---------|---------------|--------|
| yes | yes | The scraped scene, completed from the torrent |
| yes | no | The torrent alone |
| no | yes, by file name | The scraped scene alone, shown as `STORED` |
| in a pack, and the file name says too little | yes | The scraped scene alone |
| any | several that could be meant | `AMBIGUOUS`, nothing is written, not even what the torrent says |
| several single-video torrents | any | `AMBIGUOUS`, nothing is written |

If several scraped scenes are the same scene on different sites, they are merged first, as usual. To resolve an ambiguous video, narrow the scraped scenes with the `--from-*` flags.

Under each video the output says where the fields came from:

```
  EXACT      exact.mp4                                           →  "The Scarlet Thread" (Quill Shop, 2024-03-03, Hester Prynne, Pearl Prynne)
             from the stored scene (quillshop, found by the torrent's title): title, details, date, urls, performers, studio
             from the torrent: tags, cover
  STORED     Market Day.mp4                                      →  "Market Day" (Quill Shop, 2024-03-03, Pearl Prynne)
             from the stored scene (quillshop): title, details, date, urls, tags, performers, studio, cover
  PIECE      renamed.mp4                                         →  "Walk in the Forest" (Quillfeather, 2024-04-05, Hester Prynne)
             from the torrent: title, date, tags, performers, studio
             a stored scene was not used: it has the torrent's title, but no length, date or performer confirms it
```

With `--performers-from`, the rules above for names on the server apply to the performers of scraped scenes too.

### Torrent data in the database

`fss import --torrents` keeps the metadata of torrents in the database (see [usage.md](usage.md#keeping-the-metadata-of-torrents)), so the `.torrent` files are no longer needed. `fss identify --db` then uses it without another flag:

```bash
fss import --db --torrents /path/to/torrents
fss identify /path/to/videos --db
```

The scraped scenes in the database still decide:

- **A video whose file name fits a scraped scene gets that scene**, as without torrent data. The torrent only fills the fields the scene leaves empty, and only if the two agree under the rules [above](#together-with-scraped-scenes).
- **A video that no scraped scene fits by its name** is treated as with `--torrents` and scraped scenes together. It can be described by the torrent alone. If a torrent knows the video but cannot describe it, the video is listed as skipped or ambiguous.

If the database has no torrent data, nothing changes. If it has, the output has the line `Loaded the torrent data of … video file(s)`. The `--from-*` filters choose among the scraped scenes only.

The result is the one the `.torrent` files would give, `--performers-from` included, with one difference: there are no checksums to compare, so no `PIECE` match. A renamed video is accepted by `SIZE`: no other torrent file may have that size, and the length must agree, or the file name must have a performer and most of the title. The length needs `ffprobe`.

With `--torrents` and `--db` together, the files and the stored torrents count as one collection. A torrent that is in both is used once. If a file and a stored torrent have the same names and sizes but different contents, a video with that name is ambiguous. If the video was renamed, its contents are compared with the file.

If two videos would share one `.nfo` (`holiday.mkv` and `holiday.mp4`), `--db` always gives it to the first and skips the second, even if only the second is known from a stored torrent; `--torrents` alone gives it to the one that a torrent describes.

### Other flags

`--apply`, `--force`, `--no-report`, `--poster`, `--poster-allow-private` and `--format json` work as usual. `--performers-from` needs `--torrents`, or a `--db` that holds torrent data; otherwise it is an error.

**Be careful with `--force`.** It replaces every existing `.nfo` of a matched video, also a fuller one made from scraped scenes. A video from a pack may then keep only a title and a performer. Name the source of those scenes as well to keep their data.

### Privacy

A torrent usually holds your personal tracker token in the tracker address, and often a link to the torrent's page. FSS drops both while reading the file. It does not store, print or write the tracker address, the page link or the infohash, in the database either. Some clients name torrent files by the infohash; in messages such a name is shown as `<infohash>`.

The cover link is the one address that is kept, and it goes into the `.nfo` as `<thumb>`. FSS opens it only with `--poster --apply`; a media manager that reads the `.nfo` may open it too. A cover on the tracker's own site is dropped, because its link would name the tracker. FSS knows the site from the tracker address and the page link, so it cannot tell when a tracker keeps its covers under another domain. A cover link that contains the infohash is dropped too. Of the parameters after `?`, only those for the picture's size and format and the signature of an image server are kept. A link to a page or script with other parameters is dropped. The part after `#` is always removed. In messages, a cover link is shown without its query, which may hold a token; the `.nfo` has the whole link, because it may not work without.

## NFO format

Each `.nfo` file is written next to the video with the same basename (`scene.mp4` → `scene.nfo`):

```xml
<?xml version="1.0" encoding="UTF-8"?>
<movie>
  <title>Scene Title</title>
  <url>https://manyvids.com/Video/123/...</url>
  <url>https://clips4sale.com/studio/456/...</url>
  <premiered>2024-01-15</premiered>
  <plot>Scene description if available.</plot>
  <studio>Studio Name</studio>
  <thumb aspect="poster">https://example.com/cover.jpg</thumb>
  <actor>
    <name>Performer One</name>
  </actor>
  <actor>
    <name>Performer Two</name>
  </actor>
  <tag>Tag One</tag>
  <tag>Tag Two</tag>
</movie>
```

**Field mapping:**

| FSS field | NFO element | Notes |
|-----------|-------------|-------|
| `Title` | `<title>` | |
| `URL` | `<url>` | Multiple if cross-site merged |
| `Date` | `<premiered>` | |
| `Description` | `<plot>` | Empty if the scraper didn't produce one |
| `Studio` | `<studio>` | |
| `Thumbnail` | `<thumb aspect="poster">` | Remote URL, or a local filename with `--poster`. Omitted when the URL is known-dead — see below |
| `Performers` | `<actor><name>` | One `<actor>` block per performer |
| `Tags` | `<tag>` | One element per tag |

## Posters and expiring thumbnails

Scraped thumbnails are usually hotlinks, and many sites hand out **signed, short-lived CDN URLs**:

```
https://c758cac692.mjedge.net/…/6932-1x.jpg?expires=1783066465&l=40&token=2036bf…
```

That `expires` value is the moment of the scrape plus a few hours. Days later the URL returns `410 Gone`, so a `<thumb>` pointing at it is a dead link the media manager fetches and fails on.

**By default** (no network access at all), FSS reads the expiry out of the URL and simply omits `<thumb>` when it has already passed. Recognised forms are `expires` / `exp` / `expiry` / `valid_until` holding a Unix timestamp, and AWS SigV4 presigning (`X-Amz-Date` + `X-Amz-Expires`). The check is deliberately conservative: a URL it cannot decide about is kept.

**With `--poster`**, the image is downloaded to `<basename>-poster.<ext>` next to the video — the local-artwork convention Kodi, Jellyfin and Emby all recognise — and `<thumb>` points at that filename instead of a URL. A local file is present by definition, so the reference cannot rot. A `<basename>-poster.*` that is already there (one Kodi or Jellyfin wrote, say) is kept and referenced instead of downloaded; `--force` replaces it. Replacing is download-first: the new poster is written, and only then is an older `<basename>-poster.*` with a different extension (say `.png` when the new image is a `.jpg`) deleted so the video is left with one poster. If the download fails or is refused, the existing poster is left in place.

```bash
fss identify /path/to/videos --json studio.json --apply --poster
```

It is opt-in because it is one network request per matched scene, against the same hosts a scrape rate-limits.

When `--poster` is set and a download fails, `<thumb>` is omitted rather than falling back to the URL: the failure is proof the URL is dead. The scene is still identified and the `.nfo` still written — a missing poster never fails an identification. Responses that are not images (a login page, say) are refused rather than saved under a `.jpg` name. The run prints `N poster(s) saved, M unavailable`.

Either way the rule is the same: **`<thumb>` is only written when the image is actually there.** If posters come out empty, re-scrape the studio first so the URLs are freshly signed, then run `identify --poster`.

## Existing `.nfo` files

If an `.nfo` file already exists for a video, the default behavior is to **warn and skip** it. The skipped file is logged in the console output and in the report. Pass `--force` to overwrite.

## Saved plans

`--save-plan` keeps the outcome of a dry run, and `--apply-plan` writes exactly that:

```bash
fss identify /path/to/videos --json studio.json --save-plan plan.json
fss identify /path/to/videos --apply-plan plan.json --apply
```

Below each file the saving run prints an `id`. To write only some of them, pass their IDs: `--only 1f0c9a3be2d47786,77ab01c2d3e4f506`. An ID depends only on the path of the video below the directory, so it is the same in every run.

A video that was changed, moved or removed since, or whose `.nfo` was, is skipped and listed as `CHANGED`. The rules are in [usage.md](usage.md#saved-plans).

## JSON output

`--format json` prints one machine-readable envelope instead of the text report: per file the status (`matched`, `unmatched`, `ambiguous`, `skipped`, `failed`), the matched scene's studio URL, scene ID and title, the `.nfo` and poster paths, and the totals. With `--torrents` the method and the reason are given, and a studio URL and scene ID only if a scraped scene was used. It never prompts, and an interrupted run exits 3 and writes no report. The fields and an example are in [json-output.md](json-output.md#identify).

```bash
fss identify /path/to/videos --json studio.json --format json
```

## Report file

By default, `fss identify --apply` writes `fss-report.txt` in the video directory listing:
- **Unmatched** — video files with no FSS match
- **Ambiguous** — video files matching several scenes equally well
- **Failed** — matched files whose `.nfo` could not be written (for example a read-only directory), with the error. Every file is still processed and the report written when the directory allows it (a read-only directory fails both, and the error names the `.nfo` failures first), then the command exits 1. The text summary adds `, N failed` only when there are any.
- **Skipped** — video files where an `.nfo` already existed, or whose NFO name is shared with an earlier video in the run (`scene.mp4` and `scene.mkv` both map to `scene.nfo`; only the first is written and the other is skipped as "same NFO name as ...", even with `--force`). With `--torrents`, also videos about which too little is known, and videos that could not be read

With `--torrents`, unmatched and ambiguous files are listed with the reason.

The report is not written if all files matched successfully, nor on a dry run. Pass `--no-report` to disable.

The NFO, poster and report are written atomically with mode `0644` (less your umask), so a media server running as another user (a Docker `jellyfin` or `stash` user, a NAS service account) can read them.

## Stash setup

To use the `.nfo` files in Stash:

1. **Install the NFO scraper**: In Stash, go to **Settings > Metadata Providers** and install "NFO Metadata Reader" from the community scrapers.
2. **Run the Identify task**: Go to **Settings > Tasks > Identify**, add "NFO Metadata Reader" as a source, and run it. Stash processes each scene in bulk — it finds the `.nfo` file by matching the filename and imports the metadata.

The NFO scraper requires Python on the Stash machine. The community scrapers package manager handles the `py_common` dependency automatically.
