package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/scraper"
)

var discoverCmd = &cobra.Command{
	Use:   "discover <root-url>",
	Short: "List the creators of a marketplace without scraping any of them",
	Long: `List the creators of a marketplace without scraping any of them.

Given a marketplace's main page, fetches only its creator list and prints one
creator URL per line on stdout, in the site's order, so the list can go to a
file for --targets-from. A one-line count goes to stderr. Nothing is scraped, nothing
is written and nothing is asked.

--due lists only the creators a whole-marketplace scrape would scrape now, in
the order it would scrape them: those cut off mid-scrape first, then those
never scraped, then the oldest. It reads the SQLite database (--db, or the
configured db:, or the default location) without changing it; with no database
every creator is due. --stale sets the window (default 30d).

With --format json the result also carries the numbers the scrape warning
shows: creators found, due and up to date, the delay a run would use, and the
time estimate.

Example:
  fss discover https://yourvids.com --due > due.txt
  fss scrape --targets-from due.txt --db`,
	Args: cobra.ExactArgs(1),
	RunE: runDiscover,
}

func init() {
	rootCmd.AddCommand(discoverCmd)
	f := discoverCmd.Flags()
	f.Bool("count", false, "print only the number of creators")
	f.Bool("due", false, "only the creators a marketplace scrape would scrape now, in its order (reads the database)")
	f.String("stale", "", "with --due, the window within which a creator counts as up to date, e.g. 12h, 7d, 2w (default 30d)")
	f.Bool("no-refresh-shortcut", false, "with --due, keep the creators past the window that the site's video sitemap shows as unchanged (YourVids)")
	f.String("db", "", "path to SQLite database for --due (no value = the configured db, or the default location)")
	f.Lookup("db").NoOptDefVal = "default"
	f.Int("delay", 0, "milliseconds between requests while listing (default from config)")
	f.StringSlice("site-delay", nil, "per-scraper delay override, e.g. --site-delay yourvids=3000")
	addFormatFlag(discoverCmd)
}

type discoverOpts struct {
	url        string
	count, due bool
	stale      string
	noShortcut bool
	db         *string
	delayMS    *int
	siteDelays []string
	machine    bool      // --format json: also counts what is due, since the warning shows it
	progress   io.Writer // where a listing in progress says so; nil for none
}

// discoverResult carries the numbers of the scrape warning; field names match
// marketplaceResult where they mean the same.
type discoverResult struct {
	URL           string `json:"url"`
	SiteID        string `json:"siteId"`
	CreatorsFound int    `json:"creatorsFound"`
	Empty         int    `json:"empty,omitempty"`
	UpToDate      int    `json:"upToDate"`
	Due           int    `json:"due"`
	Repairs       int    `json:"repairs,omitempty"`
	// Unchanged and RefreshShortcut are marketplaceResult's.
	Unchanged       int              `json:"unchanged,omitempty"`
	RefreshShortcut *refreshShortcut `json:"refreshShortcut,omitempty"`
	// RepairURLs is the first few cut-off creators, as the warning lists them.
	RepairURLs       []string `json:"repairUrls,omitempty"`
	SuggestedDelayMs int64    `json:"suggestedDelayMs"`
	// YourDelayMs is the delay configured for the site; DelayMs is what a run uses.
	YourDelayMs int64  `json:"yourDelayMs"`
	DelayMs     int64  `json:"delayMs"`
	DelaySetBy  string `json:"delaySetBy,omitempty"`
	// EstimateSeconds is due x delay, whole seconds: the warning's floor.
	EstimateSeconds   int64  `json:"estimateSeconds"`
	Database          string `json:"database"`
	DatabaseDefaulted bool   `json:"databaseDefaulted,omitempty"`
	// Creators is the listed creators (only the due ones with --due); a pointer so
	// that an empty list stays "[]" and --count leaves it out.
	Creators *[]string `json:"creators,omitempty"`

	listed []string // the creators to print, whatever --count says
}

func discoverOptsFrom(cmd *cobra.Command, args []string) discoverOpts {
	f := cmd.Flags()
	o := discoverOpts{machine: jsonMode(cmd)}
	if len(args) > 0 {
		o.url = args[0]
	}
	o.count, _ = f.GetBool("count")
	o.due, _ = f.GetBool("due")
	o.stale, _ = f.GetString("stale")
	o.noShortcut, _ = f.GetBool("no-refresh-shortcut")
	o.db = sourceOptsFrom(cmd).db
	if f.Changed("delay") {
		d, _ := f.GetInt("delay")
		o.delayMS = &d
	}
	o.siteDelays, _ = f.GetStringSlice("site-delay")
	return o
}

func supportedMarketplaces() []string {
	var ids []string
	for _, s := range scraper.All() {
		if _, ok := s.(scraper.CreatorDirectory); ok {
			ids = append(ids, s.ID())
		}
	}
	sort.Strings(ids)
	return ids
}

