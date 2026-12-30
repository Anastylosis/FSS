# FSS — FullStudioScraper

[![CI](https://github.com/Anastylosis/FSS/actions/workflows/ci.yml/badge.svg)](https://github.com/Anastylosis/FSS/actions/workflows/ci.yml)
[![codecov](https://codecov.io/gh/Anastylosis/FSS/graph/badge.svg)](https://codecov.io/gh/Anastylosis/FSS)
[![Go Reference](https://pkg.go.dev/badge/github.com/Anastylosis/FSS.svg)](https://pkg.go.dev/github.com/Anastylosis/FSS)
[![Release](https://img.shields.io/github/v/release/Anastylosis/FSS)](https://github.com/Anastylosis/FSS/releases/latest)
[![License](https://img.shields.io/github/license/Anastylosis/FSS)](LICENSE)
[![Translation status](https://hosted.weblate.org/widget/fss/language-badge.svg?threshold=0)](https://hosted.weblate.org/engage/fss/)

Give FSS a studio URL and it collects every scene in that studio's catalogue —
titles, dates, performers, tags, durations, prices — and keeps the result up to
date on later runs.

- **Scrapes whole catalogues**, then only what is new on each re-run.
- **Tracks prices** over time, and compares one creator's catalogue across the
  several storefronts they sell on.
- **Feeds your library**: pushes metadata into [Stash](https://stashapp.cc/)
  or [Cove](https://yourcove.net/), or writes `.nfo` sidecars for Kodi and Jellyfin.
  The metadata can also come from the `.torrent` files your videos came from.
- **Stores** JSON files by default, or a SQLite database; exports CSV.
- **Scrapes whole marketplaces**: give `fss scrape` a marketplace's main page
  (YourVids, ManyVids, IWantClips, Clips4Sale, LoyalFans, fanseven) and it scrapes every
  creator on it after one confirmation; `fss discover` only lists them.

**2096 sites** are supported, from the big networks (Aylo, Gamma/Adult Time,
Vixen, TeamSkeet, MetArt, Score, Jules Jordan, …) to clip stores (Clips4Sale,
ManyVids, IWantClips, …) and hundreds of independent sites —
[by platform →](docs/scrapers.md) · [A–Z domain list →](docs/sites.md)

## Install

```bash
brew install anastylosis/tap/fss                  # macOS / Linux
yay -S fss                                        # Arch (AUR)
docker run --rm ghcr.io/anastylosis/fss:latest    # Docker
go install github.com/Anastylosis/FSS@latest      # from source, Go 1.26+
```

Static binaries for Linux, macOS and Windows, plus `.deb` and `.rpm` packages,
are on the [releases page](https://github.com/Anastylosis/FSS/releases/latest).
[docs/install.md](docs/install.md) has step-by-step commands for each.
`fss version --update` keeps a copy up to date.

## Desktop app

Prefer not to use a terminal? There is a desktop app for Windows, macOS and
Linux, with or without fss included. You add and update studios by clicking.
Download it from the [releases page](https://github.com/Anastylosis/FSS/releases) (look for
"FSS GUI"). [docs/gui.md](docs/gui.md) covers installing it and using it.

## Quick start

```bash
fss check <url>                        # is this site supported?
fss scrape <url>                       # first run: the whole catalogue
fss scrape <url>                       # later runs: only new scenes
fss scrape --refresh <url>             # re-fetch everything, mark removed scenes
fss scrape --output json,csv <url>     # also write a CSV
fss scrape --db <url>                  # store in SQLite instead of JSON
fss scrape <marketplace-url>            # every creator of a marketplace; asks first (--yes, --limit)
fss discover <marketplace-url>         # list a marketplace's creators; scrapes nothing
fss forget <url>                       # what removing a studio would delete; add --apply
fss forget --restore --apply           # undo the last forget
```

Output lands in the current directory, one file per studio. A config file can
set defaults such as the output directory and per-site delays — see
[usage.md](docs/usage.md#config-file).

**One creator, several storefronts.** Group the stores one person sells on and
treat them as a unit:

```bash
fss creators suggest --db --write           # propose groupings from what you scrape
fss scrape --creator "Jane Eyre"            # scrape all of their stores
fss compare --db --from-creator "Jane Eyre" # where is each clip cheapest?
```

**Your own library.** Match video files on disk against scraped metadata:

```bash
fss stash import --dir ./data          # dry run against Stash; add --apply to write
fss identify /path/to/videos --apply   # write .nfo files next to matched videos
```

## Ask an AI assistant

`fss mcp` connects FSS to Claude, Cursor, Codex and other apps that support MCP. You ask in your own words, and
the assistant uses FSS on your computer:

```bash
claude mcp add fss -- fss mcp          # Claude Code; see the docs for other apps
```

> "What is missing from my library of Jane Eyre?" · "Scrape this studio in the background." ·
> "Show me what an import into Cove would change."

By default it can read, and scrape what is new. Imports, undoing them and removing studios have to be
switched on in the config, and work only from a preview that you can check first. An option keeps the names of your
files, videos and people out of what the assistant sees. Start with the
[quick start](docs/mcp.md#quick-start). Assistants that can run commands can use the [skill](llm/README.md) instead.

## Documentation

| Using FSS | |
|---|---|
| [install.md](docs/install.md) | Every install method, step by step |
| [usage.md](docs/usage.md) | Every command and flag, config file, output formats |
| [docker.md](docs/docker.md) | Image tags, volumes, compose with Stash |
| [creators.md](docs/creators.md) · [compare.md](docs/compare.md) | Grouping a creator's storefronts; comparing them |
| [catalog.md](docs/catalog.md) | What your library lacks, wrong dates, and stores worth scraping |
| [stash.md](docs/stash.md) · [cove.md](docs/cove.md) · [identify.md](docs/identify.md) | Stash and Cove import and revert; NFO sidecars |
| [storage.md](docs/storage.md) · [metadata.md](docs/metadata.md) | JSON vs SQLite; what a scene records and how re-scrapes change it ([JSON Schema](docs/schema/studio-file.schema.json)) |
| [json-output.md](docs/json-output.md) | `--format json` for scripts and LLM agents: result shapes, error codes |
| [mcp.md](docs/mcp.md) | Use fss from Claude, Cursor or Codex through MCP: quick start, what to ask, every tool |
| [llm/](llm/README.md) | A skill so Claude, Codex/ChatGPT, Grok or a local model can run fss for you |
| [translations.md](docs/translations.md) | Help text in other languages |

| Extending FSS | |
|---|---|
| [CONTRIBUTING.md](CONTRIBUTING.md) | Adding a scraper, tests, releases |
| [architecture.md](docs/architecture.md) | Registry, streaming model, stores |
| [platform-detection.md](docs/platform-detection.md) | Which shared package a new site belongs to |
| [library.md](docs/library.md) | Using FSS as a Go library |
| [enhancements.md](docs/enhancements.md) | Known gaps and ideas |
| [SECURITY.md](SECURITY.md) | Credentials, network policy, reporting a vulnerability |

## License

Copyright (C) 2024-2026 Wasylq · [GPL-3.0-only](LICENSE)
