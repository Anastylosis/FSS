# JSON output

Commands that answer a question or report on a run take `--format json`. stdout
then carries JSON only. Anything meant for a person, such as progress lines,
notices and the final `Error:` line, goes to stderr. It is meant for scripts and
for LLM agents driving fss as a subprocess.

The flag is `--format`, not `--json`. `--json` already names input files on
`stash import`, `compare`, `identify` and `creators suggest`. It is also unrelated
to `scrape --output json`, which picks the format of the files a scrape writes.

| Command | Shape |
|---|---|
| `check`, `detect`, `list-scrapers`, `list-studios`, `scenes`, `doctor`, `version`, `compare`, `stash import`, `stash unmatched`, `cove import`, `cove unmatched`, `catalog gaps`, `catalog dates`, `catalog stores`, `identify`, `creators`, `config path`, `config init`, `config get`, `config set`, `forget`, `discover` | one envelope |
| `scrape` | JSON Lines: one envelope per finished target, then a summary; `--progress` adds live lines |

For the files a scrape writes, see [schema/studio-file.schema.json](schema/studio-file.schema.json)
and [metadata.md](metadata.md).

## The envelope

```json
{"formatVersion":1,"command":"check","ok":true,"result":{…},"error":null}
```

- `formatVersion` versions these shapes. It is bumped only for a change that
  breaks an existing reader. New fields can appear at any time, so ignore keys
  you do not know. It is not the `schemaVersion` inside studio files, which is a
  separate number.
- `command` is the command path without `fss`, e.g. `"stash import"`.
- `ok` is true exactly when the process exits 0.
- `result` is the command's own object. A failing command still fills it when it
  has something to report (`doctor` does). Otherwise it is `null`.
- `error` is `null` or `{"code", "message", "reason"?, "httpStatus"?}`.

Exit codes are unchanged: `0` success, `1` failure, `2` a save was refused or
declined, `3` interrupted.

Errors that happen before a command runs still produce an envelope on stdout
when `--format json` is on the command line. That covers an unknown flag, a bad
`--format` value and an unreadable config file. Usage text goes to stderr.

## Error codes

Branch on `code`. The `message` is for people and its wording can change.