// discoverCore lists the creators and, when the caller asked for the due
// ones or for JSON, reads which are due. It scrapes nothing and writes nothing.
func discoverCore(ctx context.Context, c *config.Config, o discoverOpts) (discoverResult, error) {
	root := normalizeInputURL(o.url)
	res := discoverResult{URL: root}
	dir, err := scraper.DirectoryForURL(root)
	if err != nil {
		return res, withCode(codeUnsupportedURL, fmt.Errorf("%s is not the main page of a supported marketplace; fss discover works on: %s",
			root, strings.Join(supportedMarketplaces(), ", ")))
	}
	needDB := o.due || o.machine
	if o.stale != "" && !needDB {
		return res, withCode(codeInvalidArgs, errors.New("--stale applies to --due"))
	}
	if o.noShortcut && !needDB {
		return res, withCode(codeInvalidArgs, errors.New("--no-refresh-shortcut applies to --due"))
	}
	if needDB && o.db != nil && *o.db == "" {
		return res, withCode(codeInvalidArgs, errors.New(`--db="" names no database; a marketplace's due creators are read from one`))
	}
	m := &marketplace{root: root, dir: dir, window: defaultMarketWindow, progress: o.progress, noShortcut: o.noShortcut}
	if o.stale != "" {
		if m.window, err = parseStaleDuration(o.stale); err != nil {
			return res, withCode(codeInvalidArgs, err)
		}
	}
	defaultDelay, siteDelays, err := resolveDelaySettings(c, o.delayMS, o.siteDelays)
	if err != nil {
		return res, err
	}
	if err := checkSiteIDsFor(c, o.siteDelays, nil, nil); err != nil {
		return res, withCode(codeInvalidArgs, err)
	}
	m.dbPath = dbPathFor(c, o.db)
	if m.dbPath == "" {
		m.dbPath, m.dbDefaulted = config.ResolveDBPath("default"), true
	}
	m.resolveDelay(o.delayMS != nil, siteSettings{defaultDelay: defaultDelay, delays: siteDelays})

	creators, empty, err := m.targets(ctx)
	if err != nil {
		return res, err
	}
	res.SiteID, res.CreatorsFound, res.Empty = dir.ID(), len(creators)+empty, empty
	res.SuggestedDelayMs, res.YourDelayMs, res.DelayMs = m.suggested.Milliseconds(), m.resolved.Milliseconds(), m.delay.Milliseconds()
	res.DelaySetBy, res.Database, res.DatabaseDefaulted = m.explicitBy, m.dbPath, m.dbDefaulted

	queue := creators
	if needDB {
		dq, err := m.dueFrom(ctx, creators)
		if err != nil {
			return res, err
		}
		queue = dq.due
		repairs := dq.repairs
		res.UpToDate, res.Unchanged, res.RefreshShortcut = dq.upToDate, dq.unchanged, dq.shortcut
		res.Due, res.Repairs = len(queue), repairs
		for _, t := range queue[:min(repairs, maxRepairsListed)] {
			res.RepairURLs = append(res.RepairURLs, t.url)
		}
		res.EstimateSeconds = int64((time.Duration(res.Due) * m.delay) / time.Second)
	}
	if o.due {
		creators = queue
	}
	for _, t := range creators {
		res.listed = append(res.listed, t.url)
	}
	if !o.count {
		list := append([]string{}, res.listed...)
		res.Creators = &list
	}
	return res, nil
}

func runDiscover(cmd *cobra.Command, args []string) error {
	ctx, stop := signal.NotifyContext(cmdContext(cmd), os.Interrupt, syscall.SIGTERM)
	defer stop()
	o := discoverOptsFrom(cmd, args)
	if !o.machine {
		o.progress = cmd.ErrOrStderr()
	}
	res, err := discoverCore(ctx, cfg, o)
	if o.machine {
		if err != nil {
			return emitJSON(cmd, nil, err)
		}
		return emitJSON(cmd, res, nil)
	}
	if err != nil {
		return err
	}
	w := bufio.NewWriter(cmd.OutOrStdout())
	if o.count {
		_, _ = fmt.Fprintln(w, len(res.listed))
	} else {
		for _, u := range res.listed {
			_, _ = fmt.Fprintln(w, u)
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(cmd.ErrOrStderr(), discoverSummary(res, o.due))
	return nil
}

func discoverSummary(r discoverResult, due bool) string {
	var b strings.Builder
	if due {
		_, _ = fmt.Fprintf(&b, "%s of %s creators due", groupDigits(r.Due), groupDigits(r.CreatorsFound-r.Empty))
	} else {
		_, _ = fmt.Fprintf(&b, "%s creators", groupDigits(len(r.listed)))
	}
	if r.Empty > 0 {
		_, _ = fmt.Fprintf(&b, " (%s more with nothing to sell, not listed)", groupDigits(r.Empty))
	}
	switch sc := r.RefreshShortcut; {
	case sc == nil:
	case sc.Used:
		_, _ = fmt.Fprintf(&b, "; %s unchanged per the site's video sitemap (%d requests), not listed", groupDigits(r.Unchanged), sc.Requests)
	default:
		_, _ = fmt.Fprintf(&b, "; refresh shortcut not used (%s): %s", sc.Reason, sc.Detail)
	}
	return b.String()
}
