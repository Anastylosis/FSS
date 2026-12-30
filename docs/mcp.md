# MCP server

`fss mcp` runs a [Model Context Protocol](https://modelcontextprotocol.io) server
over stdio. It is for AI clients that cannot run a shell. Clients that can run
a shell should use the skill in [llm/](../llm/README.md) instead.

- stdout carries only the protocol. Logs and diagnostics go to stderr.
- Configuration is read once, when the server starts, as for the other commands.
  Restart the client after changing the config file.

## Quick start

You need fss [installed](install.md) and an app that can start local MCP servers. These steps use the
database. fss also works [without one](storage.md), but then leave out `db:` and `--db` everywhere below.

**1. Write the config.** `fss config init` creates it and `fss config path` shows where it is. Change these
settings in it, with your own folders. Leave out `stash` or `cove` if you do not have it:

```yaml
out_dir: "/srv/fss/export"      # an absolute path
db: "default"
stash:
  url: "http://localhost:9999"
  api_key: ""                   # when Stash asks for one
cove:
  url: "http://localhost:5073"
  api_token: ""
```

**2. Scrape one studio in a terminal.** This creates the database, which the server needs when it starts:

```bash
fss scrape <url>
fss doctor
```

Everything that `fss doctor` checks should be `ok` or `warn`.

**3. Connect your app.** For Claude Code:

```bash
claude mcp add fss -- fss mcp --db
```

[Setup](#setup) has the other apps. A cloud assistant sends what it reads to its provider: add `--hide-names`
if the [names in your library](#keeping-the-names-in-your-library-private) should not go there.

**4. Restart the app and try it.** Ask "Which fss version is installed, and which studios do I have?" The
assistant should call the tools `version` and `list_studios` and name the studio from step 2.

**5. Allow changes, if you want them.** So far the assistant can read, and scrape what is new. To let it
import into Stash and Cove and undo that, add this to the config and restart the app:

```yaml
mcp:
  allow: [apply]
```

Keep the app's approval prompts on for these tools, and start with one or two videos. What it can and
cannot do then is in [Letting the assistant change things](#letting-the-assistant-change-things).

### Things to ask

Ask in your own words. These need nothing but the steps above:

- "Is `<url>` supported? If it is, scrape it in the background and tell me when it is done."
- "What did my studios publish since last week?"
- "Which works of Jane Eyre are missing from my library?" Works that are in doubt are listed apart, and
  stores that were never scraped cannot count.
- "Where is each of Jane Eyre's clips cheapest?" This needs her stores [grouped as one creator](creators.md).
- "Which videos in Cove have no metadata, and what would an import from fss change?"
- "Which videos have a later date than the store gives?"

With `allow: [apply]`:

- "Preview the import for Cove and show me the first two in full. Do not apply anything yet." Then: "Apply only
  the first one."
- "Undo the last import into that video. Show me first what would change."

Without it, the assistant can only preview, and names the command that you can run yourself.

With more groups [allowed](#allowing-more):

- `forget`: "Show me what forgetting `<url>` would remove."
- `marketplace`: "How many creators are due on `<url>`, and how long would scraping them take?"

### If something does not work

- **The app says that the server failed to start.** Run the same command in a terminal, for example
  `fss mcp --db`. A mistake in the config, a relative folder where an absolute one is needed or a missing
  database is named there. If it starts and waits, it works; stop it with Ctrl+C.
- **The app does not find `fss`.** Apps often do not see your shell's `PATH`. Give the full path as the command:
  `command -v fss` prints it on Linux and macOS, `where.exe fss` on Windows.
- **It finds no scenes, but you have scraped some.** They are in the database and the server reads the JSON
  files. Add [`--db`](#reading-scenes-from-the-database).
- **A tool is missing.** Tools that change things need their [group](#allowing-more), `identify_preview` needs
  [a library](#offering-identify_preview), and `disabled_tools` and `hide_names` take tools away.
- **A video is "ambiguous".** Several scraped scenes fit it, and `candidateScenes` names them. One work in
  several stores is [normally merged](stash.md#matching-strategy). If it was not, ask for the import from one of
  these stores only; the links of the others are then not added.
- **You changed the config and nothing happened.** It is read when the server starts. Restart the app.
- **A scrape seems to hang.** The first one of a studio fetches everything. Ask for it
  [in the background](#background-scrapes), and leave the app open: closing it ends the scrape, and what
  was collected is saved.
- **"The database was last used by an older fss."** Run `fss list-studios --db` once in a terminal.
- **"No preview" or "expired".** A preview works once, for an hour, and until the app closes. Ask for a new one.
- **File names and titles are missing from the answers.** [`hide_names`](#hiding-the-names-in-your-library) is on.

`fss doctor` in a terminal, or the tool `doctor`, checks the config, the database, Stash, Cove and the network.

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

### Keeping the names in your library private

A cloud assistant sends everything it reads to its provider. If the names of your files, videos and
people should not go there, register the server with `--hide-names`:

```bash
claude mcp add fss -- fss mcp --hide-names
```

```json
{"mcpServers": {"fss": {"command": "fss", "args": ["mcp", "--hide-names"]}}}
```

`hide_names: true` under `mcp:` in the config does the same for every client. The flag can only switch
it on. What stays here and what does not is in
[Hiding the names in your library](#hiding-the-names-in-your-library).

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
| `scrape` | Scrapes URLs or creators and saves new and changed scenes, if asked [in the background](#background-scrapes). Removes stored scenes only when the config allows [full scrapes](#full-scrapes) | no | yes |
| `job_status` | Shows how background jobs are going. Offered only with a tool that starts them | yes | no |
| `stop_job` | Stops a background job; what it did is kept. Offered only with a tool that starts them | no | no |
| `test_scraper` | Runs a scraper for a few scenes and reports which fields came back filled. Saves nothing | no | yes |
| `marketplace_preview` | Lists the creators of a [whole marketplace](#whole-marketplaces) and says what scraping them would take. Saves nothing. Offered only with `mcp.allow: [marketplace]` | no | yes |
| `marketplace_scrape` | Scrapes the creators of a preview, as a background job. Offered only with `mcp.allow: [marketplace]` | no | yes |

These exist only when the operator [allows them](#letting-the-assistant-change-things):

| Tool | What it does | Read-only | Network (`openWorld`) |
|---|---|---|---|
| `stash_import_apply` | Makes the changes that a `stash_import_preview` listed | no, destructive | yes |
| `cove_import_apply` | Makes the changes that a `cove_import_preview` listed | no, destructive | yes |
| `identify_apply` | Writes the `.nfo` files that an `identify_preview` listed | no, destructive | yes |
| `stash_revert_preview` | Lists the Stash imports that can be undone, or shows what undoing some would do | yes | yes |
| `stash_revert` | Undoes what a `stash_revert_preview` listed | no, destructive | yes |
| `cove_revert_preview` | The same for Cove | yes | yes |
| `cove_revert` | Undoes what a `cove_revert_preview` listed | no, destructive | yes |
| `forget_preview` | Shows what forgetting studios would remove from the store | yes | no |
| `forget_studios` | Moves the studios that a `forget_preview` listed to the trash | no, destructive | no |
| `list_forgotten` | Lists the studios in the trash | yes | no |
| `restore_studio` | Brings studios back from the trash. Never replaces one that is there | no | no |

`scrape` takes `urls`, `creators`, `workers` (0 to 16; higher values are
reduced to 16), `content_language` and `site_languages`, which match the flags of
`fss scrape`, and `background` (see [Background scrapes](#background-scrapes)). It also takes
`mode` when the config allows [full scrapes](#full-scrapes).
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
what was scraped: read `stores` and `notices` before acting on it. When a page of `find_stores` has a
`scrapeUrl`, that is the address to pass to `scrape`. The reasons of an `uncertain` work are explained in
[catalog.md](catalog.md#how-works-are-matched).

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
`stash_import_preview`, `cove_import_preview`, `identify_preview` and
`marketplace_preview`. `job_status` does the same with the finished targets of a
job, or with the jobs. They take:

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
- Every call does the whole preview again, unless the server [keeps it](#letting-the-assistant-change-things)
  and the call has its `preview_id`. For a large library, ask for bigger pages,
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
  file, report or poster is written, and nothing is downloaded. Only `identify_apply`, which
  exists when the operator allows it, writes there. Its result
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
- The [tools that change things](#letting-the-assistant-change-things) work on the same Stash, Cove,
  libraries and store as the others. They take the id of a preview, never a server, path, database or
  tag name, and `restore_studio` only a trash folder of the store in use.
- The read tools never create files. If the configured database does not exist
  yet, `list_studios` returns an `invalid_args` error naming the path,
  `list_creators` leaves out the scrape times, and `fss mcp --db` refuses to start.
  Scrape first, with the database configured.
- They do not upgrade a database either. When one was last used by an older fss, the tools that read
  it, `doctor` included, answer with an error that names the command to run once in a terminal:
  `fss list-studios --db=<path>`. A `scrape` upgrades it as well.

### Choosing which tools are offered

Every tool is registered by default, except `identify_preview`, which needs a
library (below), and the tools that [change things](#letting-the-assistant-change-things). To leave some out, list them under `mcp:` in
the config:

```yaml
mcp:
  disabled_tools: [scrape, detect_platform]
```

Leaving out `scrape` also leaves out `job_status` and `stop_job`, unless the marketplace
tools or a tool that changes things need them. With only `job_status` left out, `background` is
refused, and `marketplace_scrape` is not offered, because nothing could show the result. It is not
offered without `marketplace_preview` either.

A name that is not a tool makes `fss mcp` refuse to start, so a typo cannot leave
a tool on that you meant to switch off.

### Allowing more

Out of the box, the server changes nothing but what an incremental `scrape` adds to the store. The
operator can switch on more, in groups:

```yaml
mcp:
  allow: [apply, forget, full_scrape, marketplace]   # any of these
```

| Group | What the assistant can then do |
|---|---|
| `apply` | Import into Stash and Cove, undo those imports, and write `.nfo` files: [Letting the assistant change things](#letting-the-assistant-change-things) |
| `forget` | Remove studios from the store and bring them back: the same section |
| `full_scrape` | Run [full and refresh scrapes](#full-scrapes), which can delete stored scenes or mark them as removed |
| `marketplace` | Scrape [whole marketplaces](#whole-marketplaces) |

Without a group, the server has no tool, argument or answer that mentions it. A name that is not a
group makes `fss mcp` refuse to start. Single tools can still be left out with `disabled_tools`; a
tool that acts on a preview is also left out when its preview is.

### Hiding the names in your library

```yaml
mcp:
  hide_names: true
```

With this setting, or with `fss mcp --hide-names`, results, errors and progress leave out what tells a
stranger what is in your library. The fields are absent, not masked. The server lets out only what
it has a rule for, so anything new is hidden until someone decides about it.

| | Hidden | Still there |
|---|---|---|
| Everywhere | Paths: `out_dir`, databases, libraries, torrent folders, the changelog, the report, the trash root, exported files | The names you gave the libraries and torrent folders in the config, which the assistant has to pass |
| `stash_unmatched`, `cove_unmatched` | File names, titles, performers | The ids, and how many there are |
| `stash_import_preview`, `cove_import_preview` | File names, what a scene was matched to, old and new values, tags, studios and performers, torrent names | Ids, statuses, counts, the reason, and the names of the fields that would change |
| Video files: `identify_preview` | File names, titles, sources, performers, torrent names | An `id` for every file, statuses, counts, the reason |
| `stash_revert_preview`, `cove_revert_preview` | File names, titles, the values that would be put back, the names of what was created | Ids, statuses, dates of the imports, the names of the fields |
| Gaps: `catalog_gaps` | Everything about your videos but their ids. For works that are owned, uncertain or only in the library, also the title and the listings | The published title, date and listings of `missing` and `gone` works, the counts, the stores |
| Dates: `catalog_date_check` | Titles, files, links, and the store pages that would name the work | The ids, the dates compared, how many days a video is late |
| Store pages: `find_stores` | The performers' names and the addresses of their pages | The performers' ids, how many videos lack metadata, the status of each page |
| Creators: `list_creators` | Your notes and the names of the files | Names, aliases and stores |
| Self-checks: `doctor` | Paths, addresses of your servers, notes about files | Each check with its status, and the detail when it names nothing |

What the stores publish is not hidden: `find_scenes`, `list_studios`, `compare_creator`, `scrape`, the
marketplace tools and the tools around forgetting work as before, without paths. They say what you
scraped, not what you own.

**No searching for names.** An answer to "how many file names contain this" would tell the names one
guess at a time. So these arguments are refused: `performer`, `studio` and `filter` of
`stash_unmatched` and `cove_unmatched`, `filter` of the import and undo previews, and `performer` of
`find_stores`.

**No importing.** `identify_apply`, `stash_import_apply`, `cove_import_apply`, `stash_revert` and
`cove_revert` are not offered, also when `mcp.allow` has `apply`. You could not agree to a preview that
does not show what it changes. `fss mcp` says so on stderr when it starts. The previews stay, and
you can run the import yourself on the command line. The groups `forget`, `full_scrape` and
`marketplace` work as usual.

**Errors.** A message that may hold a name is replaced by a general one. `code`, `reason` and
`httpStatus` stay. The full message is in the log of the server, on stderr. The log stays on your
machine, but do not paste it into the chat.

**What can still be concluded.** Hidden names are not anonymity:

- What you write in the chat, and what the assistant passes on for you, is known to its provider.
- `catalog_gaps` answers how much of a chosen catalogue you own. The works of that catalogue which it
  does not list as missing or gone are there, or may be. Leave the tool out with `disabled_tools` if
  that is too much. The previews can be narrowed down with `from_studio`, `from_performer` and
  `from_creator`, which choose among the scraped scenes, and their counts then say how many of those
  scenes fit a file.
- Ids are those of Stash and Cove, which mean nothing without access to your server. The `id` of
  `identify_preview` is a short checksum of the file's path in the library. The path cannot be read
  from it, but somebody who guesses the whole path exactly can check the guess.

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

### Letting the assistant change things

The groups `apply` and `forget` of [`mcp.allow`](#allowing-more) add tools that change and delete.
With [hidden names](#hiding-the-names-in-your-library), `apply` adds only the two undo previews.

```yaml
mcp:
  allow: [apply, forget]
```

| Group | What the assistant can then do | Tools it adds |
|---|---|---|
| `apply` | Import into Stash and Cove, undo those imports, and write `.nfo` files into the libraries of `identify_dirs` | `stash_import_apply`, `cove_import_apply`, `identify_apply`, `stash_revert_preview`, `stash_revert`, `cove_revert_preview`, `cove_revert` |
| `forget` | Remove studios from the store, and bring them back | `forget_preview`, `forget_studios`, `list_forgotten`, `restore_studio` |

**First a preview, then the act.** Every tool that changes existing data takes the `preview_id` of
a preview and does what that preview lists, or less:

1. The assistant calls a preview. It changes nothing, and its result has a `previewId`.
2. It shows you what would change and asks.
3. After your yes it passes the id to the tool that acts.

The tool that acts takes nothing else but `only`, to pick some of the listed entries by their ids,
and `background`. So no argument can add an entry, or point it at another server, folder or value.
What has changed since the preview is skipped and listed with the status `changed`. A preview works
once, for an hour, and only until the server ends. The server keeps the last 10. A call that is
refused, or that ends before anything was looked at, does not use it up. The hour counts until the
work begins: a job that waited in line for longer does nothing and ends with `invalid_args` and a
message that the preview expired.

The server cannot see whether you were asked. The descriptions tell the assistant to ask, but a
model can be mistaken or misled, for example by a title that reads like an instruction. So keep the
tools that act behind your client's approval prompts. They are annotated `destructive`, except
`restore_studio`, which only adds.

The ids for `only` are in the preview: `stashSceneId`, `coveVideoId`, `id` in `identify_preview`,
`sceneId` when undoing, and `url` in `forget_preview`.

**The preview shows all of it.** The entries shorten long texts, as on the command line. Beside them,
`full` lists for each entry of the page:

| Preview | In `full` |
|---|---|
| `stash_import_preview`, `cove_import_preview` | `details` with the whole description before and after, `cover` with its link and whether it `replaces` one (`yes`, `no` or `unknown`), and `creates` with the tags, performers and studio that are not on the server yet |
| Video files: `identify_preview` | `nfo` with what the file will say, `replacesNfo` if there is one that would be lost, and `poster` with its link and whether it `replaces` one. `replacesNfo` beside `full` counts the whole preview |
| `stash_revert_preview`, `cove_revert_preview` | `details` with the whole description now and after |

A text of more than 10,000 characters is cut, and says so. In every preview, characters that change what
you see without being seen, such as those that reverse the direction of text, are written out as
`[U+202E]`.

**More pages of a preview.** Call the preview again with `preview_id` and `limit`, `offset` or
`status`. That shows another part of the same preview without computing it again, so prefer it to
repeating the arguments. Any other argument beside `preview_id` is an `invalid_args` error.

**Importing.** The import previews also take the choices that shape an import. They do the same as
the flags:

| Argument | On the command line |
|---|---|
| `include_stashbox` (Stash), `include_remote` (Cove) | `--include-stashbox`, `--include-remote` |
| `cover` | `--cover` |
| `resolution_tags` | `--resolution-tags`; without it the config decides |
| `organized` | `--organized` |

`--cover-replace`, `--cover-allow-private`, `--tag` and the tag for linked scenes are not offered. A
cover link that leads to a private address is always refused. The changelog is kept in `out_dir`,
so these tools need an absolute one.

**Writing `.nfo` files.** `identify_preview` also takes `force` (replace `.nfo` files that exist) and
`poster` (download posters when it is applied). `identify_apply` writes `.nfo` files, posters and
`fss-report.txt`, and only in that library. It has no undo: an `.nfo` that `force` replaced is gone.

**Undoing an import.** `stash_revert_preview` and `cove_revert_preview` list the scenes with an import
that can be undone, the latest first; `filter` narrows the list. With `ids` (at most 500) they show
what undoing would do, as a preview that `stash_revert` or `cove_revert` takes. `all_imports` undoes
every import into a scene instead of the latest. For Cove, `delete_created` also deletes the tags,
performers and studios that the imports created and nothing uses. The preview lists each one, and
nothing else is deleted. The limits are those of the commands:

- fss 1.37 and older recorded only Stash imports into scenes that were linked to a metadata server.
  Other Stash imports they made cannot be undone.
- Covers are never put back.
- A scene whose files are no longer the imported ones is refused. `--force` is not offered.
- A title, date, description or studio that was changed since the import is left as it is, and listed
  under `notReverted`.

A scene that was edited since the preview, or imported into again, is skipped.

**Forgetting studios.** `forget_preview` takes `studios` (URLs) and `creators` (names). There is no
way to name all studios at once. `forget_studios` works like [`fss forget`](usage.md#fss-forget-studio-url-)
on the store that `scrape` writes to: each studio is first copied to the trash. Exported JSON and CSV
files are left alone, as on the command line without `--files`. A studio that was scraped since the
preview is kept. Unlike the command, it does not clear trash older than 30 days, because no preview
showed it; the next `fss forget --apply` does.

`list_forgotten` lists what is in the trash of this store. `restore_studio` takes `trash`, a folder from
that list, and optionally `studios`, the URLs to bring back. A studio that is in the store now is
skipped, never replaced, so there is no preview for it.

The list also has the copies that [full scrapes](#full-scrapes) made before they dropped scenes. Their
`origin` is `full_scrape`, that of a forgotten studio is `forget`.

**Results.** These tools wait in one line with `scrape` and run as [jobs](#background-scrapes). An
ordinary call answers when the job is over; with `background: true` it answers at once. Either way
the answer is `job`, with the result in `change`:

| Field | Meaning |
|---|---|
| `previewId` | The preview it works from |
| `total`, `done` | Scenes, files or studios to deal with, and how many have been, whatever came of it |
| `counts` | The entries by status |
| `entries` | One [page](#pages): `id`, `name`, `status`, and as they apply `reason`, `fields` (what was changed), `problems`, `scenes` and `importedAt` |
| `changelogPath`, `reportPath`, `trash`, `created` | The changelog of an import, the report of `identify_apply`, the trash folder, and what `delete_created` did |

An ordinary call has the first 50 entries. For the others, call `job_status` with the job's `id`.
Statuses are `updated`, `partial`, `failed`, `changed` and `alreadyApplied` for imports, `written`,
`failed`, `changed` and `alreadyApplied` for `identify_apply`, those of a
revert (`reverted`, `partial`, `failed`, `refused`, `nothingToRevert`, `alreadyReverted`, `notFound`)
and `changed` for undoing, and those of
[forget](json-output.md#forget) and `changed` for the store. An entry that is `changed` is no error.
A call where something failed, or that was stopped, is an error whose text also has `job`, so what was
done is never lost. A stop takes effect between two entries, or within an import between two requests;
what was done stays done.

### Text from third-party sites

Tool results carry text scraped from third-party sites: titles, descriptions,
performer names, tags and error messages from remote servers. Treat it as
untrusted input. A hostile site can put instructions in a title, and a client that
acts on tool output without asking can be steered by it. The text in a torrent is such text
too. Keep `scrape`, `marketplace_preview`, `marketplace_scrape`, `test_scraper` and `detect_platform`
behind approval prompts, or disable them as above, when the client auto-approves tools.
This matters most with the [tools that change things](#letting-the-assistant-change-things): never
auto-approve those.

A steered client still cannot start a marketplace run without a preview, start two from one preview,
or change the site, the delay or the database of a run. If `full_scrape` is on, it can ask for a
full scrape of any studio, as often as it likes. No argument switches a save guard off, but the
guards only look at one run: a scrape that still finds half of the scenes passes them, so a site that
lists fewer each time, or a client that scrapes again and again while it does, can shrink a store step
by step. Each full scrape that drops scenes first leaves a [copy of the studio](#full-scrapes) in the
trash. A refresh keeps every scene and only marks them.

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

- No `--prune`, `--update`, `--files` or `forget --all`, and no `--force` for a scrape or an undo.
- With [hidden names](#hiding-the-names-in-your-library), no import, undo or `.nfo` file, whatever
  `mcp.allow` says.
- Unless the config [allows it](#allowing-more), also no `--apply` or `--poster`, and no tool deletes
  data, marks scenes as removed or writes to Stash or Cove. `scrape` is then incremental only: it
  adds new scenes and updates existing ones.
- With `mcp.allow`, still no import, undo, forgetting or marketplace run without a preview of it, and
  no access to private addresses for covers and posters.
- `scrape` refuses a marketplace's main page (such as `https://yourvids.com`),
  which on the CLI scrapes every creator on the site after a warning and a
  yes. It fails with `unsupported_url`, reason `marketplace_root`, before any request. The
  message points at `fss scrape <url>` in a terminal, or at `marketplace_preview` when the
  config allows [whole marketplaces](#whole-marketplaces). Creator pages on the same site are scraped
  as usual. `test_scraper` refuses a main page in the same way. `check_url` and `detect_platform` treat the main page as they
  always have: no scraper handles it.
- It runs one scrape at a time per server, in the background or not. A marketplace preview counts
  as one. A second `scrape` waits for the first. Cancelling the waiting call is fine; it returns an `interrupted` error
  and starts nothing. `test_scraper` also runs once at a time, independent of `scrape`.
- It computes at most two previews at a time: the previews of imports, of `identify` and of undoing,
  `stash_unmatched`, `cove_unmatched`, `catalog_gaps`, `catalog_date_check` and `find_stores` each
  load the whole store. The others wait, and a cancelled wait returns an `interrupted` error. They do
  not wait for a scrape or another job, and another page of a kept preview does not wait at all.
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
| `marketplace_preview` | `preview`: [discover](json-output.md#discover) with one [page](#pages) of the due `creators`, the paging fields, `previewId` and `expiresAt`. With `background`, only `job` |
| `marketplace_scrape` | `job` (see [Whole marketplaces](#whole-marketplaces)) |
| `stash_import_apply` | `job` with `change`, and the paging fields of its entries: see [Results](#letting-the-assistant-change-things) |
| `cove_import_apply` | the same |
| `identify_apply` | the same |
| `stash_revert` | the same |
| `cove_revert` | the same |
| `forget_studios` | the same |
| `restore_studio` | the same |
| `stash_revert_preview` | `changelogPath` and one page of `scenes` (what can be undone) or, with `ids`, `previewId` and one page of `entries` (what undoing would do) |
| `cove_revert_preview` | the same, and `created` with `delete_created` |
| `forget_preview` | `previewId`, `store`, `totals` and one page of `studios`, as in [forget](json-output.md#forget) |
| `list_forgotten` | `store`, one page of `studios` (`trash`, `forgottenAt`, `url`, `name`, `scenes`, `origin`, `status`, `reason`) and `unreadable` |

On a server that allows the `apply` group, the results of `stash_import_preview`, `cove_import_preview`
and `identify_preview` also have `previewId` and `plan`, whose `entries` is the number of entries
that can be applied.

With [hidden names](#hiding-the-names-in-your-library) many of these fields are absent. The input and
output schemas that the client gets are then the shorter ones.

### Errors

A failed call, including a crash inside a tool (code `error`, with the tool's
name in the message), returns a tool error (`isError`). Its text is a JSON object with
`code`, `message` and, when the failure has them, `reason` and `httpStatus`.
Branch on `code`. The codes are listed in the
[error code table](json-output.md#error-codes). Where the message of a command names a flag, that of
the tool names the argument: `from_studio` instead of `--from-studio`.

A `scrape` that fails after at least one target has finished also carries the
results so far. Its error text adds `summary` and `targets` to the object. This
is the usual case for an `interrupted` error. The partial results were saved,
and the text says which targets finished. The tools that change things add `job` in the same way.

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
| `running` | It is scraping, or listing a marketplace |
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

## Full scrapes

An ordinary `scrape` is incremental. The other two modes of the command line are off until the
config allows them:

```yaml
mcp:
  allow: [full_scrape]
```

`scrape` then takes `mode`:

| `mode` | On the command line | What happens to the stored scenes |
|---|---|---|
| `incremental` (default) | no flag | New scenes are added and existing ones updated. Nothing is removed |
| `full` | `--full` | The whole catalogue is fetched again. Stored scenes that the site no longer lists are **deleted**, with their price history, after the studio was [copied to the trash](#getting-dropped-scenes-back) |
| `refresh` | `--refresh` | The whole catalogue is fetched again. Stored scenes that the site no longer lists are kept and marked as removed (`deletedAt`) |

- Both modes replace stored values by what the site shows now. A field that comes back empty keeps
  its stored value.
- A run that was stopped or that lost pages removes and marks nothing.
- The guards of the command line apply: a studio that comes back empty (`zero_scenes`), with far
  fewer scenes (`coverage_collapse`), with only new ones (`all_new`) or with one text everywhere
  (`field_churn`) is not saved, and its stored scenes stay as they were. The command line would ask
  a question there; the tool fails with `refused`, and the message says that only a person can
  override it, with `--force` in a terminal. No argument of the tool does that, and none blanks
  stored fields.
- A smaller loss than the guard looks for is not refused. A full scrape of a site that dropped a
  few scenes deletes those scenes, and so can several scrapes in a row, each within the guard.
- `coverage_collapse` also looks at the scenes that were stored at any earlier time, so scenes added
  later cannot hide that the older ones are gone. The message then says how many of them were not seen,
  and since when they are known (see [usage.md](usage.md#broken-scraper-detection)).
- With the group on, `scrape` is annotated as destructive, whatever the mode, so that clients can
  ask before each call.
- These scrapes fetch everything again. Use `background: true`.

### Getting dropped scenes back

Before a `full` scrape saves without some stored scenes, it writes the studio as it was into a new
folder of the trash that `fss forget` uses (`forgotten/<timestamp>/` in fss's data directory). The
result names the folder in `trashCopy`, and `coverage.dropped` counts the scenes. If the copy cannot
be written, nothing is saved and the call fails. `fss scrape --full` on the command line makes no copy.

Nothing puts the scenes back by itself. `restore_studio` and `fss forget --restore` never replace a
studio that is in the store, so for such a copy they answer `skipped`. There are two ways:

- **Merge the copy.** With a database, run
  `fss import --db=<database> <trash folder>/studios/<studio>.json`. The missing scenes come back.
  Scenes that are in both take the values of the copy again, with the price history of both.
- **Go back to the copy.** Forget the studio (`fss forget <url> --apply`, or `forget_preview` and
  `forget_studios`), then restore the copy by its folder name (`fss forget --restore <folder> --apply`,
  or `restore_studio`). Without a database, copying the file from the trash's `studios/` folder over the
  one in `out_dir` does the same.

The next full scrape drops the scenes again if the site still does not list them; use `refresh` or
the default mode to keep them. Without the `forget` group the copies are made all the same, and only
the command line can list them, with `fss forget --restore`. Only `fss forget --apply` clears copies
older than 30 days. Until then each full scrape that drops scenes adds one.

Without `full_scrape` the tool has no `mode`, and a call that sends one is rejected.

## Whole marketplaces

A marketplace is a site where many creators sell from pages of their own. `fss scrape` with its main
page scrapes every creator on it, after a warning and a yes (see
[usage.md](usage.md#whole-marketplace-scrapes)). Two tools do that in two steps, when the config
allows it:

```yaml
mcp:
  allow: [marketplace]
```

**1. `marketplace_preview`** lists the creators, as `fss discover --due` does, and saves nothing. It
takes:

- `url`: the main page. The tool's description names the marketplaces that work. `check_url` calls
  these pages unsupported, because they are not one studio.
- `stale`: a creator scraped completely within this time is up to date, for example `12h`, `7d` or
  `2w`. The default is 30 days.
- `background`: answer at once with a job. Listing can take thousands of requests and many
  minutes, so this is the safer way. An ordinary call sends the number of creators listed so
  far as progress.
- `limit` and `offset`: the [page](#pages) of the creators that are due.
- `preview_id` in place of `url`: another page of a preview made before. This makes no request.

The result has the numbers of the command's warning (`creatorsFound`, `due`, `upToDate`, `repairs`,
`delayMs`, `estimateSeconds`, `database`), one page of `creators` in the order they would be scraped,
and a `previewId` with the time it expires (`expiresAt`). There is no `previewId` when nothing is due.

**2. `marketplace_scrape`** takes that `preview_id`, and `limit` to scrape only the first creators of
the preview. It always answers with a [job](#background-scrapes).

- It scrapes the creators that the preview found due and does not list the site again. One that was
  scraped completely in the meantime is skipped as up to date.
- It is the run of the command line: incremental, one creator at a time, only into the database, with
  the same order and delay, and it stops when three creators in a row are refused with HTTP 403 or 429.
- A preview works once, for an hour, until the site is previewed again and until the server ends.
  Pages of a used preview are gone too. If the job is refused because too many are waiting, the
  preview stays usable.
- The site, the delay and the database come from the preview and the configuration. No argument
  changes them.
- To continue after a stop, or with the next creators after a `limit`, make a new preview. A creator
  that was cut off comes first.

fss cannot see whether a person has read the numbers. The description tells the assistant to show
them and wait for a yes, but a client that approves every tool by itself makes that yes worthless. Such a run
can take days, so keep `marketplace_scrape` behind an approval prompt.

`marketplacePreview` in a job holds `url`, `creatorsListed` and, at the end, `preview`: the same as in
an ordinary call. `job_status` pages its creators while the preview can still be used; after that
only the numbers are left. `marketplaceScrape` holds:

| Field | Meaning |
|---|---|
| `url`, `siteId`, `delayMs`, `estimateSeconds`, `database` | What is scraped, how and into what. The estimate is one request per creator and so far too low |
| `targetsTotal`, `targetsDone` | Creators to scrape, and creators finished so far |
| `byStatus` | How many of the finished creators have each status |
| `scenesSaved` | Scenes stored for the finished creators, older ones included |
| `currentTarget` | The creator being scraped, as in a `scrape` job |
| `problems` | The last 10 creators that were not saved completely, newest first. Only with an `id` |
| `summary` | The [scrape](json-output.md#scrape) summary, once the run has returned. `marketplace.stopped` says why a run ended early |
| `targets` | One [page](#pages) of the finished creators: `url`, `status`, `scenesSaved` and `error`. Only with an `id` |

A job in which some creators failed ends as `failed`, like the command; the others were saved. When the
site blocks the run, `error` has code `transport` and reason `blocked`.

## Progress

When the client sends a progress token with the `scrape` call, the server sends
one progress notification per finished site. The import, identify and undo tools send
one per scene or file. A background scrape sends none; use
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
