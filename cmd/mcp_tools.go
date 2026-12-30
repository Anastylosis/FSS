package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
)

func boolPtr(b bool) *bool { return &b }

// readOnlyAnnotations marks a tool that never changes anything; openWorld says
// whether it reaches the network.
func readOnlyAnnotations(title string, openWorld bool) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    true,
		DestructiveHint: boolPtr(false),
		OpenWorldHint:   boolPtr(openWorld),
	}
}

// mcpToolNames is every tool the server can register.
var mcpToolNames = []string{
	"check_url", "detect_platform", "list_scrapers", "list_studios", "list_creators", "find_scenes",
	"compare_creator", "doctor", "version", "stash_unmatched", "cove_unmatched",
	"stash_import_preview", "cove_import_preview", catalogGapsTool, catalogDatesTool, findStoresTool,
	"scrape", jobStatusTool, stopJobTool, testScraperTool,
	identifyPreviewTool,
	// Only with their group in mcp.allow: see changeToolGroups.
	marketplacePreviewTool, marketplaceScrapeTool,
	identifyApplyTool, stashApplyTool, coveApplyTool,
	stashRevertPreviewTool, stashRevertTool, coveRevertPreviewTool, coveRevertTool,
	forgetPreviewTool, forgetTool, listForgottenTool, restoreTool,
}

// identifyPreviewTool is registered only when mcp.identify_dirs has an entry.
const identifyPreviewTool = "identify_preview"

// checkMCPToolNames rejects a disabled_tools entry that names no tool, so a
// typo cannot leave a tool the operator meant to switch off enabled.
func checkMCPToolNames(c *config.Config) error {
	for _, n := range c.MCP.DisabledTools {
		if !slices.Contains(mcpToolNames, n) {
			return withCode(codeInvalidArgs, fmt.Errorf("mcp.disabled_tools: unknown tool %q (valid: %s)", n, strings.Join(mcpToolNames, ", ")))
		}
	}
	return nil
}

// checkMCPSettings rejects a malformed mcp.identify_dirs, mcp.torrent_dirs or
// mcp.allow at start-up.
func checkMCPSettings(c *config.Config) error {
	for _, check := range []func() error{c.MCP.CheckIdentifyDirs, c.MCP.CheckTorrentDirs, c.MCP.CheckAllow} {
		if err := check(); err != nil {
			return withCode(codeConfig, err)
		}
	}
	return nil
}

// sceneSourceInput holds only filters: where scenes come from is the
// operator's config, never the client's choice.
type sceneSourceInput struct {
	FromStudio     []string `json:"from_studio,omitempty" jsonschema:"only scenes from these studios: a studio URL, a studio name or a sub-brand name (any match)"`
	FromPerformer  []string `json:"from_performer,omitempty" jsonschema:"only scenes featuring these performers (any match)"`
	FromCreator    []string `json:"from_creator,omitempty" jsonschema:"only scenes from these creators' storefronts, as defined in creators.d (any match)"`
	IncludeDeleted bool     `json:"include_deleted,omitempty" jsonschema:"also include scenes marked as removed from the site"`
}

// mcpDBPath is the configured database file, or "" when none is configured.
func mcpDBPath(c *config.Config) string {
	v, _ := c.DBSetting()
	return config.ResolveDBPath(v)
}

// requireExistingDB errors rather than let the store create a missing
// database, since read tools must not touch the filesystem.
func requireExistingDB(path string) error {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return withCode(codeInvalidArgs, fmt.Errorf("the database %s does not exist: no database exists yet, scrape with it configured first", path))
	}
	return nil
}

// opts reads the JSON files in out_dir, or the database at sceneDB when the
// operator started the server with --db. A configured db: only says where
// scrape writes (see scenesource.go). A relative out_dir is made absolute so
// source.path says which directory was read, not where the client launched us.
func (in sceneSourceInput) opts(c *config.Config, sceneDB string) (sourceOpts, error) {
	o := sourceOpts{
		studios:        in.FromStudio,
		performers:     in.FromPerformer,
		creators:       in.FromCreator,
		includeDeleted: in.IncludeDeleted,
	}
	switch {
	case sceneDB != "":
		if err := refuseUpgrade(sceneDB); err != nil {
			return o, err
		}
		o.db = &sceneDB
	case c != nil && c.OutDir != "" && !filepath.IsAbs(c.OutDir):
		abs, err := filepath.Abs(c.OutDir)
		if err != nil {
			return o, err
		}
		o.dir = abs
	}
	return o, nil
}

