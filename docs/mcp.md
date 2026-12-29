# MCP server

`fss mcp` runs a [Model Context Protocol](https://modelcontextprotocol.io) server
over stdio. It is for AI clients that cannot run a shell. Clients that can run
a shell should use the skill in [llm/](../llm/README.md) instead.

- stdout carries only the protocol. Logs and diagnostics go to stderr.
- Configuration is read once, when the server starts, as for the other commands.
  Restart the client after changing the config file.

## Setup

Claude Code:

```bash
claude mcp add fss -- fss mcp
```

Claude desktop, in `claude_desktop_config.json`:

```json
{"mcpServers": {"fss": {"command": "fss", "args": ["mcp"]}}}
```

If `fss` is not on the app's `PATH`, use the full path to the binary in `command`.

Cursor, in `.cursor/mcp.json` (one project) or `~/.cursor/mcp.json` (all projects):

```json
{"mcpServers": {"fss": {"command": "fss", "args": ["mcp"]}}}
```

OpenAI Codex, in `~/.codex/config.toml`:

```toml
[mcp_servers.fss]
command = "fss"
args = ["mcp"]
```

### Reading scenes from the database

A setup that keeps its scenes only in SQLite (`db:` set, no JSON studio files)
sees nothing from `find_scenes`, `compare_creator`, `stash_import_preview` and `cove_import_preview`,
because they read the JSON files in `out_dir`. Register the server with `--db`
to point them at the database instead:

```bash
claude mcp add fss -- fss mcp --db
```

```json
{"mcpServers": {"fss": {"command": "fss", "args": ["mcp", "--db"]}}}
```

```toml
[mcp_servers.fss]
command = "fss"
args = ["mcp", "--db"]
```

`--db` means what it means on the other commands: with no value, the database
named by `db:` in the config (or the default location); `--db /path/to/fss.db`
names that file; without the flag the tools read JSON, as before. The file must
already exist, or the server refuses to start; it never creates one. A
configured `db:` on its own changes nothing, and the client cannot choose a
source: the operator decides once, when registering the server.

Without `--db` and with a relative `out_dir`, `source.path` in the results is the
absolute directory that was read, not the directory the client happened to launch
the server from.

ChatGPT desktop and Grok: support for local (stdio) MCP servers varies by client
and by version. Check the client's own documentation.

## Tools

| Tool | What it does | Read-only | Network (`openWorld`) |
|---|---|---|---|
| `check_url` | Says whether a scraper handles a studio or store URL, and which one. Makes no request | yes | no |
| `detect_platform` | Fetches one page and names the platform behind a URL that no scraper handles | no | yes |
| `list_scrapers` | Lists scrapers matching a URL, domain or ID fragment. `match` is required | yes | no |
| `list_studios` | Searches and pages through the studios in the configured SQLite database, with their last scrape time. Needs `db:` in the config | yes | no |
| `list_creators` | Lists the creators in `creators.d` with their stores | yes | no |
| `find_scenes` | Filters and pages through scenes already stored locally. Never scrapes | yes | no |
| `compare_creator` | Compares one creator's prices and titles across their storefronts | yes | no |
| `doctor` | Runs the self-checks, each `ok`, `warn` or `fail`. Repairs nothing | yes | yes |
| `version` | Reports the installed version and whether a newer release exists. Never installs | yes | yes |
| `stash_unmatched` | Lists the Stash scenes that have no StashDB metadata. Only reads from Stash | yes | yes |
| `cove_unmatched` | Lists the Cove videos that have no link to a metadata server. Only reads from Cove | yes | yes |
| `stash_import_preview` | Dry run of a Stash import. Reads from Stash and writes nothing | yes | yes |
| `cove_import_preview` | Dry run of a Cove import. Reads from Cove and writes nothing | yes | yes |
| `catalog_gaps` | Compares what a studio, performer or creator published with the library: owned, missing, gone, uncertain and local only. Only reads | yes | yes |
| `catalog_date_check` | Lists library videos dated later than a store dates the same work, or not dated. Only reads | yes | yes |
| `find_stores` | Lists the store pages the library knows for performers with many videos without metadata. Fetches none of them | yes | yes |
| `identify_preview` | Dry run of `fss identify` over a library named in `mcp.identify_dirs`. Writes nothing. Offered only when a library is configured | yes | no; yes when it takes [torrents](#torrents) |
| `scrape` | Scrapes URLs or creators and saves new and changed scenes, if asked [in the background](#background-scrapes) | no | yes |
| `job_status` | Shows how background jobs are going. Offered only with `scrape` | yes | no |
| `stop_job` | Stops a background job; what it collected is saved. Offered only with `scrape` | no | no |
| `test_scraper` | Runs a scraper for a few scenes and reports which fields came back filled. Saves nothing | no | yes |

`scrape` takes `urls`, `creators`, `workers` (0 to 16; higher values are
reduced to 16), `content_language` and `site_languages`, which match the flags of
`fss scrape`, and `background` (see [Background scrapes](#background-scrapes)).
The other tools take the same filters as their commands, for
example `find_scenes` takes `title`, `tags`, `site`, `since`, `until`, `sort`
and `limit`. `compare_creator` lists a default number of titles per section
unless `top` says otherwise, up to a cap; both are in its input schema. The input schema of each tool is listed to the client when
it connects.

`list_studios` takes `filter`, `sort` (`added`, `name` or `scraped`) and `asc`,
`list_creators` takes `name`, and `stash_unmatched` and `cove_unmatched` take
`performer`, `studio` and `filter` (part of the file path).

`catalog_gaps`, `catalog_date_check` and `find_stores` are the commands of
[`fss catalog`](catalog.md). All take `in` (`stash` or `cove`; it may be left out when the
config file sets only one). `catalog_gaps` and `catalog_date_check` take `from_studio`,
`from_performer`, `from_creator` and `whole_library`; the first needs one of the three
names. `catalog_gaps` also takes `bucket` and `not_linked`, `catalog_date_check` takes `status` and
`one_day`, and `find_stores` takes `performer` and `min_videos`. A gap list is only as good as
what was scraped: read `stores` and `notices` before acting on it.

`identify_preview` takes `library` (a name from `mcp.identify_dirs`; it may be
left out when exactly one is configured), the arguments of
[Pages](#pages), `top`, and the scene filters of `find_scenes`
(`from_studio`, `from_performer`, `from_creator`, `include_deleted`). Scenes
come from the same source as the other scene tools.

`test_scraper` is `fss check --canary` (see [usage.md](usage.md#canary-fss-check---canary-url--n-20)).
It takes `url` and `scenes`, 1 to 50 (default 20). Use it when a scrape failed or returned odd
data, to see whether the site changed.

### Torrents

The three previews can describe videos from `.torrent` files, as `--torrents` does on the
command line. What is taken from a torrent and how a video is matched is described in
[identify.md](identify.md#torrents) and, for the server imports, in
[stash.md](stash.md#importing-from-torrents). No tracker is contacted.

The arguments exist only when they can do something: when `mcp.torrent_dirs` has an entry
([below](#offering-torrents)) or the server was started with `--db`. Without either, the tools do
not have them.

| Argument | Tools | On the command line | Meaning |
|---|---|---|---|
| `torrents` | all three | `--torrents` | Names of the folders to read, from `mcp.torrent_dirs`. The tool description lists them |
| `with_stored_scenes` | all three | `--torrents` with `--dir` or `--db` | Use the stored scenes as well. Default `false` |
| `db_torrents` | the imports | `--db --db-torrents` | Use the torrent data that `fss import --torrents` keeps in the database |
| `torrent_new_tags` | the imports | `--torrent-new-tags` | Create the torrent tags the server does not have. Otherwise they are left out and listed in `droppedTags` |
| `performers_from` | `identify_preview` only | `--performers-from` | `stash` or `cove`: also recognise the performers of that server |

**Torrents alone, or with stored scenes.** `torrents` on its own uses nothing but the torrents, as
the same words do on the command line. That answers "what would my torrents add?", works for someone
who never scraped anything, and is the preview of the command that a user would run next. With
`with_stored_scenes`, the scenes in the server's usual source are read too: their values are
preferred and the torrents fill the gaps. Scenes that have no torrent are then listed with the
stored scene that fits. The results say which field came from where (`fromStored`, `fromTorrent`).

**On a server, a run with torrents only fills empty fields**, also with stored scenes. For what a
usual import would change, leave the torrent arguments out.

**Torrent data in the database** always goes with the stored scenes there, so `db_torrents` needs no
`with_stored_scenes`. `identify_preview` has no `db_torrents`: like `fss identify --db`, it
uses the data by itself on a server started with `--db`, except in a call that uses `torrents` alone.

These combinations are `invalid_args` errors, before Stash or Cove is asked:

- a name that is not in `mcp.torrent_dirs`, or a folder that is missing. The message names the
  folder and its config key
- `from_studio`, `from_performer`, `from_creator` or `include_deleted` with `torrents` but without
  `with_stored_scenes` or `db_torrents`: they choose among stored scenes
- `db_torrents` on a server started without `--db`
- `torrent_new_tags` without `torrents` or `db_torrents`
- `performers_from` without torrent data

A database without torrent data is an `invalid_args` error too for `db_torrents` and
`performers_from`.

`performers_from` is the only part of `identify_preview` that reaches a server, so the tool is
annotated `openWorld` when it has the torrent arguments, and not otherwise.

### Pages

The tools that list things return one page at a time, so that an answer stays
small: `find_scenes`, `list_studios`, `list_creators`, `stash_unmatched`,
`cove_unmatched`, `catalog_gaps`, `catalog_date_check`, `find_stores`,
`stash_import_preview`, `cove_import_preview` and `identify_preview`. `job_status`
does the same with the finished targets of a job, or with the jobs. They take:

- `limit`: the page size, 1 to 500. Without it, or with 0, it is 50.
- `offset`: how many entries to skip. For the next page, add `count` to it.

The result says where the page is: `total` (all entries that match), `offset`,
`limit`, `count` (the entries on this page) and `hasMore`. An `offset` past the end
gives an empty page. Any other `limit` or a negative `offset` is an `invalid_args`
error. The order is the same on every call, so pages do not overlap as long as
nothing changes between two calls.

The three `fss catalog` tools read the library again for every page, and their `counts` cover
everything. Their `stores` list stops at 100, with its full length in `truncated`.

The three previews have more to them:

- `status` lists only the entries with these statuses. For the two imports these are
  `wouldUpdate` and `ambiguous`; scenes that are skipped or up to date are counted in
  `stats` but not listed. With [torrents](#torrents) they can also be `upToDate`, `skipped` and
  `unverified`, and only scenes that no torrent has a file for are left out. For `identify_preview` they are `matched`, `unmatched`,
  `ambiguous` and `skipped`. An unknown status is an `invalid_args` error that names
  the valid ones. `total` counts the entries with these statuses.
- `stats`, and `found` in `identify_preview`, always count everything, whatever the page.
- The other lists stop at 100 entries: `wouldCreate.performers`, `wouldCreate.tags`,
  `wouldCreate.studios`, `failures`, `droppedTags`, `droppedStudios` and
  `torrentProblems`. `truncated` then gives the full length of each list that was
  cut, for example `{"wouldCreate.tags": 812}`. Without `truncated`, every list is
  complete. The command prints them in full.
- Every call does the whole preview again. For a large library, ask for bigger pages,
  or narrow the call down: the imports with `filter`, `identify_preview` with a
  smaller library.
- `top` is not the page size of the import previews. It limits how many scenes on the
  server are examined, and so also what `stats` counts.
- `top` in `identify_preview` is the older name of `limit`, and more than 500 means
  500. Giving both is an error. A call without `limit`, `offset` and `status` also
  gets `omitted`, the number of files that were left out.

### What the client cannot choose

No tool accepts a directory, a database path, a Stash or Cove URL, or a Stash API key or Cove API token.
The operator's configuration decides all of them:

- `identify_preview` takes the name of a library, never a path. The names and
  directories come from `mcp.identify_dirs` (see below); without an entry the
  tool is not registered. It runs `fss identify` as a dry run only: no `.nfo`
  file, report or poster is written, and nothing is downloaded. Its result
  carries the absolute path of the configured directory, the names and paths
  of the video files under it and the scene each one matched, so the client
  learns where that directory is and what is in it. A directory that is missing (an unmounted share, say)
  returns an `invalid_args` error naming the library and the path.
- `torrents` takes names of folders, never a path. The names and directories come from
  `mcp.torrent_dirs`. The absolute path of a folder can appear in the results: in `source.path`
  of `identify_preview`, in `torrentProblems` and in the error about a missing folder.
  Tracker addresses, passkeys, comments, web seeds and infohashes never do, also when a torrent
  is damaged (see [identify.md](identify.md#privacy)).
- With torrents, the two import previews may read a video on the machine that runs the server, to
  compare a checksum. That happens only if Stash or Cove reports a local path and a file of the
  same size is there.

- `find_scenes`, `compare_creator`, `stash_import_preview`, `cove_import_preview`,
  `catalog_gaps`, `catalog_date_check` and `find_stores` read the JSON
  files in `out_dir`, as the CLI does without `--db`, or the database when the
  operator started the server with `fss mcp --db`. A configured `db:` only
  says where `scrape` writes. `list_studios` reads the configured database and
  needs `db:` in the config.
- `list_creators` reads the directory set by `creators_dir` in the config, or the
  default one. Its result carries the absolute path of that directory and of each
  creator's file. The last scrape times come from the configured database; without
  one they are left out.
- `stash_unmatched` and `stash_import_preview` talk only to the Stash in the
  config, with the API key from `FSS_STASH_API_KEY` or the config. A client cannot
  point them elsewhere. `cove_unmatched` and `cove_import_preview` do the same with
  the Cove in the config and `FSS_COVE_API_TOKEN`. The three `fss catalog` tools talk to one of these
  two, which `in` names.
- `scrape` writes to the configured output directory and database. It refuses to
  run when no database is configured and `out_dir` is relative or unset, because
  it would write wherever the client started the server. Set `out_dir` to an
  absolute path.
- The read tools never create files. If the configured database does not exist
  yet, `list_studios` returns an `invalid_args` error naming the path,
  `list_creators` leaves out the scrape times, and `fss mcp --db` refuses to start.
  Scrape first, with the database configured.

### Choosing which tools are offered

Every tool is registered by default, except `identify_preview`, which needs a
library (below). To leave some out, list them under `mcp:` in
the config:

```yaml
mcp:
  disabled_tools: [scrape, detect_platform]
```

Leaving out `scrape` also leaves out `job_status` and `stop_job`. With only
`job_status` left out, `scrape` refuses `background`, because nothing could show
the result.

A name that is not a tool makes `fss mcp` refuse to start, so a typo cannot leave
a tool on that you meant to switch off.

### Offering `identify_preview`

`identify_preview` exists only when you name at least one video library under
`mcp:`. Each name maps to an absolute directory:

```yaml
mcp:
  identify_dirs:
    movies: /srv/media/movies
    clips: /srv/media/clips
```

A name is 1 to 32 characters of lower-case letters, digits, `_` and `-`, starting
with a letter or digit. A relative path or a bad name makes `fss mcp` refuse to
start with a `config` error naming the key, so the scanned directory never
depends on where the client launched the server. A directory that does not exist
yet is not a start-up error. Symbolic links to directories inside a library are
not followed, so a scan stays under the configured directory. List the tool in
`disabled_tools` to switch it off while keeping the libraries configured.

### Offering torrents

Name the folders that hold `.torrent` files under `mcp:`, by the same rules as `identify_dirs`:

```yaml
mcp:
  torrent_dirs:
    films: /srv/torrents/films
    clips: /srv/torrents/clips
```

A folder is searched recursively. Symbolic links to directories inside it are not followed; a link to
a `.torrent` file is. A folder that does not exist yet is not a start-up error, only an error
of the call that names it.

### Text from third-party sites

Tool results carry text scraped from third-party sites: titles, descriptions,
performer names, tags and error messages from remote servers. Treat it as
untrusted input. A hostile site can put instructions in a title, and a client that
acts on tool output without asking can be steered by it. The text in a torrent is such text
too. Keep `scrape`, `test_scraper` and `detect_platform` behind approval prompts, or disable them as above, when the
client auto-approves tools.

### Network access of `detect_platform`

`detect_platform` fetches whatever URL it is given, including addresses on your
local network, such as `localhost`, `192.168.x.x` and internal hostnames. It
sends one GET request and reads the page. If you do not want a client to be able
to probe your network, disable it with `mcp.disabled_tools` or approve each call
by hand. It is not annotated read-only, so clients that prompt for tools that are
not read-only will ask first.

`test_scraper` is not annotated read-only for the same reason: it sends requests to a URL the
client chose. It only fetches URLs that a scraper handles, with the delay, cookies and language
that the config sets for the site.

### What it will not do

- No `--apply`, `--poster`, `--full`, `--refresh`, `--force`, `--prune` or `--update`. No tool
  deletes data, overwrites a stored studio or writes to Stash or Cove.
- `scrape` is incremental only. It adds new scenes and updates existing ones.
  Use the CLI for a full or refresh scrape.
- `scrape` refuses a marketplace's main page (such as `https://yourvids.com`),
  which on the CLI scrapes every creator on the site after a warning and a
  yes. The tool has no way to say yes: it fails with `unsupported_url`, reason
  `marketplace_root`, before any request, and the message points at
  `fss scrape <url>` in a terminal. Creator pages on the same site are scraped
  as usual. `test_scraper` refuses a main page in the same way. `check_url` and `detect_platform` treat the main page as they
  always have: no scraper handles it.
- It runs one scrape at a time per server, in the background or not. A second
  `scrape` waits for the first. Cancelling the waiting call is fine; it returns an `interrupted` error
  and starts nothing. `test_scraper` also runs once at a time, independent of `scrape`.
- `test_scraper` opens no store: no file is written and no run is recorded.

## Results

Each tool returns the `result` object that the matching command prints with
`--format json`, without the envelope and with the additions below. See [json-output.md](json-output.md):

| Tool | Shape |
|---|---|
| `check_url` | [check](json-output.md#check) |
| `detect_platform` | [detect](json-output.md#detect) |
| `list_scrapers` | [list-scrapers](json-output.md#list-scrapers) |
| `list_studios` | [list-studios](json-output.md#list-studios), always with the paging fields |
| `list_creators` | [creators](json-output.md#creators), always with the paging fields |
| `find_scenes` | [scenes](json-output.md#scenes) |
| `compare_creator` | [compare](json-output.md#compare) |
| `doctor` | [doctor](json-output.md#doctor) |
| `version` | [version](json-output.md#version) |
| `stash_unmatched` | [stash unmatched](json-output.md#stash-unmatched) |
| `cove_unmatched` | [cove unmatched](json-output.md#cove-unmatched) |
| `catalog_gaps` | [catalog gaps](json-output.md#catalog-gaps), plus `truncated` |
| `catalog_date_check` | [catalog dates](json-output.md#catalog-dates), plus `truncated` |
| `find_stores` | [catalog stores](json-output.md#catalog-stores) |
| `stash_import_preview` | [stash import](json-output.md#stash-import), one [page](#pages) of `scenes`, plus the paging fields and `truncated` |
| `cove_import_preview` | [cove import](json-output.md#cove-import), one [page](#pages) of `scenes`, plus the paging fields and `truncated` |
| `identify_preview` | [identify](json-output.md#identify), one [page](#pages) of `files`, plus the paging fields, `truncated`, `library` (the name used) and `omitted` |
| `test_scraper` | [check](json-output.md#check) with `canary` |
| `scrape` | `summary` and `targets`, the same fields as the [scrape](json-output.md#scrape) summary and target lines. With `background`, only `job` (see [Background scrapes](#background-scrapes)) |
| `job_status` | with `id`, `job` and the paging fields of its finished targets; without, `jobs` and the paging fields of that list |
| `stop_job` | `job` |

### Errors

A failed call, including a crash inside a tool (code `error`, with the tool's
name in the message), returns a tool error (`isError`). Its text is a JSON object with
`code`, `message` and, when the failure has them, `reason` and `httpStatus`.
Branch on `code`. The codes are listed in the
[error code table](json-output.md#error-codes).

A `scrape` that fails after at least one target has finished also carries the
results so far. Its error text adds `summary` and `targets` to the object. This
is the usual case for an `interrupted` error. The partial results were saved,
and the text says which targets finished.

A `test_scraper` that got no scene, or was cancelled, fails the same way: its error text adds
`canary`, the counts up to then. The `code` says what to think of it: `parse` means the pages
arrived but could not be read, so the site probably changed; `transport` means they did not arrive.

## Background scrapes

Many AI apps give up on a call after a minute or a few, and that cancels the
scrape. A first scrape can take an hour. With `background: true`, `scrape` answers
at once with a job, and the scrape goes on by itself:

```json
{"job":{"id":"k3f7qa-1","kind":"scrape","state":"running","createdAt":"2026-01-02T10:00:00Z","startedAt":"2026-01-02T10:00:00Z","elapsedSeconds":0,"scrape":{"urls":["https://example.com/studio/42"],"targetsTotal":1,"targetsDone":0,"scenesSaved":0}}}
```

What can be checked without a request is checked first, and fails the call instead
of making a job: nothing to scrape, an unsupported URL, a marketplace's main page,
an unknown creator, a bad language, or nowhere to save. This is stricter than an
ordinary call in one way: one unsupported URL among good ones fails the whole call.
A creator's stores are different: a store that no scraper handles is reported as a
failed target, and the other stores are scraped.

**Following a job.** `job_status` takes:

- `id`: the job. Its answer has one [page](#pages) of the finished targets. Without
  `id`, it lists all jobs of this server, newest first and without their targets.
- `wait_seconds`: with `id`, the answer comes when the job has ended, or after this
  many seconds. More than 25 means 25, which is under the limit of common apps.
- `limit` and `offset`.

| `state` | Meaning |
|---|---|
| `waiting` | Another scrape is running, in a job or in an ordinary call |
| `running` | It is scraping |
| `stopping` | It was told to stop and is saving what it has |
| `done` | Every target was saved, though some may be `partial` |
| `failed` | At least one target failed or was refused, or the job could not run. `error` has `code`, `message` and, when there is one, `reason`. The other targets were saved: see `summary` |
| `stopped` | It was stopped before the end |

The last three are final. `scrape` in a job holds:

| Field | Meaning |
|---|---|
| `urls`, `creators` | The first 5 of each that the call named |
| `targetsTotal`, `targetsDone` | Studios to scrape, and studios finished so far. After a stop the skipped ones count as finished |
| `scenesSaved` | Scenes stored for the finished studios. It counts the scenes that were there before too, as in each target |
| `currentTarget` | The studio being scraped: `url`, `scenesFetched` (updated about once a second, not saved yet) and `scenesTotal` when the site gives a number |
| `summary` | The same as in an ordinary call. Present once the scrape has returned; absent when the job never started or crashed |
| `targets` | One page of the finished studios, with the same fields as in an ordinary call. Only in `job_status` with an `id` |

**Stopping a job.** `stop_job` does what cancelling an ordinary call does: the
studio that is running is saved as far as it got, and the rest are reported as
`skipped`. It answers at once, usually with the state `stopping`. A job that is still
waiting ends without starting, and has no targets. Stopping a job that has ended
changes nothing.

**One at a time.** Jobs and ordinary `scrape` calls wait in the same line and run in
the order they were asked for. At most 5 jobs can wait; the next one is refused with
code `refused` and reason `too_many_jobs`.

**Closing the app stops the jobs.** Jobs live in the server's memory. When the app
closes the connection or the server gets a signal, the running scrape is stopped and
saved as by `stop_job`, waiting jobs never start, and the server exits. It waits at
most 30 seconds for this. Some apps kill the server sooner, and a scrape killed that
way may save nothing of the studio it was on. Either way, scraping the same URL again
is enough to get the rest: see [interrupted scrapes](usage.md#interrupted-scrapes).

The last 20 finished jobs are kept. An `id` that is older, or from an earlier server,
is an `invalid_args` error.

## Progress

When the client sends a progress token with the `scrape` call, the server sends
one progress notification per finished site. A background scrape sends none; use
`job_status`. The message has the form
`<url> <status> (<n> scenes saved)`. `total` is the number of URLs, and is left
out when creators are scraped because the number of storefronts is not known up
front. Without a token there are no notifications, and none are sent once the
call is cancelled or after a notification fails to send. The final result still
lists every target. `test_scraper` sends one per scene, with the number of scenes asked for as
`total`. `catalog_gaps`, `catalog_date_check` and `find_stores` send one per page read from the
library; as they can read several lists, `total` can grow on the way.

Cancelling a `scrape` call stops the site that is running. Its partial results
are saved. The remaining sites are not started, and each one is reported with
status `skipped`. Cancelling a `test_scraper` call stops the scraper.
