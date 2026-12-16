package cmd

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/i18n"
	"github.com/Anastylosis/FSS/internal/i18n/cobrai18n"
	"github.com/Anastylosis/FSS/scraper"
)

var cfg *config.Config

var rootCmd = &cobra.Command{
	Use:           "fss",
	Short:         "FullStudioScraper — scrape all scenes and metadata from a studio URL",
	SilenceErrors: true,
	PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
		// Args and flags parsed: from here an error is a runtime failure, not
		// a usage mistake, so do not append the flag list.
		cmd.SilenceUsage = true
		verbose, _ := cmd.Flags().GetCount("debug")
		scraper.SetVerbose(verbose)
		if err := checkFormatFlag(cmd); err != nil {
			return err
		}

		if skipsConfig(cmd) {
			return nil
		}
		var err error
		cfg, err = config.Load()
		if err != nil {
			return withCode(codeConfig, err)
		}
		httpx.SetDefaultUA(cfg.UserAgent)
		return nil
	},
}

// skipsConfig matches on the command's full path, not its bare name, so a future
// subcommand called "init" or "path" elsewhere still gets a config.
func skipsConfig(cmd *cobra.Command) bool {
	switch cmd.CommandPath() {
	case "fss version", "fss list-scrapers", "fss config init", "fss config path", "fss config set", "fss config get":
		return true
	}
	return strings.HasPrefix(cmd.CommandPath(), "fss completion")
}

func init() {
	rootCmd.PersistentFlags().CountP("debug", "d", "increase debug verbosity (repeat for more: -d, -dd, -ddd)")
	// Value is never read via GetString — see the langFromArgs pre-scan in i18n.go.
	rootCmd.PersistentFlags().String("lang", "", "help language code, e.g. ko (see docs/translations.md)")
}

var buildVersion, buildCommit, buildDate, buildChannel string

// SetVersion is called from main with values injected by -ldflags at build time.
// channel names how the binary was shipped (see versionLine); it is empty for a
// build that did not say.
func SetVersion(version, commit, date, channel string) {
	buildVersion = version
	buildCommit = commit
	buildDate = date
	buildChannel = channel
	rootCmd.Version = versionLine(version, commit, date, channel)
}

// warnsUnknownLanguage reports whether an explicitly requested tag should
// produce the "unknown language" warning: it named something other than English
// (in any region) and no catalog matched.
func warnsUnknownLanguage(tag string, explicit bool, resolved string) bool {
	if !explicit || resolved != i18n.SourceLanguage {
		return false
	}
	base, _, _ := strings.Cut(i18n.Normalize(tag), "_")
	return base != i18n.SourceLanguage
}

// writeRootError prints the final error line with URL query strings masked,
// the rule JSON mode applies through toJSONError.
func writeRootError(w io.Writer, err error) {
	_, _ = fmt.Fprintf(w, "Error: %v\n", httpx.RedactError(err))
}

// Execute runs the root command and exits non-zero on failure.
func Execute() {
	tag, explicit := resolveLanguage()
	resolved := i18n.SetLanguage(tag)
	if warnsUnknownLanguage(tag, explicit, resolved) {
		fmt.Fprintf(os.Stderr, "unknown language %q; using English (available: %s)\n",
			tag, strings.Join(i18n.Available(), ", "))
	}
	cobrai18n.Localize(rootCmd) // restore func deliberately dropped: one Execute per process
	if err := rootCmd.Execute(); err != nil {
		if !isReported(err) {
			if jsonFromArgs(os.Args[1:]) {
				writePreRunEnvelope(os.Stdout, errorCommandName(rootCmd, os.Args[1:]), classifyPreRun(err))
			}
			writeRootError(os.Stderr, err)
		}
		os.Exit(exitCodeOf(err))
	}
}