// guard turns a handler panic into a tool error so one bad call cannot take
// the server down.
func guard[In, Out any](name string, h func(context.Context, *mcp.CallToolRequest, In) (*mcp.CallToolResult, Out, error)) func(context.Context, *mcp.CallToolRequest, In) (*mcp.CallToolResult, Out, error) {
	return func(ctx context.Context, req *mcp.CallToolRequest, in In) (res *mcp.CallToolResult, out Out, err error) {
		defer func() {
			if r := recover(); r != nil {
				var zero Out
				res, out = nil, zero
				err = mcpToolError(fmt.Errorf("tool %s panicked: %v", name, r))
			}
		}()
		return h(ctx, req, in)
	}
}

type urlInput struct {
	URL string `json:"url" jsonschema:"a studio, store or creator page URL; a bare domain is accepted"`
}

type listScrapersInput struct {
	Match string `json:"match" jsonschema:"a URL or domain, or a case-insensitive substring of a scraper ID; required because the full list is about 2000 entries"`
}

type listStudiosInput struct {
	Filter string `json:"filter,omitempty" jsonschema:"only studios whose name or URL contains this text (case-insensitive)"`
	Sort   string `json:"sort,omitempty" jsonschema:"sort key: added (default), name or scraped"`
	Asc    bool   `json:"asc,omitempty" jsonschema:"sort ascending (default is descending)"`
	pageInput
}

type listCreatorsInput struct {
	Name string `json:"name,omitempty" jsonschema:"only creators whose name or an alias contains this text (case-insensitive)"`
	pageInput
}

type unmatchedInput struct {
	Performer string `json:"performer,omitempty" jsonschema:"only entries with this performer: the exact name on the server"`
	Studio    string `json:"studio,omitempty" jsonschema:"only entries of this studio: the exact name on the server"`
	Filter    string `json:"filter,omitempty" jsonschema:"only entries whose file path contains this text"`
	pageInput
}

func (in unmatchedInput) opts() (unmatchedOpts, error) {
	limit, err := checkPage(in.Limit, in.Offset)
	return unmatchedOpts{performer: in.Performer, studio: in.Studio, filter: in.Filter, top: limit, offset: in.Offset}, err
}

type findScenesInput struct {
	sceneSourceInput
	Title   string   `json:"title,omitempty" jsonschema:"only scenes whose title contains this text (case-insensitive)"`
	Tags    []string `json:"tags,omitempty" jsonschema:"only scenes with any of these tags"`
	Site    string   `json:"site,omitempty" jsonschema:"only scenes from this site ID"`
	Since   string   `json:"since,omitempty" jsonschema:"only scenes released on or after this date (YYYY-MM-DD or RFC3339)"`
	Until   string   `json:"until,omitempty" jsonschema:"only scenes released on or before this date; a plain date includes that whole day"`
	Added   string   `json:"added_since,omitempty" jsonschema:"only scenes first scraped on or after this date"`
	Removed string   `json:"removed_since,omitempty" jsonschema:"only scenes removed from the site on or after this date (implies only_deleted)"`
	Deleted bool     `json:"only_deleted,omitempty" jsonschema:"only scenes marked as removed from the site"`
	Sort    string   `json:"sort,omitempty" jsonschema:"sort key: date (default), added, scraped, removed or title"`
	Asc     bool     `json:"asc,omitempty" jsonschema:"sort ascending (default is descending)"`
	Limit   int      `json:"limit,omitempty" jsonschema:"page size, 1 to 500 (default 50)"`
	Offset  int      `json:"offset,omitempty" jsonschema:"scenes to skip, for paging"`
	Brief   *bool    `json:"brief,omitempty" jsonschema:"omit description, price history, tags, categories and preview (default true; pass false for full records)"`
}

type compareInput struct {
	sceneSourceInput
	Top        int  `json:"top,omitempty" jsonschema:"how many cheapest and widest-gap titles to list per creator (default 10, at most 100)"`
	Exclusives bool `json:"exclusives,omitempty" jsonschema:"also list titles sold in only one store"`
}

