package cmd

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
)

// The torrent arguments of the preview tools. They are the tool's version of
// --torrents, --db-torrents, --torrent-new-tags and --performers-from.

type torrentInput struct {
	Torrents   []string `json:"torrents,omitempty" jsonschema:"describe the videos by the .torrent files in these configured folders, by name; the tool description lists the names"`
	WithStored bool     `json:"with_stored_scenes,omitempty" jsonschema:"with torrents, also use the stored scenes: their values are preferred and the torrents fill the gaps (default false: the torrents alone, and from_studio, from_performer, from_creator and include_deleted do not apply)"`
}

type importTorrentInput struct {
	torrentInput
	DBTorrents bool `json:"db_torrents,omitempty" jsonschema:"use the torrent data kept in the database, always together with the stored scenes there; needs a server started with --db"`
	NewTags    bool `json:"torrent_new_tags,omitempty" jsonschema:"with torrents or db_torrents, create the torrent tags the server does not have (default: leave them out and list them in droppedTags)"`
}

type identifyTorrentInput struct {
	torrentInput
	PerformersFrom string `json:"performers_from,omitempty" jsonschema:"with torrent data, also recognise the performers and aliases of the configured server: stash or cove (only read)"`
}

// The inputs of the previews when torrents can be used.
type (
	stashTorrentPreviewInput struct {
		stashPreviewInput
		importTorrentInput
	}
	coveTorrentPreviewInput struct {
		covePreviewInput
		importTorrentInput
	}
	identifyTorrentPreviewInput struct {
		identifyPreviewInput
		identifyTorrentInput
	}
)

// offersTorrents reports whether the config leaves anything for the torrent
// arguments to do. Without it the tools do not have them.
func offersTorrents(c *config.Config, sceneDB string) bool {
	return len(c.MCP.TorrentDirs) > 0 || sceneDB != ""
}

func torrentFoldersNote(c *config.Config) string {
	if len(c.MCP.TorrentDirs) == 0 {
		return ""
	}
	return " Torrent folders: " + dirNames(c.MCP.TorrentDirs) + "."
}

const importTorrentsNote = " With torrents or db_torrents it only fills fields that are empty on the server, and status can also be upToDate, skipped or unverified."

// addPreviewTool registers a preview with the torrent arguments (Full) or
// without them (Plain), so that a client is not told about what cannot work.
func addPreviewTool[Plain, Full, Out any](s *mcp.Server, t *mcp.Tool, full bool, widen func(Plain) Full, run func(context.Context, Full) (Out, error)) {
	addPreviewToolFor(s, t, full, widen, func(ctx context.Context, _ *mcp.CallToolRequest, in Full) (Out, error) { return run(ctx, in) })
}

func addPreviewToolFor[Plain, Full, Out any](s *mcp.Server, t *mcp.Tool, full bool, widen func(Plain) Full, run func(context.Context, *mcp.CallToolRequest, Full) (Out, error)) {
	if full {
		mcp.AddTool(s, t, guard(t.Name, func(ctx context.Context, req *mcp.CallToolRequest, in Full) (*mcp.CallToolResult, Out, error) {
			out, err := run(ctx, req, in)
			return nil, out, mcpToolError(err)
		}))
		return
	}
	mcp.AddTool(s, t, guard(t.Name, func(ctx context.Context, req *mcp.CallToolRequest, in Plain) (*mcp.CallToolResult, Out, error) {
		out, err := run(ctx, req, widen(in))
		return nil, out, mcpToolError(err)
	}))
}

func dirNames(dirs map[string]string) string {
	return strings.Join(slices.Sorted(maps.Keys(dirs)), ", ")
}

// configuredDir returns the directory the operator gave a name. The client only
// ever supplies the name; what says what it names, key where it is configured.
func configuredDir(what, key string, dirs map[string]string, name string) (string, error) {
	dir, ok := dirs[name]
	if !ok {
		return "", withCode(codeInvalidArgs, fmt.Errorf("unknown %s %.80q: choose one of %s", what, name, dirNames(dirs)))
	}
	if !filepath.IsAbs(dir) {
		return "", withCode(codeConfig, fmt.Errorf("%s.%s: %q must be an absolute path", key, name, dir))
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return "", withCode(codeInvalidArgs, fmt.Errorf("%s %q: %s does not exist or is not a directory (%s.%s); is it mounted?", what, name, dir, key, name))
	}
	return dir, nil
}

