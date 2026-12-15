package cmd

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/adrg/xdg"
	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
)

var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Manage FSS configuration",
}

var configInitCmd = &cobra.Command{
	Use:   "init",
	Short: "Create a default config file",
	RunE:  runConfigInit,
}

var configPathCmd = &cobra.Command{
	Use:   "path",
	Short: "Print the config file path",
	RunE:  runConfigPath,
}

type configPathResult struct {
	// Path is the file in use, or where `config init` would create it.
	Path     string   `json:"path"`
	Exists   bool     `json:"exists"`
	Searched []string `json:"searched"`
}

func configPathCore() configPathResult {
	active, _ := xdg.SearchConfigFile("fss/config.yaml")
	res := configPathResult{Path: active, Exists: active != "", Searched: config.SearchPaths()}
	if !res.Exists {
		res.Path = config.DefaultPath()
	}
	return res
}

func runConfigPath(cmd *cobra.Command, _ []string) error {
	res := configPathCore()
	if jsonMode(cmd) {
		return emitJSON(cmd, res, nil)
	}
	for _, p := range res.Searched {
		if res.Exists && p == res.Path {
			p += "  (in use)"
		}
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), p)
	}
	return nil
}

func init() {
	rootCmd.AddCommand(configCmd)
	configCmd.AddCommand(configInitCmd)
	configCmd.AddCommand(configPathCmd)
	addFormatFlag(configPathCmd)
	configInitCmd.Flags().String("db", "", "turn the SQLite database on in the new file (no value = the default location, or pass a path)")
	configInitCmd.Flags().Lookup("db").NoOptDefVal = "default"
	addFormatFlag(configInitCmd)
}

//go:embed config_default.yaml
var defaultConfig string

type configInitResult struct {
	Path    string `json:"path"`
	Created bool   `json:"created"`
	DB      string `json:"db"`
	// OutDir is the out_dir written: "" when none was.
	OutDir string `json:"outDir"`
}

func runConfigInit(cmd *cobra.Command, _ []string) error {
	body := defaultConfig
	res := configInitResult{Path: config.DefaultPath()}
	var err error
	if cmd.Flags().Changed("db") {
		res.DB, _ = cmd.Flags().GetString("db")
		body, err = withDBSet(body, res.DB)
		if err == nil {
			res.OutDir = config.DefaultOutDir()
			body, err = withOutDirSet(body, res.OutDir)
		}
	}
	if err == nil {
		err = createConfigFile(res.Path, []byte(body))
	}
	res.Created = err == nil
	if jsonMode(cmd) {
		return emitJSON(cmd, res, err)
	}
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Created %s\n", res.Path)
	if res.OutDir != "" {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Studio files go to %s\n", res.OutDir)
	}
	return nil
}

func withDBSet(body, db string) (string, error) {
	out, err := config.SetKey([]byte(body), "db", db, false)
	if err != nil {
		return "", editError(err)
	}
	if _, err := config.VerifyEdit([]byte(body), out, "the new config", "db", db, false); err != nil {
		return "", editError(err)
	}
	return string(out), nil
}

// withOutDirSet adds out_dir unless the config already has one, even ".".
// The folder is not created: fss makes it when it first writes there.
func withOutDirSet(body, dir string) (string, error) {
	if config.TopKeys([]byte(body))["out_dir"] {
		return body, nil
	}
	out, err := config.SetOutDir([]byte(body), dir)
	if err != nil {
		return "", editError(err)
	}
	if _, err := config.VerifyEdit([]byte(body), out, "the new config", "out_dir", dir, false); err != nil {
		return "", editError(err)
	}
	return string(out), nil
}

// createConfigFile writes a new file without ever replacing one: an
// interrupted write leaves no partial config behind.
func createConfigFile(path string, body []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating config directory: %w", err)
	}
	// Removing an empty config is only safe while no other init can be
	// between its own check and write; without the lock an empty file stays.
	unlock, locked := lockConfigInit(path + ".lock")
	defer unlock()
	if empty, err := emptyFile(path); err == nil {
		if !empty || !locked {
			return withReason(codeConfig, "exists", fmt.Errorf("config already exists at %s", path))
		}
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("replacing the empty config: %w", err)
		}
	}
	if err := writeDurableNew(path, body, time.Time{}); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return withReason(codeConfig, "exists", fmt.Errorf("config already exists at %s", path))
		}
		return fmt.Errorf("writing config: %w", err)
	}
	return nil
}

// lockConfigInit is a seam: tests make it fail as on a filesystem without
// locks.
var lockConfigInit = func(path string) (func(), bool) {
	l, err := store.LockFile(context.Background(), path, "")
	if err != nil {
		return func() {}, false
	}
	return func() { _ = l.Close() }, true
}
