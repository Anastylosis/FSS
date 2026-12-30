# Cove Integration

FSS can push scraped metadata into a [Cove](https://yourcove.net/) server, matching videos by filename against FSS JSON output, or filling them in from the `.torrent` files they came from. `fss cove` mirrors `fss stash`: the same matching, merging and dry-run-first workflow, so read [stash.md](stash.md) for the parts not repeated here (matching strategy, cross-site merging, scene sources and filters, cover fetching rules, failure handling).

Tested against Cove 1.9.0; upgrade an older Cove along with FSS. `fss doctor` warns when your server reports another version; that is only a warning.

## Workflow

1. Scrape studios as usual: `fss scrape <url>`
2. Add the videos to Cove (outside FSS)
3. List unmatched videos: `fss cove unmatched`
4. Import metadata: `fss cove import --dir ./data` (dry-run first, then `--apply`)
5. Undo with `fss cove revert <video-id> --apply` if needed

## Connecting to Cove

By default FSS connects to `http://localhost:5073`. Override with `--url` or the `cove.url` config key.

Give the API token (made in Cove's settings) via:
- `--api-token` flag
- `FSS_COVE_API_TOKEN` environment variable
- `cove.api_token` config key

Precedence: flag > env var > config. Prefer the environment variable: a flag shows up in shell history and process listings.

Cove's status endpoint answers without a token, so on connect FSS makes one authenticated read before it prints `Connected to Cove`. A missing or rejected token stops there with an error saying the token is missing or invalid (the token itself is never printed). In JSON mode that is `error.code: "config"`; an unreachable server is `cove_unreachable`.

FSS does not follow a redirect from Cove to a different host or port, so the token is never sent elsewhere.

**The token needs permission to read file paths.** Cove blanks file paths for a token without it, and matching by filename would then find nothing. FSS stops with an error saying so instead of reporting zero matches.

## CLI flags

Every `fss cove` subcommand takes `--url` and `--api-token`, and the global `-d` debug flag.

### `fss cove unmatched`

Lists Cove videos that have no remote ID (no link to a metadata server such as StashDB), oldest first.

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--performer` | string | _(none)_ | Filter by performer name |
| `--studio` | string | _(none)_ | Filter by studio name |
| `--filter` | string | _(none)_ | Filter by substring in file path |
| `--top` | int | `10` | Limit number of results; 0 = all |
| `--offset` | int | `0` | Skip this many results, for paging together with `--top` |
| `--format` | string | `text` | `json` for one JSON document on stdout. See [json-output.md](json-output.md#cove-unmatched) |

### `fss cove import`

Matches FSS JSON scenes against Cove videos by filename and pushes metadata. **Dry-run by default**; pass `--apply` to write. `--format json` gives a machine-readable result, see [json-output.md](json-output.md#cove-import).

The scene-source flags (`--dir`, `--json`, `--db`, `--from-studio`, `--include-deleted`, `--from-performer`, `--from-creator`, `--creators-dir`) are the same as for `fss stash import`.

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--torrents` | []string | _(none)_ | Use the metadata in `.torrent` files instead of FSS scenes: a folder, searched recursively, or one file. Repeatable. With `--json`, `--dir` or `--db`, the scenes there are preferred and the torrents complete them. Only empty fields are filled (see [Importing from torrents](#importing-from-torrents)) |
| `--db-torrents` | bool | `false` | With `--db`, use the torrent data that `fss import --torrents` stored there, as `--torrents` would (see [stash.md](stash.md#torrent-data-in-the-database)) |
| `--torrent-new-tags` | bool | `false` | With `--torrents` or `--db-torrents`, create the torrent tags Cove does not have. By default they are left out |
| `--tag` | string | `fss_import` | Import marker tag applied to every matched video |
| `--resolution-tags` | bool | from config | Add resolution tags (`4K Available`, `Full HD Available`, `HD Available`) |
| `--organized` | bool | `false` | Set the organized flag on imported videos |
| `--include-remote` | bool | `false` | Also process videos that already have a remote ID |
| `--remote-tag` | string | `fss_remote_override` | Tag applied to modified videos that have a remote ID |
| `--cover` | bool | `false` | Set the cover from the FSS thumbnail (implied by `cover` in `--fields`) |
| `--cover-allow-private` | bool | `false` | Allow cover URLs that resolve to private/loopback IPs |
| `--cover-replace` | bool | `false` | Replace a cover already uploaded to Cove |
| `--fields` | []string | _(all)_ | Only update these fields: `title`,`details`,`date`,`urls`,`tags`,`performers`,`studio`,`cover`,`organized` |
| `--apply` | bool | `false` | Actually write changes to Cove |
| `--save-plan` | string | _(none)_ | Also save the outcome of this dry run to a file, to be applied with `--apply-plan` (see [Saved plans](#saved-plans)). Not with `--apply` |
| `--apply-plan` | string | _(none)_ | Work from a file written by `--save-plan` instead of matching again. Shows what would be done, and does it with `--apply` |
| `--only` | []string | _(none)_ | With `--apply-plan`, only these entries: the IDs that the saving run shows, separated by commas |
| `--performer` | string | _(none)_ | Filter Cove videos by performer name |
| `--studio` | string | _(none)_ | Filter Cove videos by studio name |
| `--filter` | string | _(none)_ | Filter Cove videos by substring in file path |
| `--top` | int | `0` | Limit number of Cove videos to process; 0 = all |

### `fss cove revert`

Undoes an import from the changelog. Dry-run by default.

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--dir` | string | config `out_dir` | Directory containing `fss-cove-changelog.json` |
| `--apply` | bool | `false` | Actually write changes |
| `--all` | bool | `false` | Revert every changelog entry for each video; default is the most recent |
| `--force` | bool | `false` | Revert even if the video's files no longer include the recorded filename, and also fields that were changed since the import |
| `--delete-created` | bool | `false` | Also delete tags, performers and studios the import created, when unused and unedited |
| `--fields` | []string | _(all revertible)_ | Restrict to `title`,`details`,`date`,`urls`,`tags`,`performers`,`studio`,`organized` |

## Saved plans

`--save-plan` keeps the outcome of a dry run, and `--apply-plan` writes exactly that, without matching again:

```bash
fss cove import --save-plan plan.json
fss cove import --apply-plan plan.json --only 42,87 --apply
```

The IDs for `--only` are those of the Cove videos. A video that was changed since is skipped and listed as `CHANGED`. A cover is set only if the video still has none, or, with a plan saved with `--cover-replace`, if the video was not edited since. A cover that could not be fetched is tried again when you apply the plan again, except one that was to replace another cover: make a new plan then. The rules are in [usage.md](usage.md#saved-plans).

## Importing from torrents

`--torrents` takes the metadata from `.torrent` files instead of scraped scenes:

```bash
fss cove import --torrents /path/to/torrents           # dry run
fss cove import --torrents /path/to/torrents --apply
fss cove import --torrents /path/to/torrents --json studio.json   # prefer scraped scenes
fss cove import --db --db-torrents                     # torrents kept with fss import --torrents
```

It works as for Stash, so read [stash.md](stash.md#importing-from-torrents) for the rules. In short:

- Only empty fields are filled. Nothing already in Cove is replaced.
- Tags Cove does not have are left out, unless you pass `--torrent-new-tags`.
- A studio known only from a site tag is never created.
- With `--json`, `--dir` or `--db`, a scraped scene that fits goes before the torrent, field by field. The run still only fills empty fields, the list of URLs included. See [stash.md](stash.md#together-with-scraped-scenes).
- A renamed file is accepted if FSS can read it on this machine and its contents agree with the torrent, or if the size is unique and the length, or the performer and title in the file name, agree as well. A path from Cove is read only if a file of the same size exists there on the machine where `fss` runs.

What differs:

- **Clips are skipped.** A video that Cove cut from another one has the file of the whole video, so the torrent would describe the wrong thing.
- **Performers.** Cove has no "Ignore Auto Tag" setting, so only a performer with a disambiguation is always left for you to check.
- **Covers.** `--cover` adds one only where Cove has none, and `--cover-replace` cannot be used with `--torrents` or `--db-torrents`.
- **Linked videos.** The flag for videos with a remote ID is `--include-remote`. They also get only their empty fields filled.

`fss cove revert` undoes the import, except for the cover: it does not remove one.

## How Cove differs from Stash

**Remote IDs.** Cove calls the links to a metadata server (Stash's stash_ids) "remote IDs". A video with any remote ID is skipped unless you pass `--include-remote`; one changed anyway gets the `cove.remote_tag` tag (default `fss_remote_override`).

**URL lists are not atomic.** Cove adds and removes tags and performers in one call, but a video's URL list can only be replaced whole. FSS re-reads the video immediately before writing, replaces the list, then reads it back. A URL you add in Cove in the gap between that read and the write is lost; the window is short but real.

**Every applied video is journaled.** `fss-cove-changelog.json` (in the `--dir` directory or `out_dir`) records each video an `--apply` changes, except for one that gets only a cover, and stores the full previous `details`. The file format, the journal (`fss-cove-changelog.json.journal`) and locking are those of the Stash changelog (see [stash.md](stash.md#changelog)); an entry is keyed by `cove_video_id`.

**Covers are kept.** An uploaded cover is never replaced unless you pass `--cover-replace`, because Cove deletes the old one for good. A skipped cover counts as `coverKept` in the stats. Revert cannot restore a cover.

**Names.** Cove treats names as unique without regard to case; a create that loses a race is resolved by adopting the entity that now exists.

**Revert behaviour.** The same-video filename check, keeping later edits, per-ID verification and the `reverted_at` stamp work as for Stash; see [stash.md](stash.md#reverting-an-import). Title, date, details and studio are cleared with Cove's clear-field call when they had no value before the import.

**What an import created.** Each changelog entry lists the tags, performers and studios FSS created since the entry before it, under `created`. If the last videos of a run have no entry of their own, for example because they got only a cover, or because their update failed, an entry without changes is added for what was created. Revert takes them off the video but leaves them in Cove. With `--delete-created` it also deletes them, and the dry run lists each one as `delete` or `keep` with the reason. One is deleted only when all of these hold:

- the changelog says FSS created it, and it still has the recorded name;
- nothing in Cove uses it: no video, image, gallery, group, audio, text, performer, studio or segment;
- nobody has edited it: no alias, description, image, parent, child, remote ID or any other field set since.

An entity several videos share goes with the last of them to be reverted. Running the command again on videos already reverted does only the clean-up. Changelogs written by fss 1.37 and older do not record what was created, so nothing is deleted for them. A deletion cannot be undone, and Cove cannot delete "only if unused": something that starts using the entity between the check and the delete loses it.

## Doctor and MCP

`fss doctor` has a Cove section. An unreachable default Cove is a warning; it fails when the config file sets `cove:`, when Cove has authentication on and no token is configured, or when the token is rejected. A version other than the tested one is a warning.

The MCP server exposes `cove_unmatched`, the list of `fss cove unmatched`, and `cove_import_preview`, a dry run of the import. Both only read, from the Cove in your config. When you allow it, an assistant can also run the import and undo it, after a preview; see [mcp.md](mcp.md#letting-the-assistant-change-things).

## Integration tests

`make smoke-cove` runs read-only tests against a live Cove (`FSS_COVE_URL`, `FSS_COVE_API_TOKEN`). `FSS_COVE_IT_WRITE=1` also writes, but only to a loopback server, and reverts.