func (in torrentInput) folders(c *config.Config) ([]string, error) {
	if len(in.Torrents) > 0 && len(c.MCP.TorrentDirs) == 0 {
		return nil, withCode(codeInvalidArgs, errors.New("torrents: no torrent folder is configured (mcp.torrent_dirs in the fss config)"))
	}
	var paths, seen []string
	for _, name := range in.Torrents {
		if slices.Contains(seen, name) {
			continue
		}
		seen = append(seen, name)
		dir, err := configuredDir("torrent folder", "mcp.torrent_dirs", c.MCP.TorrentDirs, name)
		if err != nil {
			return nil, err
		}
		paths = append(paths, dir)
	}
	return paths, nil
}

// sources returns the torrent folders and where the stored scenes of a call come
// from: nowhere, when it works from torrent folders alone.
func (in torrentInput) sources(c *config.Config, sceneDB string, scenes sceneSourceInput, stored bool) ([]string, sourceOpts, error) {
	paths, err := in.folders(c)
	if err != nil {
		return nil, sourceOpts{}, err
	}
	if len(paths) > 0 && !stored {
		if name := scenes.firstFilter(); name != "" {
			return nil, sourceOpts{}, withCode(codeInvalidArgs, fmt.Errorf("%s only applies to stored scenes: with torrents, it needs with_stored_scenes", name))
		}
		return paths, sourceOpts{}, nil
	}
	src, err := scenes.opts(c, sceneDB)
	if err != nil {
		return nil, src, err
	}
	// Beside torrents, the cores read stored scenes only from a named source.
	if len(paths) > 0 && !namesSource(src) {
		if c.OutDir == "" {
			return nil, src, withCode(codeInvalidArgs, errors.New("with_stored_scenes needs out_dir in the fss config, or a server started with --db"))
		}
		src.dir = c.OutDir
	}
	return paths, src, nil
}

func (in sceneSourceInput) firstFilter() string {
	switch {
	case len(in.FromStudio) > 0:
		return "from_studio"
	case len(in.FromPerformer) > 0:
		return "from_performer"
	case len(in.FromCreator) > 0:
		return "from_creator"
	case in.IncludeDeleted:
		return "include_deleted"
	}
	return ""
}

func (in importTorrentInput) used() bool { return len(in.Torrents) > 0 || in.DBTorrents }

// importPreviewOpts checks the arguments of an import preview and returns the
// dry run they ask for, with the page size.
func importPreviewOpts(c *config.Config, sceneDB string, in stashPreviewInput, tor importTorrentInput) (stashImportOpts, int, error) {
	statuses := importPreviewStatuses
	if tor.used() {
		statuses = importTorrentStatuses
	}
	limit, err := checkPreview(in.pageInput, in.Status, statuses)
	if err != nil {
		return stashImportOpts{}, 0, err
	}
	switch {
	case tor.NewTags && !tor.used():
		err = errors.New("torrent_new_tags needs torrents or db_torrents")
	case tor.DBTorrents && sceneDB == "":
		err = errors.New("db_torrents needs a database: the operator has to start the server with fss mcp --db")
	}
	if err != nil {
		return stashImportOpts{}, 0, withCode(codeInvalidArgs, err)
	}
	paths, src, err := tor.sources(c, sceneDB, in.sceneSourceInput, tor.WithStored || tor.DBTorrents)
	if err != nil {
		return stashImportOpts{}, 0, err
	}
	return stashImportOpts{
		src:      src,
		fields:   in.Fields,
		filter:   in.Filter,
		top:      in.Top,
		quiet:    true,
		torrents: importTorrentOpts{paths: paths, newTags: tor.NewTags, fromDB: tor.DBTorrents},
	}, limit, nil
}

// identifyPreviewOpts is importPreviewOpts for identify_preview, without the
// library and the page.
func identifyPreviewOpts(c *config.Config, sceneDB string, scenes sceneSourceInput, tor identifyTorrentInput) (identifyOpts, error) {
	switch from := tor.PerformersFrom; {
	case from == "":
	case from != "stash" && from != "cove":
		return identifyOpts{}, withCode(codeInvalidArgs, errors.New("performers_from must be stash or cove"))
	case len(tor.Torrents) == 0 && sceneDB == "":
		return identifyOpts{}, withCode(codeInvalidArgs, errors.New("performers_from needs torrents"))
	}
	paths, src, err := tor.sources(c, sceneDB, scenes, tor.WithStored)
	if err != nil {
		return identifyOpts{}, err
	}
	o := identifyOpts{src: src, noReport: true, torrents: paths}
	if tor.PerformersFrom != "" {
		o.performersFrom = &tor.PerformersFrom
	}
	return o, nil
}

// identifyPreviewError says in the tool's words what identify says in those of
// its flags.
func identifyPreviewError(err error) error {
	var none *noTorrentDataError
	if errors.As(err, &none) {
		return withCode(codeInvalidArgs, fmt.Errorf("performers_from needs torrents: %w", none))
	}
	return err
}