type emptyInput struct{}

type stashPreviewInput struct {
	sceneSourceInput
	Fields []string `json:"fields,omitempty" jsonschema:"limit the preview to these fields, for example title, date, performers, tags"`
	Filter string   `json:"filter,omitempty" jsonschema:"only consider Stash files whose path contains this text"`
	Top    int      `json:"top,omitempty" jsonschema:"limit the number of Stash scenes examined; limit is what cuts the list"`
	Status []string `json:"status,omitempty" jsonschema:"list only entries with these statuses: wouldUpdate or ambiguous; stats still count everything"`
	pageInput
}

type covePreviewInput struct {
	sceneSourceInput
	Fields []string `json:"fields,omitempty" jsonschema:"limit the preview to these fields, for example title, date, performers, tags"`
	Filter string   `json:"filter,omitempty" jsonschema:"only consider Cove files whose path contains this text"`
	Top    int      `json:"top,omitempty" jsonschema:"limit the number of Cove videos examined; limit is what cuts the list"`
	Status []string `json:"status,omitempty" jsonschema:"list only entries with these statuses: wouldUpdate or ambiguous; stats still count everything"`
	pageInput
}

// registerReadTools adds the tools that never write: the store, Stash, Cove and the
// config are only read, and the network is touched only where annotated.
func registerReadTools(s *mcp.Server, c *config.Config, sceneDB string) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "check_url",
		Description: "Check whether fss has a scraper for a studio or store URL, and which one. Use this first to decide if a URL can be scraped; it makes no network request.",
		Annotations: readOnlyAnnotations("Check URL support", false),
	}, guard("check_url", func(_ context.Context, _ *mcp.CallToolRequest, in urlInput) (*mcp.CallToolResult, checkResult, error) {
		return nil, checkCore(in.URL), nil
	}))
	mcp.AddTool(s, &mcp.Tool{
		Name:        "detect_platform",
		Description: "Fetch one page and identify the platform or CMS behind a site that check_url does not support. Use it to see whether a related scraper might work; it makes a single network request.",
		Annotations: &mcp.ToolAnnotations{
			Title:           "Detect site platform",
			DestructiveHint: boolPtr(false),
			OpenWorldHint:   boolPtr(true),
		},
	}, guard("detect_platform", func(ctx context.Context, _ *mcp.CallToolRequest, in urlInput) (*mcp.CallToolResult, detectResult, error) {
		res, err := detectCore(ctx, in.URL)
		if err != nil {
			return nil, detectResult{}, mcpToolError(err)
		}
		return nil, res, nil
	}))
	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_scrapers",
		Description: "Find the scrapers matching a URL, domain or ID fragment, with their URL patterns. Use it to look up what fss supports; a match is required.",
		Annotations: readOnlyAnnotations("List scrapers", false),
	}, guard("list_scrapers", func(_ context.Context, _ *mcp.CallToolRequest, in listScrapersInput) (*mcp.CallToolResult, listScrapersResult, error) {
		if strings.TrimSpace(in.Match) == "" {
			return nil, listScrapersResult{}, mcpToolError(withCode(codeInvalidArgs, errors.New("match is required: give a URL, a domain or part of a scraper ID")))
		}
		return nil, listScrapersCore(listScrapersOpts{match: in.Match}), nil
	}))
	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_studios",
		Description: "Search and page through the studios already scraped into the SQLite database, with their last scrape time. Use it to see what data is available locally.",
		Annotations: readOnlyAnnotations("List scraped studios", false),
	}, guard("list_studios", func(ctx context.Context, _ *mcp.CallToolRequest, in listStudiosInput) (*mcp.CallToolResult, listStudiosResult, error) {
		path := mcpDBPath(c)
		if path == "" {
			return nil, listStudiosResult{}, mcpToolError(withCode(codeInvalidArgs, errors.New("list_studios needs a database: set db: in the fss config")))
		}
		if err := requireExistingDB(path); err != nil {
			return nil, listStudiosResult{}, mcpToolError(err)
		}
		if err := refuseUpgrade(path); err != nil {
			return nil, listStudiosResult{}, mcpToolError(err)
		}
		db := "default"
		res, err := listStudiosCore(ctx, c, listStudiosOpts{
			db: &db, paged: true, filter: in.Filter, sort: in.Sort, asc: in.Asc, limit: in.Limit, offset: in.Offset,
		})
		if err != nil {
			return nil, listStudiosResult{}, mcpToolError(err)
		}
		return nil, res, nil
	}))
	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_creators",
		Description: "List the creators defined in creators.d, with the stores each one sells in and when each store was last scraped. Use it to find the names that from_creator and compare_creator take.",
		Annotations: readOnlyAnnotations("List creators", false),
	}, guard("list_creators", func(ctx context.Context, _ *mcp.CallToolRequest, in listCreatorsInput) (*mcp.CallToolResult, creatorsListResult, error) {
		if err := refuseUpgrade(mcpDBPath(c)); err != nil {
			return nil, creatorsListResult{}, mcpToolError(err)
		}
		res, err := creatorsCore(ctx, c, creatorsListOpts{paged: true, name: in.Name, limit: in.Limit, offset: in.Offset})
		if err != nil {
			return nil, creatorsListResult{}, mcpToolError(err)
		}
		return nil, res, nil
	}))
	mcp.AddTool(s, &mcp.Tool{
		Name:        "find_scenes",
		Description: "Search and page through the scenes already scraped locally, filtered by studio, performer, title, tag, site or date. Use it to answer questions about collected data; it never scrapes. Results are brief by default.",
		Annotations: readOnlyAnnotations("Find scraped scenes", false),
	}, guard("find_scenes", func(ctx context.Context, _ *mcp.CallToolRequest, in findScenesInput) (*mcp.CallToolResult, scenesResult, error) {
		src, err := in.opts(c, sceneDB)
		if err != nil {
			return nil, scenesResult{}, mcpToolError(err)
		}
		res, err := scenesCore(ctx, c, scenesOpts{
			src:          src,
			title:        in.Title,
			tags:         in.Tags,
			site:         in.Site,
			since:        in.Since,
			until:        in.Until,
			addedSince:   in.Added,
			removedSince: in.Removed,
			onlyDeleted:  in.Deleted,
			sort:         in.Sort,
			asc:          in.Asc,
			limit:        in.Limit,
			offset:       in.Offset,
			brief:        in.Brief == nil || *in.Brief,
		})
		if err != nil {
			return nil, scenesResult{}, mcpToolError(err)
		}
		return nil, res, nil
	}))
	mcp.AddTool(s, &mcp.Tool{
		Name:        "compare_creator",
		Description: "Compare one creator's prices and catalogue across the stores defined for them in creators.d. Use it to find the cheapest store or titles sold in only one.",
		Annotations: readOnlyAnnotations("Compare creator stores", false),
	}, guard("compare_creator", func(ctx context.Context, _ *mcp.CallToolRequest, in compareInput) (*mcp.CallToolResult, compareResultJSON, error) {
		src, err := in.opts(c, sceneDB)
		if err != nil {
			return nil, compareResultJSON{}, mcpToolError(err)
		}
		top := in.Top
		if top <= 0 {
			top = 10
		}
		top = min(top, 100)
		res, _, err := compareCore(ctx, c, compareOpts{src: src, top: top, exclusives: in.Exclusives})
		if err != nil {
			return nil, compareResultJSON{}, mcpToolError(err)
		}
		return nil, res, nil
	}))
	mcp.AddTool(s, &mcp.Tool{
		Name:        "doctor",
		Description: "Run fss's self-checks: config file, scrapers, database consistency and network egress; each check is ok, warn or fail, and only fail is a problem. Use it to diagnose why something is not working; it repairs nothing.",
		Annotations: readOnlyAnnotations("Run diagnostics", true),
	}, guard("doctor", func(ctx context.Context, _ *mcp.CallToolRequest, _ emptyInput) (*mcp.CallToolResult, doctorResult, error) {
		if err := refuseUpgrade(mcpDBPath(c)); err != nil {
			return nil, doctorResult{}, mcpToolError(err)
		}
		return nil, doctorCore(ctx, c, doctorOpts{w: io.Discard}), nil
	}))
	mcp.AddTool(s, &mcp.Tool{
		Name:        "version",
		Description: "Report the installed fss version and whether a newer release exists. It never installs an update.",
		Annotations: readOnlyAnnotations("Show version", true),
	}, guard("version", func(ctx context.Context, _ *mcp.CallToolRequest, _ emptyInput) (*mcp.CallToolResult, versionResult, error) {
		return nil, versionCore(ctx), nil
	}))
	mcp.AddTool(s, &mcp.Tool{
		Name:        "stash_unmatched",
		Description: "List the scenes in the configured Stash server that have no StashDB metadata. It only reads from Stash; use it to see what still needs metadata.",
		Annotations: readOnlyAnnotations("List unmatched Stash scenes", true),
	}, guard("stash_unmatched", func(ctx context.Context, _ *mcp.CallToolRequest, in unmatchedInput) (*mcp.CallToolResult, stashUnmatchedResult, error) {
		o, err := in.opts()
		if err != nil {
			return nil, stashUnmatchedResult{}, mcpToolError(err)
		}
		res, err := stashUnmatchedCore(ctx, c, stashUnmatchedOpts{unmatchedOpts: o})
		if err != nil {
			return nil, stashUnmatchedResult{}, mcpToolError(err)
		}
		return nil, res, nil
	}))
	mcp.AddTool(s, &mcp.Tool{
		Name:        "cove_unmatched",
		Description: "List the videos in the configured Cove server that are not linked to a metadata server such as StashDB. It only reads from Cove; use it to see what still needs metadata.",
		Annotations: readOnlyAnnotations("List unmatched Cove videos", true),
	}, guard("cove_unmatched", func(ctx context.Context, _ *mcp.CallToolRequest, in unmatchedInput) (*mcp.CallToolResult, coveUnmatchedResult, error) {
		o, err := in.opts()
		if err != nil {
			return nil, coveUnmatchedResult{}, mcpToolError(err)
		}
		res, err := coveUnmatchedCore(ctx, c, coveUnmatchedOpts{unmatchedOpts: o})
		if err != nil {
			return nil, coveUnmatchedResult{}, mcpToolError(err)
		}
		return nil, res, nil
	}))
	registerCatalogTools(s, c, sceneDB)
	registerImportPreviews(s, c, sceneDB)
}

