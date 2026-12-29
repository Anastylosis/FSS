# fss-gui

Desktop app for [fss](../README.md), built with [Wails](https://v3.wails.io) v3.1.0
(Go + Svelte/TypeScript). It is a separate Go module (`github.com/Anastylosis/FSS/gui`)
inside this repository and is not part of the `fss` build.

## Rule: the GUI only talks to `fss` as a subprocess

Never import `github.com/Anastylosis/FSS/...` packages here, and never add a
`replace`, a `require` or a `go.work` pointing at the parent module. The GUI runs
`fss ...` and reads its JSON output; `fss` keeps all the safety logic.

## Requirement: fss 1.37.0 or newer

`MinFssVersion` in `internal/bridge/service.go` is the oldest fss the app accepts;
older ones get a "needs a newer fss" screen. A development build without a release
version (`dev`) is accepted when it has the commands the app uses.

Removing studios (`fss forget`) is optional: with an fss that lacks it, the remove and
clear controls stay disabled and say why.

## Prerequisites

- Go 1.26+, Node.js 20+ with npm
- Wails CLI: `go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0`
- Linux (Debian/Ubuntu): `sudo apt install build-essential pkg-config libgtk-4-dev libwebkitgtk-6.0-dev libsoup-3.0-dev`
- Windows: nothing beyond Go and Node (no cgo). The WebView2 runtime ships with Windows 11
  and is fetched by the installer on Windows 10.
- macOS: Xcode command line tools

## Commands

Run from `gui/`.

```
(cd frontend && npm ci)        # once
wails3 dev                     # live-reload development
wails3 build                   # production binary for this OS -> bin/fss-gui
wails3 build GOOS=windows ARCH=amd64   # cross-build bin/fss-gui.exe from Linux
cd frontend && npm run check   # svelte-check
```

`wails3 build` generates the bindings, builds the frontend and then the Go binary.
Plain `go vet ./...` works in a fresh clone without building the frontend
(`frontend/dist/.gitkeep` keeps `//go:embed all:frontend/dist` valid). A plain
`go build` needs `wails3 build` (or `wails3 generate bindings` and `npm run build`
in `frontend/`) first, otherwise the window shows nothing.

Lint with the repository config: `golangci-lint run --config ../.golangci.yml`.

## Notes

- Dev demos: `npm run dev` (or `wails3 dev`) and open `?demo=<name>`, where a file
  `src/**/<name>.demo.ts` registers the demo (`scrape`, `library`, `add`, `settings`,
  `firstrun`, `nofss`, `remove`, `exportfolder`, `quit`). Every demo fakes `fss forget`; `&rm=<scenario>` picks its outcome
  (see `src/demo/removal.ts`), and the Danger zone is in `?demo=settings&sscroll=danger-zone`. Each demo replaces the backend with fakes; `&banner=app|fss|both` adds the
  startup update banner, and `&banner=installed` the offer to use an installed fss. Production builds contain none of them: check `dist/` for the
  `FSS_*MARKER*` strings.

- Newer states: `?demo=nofss&os=linux|darwin|windows` is the "fss not found" screen (`&gone=1`: a chosen copy that was moved); `?demo=exportfolder` is the export-folder prompt (`&at=library|add|settings|import`,
  `&output=none` for a library that writes no files, `&fail=save`); `?demo=quit&run=scrape|removal|undo|import|fss|all`
  is the quit guard; `?demo=library&badlink=1` gives the two newest scenes of a studio addresses that
  must not become links (`javascript:` and `file:`); `&rm=skipped` in `?demo=remove` (or
  `?demo=settings&sscroll=danger-zone`) shows an undo that skips a studio, with fss's own text under Details.

- Build metadata lives in `build/config.yml`; `wails3 task common:update:build-assets`
  regenerates the platform files from it and restores a default copyright line, so
  re-blank `LegalCopyright` / `NSHumanReadableCopyright` afterwards.
- `build/android` and `build/ios` were removed on purpose.
- Generated output (`bin/`, `frontend/dist/*`, `frontend/bindings/`, `frontend/node_modules/`)
  is git-ignored.
