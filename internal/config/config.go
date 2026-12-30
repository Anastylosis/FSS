package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/adrg/xdg"
	"gopkg.in/yaml.v3"
)

type Config struct {
	Workers int    `yaml:"workers"`
	Output  string `yaml:"output"`
	OutDir  string `yaml:"out_dir"`
	// DB is the store selector: absent (nil) means "not configured", an
	// explicit empty string means "deliberately the flat store". They must
	// stay distinguishable — see DBSetting.
	DB        *string `yaml:"db"`
	Delay     int     `yaml:"delay"`
	UserAgent string  `yaml:"user_agent"`
	// Notices controls advisory `[notice]` messages that explain a situation
	// rather than report a result, such as the one-shot note that --delay
	// spaces the whole run. Absent means enabled; set
	// `notices: false` to silence them. A pointer so "absent" and "explicitly
	// false" are distinguishable.
	Notices *bool `yaml:"notices"`
	// SiteDelays overrides Delay per scraper ID (e.g. "manyvids", "pornhub").
	// Sites without an entry fall back to Delay.
	SiteDelays map[string]int `yaml:"site_delays"`
	// SiteCookies supplies a Cookie header per scraper ID, for hosts that will
	// not answer an anonymous request. See scraper.ListOpts.Cookie. Values are
	// credentials of a sort — a config holding them wants the same care as one
	// holding an api_key.
	SiteCookies map[string]string `yaml:"site_cookies"`
	// SiteLanguages requests a content language per scraper ID, overriding
	// ContentLanguage. See scraper.ListOpts.Language.
	SiteLanguages map[string]string `yaml:"site_languages"`
	// ContentLanguage is the content language to request wherever a site offers
	// a choice. Unrelated to Language, which is the help-text language.
	ContentLanguage string `yaml:"content_language"`
	// CreatorsDir is the directory of one-creator-per-file YAML definitions.
	// Empty means the conventional location beside this config. Point it at a
	// clone to use a shared set.
	CreatorsDir string           `yaml:"creators_dir"`
	Stash       StashConfig      `yaml:"stash"`
	Stashbox    []StashboxConfig `yaml:"stashbox"`
	Cove        CoveConfig       `yaml:"cove"`
	// Language selects the help-text language, e.g. "ko". Empty means English.
	// Overridden by FSS_LANG and --lang. An unrecognised value falls back to
	// English rather than failing, so a config written for a newer fss still
	// works on an older binary.
	Language string `yaml:"language"`
	// MCP configures `fss mcp`.
	MCP MCPConfig `yaml:"mcp"`

	// stashSet records that the file set stash.url or stash.api_key, which
	// Stash.URL alone cannot show because it is defaulted.
	stashSet bool
	// coveSet is stashSet for cove.url and cove.api_token.
	coveSet bool
}

// StashSetInFile reports whether the config file itself sets stash.url or
// stash.api_key, as opposed to Stash.URL holding the built-in default.
func (c *Config) StashSetInFile() bool { return c != nil && c.stashSet }

// CoveSetInFile reports whether the config file itself sets cove.url or
// cove.api_token.
func (c *Config) CoveSetInFile() bool { return c != nil && c.coveSet }

// MCPConfig holds the settings of the MCP server.
type MCPConfig struct {
	// DisabledTools lists tools the server does not register, by tool name.
	// Empty means every tool is offered.
	DisabledTools []string `yaml:"disabled_tools"`
	// Allow lists the groups of tools that change or delete things: see
	// MCPAllowGroups. Empty means none of them is registered.
	Allow []string `yaml:"allow"`
	// IdentifyDirs maps a short library name to an absolute directory that
	// identify_preview may scan. Empty means the tool is not registered.
	IdentifyDirs map[string]string `yaml:"identify_dirs"`
	// TorrentDirs maps a short name to an absolute directory of .torrent files
	// that the preview tools may read.
	TorrentDirs map[string]string `yaml:"torrent_dirs"`
	// HideNames keeps the names in the library out of every answer.
	HideNames bool `yaml:"hide_names"`
}

