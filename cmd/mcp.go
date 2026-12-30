package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
)

var mcpCmd = &cobra.Command{
	Use:   "mcp",
	Short: "Run an MCP server over stdio so AI clients can use fss",
	Long: `Run a Model Context Protocol server on stdin/stdout, for clients that cannot run
a shell (Claude desktop, ChatGPT desktop, Cursor). It exposes read-only tools
(check_url, detect_platform, list_scrapers, list_studios, list_creators,
find_scenes, compare_creator, doctor, version, stash_unmatched, cove_unmatched,
stash_import_preview, cove_import_preview, catalog_gaps, catalog_date_check,
find_stores, and identify_preview when a video library is configured),
test_scraper, which runs a scraper for a few scenes and saves nothing, and
scrape, which only adds or updates scenes, one scrape at a time. Unless mcp.allow
in the config names a group, nothing that deletes data or writes to Stash or
Cove is exposed.

The group apply adds identify_apply, stash_import_apply, cove_import_apply,
stash_revert_preview, stash_revert, cove_revert_preview and cove_revert. The
group forget adds forget_preview, forget_studios, list_forgotten and
restore_studio. These change or remove existing data only as a preview listed it
before, and once. The group full_scrape lets scrape run full and refresh scrapes,
which can delete stored scenes or mark them as removed. The group marketplace
adds marketplace_preview and marketplace_scrape for every creator of a
marketplace.

A scrape can run in the background: job_status shows how it goes and stop_job
ends it, and so can the tools of these groups. When the client closes the
server, running scrapes are stopped and what they collected is saved.

stdout carries only the protocol; diagnostics go to stderr. Configuration is
read once at start-up, exactly as for the other commands.

The scene tools read the JSON files in out_dir. Pass --db to read the SQLite
store instead: bare --db means the configured database, --db <file> that file.
It is the operator's choice at registration time; a configured db: alone
changes nothing, and the client cannot pick a source.

A cloud assistant sends what it sees to its provider. With --hide-names (or
mcp.hide_names in the config) the names in your library stay here: answers have
ids, statuses and counts, but no file names, paths, titles, people or studios of
your videos, and no filters that search them. The tools that import, write .nfo
files or undo imports are then not offered, even with the group apply, because
their previews no longer show what would change.`,
	Args: cobra.NoArgs,
	RunE: runMCP,
}

func init() {
	addMCPFlags(mcpCmd)
	rootCmd.AddCommand(mcpCmd)
}

func addMCPFlags(cmd *cobra.Command) {
	cmd.Flags().String("db", "", "serve the scene tools from the SQLite store instead of JSON in out_dir (no value = the configured db, or the default location; the file must already exist)")
	cmd.Flags().Lookup("db").NoOptDefVal = "default"
	cmd.Flags().Bool("hide-names", false, "leave the names in your library (file names, paths, titles, people, studios) out of every answer; also mcp.hide_names in the config")
}

// mcpConfig is c with what the flags of fss mcp switch on.
func mcpConfig(cmd *cobra.Command, c *config.Config) *config.Config {
	out := *c
	if hide, _ := cmd.Flags().GetBool("hide-names"); hide {
		out.MCP.HideNames = true
	}
	return &out
}

// hiddenApplyNotice says at start-up which tools two settings together leave
// out, or is "".
func hiddenApplyNotice(c *config.Config) string {
	if !c.MCP.HideNames || !c.MCP.Allows(config.MCPAllowApply) {
		return ""
	}
	var out []string
	for _, tool := range mcpToolNames {
		if r := hideRulesOf(tool); r != nil && r.notOffered {
			out = append(out, tool)
		}
	}
	return "notice: names are hidden (mcp.hide_names or --hide-names), so " + strings.Join(out, ", ") +
		" are not offered, although mcp.allow has apply: nobody can agree to a preview that does not show what it changes\n"
}

// mcpSceneDB resolves --db once at start-up. "" keeps the JSON source; a path
// must already exist, so a typo fails here and never creates a database.
func mcpSceneDB(cmd *cobra.Command, c *config.Config) (string, error) {
	if !cmd.Flags().Changed("db") {
		return "", nil
	}
	v, _ := cmd.Flags().GetString("db")
	path := dbPathFor(c, &v)
	if path == "" {
		return "", nil
	}
	if err := requireExistingDB(path); err != nil {
		return "", err
	}
	return path, nil
}

func runMCP(cmd *cobra.Command, _ []string) error {
	c := mcpConfig(cmd, cfg)
	if err := checkMCPToolNames(c); err != nil {
		return err
	}
	if err := checkMCPSettings(c); err != nil {
		return err
	}
	sceneDB, err := mcpSceneDB(cmd, c)
	if err != nil {
		return err
	}
	_, _ = io.WriteString(cmd.ErrOrStderr(), hiddenApplyNotice(c))
	// A client that died takes stdout and stderr with it. Writing to them must
	// not kill the process before a running scrape is saved.
	ignoreSIGPIPE()
	sigs := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		sigs = append(sigs, syscall.SIGHUP)
	}
	ctx, stop := signal.NotifyContext(cmdContext(cmd), sigs...)
	defer stop()
	jobs := newJobRegistry()
	err = serveMCP(ctx, newMCPServerJobs(c, sceneDB, jobs), jobs, os.Stdin, os.Stdout, mcpStopWait)
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// newMCPServer builds the server without connecting it, so tests can drive it
// over an in-memory transport. The scrape tool is added by a separate
// registration call below registerReadTools.
func newMCPServer(c *config.Config) *mcp.Server { return newMCPServerDB(c, "") }

// newMCPServerDB is newMCPServer with the scene tools reading the database at
// sceneDB; "" keeps the JSON files in out_dir.
func newMCPServerDB(c *config.Config, sceneDB string) *mcp.Server {
	return newMCPServerJobs(c, sceneDB, newJobRegistry())
}

// newMCPServerJobs is newMCPServerDB with the registry its background jobs go
// to; whoever runs the server closes it.
func newMCPServerJobs(c *config.Config, sceneDB string, jobs *jobRegistry) *mcp.Server {
	version := buildVersion
	if version == "" {
		version = "dev"
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "fss", Title: "FullStudioScraper", Version: version}, nil)
	registerReadTools(s, c, sceneDB)
	registerScrapeTool(s, c, jobs)
	registerTestScraperTool(s, c)
	if len(c.MCP.IdentifyDirs) > 0 {
		registerIdentifyTool(s, c, sceneDB)
	}
	if offersMarketplace(c) {
		registerMarketplaceTools(s, c, jobs)
	}
	registerChangeTools(s, c, sceneDB, jobs)
	s.RemoveTools(c.MCP.DisabledTools...)
	if slices.Contains(c.MCP.DisabledTools, "scrape") && !offersMarketplace(c) && !changesAnything(c) {
		s.RemoveTools(jobStatusTool, stopJobTool)
	}
	s.AddReceivingMiddleware(jobs.endCalls, limitPreviews())
	newMCPGate(c, sceneDB).install(s)
	return s
}

// mcpToolError is the error a tool handler returns for a failed core. The SDK
// turns it into an isError result, never a protocol error, and the text is the
// jsonError object so agents can branch on code, reason and httpStatus.
func mcpToolError(err error) error {
	if err == nil {
		return nil
	}
	return &toolError{je: toJSONError(err), err: err}
}

type toolError struct {
	je  *jsonError
	err error
}

func (e *toolError) Error() string {
	b, mErr := json.Marshal(e.je)
	if mErr != nil {
		return e.err.Error()
	}
	return string(b)
}

func (e *toolError) Unwrap() error { return e.err }
