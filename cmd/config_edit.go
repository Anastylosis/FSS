package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/adrg/xdg"
	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
)

var configSetCmd = &cobra.Command{
	Use:   "set <key> [value]",
	Short: "Change one setting in the config file, keeping everything else as written",
	Long: `Change one top-level setting in the config file in use: db, delay, out_dir or output.

Only that key's line is rewritten (or the key is added at the end); comments,
order and every other setting stay exactly as they are. A value written in a
form that cannot be edited safely on one line is refused and the file is left
alone. The result is checked with the same reader fss uses before it replaces
the file.

  fss config set db default       # turn the database on, default location
  fss config set db ""            # database off on purpose: flat files only
  fss config set db --unset       # remove the key: fss decides
  fss config set delay 750
  fss config set out_dir /home/you/fss-export   # absolute path only
  fss config set output json,csv`,
	Args: cobra.RangeArgs(1, 2),
	RunE: runConfigSet,
}

var configGetCmd = &cobra.Command{
	Use:   "get [key]",
	Short: "Print settings as fss reads them: db, delay, output and out_dir",
	Args:  cobra.MaximumNArgs(1),
	RunE:  runConfigGet,
}

func init() {
	configCmd.AddCommand(configSetCmd, configGetCmd)
	configSetCmd.Flags().Bool("unset", false, "remove the key instead of setting it")
	addFormatFlag(configSetCmd)
	addFormatFlag(configGetCmd)
}

type configSetResult struct {
	Path     string `json:"path"`
	Key      string `json:"key"`
	Value    any    `json:"value"`
	Previous any    `json:"previous"`
}

func runConfigSet(cmd *cobra.Command, args []string) error {
	unset, _ := cmd.Flags().GetBool("unset")
	res, err := configSetCore(args, unset)
	if jsonMode(cmd) {
		if err != nil {
			return emitJSON(cmd, nil, err)
		}
		return emitJSON(cmd, res, nil)
	}
	if err != nil {
		return err
	}
	if unset {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Removed %s from %s\n", res.Key, res.Path)
	} else {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Set %s in %s\n", res.Key, res.Path)
	}
	return nil
}

