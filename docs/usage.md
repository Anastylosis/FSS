# Usage Manual

Full technical reference. Use the section links to jump to what you need.

- [CLI flags](#cli-flags)
- [Config file](#config-file)
- [Data model](#data-model)
- [Output formats](#output-formats)
- [Resume and update behaviour](#resume-and-update-behaviour)
- [SQLite](#sqlite)

For grouping one person's several storefronts, see [creators.md](creators.md).
For comparing a creator's catalogue across those storefronts, see [compare.md](compare.md).
For what your Stash or Cove library lacks of it, see [catalog.md](catalog.md).
For Stash integration, see [stash.md](stash.md).
For NFO sidecar file generation, from scraped scenes or from `.torrent` files, see [identify.md](identify.md).
For the metadata model and store contract, see [metadata.md](metadata.md).
For choosing a store, inspecting a database, and moving between the two, see [storage.md](storage.md).

---

## CLI flags

### Global flags

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--debug`, `-d` | count | 0 | Increase debug verbosity. Stackable: `-d` = high-level ops, `-dd` = HTTP requests, `-ddd` = parsing details |
| `--lang` | string | _(ambient locale)_ | Language for the help text, e.g. `ko`. Also `FSS_LANG` or the config `language:` key. Only help text is translated — see [translations.md](translations.md) |

### `fss scrape <studio-url>`

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--workers`, `-w` | int | 0 | Max parallel metadata fetchers; `0` (the default, also `workers: 0` in config) lets each scraper use its own default pool size; a negative value is an `invalid_args` error. **Changed:** the config default used to be 3, which silently overrode every scraper's own default (4, 6, 8 …); only an explicit value now does. Every scraper with a detail pool honours it; a scraper that caps its concurrency for the origin's sake (a listing walk that degrades under fan-out) says so in `docs/scrapers.md` |
| `--full` | bool | false | Full traversal (no early-stop); preserves price history; drops scenes no longer on the site |
| `--refresh` | bool | false | Re-fetch metadata for all known scenes; soft-delete missing ones |
| `--force` | bool | false | Allow a destructive `--full`/`--refresh` against a populated studio without being asked — covers the 0-scene case, a coverage collapse, field churn and an all-new scrape (see [Broken-scraper detection](#broken-scraper-detection)) |
| `--no-preserve` | bool | false | Let a re-scrape blank fields it no longer returns. By default a fresh scene inherits any field it left empty from the stored one, so a broken parser cannot wipe metadata — see [metadata.md](metadata.md) |
| `--output`, `-o` | string | `json` | Export format(s): `json`, `csv`, or `json,csv` |
| `--out-dir` | string | `.` | Output directory |
| `--db` | string | _(from config)_ | Store selector. `--db` alone uses the database named in `db:`, or `~/.local/share/fss/fss.db`; `--db=/path` uses a specific file; `--db=""` forces the flat JSON store even when `db:` is set. Note the `=` — a space-separated value is not parsed |
| `--delay` | int | `500` | Milliseconds between requests, across the whole run rather than per worker (default from config; `--delay 0` disables). Targets of one run on the same site share one schedule, so a target's first request waits for the previous target's last on that site; the run's first request to each site goes at once. A site here is a host (case ignored, a leading `www.` dropped), not a scraper: the many `adultprime-*` or `tmw-*` scrapers on one host share its schedule. **Changed:** this used to be per worker, so `--delay 500 --workers 8` issued ~16 requests a second; it is now 2. An unchanged invocation that sets `--workers` above 1 is therefore slower — `fss scrape` prints a one-shot `[notice]` saying so in that case. Lower `--delay` to go faster. |
| `--site-delay` | []string | _(none)_ | Per-scraper delay overrides as `name=ms` pairs, e.g. `--site-delay manyvids=0,pornhub=2000` |
| `--site-cookie` | []string | _(none)_ | Per-scraper `Cookie` header as `name=cookies` pairs, e.g. `--site-cookie mydirtyhobby="KEY=abc; other=1"` |
| `--name` | string | _(none)_ | Human-readable label for this studio (stored when `--db` is set). Without it a studio with no stored name takes the one its scenes carry; an existing name is only ever changed by `--name` |
| `--performer` | []string | _(none)_ | Replace the performers on every scene this run scrapes. Repeat the flag, or comma-separate, for several |
| `--studio` | string | _(none)_ | Replace the studio on every scene this run scrapes |
| `--creator` | []string | _(none)_ | Scrape every storefront defined for this creator in `creators.d`. Repeatable — see [creators.md](creators.md) |
| `--all-creators` | bool | false | Scrape every storefront of every defined creator |
| `--stale` | string | _(none)_ | Only scrape studios not scraped within this window, e.g. `12h`, `7d`, `2w`. Needs `--db`, except with a marketplace's main page, where it sets the refresh window (default 30 days) and no `--db` is needed: the default database is used |
| `--creators-dir` | string | _(from config)_ | Directory of creator YAML files |
| `--targets-from` | string | _(none)_ | Also scrape the studio URLs listed in this file, one per line. Blank lines and lines starting with `#` are ignored (a `#` inside a URL is kept). Combines with URLs on the command line and with `--creator`; the list is normalised and de-duplicated exactly like command-line URLs. A file that cannot be read is an `invalid_args` error. For lists too long for a command line (Windows stops at about 32,000 characters) |
| `--format` | string | `text` | `json` prints one JSON line per target plus a summary on stdout and all prose on stderr; unrelated to `-o/--output`, which picks the export files. See [json-output.md](json-output.md#scrape) |
| `--progress` | bool | false | Only with `--format json`: the same stream also carries `start`, `total`, `progress` (about once a second) and `warning` lines, for a caller drawing live progress. Without `--format json` it is an `invalid_args` error. If the reader of stdout goes away (a closed pipe), the run stops as on SIGINT (partial save, run recorded, exit 3); any other write error stops it too and is reported as an error. See [json-output.md](json-output.md#live-progress---progress) |
| `--yes` | bool | false | Answers yes to the question a marketplace's main page asks before every creator on it is scraped (see [Whole-marketplace scrapes](#whole-marketplace-scrapes)). Required when stdin is not a terminal, with `--format json` and with `--cancel-on-stdin-eof`. It answers nothing else: it is not `--force`, and `--force` is not it |
| `--limit` | int | _(none)_ | With a marketplace's main page only: scrape at most this many (1 or more) of the creators due, in the order described under Order in [Whole-marketplace scrapes](#whole-marketplace-scrapes). With any other target it is an `invalid_args` error |

`--full` and `--refresh` are mutually exclusive.

**Stopping a run from a parent process: `--cancel-on-stdin-eof`.** Hidden from `--help`, because it is for programs that run fss, not for people at a terminal. With it, fss reads its stdin while it scrapes; end of input, a line consisting of `stop`, or a stdin that cannot be read stops the run exactly as Ctrl-C does: the running target saves what it collected, later targets are skipped, and the exit code is 3. Any other line is ignored. It exists because a parent on Windows cannot send a child Ctrl-C; closing the child's stdin works everywhere. It is independent of `--format`, and it is never on without the flag: cron, systemd and `< /dev/null` all give an immediate end of input, so tying it to anything else would cancel those runs at once. With the flag nothing prompts, since stdin is taken: a save guard that would have asked is declined, as when stdin is not a terminal, unless `--force` is given. A run that finishes normally exits without waiting for stdin to close.

The studio URL argument is optional when `--creator` or `--all-creators` selects
one; passing none of the three is an error. URLs reachable more than one way are
scraped once.

Any scrape of a store listed in `creators.d` also folds storefront branding
credited as a performer into that creator's name, so a shop crediting itself
does not file one person as several performers. It needs no configuration beyond
the creator file itself, leaves co-stars alone, and happens whether the store was
reached by URL or by `--creator`; `--performer` overrides it. See
[creators.md](creators.md#storefront-branding-in-performer-credits).

**Site cookies.** A few hosts will not answer an anonymous request: an age gate the site sets from a button, a members area, or a bot check that answers an unrecognised client with a JavaScript challenge instead of a status code. `--site-cookie <id>="..."` (or `site_cookies.<id>` in config) supplies a `Cookie` header for that scraper's requests, and CLI overlays config the same way `--site-delay` does. Only the first `=` separates the scraper ID from the value, since a cookie contains one of its own — quote the whole value if it holds several cookies. The flag is repeatable and a comma is part of the value, not a separator, and an error about a malformed value never prints it. The operator satisfies the gate themselves, in their own browser, and copies the cookie out of DevTools (Application → Cookies); fss neither obtains, solves nor refreshes one, so a cookie that expires is re-pasted: running a site's challenge script would be defeating its bot detection, and that was declined deliberately. A value containing a newline is rejected by both the flag and the config, so a pasted cookie cannot inject a second header. Treat a config holding these the way you treat one holding `api_key`. Currently read by `mydirtyhobby` (see [scrapers.md](scrapers.md)); scrapers that have no use for it ignore it.

**Content language.** A few sites publish the same catalogue in several languages — same scene IDs, same prices, translated titles and descriptions. `--content-language de` requests one for the whole run, `--site-language <id>=de` (or `site_languages.<id>` in config) for one scraper, and a creator file's `stores[].language` for one storefront. Precedence, most specific first: `stores[].language` > `--site-language`/`site_languages.<id>` > `--content-language`/`content_language` > the scraper's own default. This is unrelated to `--lang`/`language:`, which translates help text and nothing else.

A site with no language dimension ignores the request — that is what makes `--content-language` safe on an `--all-creators` run where most storefronts publish in one language. A site that *has* a choice and cannot serve the tag asked for fails that target instead, naming what it does serve; the rest of the run continues. `fss list-scrapers` prints the accepted set under each multilingual scraper — today `mydirtyhobby` (en, de, es, fr, it), `defloration` (en, de, es, fr, jp, zh), `dorcelclub` (en, fr, de) and `fanseven` (en, de).

Nothing records which language a stored scene is in — there is one catalogue per studio URL, not one per language. Re-scraping a store in another language therefore rewrites the titles and descriptions it already holds, and an incremental run only rewrites the scenes it re-collects; use `--refresh` to convert a whole catalogue in one go. The usual field preservation does not intervene: it only restores fields a fresh scrape left empty, and a translated title is not empty.

**Per-site delay precedence:** `--site-delay <id>=N` (CLI) > `site_delays.<id>: N` (config) > `--delay`/`delay` (global). A site explicitly set to `0` disables delay even when the global default is non-zero. `--full` re-fetches every scene (carrying price history forward) and drops scenes no longer on the site. `--refresh` traverses the full scene list but re-uses existing IDs to update metadata in place and detect deletions.

### Whole-marketplace scrapes

A few scrapers cover a marketplace, a site where many creators each sell from their own page (today `yourvids`, `iwantclips`, `manyvids`, `clips4sale`, `loyalfans` and `fanseven`; see [scrapers.md](scrapers.md)). Given the marketplace's main page instead of one creator's, `fss scrape` lists every creator on the site and scrapes each one as an ordinary studio, stored under its own URL. That is thousands of scrapes, so fss first fetches the creator list, prints what the run would be, and asks:

```
$ fss scrape https://yourvids.com
Listing the creators of https://yourvids.com ...

[warn] https://yourvids.com is the whole yourvids marketplace, not one studio.
       creators found:   1,000 (1,000 to scrape, 0 already up to date)
       suggested delay:  2000 ms between requests (yours: 500 ms — the run will use 2000 ms)
       estimated time:   at least 33m, realistically several times that
                         (a floor of one request per creator; more on some sites)
       storage:          the SQLite database at ~/.local/share/fss/fss.db (no database is configured, so the default location), not JSON files.
                         JSON / CSV files can be written from it at any time:
                             fss export --db -o json,csv --out-dir <dir>
       This is a very large operation. It can be interrupted and resumed by
       running the same command again. A creator that is interrupted mid-scrape
       is only partly stored; fss records it and re-scrapes it in full next time.
       Scrape all 1,000 creators? Type yes or no:
```

(The creator count above is an illustration.)

- **The answer.** Only `yes` or `y` starts the run. `no`, `n`, an empty line or end of input stops it with nothing scraped (exit 2, a refusal). Anything else asks once more, then stops. Ctrl-C at the question stops it too (exit 3). The answer is English-only, like the save guards' question.
- **No terminal, or `--format json`.** Nothing can be asked, so fss refuses before any request, with an error naming `--yes` (exit 2, `refused` with reason `not_confirmed` in JSON). `--yes` answers this question and nothing else; `--force` does not answer it. The same holds under `--cancel-on-stdin-eof`, which takes stdin.
- **The only target.** The main page cannot be combined with other URLs, `--targets-from`, `--creator` or `--all-creators`, nor with `--name`, `--performer` or `--studio` (which would label every creator alike): each is an `invalid_args` error before any request. Run the marketplace on its own. Other flags are accepted and apply to every creator: `--workers`, `--delay`, `--site-delay`, `--force` and `--no-preserve`, and also `--full` and `--refresh`, which then mean a full or refresh scrape of every creator that is due (the 30-day window still decides who is due). `--full` drops scenes a creator no longer lists, so use it deliberately. A save guard (coverage collapse, all-new, field churn) can stop to ask in the middle of the run when stdin is a terminal; `--yes` does not answer it, only `--force` does, and without a terminal (or with `--format json`) the guard refuses that creator instead.
- **Storage.** A marketplace run always writes to the SQLite database: the one `--db` or `db:` names, or the default location when neither does (the warning says which). `--db=""` is an error. No JSON or CSV file is written during the run, and `-o/--output` is ignored with a notice; `fss export` writes the files afterwards, for every studio or for named ones.
- **Delay.** Each marketplace scraper suggests a delay (2000 ms for YourVids, 1000 ms for fanseven), as do IWantClips, ManyVids, Clips4Sale and LoyalFans. If you have not chosen one for that site, the run uses the larger of the suggestion and your configured `delay:`. If you have (`--delay`, `--site-delay <id>=N` or `site_delays.<id>`), your value is used even when it is lower, and the warning says plainly that it is below the suggestion. One schedule paces the whole run, the creator list included, so a creator's first request also waits for the previous creator's last: every request each marketplace scraper issues takes a slot. Redirect hops take one of their own on Clips4Sale (bare `/studio/<id>` URLs and renamed slugs redirect) and IWantClips (a `www.` store URL redirects to the bare host), waited for between requests rather than inside one; retries after an error keep their own backoff.
- **Estimate.** `creators × delay` is the floor: one request per creator, and more on some sites. LoyalFans opens a session and IWantClips reads the store page before the first listing page, a Clips4Sale creator listed by bare ID costs a redirect and its listing one page past the last, and YourVids and ManyVids fetch each video's own page.
- **Listing progress.** The creator list can take a while (Clips4Sale's takes a very large number of requests), so in text mode fss says on stderr that it started (`Listing the creators of … ...`) and then periodically how many it has found so far. JSON mode prints neither.
- **Resume and refresh.** Run the same command again. A creator whose last complete scrape is within the last 30 days is skipped (`--stale` sets another window, e.g. `--stale 7d`), so the second run picks up where the first stopped, and a later one refreshes what has aged out. A creator cut off mid-scrape is marked in flight, and its next scrape walks its whole listing (see [Interrupted scrapes](#interrupted-scrapes)).
- **Refreshing.** Every marketplace refreshes the same way: each creator past the window is visited again, whatever the site's other pages say about it; no marketplace skips a creator it has not looked at. (A sitemap-based shortcut for YourVids was built and withdrawn before release, because the sitemap does not name the creator of a share of new videos.)
- **Order.** Creators cut off mid-scrape go first (always, however recent their last complete scrape), then creators never scraped completely and never tried, then the creators due for a refresh, oldest scrape first, then creators never scraped completely whose last attempt did not finish (it failed, was refused or came back partial), oldest attempt first, and last the creators cut off mid-scrape whose repair has since failed or come back partial again; otherwise the site's listing order holds. A creator that always fails therefore never holds the head of the queue, and never holds up the refreshes, with or without `--limit`. The attempts are read from the run history; an interrupted run is no attempt. A creator with no stored studio is matched to its runs and its mark through the scraper's own idea of which URLs are one creator, so a creator the listing now spells differently keeps its place. A run that is stopped early has therefore always done the most valuable work. The warning names the creators it repairs first (`repaired first:`, the first ten by URL, then "and N more").
- **Progress.** Each creator's header line carries its place in the run, e.g. `[1,204 / 3,210] Incremental scrape: …`, counted over the creators this run scrapes. Ordinary runs print no such prefix.
- **Stopping and continuing.** Ctrl-C finishes the creator in progress as far as it got, saves it, and stops. fss then says on stderr how far the run got, and only names a creator as partly stored when it really was cut off with its in-flight mark left (otherwise there is nothing to repair):

  ```
  [warn] interrupted while scraping https://yourvids.com/janedoe
         (yourvids creator 1,204 of 3,210): it is only partly stored.
         1,203 of 3,210 creators finished, 2,007 remain. Run the same command again to continue;
         this creator will be re-scraped in full first.
  ```

  The creators not reached are not listed one by one (in JSON mode they get no `skipped` line either); the summary counts them once. Exit code 3, as for any interrupt.
- **Block breaker.** If 3 creators in a row end incomplete with every lost page an HTTP 403 or 429 (a refusal or a rate limit after its retries), whether they failed outright or saved some scenes first, fss stops the run: carrying on against a ban only deepens it, and a ban often lets a creator's first page through. Only a change counts: a creator whose previous recorded run (interrupts aside) already failed or came back partial, such as a private or banned profile, neither counts nor resets the count, so a few creators that are always refused cannot stop every run. A creator never tried before, or one whose previous run worked, counts. (The run history does not record whether a failure was a 403/429, so any failed or partial previous run excludes the creator.) Those creators were not marked as scraped, so the next run retries them; wait some hours first, and consider a longer `--delay`. A creator that succeeds, or loses anything any other way (a 404, a parse error, a network error), resets the count, and a creator with nothing to sell is a success. The exit code is 1 (`transport` with reason `blocked` in JSON). A site that answers a block with a challenge page under HTTP 200 is not recognised.
- **The database is read before the question.** To count the creators due, fss reads the database before asking. Nothing is created and nothing is locked, but a database written by an older fss is migrated by that read, as the first read after an upgrade always is (see [storage.md](storage.md#moving-between-stores)), even if you then answer no.
- **`--limit N`** scrapes at most the first N creators due, in the order above. The warning still appears, and its count, estimate and question change ("Scrape the first 200 of 1,000 creators?"). Repeating the command with the same limit moves on to the next N, since the ones just scraped are now up to date.
- **An incomplete list scrapes nothing.** If any part of the creator list cannot be read, or it lists no creators, the run stops with an error before scraping: a partial list is never scraped as if it were the site.
- `fss discover <root-url>` shows the same list and counts without scraping or asking (see below).
- `fss check`, `fss detect` and the MCP tools treat the main page exactly as before: no scraper handles it as a studio. The MCP `scrape` tool refuses it. The MCP server has tools of its own for whole marketplaces, which are off unless the config allows them (see [mcp.md](mcp.md#whole-marketplaces)).

### `fss discover <root-url>`

Lists the creators of a marketplace's main page (see [Whole-marketplace scrapes](#whole-marketplace-scrapes)) without scraping any of them and without asking anything. It fetches the creator list and nothing else from the site, writes no studio data, and creates no database; the one exception is the schema migration described under `--due`.

```
$ fss discover https://yourvids.com > creators.txt
Listing the creators of https://yourvids.com ...
2,360 creators
$ fss discover https://yourvids.com --count
2360
$ fss discover https://yourvids.com --due --db > due.txt
17 of 2,360 creators due
$ fss scrape --targets-from due.txt --db
```

- **Output.** One creator URL per line on stdout, in the site's order, and nothing else there; a one-line count goes to stderr, after the listing progress the scrape prints (see above). Creators the site reports as having nothing to sell are not listed and are counted on stderr. `--count` prints only the number.
- **`--due`** lists only the creators a marketplace scrape would scrape now (not scraped completely within the window, cut-off ones included), in the order that scrape would use: cut off mid-scrape, then never tried, then the oldest scrape first, then tried but never scraped completely, oldest attempt first, then cut off with a repair that failed again. `--stale 7d` changes the 30-day window, as for `fss scrape`. The database is the one `--db`, the configured `db:` or the default location names, opened without creating it: if the file does not exist, every creator is due. Reading what is due migrates a database written by an older fss, as it does for `fss scrape` (see Whole-marketplace scrapes), even for `--due` or `--format json` alone. Write `--db=path`, not `--db path`.
- **Delay.** The listing is paced with the delay `fss scrape` would use for the site (`--delay`, `--site-delay`, `site_delays:` or the scraper's suggestion).
- **An incomplete list prints nothing.** If part of the list cannot be read, or the site lists no creators, stdout stays empty and the exit code is 1; Ctrl-C exits 3, also with nothing on stdout. A URL that is not a supported marketplace's main page is an `unsupported_url` error (exit 1) naming the supported marketplaces.
- **`--format json`** prints one envelope with the numbers the scrape warning shows (creators found, due, up to date, the delay a run would use, the time estimate) and the creators; it always reads the database for them. See [json-output.md](json-output.md#discover).

### Relabelling a scrape: `--performer` / `--studio`

One performer's catalogue is often spread over several sites that each credit
her differently. Scraping them all under one name files every scene together
instead of leaving the store with an alias per site:

```bash
fss scrape https://siteA.com https://siteB.com https://siteC.com \
  --performer "Becky Sharp" --studio "Becky Sharp"
```

Both flags apply to **every URL in the invocation**, and both **replace** rather
than merge — the point is to drop the site's spelling, and a scene that kept
both would hold one person under two names. On a scene the site credited to
several people, the co-stars are replaced too, so this fits solo-performer sites
and is lossy elsewhere. Pass every name you want kept:

```bash
fss scrape https://siteA.com --performer "Becky Sharp" --performer "Rawdon Crawley"
fss scrape https://siteA.com --performer "Becky Sharp, Rawdon Crawley"   # same thing
```

The override applies to the scenes a run **scrapes**, not to everything already
stored. It is applied where the run collects scenes, before merging, before
`preserveEnrichment` and before the save, so every mode sees it. An incremental run therefore relabels only what it re-collects; use
`--full` or `--refresh` to relabel a whole catalogue. The run prints what it is
doing (`overriding: performers → …`) so the relabel is not invisible.

`--studio` is not `--name`: `--name` is the studio's label in the SQLite
`studios` table, while `--studio` is the per-scene `Studio` field. On a network
scraper whose scenes carry sub-brands (Gamma, Empire Stores, Trix Video),
`--studio` flattens them all to the one value.

**Effect on `fss stash import`:** performers are safe — the import seeds a
scene's performer list from what Stash already has and only appends, so a name
dropped here is never removed from Stash, merely no longer added by FSS. A
brand-new Stash scene, though, gets only the names you supplied. `--studio`
does replace the Stash studio, since a scene has exactly one.

### `fss list-scrapers`

Prints all registered scrapers and the URL patterns each one handles.

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--markdown` | bool | false | Output as a markdown table (useful for docs) |
| `--format` | string | `text` | `json` for one JSON document on stdout; cannot be combined with `--markdown`. See [json-output.md](json-output.md#list-scrapers) |
| `--match` | string | _(none)_ | Only scrapers matching this: a URL or domain (anything with `.` or `://`) lists the scrapers that handle it, anything else is a case-insensitive substring of the scraper ID |

### `fss list-studios`

Lists all studios in the SQLite database with their site and last-scraped timestamp; `(interrupted)` after the timestamp marks a studio whose last scrape was cut off, which its next scrape walks in full. Needs a database: pass `--db`, or set `db:` in the config file and omit the flag. `--format json` prints the list as JSON ([json-output.md](json-output.md#list-studios)).

Without the flags below it prints every studio, oldest first. Giving any of them switches to paged mode, done in the SQLite query, which is what a database of tens of thousands of studios needs. The flags mirror [`fss scenes`](#fss-scenes), so sorting is descending unless `--asc` is given.

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--filter` | string | _(none)_ | Only studios whose name or URL contains this text. Case-insensitive for ASCII; `%` and `_` match themselves |
| `--sort` | string | `added` | `added`, `name` or `scraped`. Studios with no name, or never scraped, come last in either direction; ties break on URL |
| `--asc` | bool | false | Sort ascending |
| `--limit` | int | 50 | Page size (max 500) |
| `--offset` | int | 0 | Studios to skip |

Text output in paged mode ends with an `N of TOTAL` line.

A database that does not exist yet is listed as empty and is **not** created. `fss scenes --db` on one is an error ("no studios tracked in …", `ok: false`, exit 1), as is `fss export` (`invalid_args`); neither creates it. `fss doctor` reports a configured database that does not exist yet as a `SQLite` warning and creates nothing. `scrape` and `import` create the database, and so may `forget --restore --apply`, which writes to it.

### `fss creators`

Lists the creators defined in `creators.d`, with each store's last scrape date when a database is configured. See [creators.md](creators.md).

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--creators-dir` | string | _(from config)_ | Directory of creator YAML files |
| `--name` | string | _(none)_ | Only creators whose name or an alias contains this text (case-insensitive) |
| `--limit` | int | 50 | Page size (max 500) |
| `--offset` | int | 0 | Creators to skip |
| `--format` | string | `text` | `json` for one JSON document on stdout. See [json-output.md](json-output.md#creators) |

Without `--name`, `--limit` and `--offset` it lists every creator. With any of them it lists one page, and the first line reads `N of TOTAL creator(s)`.

### `fss creators suggest`

Proposes `creators.d` files by clustering the studios you already scrape, on shared names and shared dominant performers. Prints for review by default.

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--write` | bool | false | Write the proposals into the creators directory instead of printing them |
| `--force` | bool | false | With `--write`, overwrite creator files that already exist |
| `--include-single` | bool | false | Also propose creators whose catalogue is on a single storefront |

Plus the shared [scene-source flags](#scene-sources-fss-stash-import-fss-identify-fss-compare-fss-creators-suggest).

### `fss scenes`

Browse the scraped scenes one page at a time, from the JSON store or the SQLite database. Read-only.

```
fss scenes [source flags] [filters] [--sort KEY] [--asc] [--limit N] [--offset N] [--brief] [--format text|json]
```

| Flag | Meaning |
|---|---|
| `--json`, `--dir`, `--db` | Scene source (same as the other scene commands) |
| `--from-studio`, `--from-performer`, `--from-creator`, `--creators-dir` | Restrict by studio, performer or creator |
| `--include-deleted` | Also list scenes a `--refresh` marked as removed |
| `--title TEXT` | Title contains TEXT (case-insensitive) |
| `--tag TAG` | Has this tag; repeatable, any match (case-insensitive) |
| `--site ID` | Only this site ID |
| `--since DATE` / `--until DATE` | Release date range; scenes without a date never match |
| `--added-since DATE` | First scraped on or after DATE (`firstSeenAt`) |
| `--only-deleted` | Only removed scenes |
| `--removed-since DATE` | Removed on or after DATE (implies `--only-deleted`) |
| `--sort KEY` | `date` (default), `added`, `scraped`, `removed`, `title` |
| `--asc` | Ascending; the default is descending |
| `--limit N` | Page size: `0` means the default 50, otherwise 1 to 500 (anything else is `invalid_args`) |
| `--offset N` | Scenes to skip |
| `--brief` | Blank description, priceHistory, tags, categories and preview |
| `--format text\|json` | Output format |

Dates are `YYYY-MM-DD` or RFC3339; `--until` with a plain date includes that whole day. Scenes without the sort key's value (no date, not deleted for `removed`) sort last in either direction; ties break on siteId, id, studioUrl, so paging is stable on both stores. Deleted scenes are hidden unless `--include-deleted`, `--only-deleted` or `--removed-since` is given. Zero matches is success with `total: 0`.

Text mode prints `date  siteId  title  url` per scene (`-` for no date) and an `N of total` footer.

#### Look up a scene by title and performer

Combine `--title` and `--from-performer` to find a scene in the catalogues you have already scraped:

```bash
# JSON files in the configured out_dir (the default source)
fss scenes --title "bohemia" --from-performer "Irene Adler"

# JSON files in another directory
fss scenes --dir ./data --title "bohemia" --from-performer "Irene Adler"

# the SQLite database, as JSON for a script
fss scenes --db --title "bohemia" --from-performer "Irene Adler" --format json --brief
```

```
2025-03-10  example  A Scandal in Bohemia  https://example.com/scenes/1001
1 of 1
```

- A scene must match both flags. `--title` matches part of the title; `--from-performer` needs the whole name. Both ignore case.
- Repeating `--from-performer` matches scenes with any of the names.
- `0 of 0` means nothing matched. Try `--title` alone to see how the performer is spelled in the store, or add `--include-deleted` for scenes the site has removed.
- A configured `db:` does not change the source: without `--db` the command reads the JSON files.

#### What `fss scenes` writes

Nothing needs switching on to make the lookup read-only: there is no `--apply` or `--dry-run`, because the command has no write mode. It contacts no site, changes no scene, and never creates a missing database.

The one exception is the database layout. If `--db` points at a database last written by an older fss, the first command to open it, `fss scenes` included, upgrades it in place. To look at such a database without touching the original, copy it while no fss is running and read the copy:

```bash
cp /path/to/fss.db /tmp/fss-copy.db
fss scenes --db=/tmp/fss-copy.db --title "bohemia" --from-performer "Irene Adler"
```

### `fss mcp`

Runs a Model Context Protocol server over stdin and stdout, for AI clients that cannot run a shell. It exposes the read-only commands as tools, `fss stash unmatched`, `fss cove unmatched` and [`fss catalog`](#fss-catalog-gaps) among them, plus `scrape`, which only adds or updates scenes. With `mcp.allow` in the config, an assistant can do more: import into Stash and Cove, undo that, write `.nfo` files, forget studios and scrape whole marketplaces, each after a preview, restore forgotten studios, and run full and refresh scrapes, which can delete stored scenes or mark them as removed. See [mcp.md](mcp.md) for setup and the tool list.

| Flag | Description |
|---|---|
| `--db[=path]` | Serve the scene tools from the SQLite store instead of the JSON files in `out_dir`. The file must exist |
| `--hide-names` | Leave the names in your library (file names, paths, titles, people, studios) out of every answer, for assistants that send what they read to a provider. The importing tools are then not offered. Also `mcp.hide_names` in the config. See [mcp.md](mcp.md#hiding-the-names-in-your-library) |

### `fss compare`

Compares each creator's catalogue across the storefronts they sell it on: what each store holds, which titles overlap, where each shared title is cheapest, and what only one store carries. Full detail in [compare.md](compare.md).

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--top` | int | 10 | How many of the widest price gaps to list per creator |
| `--exclusives` | bool | false | Also report, per store, how many titles only it carries |
| `--csv` | string | _(none)_ | Write every shared title to this CSV file |
| `--format` | string | `text` | `json` for one JSON document on stdout. See [json-output.md](json-output.md#compare) |

Plus the shared [scene-source flags](#scene-sources-fss-stash-import-fss-identify-fss-compare-fss-creators-suggest).

### `fss catalog gaps`

Lists what a studio, performer or creator published that a Stash or Cove library lacks. It only reads. Matching, buckets and limits are described in [catalog.md](catalog.md).

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--in` | string | _(the one in the config)_ | Which library: `stash` or `cove`. Needed when the config file sets both or neither |
| `--bucket` | []string | _(all)_ | List only `missing`, `gone`, `uncertain`, `local_only` or `owned`. The counts stay complete |
| `--not-linked` | bool | false | List only owned works whose videos have no metadata server entry |
| `--whole-library` | bool | false | Read every video, not only those of the chosen performer or studio |
| `--limit` | int | 50 | How many entries to list, 0 for all |
| `--offset` | int | 0 | Entries to skip |
| `--format` | string | `text` | `json` for one JSON document on stdout. See [json-output.md](json-output.md#catalog-gaps) |

One of `--from-studio`, `--from-performer` and `--from-creator` is required. The other shared [scene-source flags](#scene-sources-fss-stash-import-fss-identify-fss-compare-fss-creators-suggest) work too, except `--include-deleted`: removed listings are always read.

### `fss catalog dates`

Lists library videos dated later than the earliest date a store gives for the same work, and videos without a date where a store has one. It changes nothing. See [catalog.md](catalog.md#dates).

It takes `--in`, `--whole-library`, `--limit`, `--offset`, `--format` and the scene-source flags as `fss catalog gaps` does, and:

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--status` | []string | _(all)_ | List only `later` or `no_date`. The counts stay complete |
| `--one-day` | bool | false | Also list a date that is one day late |

### `fss catalog stores`

Lists the store pages the server knows for performers with many videos without metadata, each as `scraped`, `supported` or `unsupported`. It fetches none of them. See [catalog.md](catalog.md#stores).

It takes `--in`, `--limit`, `--offset`, `--format`, `--json`, `--dir` and `--db`, and:

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--min-videos` | int | 10 | Only performers with at least this many videos without metadata |
| `--performer` | string | _(none)_ | Only this performer, however few videos |

### `fss import <file-or-dir> ...`

Loads studio JSON files into the SQLite database. Directories contribute their `*.json` entries (not recursive); a JSON file in a directory that is not an object or has no `studioUrl` key (the Stash import changelog, run history) is skipped with a one-line `note:` on stderr, while a file named on the command line must be a studio file or it fails. Each file's own `studioUrl` decides which studio it belongs to — filenames are never parsed, since `Slugify` is lossy.

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--db` | string | _(from config)_ | Target database (`--db` alone uses the default path; `--db=/path` for a custom one) |
| `--replace` | bool | false | Make each file authoritative: delete stored scenes it does not contain |
| `--torrents` | []string | _(none)_ | Also keep the metadata in `.torrent` files: a folder, searched recursively, or one file. Repeatable. With it, naming a studio file is optional. Cannot be combined with `--replace` |
| `--dry-run` | bool | false | Report what would be imported without writing. Creates nothing, including the database itself |

The database schema is a superset of the JSON layout, so nothing is lost. By default the file is *merged* into the database: scenes present in both take the file's values, price history is carried forward (a stored lowest price with no history behind it is kept), fields the file omits keep their stored values, and scenes only in the database are left alone.

**Files are processed oldest-first by modification time.** Merging is last-write-wins per field, so processing order decides which version of a re-scraped studio survives — and ordering by *name* made that depend on filenames. A second download saved as `studio (1).json` sorts before `studio.json`, so the newer file would have been overwritten by the older one. When two files in one run describe the same studio, both are named in a warning.

```bash
fss import --db ./out/                      # every studio file in ./out
fss import --db=/custom/path.db studio.json # one file into a custom database
fss import --db --torrents ./torrents       # the metadata of .torrent files
```

#### Keeping the metadata of torrents

`--torrents` stores what FSS reads from `.torrent` files, so that you can delete them afterwards:

```console
$ fss import --db --torrents ./torrents
Loading torrents... from ./torrents
Torrents: imported 8: 8 new, 0 changed, 0 already stored
Their 8 video file(s): 5 described, 3 with too little text or several descriptions
The database holds torrent data of 8 video file(s)
```

- `fss identify --db` then uses it for the videos it belongs to. See [identify.md](identify.md#torrent-data-in-the-database).
- `fss stash import` and `fss cove import` use it with `--db --db-torrents`. See [stash.md](stash.md#torrent-data-in-the-database).

Importing the same torrents again changes nothing, and new ones are added to what is stored. The order does not matter: the result is that of one import with all of them.

Copies of one torrent count as one, for example a copy with metadata and one without, or one whose title was edited. FSS uses the copy with the most metadata, and of equal ones the one created last. What it lacks is taken from the others, so a poorer copy never removes a title or description. If a different torrent with one video has a file with the same name and size, FSS cannot tell which one is right: that video is no longer described, and the output names it. Importing one of the two again does not decide it. To start over, run `fss forget https://torrents.invalid --apply` and import only the torrents you want. That address is a placeholder for all stored torrent data; it does not exist and is never contacted.

Before you delete the `.torrent` files, note what is lost with them. A video that you renamed can be recognised by its contents only from the `.torrent` file. From the database it needs its original name, or a size no other stored file has together with a length or a file name that agrees. The tracker addresses, page links, comments and infohashes are not stored either, so the database cannot give you the torrents back. What is stored, and where, is described in [storage.md](storage.md#data-from-torrents).

If the database is damaged, FSS may report stored torrents that cannot be read. The others are still used. To repair it, import the same torrents again. If that does not help, run `fss forget https://torrents.invalid --apply` first.

### `fss export [studio-url ...]`

Writes studio JSON/CSV files out of the SQLite database, named exactly as the flat store names them. With no arguments, every tracked studio is exported.

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--db` | string | _(from config)_ | Source database |
| `--output`, `-o` | string | `json` | Export format(s): `json`, `csv`, or `json,csv` |
| `--out-dir` | string | `.` | Output directory |
| `--force` | bool | `false` | Overwrite an existing JSON file that holds scenes the database lacks |

A studio the database does not hold is an error, never an empty file, and a file in the output directory (often the flat store itself) holding scenes the database lacks, or that cannot be read, is left alone (with its CSV) unless `--force`; `scrape --db` skips its own export of such a file with a warning. File names come from the canonical studio URL, so differently spelled URLs write one file, and the studio's flat-store lock is held while writing.

```bash
fss export --db --out-dir ./out -o json,csv
```

A JSON → database → JSON round trip is lossless except for sub-second timestamp precision, which SQLite has never stored (times are written as RFC 3339 to the second).

### `fss forget [studio-url ...]`

Removes studios from the store `fss scrape` writes to: the database when `db:` is configured or `--db` is passed, otherwise the JSON files in `out_dir`. **Nothing is removed without `--apply`**: the default is a dry run listing each studio with its scene, price-snapshot and run-record counts. A dry run, `--restore` included, only reads: it never creates or upgrades the database (the one exception is the preview `--all --apply` shows before asking for `DELETE`, which upgrades it even if you then decline). On a database written by an older fss it stops with an error instead; `--apply` upgrades the database first and then goes ahead (see [storage.md](storage.md#a-dry-run-only-reads)).

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--apply` | bool | false | Actually remove. Without it nothing is written, not even the trash folder |
| `--creator` | string | | Forget every store of this creator, enabled or not (repeatable; combines with URLs) |
| `--all` | bool | false | Forget every studio in the store. Cannot be combined with URLs or `--creator` |
| `--yes` | bool | false | With `--all --apply`: confirm without typing `DELETE`. Required with `--format json` or when stdin is not a terminal |
| `--files` | bool | false | Also remove the studios' exported JSON/CSV files from `out_dir` (moved into the trash) |
| `--restore` | bool | false | Restore from the trash: the newest folder, or the one named as the argument. Dry run unless `--apply` |
| `--db` | string | _(from config)_ | Database to forget from (`--db=""` for the JSON files). Write `--db=/path/x.db`: with a space, the path becomes a studio argument and `forget` refuses it |
| `--out-dir` | string | _(from config)_ | The flat store's directory, and where `--files` looks for exports |
| `--creators-dir` | string | _(from config)_ | Creator YAML directory for `--creator` |
| `--format` | string | `text` | `json` for a machine-readable result (see [json-output.md](json-output.md#forget)) |

```bash
fss forget https://www.clips4sale.com/studio/12345          # dry run
fss forget https://www.clips4sale.com/studio/12345 --apply  # remove it
fss forget --restore                                        # list the trash, show what would come back
fss forget --restore --apply                                # bring back the newest
fss forget --restore 20261206T101500Z --apply               # bring back a specific one
fss forget --all --apply                                    # everything; asks you to type DELETE
```

**The undo.** Before deleting anything, `--apply` writes every studio it is about to remove into a trash folder, `forgotten/<timestamp>/` in fss's data directory (`~/.local/share/fss` on Linux, `~/Library/Application Support/fss` on macOS, `%LOCALAPPDATA%\fss` on Windows — the directory that also holds the default database). That applies to the JSON store as well. Each studio is an ordinary studio JSON file under `studios/`, the same format `fss export` writes, with its scenes (soft-deleted ones included, with their `deletedAt`), price history and `firstSeenAt`; `manifest.json` records the studio row, run history and which store it came from. The trash is written and synced to disk completely before the first delete; if that fails, nothing is deleted. `fss forget --restore --apply` brings back **only studios that are absent from the store now**: a studio that has been scraped (or restored) since is reported as `skipped`, with the reason, and left exactly as it is, because merging the old copy over it would roll back its titles, soft-delete state and `scrapedAt`. To merge a skipped studio by hand on SQLite, `fss import --db=… <trash folder>/studios/<studio>.json` (the skip message gives the command); for a trash made by `--all`, which holds a database copy instead of studio files, the message gives `fss export --db=<copy> --out-dir fss-merge <studio>` followed by `fss import --db=… fss-merge`; on the JSON store, copy the files from the trash's `studios/` over yours. A restored SQLite studio goes in the way `fss import` does, with its name, `added_at` and `last_scraped_at` put back. A restored JSON-store studio is exact: its files go back byte for byte under their original names and modification times, variant spellings included. Run history is merged by start time, so runs the studio gained since are kept and the trashed ones are added around them. A studio's `fss doctor --ack` acknowledgement is removed with it, kept in the trash and put back unless you acknowledged it again since. So is its interrupted-scrape mark (see [Interrupted scrapes](#interrupted-scrapes)): a studio cut off before the forget comes back marked, and its next run walks its whole listing; trash from an older fss restores unmarked. A restore that fails or is interrupted does not leave the studio half in. On a database each studio is restored in one transaction, so a failure or a kill leaves nothing of it and the next restore starts clean. On the JSON store a failure removes the files it wrote, and after a kill the next restore sees the note in the trash folder and finishes that studio, but only when every file of the studio is still byte for byte the trashed copy and no other file names it; otherwise it is skipped as already in the store. The trash folder is kept after a restore, and restoring again skips whatever is back by then. A trash from a forget that was killed part-way restores only the studios it had finished removing. One whose delete began but is not known to have finished is restored on a database when the database's record of forgotten studios shows that this trash's forget deleted it and nothing stored it since; otherwise, and always on the JSON store, it is skipped with the command for merging it by hand, since it may have been scraped or forgotten again since. It restores only into the store it came from and refuses otherwise. The list of trash folders also names the copies that a full scrape by the [MCP server](mcp.md#getting-dropped-scenes-back) made (`copied before a full scrape`); `--restore` without a name passes over them. **Trash older than 30 days is deleted at the start of the next `fss forget --apply`**, which says so; there is no other way the trash is cleaned up, and no undo after that.

What goes:

- **Database:** in one transaction per studio, its scenes, their performer/tag/category and external-ID rows, its price history, its `studios` row, its `scrape_runs` history and its `fss doctor --ack` acknowledgement. Names no other studio uses are then pruned, as `fss doctor --prune` would (the counts are reported).
- **JSON files:** every studio file naming the studio, including older variant spellings of its URL, and its lines in `fss-runs.jsonl`, its acknowledgement and its interrupted-scrape mark. The studio's lock file in `.locks` is gone once the forget releases it.
- **Exported files** (`--files` only): JSON files in `out_dir` naming the studio and their CSVs, or for the JSON store the studio's CSVs. They are your outputs, so without `--files` they are never touched; the dry run lists them. They are moved into the trash's `files/` folder and are not put back by `--restore` (run `fss export` again).

Run history is deleted with the studio rather than kept (and is in the trash, so a restore brings it back): kept runs would name a studio that no longer exists, and `fss doctor` would go on reporting its failure streaks.

A URL goes through the same canonical key as `fss scrape` (scheme, case and trailing slash do not matter, and a site's vanity alias resolves to the URL it is stored under). A URL that is not in the library is reported as such; the command fails (exit 1) only when **none** of the studios named is there, the same rule `fss export` follows for an absent studio. Forgetting a studio twice is a clean "not in the library".

A studio that holds only an interrupted-scrape mark (a scrape killed before its first save, so `fss list-studios` does not show it but `fss doctor` warns about it) is not "not in the library": the dry run lists it as `only an interrupted-scrape mark; --apply clears it`, and `--apply` clears the mark, writes no trash and exits 0. `--all` clears every such mark too, also on a store that holds nothing else. A studio stored again before the clear keeps its mark and is reported as not removed, and the command then exits 1, as whenever a studio is not removed.

Each studio is removed under its studio lock, so a `forget` during a scrape of the same studio waits for the scrape to finish. If the studio changed between the trash write and the delete (new scenes, or a new run), it is written to the trash again before it goes. A studio another forget removed in the meantime is reported as `not_found`. Interrupting a run (Ctrl-C) leaves every studio either fully present or removed with its trash; the studios not yet reached are kept and listed as `not_removed`. If a delete begins and then fails (an exported file open in another program on Windows, say), the studio is reported as `partly_removed` with the error, and its trash is kept.

`--all` on a database also keeps a full copy of it in the trash (and refuses first if the disk is too full for that, after sweeping trash older than 30 days) and, once every studio is gone, vacuums the database so the file shrinks; the text output says "Space reclaimed" with the new size. A vacuum that fails or is interrupted is only a warning, since the forget itself has finished; so is a database file that could not be shrunk because another program was reading it, or that did not get smaller, and the output then says so instead of claiming space was reclaimed. With `--files`, the exports are copied into the trash before the first delete on this path too.

With a database configured, `fss doctor` lists the exported JSON files a forget leaves behind (no `--files`) as a note under its `store contents` check, which still passes: "forgotten on 2026-12-06; its file … was left in … when the studio was removed and may hold scenes that are not in the removal backup; run `fss import` on it to bring the studio back, or delete it if you no longer need it". The note comes from a record the database keeps of forgotten studios, not from the trash, so it stays after the trash is swept. The record names each file the forget left and a hash of its content, so the note covers only those files as they were then: a file rewritten since (by `fss scrape --db=` into the same folder, say) or another file naming the studio fails the check as missing from the database, as it would without the forget. Scraping, importing or restoring the studio clears it, and doctor then compares as usual. The note proves only that each file is unchanged since the forget. It does not prove the file's scenes are in the removal backup: a file written earlier (by a flat-store scrape, say) can hold scenes the database never had, and the backup holds only what the database did. So the note never says the file is safe to delete; check it, or run `fss import` on it first. A forget run without `--files` cannot remove that file afterwards, since the studio is no longer in the library to forget; pass `--files` the first time, or delete it yourself once you are sure.

**`--all`** removes every studio, and on a database also copies the whole database into the trash first (`fss.db`, taken with SQLite's own `VACUUM INTO`, which is safe on a database in use). The dry run shows its size and the free space where the trash goes; `--apply` refuses (exit 2) when the free space is clearly too small. The database file itself is kept, emptied, not deleted: its disk space is not returned until SQLite reuses it or you run `VACUUM`. On the JSON store every studio file is moved into the trash, and `.json` files that are not studio files are left alone and named. In text mode `--all --apply` asks you to type `DELETE`; with stdin not a terminal, or with `--format json`, it refuses (exit 2) unless `--yes` is passed.

### Scene sources (`fss stash import`, `fss identify`, `fss compare`, `fss creators suggest`)

These commands read previously-scraped scenes. They share one set of flags for choosing where those scenes come from:

| `--json` | []string | _(none)_ | Specific JSON files to load |
| `--dir` | string | _(config `out_dir`)_ | Directory of FSS JSON files |
| `--db` | string | _(from config)_ | Load scenes from the SQLite store instead of JSON (`--db` alone uses the default path; `--db=/path` for a custom one). Cannot be combined with `--json`/`--dir` |
| `--from-studio` | []string | _(none)_ | Only use scenes from these studios. Accepts a studio URL, a studio display name, or a per-scene studio/sub-brand name. Repeatable — any match |
| `--from-performer` | []string | _(none)_ | Only use scenes featuring these performers. Repeatable — any match |
| `--from-creator` | []string | _(none)_ | Only use scenes from this creator's storefronts, as defined in `creators.d`. Repeatable — any match |
| `--creators-dir` | string | _(from config)_ | Directory of creator YAML files |
| `--include-deleted` | bool | false | Also use scenes a `--refresh` marked as removed from the site. Skipped by default (a notice says how many), since their URLs and prices are no longer current |

**Precedence:** `--json` → `--db` → `--dir` → the config's `out_dir`. Passing `--db` together with `--json` or `--dir` is an error rather than a silent winner. Each run prints the source it resolved to.

**JSON remains the default source**, even if you have `db:` set in your config. That setting says where `fss scrape` *writes*; it does not change where these commands *read*. Reading the database is always an explicit `--db`, so setting `db:` never changes what an existing workflow reads.

A database can also hold metadata from torrents, stored by [`fss import --torrents`](#keeping-the-metadata-of-torrents). It counts as no studio, and the filters in this table do not affect it. `fss identify --db` uses it by itself; the two server imports do so only with `--db-torrents`.

With `--torrents`, `fss identify`, `fss stash import` and `fss cove import` read `.torrent` files instead of stored scenes, and the `out_dir` default does not apply. Add `--json`, `--dir` or `--db` to use both: the stored scenes are preferred, and the torrents complete them. The other flags in this table then work as usual; without one of the three they are an error. See [identify.md](identify.md#together-with-scraped-scenes) and [stash.md](stash.md#together-with-scraped-scenes).

**How `--from-studio` resolves**, most specific first:

1. A value containing `://` matches the scene's studio URL exactly.
2. A value naming a per-scene studio matches **that sub-brand only**. Scrapers record a per-scene studio name, which for a network is the sub-brand — one scrape of `sexlikereal.com` carries 705 distinct values (`SLR Originals`, `perVRt`, …). This gives you one level of grouping even though FSS records no studio hierarchy.
3. Otherwise it is matched against the studios table's display names and selects every scene under those URLs.

Step 2 comes first deliberately: a studio's display name is often *derived* from its first scene, so it is frequently a sub-brand itself. Matching display names first would make `--from-studio "SLR Originals"` select the entire network.

Names are matched canonically — case-folded with whitespace collapsed — so `"ABC "`, `"abc"` and `"ABC"` are the same studio. This is the same rule `MergeScenes` uses to deduplicate names, so filtering and merging always agree.

A filter matching nothing is an **error listing the available names**, not an empty run.

The changelog directory that `fss stash revert` reads is resolved separately from the scene source (`changelogDir`): it always comes from `out_dir`, wherever the scenes were loaded from.

**Combining filters:** repeated values of one flag are OR; different flags are AND. `--from-studio X --from-performer A` means scenes from X that also feature A.

`--from-creator` resolves to that creator's store URLs and then behaves exactly like listing them under `--from-studio` — see [creators.md](creators.md).

Note `--from-studio`/`--from-performer`/`--from-creator` filter the **FSS metadata**, while `fss stash import`'s `--studio`/`--performer` filter which **Stash scenes** are queried. They apply to opposite sides of the match and combine as AND.

### Saved plans

A dry run and a run with `--apply` each match on their own. If you scrape or edit something in between, the second can do something else than the first showed. A saved plan avoids that, and lets you leave out single entries. It works the same for `fss identify`, `fss stash import` and `fss cove import`:

```bash
# A dry run that also saves its outcome
fss stash import --db --save-plan plan.json

# Show what the plan would do now, then do it
fss stash import --apply-plan plan.json
fss stash import --apply-plan plan.json --apply

# Only some entries
fss stash import --apply-plan plan.json --only 42,87 --apply
```

`--apply-plan` does not match again and does not read the scenes or torrents. What to write is in the plan, so options that decide that (such as `--db`, `--fields`, `--cover` or `--force`) are refused beside it. Only these can be given: `--apply`, `--only`, `--format`, the address and key of the server, `--no-report` for `identify`, and `--cover-allow-private` or `--poster-allow-private`. The last two must be given again if you need them, because a plan cannot grant access to private addresses.

`--only` takes the IDs of the entries: for the imports the scene or video ID of the server, for `identify` the `id` that the saving run prints below each file. An ID that is not in the plan is an error, and nothing is written.

**What changed since is left alone.** Before it writes an entry, FSS compares it with the present state:

- `identify` checks the size and modification time of the video, and the `.nfo` beside it. An `.nfo` that appeared since is never replaced. One that was there is replaced only if the plan was saved with `--force` and the file is still the same.
- The imports read the scene again. They compare its files, whether it is linked to a metadata server, and the old value of every field the plan changes. The tags, performers and studio that the plan names must still exist under these names.

An entry that differs is listed as `CHANGED` with the reason, and the others go on. Make a new plan for it. This does not affect the exit code.

**Applying a plan twice is harmless.** What is already done is listed as `APPLIED`. After an interrupted or partly failed run, apply the same plan again to do the rest. One thing may need a new plan: a failed cover, if the scene had another before ([Stash](stash.md#saved-plans), [Cove](cove.md#saved-plans)).

With `identify --force --poster`, a poster that is not the one the plan saw stays, and the `.nfo` points at it.

Everything else is as with a direct `--apply`: the changelog and `revert`, the import tag, covers, exit codes. The changelog goes to the folder that the saving run would have used, so `revert` needs the same `--dir` as after a direct import. Cover and poster links from shops often expire, so do not keep such a plan for long.

A plan is a JSON file. It names the server or folder it was made for and works only there. It holds no API key, and nothing about trackers. It does hold titles, file names and image links, so only you can read it (mode `0600`). A cover link from a torrent that has a query, which may be personal, is left out of the plan with a warning. An existing file is replaced only if it is a plan of the same command. FSS checks the whole plan before it writes anything, and refuses one that is damaged, was saved by a newer version of the format, or names files outside its folder.

### `fss check <url>`

Checks whether a URL is supported by any registered scraper. Prints the scraper ID and its URL patterns if matched. If unsupported, prints a pre-filled link to open a new-scraper request issue on GitHub.

```bash
$ fss check https://www.brazzers.com/videos
Scraper:  brazzers
Patterns: brazzers.com, brazzers.com/pornstar/{id}/{slug}, ...

$ fss check https://example.com/unknown
Not supported: https://example.com/unknown

Request support: https://github.com/Anastylosis/FSS/issues/new?template=new_scraper.yml&url=...

$ fss check sexunderwater.com
Not supported: https://sexunderwater.com

Sex Underwater was retired on 2026-11-20: the site now serves only "This website is now closed" and every category URL 404s.
```

A site fss used to scrape is reported as retired, with the date and reason from
[scrapers.md](scrapers.md), by `check` and by `scrape`.

The scheme is optional — `fss check brazzers.com` and `fss check www.brazzers.com/videos` are read as `https://`. The same applies to `fss detect` and `fss scrape`. Pass `http://` explicitly for the handful of sites that are http-only.

`--format json` prints the answer as JSON; an unsupported URL is still exit 0 ([json-output.md](json-output.md#check)).

#### Canary: `fss check --canary <url> [-n 20]`

Runs the real scraper against the site until it has collected `-n` scenes
(default 20), then stops it, and reports how many of those scenes carry each
field and which fetches failed. **Nothing is saved**: no store is opened, so no
studio lock is taken, no file is written and no run is recorded in the
[run history](metadata.md#run-history). It is the cheap way to ask "does this
scraper still work?" before a long `--full`, after an fss upgrade, or for a new
scraper.

```bash
$ fss check --canary -n 5 https://www.example.com
Scraper:  example
Canary:   5 of 5 scenes (stopped at the limit, 3s elapsed)
Filled:
  title        100%
  date         100%
  performers   100%
  tags          60%
  duration     100%
  thumbnail    100%
  description    0%
  price          0%
Failures: 1 [1 transport]
```

`the listing ended first` instead of `stopped at the limit` means the site has
fewer scenes than `-n`. A field at 0% that the site does show is the first sign
of a parser that no longer finds it. The request pacing, cookie and content
language come from the config exactly as `fss scrape` would use them
(`delay`, `site_delays`, `site_cookies`, `site_languages`, `content_language`,
`workers`), so a canary is as polite as a scrape; failures after the canary
stops the scraper are the stop itself and are not counted.

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--canary` | bool | false | Scrape a few scenes and report fill rates and failures |
| `--scenes`, `-n` | int | 20 | With `--canary`, stop after this many scenes. Without `--canary` it is an error |

Exit codes: 0 when at least one scene came back; 1 when none did (with the
failure's code, e.g. `parse`, in JSON), when no scraper handles the URL, or for
an `-n` below 1; 3 when interrupted. A plain `fss check` of an unsupported URL
still exits 0 — the canary is a probe of the scraper, and there is none to probe.

### `fss detect <url>`

Fetches a URL once and checks the response for known platform signals (Aylo `instance_token`, Algolia API, `psmcdn.net`, ModelCentro, etc.). Reports the detected platform and corresponding util package. Useful when deciding whether a new site needs a standalone scraper or belongs to an existing shared package.

```bash
$ fss detect https://www.teenmegaworld.net
Platform: Teen Mega World
Package:  tmwutil
```

If the URL is already supported by a registered scraper, it reports that instead of fetching. `--format json` prints the result as JSON ([json-output.md](json-output.md#detect)).

### `fss doctor`

Checks environment health: config file, scraper registry, database writability, Stash connectivity, `ffprobe` availability, and network egress.

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--prune` | bool | false | Delete performer/tag/category rows no scene references any more |
| `--ack` | string, repeatable | | Acknowledge a studio's flagged scrape history instead of running the checks; see below |
| `--format` | string | `text` | `json` for every check as JSON on stdout. See [json-output.md](json-output.md#doctor) |

Each check is `ok`, `warn` or `FAIL`. Only a failure makes the exit code 1; the last line reads `All checks passed.`, `Passed with warnings — see above.` or `Some checks failed — see above.`. These are warnings, not failures, because a healthy install meets them:

- no config file in any location `fss` searches (`$XDG_CONFIG_HOME`, then `$XDG_CONFIG_DIRS`; the check names the file in use);
- no network: `HTTP egress` cannot reach GitHub (no route, DNS failure, timeout). A reply with an HTTP error status or a certificate error is still a failure;
- a configured `db:` and an `out_dir` that does not exist, since the export after a scrape creates it. An `out_dir` that exists but is not a directory or not writable is a failure, because that export would fail;
- a configured database that does not exist yet (`scrape` or `import` creates it).

A Stash you configured (`stash.url` or `stash.api_key` in the config file) that does not answer stays a failure; only the built-in default `http://localhost:9999` with nothing set not answering is a warning. Cove is checked the same way (`cove.url` or `cove.api_token`; default `http://localhost:5073`). It also fails when Cove has authentication on and no token is set, or when the token is rejected, and warns when the server's version is not the tested one. A database that exists but cannot be opened is a failure too (`store contents`, `junction foreign keys` and `vocabulary` report the error).

The `vocabulary` check counts entity rows nothing links to. `Save` deletes a scene's junction rows but never the shared `performers`/`tags`/`categories` rows they pointed at — the entity may still belong to another studio, and proving otherwise costs a full scan of the junction table, which is exactly what `Save`'s content-hash short-circuit exists to avoid (recording one new scene in a 59k-scene studio once issued about 296,000 statements). So they accumulate, and this is where they get cleared.

A non-zero count is worth reading before pruning: a cluster of near-miss names (`Tockings`, `Triptease`, `Eductress`) is the fingerprint of a parser that briefly truncated what it wrote, long after the junction rows were corrected.

**Studios stored twice.** With a database configured, doctor warns (never fails) when two or more stored studio URLs are really one studio. The check is called `studios stored twice`, sits in the `Database` section and is absent when nothing is found; the JSON-store (`out_dir` only) setup has no such check. Two signals, both read from the database alone, with no network:

- **Identity.** The scraper for the site says the keys name one studio (a Clips4Sale studio stored as `/studio/123/old-name` and `/studio/123/new-name` after a rename, say). Only the marketplace scrapers can tell (`yourvids`, `iwantclips`, `manyvids`, `clips4sale`, `loyalfans`, `fanseven`).
- **Same scenes.** Two keys on the same host (a leading `www.` and letter case ignored) whose live scenes, matched on site ID and scene ID, overlap: each side shares at least 90% of its own scenes with the other, and each has at least 5. A model page that is part of the studio's full listing, two studios on one site with different scenes, the same IDs under different site IDs, keys on different hosts, and studios under 5 scenes are not flagged; neither is a pair that overlaps by 89%. A scene held by more than eight keys at once (a studio stored under many spellings) does not count towards a pair. Soft-deleted scenes do not count.

Each group is listed with its URLs, scene counts and last scrape date. fss never merges or deletes them itself. Decide which URL to scrape from now on, then remove the other with `fss forget <url>` (a dry run) and `fss forget <url> --apply`; the removal is undoable (see the undo under [`fss forget`](#fss-forget-studio-url-)). The text names the first ten groups and counts the rest; `--format json` lists all of them. On a large database the scene signal reads the scenes of every key that has a similar-sized partner on its host, so it can take a few seconds.

The `SQLite` check also fails when a migrated database is missing one of its
tables (`missing table(s): scrape_runs`), which a migration should have created.

**Scrape history.** Once `fss scrape` has recorded runs (see
[metadata.md](metadata.md#run-history)), doctor reads them from the active store
— the configured database, or `fss-runs.jsonl` in `out_dir` — and adds a
`Scrape history` section whose first line names what it read
(`read from the database /path/fss.db` or `read from out/fss-runs.jsonl`). With
a `db:` configured it reads only that database: a `fss-runs.jsonl` left in
`out_dir` from flat-store scrapes is not read, and a database that does not
exist yet shows no section. The section has these checks. Each fails and names
the studios it flags:

| Check | Flags a studio when |
|---|---|
| `fill rates` | A field (title, date, performers, tags, duration, thumbnail, description, price) is filled on more than 30 points fewer of its recent fresh scenes than of the runs before them, e.g. `tags 0% (was 76%)`. Recent and earlier runs are each pooled until they hold at least 10 fresh scenes (up to five runs), so a two-scene incremental cannot decide alone |
| `scene counts` | Its latest complete traversal (no fetch losses, no early stop) collected under half the median of up to five such runs before it, and that median is at least 10 |
| `run outcomes` | Its last three runs all came back `partial`, `failed` or `refused`. Interrupted runs are skipped, not counted |

This is what catches slow parser decay. `preserveEnrichment` carries stored
values forward, so a parser that stopped returning tags in March looks healthy
on every re-collected scene; only the *fresh* scenes show it, and only the
history can compare them. A store with no recorded runs and no interrupted-scrape mark shows no section, so
doctor's output is unchanged until the first scrape after upgrading.

**Interrupted scrapes.** When a studio's last scrape was cut off (see
[Interrupted scrapes](#interrupted-scrapes)), the `Scrape history` section also
shows an `interrupted scrapes` check. It is a warning, never a failure, and
lists each marked studio with the time its scrape was cut off and the command
that repairs it (`fss scrape <url>`, which walks the whole listing once). The
text names the first ten studios and counts the rest; `--format json` lists all
of them. It is absent when no studio is marked. A mark whose studio has nothing
stored (the scrape was killed before its first save, and the creator is gone
from the site, say) is cleared with `fss forget <studio-url> --apply`.

**Acknowledging a flag.** A flag is a fact about past runs, so it keeps failing
doctor until enough healthy runs bury it, even when the cause was deliberate: a
`--force` scrape after the site really did shrink its catalogue leaves
`scene counts` failing for several runs. `fss doctor --ack <studio-url>` records
that you have seen the studio's flags as they stand now (repeat `--ack` for more
studios; it does not run the other checks). The URL is matched like any studio
URL, so a trailing slash or `www.` makes no difference.

```
$ fss doctor --ack https://example.com/studio
Acknowledged 1 flag(s) for https://example.com/studio:
    https://example.com/studio: 30 scenes on the last complete run, median 100 before
```

Doctor then lists those flags as `acknowledged: …` under the check, which passes.
The acknowledgement covers what was seen, not what follows: it lapses, and the
studio fails again, as soon as a run recorded after it comes back `partial`,
`failed` or `refused`, or when a flag's figures change. Acknowledging a studio
with no flags says so and writes nothing; a studio with no recorded runs is an
error (`invalid_args`), and no studio is acknowledged when any is unknown.
`--ack` cannot be combined with `--prune`.

### `fss completion <bash|zsh|fish|powershell>`

Generates shell completion scripts. Usage:

```bash
source <(fss completion bash)           # bash
fss completion zsh > "${fpath[1]}/_fss" # zsh
fss completion fish | source            # fish
```

### Exit codes

**Release note:** commands now exit non-zero when they did not fully succeed. Scripts and cron jobs that treated every run as success should be reviewed.

| Code | Meaning |
|------|---------|
| 0 | Success. A traversal that merely came back incomplete (some pages failed but scenes were saved) still exits 0. A problem reported beside a complete scene, such as a release date the scraper could not read, does not make a traversal incomplete. |
| 1 | Failure: an error, any `scrape` target failing, `stash import --apply` with failed scenes, `fss import` with unreadable or unsaveable files, or a `fss doctor` check failing. |
| 2 | A save was refused or declined and nothing was written: the 0-scene guard, or a coverage-collapse, field-churn or all-new prompt answered no or skipped because stdin is not a terminal (`--force` overrides all of them). Also a whole-marketplace scrape not confirmed (answered no, or no terminal and no `--yes`), `fss forget --all --apply` not confirmed, too little free space for its database copy, and `fss forget --restore` into a store the trash did not come from. |
| 3 | Interrupted by SIGINT/SIGTERM, or through stdin under `scrape --cancel-on-stdin-eof`. Partial results may have been saved; later targets did not run. `stash import --apply` and `cove import --apply` also exit 3 then, even if a scene failed before the interrupt, and what they changed so far is in the changelog. With `--torrents` a dry run does too. |

With several `scrape` targets the most severe code wins (3, then 1, then 2). Errors print once, without the flag list.

With `--format json` the codes are the same, the JSON `ok` field is true exactly when the code is 0, and `error.code` says why in a word (`refused`, `transport`, `invalid_args`, …). See [json-output.md](json-output.md#error-codes).

### `fss config init`

Creates a default config file at the XDG config path (e.g. `~/.config/fss/config.yaml`). Fails if the file already exists; an empty file counts as no config and is replaced. The file is written to a temporary name and renamed into place, so an interrupted run leaves no partial file. Two `config init` runs started at once create the file once: the other reports that the config already exists. They take turns through a lock file next to the config (`config.yaml.lock`, left in place). Where the filesystem has no hard links (FAT, exFAT, some network shares) the name is empty for an instant before the full file appears, which fss reads the same as no config. On a filesystem that cannot lock, an existing empty file is not replaced: delete it and run `config init` again.

`--db` turns the database on in the new file: `--db` alone writes `db: 'default'` (the standard location, e.g. `~/.local/share/fss/fss.db`), `--db=/path/to/fss.db` writes that path. It also writes `out_dir:` as the absolute path of an `export` folder in the data directory that holds the default database (e.g. `~/.local/share/fss/export`, `%LOCALAPPDATA%\fss\export` on Windows), so studio files do not depend on the folder fss is started from. Nothing else in the file differs from the plain default, and an `out_dir` already in the file is never changed. The folder is created when fss first writes there. `--format json` prints the path, whether it was created, the `db:` value and the `out_dir:` value written ([json-output.md](json-output.md#config-init)).

### `fss config set <key> [value]`

Changes one top-level setting in the config file in use, leaving every other byte as it was: comments, order, unknown keys, quoting, line endings and a byte-order mark. Only `db`, `delay`, `out_dir` and `output` can be set.

```bash
fss config set db default       # database on, standard location
fss config set db ""            # database off on purpose: flat JSON files only
fss config set db --unset       # remove the key, so fss decides
fss config set delay 750
fss config set out_dir /home/you/fss-export   # absolute path only
fss config set output json,csv
```

`db ""` and `--unset` are different on purpose: an explicit empty value is a choice of the flat store, an absent key is no choice at all (see [Enabling](#enabling)). Strings are written single-quoted, which keeps Windows paths intact.

The key's own line is rewritten; a missing key is appended at the end. The command refuses, exits 1 and leaves the file untouched when any key appears more than once (`duplicate_key`), when the value is not valid for the key (`output` other than `json`/`csv`, `delay` over 3600000 ms, line-break characters in `db` or `out_dir`, an `out_dir` that is empty, relative or removed with `--unset`: `invalid_args`), when its value uses an anchor, alias, tag, block (`|`, `>`), flow (`[...]`) or multi-line form, when the file uses a merge key (`<<`) or holds more than one document, when there is no config file yet (run `fss config init`), or when the file cannot be read. Before replacing the file the result is loaded with the same reader every command uses and checked: the key must read as asked and no other setting may change; otherwise nothing is written. The new file goes to a temporary name in the same directory and is renamed over the old one, keeping its permissions; a symlinked config is edited at its target. `--format json` prints `{path, key, value, previous}` ([json-output.md](json-output.md#config-set)).

### `fss config get [key]`

Prints `db`, `delay`, `output` and `out_dir` as fss reads them, marking those the file does not set as `(default)`; with a key it prints just that value, and a key other than those four is an `invalid_args` error. `--format json` adds whether each key is set, the database `fss scrape` would write to and whether it exists, and the export folder `config init --db` would choose (`defaultOutDir`) ([json-output.md](json-output.md#config-get)). An unreadable config is a `config` error.

### `fss config path`

Prints every location fss searches for the config file: the user config directory first, then each `XDG_CONFIG_DIRS` entry. The file actually in use is marked `(in use)`. `config init` creates the file at the first one. `--format json` prints the path in use, whether it exists and every searched location ([json-output.md](json-output.md#config-path)).

### `fss version`

Prints the build version, commit hash, build date and — when the build stamped one — the
channel it was shipped through. Checks for newer releases on GitHub.

```
fss v1.31.0 (abc1234, 2026-09-11, aur)
```

The channel is set at build time via `-X main.channel=…`: `aur` (built by the PKGBUILD),
`docker` (built by the Dockerfile), and `deb` / `rpm` / `release` once the release pipeline
stamps them. A build that names none — every release up to v1.31.0, a local `go build`, or
`go install` — prints the line exactly as it always did, with no channel.

Homebrew installs the release tarball unchanged, so a brew binary reports that tarball's
channel rather than `homebrew`; it is identified by its path in the Cellar instead.

`--format json` prints the version and the update check as JSON; it cannot be combined with
`--update` ([json-output.md](json-output.md#version)).

Quote this line in a bug report: which channel a binary came from is otherwise unanswerable,
and it decides whether an update should come from `fss` itself or from a package manager.

When a newer release is available and its tag carried an annotation, that message is shown
with the notice — it is where a release says what its commit list cannot:

```
fss v1.28.1 (a1b2c3d, 2026-07-30)
Update available: v1.28.1 → v1.29.0

  maintenance only, no new scrapers

  Existing scrapers are unaffected; no config or store changes.

https://github.com/Anastylosis/FSS/releases/latest
```

Releases cut from a lightweight tag simply have no such message and print the notice alone.

#### Offline: `fss version --offline`

Prints this build's version line and nothing else, without contacting GitHub, so it returns
instantly and works with no network. With `--format json` it also reports `os` and `arch`
(see [json-output.md](json-output.md#version)). It cannot be combined with `--update`.

#### Updating: `fss version --update`

Downloads the latest release for this platform, checks it against the release's `SHA256SUMS`,
and replaces the running binary. The flag is the consent — there is no prompt, and nothing
checks or downloads anything unless you pass it.

```
$ fss version --update
fss v1.31.0 (abc1234, 2026-09-11, release)
Update available: v1.31.0 → v1.32.0
https://github.com/Anastylosis/FSS/releases/latest

Updating /usr/local/bin/fss (release)
  downloading fss-v1.32.0-linux-amd64.tar.gz
  verified SHA-256 ed9be2ded6420d35
  installed v1.32.0
```

The new binary is written beside the old one and renamed over it, so the swap is atomic and a
failure anywhere before it leaves the installed fss untouched. Three things have to hold before
the replacement happens: the download matches `SHA256SUMS` (a release without that asset is
refused rather than trusted), the extracted binary actually runs and reports the new version, and
the directory is writable — if it is not, fss says so instead of half-updating. The installed
file keeps its original mode (and owner, when run as root); leftover `.fss-update-*` temp files
from an interrupted update are swept on the next one, and Ctrl+C cleans up after itself.

**Which release counts as "latest".** Both the notice and `--update` read the repository's list
of releases (one request, the newest 30) and take the highest semver among those that are
published, not pre-releases, and tagged `vN…`. They do not use GitHub's "Latest" flag, so a
differently tagged release in the same repository (the desktop app's `gui/vX.Y.Z`) can never be
announced or installed as an fss update, even if it is flagged Latest by mistake.

**It never downgrades by accident.** If the running build is newer than the latest release (a
withdrawn release, a pre-release build), `--update` refuses; `--allow-downgrade` overrides.
Versions are compared by semver, so `v1.35.0-rc1` is older than `v1.35.0`.

**Signature verification (not yet active).** The release will carry `SHA256SUMS.sig`, an Ed25519
signature over `SHA256SUMS`. Builds do not embed the public key yet, so until they do `--update`
prints `[notice] release signature verification is not enabled in this build` and relies on the
checksum alone. Once a key is embedded, a missing signature warns for one release and then
refuses; an invalid one always refuses. See [SECURITY.md](../SECURITY.md).

**It refuses when something else owns the binary.** A package manager records the file it
installed; replacing it underneath leaves that record wrong, and the next `brew upgrade` or
`apt install` puts the old version back. So a managed copy gets the right command instead:

| Install | `--update` does |
|---|---|
| Release archive, or a binary you placed yourself | Updates in place |
| Homebrew | `brew upgrade fss` |
| `.deb` | Downloads and verifies the package, prints `sudo apt install <path>` |
| `.rpm` | Downloads and verifies the package, prints `sudo dnf install <path>` |
| AUR | `yay -Syu fss` |
| Scoop | `scoop update fss` |
| Docker | `docker pull ghcr.io/anastylosis/fss:latest` |
| `go install` / dev build | `go install github.com/Anastylosis/FSS@latest` |

**.deb and .rpm.** No apt or dnf repository exists — the packages are only release assets — so
`apt upgrade` never sees a new version. `--update` therefore downloads the right package for this
machine (`amd64`/`arm64`; the `.rpm` names them `x86_64`/`aarch64`), checks it against
`SHA256SUMS`, saves it under `$XDG_CACHE_HOME/fss/updates/` (`~/.cache/fss/updates/`), and prints
the exact install command (older packages in that directory are pruned). fss never runs `sudo`
itself; run the printed command. On zypper-based systems, use `sudo zypper install` with the same path
instead of the printed `dnf` command.

Ownership is decided from two signals, because neither is enough alone: the build stamp says how
the binary was *shipped*, and the path says whether this copy is still the one that package owns.
Homebrew ships the release archive unchanged, so no stamp can name it — it is identified by its
Cellar path. Scoop is the same: a path of `<root>\apps\fss\<version or current>\` (any case, either
slash) counts only when Scoop's own `install.json` or `manifest.json` sits in that version folder. Docker is recognised by the image's own `docker` stamp; merely running inside a
container (a devcontainer, a distrobox) does not make a binary the image. A `.deb` binary you copied into `~/bin` is no longer apt's business, so it updates
in place. `/usr/local/bin` is never treated as package-owned: that is where a hand-extracted
tarball goes.

On Windows a running `.exe` cannot be overwritten, so the old binary is moved to `fss.exe.old`
and deleted on the next update.
The annotation is not repeated once you are running that release.

The update check is best-effort and never fails the command: a network error prints
`Could not check for updates: …`, and a response that carries no release tag prints
`Could not determine the latest release.` rather than advertising an update with nothing
after the arrow.

For `fss identify`, see [identify.md](identify.md).
For `fss stash` subcommands, see [stash.md](stash.md); for `fss cove`, see [cove.md](cove.md).

---

## Config file

The config file is optional. It lives at the platform's config path:

| Platform | Path |
|----------|------|
| Linux    | `~/.config/fss/config.yaml` |
| macOS    | `~/Library/Application Support/fss/config.yaml` |
| Windows  | `%APPDATA%\fss\config.yaml` |

All keys are optional — missing keys use the defaults shown below, and CLI flags always override config values. A fully commented example is [`config.example.yaml`](../config.example.yaml); to start from it:

```bash
# Linux
mkdir -p ~/.config/fss
curl -fsSL https://raw.githubusercontent.com/Anastylosis/FSS/master/config.example.yaml \
  -o ~/.config/fss/config.yaml

# macOS
mkdir -p ~/Library/Application\ Support/fss
curl -fsSL https://raw.githubusercontent.com/Anastylosis/FSS/master/config.example.yaml \
  -o ~/Library/Application\ Support/fss/config.yaml
```

```yaml
workers: 0        # int   — parallel metadata fetchers; 0 = each scraper's own default
output: json      # str   — json | csv | json,csv
out_dir: .        # str   — output directory path
db: ""            # str   — "" or absent = flat store (the default, and staying so);
                  #         "default" = ~/.local/share/fss/fss.db; or a path, absolute or
                  #         relative to the working directory (e.g. "./fss.db").
                  #         Omitting the key entirely is not the same as "" — see storage.md
delay: 500        # int   — ms between page requests; 0 disables
user_agent: ""    # str   — "firefox" (default), "chrome", or a custom UA string
notices: true     # bool  — advisory `[notice]` lines that explain rather than report;
                  #         false (or FSS_NO_NOTICES=1) silences them. Warnings and
                  #         errors are unaffected
language: ""      # str   — help-text language, e.g. "ko". "" (or a language with no
                  #         catalog) = English. Overridden by FSS_LANG and --lang.
                  #         Only help text is translated — see translations.md

creators_dir: ""  # str   — directory of one-YAML-per-creator definitions.
                  #         "" = ~/.config/fss/creators.d. Point at a clone to use a
                  #         shared set — see creators.md

site_delays:      # map[string]int — per-scraper delay overrides (overrides `delay` for matching sites)
  # manyvids: 0
  # pornhub: 2000
  # brazzers: 500

site_cookies:     # map[string]string — per-scraper Cookie header (see "Site cookies" below)
  # mydirtyhobby: "KEY=1234*5678:90:123:1"

content_language: ""  # str — content language to request where a site publishes in
                      #       several, e.g. "de". Not `language:`, which is help text.
                      #       Sites with one language ignore it

site_languages:   # map[string]string — per-scraper content language (overrides content_language)
  # mydirtyhobby: de

stashbox:         # list — stashbox instances for the stashbox scraper
  # - url: "https://stashdb.org/graphql"       # GraphQL endpoint URL
  #   api_key: "your-api-key-here"             # API key for this instance
  # - url: "https://pmvstash.org/graphql"
  #   api_key: "another-api-key"

stash:
  url: "http://localhost:9999"    # str   — Stash server URL
  api_key: ""                     # str   — API key (prefer FSS_STASH_API_KEY env var)
  tag: "fss_import"               # str   — import marker tag
  stashbox_tag: "fss_stashbox_override"  # str — tag for StashDB override tracking
  resolution_tags: true           # bool  — add 4K/FHD/HD Available tags

mcp:              # `fss mcp` settings (see mcp.md)
  # disabled_tools: [scrape, detect_platform]   # list — tools the server does not register;
                                                #        default: all are offered
  # identify_dirs:                              # map  — video libraries the identify_preview tool
  #   movies: /srv/media/movies                 #        may scan: name -> ABSOLUTE directory; names are
  #   clips: /srv/media/clips                   #        lower-case [a-z0-9_-], up to 32 characters.
                                                #        No entry = the tool is not offered
  # torrent_dirs:                               # map  — folders of .torrent files the preview tools
  #   films: /srv/torrents/films                #        may read; the same rules for names and paths
  # allow: [apply, forget]                      # list — what an assistant may do beyond that; nothing
                                                #        unless listed. apply: import into Stash and Cove,
                                                #        undo it, write .nfo files. forget: remove studios,
                                                #        with a copy in the trash. full_scrape: scrape may
                                                #        delete stored scenes or mark them as removed.
                                                #        marketplace: scrape every creator of a site
  # hide_names: true                            # bool — leave file names, paths, titles, people and
                                                #        studios of your library out of every answer;
                                                #        same as fss mcp --hide-names; default false
```

CLI flags take precedence over config values. Config values take precedence over built-in defaults.

---

## Data model

### Scene

All fields that FSS stores per scene. Fields marked _optional_ are omitted from JSON output when empty.

| Field | Type | Required | Notes |
|-------|------|----------|-------|
| `id` | string | yes | Site-specific unique ID |
| `siteId` | string | yes | Scraper ID (e.g. `manyvids`) |
| `studioUrl` | string | yes | Studio URL passed on the command line |
| `title` | string | yes | |
| `url` | string | yes | Full URL to the scene page |
| `date` | time | yes | Release / launch date |
| `description` | string | optional | |
| `thumbnail` | string | optional | URL to the main preview image |
| `preview` | string | optional | URL to the preview video clip |
| `performers` | []string | optional | |
| `director` | string | optional | |
| `studio` | string | optional | Creator / brand name |
| `tags` | []string | optional | |
| `categories` | []string | optional | Broader groupings; some sites distinguish from tags |
| `series` | string | optional | |
| `seriesPart` | int | optional | |
| `duration` | int | optional | Seconds |
| `resolution` | string | optional | e.g. `4K`, `HD`, `SD` |
| `width` | int | optional | Pixels |
| `height` | int | optional | Pixels |
| `format` | string | optional | e.g. `MP4` |
| `views` | int | optional | At time of scrape |
| `likes` | int | optional | At time of scrape |
| `comments` | int | optional | At time of scrape |
| `priceHistory` | []PriceSnapshot | optional | See below |
| `lowestPrice` | float64 | optional | Lowest effective price seen across all scrapes |
| `lowestPriceDate` | time | optional | When that lowest price was recorded |
| `scrapedAt` | time | yes | When this record was last written |
| `deletedAt` | time | optional | Set when scene is no longer found on re-scrape; never removed |
| `detailMissing` | bool | optional | `true` when the scene was saved from the listing alone because its own page could not be fetched; omitted otherwise. See [Resume and update behaviour](#resume-and-update-behaviour) and [metadata.md](metadata.md#scene-lifetime-fields) |

### PriceSnapshot

One entry is appended to `priceHistory` on each scrape run.

| Field | Type | Notes |
|-------|------|-------|
| `date` | time | When this snapshot was taken |
| `regular` | float64 | Full price |
| `discounted` | float64 | Sale price; 0 if not on sale |
| `isFree` | bool | |
| `isOnSale` | bool | |
| `discountPercent` | int | e.g. `50` for 50% off |

**Effective price** = `discounted` if on sale, `0` if free, otherwise `regular`.

---

## Output formats

### File naming

Output files are named by sanitising the studio URL into a slug, followed by the first eight hex digits of the URL's SHA-256:

```
https://www.manyvids.com/Profile/1000001/jane-eyre/Store/Videos
→ www-manyvids-com-profile-1000001-jane-eyre-store-videos-0e51b52b.json
→ www-manyvids-com-profile-1000001-jane-eyre-store-videos-0e51b52b.csv
```

The hash keeps URLs that sanitise alike apart: `/foo-bar` and `/foo/bar` both become `foo-bar`, but end in different hashes. Files written before the hash was added are renamed to the hashed form the first time FSS loads them. The full `studioUrl` is also stored inside the JSON, and as a last line of defence the store refuses to load or overwrite a file whose stored URL doesn't match the one requested — a `slug collision` error rather than two studios mixed into one file.

### JSON

The JSON file wraps the scene list with a small header:

```json
{
  "studioUrl": "https://www.manyvids.com/Profile/1000001/jane-eyre/Store/Videos",
  "scrapedAt": "2026-04-22T10:00:00Z",
  "sceneCount": 700,
  "scenes": [ ... ]
}
```

Each scene is a JSON object with the fields listed in the [Data model](#data-model) section. Optional fields are omitted when empty. A JSON Schema for the whole file is at [schema/studio-file.schema.json](schema/studio-file.schema.json).

### Run history: `fss-runs.jsonl`

Every scrape target appends one line to `fss-runs.jsonl` in the output
directory (or, with `--db`, a row to the database's `scrape_runs` table instead).
It is the history `fss doctor` reads; the fields are described in
[metadata.md](metadata.md#run-history). It is not a studio file — nothing that
reads `*.json` from the directory picks it up — and `jq` reads it directly:

```bash
jq -c 'select(.status != "saved") | {studioUrl, status, reason}' out/fss-runs.jsonl
```

JSON is **always written** by the flat store — it is the backing format for incremental updates. Even if you request `--output csv` only, a JSON file is also created alongside it.

**Important:** all scenes are collected in memory first, then the store is written at the end of the scrape. If you cancel mid-scrape (Ctrl+C), the scenes collected so far are still saved (`Partial save complete: N scenes`) and the run exits with code 3 (a second Ctrl+C aborts at once, without saving; fss says so on stderr after the first), but no page cursor is kept: the next run starts again at page 1 (see [Interrupted scrapes](#interrupted-scrapes)). For large sites (e.g. ~1750 pages), a scrape can take several minutes — use `--delay` to throttle requests and avoid being blocked. The progress line (`fetching: N / total scenes`) and the final `Done:` / `Partial save complete:` line both include elapsed wall-clock time. After that line, a finished target prints `  fill rates of N fresh: title 100%, date 98%, …` (share of the freshly scraped scenes with each field filled, rounded down: title, date, performers, tags, duration, thumbnail, description, price); it is left out when nothing was collected. A silent site change that stores hundreds of undated or thumbnail-less scenes shows up here. With `--format json` the same counts are the target's `filled` object and the line goes to stderr. **`--delay` is the whole run's request spacing, not each worker's.** One shared limiter hands out one slot per delay to whichever goroutine asks next, so `--delay 500` means two requests a second no matter what `--workers` is set to. It used to be per worker, which meant eight workers at the 500ms default hit a site ~16 times a second — the shape of traffic a rate limit exists to stop. Raising `--workers` therefore no longer raises the request rate; it only decides how many requests may be in flight while the limiter allows them. If a site is slow rather than rate-limited, lower `--delay`.

### CSV

One row per scene. Column order matches the table below exactly.

Multi-value fields (`performers`, `tags`, `categories`) use `|` as a separator — e.g. `Alice|Bob`.

`priceHistory` is serialised as a JSON string within its column. Use a JSON-aware tool (e.g. `jq`, DuckDB, Python) to query it; otherwise treat it as opaque.

| Column | Type | Notes |
|--------|------|-------|
| `id` | string | Site-specific unique ID |
| `siteId` | string | e.g. `manyvids` |
| `studioUrl` | string | |
| `title` | string | |
| `url` | string | Full scene page URL |
| `date` | RFC3339 | Release date |
| `description` | string | |
| `thumbnail` | string | URL |
| `preview` | string | URL to preview clip |
| `performers` | string | `\|`-separated |
| `director` | string | |
| `studio` | string | |
| `tags` | string | `\|`-separated |
| `categories` | string | `\|`-separated |
| `series` | string | |
| `seriesPart` | int | |
| `duration` | int | Seconds |
| `resolution` | string | e.g. `4K`, `HD` |
| `width` | int | Pixels |
| `height` | int | Pixels |
| `format` | string | e.g. `MP4` |
| `views` | int | At time of scrape |
| `likes` | int | At time of scrape |
| `comments` | int | At time of scrape |
| `lowestPrice` | float | Lowest effective price seen |
| `lowestPriceDate` | RFC3339 | When that price was recorded |
| `priceHistory` | JSON string | Array of PriceSnapshot objects |
| `scrapedAt` | RFC3339 | |
| `deletedAt` | RFC3339 | Empty if active |
| `firstSeenAt` | RFC3339 | When the scene first entered the store |
| `externalIds` | JSON string | Object of IDs other sources use for the scene; empty when none |
| `detailMissing` | string | `true` when the scene was saved without its own page; empty otherwise |

---

## Resume and update behaviour

FSS supports these modes, selected by flags on `fss scrape`.

### Default — incremental (no flag)

The fastest option. Suitable for routine daily runs.

1. Load all scene IDs already stored for this studio.
2. Paginate the site's scene list (newest-first). As soon as an already-known ID appears, stop — everything behind it is already in the store.
3. Fetch full metadata only for the newly discovered scenes.
4. Merge new scenes in front of the existing set and save.

**Trade-off:** if the site re-orders or back-fills scenes you may miss them. Use `--refresh` periodically to catch that.

The early stop ends the walk at the end of the page that held a known scene, not at the scene itself: the page is already fetched, and listings often pin a featured scene at the top, so stopping mid-page hid the new scenes behind it.

**Multi-site studios keep the early stop.** A scene is identified by `(id, site_id)`. When the stored (non-deleted) scenes of a studio URL span more than one `site_id` (a network or multi-brand scraper), incremental mode withholds the bare known IDs and prints a `note:` on stderr, so a new scene on one site is never mistaken for a stored scene of another that shares its ID. Every scraper that stops early matches stored scenes on `(id, site_id)`, so it still stops at stored scenes on such a studio. A scraper whose listing is not newest-first walks the whole listing on any studio, by design. Scenes being retried for their detail page are left out of that match too.

**Scenes stored without their detail page are retried.** When a scraper could list a scene but not fetch its own page, it can save the scene from the listing card alone, marked `detailMissing` (see [metadata.md](metadata.md#scene-lifetime-fields)). The failed fetch is reported like any other fetch error, so that run is incomplete (`partial` in `--format json`). For **30 days after the scene's `firstSeenAt`**, incremental runs leave it out of the known IDs, print `note: retrying N scene(s) stored without their detail page`, and the scraper sends it, and fetches its page, again if the walk reaches it. A complete scene clears the mark. While a page stays broken, each run that retries it is incomplete again: the studio's last-scraped time is not stamped, so `--stale` keeps selecting it, and the save guards stay off for that run. After 30 days the scene counts as known again and stays marked. When any are stored, the run prints `N scene(s) stored without their detail page`, and `--format json` reports `detailMissingScenes` on the target line.

The limit: an incremental run only re-reaches such a scene while it sits at or above the point where the walk stops. With page-by-page pagination that is the page holding the first complete stored scene; a scraper that stops at the first known ID stops before it. A marked scene older than the newest complete stored scene is therefore not retried by incremental runs. `--refresh` and `--full` walk everything, so they always retry every marked scene.

### Interrupted scrapes

There is no resume. When a scrape is interrupted, the scenes collected so far are saved, but no page cursor is, and the next run starts again at page 1. On a date-sorted site the saved scenes are the *newest* ones, so a plain incremental run would meet a known ID on page 1, stop early and never reach the older remainder.

So every scrape marks its studio "in flight" before it starts and clears the mark only when it ends with a complete traversal saved. A run that is killed, or is interrupted or loses a listing page to an error after storing new scenes, leaves the mark. The next incremental run of a marked studio walks its whole listing instead of stopping at the stored scenes, and says so on stderr (`note: the last scrape of <url> was cut off; walking its whole listing this time (stored scenes are kept)`). That walk costs as much as a `--full` run, but it keeps the incremental merge: a stored scene the walk does not see is kept, never dropped or soft-deleted. A run that saves nothing (it failed before any scene, or a guard refused it), or stores no new scene, leaves the mark as it found it. `fss list-studios` shows marked studios (`(interrupted)`), and `fss doctor` lists them with the command to repair each. Which outcomes keep the mark, and where it is stored, is in [storage.md](storage.md#in-flight-marks).

For a large catalogue it is still cheaper to let the first run finish in one go: the repair starts again at page 1. `--stale` does not look at the mark, so a studio with an older complete scrape is only due again once that stamp ages out (see [creators.md](creators.md#--stale-cron-without-a-crontab-per-creator)).

### `--full`

Full traversal — no early-stop hint. Fetches every page and every scene.

**Price history is preserved** — existing price snapshots are carried forward and the new snapshot is appended.

Differs from `--refresh` in one way: scenes that no longer appear on the site are dropped from the store rather than soft-deleted. Use when you want a clean slate of "what's currently on the site" without losing pricing history.

### `--refresh`

Full traversal (every page, every scene) but preserves history:

- **Price history** from prior scrapes is carried forward — each re-fetched scene gets the new price snapshot appended to its existing history.
- **Soft-delete** — any scene that was in the store but is no longer returned by the site has its `deletedAt` timestamp set. It is never removed from the store.

Use periodically (e.g. weekly) to catch deletions and accumulate accurate price history.

### Broken-scraper detection

Sites change. A scraper can keep running, report no errors and still return a
fraction of what it used to — a site drops its pagination, or a redesign leaves
only one of two card templates matching. That looks like a clean success to
every other check, and under `--full`/`--refresh` the authoritative `Save` will
happily delete everything the scrape no longer reaches.

So every scrape compares what it re-collected against what the store already
holds. When a **completed** traversal re-sees **less than 50%** of the stored
scenes, `fss` says so:

```
[warn] auntjudys: this scrape re-saw 9 of 412 stored scenes (2%) — the site or the scraper may have changed
       this is an authoritative save: 403 stored scene(s) would be dropped
       proceed anyway? [y/N]
```

- **`--full` / `--refresh`** — prompts before saving. Answering anything but
  `y`/`yes` skips the save and leaves the store untouched. With no terminal
  attached (cron, CI, a pipe) it does not hang: it skips the save and tells you
  to pass `--force`.
- **`--force`** — proceeds without asking, for when you know the catalogue
  really did shrink.
- **Incremental (the default)** — reports the same numbers but always
  continues, because incremental merges and cannot lose scenes.

Under `--full`/`--refresh`, the same is asked of the scenes that were already
stored at any earlier time (`firstSeenAt`). Otherwise scenes that a site added
later could hide that everything before them is gone: 200 scenes of which none
came back, next to 200 newer ones that did, are half of the store. When at least
10 of the scenes known at some time are missing, fewer than half of them were
seen again, and the missing ones are at least 5% of all live scenes, `fss` asks as above and names them:

```
[warn] example: 200 of the 200 stored scenes known since 2026-01-02 or longer were not seen again in this scrape: the site or the scraper may have changed
```

A site that takes its old scenes down on purpose, such as one that shows only the
last year, also gets this question. Say yes, or pass `--force`, when that is what
happened. After a `--full` those scenes are out of the store and are not asked
about again; `--refresh` marks them, and marked scenes do not count.

The check deliberately stays quiet in these cases, each of which explains a
small result on its own:

| Case | Why it is exempt |
|---|---|
| Fewer than 10 stored scenes | One or two scenes swing the ratio past any threshold. **Except** under `--full`/`--refresh`: a run that re-sees under half of them and would lose at least two still asks, since the authoritative save would delete them |
| Incomplete traversal | Fetch errors already force non-destructive merge semantics |
| `KnownIDs` early-stop fired | A partial fresh set is the *point* of incremental mode |

So a `--full`/`--refresh` of a studio with fewer than 10 live scenes that comes back with under half of them (and would lose at least two) asks like a larger studio, and without a terminal skips the save with exit 2. Losing a single scene never asks.

A 0-scene `--full`/`--refresh` is handled separately and more strictly — it is
refused outright rather than prompted, since nothing distinguishes it from a
totally broken parser. This applies to `--refresh` at any studio size (including
fewer than 10 stored scenes), counts only live stored scenes, and refuses if the
studio cannot be re-read to check. Scenes already soft-deleted are excluded from
the coverage figures, and from the incremental run's `KnownIDs`, so a scene the
site brings back is revived by the next incremental run.

#### Field churn and all-new scrapes

**Release note:** two more guards sit beside the coverage check and share its
prompt, its `--force`, its not-a-terminal rule and exit code 2. A cron
`--full`/`--refresh` that trips one now skips its save instead of writing.

**Field churn** catches a parser that still finds every scene but reads the
wrong part of the page — every title becomes the site's name, every date
today's. Coverage is 100%, nothing is blank, so neither the coverage check nor
[`preserveEnrichment`](metadata.md#re-scrapes-never-blank-a-field) notices. For
each scene the run re-collected, fss compares the fresh **title**, **date** and
**performers** with the stored ones. When **more than half** of at least **10**
re-collected scenes changed any one of those fields, it says so:

```
[warn] example: re-collected scenes changed title in 412 of 412 (100%) — the scraper may be reading the wrong part of the page
       this is an authoritative save: the new values would replace the stored ones
       proceed anyway? [y/N]
```

What counts as a change: both values present and different. A blank fresh
value is `preserveEnrichment`'s case, and a value appearing where none was
stored is enrichment, so neither counts. Titles and performer names compare
case-folded with whitespace collapsed; performers compare as a set (order and
duplicates ignored); dates compare by UTC calendar day. `--performer` makes every
credit change by design, so performers are not compared on such a run; a
creator file's branding fold is applied to the stored credits too, so adding a
creator file does not trip it.

**Date churn only reports, in every mode.** A handful of sites publish no
absolute date, only "3 days ago" or "2 years ago", and their scrapers subtract
that from the scrape time — so a working scraper's dates move on every run, and
a guard that asked about them would stop every unattended `--refresh` of those
sites. A run where only dates churned prints the warning and saves:

```
[warn] example: re-collected scenes changed date in 412 of 412 (100%) — the scraper may be reading the wrong part of the page
       dates are reported, not asked about: sites that publish only "3 days ago" shift them on every scrape
```

Title and performer churn ask, as described above.

Expect it once, legitimately, when you switch a site's
[content language](#fss-scrape-studio-url) (every title changes) or after an
fss upgrade that deliberately changes how a scraper formats a field. Answer
`y` or pass `--force` for that run.

**All-new** catches a scraper that changed how it derives scene IDs. Every
scene is then new, the stored ones are never re-collected, and the store ends
up holding the catalogue twice — or, under `--full`, swaps it for copies that
have lost their first-seen dates and price history. It fires when a completed
traversal collected at least half as many scenes as the studio holds (at least
10), and none of them was already stored:

```
[warn] example: all 412 scenes this scrape collected are new, and none of the 412 stored scenes came back — the scraper may have changed how it derives scene IDs
```

The coverage check fires on the same run (it re-saw 0%), and both are reported
with one prompt. A smaller all-unknown set is left to the coverage check.

| | `--full` / `--refresh` | Incremental |
|---|---|---|
| Field churn (title, performers) | Prompts; declined or unattended skips the save (exit 2) | Reports and saves |
| Field churn (date only) | Reports and saves | Reports and saves |
| All-new | Prompts; declined or unattended skips the save (exit 2) | Reports and saves |

Incremental only reports, like the coverage check, so the cron default never
starts failing — but unlike coverage, "report" does not mean nothing changed:
an incremental run that trips field churn has saved the new values over the
stored ones, and one that trips all-new has added a second copy of the
catalogue. The warning says which, and names the URL to check.

Both stay quiet on a first scrape, on a studio with fewer than 10 stored (or
re-collected) scenes, and on an incomplete traversal. All-new also stays quiet
when the incremental early stop fired. Neither replaces the 0-scene guard,
which still refuses outright.

---

## SQLite

### Enabling

Pass `--db` to any scrape command, or set `db` in your config file:

```bash
fss scrape --db <studio-url>                  # uses default path: ~/.local/share/fss/fss.db
fss scrape --db=/custom/path.db <studio-url>  # uses a custom path — the `=` is required
```

Or in `config.yaml`:

```yaml
db: "default"           # uses ~/.local/share/fss/fss.db
db: "/custom/path.db"   # uses a custom path
```

`fss config set db default` makes that change for you without touching the rest of the file, and `fss config init --db` creates a new config with it already set.

The data directory is created automatically if it doesn't exist. When `--db` is set, SQLite is the source of truth. JSON/CSV files are exported from it if `--output` requests them.

### Schema

Twelve tables in a new database (three core + six junction/lookup + one metadata + the run
history + `schema_version`), at schema version 13; `run_acks` and `forgotten_studios` are added
the first time they are used. Inspect with any SQLite client (`sqlite3`, DB Browser for
SQLite, DBeaver, Datasette, …). Migrations run automatically on open.

**`scenes`** — one row per scene. Primary key is **`(id, site_id, studio_url)`**:
the same scene reachable from two studio URLs is stored once per URL, so the
studio URL is part of the identity.

| Column | Type | Notes |
|--------|------|-------|
| `id` | TEXT | Site-specific ID (part of the primary key) |
| `site_id` | TEXT | e.g. `manyvids` (part of the primary key) |
| `studio_url` | TEXT | Part of the primary key; indexed |
| `title` | TEXT | |
| `url` | TEXT | |
| `date` | TEXT | RFC3339 |
| `description` | TEXT | |
| `thumbnail` | TEXT | Remote URL; often a short-lived signed CDN link |
| `preview` | TEXT | |
| `performers` | TEXT | **Legacy JSON array — no longer read or written.** Use `scene_performers` |
| `director` | TEXT | |
| `studio` | TEXT | |
| `tags` | TEXT | **Legacy JSON array — no longer read or written.** Use `scene_tags` |
| `categories` | TEXT | **Legacy JSON array — no longer read or written.** Use `scene_categories` |
| `series` | TEXT | |
| `series_part` | INTEGER | |
| `duration` | INTEGER | Seconds |
| `resolution` | TEXT | |
| `width` | INTEGER | |
| `height` | INTEGER | |
| `format` | TEXT | |
| `views` | INTEGER | |
| `likes` | INTEGER | |
| `comments` | INTEGER | |
| `lowest_price` | REAL | |
| `lowest_price_date` | TEXT | RFC3339, nullable |
| `first_seen_at` | TEXT | RFC3339 — when the scene entered the store; never moves once set |
| `scraped_at` | TEXT | RFC3339 — when it was last fetched |
| `deleted_at` | TEXT | RFC3339, nullable — NULL means active |
| `content_hash` | TEXT | Internal. Fingerprint of everything above except `scraped_at`/`first_seen_at`, so `Save` can skip unchanged rows. **Do not hand-edit** — a stale value makes a scene invisible to updates. Setting it to `''` forces a rewrite |
| `detail_missing` | INTEGER | 1 when the scene was saved from the listing alone because its own page could not be fetched (see [Resume and update behaviour](#resume-and-update-behaviour)); 0 otherwise. Added by migration 13. Included in `content_hash` only when 1 |

**`price_history`** — one row per price snapshot per scene:

| Column | Type | Notes |
|--------|------|-------|
| `id` | INTEGER | autoincrement |
| `scene_id` | TEXT | with `site_id`, `studio_url` identifies the scene |
| `site_id` | TEXT | |
| `studio_url` | TEXT | |
| `date` | TEXT | RFC3339 |
| `regular` | REAL | |
| `discounted` | REAL | |
| `is_free` | INTEGER | 0/1 |
| `is_on_sale` | INTEGER | 0/1 |
| `discount_percent` | INTEGER | |
| `currency` | TEXT | ISO 4217 code, or the site's own token name; empty when the scraper did not say |

**`studios`** — one row per studio URL:

| Column | Type | Notes |
|--------|------|-------|
| `url` | TEXT | Primary key |
| `site_id` | TEXT | e.g. `manyvids` |
| `name` | TEXT | Label via `--name`; never cleared by a scrape that omits `--name` |
| `added_at` | TEXT | RFC3339 — when first scraped |
| `last_scraped_at` | TEXT | RFC3339, nullable |

**Normalized lookup tables** — performers, tags and categories live in their own
tables with junction tables linking them to scenes, so the data is queryable
without JSON parsing. The lookup tables are **global**: one row per distinct
name, shared across every studio. That is deliberate deduplication.

**`performers`** / **`tags`** / **`categories`**:

| Column | Type |
|--------|------|
| `id` | INTEGER (autoincrement) |
| `name` | TEXT (unique) |

**`scene_performers`** / **`scene_tags`** / **`scene_categories`** — all three have
the same shape, including `position`:

| Column | Type | Notes |
|--------|------|-------|
| `scene_id` | TEXT | FK to scenes |
| `site_id` | TEXT | FK to scenes |
| `studio_url` | TEXT | FK to scenes — always join on all three |
| `<entity>_id` | INTEGER | FK to `performers` / `tags` / `categories` |
| `position` | INTEGER | Source order (0 = first). Scrapers emit meaningful order and it is preserved |

**`scene_external_ids`** — cross-site identity, e.g. a StashDB UUID:

| Column | Type | Notes |
|--------|------|-------|
| `scene_id` | TEXT | FK to scenes |
| `site_id` | TEXT | FK to scenes |
| `studio_url` | TEXT | FK to scenes |
| `source` | TEXT | `stashdb`, `tpdb`, `iafd`, `indexxx`, or a stashbox site ID |
| `external_id` | TEXT | The ID in that database |

Indexed on `(source, external_id)`, so "which stored scenes are this StashDB
UUID" is answerable across every site and studio.

**`scrape_runs`** — the run history, one row per scrape of one studio (migration
12). The columns are the run-record fields described in
[metadata.md](metadata.md#run-history), in snake case: `studio_url`, `site_id`,
`mode`, `started_at`, `duration_seconds`, `status`, `reason`, `exit_code`,
`complete`, `stopped_early`, `fresh`, `stored`, `seen`, `coverage` (NULL when
nothing was stored), `new_scenes`, `removed`, `soft_deleted`,
`failures_transport`/`_parse`/`_absent`/`_unknown`, `guards` (comma-separated)
and `filled_title`, `filled_date`, `filled_performers`, `filled_tags`,
`filled_duration`, `filled_thumbnail`, `filled_description`, `filled_price`.
Indexed on `(studio_url, id)`; the newest 50 rows per studio are kept.

**`schema_version`** — tracks migration state (single `version INTEGER` column).

> **Joining scene child rows:** always match on **all three** of `scene_id`,
> `site_id` *and* `studio_url`. Dropping `studio_url` silently merges rows from
> different studios that happen to share a scene ID.

### Listing studios

```bash
fss list-studios --db              # uses default db location
fss list-studios --db ./fss.db     # uses a custom path
fss list-studios                   # uses the config file's `db:` value
```

### Example queries

Placeholders in ALL CAPS — substitute your own values. Run with
`sqlite3 -header -column ~/.local/share/fss/fss.db` (or `.mode box`) for readable
output.

> **Joining child rows:** `scene_performers`, `scene_tags`, `scene_categories`,
> `price_history` and `scene_external_ids` are keyed on **`scene_id`, `site_id`
> *and* `studio_url`**. Match on all three. Dropping `studio_url` appears to work
> until a scene ID is reused across two studios, at which point rows silently
> multiply.

**Browsing a studio**

```sql
-- Everything currently on a studio
SELECT title, date, duration, lowest_price
FROM scenes
WHERE studio_url = 'STUDIO_URL'
  AND deleted_at IS NULL
ORDER BY date DESC;

-- Every studio, with how much is stored and when it was last scraped
SELECT st.name, st.site_id, st.last_scraped_at, COUNT(sc.id) AS scenes
FROM studios st
LEFT JOIN scenes sc ON sc.studio_url = st.url AND sc.deleted_at IS NULL
GROUP BY st.url
ORDER BY scenes DESC;

-- Studios not scraped in the last 30 days
SELECT url, site_id, last_scraped_at
FROM studios
WHERE last_scraped_at < date('now', '-30 day')
ORDER BY last_scraped_at;
```

**Following a performer across sites**

This is the query the flat JSON store cannot answer at all — it spans every
studio and site in one pass.

```sql
-- Every scene featuring a performer, with the studio it came from
SELECT s.date,
       s.title,
       COALESCE(NULLIF(s.studio, ''), NULLIF(st.name, ''), s.studio_url) AS studio,
       s.site_id
FROM scenes s
JOIN scene_performers sp
  ON sp.scene_id = s.id AND sp.site_id = s.site_id AND sp.studio_url = s.studio_url
JOIN performers p ON p.id = sp.performer_id
LEFT JOIN studios st ON st.url = s.studio_url
WHERE p.name = 'PERFORMER NAME' COLLATE NOCASE
  AND s.deleted_at IS NULL
ORDER BY s.date DESC;

-- Which studios they appear in, and how often
SELECT COALESCE(NULLIF(s.studio, ''), s.studio_url) AS studio, COUNT(*) AS scenes
FROM scenes s
JOIN scene_performers sp
  ON sp.scene_id = s.id AND sp.site_id = s.site_id AND sp.studio_url = s.studio_url
JOIN performers p ON p.id = sp.performer_id
WHERE p.name = 'PERFORMER NAME' COLLATE NOCASE
GROUP BY studio
ORDER BY scenes DESC;
```

`COLLATE NOCASE` handles capitalisation, but sites also differ on *spelling*.
Merging folds case for deduplication while storing each site's own spelling, so
check for variants before trusting a total:

```sql
SELECT p.name, COUNT(*) AS scenes
FROM performers p
JOIN scene_performers sp ON sp.performer_id = p.id
WHERE p.name LIKE '%SURNAME%'
GROUP BY p.name
ORDER BY scenes DESC;
```

**Combining performers**

The difference between *any* and *all* is `IN` versus a `GROUP BY … HAVING`
count — a common thing to get wrong, since the obvious `p.name = 'A' AND
p.name = 'B'` matches nothing (one row cannot hold two names).

```sql
-- Scenes featuring ANY of these performers
SELECT DISTINCT s.date, s.title,
       COALESCE(NULLIF(s.studio, ''), s.studio_url) AS studio
FROM scenes s
JOIN scene_performers sp
  ON sp.scene_id = s.id AND sp.site_id = s.site_id AND sp.studio_url = s.studio_url
JOIN performers p ON p.id = sp.performer_id
WHERE p.name COLLATE NOCASE IN ('PERFORMER A', 'PERFORMER B')
  AND s.deleted_at IS NULL
ORDER BY s.date DESC;

-- Scenes featuring ALL of them together. Raise the HAVING count to match how
-- many names you listed.
SELECT s.date, s.title,
       COALESCE(NULLIF(s.studio, ''), s.studio_url) AS studio
FROM scenes s
JOIN scene_performers sp
  ON sp.scene_id = s.id AND sp.site_id = s.site_id AND sp.studio_url = s.studio_url
JOIN performers p ON p.id = sp.performer_id
WHERE p.name COLLATE NOCASE IN ('PERFORMER A', 'PERFORMER B')
  AND s.deleted_at IS NULL
GROUP BY s.id, s.site_id, s.studio_url
HAVING COUNT(DISTINCT p.name COLLATE NOCASE) = 2
ORDER BY s.date DESC;

-- Who one performer appears with most often
SELECT co.name AS co_performer, COUNT(*) AS shared_scenes
FROM performers p
JOIN scene_performers sp  ON sp.performer_id = p.id
JOIN scene_performers sp2 ON sp2.scene_id  = sp.scene_id
                         AND sp2.site_id   = sp.site_id
                         AND sp2.studio_url = sp.studio_url
                         AND sp2.performer_id <> sp.performer_id
JOIN performers co ON co.id = sp2.performer_id
WHERE p.name = 'PERFORMER NAME' COLLATE NOCASE
GROUP BY co.name
ORDER BY shared_scenes DESC
LIMIT 25;

-- Solo scenes: exactly one credited performer
SELECT s.date, s.title
FROM scenes s
JOIN scene_performers sp
  ON sp.scene_id = s.id AND sp.site_id = s.site_id AND sp.studio_url = s.studio_url
WHERE s.deleted_at IS NULL
GROUP BY s.id, s.site_id, s.studio_url
HAVING COUNT(*) = 1
ORDER BY s.date DESC;
```

**Tags and cast**

```sql
-- Scenes carrying a tag
SELECT s.title, s.date
FROM scenes s
JOIN scene_tags j
  ON j.scene_id = s.id AND j.site_id = s.site_id AND j.studio_url = s.studio_url
JOIN tags t ON t.id = j.tag_id
WHERE t.name = 'TAG NAME'
  AND s.deleted_at IS NULL
ORDER BY s.date DESC;

-- The cast of one scene, in billing order
SELECT p.name
FROM scene_performers sp
JOIN performers p ON p.id = sp.performer_id
WHERE sp.scene_id = 'SCENE_ID'
  AND sp.site_id = 'SITE_ID'
  AND sp.studio_url = 'STUDIO_URL'
ORDER BY sp.position;

-- Most used tags overall
SELECT t.name, COUNT(*) AS scenes
FROM scene_tags j
JOIN tags t ON t.id = j.tag_id
GROUP BY t.name
ORDER BY scenes DESC
LIMIT 25;

-- One tag but not another
SELECT s.date, s.title
FROM scenes s
JOIN scene_tags j
  ON j.scene_id = s.id AND j.site_id = s.site_id AND j.studio_url = s.studio_url
JOIN tags t ON t.id = j.tag_id
WHERE t.name = 'WANTED TAG'
  AND s.deleted_at IS NULL
  AND NOT EXISTS (
    SELECT 1 FROM scene_tags j2
    JOIN tags t2 ON t2.id = j2.tag_id
    WHERE j2.scene_id = s.id AND j2.site_id = s.site_id AND j2.studio_url = s.studio_url
      AND t2.name = 'UNWANTED TAG')
ORDER BY s.date DESC;

-- A performer and a tag together
SELECT s.date, s.title
FROM scenes s
JOIN scene_performers sp
  ON sp.scene_id = s.id AND sp.site_id = s.site_id AND sp.studio_url = s.studio_url
JOIN performers p ON p.id = sp.performer_id
JOIN scene_tags j
  ON j.scene_id = s.id AND j.site_id = s.site_id AND j.studio_url = s.studio_url
JOIN tags t ON t.id = j.tag_id
WHERE p.name = 'PERFORMER NAME' COLLATE NOCASE
  AND t.name = 'TAG NAME'
  AND s.deleted_at IS NULL
ORDER BY s.date DESC;
```

**What changed**

```sql
-- Scenes that entered the store since a date (see firstSeenAt in metadata.md)
SELECT title, first_seen_at, studio_url
FROM scenes
WHERE first_seen_at >= '2026-01-01'
ORDER BY first_seen_at DESC;

-- Scenes that disappeared from their site (soft-deleted by --refresh)
SELECT title, studio_url, deleted_at
FROM scenes
WHERE deleted_at IS NOT NULL
ORDER BY deleted_at DESC;
```

**Pricing**

```sql
-- Deepest discounts ever recorded
SELECT s.title, ph.regular, ph.discounted, ph.discount_percent, ph.date
FROM scenes s
JOIN price_history ph
  ON ph.scene_id = s.id AND ph.site_id = s.site_id AND ph.studio_url = s.studio_url
WHERE ph.is_on_sale = 1
ORDER BY ph.discount_percent DESC
LIMIT 25;

-- Price timeline for one scene
SELECT date, regular, discounted, is_on_sale, discount_percent
FROM price_history
WHERE scene_id = 'SCENE_ID' AND site_id = 'SITE_ID' AND studio_url = 'STUDIO_URL'
ORDER BY date ASC;
```

Price history is a log of *changes*, not of scrapes: a snapshot identical to the
previous one is dropped, so consecutive rows always differ.

**Cross-site identity**

```sql
-- Scenes that different sites agree are the same, via a shared external ID
SELECT e.source, e.external_id, COUNT(*) AS copies
FROM scene_external_ids e
GROUP BY e.source, e.external_id
HAVING copies > 1
ORDER BY copies DESC;
```

Returns nothing until something populates `scene_external_ids` — today the
stashbox scraper is the only producer. See
[metadata.md](metadata.md#cross-site-identity).

Without external IDs, matching titles is the rough approximation — useful for
spotting the same release sold through several studios:

```sql
SELECT title, COUNT(DISTINCT studio_url) AS studios
FROM scenes
WHERE deleted_at IS NULL
GROUP BY lower(title)
HAVING studios > 1
ORDER BY studios DESC, title
LIMIT 50;
```

Titles are not identifiers, so expect both misses and coincidences. `match`
normalises far more aggressively than `lower()` when it does this properly — see
[stash.md](stash.md#matching-strategy).
