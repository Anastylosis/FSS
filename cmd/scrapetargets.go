package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/creators"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/output"
	"github.com/Anastylosis/FSS/scraper"
)

// scrapeTarget is one studio URL to scrape, plus whatever the creator file said
// about it. A bare command-line argument produces a target with no creator and
// no delay override.
type scrapeTarget struct {
	url      string
	creator  string
	delay    *time.Duration
	language string
	// market is set on a marketplace root URL, which is expanded into its
	// creators before the run and never scraped itself.
	market scraper.CreatorDirectory
}

// targetSet is the one funnel every target goes through: canonicalised and
// de-duplicated, the first occurrence kept.
type targetSet struct {
	list []scrapeTarget
	seen map[string]int
	// prefer, when set, stands in for scraper.PreferredStudioURL where the
	// scraper is already known; it must give the same result.
	prefer func(string) string
}

// add keeps the first occurrence of a URL, filling any delay or language it
// lacks from a later one.
func (s *targetSet) add(t scrapeTarget) {
	if s.seen == nil {
		s.seen = map[string]int{}
	}
	if s.prefer != nil {
		t.url = s.prefer(t.url)
	} else {
		t.url = scraper.PreferredStudioURL(t.url)
	}
	key := output.CanonicalStudioURL(t.url)
	if i, dup := s.seen[key]; dup {
		prev := &s.list[i]
		if prev.delay == nil {
			prev.delay = t.delay
		}
		if prev.language == "" {
			prev.language = t.language
		}
		return
	}
	s.seen[key] = len(s.list)
	s.list = append(s.list, t)
}

// studioKey is the spelling a studio URL is stored, looked up and de-duplicated
// under: the scraper's preferred form, canonicalised. Everything outside the
// store that compares studio URLs goes through it.
func studioKey(u string) string {
	return output.CanonicalStudioURL(scraper.PreferredStudioURL(u))
}

// label describes the target for the run header: creator-driven targets say
// whose they are, since --all-creators makes the URL alone hard to place.
func (t scrapeTarget) label() string {
	if t.creator == "" {
		return t.url
	}
	return fmt.Sprintf("%s [%s]", t.url, t.creator)
}

// resolveScrapeTargets expands command-line arguments, --creator and
// --all-creators into the ordered, de-duplicated list of URLs to scrape.
//
// Bare arguments come first and in the order given, then creators in the order
// named (--all-creators in name order). A URL reachable more than one way is
// scraped once, keeping the first occurrence and filling any delay or language it lacks from the later ones — so naming a URL explicitly
// alongside --all-creators does not scrape it twice.
func resolveScrapeTargets(cmd *cobra.Command, args []string) ([]scrapeTarget, error) {
	named, _ := cmd.Flags().GetStringArray("creator")
	all, _ := cmd.Flags().GetBool("all-creators")
	return resolveTargetsFor(cfg, args, named, all, resolveCreatorsDir(cmd))
}

func resolveTargetsFor(c *config.Config, args, named []string, all bool, creatorsDir string) ([]scrapeTarget, error) {
	if len(args) == 0 && len(named) == 0 && !all {
		return nil, withCode(codeInvalidArgs, fmt.Errorf("nothing to scrape: pass a studio URL, --creator <name>, or --all-creators"))
	}

	var ts targetSet
	add := ts.add
	markets := 0
	for _, a := range args {
		t := scrapeTarget{url: normalizeInputURL(a)}
		// Offline: MatchesRootURL only, so a root URL never reaches ForURL as a studio.
		if d, err := scraper.DirectoryForURL(t.url); err == nil {
			t.market = d
			markets++
		}
		add(t)
	}
	if markets > 0 && (len(ts.list) > 1 || len(named) > 0 || all) {
		return nil, withCode(codeInvalidArgs, errMarketplaceNotAlone)
	}

	if len(named) == 0 && !all {
		return ts.list, nil
	}

	list, err := loadCreatorsFrom(c, creatorsDir)
	if err != nil {
		return nil, err
	}

	chosen := list
	if !all {
		chosen = nil
		for _, q := range named {
			c, err := creators.Find(list, q)
			if err != nil {
				return nil, err
			}
			chosen = append(chosen, c)
		}
	}
	if len(chosen) == 0 {
		return nil, fmt.Errorf("no creators defined in %s — bootstrap them with `fss creators suggest`",
			displayCreatorsDirFor(c, creatorsDir))
	}

	for _, c := range chosen {
		stores := c.EnabledStores()
		if len(stores) == 0 {
			fmt.Fprintf(os.Stderr, "warning: every store for %q is disabled — skipping\n", c.Name)
			continue
		}
		for _, s := range stores {
			t := scrapeTarget{url: normalizeInputURL(s.URL), creator: c.Name, language: s.Language}
			if s.Delay != nil {
				d := time.Duration(*s.Delay) * time.Millisecond
				t.delay = &d
			}
			add(t)
		}
	}

	if len(ts.list) == 0 {
		return nil, fmt.Errorf("nothing to scrape: every selected store is disabled")
	}
	return ts.list, nil
}