// The groups of mcp.allow.
const (
	MCPAllowApply       = "apply"
	MCPAllowForget      = "forget"
	MCPAllowFullScrape  = "full_scrape"
	MCPAllowMarketplace = "marketplace"
)

// MCPAllowGroups is every value mcp.allow takes.
var MCPAllowGroups = []string{MCPAllowApply, MCPAllowForget, MCPAllowFullScrape, MCPAllowMarketplace}

// Allows reports whether the operator switched a group on.
func (m MCPConfig) Allows(group string) bool { return slices.Contains(m.Allow, group) }

// CheckAllow rejects a name that is no group, so that a typo is not taken for
// a group that is on.
func (m MCPConfig) CheckAllow() error {
	for _, g := range m.Allow {
		if !slices.Contains(MCPAllowGroups, g) {
			return fmt.Errorf("mcp.allow: unknown group %q (valid: %s)", g, strings.Join(MCPAllowGroups, ", "))
		}
	}
	return nil
}

var mcpDirName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// CheckIdentifyDirs rejects a bad library name or a non-absolute directory,
// so the scanned directory never depends on where the client launched us.
func (m MCPConfig) CheckIdentifyDirs() error {
	return checkNamedDirs("mcp.identify_dirs", m.IdentifyDirs)
}

// CheckTorrentDirs is CheckIdentifyDirs for the torrent directories.
func (m MCPConfig) CheckTorrentDirs() error {
	return checkNamedDirs("mcp.torrent_dirs", m.TorrentDirs)
}

func checkNamedDirs(key string, dirs map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(dirs)) {
		if !mcpDirName.MatchString(name) {
			return fmt.Errorf("%s: name %q must match %s", key, name, mcpDirName)
		}
		if d := dirs[name]; !filepath.IsAbs(d) {
			return fmt.Errorf("%s.%s: %q must be an absolute path", key, name, d)
		}
	}
	return nil
}

type StashboxConfig struct {
	URL    string `yaml:"url"`
	APIKey string `yaml:"api_key"`
}

type StashConfig struct {
	URL            string `yaml:"url"`
	APIKey         string `yaml:"api_key"`
	Tag            string `yaml:"tag"`
	StashboxTag    string `yaml:"stashbox_tag"`
	ResolutionTags bool   `yaml:"resolution_tags"`
}

// CoveConfig configures `fss cove`. RemoteTag marks videos already linked to a
// metadata server (Cove's remote ids) that an import changed anyway.
type CoveConfig struct {
	URL            string `yaml:"url"`
	APIToken       string `yaml:"api_token"`
	Tag            string `yaml:"tag"`
	RemoteTag      string `yaml:"remote_tag"`
	ResolutionTags bool   `yaml:"resolution_tags"`
}

func defaults() *Config {
	return &Config{
		Workers: 0,
		Output:  "json",
		OutDir:  ".",
		Delay:   500,
		Stash: StashConfig{
			URL:            "http://localhost:9999",
			Tag:            "fss_import",
			StashboxTag:    "fss_stashbox_override",
			ResolutionTags: true,
		},
		Cove: CoveConfig{
			URL:            "http://localhost:5073",
			Tag:            "fss_import",
			RemoteTag:      "fss_remote_override",
			ResolutionTags: true,
		},
	}
}

// Defaults is the configuration used when no file sets a value.
func Defaults() *Config { return defaults() }

// DefaultPath returns the canonical config file path for the current platform.
// The file may not exist yet — this is where it should be created.
func DefaultPath() string {
	return filepath.Join(xdg.ConfigHome, "fss", "config.yaml")
}

