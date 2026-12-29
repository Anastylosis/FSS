package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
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
scrape, which only adds or updates scenes, one scrape at a time. Nothing that
deletes data or writes to Stash or Cove is exposed.

stdout carries only the protocol; diagnostics go to stderr. Configuration is
read once at start-up, exactly as for the other commands.

The scene tools read the JSON files in out_dir. Pass --db to read the SQLite
store instead: bare --db means the configured database, --db <file> that file.
It is the operator's choice at registration time; a configured db: alone
changes nothing, and the client cannot pick a source.`,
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
	if err := checkMCPToolNames(cfg); err != nil {
		return err
	}
	if err := checkMCPDirs(cfg); err != nil {
		return err
	}
	sceneDB, err := mcpSceneDB(cmd, cfg)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(cmdContext(cmd), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err = newMCPServerDB(cfg, sceneDB).Run(ctx, &mcp.StdioTransport{})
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
	version := buildVersion
	if version == "" {
		version = "dev"
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "fss", Title: "FullStudioScraper", Version: version}, nil)
	registerReadTools(s, c, sceneDB)
	registerScrapeTool(s, c)
	registerTestScraperTool(s, c)
	if len(c.MCP.IdentifyDirs) > 0 {
		registerIdentifyTool(s, c, sceneDB)
	}
	s.RemoveTools(c.MCP.DisabledTools...)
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