func displayCreatorsDirFor(c *config.Config, dir string) string {
	if dir == "" {
		dir = c.CreatorsPath()
	}
	if dir != "" {
		return dir
	}
	return creators.DefaultDir()
}

// filterStale drops targets scraped more recently than maxAge, printing the
// decision for each so a cron log says what it chose and why.
//
// Staleness is read from the SQLite studios table, the only place a last-scrape
// time is recorded; the flat store keeps no such record, so --stale requires a
// database rather than silently scraping everything.
func filterStale(w io.Writer, targets []scrapeTarget, maxAge time.Duration, st store.Store, dbPath string) ([]scrapeTarget, error) {
	if dbPath == "" {
		return nil, withCode(codeInvalidArgs, fmt.Errorf("--stale needs the SQLite store to know when each studio was last scraped — pass --db, or set `db:` in the config"))
	}
	studios, err := st.ListStudios()
	if err != nil {
		return nil, err
	}
	// The studios table keys on the canonical URL; targets carry whatever the
	// operator or creator file spelled, so both sides are canonicalised here.
	last := make(map[string]time.Time, len(studios))
	for _, s := range studios {
		if s.LastScrapedAt != nil {
			last[output.CanonicalStudioURL(s.URL)] = *s.LastScrapedAt
		}
	}

	now := time.Now().UTC()
	var due []scrapeTarget
	for _, t := range targets {
		when, known := last[output.CanonicalStudioURL(t.url)]
		switch {
		case !known:
			_, _ = fmt.Fprintf(w, "  run   %s  (never scraped)\n", t.url)
			due = append(due, t)
		case now.Sub(when) >= maxAge:
			_, _ = fmt.Fprintf(w, "  run   %s  (scraped %s ago)\n", t.url, humanAge(now.Sub(when)))
			due = append(due, t)
		default:
			_, _ = fmt.Fprintf(w, "  skip  %s  (scraped %s ago)\n", t.url, humanAge(now.Sub(when)))
		}
	}
	_, _ = fmt.Fprintf(w, "\n%d of %d studio(s) due.\n", len(due), len(targets))
	return due, nil
}

// humanAge renders an elapsed duration at one significant unit — cron logs are
// read at a glance, and "9d" answers the question that "223h14m9s" does not.
func humanAge(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "<1m"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// parseStaleDuration extends time.ParseDuration with the day and week units a
// scrape cadence is actually expressed in. `7d` is the natural way to say it;
// the standard parser stops at hours.
func parseStaleDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("--stale needs a duration, e.g. 12h, 7d, 2w")
	}
	if n := len(s); n > 1 {
		unit := s[n-1]
		if unit == 'd' || unit == 'w' {
			qty, err := strconv.ParseFloat(s[:n-1], 64)
			if err != nil {
				return 0, fmt.Errorf("--stale %q: %w", s, err)
			}
			hours := 24.0
			if unit == 'w' {
				hours = 24 * 7
			}
			d := time.Duration(qty * hours * float64(time.Hour))
			if d < 0 {
				return 0, fmt.Errorf("--stale %q must not be negative", s)
			}
			return d, nil
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("--stale %q: use a duration like 12h, 7d or 2w", s)
	}
	if d < 0 {
		return 0, fmt.Errorf("--stale %q must not be negative", s)
	}
	return d, nil
}

// resolveTargetDelay picks the delay for one target: a per-store value from the
// creator file is the most specific statement there is and wins outright,
// otherwise the usual per-site / global resolution applies.
func resolveTargetDelay(t scrapeTarget, siteID string, ss siteSettings) time.Duration {
	if t.delay != nil {
		return *t.delay
	}
	return resolveSiteDelay(siteID, ss.defaultDelay, ss.delays)
}

// resolveTargetLanguage picks the requested content language for one target,
// most specific first: per-store, then per-site, then the run-wide default.
func resolveTargetLanguage(t scrapeTarget, siteID string, ss siteSettings) string {
	if t.language != "" {
		return t.language
	}
	if l, ok := ss.languages[siteID]; ok {
		return l
	}
	return ss.defaultLanguage
}

// maxTargetsFile bounds --targets-from; a URL list this size is ~100k studios.
const maxTargetsFile = 16 << 20

// readTargetsFile reads --targets-from: one URL per line. Only a line that
// starts with # is a comment, since a URL may contain one.
func readTargetsFile(path string) ([]string, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("reading --targets-from: %s does not exist", path)
	}
	if err != nil {
		return nil, fmt.Errorf("reading --targets-from: %w", err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxTargetsFile+1))
	if err != nil {
		return nil, fmt.Errorf("reading --targets-from %s: %w", path, err)
	}
	if len(b) > maxTargetsFile {
		return nil, fmt.Errorf("--targets-from %s is larger than %d bytes", path, maxTargetsFile)
	}
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	return out, nil
}