// SearchPaths lists every location Load looks for the config file, in order:
// the user's config home first, then each XDG_CONFIG_DIRS entry.
func SearchPaths() []string {
	out := []string{DefaultPath()}
	for _, d := range xdg.ConfigDirs {
		out = append(out, filepath.Join(d, "fss", "config.yaml"))
	}
	return out
}

// DefaultDBPath returns the canonical SQLite database path for the current
// platform, under the XDG data directory (e.g. ~/.local/share/fss/fss.db).
func DefaultDBPath() string {
	return filepath.Join(DataDir(), "fss.db")
}

// DefaultOutDir is the export folder `config init --db` writes: next to the
// default database.
func DefaultOutDir() string {
	return filepath.Join(filepath.Dir(DefaultDBPath()), "export")
}

// DataDir is where fss keeps its own data on this platform: the XDG data
// directory (~/.local/share/fss, ~/Library/Application Support/fss,
// %LOCALAPPDATA%\fss). It holds the default database and fss forget's trash.
func DataDir() string {
	return filepath.Join(xdg.DataHome, "fss")
}

// CreatorsPath returns the configured creators directory, or "" to let the
// creators package use its conventional location. Safe on a nil Config.
func (c *Config) CreatorsPath() string {
	if c == nil {
		return ""
	}
	return c.CreatorsDir
}

// DBRef is a helper for building a Config with a literal `db:` value, since the
// field is a pointer.
func DBRef(v string) *string { return &v }

// DBSetting returns the configured `db:` value and whether the key was present
// at all.
//
// The distinction matters because a bare `--db` means "the configured
// database", which has to tell "no database configured" from "configured as
// none" (`db: ""`, the explicit choice of the flat store). A nil pointer keeps
// them apart. The plan to make SQLite the default was retired; the flat store
// stays the default.
func (c *Config) DBSetting() (value string, set bool) {
	if c == nil || c.DB == nil {
		return "", false
	}
	return *c.DB, true
}

// ResolveDBPath interprets the db config value: empty means no database,
// "default" or "true" means DefaultDBPath(), anything else is a literal path
// (absolute, or relative to the working directory).
func ResolveDBPath(raw string) string {
	switch raw {
	case "":
		return ""
	case "default", "true":
		return DefaultDBPath()
	default:
		return raw
	}
}

// windowsPathRe matches double-quoted YAML values that look like Windows
// absolute paths (drive letter followed by :\). YAML treats backslashes as
// escape characters inside double-quoted strings, so "C:\Users" fails
// because \U is parsed as a Unicode escape. We replace \ with / before
// decoding — Go's filepath functions accept forward slashes on all platforms.
var windowsPathRe = regexp.MustCompile(`"([A-Za-z]:\\[^"]*)"`)