// undecidedNote says how to settle what the matcher could not.
const undecidedNote = " For an ambiguous entry, candidateScenes names the scenes that fit; one work in several stores is normally merged, with all links and the earliest date. If the user says that the candidates are one work all the same, from_studio with the address of one store settles it, without the links of the others."

// runItYourself names the command that makes the changes a preview shows, for a
// server that does not.
func runItYourself(command string, c *config.Config, sceneDB string) string {
	db, _ := c.DBSetting()
	switch sceneDB {
	case "":
	case config.ResolveDBPath(db):
		command += " --db"
	default:
		command += " --db=<database of this server>"
	}
	return " This server cannot make the changes. The user can, in a terminal: `" + command + " --apply`, with the arguments of the call as flags, so that from_studio is --from-studio (torrents is --torrents with the path of the folder)."
}

// registerImportPreviews adds the dry runs of the two server imports.
func registerImportPreviews(s *mcp.Server, c *config.Config, sceneDB string) {
	torrents, note := offersTorrents(c, sceneDB), ""
	if torrents {
		note = importTorrentsNote + torrentFoldersNote(c)
	}
	addPreviewTool(s, &mcp.Tool{
		Name:        "stash_import_preview",
		Description: "Dry-run matching scraped scenes to files in a Stash server and show what an import would change. It only reads from Stash and writes nothing; use it before telling the user to run the import themselves." + runItYourself("fss stash import", c, sceneDB) + undecidedNote + note,
		Annotations: readOnlyAnnotations("Preview Stash import", true),
	}, torrents, func(in stashPreviewInput) stashTorrentPreviewInput {
		return stashTorrentPreviewInput{stashPreviewInput: in}
	}, func(ctx context.Context, in stashTorrentPreviewInput) (stashPreviewResult, error) {
		o, limit, err := importPreviewOpts(c, sceneDB, in.stashPreviewInput, in.importTorrentInput)
		if err != nil {
			return stashPreviewResult{}, err
		}
		res, err := stashImportCore(ctx, c, o)
		if err != nil {
			return stashPreviewResult{}, err
		}
		return newStashPreview(res, in.Status, in.Offset, limit), nil
	})
	addPreviewTool(s, &mcp.Tool{
		Name:        "cove_import_preview",
		Description: "Dry-run matching scraped scenes to files in a Cove server and show what an import would change. It only reads from Cove and writes nothing; use it before telling the user to run the import themselves." + runItYourself("fss cove import", c, sceneDB) + undecidedNote + note,
		Annotations: readOnlyAnnotations("Preview Cove import", true),
	}, torrents, func(in covePreviewInput) coveTorrentPreviewInput {
		return coveTorrentPreviewInput{covePreviewInput: in}
	}, func(ctx context.Context, in coveTorrentPreviewInput) (covePreviewResult, error) {
		o, limit, err := importPreviewOpts(c, sceneDB, stashPreviewInput(in.covePreviewInput), in.importTorrentInput)
		if err != nil {
			return covePreviewResult{}, err
		}
		res, err := coveImportCore(ctx, c, coveImportOpts{imp: o})
		if err != nil {
			return covePreviewResult{}, err
		}
		return newCovePreview(res, in.Status, in.Offset, limit), nil
	})
}

