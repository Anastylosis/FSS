// Package cmd implements the fss command-line interface: the cobra command
// tree, flag wiring, and config resolution. It is the CLI entry point, not a
// library surface — external consumers should import the public packages
// listed in docs/library.md instead.
package cmd

import (
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/retired"
	"github.com/Anastylosis/FSS/scraper"
)

var checkCmd = &cobra.Command{
	Use:   "check <url>",
	Short: "Check whether a URL is supported and show the matching scraper",
	Long: `Check whether a URL is supported and show the matching scraper.

With --canary, also run the scraper against the site for a few scenes and
report how many of them carry each field. Nothing is saved.`,
	Args: cobra.ExactArgs(1),
	RunE: runCheck,
}

func init() {
	addFormatFlag(checkCmd)
	checkCmd.Flags().Bool("canary", false, "scrape a few scenes with the real scraper and report fill rates and failures; saves nothing")
	checkCmd.Flags().IntP("scenes", "n", 20, "with --canary, stop after this many scenes")
	rootCmd.AddCommand(checkCmd)
}

type checkResult struct {
	URL               string        `json:"url"`
	Supported         bool          `json:"supported"`
	Scraper           string        `json:"scraper,omitempty"`
	Patterns          []string      `json:"patterns,omitempty"`
	RequestSupportURL string        `json:"requestSupportUrl,omitempty"`
	Retired           *retiredJSON  `json:"retired,omitempty"`
	Canary            *canaryResult `json:"canary,omitempty"`
}

type retiredJSON struct {
	Name   string `json:"name"`
	Date   string `json:"date"`
	Reason string `json:"reason"`
}

func retiredFor(rawURL string) *retiredJSON {
	s, ok := retired.Lookup(rawURL)
	if !ok {
		return nil
	}
	return &retiredJSON{Name: s.Name, Date: s.Date, Reason: s.Reason}
}

func (r *retiredJSON) String() string {
	return fmt.Sprintf("%s was retired on %s: %s", r.Name, r.Date, r.Reason)
}

func newScraperIssueURL(siteURL string) string {
	q := url.Values{}
	q.Set("template", "new_scraper.yml")
	q.Set("url", siteURL)
	return "https://github.com/Anastylosis/FSS/issues/new?" + q.Encode()
}

func checkCore(rawURL string) checkResult {
	rawURL = normalizeInputURL(rawURL)
	res := checkResult{URL: rawURL}
	s, err := scraper.ForURL(rawURL)
	if err != nil {
		if res.Retired = retiredFor(rawURL); res.Retired == nil {
			res.RequestSupportURL = newScraperIssueURL(rawURL)
		}
		return res
	}
	res.Supported = true
	res.Scraper, res.Patterns = s.ID(), s.Patterns()
	return res
}

func runCheck(cmd *cobra.Command, args []string) error {
	if canary, _ := cmd.Flags().GetBool("canary"); canary {
		return runCanary(cmd, args[0])
	}
	if cmd.Flags().Changed("scenes") {
		return withCode(codeInvalidArgs, fmt.Errorf("-n/--scenes needs --canary"))
	}
	res := checkCore(args[0])
	if jsonMode(cmd) {
		return emitJSON(cmd, res, nil)
	}
	w := cmd.OutOrStdout()
	if res.Retired != nil {
		_, _ = fmt.Fprintf(w, "Not supported: %s\n\n%s.\n", res.URL, res.Retired)
		return nil
	}
	if !res.Supported {
		_, _ = fmt.Fprintf(w, "Not supported: %s\n", res.URL)
		_, _ = fmt.Fprintf(w, "\nRequest support: %s\n", res.RequestSupportURL)
		return nil
	}

	_, _ = fmt.Fprintf(w, "Scraper:  %s\n", res.Scraper)
	_, _ = fmt.Fprintf(w, "Patterns: %s\n", strings.Join(res.Patterns, ", "))
	return nil
}

func runCanary(cmd *cobra.Command, rawURL string) error {
	ctx, stop := signal.NotifyContext(cmdContext(cmd), os.Interrupt, syscall.SIGTERM)
	defer stop()
	n, _ := cmd.Flags().GetInt("scenes")
	res, err := canaryCore(ctx, cfg, canaryOpts{url: rawURL, scenes: n})
	if jsonMode(cmd) {
		return emitJSON(cmd, res, err)
	}
	if res.Canary != nil {
		printCanary(cmd.OutOrStdout(), res)
	}
	return err
}
