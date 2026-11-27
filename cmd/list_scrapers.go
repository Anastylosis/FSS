package cmd

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/scraper"
)

var listScrapersMarkdown bool

var listScrapersCmd = &cobra.Command{
	Use:   "list-scrapers",
	Short: "List all registered scrapers and their URL patterns",
	RunE:  runListScrapers,
}

func init() {
	listScrapersCmd.Flags().BoolVar(&listScrapersMarkdown, "markdown", false, "output a markdown table")
	listScrapersCmd.Flags().String("match", "", "only scrapers for this URL or domain (contains \".\" or \"://\"), else whose ID contains the text")
	addFormatFlag(listScrapersCmd)
	listScrapersCmd.MarkFlagsMutuallyExclusive("markdown", "format")
	rootCmd.AddCommand(listScrapersCmd)
}

type scraperInfo struct {
	ID        string   `json:"id"`
	Patterns  []string `json:"patterns"`
	Languages []string `json:"languages,omitempty"`
}

type listScrapersOpts struct{ match string }

type listScrapersResult struct {
	Count    int           `json:"count"`
	Scrapers []scraperInfo `json:"scrapers"`
}

func listScrapersOptsFrom(cmd *cobra.Command) listScrapersOpts {
	if cmd == nil {
		return listScrapersOpts{}
	}
	m, _ := cmd.Flags().GetString("match")
	return listScrapersOpts{match: m}
}

// scraperMatcher builds the --match predicate: a URL or domain when the text
// has "." or "://", else a case-insensitive ID substring.
func scraperMatcher(match string) func(scraper.StudioScraper) bool {
	match = strings.TrimSpace(match)
	switch {
	case match == "":
		return func(scraper.StudioScraper) bool { return true }
	case strings.Contains(match, ".") || strings.Contains(match, "://"):
		u := normalizeInputURL(match)
		host := ""
		bare := false
		if p, err := url.Parse(u); err == nil {
			host = strings.TrimPrefix(strings.ToLower(p.Hostname()), "www.")
			bare = strings.Trim(p.Path, "/") == "" && p.RawQuery == ""
		}
		return func(s scraper.StudioScraper) bool {
			if s.MatchesURL(u) {
				return true
			}
			for _, pat := range s.Patterns() {
				if scraper.PatternMatchesURL(pat, u) {
					return true
				}
				if bare && host != "" && patternHost(pat) == host {
					return true
				}
			}
			return false
		}
	default:
		needle := strings.ToLower(match)
		return func(s scraper.StudioScraper) bool {
			return strings.Contains(strings.ToLower(s.ID()), needle)
		}
	}
}

// patternHost is the lowercase host of a display pattern, without "www.".
func patternHost(pattern string) string {
	if !strings.Contains(pattern, "://") {
		pattern = "https://" + pattern
	}
	p, err := url.Parse(pattern)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(p.Hostname()), "www.")
}

func listScrapersCore(o listScrapersOpts) listScrapersResult {
	keep := scraperMatcher(o.match)
	all := scraper.All()
	out := make([]scraperInfo, 0, len(all))
	for _, s := range all {
		if keep(s) {
			out = append(out, scraperInfo{ID: s.ID(), Patterns: s.Patterns(), Languages: scraper.LanguagesFor(s)})
		}
	}
	return listScrapersResult{Count: len(out), Scrapers: out}
}

func runListScrapers(cmd *cobra.Command, _ []string) error {
	o := listScrapersOptsFrom(cmd)
	res := listScrapersCore(o)
	if jsonMode(cmd) {
		return emitJSON(cmd, res, nil)
	}
	if res.Count == 0 {
		if strings.TrimSpace(o.match) != "" {
			fmt.Printf("No scrapers match %q.\n", o.match)
		} else {
			fmt.Println("No scrapers registered.")
		}
		return nil
	}

	if listScrapersMarkdown {
		fmt.Printf("# Supported Sites (%d)\n\n", res.Count)
		fmt.Println("| # | ID | URL Patterns |")
		fmt.Println("|--:|----|-------------|")
		for i, s := range res.Scrapers {
			fmt.Printf("| %d | %s | %s |\n", i+1, s.ID, strings.Join(s.Patterns, ", "))
		}
		return nil
	}

	for _, s := range res.Scrapers {
		fmt.Printf("%s:\n", s.ID)
		for _, p := range s.Patterns {
			fmt.Printf("  %s\n", p)
		}
		if len(s.Languages) > 0 {
			fmt.Printf("  languages: %s (default %s)\n", strings.Join(s.Languages, ", "), s.Languages[0])
		}
	}
	return nil
}