| `code` | Meaning | Usual next step |
|---|---|---|
| `invalid_args` | Bad flag, argument or flag combination; also an input path that does not exist (`identify`'s video directory, a `--torrents` path, or a scene source of `identify`, `compare`, `stash import`, `creators suggest` and `scenes`: a missing `--json` file, `--dir` or default `out_dir`; a missing `--db` file is `error`) | Fix the invocation |
| `config` | The config file could not be loaded; for `creators`, also an unreadable `creators.d`; for Cove, also a missing or rejected API token | Check `fss config path`, or the files in `creators.d` |
| `unsupported_url` | No scraper handles the URL. From `fss discover`, a URL that is not a supported marketplace's main page. From the MCP `scrape` and `test_scraper` tools also a marketplace's main page, with `reason` `marketplace_root` | `fss check` / `fss detect`; for `marketplace_root`, the CLI, or `marketplace_preview` when the MCP server [offers it](mcp.md#whole-marketplaces) |
| `transport` | A page never arrived (network failure or any HTTP error status, 404 included). See `httpStatus`. On a whole-marketplace `scrape` stopped by its block breaker, `reason` is `blocked` | Retry later, raise `--delay` |
| `parse` | A page arrived but could not be read; the site probably changed | Report it, retrying will not help |
| `refused` | fss declined to save. `reason` is `zero_scenes`, `coverage_collapse`, `all_new` or `field_churn`; for a whole-marketplace `scrape` not confirmed, `not_confirmed`; for `forget`, `not_confirmed`, `insufficient_space` or `other_store`; from the MCP tools, `too_many_jobs` when too many jobs are waiting | Inspect, then `--force` if the site really changed (`forget`: see [forget](#forget)) |
| `interrupted` | SIGINT/SIGTERM, or stdin under `scrape --cancel-on-stdin-eof`. On a target that was running, whatever it had collected was saved. On a `skipped` scrape target that never started, nothing was saved | Re-run: an incremental run of a studio that was cut off walks its whole listing (usage.md § Interrupted scrapes) |
| `stash_unreachable` | Stash did not answer | Check `stash.url` / API key |
| `cove_unreachable` | Cove did not answer | Check `cove.url` |
| `error` | Anything else | Read `message` |

`httpStatus` is set when the failing request returned an HTTP status. FSS does
not try to tell a WAF block from an ordinary 403.

Failures on individual pages during a scrape are not errors. The target still
saves what it found and exits 0. They appear as `failures` counts in that
target's result, with `complete: false` when one of them cost data (see
[scrape](#scrape)).

## check

```json
{"url":"https://brazzers.com","supported":true,"scraper":"brazzers","patterns":["brazzers.com/videos", "…"]}
{"url":"https://example.org","supported":false,"requestSupportUrl":"https://github.com/Anastylosis/FSS/issues/new?…"}
{"url":"https://sexunderwater.com","supported":false,"retired":{"name":"Sex Underwater","date":"2026-11-20","reason":"the site now serves only …"}}
```

`retired` replaces `requestSupportUrl` for a site fss used to scrape. A scrape
of such a URL fails with `unsupported_url` and says when and why it was retired.

An unsupported URL is an answer, not an error: `ok` is true and the exit code is 0.

With `--canary`, the result gains a `canary` object:

```json
{"url":"https://canary.example","supported":true,"scraper":"canarysite","patterns":["canary.example"],"canary":{"requested":5,"scenes":5,"limitReached":true,"fillRates":{"title":1,"date":1,"performers":0,"tags":0.6,"duration":1,"thumbnail":0,"description":0,"price":0},"failures":{"transport":1,"parse":0,"absent":0,"unknown":0},"elapsedSeconds":3.1}}
```

| Field | Meaning |
| --- | --- |
| `requested` | `-n` |
| `scenes` | Scenes collected |
| `limitReached` | True when the canary stopped the scraper at `requested`; false when the listing ended first |
| `language` | The content language requested, when one was set |
| `fillRates` | Share (0–1) of the collected scenes with each field filled: the same fields as the [run history](metadata.md#run-history). All 0 when `scenes` is 0 |
| `failures` | Fetch errors by kind, as in [scrape](#scrape), up to the moment the canary stopped |
| `elapsedSeconds` | Wall time |

A canary that collected nothing is `ok: false`, exit 1, with `error.code` from the
first failure (`parse`, `transport`) or `error`; the `canary` object is still
filled in. An unsupported URL under `--canary` is `unsupported_url`, exit 1.

## detect

```json
{"url":"https://example.org","supported":false,"platforms":[{"platform":"WordPress","package":"wputil (standalone)","detail":"WordPress detected"}]}
```

If a scraper already claims the URL, `supported` is true, `scraper` and
`patterns` are set, and nothing is fetched. `platforms: []` means no known
signal matched. A failed fetch is a `transport` error, and `result` still
carries `url` and an empty `platforms`.

## list-scrapers

```json
{"count":2045,"scrapers":[{"id":"a1c","patterns":["a1c.jp/~{brand}/","…"],"languages":["en","ja"]}]}
```

`languages` appears only for scrapers that serve several content languages. The
first entry is the default. `--format` cannot be combined with `--markdown`.
With `--match`, `count` and `scrapers` cover only the matching scrapers, and no
match is `count: 0` with `scrapers: []`.

## list-studios

```json
{"count":1,"studios":[{"url":"https://…","siteId":"clips4sale","name":"…","lastScrapedAt":"2026-08-27T12:34:47Z"}]}
```

Needs `--db`. `lastScrapedAt` is `null` for a studio that has never finished a scrape.
`name` is left out for a studio that has no name (text mode prints `(no name)`).
`interrupted` is `true` for a studio whose last scrape was cut off, so it may
hold only its newest scenes and its next scrape walks the whole listing (text
mode appends `(interrupted)` to the `last scraped` column); like
`mixedCurrency` in `compare`, it is left out when false, so the plain shape is
unchanged:

```json
{"count":1,"studios":[{"url":"https://…","siteId":"clips4sale","lastScrapedAt":null,"interrupted":true}]}
```

With any of `--filter`, `--sort`, `--asc`, `--limit` or `--offset` the result gains the paging fields `fss scenes` uses, and only then, so a plain call keeps the shape above:

```json
{"count":2,"total":3,"offset":1,"limit":2,"hasMore":false,"studios":[…]}
```

`total` is the number of studios matching `--filter` before paging, `count` the size of this page. The MCP `list_studios` tool takes the same options and always returns the paging fields.

## discover

`fss discover <root-url> --format json` lists a marketplace's creators and
carries the numbers the `fss scrape` marketplace warning shows, so a caller can
build its own confirmation from it. It reads the creator list and the database
(never created; one written by an older fss is migrated by the read) and scrapes nothing.

```json
{"url":"https://yourvids.com","siteId":"yourvids","creatorsFound":2360,"empty":3,"upToDate":2000,"due":357,"repairs":1,"repairUrls":["https://yourvids.com/janedoe"],"suggestedDelayMs":2000,"yourDelayMs":500,"delayMs":2000,"estimateSeconds":714,"database":"/home/me/.local/share/fss/fss.db","creators":["https://yourvids.com/janedoe","…"]}
```

- `creatorsFound` counts every creator including the `empty` ones (nothing to
  sell; not listed). `due` and `upToDate` split the rest by the refresh window
  (`--stale`, default 30 days); with no database file everything is due.
  `repairs` is how many due creators an earlier run cut off (they come first);
  `repairUrls` names the first ten. Both are left out when 0 / none.
- `delayMs` is what a run would use and the listing used; `yourDelayMs` is the
  configured delay for the site, `suggestedDelayMs` the scraper's suggestion and
  `delaySetBy` (`--delay` or `--site-delay/site_delays`) is present only when
  the operator chose a delay for this site.
- `estimateSeconds` is `due` x `delayMs`, whole seconds: the warning's floor of
  one request per creator.
- `database` is the path read; `databaseDefaulted` is `true` (otherwise left
  out) when no database was named or configured.
- `creators` is every listed creator in the site's order, or with `--due` only
  the due ones in the order a scrape would use (`[]` when none). `--count` leaves
  the key out. `due` is reported with or without `--due`.

Errors: `unsupported_url` for a URL that is not a supported marketplace's main
page, `invalid_args`, and `error` or `transport` for a creator list that could
not be read completely (no partial list is returned; `result` is `null`).
Interrupted is exit 3.

## creators

`fss creators --format json` lists every creator in `creators.d`. `suggest` has
no JSON form.

```json
{"dir":"/home/you/.config/fss/creators.d","count":1,"creators":[{"name":"Jane Eyre","aliases":["Jane E"],"file":"/home/you/.config/fss/creators.d/jane.yaml","stores":[{"url":"https://a.example.com/jane","enabled":true,"delay":1500,"language":"de","note":"main shop","lastScrapedAt":"2026-08-27T12:34:47Z"}]}]}
```

`dir` is the directory read, even when it does not exist (then `count` is 0 and
`creators` is `[]`). `aliases` and `stores` are always arrays. `enabled` is
always present and false for a store skipped by creator-driven scrapes.
`delay` (milliseconds), `language` and `note` appear only when the creator file
sets them. `lastScrapedAt` appears only when a database is configured and has
scraped that store. An unreadable or invalid directory is a `config` error.

With any of `--name`, `--limit` or `--offset` the result gains the paging fields
`fss scenes` uses, and only then:

```json
{"dir":"/home/you/.config/fss/creators.d","count":1,"total":3,"offset":2,"limit":1,"hasMore":false,"creators":[…]}
```

`total` is the number of creators matching `--name` before paging.

## config path

```json
{"path":"/home/you/.config/fss/config.yaml","exists":true,"searched":["/home/you/.config/fss/config.yaml","/etc/xdg/fss/config.yaml"]}
```

`searched` lists every location in lookup order. `path` is the file in use, or
where `fss config init` would create it when `exists` is false. It never loads the config,
so it works when the file is broken.

## config init

```json
{"path":"/home/you/.config/fss/config.yaml","created":true,"db":"default","outDir":"/home/you/.local/share/fss/export"}
```

`db` is the `db:` value written: `""` without `--db`. `outDir` is the
`out_dir:` value written: `""` without `--db`, where the default (the current
directory) applies. An existing file is a `config` error with `reason` `exists`.

## config set

```json
{"path":"/home/you/.config/fss/config.yaml","key":"delay","value":750,"previous":500}
```

`value` and `previous` are the key as fss reads it after and before the
change: a number for `delay`, a string otherwise, and `null` when the file does
not contain the key (after `--unset`, or before it was first added). A refusal
is an error with a `reason`: `unknown_key` and `invalid_value` (code
`invalid_args`); `duplicate_key`, `unsupported_form`, `unreadable` and `missing`
(code `config`). A value that cannot be right is `invalid_value`: an `output`
other than `json` and `csv`, a `delay` over 3600000 (one hour), a `db`,
`out_dir` or `output` with a control or line-separator character, an `out_dir`
that is empty, relative or removed with `--unset` (only an absolute path is
accepted), or one that would leave a file fss cannot load. `duplicate_key` covers any key written twice in the
file, not only the one being set. The file is unchanged whenever `ok` is false.

## config get

```json
{"path":"/home/you/.config/fss/config.yaml","exists":true,
 "values":{"db":{"set":true,"value":"default"},"delay":{"set":false,"value":500},
           "out_dir":{"set":true,"value":"."},"output":{"set":true,"value":"json"}},
 "database":"/home/you/.local/share/fss/fss.db","databaseExists":false,
 "defaultDatabase":"/home/you/.local/share/fss/fss.db",
 "defaultOutDir":"/home/you/.local/share/fss/export"}
```

Each value is the effective one, defaults included; `set` says whether the file
names it. `database` is where `fss scrape` writes, `""` for the flat store.
`defaultOutDir` is the export folder `config init --db` would write.
An unreadable config is a `config` error whose `result` still carries `path`
and `exists`.

`fss config get <key>` accepts `db`, `delay`, `output` or `out_dir`; any other
key is an `invalid_args` error (exit 1), in text and JSON alike. With a valid
key the JSON result is the same as without one: every value is still listed,
so a reader written for the full result keeps working. Only the text output
narrows to the one value.

## scenes

`fss scenes --format json` lists stored scenes one page at a time; see
[usage.md](usage.md#fss-scenes) for the filters.

```json
{
  "formatVersion": 1,
  "command": "scenes",
  "ok": true,
  "result": {
    "source": {"kind": "json", "path": "/home/me/fss-out"},
    "total": 120,
    "offset": 50,
    "limit": 50,
    "count": 50,
    "hasMore": true,
    "scenes": [
      {"id": "123", "siteId": "example", "studioUrl": "https://example.com",
       "title": "Some Title", "url": "https://example.com/123",
       "date": "2025-03-10T00:00:00Z", "firstSeenAt": "2025-04-01T00:00:00Z",
       "scrapedAt": "2025-06-01T00:00:00Z"}
    ]
  },
  "error": null
}
```

On the wire the envelope is one compact line. The same call with `--brief
--limit 1`, and a filter that matches nothing:

```json
{"formatVersion":1,"command":"scenes","ok":true,"result":{"source":{"kind":"json","path":"/home/me/fss-out"},"total":2,"offset":0,"limit":1,"count":1,"hasMore":true,"scenes":[{"id":"123","siteId":"example","studioUrl":"https://example.com","title":"Some Title","url":"https://example.com/123","date":"2025-03-10T00:00:00Z","performers":["Jane"],"firstSeenAt":"2025-06-01T00:00:00Z","scrapedAt":"2025-06-01T00:00:00Z"}]},"error":null}
{"formatVersion":1,"command":"scenes","ok":true,"result":{"source":{"kind":"json","path":"/home/me/fss-out"},"total":0,"offset":0,"limit":50,"count":0,"hasMore":false,"scenes":[]},"error":null}
```

`source.kind` is `json` or `db`; `source.path` is the directory, `N file(s)`, or the database path.

`total` counts every match, `count` the scenes on this page. Each entry in
`scenes` has the shape the [studio-file schema](schema/studio-file.schema.json)
describes; `--brief` leaves out `description`, `priceHistory`, `tags`,
`categories` and `preview`. No match is `ok: true` with `total: 0`, not an error.

## doctor

```json
{"allOk":true,"checks":[{"section":"Config","name":"config file","ok":true,"status":"ok","detail":"/home/…/config.yaml"}]}
```

Each check has a `status` of `"ok"`, `"warn"` or `"fail"`. `ok` is true for
`ok` and `warn` and false only for `fail`, so a reader that looks at `ok` alone
still sees only failures. A warning is something a healthy install meets: no
config file, no network for the `HTTP egress` check, a missing `out_dir` when a
`db:` is configured, a configured database that does not exist yet. `allOk` is
false only when a check failed. When one does, the result is still filled in,
the envelope's `ok` is false and the exit code is 1; with only warnings the
exit code is 0.

Once scrapes have been recorded, a `Scrape history` section adds the checks
`fill rates`, `scene counts` and `run outcomes`; a store with no history has
none of them. A failing one lists the studios it flags in `detail`, one per
line. When any studio carries an in-flight mark (its last scrape was cut off),
the section also holds an `interrupted scrapes` check, always `warn`, whose
`detail` lists each marked studio with the `fss scrape` command that repairs
it (the text names the first ten studios, then `… and N more`); it is absent
when nothing is marked. The check also carries an `interrupted` array (absent
when empty) with every marked studio, whatever the cap on `detail`:
`{"url": "https://…/studio", "since": "2026-12-01T10:30:00Z"}`, ordered by URL.
See [usage.md](usage.md#fss-doctor). `--prune` still deletes, and the
`vocabulary` check's `detail` says what was removed.

With a database, a `studios stored twice` check in the `Database` section is always `warn` and absent when no studio is stored under two keys. Its `duplicates` array (absent when empty) lists every group, whatever the cap on `detail`: `{"reason": "identity", "urls": ["https://…/studio/123/old", "https://…/studio/123/new"]}`, or `{"reason": "scenes", "urls": […], "shared": 95}` where `shared` is the scenes two of the keys have in common (the smallest such overlap among the flagged pairs; absent for `identity`). `urls` is sorted and groups are ordered by their first URL. See [usage.md](usage.md#fss-doctor).

A studio that `fss forget` removed whose JSON files in `out_dir` are the ones
the forget left there, unchanged, does not fail `store contents`; the check's
`notes` array (absent when empty) holds one line per such studio, also written
in `detail`. A file of that studio the forget did not leave, or one changed
since, fails the check as before.

A flag covered by `fss doctor --ack` stays in `detail` as `acknowledged: …`
and is also listed in the check's `acknowledged` array, which is absent
otherwise; it does not fail the check.

`fss doctor --ack <studio-url>` runs no checks and has its own result, with
`ok` false and exit code 1 only on error:

```json
{"acknowledged":[{"studioUrl":"https://example.com/studio","flags":["https://example.com/studio: 30 scenes on the last complete run, median 100 before"]}],"nothingFlagged":["https://healthy.example"]}
```

`acknowledged` lists each studio whose flags were recorded, `nothingFlagged`
each one that had none (nothing is written for those). A studio with no run
history is `invalid_args`, and then nothing is acknowledged; the result is
empty.

## version

```json
{"version":"v1.40.0","commit":"…","date":"…","channel":"release","latest":"v1.41.0","updateAvailable":true}
```

A failed update check is not an error: `latest` is `null` and
`updateCheckError` says why. `--update` cannot be combined with `--format json`.

`--offline` makes no network request and returns only the build identity, which
is what a program driving `fss` should read first (`formatVersion` lives in the
envelope). `latest`, `updateAvailable` and `updateCheckError` are absent, and
`os`/`arch` are added:

```json
{"version":"v1.40.0","commit":"…","date":"…","channel":"release","os":"linux","arch":"amd64"}
```

`channel` is omitted when the build was not stamped with one. `--offline`
cannot be combined with `--update`.

## stash import

`fss stash import --format json` prints one envelope on stdout. The per-scene
commentary, progress and summary of the text output are dropped (the result
carries the same facts); warnings still go to stderr. It never prompts. Without
`--apply` it is a dry run, and the result says so in `apply`.

```json
{
  "formatVersion": 1,
  "command": "stash import",
  "ok": true,
  "result": {
    "apply": false,
    "stats": {"total": 1, "matched": 1, "updated": 0, "skipped": 0, "ambiguous": 0,
              "upToDate": 0, "partial": 0, "failed": 0},
    "scenes": [
      {
        "stashSceneId": "7",
        "filename": "Some Title.mp4",
        "matchedTo": "Some Title",
        "status": "wouldUpdate",
        "changes": {
          "title": {"from": "", "to": "Some Title"},
          "performers": {"added": ["Jane"]},
          "tags": {"added": ["Tag One", "fss-imported"]}
        },
        "conflicts": [
          {"field": "date", "kept": "siteA", "dropped": ["siteB: 2024-01-02"]}
        ]
      }
    ],
    "wouldCreate": {"performers": ["Jane"], "tags": ["Tag One", "fss-imported"], "studios": []},
    "failures": []
  },
  "error": null
}
```

- `stats` counts every Stash scene examined. `skipped` (no match, or no file)
  and `upToDate` scenes are counted but not listed in `scenes`.
- `scenes` lists each matched scene that has changes, plus ambiguous ones. In a
  dry run `status` is `wouldUpdate`; with `--apply` it is `updated`, `partial`
  (the update landed but a tag, performer, studio or cover call failed, or
  adding the tags, performers or URLs to the scene failed) or `failed`. An ambiguous scene has `status: "ambiguous"` and `candidates` (how
  many distinct titles matched) and no `changes`. Its `candidateScenes` are the scenes that fit, at most 20, each with
  `title` and `siteId` and, when known, `url`, `date` and `duration` in seconds.
- `skippedReasons` splits `stats.skipped`: `noStoredScene` (no stored scene fits the file name) and `noFile`; with
  `--torrents` instead `noTorrent` (no torrent, nor a stored scene, fits), `tooLittleText`, `unverified` and `other`.
  It is absent when nothing was skipped, and with `--apply-plan`.
- `wouldCreate` lists names that differ only in upper and lower case once: the servers treat them as one.
- `changes` is keyed by field (`title`, `details`, `date`, `urls`, `tags`,
  `performers`, `studio`, `cover`, `organized`). Scalars carry `from` and `to`
  (`details` and `cover` are shortened to a preview); list fields carry
  `added`. For a `partial` scene, `changes` leaves out the tags and performers
  that failed, the URLs if adding them failed, and the studio if it could not
  be looked up or created. These are the planned changes, whether or not the scene is linked
  to a StashDB entry; the changelog `fss stash revert` reads is unaffected.
- `conflicts` lists scalar fields where the contributing sites disagreed. `kept`
  is the site whose value was used, or empty when the existing Stash value was
  kept; `dropped` holds `"site: value"` strings.
- `wouldCreate` appears only on a dry run, and lists what `--apply` would create.
- `failures` is `[{sceneId, filename, op, name, error}]`, and is empty rather
  than null when nothing failed. `name` is omitted for `op: "update"`. A failed
  add (`op` `tag`, `performer` or `urls`) has one entry per tag, performer or
  URL that call was adding, and none for what the scene already had.
- `changelogPath` appears when `--apply` wrote the StashDB changelog.

Failures: an unreachable Stash is `error.code: "stash_unreachable"`; a bad
`--fields` value or a `--performer`/`--studio` Stash does not have is
`invalid_args`. So is `--torrents` with a path that does not exist, or with a `--from-*`
flag but no `--json`, `--dir` or `--db`, `--torrent-new-tags` without `--torrents` or `--db-torrents`, and `--db-torrents` without `--db` or with a database that holds no torrent data; a run in which
no usable torrent with a video was found is `error`. When `--apply` finishes with failed or `partial` scenes (error
code `error`) the exit code is 1, and 3 when it is interrupted (error code `interrupted`); `ok` is `false`,
and `result` is still filled in; each scene keeps its own `status`.

With `--torrents` or `--db-torrents` ([stash.md](stash.md#importing-from-torrents)) the shape is the same,
with these differences. The example is part of a dry run:

```json
{
  "scenes": [
    {
      "stashSceneId": "2",
      "filename": "renamed.mp4",
      "matchedTo": "Walk in the Forest",
      "status": "wouldUpdate",
      "changes": {
        "title": {"from": "", "to": "Walk in the Forest"},
        "performers": {"added": ["Hester Prynne"]}
      },
      "method": "piece",
      "reason": "same size and content, different name",
      "ambiguousPerformers": ["Pearl Prynne"]
    },
    {
      "stashSceneId": "4",
      "filename": "0042.mp4",
      "status": "skipped",
      "method": "exact",
      "reason": "in a pack, and the file name says too little"
    }
  ],
  "droppedTags": ["letters"],
  "droppedStudios": ["nosuchplace"],
  "torrentProblems": [{"path": "/torrents/broken.torrent", "error": "truncated data"}]
}
```

- `scenes` lists every scene except those no torrent has a file for, which are only
  counted in `stats.skipped`. `status` can also be `upToDate` (nothing to fill),
  `skipped`, and `unverified`: a torrent has a file of this size, but nothing else
  confirms it. An `unverified` scene counts as `skipped` in `stats`.
- `method` is `exact`, `piece` or `size`, and `reason` explains the match, or why
  nothing is written.
- `possiblePerformers` and `ambiguousPerformers` list names that were not written: the
  first are not certain, the second belong to several performers on the server. Both
  are absent for a scene that already has performers.
- `failures` can have entries on a dry run too: a tag, performer, studio or cover that
  could not be looked up. `ok` is still `true`, and the exit code 0.
- A cover link in `changes` and `failures` has no query or fragment.
- `droppedTags` lists the tags left out because the server does not have them, and
  `droppedStudios` the studios that were not certain enough to write.
- `torrentProblems` lists the torrent files and folders that could not be read, as for
  [`identify`](#identify).
- `matchedTo` is absent when the torrent gives no title. `conflicts` and `candidates`
  are always absent with torrents alone.
- `changelogPath` appears when `--apply` changed anything but covers, since every other
  change is recorded.

With `--torrents` and stored scenes (`--json`, `--dir` or `--db`,
[stash.md](stash.md#together-with-scraped-scenes)), an entry of `scenes` can also have:

```json
{
  "stashSceneId": "1",
  "filename": "exact.mp4",
  "matchedTo": "The Scarlet Thread",
  "status": "wouldUpdate",
  "changes": {
    "title": {"from": "", "to": "The Scarlet Thread"},
    "tags": {"added": ["red hair", "fss_import"]},
    "urls": {"added": ["https://shop.example/quill/1"]}
  },
  "method": "exact",
  "reason": "same name and size",
  "storedMatch": "torrentTitle",
  "fromStored": ["title", "urls"],
  "fromTorrent": ["tags"]
}
```

- `storedMatch` says how the stored scene was found: `fileName` or `torrentTitle`. It is
  absent when none was used.
- `fromStored` and `fromTorrent` sort the keys of `changes` by where the value came
  from. `organized` is in neither, nor is `tags` when only the import marker is added.
- `storedNote` says why a stored scene that seemed to fit was left out, for example
  `it does not fit the video: another length, other performers`. The torrent is then used alone.
- `method` is absent when only a stored scene describes the scene.
- `candidates` counts the stored scenes that fit an `ambiguous` scene, and is absent
  when the torrents are what is ambiguous. `conflicts` is as without `--torrents`, for
  the fields in `fromStored`.

### Saved plans

With `--save-plan` and `--apply-plan` ([usage.md](usage.md#saved-plans)), the results of
`stash import`, `cove import` and `identify` have these additional fields:

```json
{
  "stats": {"total": 3, "matched": 1, "updated": 1, "changed": 1, "alreadyApplied": 1},
  "scenes": [
    {"stashSceneId": "42", "filename": "a.mp4", "matchedTo": "Market Day", "status": "changed",
     "reason": "changed since the plan was made: title"}
  ],
  "plan": {"path": "plan.json", "entries": 3, "fssVersion": "1.38.0", "createdAt": "2026-12-29T10:00:00Z"}
}
```

- `plan` describes the file that was written or applied. `entries` counts all entries in
  it, also with `--only`. It is absent when no plan was written.
- `stats.changed` and `stats.alreadyApplied` appear only with `--apply-plan`, and only
  above zero. `status` can be `changed` or `alreadyApplied` too. Such an entry was left
  alone and is no failure. The why is in `reason`, or in `skipReason` for `identify`.
- `notInPlan` lists the fields of an entry that `--save-plan` left out: `cover`, when the
  link comes from a torrent and may be personal.
- `--only` takes `stashSceneId`, `coveVideoId`, or the `id` that a file of `identify` has.
  `id` is there for every file that is in the plan.
- `stats.total` counts the entries that were looked at, not the scenes on the server.
- A plan that is damaged, too large, of another command, for another server or directory,
  or of a newer format is `invalid_args`, with `result: null`. So is an option that cannot
  go with `--apply-plan`, and an unknown ID in `--only`. Nothing was written then.
- An interrupted saving run writes no plan and exits 3.

The plan file has its own `formatVersion`, `type` (`fss-plan`) and `command`. Its other
fields can change between versions of FSS, so do not write such files yourself.

## cove import

`fss cove import --format json` has the same envelope and rules as
[`stash import`](#stash-import), with these differences.

- `command` is `"cove import"`, and each entry of `scenes` carries
  `coveVideoId` where Stash has `stashSceneId`. Cove ids are integers written
  as strings.
- `stats` adds `coverKept`: matched videos whose cover was left alone because
  Cove already had one and `--cover-replace` was not given.
- The fields for `--torrents` and `--db-torrents` are the same.
- `changelogPath` names `fss-cove-changelog.json`, which records every applied
  video, unless only its cover changed.
- An unreachable Cove is `error.code: "cove_unreachable"`. A missing or
  rejected API token is `config`. A token without permission to read file paths
  is a plain `error`.

## stash unmatched

`fss stash unmatched --format json` lists the Stash scenes with no StashDB metadata,
ordered by path:

```json
{"total":3,"offset":1,"limit":1,"count":1,"hasMore":true,"scenes":[{"stashSceneId":"2","filename":"clip.mp4","title":"","performers":["Jane Eyre"]}]}
```

- `total` is the number of unmatched scenes that fit `--performer`, `--studio` and
  `--filter`, and `count` the size of this page. `limit` is `--top`, and 0 means all.
- `filename`, `title` and `performers` are always present, and empty when Stash has
  none. No scene is `total: 0` with `scenes: []`, not an error.

Failures: an unreachable Stash is `stash_unreachable`. A negative `--offset`, or a
`--performer` or `--studio` that Stash does not have, is `invalid_args`.

## cove unmatched

`fss cove unmatched --format json` is the same as [`stash unmatched`](#stash-unmatched)
for the Cove videos without a link to a metadata server, oldest first. Each entry of
`scenes` carries `coveVideoId` where Stash has `stashSceneId`. An unreachable Cove is
`cove_unreachable`, and a missing or rejected API token is `config`.

## catalog gaps

`fss catalog gaps --format json` prints one envelope. See [catalog.md](catalog.md#gaps) for what
the buckets and reasons mean. The example shows one entry of each kind of list:

```json
{
  "library": "cove",
  "source": {"kind": "json", "path": "/data/fss"},
  "stores": [
    {"url": "https://shop.example/studio/7", "status": "scraped", "lastScraped": "2026-06-01T10:00:00Z", "listings": 9, "gone": 2},
    {"url": "https://clips.example/jane", "status": "never_scraped", "lastScraped": null, "listings": 0, "gone": 0}
  ],
  "counts": {
    "works": 8, "owned": 3, "ownedNotLinked": 2, "missing": 2, "gone": 1, "uncertain": 2, "localOnly": 1,
    "videosRead": 5, "uncertainVideos": 1, "notVideo": 0
  },
  "notices": ["https://clips.example/jane was never scraped, so nothing it sells is counted"],
  "total": 9, "offset": 0, "limit": 2, "count": 2, "hasMore": true,
  "entries": [
    {
      "bucket": "missing",
      "title": "Winter Walk", "date": "2021-01-01", "duration": 702,
      "listings": [
        {"site": "shop", "store": "https://shop.example/studio/7", "url": "https://shop.example/studio/7/1002", "date": "2021-01-01", "price": 9.99, "currency": "EUR", "gone": false}
      ]
    },
    {
      "bucket": "uncertain", "reason": "duration_differs",
      "title": "Two Lengths", "date": "2023-01-01", "duration": 907,
      "listings": [{"site": "shop", "store": "https://shop.example/studio/7", "url": "https://shop.example/studio/7/1007", "gone": false}],
      "candidates": [
        {"id": "3", "title": "Two Lengths", "file": "a3.mp4", "url": "http://localhost:5073/video/3", "duration": 1500, "linked": false, "matchedBy": "title", "reason": "duration_differs"}
      ]
    }
  ]
}
```

- `stores[].status` is `scraped`, `never_scraped`, `cut_off`, `failed` or `unknown` (there are
  scenes, but no record of when they were scraped).
- `counts` always covers everything; `total` counts the entries that fit `--bucket` and
  `--not-linked`. `counts.localOnly` is `null` when it was not computed, and `noLocalOnly` then
  says why.
- An `owned` or `local_only` entry has `videos`, with the same fields as `candidates`.
  `matchedBy` is `url`, `title` or `file`. `linked` says whether the video has an entry on a
  metadata server. An owned entry can have `candidates` as well: further videos that may be the
  same work.
- The candidates of a work with the reason `same_title` or `similar_title` can be the videos of
  another, owned work.
- `videos` and `candidates` stop at 20 per entry; `moreVideos` and `moreCandidates` then count the
  rest.
- `date` and `price` are left out when no store gives them. `price` is the latest one, 0 when
  free, and `currency` is left out when the store did not say.
- Entries come by bucket (`missing`, `gone`, `uncertain`, `local_only`, `owned`), newest first.

Failures: no scope, an unknown bucket, a negative `--limit` or `--offset`, and `--in` left out
when the config file sets both servers or neither are `invalid_args`. A server that does not answer is
`stash_unreachable` or `cove_unreachable`, a refused Cove token `config`. A creator that is not
in `creators.d`, or a filter that no scene fits, is `error`. `Ctrl-C` is `interrupted`.

## catalog dates

`fss catalog dates --format json` has `library`, `source`, `stores`, `notices` and the paging
fields of [`catalog gaps`](#catalog-gaps), and lists videos:

```json
{
  "counts": {"videosRead": 7, "compared": 4, "later": 1, "noDate": 1, "oneDay": 1, "uncertain": 2, "unreadable": 0},
  "videos": [
    {
      "status": "later",
      "id": "1", "title": "Garden Walk", "file": "a1.mp4", "url": "http://localhost:9999/scenes/1",
      "date": "2020-03-04", "duration": 602, "linked": true, "matchedBy": "title",
      "work": "Garden Walk", "earliest": "2018-07-08", "daysLate": 605,
      "dates": [
        {"site": "clips", "url": "https://clips.example/jane/9001", "date": "2018-07-08", "gone": false},
        {"site": "shop", "url": "https://shop.example/studio/7/1001", "date": "2020-03-04", "gone": false}
      ]
    }
  ]
}
```

- `status` is `later` or `no_date`; the latter has no `date` and no `daysLate`.
- `dates` leaves out the other listings of a store when the video carries the address of one, and
  `earliest` is the earliest of `dates`.
- `date` is what the server holds, so it can be `YYYY` or `YYYY-MM`. `daysLate` then counts from
  the first day it can mean.
- `counts.later` leaves out dates one day late, which `oneDay` counts, unless `--one-day` is
  given. `unreadable` counts videos whose date is none.
- `later` entries come first, the latest on top.

Failures are those of `catalog gaps`, except that the scope can be left out. An unknown
`--status` is `invalid_args`.

## catalog stores

`fss catalog stores --format json` lists performers, with the paging fields:

```json
{
  "library": "stash",
  "source": {"kind": "db", "path": "/data/fss.db"},
  "minVideos": 10,
  "notices": [],
  "total": 1, "offset": 0, "limit": 50, "count": 1, "hasMore": false,
  "performers": [
    {
      "id": "12", "name": "Jane Roe", "videosNotLinked": 48,
      "pages": [
        {"url": "https://clips.example/jane", "status": "supported", "scraper": "clips", "onPerformer": true, "onVideos": 0},
        {"url": "https://shop.example/studio/007", "status": "scraped", "scraper": "shop", "storedAs": "https://shop.example/studio/7", "lastScraped": "2026-06-01T10:00:00Z", "onPerformer": false, "onVideos": 3},
        {"url": "https://films.example/profile/9/jane", "status": "supported", "scraper": "films", "scrapeUrl": "https://films.example/profile/9/jane/videos", "onPerformer": true, "onVideos": 0}
      ],
      "singleVideos": 31, "mainPages": 1
    }
  ]
}
```

- `status` is `scraped`, `supported` or `unsupported`. `storedAs` is the address the store was
  scraped under. `scrapeUrl` is there when a supported page is not itself what `fss scrape` takes:
  pass this address instead.
- `disambiguation` is what the server has to tell performers of one name apart, left out when it has
  nothing.
- `onPerformer` and `onVideos` say where the server has the address: on the performer, and on how
  many of the videos read.
- `singleVideos` and `mainPages` count the addresses that were left out. `pages` stops at 100;
  `morePages` counts the rest.
- `minVideos` is 0 with `--performer`.

Failures: a `--performer` the server does not have, or has twice, and a `--min-videos` below 1
are `invalid_args`; the rest is as for `catalog gaps`.

## identify

`fss identify <video-dir> --format json` prints one envelope on stdout and never
prompts. The progress lines of the text output are dropped. Without `--apply` it
is a dry run, and `apply` says so. The example is a dry run over a directory of
empty files (shortened to three of its eight files):

```json
{
  "formatVersion": 1,
  "command": "identify",
  "ok": true,
  "result": {
    "directory": "/videos",
    "source": {"kind": "json", "path": "1 file(s)"},
    "apply": false,
    "found": 8,
    "processed": 8,
    "interrupted": false,
    "stats": {"total": 8, "matched": 4, "unmatched": 1, "ambiguous": 1, "skipped": 2},
    "files": [
      {
        "file": "Alpha Scene.mp4",
        "status": "matched",
        "confidence": "exact",
        "title": "Alpha Scene",
        "sources": [
          {"studioUrl": "https://example.com", "sceneId": "1", "title": "Alpha Scene", "url": "https://example.com/1"}
        ],
        "nfoPath": "/videos/Alpha Scene.nfo",
        "nfoWritten": false
      },
      {"file": "Gamma Scene.mp4", "status": "skipped", "skipReason": "nfo exists", "nfoWritten": false},
      {"file": "Twin Title.mp4", "status": "ambiguous", "nfoWritten": false}
    ]
  },
  "error": null
}
```

- `files` has one entry per video examined, in path order, `file` relative to
  `directory` with `/` separators. `status` is `matched`, `unmatched`,
  `ambiguous`, `skipped` or `failed`; `stats` counts the same, except that
  `stats.failed` appears only when it is above zero. On a dry run `matched`
  means the file would be written.
- A `matched` file has `confidence` (`exact` or `substring`), the merged `title`,
  and `sources`: the stored scenes it merged, by `studioUrl` and `sceneId`
  (several when the same scene was found on more than one site). `nfoPath` is
  where the sidecar is, or would be, written; `nfoWritten` is true only when
  `--apply` wrote it.
- A `skipped` file has `skipReason`: an existing `.nfo` (without `--force`) or a
  shared `.nfo` name.
- An `ambiguous` file has `candidateScenes` when stored scenes are what cannot be told apart, as for
  [`stash import`](#stash-import).
- A `failed` file matched but its `.nfo` could not be written (a read-only
  directory, say). It carries `confidence`, `title`, `sources` and `nfoPath` like
  a matched file, `nfoWritten: false`, and `writeError` (string, present only on
  this status) with the cause. A `posterPath` saved before the failure is still
  reported.
- With `--poster --apply`, `posterPath` names a saved poster and `posterError`
  says why one could not be saved (the `.nfo` is still written), and
  `result.posters` totals `saved` and `unavailable`. A dry run downloads nothing
  and reports no poster.
- `reportPath` appears when `--apply` wrote `fss-report.txt`.

With `--torrents` ([identify.md](identify.md#torrents)) the shape is the same, with
these differences. The example is one matched and one unmatched file of a dry run:

```json
{
  "source": {"kind": "torrents", "path": "/torrents"},
  "files": [
    {
      "file": "renamed.mp4",
      "status": "matched",
      "confidence": "exact",
      "title": "Walk in the Forest",
      "nfoPath": "/videos/renamed.nfo",
      "nfoWritten": false,
      "method": "piece",
      "reason": "same size and content, different name",
      "possiblePerformers": ["Pearl Prynne"]
    },
    {"file": "unknown.mp4", "status": "unmatched", "nfoWritten": false, "reason": "no torrent has this file"}
  ]
}
```

- `source.kind` is `torrents`, and `source.path` lists the paths given.
- `method` is `exact` (same name and size) or `piece` (same size, and a checksum of
  the contents agrees). It is absent when no torrent has the file, and when the video
  was skipped before the torrents were asked or could not be read. `confidence` is
  `exact` for both methods.
- `reason` explains a `matched`, `failed`, `unmatched` or `ambiguous` file. A
  `skipped` file has `skipReason` instead, which can also say that too little is
  known about the video or that it could not be read.
- `possiblePerformers` lists names that may be performers and were not written.
  `ambiguousPerformers` lists names that several performers of the server share. It
  appears only with `--performers-from`.
- `result.performersFrom` appears with `--performers-from`: `server` is `stash` or
  `cove`, and `count` is how many performers it has, e.g.
  `{"server": "stash", "count": 412}`.
- `sources` is absent: a torrent is not a stored scene.
- With stored scenes as well (`--json`, `--dir` or `--db`,
  [identify.md](identify.md#together-with-scraped-scenes)), `result.storedSource` has
  the `kind` and `path` of their source, and `sources` lists the stored scenes used. A
  file can have `storedMatch`, `storedNote`, `fromStored` and `fromTorrent`, as for
  [`stash import`](#stash-import); the last two list the fields written to the `.nfo`:
  `title`, `details`, `date`, `urls`, `tags`, `performers`, `studio` and `cover`. When
  only a stored scene describes the video, `method` is absent, and `confidence` is
  `exact` or `substring`, as without `--torrents`.
- With `--db` alone and torrent data in the database, `source` is the database. A file
  that a torrent has carries the fields above, except that a stored scene the torrent adds
  nothing to is reported as without torrents, with `confidence` and `sources` only.
- `result.torrentProblems` lists the torrent files and folders that could not be
  read, each with `path` and `error`. It is absent when there are none. A name that
  looks like an infohash is shown as `<infohash>`.

Unmatched, ambiguous and skipped files are results, not failures: the exit code
is 0. A `failed` file is a failure: every file is still processed and the report
is written when the directory allows it, then the run exits 1 with `ok: false`,
`error.code: "error"` and `result` filled in. When the report cannot be written
either, the error message names the `.nfo` failures first and the report failure
after them. A bad scene source, a directory with no videos or an unreadable directory
is an error envelope with `result: null`. So is a `--torrents` run in which no usable
torrent with a video was found (`error`). `--db` together with `--json`/`--dir`,
`--torrents` with a `--from-*` flag but no `--json`, `--dir` or `--db`, a `--torrents` path that does not exist,
a video directory that does not exist and a scene source that does not exist
(a `--json` file, `--dir` or default `out_dir`; the same for `compare`,
`stash import`, `creators suggest` and `scenes`) are `invalid_args`; a missing `--db` file, a directory with no videos, any other unreadable source or
directory, and a failed write of `fss-report.txt` are `error`. None of them is
`transport`, which is for pages that never arrived. An interrupted run exits 3 with
`error.code: "interrupted"`, `result.interrupted: true`, `processed` below
`found`, and no report file. Interrupted while the torrents or the performers are
loading, both are 0.

`--performers-from` without `--torrents` or a `--db` that holds torrent data, or with another value than `stash` or `cove`,
is `invalid_args`. A server that does not answer is `stash_unreachable` or
`cove_unreachable`; so is a Stash that refuses the API key, while a missing or rejected
Cove token is `config`. A failure while the performers are read is `error`. All of them have `result: null`, and no `.nfo` is
written.

## forget

`fss forget --format json` prints one envelope and never prompts: `--all
--apply` needs `--yes` or is refused (`reason: not_confirmed`). The result is
filled in on failure too, so a caller can show which studios were not found or
not removed. `mode` is `forget` or `restore`.

```json
{
  "mode": "forget",
  "applied": true,
  "store": {"kind": "sqlite", "path": "/home/me/.local/share/fss/fss.db"},
  "studios": [
    {"input": "https://…/studio/1", "url": "https://…/studio/1", "name": "…", "status": "removed",
     "scenes": 2, "softDeleted": 1, "priceSnapshots": 2, "runs": 1,
     "trashFiles": ["/home/me/.local/share/fss/forgotten/20261206T101500Z/studios/….json"]},
    {"input": "https://…/other", "url": "https://…/other", "status": "not_found",
     "scenes": 0, "softDeleted": 0, "priceSnapshots": 0, "runs": 0}
  ],
  "totals": {"studios": 1, "scenes": 2, "priceSnapshots": 2, "runs": 1, "exports": 0, "notFound": 1},
  "trash": "/home/me/.local/share/fss/forgotten/20261206T101500Z",
  "swept": [],
  "vocabularyPruned": {"performers": 1, "tags": 1}
}
```

- `status` is `would_remove` (dry run), `removed`, `not_found`,
  `not_removed` (the run was interrupted or failed before reaching it; it is
  fully present), or `partly_removed` (the delete began and then failed, e.g.
  an export could not be removed; `error` says why and its trash is kept).
  Totals count `would_remove`, `removed` and `partly_removed` studios.
  `would_clear_mark` (dry run) and `mark_cleared` (applied) name a studio that
  holds only an interrupted-scrape mark: nothing is stored for it, so there is
  no trash for it and no count in the totals, and the exit code is 0. Such a
  studio is not `not_found`, and with `--all` it appears in `studios` too. If
  the studio was stored again before the clear it is `not_removed` with an
  `error`, its mark is kept, and, as for any `not_removed`, the command fails
  (`ok: false`, exit 1, error code `error`) once every other mark is cleared.
- `files` lists a flat store's studio files; `exports` the files `--files`
  removes (also listed in a dry run). `input` is absent for `--all`.
- `torrents`, on a studio and in `totals`, counts the torrents removed with
  [torrent data](storage.md#data-from-torrents). It is absent when there are none.
- `trash` is set only when something was removed. `swept` names trash folders
  older than 30 days that this run deleted.
- `database` appears with `--all` on a database: `{path, bytes, freeBytes,
  copy, reclaimed, bytesAfter, reclaimError}`; `freeBytes` is `null` where it
  cannot be read, and `copy` is the database copy once taken. After a clean
  `--all` the database is vacuumed: `reclaimed` is then `true` and `bytesAfter`
  its new size; if that failed, `reclaimError` says why and the forget still
  succeeded (`ok: true`). A checkpoint that could not finish because another
  program was reading the database, or a file that did not get smaller, is also
  a `reclaimError`, never `reclaimed`. All three are absent otherwise.
- `skippedFiles` (`--all` on the JSON store) names `.json` files left alone
  because they are not studio files or name no studio.
- A studio that another forget removed before this one reached it is
  `not_found`; if every studio named turns out that way the command is
  `invalid_args` (exit 1), as when none was there to begin with.
- None of the studios named in the library is `invalid_args` (exit 1); naming
  some that are and some that are not succeeds. `refused` reasons are
  `not_confirmed`, `insufficient_space` and `other_store`; `interrupted` means
  Ctrl-C, after which every studio is either `removed` or `not_removed`.

With `--restore` the studio list moves under `restore`:

```json
{
  "mode": "restore",
  "applied": true,
  "store": {"kind": "sqlite", "path": "…/fss.db"},
  "restore": {
    "root": "/home/me/.local/share/fss/forgotten",
    "available": [{"name": "20261206T101500Z", "path": "…", "createdAt": "2026-12-06T10:15:00Z",
                   "store": {"kind": "sqlite", "path": "…/fss.db"}, "all": false,
                   "studios": 1, "scenes": 2, "complete": true}],
    "chosen": "20261206T101500Z",
    "studios": [{"url": "https://…/studio/1", "name": "…", "status": "restored", "scenes": 2, "runs": 1},
                {"url": "https://…/studio/2", "status": "skipped", "scenes": 0, "runs": 0,
                 "reason": "already in the store; restore only brings back studios that are absent. …"}]
  }
}
```

`torrents` counts the stored torrents, in `available` and in `studios`; it is absent
when there are none. `available` is newest first; `complete: false` marks a folder whose write was
cut short, for which nothing was removed. An entry with `reason` `full_scrape` is a copy that a full scrape
over MCP made before it dropped scenes ([mcp.md](mcp.md#getting-dropped-scenes-back)); `--restore` without a name never picks one. Without `--apply` the statuses are
`would_restore` (`runs` is the run count the trash holds, as in the apply run, for an `--all` trash too); with nothing in the trash, the dry run succeeds with an empty
`available` and no `chosen`. A studio that fails is `failed` with an `error`,
and `scenes` and `runs` 0: nothing of it was restored. A restored studio may
carry a `warning` (a JSON-store restore whose note in `restoring.log` could not
be cleared); it does not change `ok`.
A studio already in the store, one a killed forget never removed, or one whose
delete began and is not known to have finished (on a database, unless the
database's record shows this trash's forget deleted it) is `skipped` with a `reason` (dry run and apply alike); skipping is not a failure,
so a restore that skips everything still exits 0. A manifest from a newer fss,
or naming paths outside the trash folder, is `invalid_args`.

## compare

`fss compare --format json` prints one envelope. It honours `--top`,
`--exclusives` and `--csv`; the "Shared titles written" line is not printed.

```json
{
  "formatVersion": 1,
  "command": "compare",
  "ok": true,
  "result": {
    "creators": [
      {
        "name": "Someone",
        "heuristicGrouping": false,
        "stores": [
          {"url": "https://a.example.com", "label": "a.example.com", "scenes": 2,
           "shared": 1, "exclusive": 1, "avgPrice": 17.5, "currency": "USD"}
        ],
        "cheapest": [{"store": "https://b.example.com", "titles": 1, "savingsTotal": 20}],
        "widestGaps": [
          {"title": "Shared One",
           "low": {"store": "https://b.example.com", "price": 10, "currency": "USD"},
           "high": {"store": "https://a.example.com", "price": 30, "currency": "USD"},
           "gap": 20}
        ],
        "mixedCurrencyTitles": 0,
        "exclusives": [{"store": "https://a.example.com", "titles": ["A Exclusive"]}]
      }
    ],
    "csvPath": "out.csv",
    "notices": ["No creators defined ..."]
  },
  "error": null
}
```

- `heuristicGrouping` is true when no creator files exist and the storefronts
  were grouped by the `fss creators suggest` heuristic. The matching entry in
  `notices` is omitted when notices are turned off.
- `avgPrice` is `null` when a store has no priced listings or priced them in
  more than one currency (`mixedCurrency: true`). `currency` is omitted when
  the snapshot carried none, which text mode renders as `$`.
- `cheapest` counts, per store, the shared titles it is strictly cheapest on;
  `savingsTotal` is the summed gap to the dearest store; for a store pricing in
  more than one currency it stays 0 and `mixedCurrency` is true. A tie credits no one.
- `widestGaps` holds at most `--top` entries, widest first. `store` is a store
  URL, as in `stores[].url`.
- `exclusives` is present only with `--exclusives`, and lists the titles each
  store alone carries.
- `csvPath` is present only when `--csv` was given and a report was produced.
- When there is nothing to compare, `ok` is `true`, `creators` is `[]` and
  `message` holds the same sentence text mode prints.

## scrape

`fss scrape --format json` writes [JSON Lines](https://jsonlines.org/) to stdout: one line per finished target, then one summary line. Each line is flushed as it is written, so a caller can follow a run that takes hours. Everything a human would read (`Full scrape: ...`, `Done: ...`, warnings, the `--stale` plan, `[notice]` lines) goes to stderr, and no carriage-return progress is printed.

`--format` is not `-o/--output`: `--output json,csv` chooses which export files are written, `--format json` chooses how the run is reported. They combine freely.

The run never prompts. A `--full`/`--refresh` that trips a save guard (coverage collapse, all-new, field churn) is refused unless `--force` is given, as when stdin is not a terminal. Exit codes are unchanged (0 success, 1 failure, 2 refused, 3 interrupted) and the summary's `ok` is true exactly when the exit code is 0.

Target line, written when a target finishes:

```json
{"formatVersion":1,"command":"scrape","type":"target","ok":true,"result":{"url":"https://example.com/studio/42","siteId":"example","creator":"Jane Eyre","mode":"incremental","language":"de","status":"saved","scenesSaved":412,"coverage":{"stored":410,"seen":380,"dropped":30,"fresh":382},"filled":{"title":382,"date":380,"performers":301,"tags":250,"duration":382,"thumbnail":382,"description":120,"price":0},"complete":true,"stoppedEarly":false,"failures":{"transport":0,"parse":0,"absent":0,"unknown":0},"written":["/data/fss.db","/data/example-com-studio-42-1a2b3c4d.json"],"elapsedSeconds":41.2},"error":null}
```

Summary line, always the last line:

```json
{"formatVersion":1,"command":"scrape","type":"summary","ok":false,"result":{"targets":2,"saved":1,"failed":0,"refused":1,"skipped":0,"interrupted":false},"error":{"code":"refused","message":"refused destructive save: 0 scenes scraped, 410 stored","reason":"zero_scenes"}}
```

The summary `error` is the error behind the exit code: when targets end differently, an interrupt outranks a failure, which outranks a refusal, so `code` always agrees with the exit status. A refusal carries its `reason` here too. A run that fails before any target starts (bad flags, an unreadable config, nothing to scrape, a store that cannot be opened) prints only a summary with `targets` 0 and `ok` false; `--stale` with nothing due prints a summary with `targets` 0 and `ok` true.

The target that was running when the run was interrupted counts towards `targets` and sets `interrupted`, but falls in none of the other buckets, so `saved + failed + refused + skipped` is one short of `targets` after an interrupt. Its own line says what it saved.

`--help` wins over `--format json` on every command: it prints help text and exits 0.

Target result fields:

| Field | Meaning |
| --- | --- |
| `url`, `siteId` | The studio URL as scraped, and the scraper that handled it. `siteId` is absent when no scraper matched the URL (`unsupported_url`) and on a `skipped` target, which never got as far as choosing one |
| `creator` | Set when the target came from `--creator`/`--all-creators` |
| `mode` | `incremental`, `full` or `refresh` |
| `language` | The content language requested, when one was set |
| `status` | See below |
| `scenesSaved` | Scenes in the store for this studio after the save, not only the new ones |
| `coverage` | `stored` live scenes before, `seen` of them re-collected, `dropped` stored scenes not re-collected, `fresh` distinct scenes collected. Absent when the scrape never ran (see `complete`) |
| `filled` | How many of the `coverage.fresh` scenes had each field: an object of integers `title`, `date`, `performers`, `tags`, `duration`, `thumbnail`, `description`, `price` (the same names and counts as the run record's `filled`, see [metadata.md](metadata.md#run-history)). The fill rate is a count over `coverage.fresh`. Present exactly when `coverage` is |
| `complete` | False when fetch errors cost scenes or the run was cancelled; such a run never drops or soft-deletes. Absent, like `coverage`, when the target ended before its scraper started collecting: an unsupported URL, a studio lock or store that could not be taken or opened, a content language the scraper cannot serve, or a `skipped` target. Treat absent as "unknown", not as `true` |
| `stoppedEarly` | The incremental early stop fired |
| `failures` | Errors reported in this run, by kind: `transport`, `parse`, `absent`, `unknown`. A count above zero does not by itself mean data is missing: an `absent` error, and a problem reported beside a complete scene (a release date the scraper could not read, counted under `parse`), leave `complete` true. Read `complete` and `status`, not the counts |
| `written` | The database file when `--db` is in use, plus the export files (`.json`/`.csv`); empty when nothing was saved. A whole-marketplace run writes no export files, so there it is the database only |
| `elapsedSeconds` | Wall time for this target |
| `refusalReason` | Present when `status` is `refused` |
| `guardWarnings` | The save guards this run tripped, in the order `coverage_collapse`, `all_new`, `field_churn`; absent when none did. Present on an incremental run too, which only reports them |
| `trashCopy` | Only from the MCP server's full scrapes: the trash folder with a copy of the studio as it was before `coverage.dropped` scenes were dropped ([mcp.md](mcp.md#getting-dropped-scenes-back)). Never present on the command line |
| `repair` | `true` when the studio carried an in-flight mark (its last scrape was cut off), so this incremental run walked the whole listing with no early stop; stored scenes it did not see were kept. Absent otherwise, and never set on `--full` or `--refresh` |
| `detailMissingScenes` | Live scenes stored for this studio after the save that were saved without their own detail page (`detailMissing` in the studio file). Absent when there are none. Each detail page that failed in this run is also counted in `failures`, and makes `complete` false and the status `partial` unless its error was `absent`. (A problem beside a scene that IS complete does not mark the scene and does not make `complete` false) |

`status` values:

| Status | `ok` | Meaning |
| --- | --- | --- |
| `saved` | true | Completed and saved |
| `partial` | true | Saved, but the traversal was incomplete (`complete` is false) |
| `refused` | false | Nothing was written; see `refusalReason`. Error code `refused`, exit 2 |
| `failed` | false | The target errored. Error codes `unsupported_url`, `transport`, `parse` or `error` |
| `interrupted` | false | SIGINT/SIGTERM while this target was running. Whatever it had collected is still saved and reported (`scenesSaved`, `written`). Error code `interrupted`, exit 3 |
| `skipped` | false | Not started because an earlier target was interrupted. Nothing was fetched or saved. Its error is `{"code":"interrupted","message":"skipped: run interrupted"}`, the same code as an interrupted target; tell them apart by `status` |

`refusalReason` values, also repeated in `error.reason`:

- `zero_scenes`: a `--full`/`--refresh` collected nothing for a studio that already holds scenes; `--force` overrides.
- `coverage_collapse`: a completed traversal re-saw under half of at least 10 stored scenes (for `--full`/`--refresh` also fewer than 10 when it would lose at least 2 of them, or when under half of the scenes already known at some earlier time came back and at least 10 of those are missing, which is 5% or more of all live scenes; `error.message` then says how many and since when, because `coverage` alone can look harmless) and the save was declined. For `--full`/`--refresh` the save is declined without `--force`, since JSON mode never prompts; an incremental run only reports it on stderr.
- `all_new`: a completed traversal collected at least half as many scenes as the studio holds (at least 10) and none was already stored: the scraper probably changed how it derives IDs. It always fires together with `coverage_collapse`, which is then the reason; `guardWarnings` carries both.
- `field_churn`: more than half of at least 10 re-collected scenes came back with a different title or performer list. Date churn is only reported: it appears in `guardWarnings` but never refuses a save.

When several guards fire, the reason is the first in `guardWarnings`. See [usage.md](usage.md#field-churn-and-all-new-scrapes) for what each compares.

Targets dropped by `--stale` are not reported as lines.

**Whole-marketplace runs.** Given a marketplace's main page ([usage.md](usage.md#whole-marketplace-scrapes)), JSON mode never asks, so without `--yes` the run is refused before any request: a summary with `targets` 0, `ok` false, exit 2 and error `{"code":"refused","reason":"not_confirmed"}`. With `--yes` each creator is an ordinary target line, and the summary gains a `marketplace` object:

```json
{"formatVersion":1,"command":"scrape","type":"summary","ok":true,"result":{"targets":2,"saved":2,"failed":0,"refused":0,"skipped":0,"interrupted":false,"marketplace":{"url":"https://yourvids.com","siteId":"yourvids","creatorsFound":3,"upToDate":0,"due":3,"limit":2,"queued":2,"suggestedDelayMs":2000,"delayMs":2000,"database":"/data/fss.db"}},"error":null}
```

| Field | Meaning |
| --- | --- |
| `url`, `siteId` | The main page as given, and the scraper that listed its creators |
| `creatorsFound` | Distinct creators in the site's list |
| `empty` | Of those, creators the site itself says have nothing to sell; not scraped. Absent when none |
| `upToDate` | Creators whose last complete scrape is within the refresh window (30 days, or `--stale`); not scraped. A creator whose last scrape was cut off is never counted here |
| `due` | `creatorsFound` minus `empty` and `upToDate` |
| `limit` | `--limit`, absent without it |
| `queued` | Creators this run starts: `due`, or `limit` when that is smaller. One target line each |
| `suggestedDelayMs` | The scraper's suggested delay between requests |
| `delayMs` | The delay the run uses (see usage.md for how it is chosen) |
| `database` | The SQLite database written. A marketplace run always writes to one, so each target's `written` is this file only: no export files are written during the run |
| `repairs` | Of `queued`, creators an earlier run cut off mid-scrape; they run first (usage.md § Whole-marketplace scrapes, Order). Absent when none |
| `stopped` | Set when the run ended before its queue was done; absent when every queued creator ran. An object: `reason` (`interrupted`, or `blocked` when the block breaker stopped the run), `finished` (creators whose scrape ran to its end, whatever its status), `remaining` (creators not finished: never started, or the one cut off), `cutOff` (the URL of the creator cut off mid-scrape and left partly stored, re-scraped in full first next time; absent when none was), `blocked` (with `reason` `blocked`, the creators in a row that tripped it). `finished + remaining` is always `queued` |

**A marketplace run that stops early** writes no `skipped` line per creator not reached: there could be tens of thousands. The summary's `marketplace.stopped` counts them once, so `targets` is the number of target lines written, not `queued`. After an interrupt the summary error is `interrupted` and the exit code 3, as for any run. The block breaker stops the run after 3 creators in a row ended incomplete (failed, or partial after saving some scenes) with HTTP 403 or 429 on every lost page; a creator whose previous recorded run already ended failed or partial neither counts nor resets the count; its summary has `ok` false, exit code 1 and error `{"code":"transport","reason":"blocked"}`, and those creators are not stamped as scraped, so the next run retries them. With `--progress` either stop also writes a `warning` line with code `marketplace_stopped`.

```json
{"formatVersion":1,"command":"scrape","type":"summary","ok":false,"result":{"targets":3,"saved":0,"failed":3,"refused":0,"skipped":0,"interrupted":false,"marketplace":{"url":"https://yourvids.com","siteId":"yourvids","creatorsFound":5,"upToDate":0,"due":5,"queued":5,"suggestedDelayMs":2000,"delayMs":2000,"database":"/data/fss.db","stopped":{"reason":"blocked","finished":3,"remaining":2,"blocked":3}}},"error":{"code":"transport","message":"stopped after 3 creators in a row were refused with HTTP 403 or 429; run the same command again later to continue","reason":"blocked"}}
```

When nothing is due the summary is `ok` with `targets` 0 and the `marketplace` object. A creator list that cannot be read completely, or lists no creators, fails the run before any target (`targets` 0, exit 1, no `marketplace` object). The text-mode warning also reaches stderr, and with `--progress` a `warning` line with code `marketplace` (and `output_ignored` when `-o/--output` was given).

**Stopping a run without a signal.** A program running `fss scrape` can pass `--cancel-on-stdin-eof` and then close fss's stdin, or write the line `stop`, to stop it the way SIGINT does: the running target's line has `status: interrupted` with what it saved, later targets are `skipped` (on a whole-marketplace run they are counted in `marketplace.stopped` instead), the summary has `interrupted: true` and error code `interrupted`, and the exit code is 3. stderr says which it was (`run stopped: stdin closed`). This is the only way to stop fss cleanly from a parent on Windows. Keep stdin open for the whole run: an immediate end of input, as from `< /dev/null`, stops the run at once. The flag works with or without `--format json` and `--progress`; see [usage.md](usage.md#fss-scrape-studio-url).

### Live progress: `--progress`

`fss scrape --format json --progress` adds more line types to the same stream, for a caller that draws a progress bar. They are opt-in because a reader written for the stream above was promised target lines and a summary only; without `--progress` the stream is unchanged, byte for byte.

**Telling lines apart.** Every scrape line, old and new, carries `type`, and that is the one field to branch on: `start`, `total`, `progress`, `warning`, `target` or `summary`. Ignore a `type` you do not know. The new lines use the same envelope; their `ok` is always `true` and `error` always `null`, so `ok` means "exit 0" only on the summary line.

`start`: a target begins. `index` is 1-based, `count` is the number of targets in the run. `siteId` is absent when no scraper matched (that target then fails), `creator` as on the target line.

```json
{"formatVersion":1,"command":"scrape","type":"start","ok":true,"result":{"url":"https://example.com/studio/42","siteId":"example","mode":"full","index":1,"count":3},"error":null}
```

`total`: the scraper reported how many scenes it expects. Written again only if the number changes; many scrapers never report one.

```json
{"formatVersion":1,"command":"scrape","type":"total","ok":true,"result":{"url":"https://example.com/studio/42","total":412},"error":null}
```

`progress`: scenes collected so far for the current target, at most about one line a second. `total` repeats the last reported total when there is one. The last progress line of a target has `final: true` and is written even when nothing was collected, so a bar can always be completed.

```json
{"formatVersion":1,"command":"scrape","type":"progress","ok":true,"result":{"url":"https://example.com/studio/42","scenes":180,"total":412},"error":null}
```

`warning`: what text mode prints as `warning:`, `note:`, `[warn]` or `[notice]`, folded onto one line. `level` is `warn` or `notice`. `code` says what it is about and is the field to branch on; `message` is for people. `url` is the target it belongs to, absent for a warning about the run as a whole.

```json
{"formatVersion":1,"command":"scrape","type":"warning","ok":true,"result":{"url":"https://example.com/studio/42","level":"warn","code":"fetch_error","message":"parse: https://example.com/v/7: video block missing"},"error":null}
```

| `code` | `level` | Meaning |
| --- | --- | --- |
| `fetch_error` | warn | A page failed during the traversal; one line per failure |
| `incomplete_traversal` | warn | Fetch errors cost scenes, so `--full`/`--refresh` will not drop or soft-delete |
| `zero_scenes`, `coverage_collapse`, `all_new`, `field_churn` | warn | A save guard fired; same names as `refusalReason` |
| `multi_site` | notice | Stored scenes span several sites; stored scenes are matched by site and ID, not by ID alone |
| `interrupted_repair` | notice | The studio's last scrape was cut off, so this incremental run walks its whole listing (the target line's `repair`) |
| `in_flight_mark` | warn | The studio's in-flight mark could not be read, written or cleared; the scrape carries on |
| `detail_retry` | notice | An incremental run is fetching again scenes stored without their detail page (within 30 days of `firstSeenAt`) |
| `url_fallthrough` | warn | The URL has a path the scraper does not recognise; it scraped the whole catalogue |
| `creators_unreadable` | warn | The creator files could not be read, so storefront branding is not folded out of performer credits for this run. Not tied to a target |
| `pacing` | notice | `--delay` spaces the whole run, not each worker (once per process) |
| `export_refused`, `studio_record`, `run_history`, `name_ignored` | warn | A side effect of the save did not happen; the scrape itself still counts |
| `marketplace` | warn | A whole-marketplace run is starting: the warning text mode prints before its question. Not tied to a target |
| `output_ignored` | warn | `-o/--output` was given to a whole-marketplace run, which writes only to the database |
| `marketplace_stopped` | warn | A whole-marketplace run stopped before its queue was done (interrupt or block breaker): how far it got, and how to continue. Not tied to a target |

New codes can appear. A scraper's own warning that its configured delay is below the site's recommended minimum, the warning for a creator whose stores are all disabled, and the warning for an unknown scraper ID in config are printed before or outside a run's reporting and reach stderr only.

**Ordering.** For each target: `start` first, then its `total`, `progress` and `warning` lines in the order they happened, then exactly one `progress` with `final: true`, then the `target` line straight after it. Targets do not overlap. Targets skipped after an interrupt get a `target` line but no `start` and no `progress` (on a whole-marketplace run they get no line at all). The `summary` is always the last line. A run that fails before its first target writes only the summary.

**Dropping.** fss never waits on a slow reader for a `progress` line: the stream has a short bounded queue, and a non-final `progress` line that finds it full is dropped (the next one carries the up-to-date count). Every other line, the final `progress` included, waits for room, so `start`, `total`, `warning`, `target` and `summary` lines are never dropped; a reader that stops reading stalls the scrape the way a full pipe always has. Read stdout continuously.

**A reader that goes away.** With `--progress` fss ignores SIGPIPE (on Unix) instead of dying of it. If a write to stdout fails because the reader exited (a closed pipe), the run is stopped the way SIGINT stops it: the running target is saved as far as it got, its run is recorded, no further lines are written, and the exit code is 3. Any other write error (a full disk, say) also stops the run but is reported as an error, with exit code 1, since the output was lost rather than abandoned. Without `--progress` stdout is first written after the save, as before.

**stderr is unchanged.** Every warning is still written to stderr as well, in the same words as without `--progress`. stderr is a log for people; take warnings from the stream, where each appears once, and do not parse stderr.

## Golden files are not wire format

`cmd/testdata/golden/` holds one text and one JSON file per command, and
`cmd/golden_test.go` fails when a refactor changes any of them. They are for
reviewing a change, not for copying into a parser. Values that differ between
runs are replaced with placeholders: `<TS>` for a timestamp, `<DIRA>`, `<DIRB>`
for a temporary directory, `<HOST>` for the loopback test server, and
`elapsedSeconds` is always `0`. Some files (`doctor`, `list_scrapers`,
`version`) are also pretty-printed so a diff reads well. Real output is compact,
one line per envelope, and carries real values.