type identifyPreviewInput struct {
	sceneSourceInput
	Library string   `json:"library,omitempty" jsonschema:"name of a configured video library; may be left out when exactly one is configured"`
	Top     int      `json:"top,omitempty" jsonschema:"older name of limit: how many files to list, 1 to 500 (default 50); stats always count every video found"`
	Status  []string `json:"status,omitempty" jsonschema:"list only files with these statuses: matched, unmatched, ambiguous or skipped; stats still count everything"`
	pageInput
}

// identifyLibrary picks the configured directory the call names, or the only one.
func identifyLibrary(c *config.Config, name string) (string, string, error) {
	dirs := c.MCP.IdentifyDirs
	if name == "" {
		if len(dirs) != 1 {
			return "", "", withCode(codeInvalidArgs, fmt.Errorf("library is required: choose one of %s", dirNames(dirs)))
		}
		name = slices.Collect(maps.Keys(dirs))[0]
	}
	dir, err := configuredDir("library", "mcp.identify_dirs", dirs, name)
	return name, dir, err
}

// registerIdentifyTool adds identify_preview. It is a dry run that writes
// nothing: no .nfo, no report, no poster.
func registerIdentifyTool(s *mcp.Server, c *config.Config, sceneDB string) {
	torrents, note := offersTorrents(c, sceneDB), ""
	if torrents {
		note = " With torrents, the metadata comes from .torrent files instead of scraped scenes, or together with them." + torrentFoldersNote(c)
	}
	addPreviewTool(s, &mcp.Tool{
		Name:        identifyPreviewTool,
		Description: "Dry-run matching the video files in one of the operator's configured libraries against scraped scenes, and show which scene each file would be matched to. Use it to see what fss identify would do; it writes nothing, no .nfo files included. The result lists file names under the library." + runItYourself("fss identify <folder of the library>", c, sceneDB) + undecidedNote + note,
		// Only performers_from reaches a server, and it is one of the torrent
		// arguments.
		Annotations: readOnlyAnnotations("Preview video identification", torrents),
	}, torrents, func(in identifyPreviewInput) identifyTorrentPreviewInput {
		return identifyTorrentPreviewInput{identifyPreviewInput: in}
	}, func(ctx context.Context, in identifyTorrentPreviewInput) (identifyPreviewResult, error) {
		limit, topOnly, err := identifyPage(in.identifyPreviewInput)
		if err != nil {
			return identifyPreviewResult{}, err
		}
		o, err := identifyPreviewOpts(c, sceneDB, in.sceneSourceInput, in.identifyTorrentInput)
		if err != nil {
			return identifyPreviewResult{}, err
		}
		name, dir, err := identifyLibrary(c, in.Library)
		if err != nil {
			return identifyPreviewResult{}, err
		}
		o.dir = dir
		res, err := identifyCore(ctx, c, o)
		if err != nil {
			return identifyPreviewResult{}, identifyPreviewError(err)
		}
		if c.MCP.HideNames {
			for i := range res.Files { // without its name a file needs an id
				res.Files[i].ID = planFileID(res.Files[i].File)
			}
		}
		return newIdentifyPreview(res, name, in.Status, in.Offset, limit, topOnly), nil
	})
}