func sanitizeWindowsPaths(data []byte) []byte {
	return windowsPathRe.ReplaceAllFunc(data, func(match []byte) []byte {
		// "C:\\Users" is escaped as YAML wants it: one separator, not two.
		s := strings.ReplaceAll(string(match), `\\`, "/")
		return []byte(strings.ReplaceAll(s, `\`, "/"))
	})
}

const maxConfigBytes = 1 << 20 // 1 MB

// Load reads the config file from the XDG config directory.
// If no file exists, defaults are returned without error.
func Load() (*Config, error) {
	path, err := xdg.SearchConfigFile("fss/config.yaml")
	if err != nil {
		// No config file found — use defaults.
		return defaults(), nil
	}

	return LoadFile(path)
}

// LoadFile reads one config file the way Load does.
func LoadFile(path string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("opening config %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	if runtime.GOOS != "windows" {
		if info, err := f.Stat(); err == nil && info.Mode().Perm()&0o077 != 0 {
			log.Printf("warning: %s is readable by other users (mode %04o); consider chmod 600", path, info.Mode().Perm())
		}
	}

	raw, err := ReadLimited(f, path)
	if err != nil {
		return nil, err
	}
	return decode(raw, path, true)
}

// ReadLimited reads a config file's bytes, refusing one over the size limit.
func ReadLimited(r io.Reader, path string) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxConfigBytes+1))
	if err != nil {
		return nil, fmt.Errorf("reading config %s: %w", path, err)
	}
	if len(raw) > maxConfigBytes {
		return nil, fmt.Errorf("config %s exceeds %d bytes", path, maxConfigBytes)
	}
	return raw, nil
}

// Parse decodes and validates config bytes without warning about unknown
// keys; path only labels errors.
func Parse(raw []byte, path string) (*Config, error) {
	return decode(raw, path, false)
}

func decode(raw []byte, path string, warn bool) (*Config, error) {
	cfg := defaults()
	raw = sanitizeWindowsPaths(raw)

	if err := yaml.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("parsing config %s: %w", path, err)
	}
	var probe struct {
		Stash struct {
			URL    *string `yaml:"url"`
			APIKey *string `yaml:"api_key"`
		} `yaml:"stash"`
		Cove struct {
			URL      *string `yaml:"url"`
			APIToken *string `yaml:"api_token"`
		} `yaml:"cove"`
	}
	if yaml.Unmarshal(raw, &probe) == nil {
		cfg.stashSet = probe.Stash.URL != nil || probe.Stash.APIKey != nil
		cfg.coveSet = probe.Cove.URL != nil || probe.Cove.APIToken != nil
	}
	if warn {
		warnUnknownConfigKeys(raw, path)
	}

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}

	return cfg, nil
}

// LanguagePref returns the `language:` setting, or "" if there is no config
// file, it cannot be read, or it does not parse. Best-effort by design: a
// broken config must still let `fss --help` work.
func LanguagePref() string {
	path, err := xdg.SearchConfigFile("fss/config.yaml")
	if err != nil {
		return ""
	}

	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()

	raw, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil || len(raw) > maxConfigBytes {
		return ""
	}

	raw = sanitizeWindowsPaths(raw)

	var probe struct {
		Language string `yaml:"language"`
	}
	if err := yaml.Unmarshal(raw, &probe); err != nil {
		return ""
	}
	return probe.Language
}

// warnUnknownConfigKeys reports keys the Config struct does not recognise.
//
// A typo like `dealy: 800` is otherwise completely silent: yaml.Unmarshal
// ignores unknown fields, so the setting appears to have been accepted while
// the default stays in force. This warns rather than failing, because a config
// that has worked for months should not suddenly become a hard error — an
// unknown key may also be a setting from a newer version.
func warnUnknownConfigKeys(raw []byte, path string) {
	var probe Config
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)

	for {
		err := dec.Decode(&probe)
		if err == nil {
			continue
		}
		if errors.Is(err, io.EOF) {
			return
		}
		// KnownFields turns unknown keys into a type error listing each one.
		// Any other parse failure was already reported by the real Unmarshal
		// above, so it is not worth repeating here.
		if strings.Contains(err.Error(), "field") {
			log.Printf("warning: %s: %v (unknown settings are ignored)", path, err)
		}
		return
	}
}

func (c *Config) Validate() error {
	if c.Workers < 0 {
		return fmt.Errorf("workers must be non-negative, got %d", c.Workers)
	}
	if c.Delay < 0 {
		return fmt.Errorf("delay must be non-negative, got %d", c.Delay)
	}
	for name, d := range c.SiteDelays {
		if d < 0 {
			return fmt.Errorf("site_delays[%s] must be non-negative, got %d", name, d)
		}
	}
	for name, v := range c.SiteCookies {
		if strings.ContainsAny(v, "\r\n") {
			return fmt.Errorf("site_cookies[%s] must not contain a newline", name)
		}
	}
	if c.Output != "" {
		for _, f := range strings.Split(c.Output, ",") {
			f = strings.TrimSpace(f)
			if f != "" && f != "json" && f != "csv" {
				return fmt.Errorf("unknown output format %q (valid: json, csv)", f)
			}
		}
	}
	return nil
}