func configSetCore(args []string, unset bool) (configSetResult, error) {
	key, value := args[0], ""
	switch {
	case unset && len(args) == 2:
		return configSetResult{}, withCode(codeInvalidArgs, errors.New("--unset takes no value"))
	case !unset && len(args) != 2:
		return configSetResult{}, withCode(codeInvalidArgs, fmt.Errorf("%s needs a value (pass \"\" for an empty one, or --unset to remove it)", key))
	case !unset:
		value = args[1]
	}
	if _, err := config.SetKey(nil, key, value, unset); err != nil {
		return configSetResult{}, editError(err)
	}
	found, err := xdg.SearchConfigFile("fss/config.yaml")
	if err != nil {
		return configSetResult{}, withReason(codeConfig, "missing", fmt.Errorf("there is no config file yet; create one with `fss config init`"))
	}
	// A symlinked config (dotfile managers) is edited at its target, so the link survives.
	path, err := filepath.EvalSymlinks(found)
	if err != nil {
		return configSetResult{}, withCode(codeConfig, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return configSetResult{}, withCode(codeConfig, err)
	}
	f, err := os.Open(path)
	if err != nil {
		return configSetResult{}, withCode(codeConfig, fmt.Errorf("opening config %s: %w", path, err))
	}
	before, err := config.ReadLimited(f, path)
	_ = f.Close()
	if err != nil {
		return configSetResult{}, withCode(codeConfig, err)
	}
	after, err := config.SetKey(before, key, value, unset)
	if err != nil {
		return configSetResult{}, editError(err)
	}
	old, err := config.Parse(before, path)
	if err != nil {
		reason := config.EditUnreadable
		if strings.Contains(err.Error(), "already defined") {
			reason = config.EditDuplicateKey
		}
		return configSetResult{}, withReason(codeConfig, reason, fmt.Errorf("the config file cannot be read, so it was not changed: %w", err))
	}
	next, err := config.VerifyEdit(before, after, path, key, value, unset)
	if err != nil {
		return configSetResult{}, editError(err)
	}
	res := configSetResult{Path: found, Key: key, Value: settingValue(next, key, after), Previous: settingValue(old, key, before)}
	if bytes.Equal(before, after) {
		return res, nil
	}
	if err := writeFileAtomic(path, after, info.Mode().Perm()); err != nil {
		return configSetResult{}, withCode(codeConfig, fmt.Errorf("writing config %s: %w", path, err))
	}
	return res, nil
}

// settingValue is a key's value as JSON reports it: null when the key is not
// in raw, a number for delay, a string otherwise.
func settingValue(c *config.Config, key string, raw []byte) any {
	if !config.TopKeys(raw)[key] {
		return nil
	}
	return effective(c, key)
}

func effective(c *config.Config, key string) any {
	switch key {
	case "db":
		v, _ := c.DBSetting()
		return v
	case "delay":
		return c.Delay
	case "output":
		return c.Output
	case "out_dir":
		return c.OutDir
	}
	return nil
}

func editError(err error) error {
	var ee *config.EditError
	if !errors.As(err, &ee) {
		return withCode(codeConfig, err)
	}
	code := codeConfig
	if ee.Reason == config.EditUnknownKey || ee.Reason == config.EditInvalidValue {
		code = codeInvalidArgs
	}
	return withReason(code, ee.Reason, err)
}

type configValue struct {
	Set   bool `json:"set"`
	Value any  `json:"value"`
}

type configGetResult struct {
	Path   string                 `json:"path"`
	Exists bool                   `json:"exists"`
	Values map[string]configValue `json:"values"`
	// Database is where `fss scrape` writes: "" for the flat store.
	Database        string `json:"database"`
	DatabaseExists  bool   `json:"databaseExists"`
	DefaultDatabase string `json:"defaultDatabase"`
	// DefaultOutDir is the export folder `config init --db` would write.
	DefaultOutDir string `json:"defaultOutDir"`
}

var configGetKeys = []string{"db", "delay", "output", "out_dir"}

func runConfigGet(cmd *cobra.Command, args []string) error {
	if len(args) == 1 && !slices.Contains(configGetKeys, args[0]) {
		err := withCode(codeInvalidArgs, fmt.Errorf("%q is not one of %s", args[0], strings.Join(configGetKeys, ", ")))
		if jsonMode(cmd) {
			return emitJSON(cmd, nil, err)
		}
		return err
	}
	res, err := configGetCore()
	if jsonMode(cmd) {
		if err != nil {
			return emitJSON(cmd, res, err)
		}
		return emitJSON(cmd, res, nil)
	}
	if err != nil {
		return err
	}
	keys := configGetKeys
	if len(args) == 1 {
		v := res.Values[args[0]]
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), configText(v.Value))
		return nil
	}
	for _, k := range keys {
		v := res.Values[k]
		note := ""
		if !v.Set {
			note = "  (default)"
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s: %s%s\n", k, configText(v.Value), note)
	}
	return nil
}

func configText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case int:
		return strconv.Itoa(x)
	case string:
		return x
	}
	return fmt.Sprint(v)
}

// configGetCore reads the file the way every command does. An unreadable file
// is an error, with path and exists still filled in.
func configGetCore() (configGetResult, error) {
	cp := configPathCore()
	res := configGetResult{Path: cp.Path, Exists: cp.Exists, DefaultDatabase: config.DefaultDBPath(), DefaultOutDir: config.DefaultOutDir()}
	c, raw := config.Defaults(), []byte(nil)
	if cp.Exists {
		f, err := os.Open(cp.Path)
		if err != nil {
			return res, withCode(codeConfig, fmt.Errorf("opening config %s: %w", cp.Path, err))
		}
		raw, err = config.ReadLimited(f, cp.Path)
		_ = f.Close()
		if err != nil {
			return res, withCode(codeConfig, err)
		}
		if c, err = config.Parse(raw, cp.Path); err != nil {
			return res, withCode(codeConfig, err)
		}
	}
	set := config.TopKeys(raw)
	res.Values = map[string]configValue{}
	for _, k := range configGetKeys {
		res.Values[k] = configValue{Set: set[k], Value: effective(c, k)}
	}
	db, _ := c.DBSetting()
	res.Database = config.ResolveDBPath(db)
	if res.Database != "" {
		res.DatabaseExists = !dbMissing(res.Database)
	}
	return res, nil
}
