package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/creators"
	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/output"
	"github.com/Anastylosis/FSS/scraper"
)

var scrapeCmd = &cobra.Command{
	Use:   "scrape [studio-url ...]",
	Short: "Scrape all scenes from one or more studio URLs, or from a creator's storefronts",
	Long: `Scrape all scenes from one or more studio URLs.

Studios can be named directly, or selected through creators.d — one YAML file
per creator listing the several storefronts one person sells on:

    fss scrape https://clipmarket.example/studio/4021/jane-eyre
    fss scrape --creator "Jane Eyre"
    fss scrape --all-creators --stale 7d`,
	Args: cobra.ArbitraryArgs,
	RunE: runScrape,
}

func init() {
	rootCmd.AddCommand(scrapeCmd)

	scrapeCmd.Flags().IntP("workers", "w", 0, "max parallel fetchers (0 = use config/default)")
	scrapeCmd.Flags().Bool("full", false, "ignore existing data, scrape everything from scratch")
	scrapeCmd.Flags().Bool("refresh", false, "re-fetch metadata for all known scenes, soft-delete missing")
	scrapeCmd.Flags().Bool("force", false, "allow a 0-scene or collapsed-coverage --full/--refresh to overwrite a populated studio")
	scrapeCmd.Flags().Bool("no-preserve", false, "let a re-scrape blank fields it no longer returns (default: keep the stored value)")
	scrapeCmd.Flags().StringP("output", "o", "", "export formats: json, csv, or json,csv (default from config)")
	scrapeCmd.Flags().String("out-dir", "", "output directory (default from config)")
	scrapeCmd.Flags().String("db", "", "enable SQLite store (no value = the configured db, or ~/.local/share/fss/fss.db; or pass a path)")
	scrapeCmd.Flags().Lookup("db").NoOptDefVal = "default"
	scrapeCmd.Flags().String("name", "", "human-readable label for this studio (stored when --db is set)")
	scrapeCmd.Flags().Int("delay", 0, "milliseconds between page requests (default 500 from config; 0 = no delay)")
	scrapeCmd.Flags().StringSlice("site-delay", nil, "per-scraper delay override, e.g. --site-delay manyvids=0,pornhub=2000 (overrides --delay for matching sites)")
	scrapeCmd.Flags().StringArray("site-cookie", nil, "per-scraper Cookie header, e.g. --site-cookie mydirtyhobby=\"KEY=abc; other=1\" (for a gate the operator has passed in a browser)")
	scrapeCmd.Flags().String("content-language", "", "content language to request where a site publishes in several, e.g. --content-language de (sites with one language ignore it)")
	scrapeCmd.Flags().StringSlice("site-language", nil, "per-scraper content language, e.g. --site-language mydirtyhobby=de (overrides --content-language)")
	scrapeCmd.Flags().StringArray("performer", nil, "replace the performers on every scene this run scrapes (repeat, or comma-separate, for several)")
	scrapeCmd.Flags().String("studio", "", "replace the studio on every scene this run scrapes")
	scrapeCmd.Flags().StringArray("creator", nil, "scrape every storefront defined for this creator in creators.d (repeatable)")
	scrapeCmd.Flags().Bool("all-creators", false, "scrape every storefront of every creator in creators.d")
	scrapeCmd.Flags().String("stale", "", "only scrape studios not scraped within this window, e.g. 12h, 7d, 2w (needs --db; with a marketplace's main page it sets the refresh window, default 30d, and needs no --db)")
	scrapeCmd.Flags().String("creators-dir", "", "directory of creator YAML files (default: config creators_dir, else ~/.config/fss/creators.d)")
	scrapeCmd.Flags().String("targets-from", "", "also scrape the studio URLs listed in this file, one per line (blank lines and lines starting with # are ignored)")
	scrapeCmd.Flags().Bool("yes", false, "answer yes to the question a marketplace's main page asks before scraping every creator on it (not implied by --force)")
	scrapeCmd.Flags().Int("limit", 0, "with a marketplace's main page, scrape at most this many of the creators due")
	addFormatFlag(scrapeCmd)
	scrapeCmd.Flags().Bool("progress", false, "with --format json, also stream start, total, progress and warning lines (see docs/json-output.md)")
	scrapeCmd.Flags().Bool("cancel-on-stdin-eof", false, "stop the run as Ctrl-C does when stdin closes or reads a line \"stop\"; never prompts")
	_ = scrapeCmd.Flags().MarkHidden("cancel-on-stdin-eof")
	scrapeCmd.Flags().Lookup("format").Usage = "report format: text, or json for JSON Lines on stdout, one line per target plus a summary (unrelated to -o/--output, which picks the export files; see docs/json-output.md)"
}

// scrapeOpts is everything a scrape run reads from its caller. Pointer fields
// are tri-state: nil means the flag was absent and config decides.
type scrapeOpts struct {
	urls, creators                         []string
	allCreators                            bool
	creatorsDir, targetsFrom               string
	full, refresh, force, noPreserve       bool
	workers                                int
	output, outDir, name, stale            string
	db                                     *string
	delayMS                                *int
	contentLanguage                        *string
	siteDelays, siteCookies, siteLanguages []string
	performers                             *[]string
	studio                                 *string
	machine                                bool
	progress                               bool
	yes                                    bool
	limit                                  *int              // nil: --limit absent
	saved                                  *savedMarketplace // the listing to use for a marketplace's main page
	now                                    func() time.Time  // progress rate limiter's clock; nil is time.Now
	stderr                                 io.Writer
	emit                                   func(typ string, ok bool, result any, je *jsonError)
	// cancelIn, when set, is watched for EOF or a "stop" line, which cancel
	// the run; it also means nothing prompts, since this is stdin's one reader.
	cancelIn io.Reader
	// checkOnly, when set, ends the run once its options and targets are
	// resolved, before anything is opened, written or fetched.
	checkOnly func([]scrapeTarget, siteSettings) error
	// trashDropped: a full run that would drop stored scenes first copies the
	// studio to the trash, and saves nothing when it cannot.
	trashDropped bool
}

func scrapeOptsFrom(cmd *cobra.Command, args []string) scrapeOpts {
	f := cmd.Flags()
	o := scrapeOpts{urls: args}
	o.creators, _ = f.GetStringArray("creator")
	o.allCreators, _ = f.GetBool("all-creators")
	o.creatorsDir, _ = f.GetString("creators-dir")
	o.targetsFrom, _ = f.GetString("targets-from")
	o.full, _ = f.GetBool("full")
	o.refresh, _ = f.GetBool("refresh")
	o.force, _ = f.GetBool("force")
	o.noPreserve, _ = f.GetBool("no-preserve")
	o.workers, _ = f.GetInt("workers")
	o.output, _ = f.GetString("output")
	o.outDir, _ = f.GetString("out-dir")
	o.name, _ = f.GetString("name")
	o.stale, _ = f.GetString("stale")
	o.db = sourceOptsFrom(cmd).db
	if f.Changed("delay") {
		d, _ := f.GetInt("delay")
		o.delayMS = &d
	}
	if f.Changed("content-language") {
		l, _ := f.GetString("content-language")
		o.contentLanguage = &l
	}
	o.siteDelays, _ = f.GetStringSlice("site-delay")
	o.siteCookies, _ = f.GetStringArray("site-cookie")
	o.siteLanguages, _ = f.GetStringSlice("site-language")
	if f.Changed("performer") {
		p, _ := f.GetStringArray("performer")
		o.performers = &p
	}
	if f.Changed("studio") {
		s, _ := f.GetString("studio")
		o.studio = &s
	}
	o.progress, _ = f.GetBool("progress")
	o.yes, _ = f.GetBool("yes")
	if f.Changed("limit") {
		n, _ := f.GetInt("limit")
		o.limit = &n
	}
	if on, _ := f.GetBool("cancel-on-stdin-eof"); on {
		o.cancelIn = os.Stdin
	}
	return o
}

func runScrape(cmd *cobra.Command, args []string) error {
	parent := cmd.Context()
	if parent == nil {
		parent = context.Background()
	}
	ctx, stop := interruptContext(parent, cmd.ErrOrStderr(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	o := scrapeOptsFrom(cmd, args)
	o.stderr = cmd.ErrOrStderr()
	if jsonMode(cmd) {
		o.machine = true
		o.emit = jsonLineEmitter(cmd.OutOrStdout())
		if o.progress {
			ignoreSIGPIPE()
			ls := newLineStream(cmd.OutOrStdout(), cancel)
			o.emit = ls.emit
			o.now = progressClock
			_, err := scrapeCore(ctx, cfg, o)
			ls.close()
			if werr := ls.failure(); werr != nil && (err == nil || exitCodeOf(err) == ExitInterrupted) {
				return withCode(codeError, fmt.Errorf("writing --progress output: %w", werr))
			}
			return err
		}
	}
	_, err := scrapeCore(ctx, cfg, o)
	return err
}

// resolveDelaySettings is the delay a run starts from: --delay over the
// config's, and the per-site overrides of the config with --site-delay on top.
func resolveDelaySettings(c *config.Config, delayMS *int, siteDelayFlags []string) (time.Duration, map[string]int, error) {
	ms := c.Delay
	if delayMS != nil {
		ms = *delayMS
		if ms < 0 {
			return 0, nil, withCode(codeInvalidArgs, fmt.Errorf("--delay must not be negative, got %d", ms))
		}
	}
	siteDelays, err := mergeSiteDelays(c.SiteDelays, siteDelayFlags)
	if err != nil {
		return 0, nil, withCode(codeInvalidArgs, err)
	}
	return time.Duration(ms) * time.Millisecond, siteDelays, nil
}

// interruptContext cancels on the first signal and then restores default
// handling, so a second one aborts instead of being swallowed by a context
// whose stop is only deferred.
func interruptContext(parent context.Context, w io.Writer, sigs ...os.Signal) (context.Context, func()) {
	ctx, stop := signal.NotifyContext(parent, sigs...)
	var finished atomic.Bool
	go func() {
		<-ctx.Done()
		if finished.Load() || parent.Err() != nil {
			return
		}
		stop()
		_, _ = fmt.Fprintln(w, "interrupted: finishing up; press Ctrl+C again to abort immediately")
	}()
	return ctx, func() {
		finished.Store(true)
		stop()
	}
}

// progressClock is indirected so goldens can freeze the rate limiter.
var progressClock = time.Now

// scrapeCore runs a scrape for any caller. It never writes os.Stdout when
// o.machine is set, and reads stdin only as the o.cancelIn its caller hands it.
func scrapeCore(ctx context.Context, c *config.Config, o scrapeOpts) (scrapeSummaryResult, error) {
	rep := newScrapeReporter(o)
	if o.cancelIn != nil {
		var cancel context.CancelCauseFunc
		ctx, cancel = context.WithCancelCause(ctx)
		defer cancel(nil)
		go watchCancelInput(o.cancelIn, cancel)
		ctx = context.WithValue(ctx, noPromptKey{}, true)
	}
	err := scrapeFlow(ctx, c, o, rep)
	if cause := context.Cause(ctx); isStdinStop(cause) && exitCodeOf(err) == ExitInterrupted {
		_, _ = fmt.Fprintf(rep.stderr, "run stopped: %v\n", cause)
	}
	if err != nil && rep.json && !rep.finished {
		err = rep.fail(err)
	}
	return rep.sum, err
}

func scrapeFlow(ctx context.Context, c *config.Config, o scrapeOpts, rep *scrapeReporter) error {
	if o.progress && !o.machine {
		return withCode(codeInvalidArgs, fmt.Errorf("--progress requires --format json"))
	}
	// URLs are normalised once, inside resolveTargetsFor: the result is what
	// gets matched, fetched, and used as the store key.
	urls := o.urls
	if o.targetsFrom != "" {
		listed, err := readTargetsFile(o.targetsFrom)
		if err != nil {
			return withCode(codeInvalidArgs, err)
		}
		urls = append(append([]string(nil), urls...), listed...)
	}
	targets, err := resolveTargetsFor(c, urls, o.creators, o.allCreators, o.creatorsDir)
	if err != nil {
		return err
	}
	mk, err := marketplaceFor(o, targets)
	if err != nil {
		return err
	}

	// --- resolve flags against config ---
	full, refresh, force, noPreserve := o.full, o.refresh, o.force, o.noPreserve
	if full && refresh {
		return withCode(codeInvalidArgs, fmt.Errorf("--full and --refresh are mutually exclusive"))
	}

	if o.workers < 0 {
		return withCode(codeInvalidArgs, fmt.Errorf("--workers must not be negative, got %d (0 uses the config default)", o.workers))
	}
	workers := o.workers
	if workers == 0 {
		workers = c.Workers
	}

	outputStr := c.Output
	if o.output != "" {
		outputStr = o.output
	}
	formats, err := parseFormats(outputStr)
	if err != nil {
		return withCode(codeInvalidArgs, err)
	}

	outDir := o.outDir
	if outDir == "" {
		outDir = c.OutDir
	}

	dbPath := dbPathFor(c, o.db)
	dbDefaulted := false
	if mk != nil && dbPath == "" {
		dbPath, dbDefaulted = config.ResolveDBPath("default"), true
	}

	name := o.name
	if name != "" && len(targets) > 1 {
		return withCode(codeInvalidArgs, fmt.Errorf("--name cannot be used when scraping multiple URLs"))
	}
	if name != "" && dbPath == "" {
		rep.warn("name_ignored", "warning: --name has no effect without --db (studio names are only stored in SQLite)\n")
	}

	defaultDelay, siteDelays, err := resolveDelaySettings(c, o.delayMS, o.siteDelays)
	if err != nil {
		return err
	}

	if err := checkSiteIDsFor(c, o.siteDelays, o.siteCookies, o.siteLanguages); err != nil {
		return withCode(codeInvalidArgs, err)
	}

	// Per-site cookies, resolved the same way.
	siteCookies, err := mergeSiteCookies(c.SiteCookies, o.siteCookies)
	if err != nil {
		return withCode(codeInvalidArgs, err)
	}

	// Content language, not --lang: this one changes what is scraped.
	defaultLanguage := c.ContentLanguage
	if o.contentLanguage != nil {
		defaultLanguage = *o.contentLanguage
	}
	if defaultLanguage, err = scraper.NormalizeLanguage(defaultLanguage); err != nil {
		return withCode(codeInvalidArgs, fmt.Errorf("content language: %w", err))
	}
	siteLanguages, err := mergeSiteLanguages(c.SiteLanguages, o.siteLanguages)
	if err != nil {
		return withCode(codeInvalidArgs, err)
	}

	sites := siteSettings{
		defaultDelay:    defaultDelay,
		delays:          siteDelays,
		cookies:         siteCookies,
		defaultLanguage: defaultLanguage,
		languages:       siteLanguages,
	}

	overrides, err := overridesFor(o.performers, o.studio)
	if err != nil {
		return withCode(codeInvalidArgs, err)
	}
	// Creator files normalise storefront branding credited as a performer.
	// Loaded for every run, not just --creator ones: naming a store's URL
	// directly must store the same names as reaching it through its creator,
	// or the two routes disagree about who is in a scene.
	creatorList, err := loadCreatorsFrom(c, o.creatorsDir)
	if err != nil {
		if len(o.creators) > 0 || o.allCreators {
			return withCode(codeConfig, err)
		}
		rep.warn("creators_unreadable", fmt.Sprintf("warning: creators ignored for this run, so storefront branding is not folded out of performer credits: %v\n", err))
		creatorList = nil
	}
	overrides.canon = creators.NewCanon(creatorList, studioKey)
	if o.checkOnly != nil {
		return o.checkOnly(targets, sites)
	}

	if mk != nil {
		if o.stale != "" {
			if mk.window, err = parseStaleDuration(o.stale); err != nil {
				return withCode(codeInvalidArgs, err)
			}
		}
		if err := mk.confirmable(ctx, o); err != nil {
			return err
		}
		mk.dbPath, mk.dbDefaulted, mk.outputFlag = dbPath, dbDefaulted, o.output
		if !o.machine {
			mk.progress = rep.stderr
		}
		mk.resolveDelay(o.delayMS != nil, sites)
		if targets, err = mk.expand(ctx, rep); err != nil || len(targets) == 0 {
			return err
		}
	}

	// --- pick store (opened once, shared across all URLs) ---
	var st store.Store
	if dbPath != "" {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
			return fmt.Errorf("creating database directory: %w", err)
		}
		db, err := store.NewSQLite(dbPath)
		if err != nil {
			return fmt.Errorf("opening database: %w", err)
		}
		defer func() { _ = db.Close() }()
		st = db
	} else {
		st = store.NewFlat(outDir, formats)
	}

	// Sweep stale `.fss-tmp-*` orphans left by a previous process that
	// was SIGKILLed between os.CreateTemp and the deferred os.Remove
	// inside atomicWriteFile. The 10-minute floor guarantees we never
	// race a concurrent live writer.
	if outDir != "" {
		if n := output.SweepStaleTempFiles(outDir, 10*time.Minute); n > 0 {
			scraper.Debugf(1, "swept %d stale .fss-tmp-* file(s) from %s", n, outDir)
		}
	}

	// --stale is applied after the store is open so it can read the studios
	// table, and before any fetching so a cron run that has nothing due exits
	// without touching the network.
	if o.stale != "" && mk == nil {
		maxAge, err := parseStaleDuration(o.stale)
		if err != nil {
			return withCode(codeInvalidArgs, err)
		}
		targets, err = filterStale(rep.human(), targets, maxAge, st, dbPath)
		if err != nil {
			return err
		}
		if len(targets) == 0 {
			rep.summary(nil)
			return nil
		}
		_, _ = fmt.Fprintln(rep.human())
	}

	ctx = rep.bind(ctx)
	if ctx.Err() != nil {
		return cancelledAtSetup(rep, scrapeRun{full: full, refresh: refresh}, targets, mk != nil)
	}

	run := scrapeRun{name: name, dbPath: dbPath, outDir: outDir, formats: formats, full: full, refresh: refresh,
		force: force, preserve: !noPreserve, workers: workers, sites: sites, ov: overrides, skipExport: mk != nil, trashDropped: o.trashDropped,
		pacers: map[string]*sitePacer{}}
	if mk != nil {
		// The listing used this pacer, so the first creator waits for it too.
		run.pacers[paceKey(mk.root, mk.dir.ID())] = &sitePacer{p: mk.pacer, delay: mk.delay}
		run.market = &marketRun{res: rep.sum.Marketplace, chronic: mk.chronic}
	}
	return run.all(ctx, st, targets, rep)
}

// cancelledAtSetup ends a run cancelled before its first target: every target
// is skipped, or on a marketplace run counted once as remaining.
func cancelledAtSetup(rep *scrapeReporter, run scrapeRun, targets []scrapeTarget, market bool) error {
	if market {
		(&marketRun{res: rep.sum.Marketplace}).stop(rep)
	} else {
		rep.skipped(run, targets)
	}
	return rep.finish(&exitError{code: ExitInterrupted, err: errors.New("interrupted"), reported: true})
}

// all scrapes the targets one after another. --workers controls intra-scrape
// concurrency only; running several URLs in parallel would make the worker cap
// N times larger against unrelated hosts.
func (r scrapeRun) all(ctx context.Context, st store.Store, targets []scrapeTarget, rep *scrapeReporter) error {
	out := outOf(ctx)
	// The summary reports the error behind the exit code, so its code and
	// message agree; text mode never prints it either way.
	var worstErr error
	worst := 0
	note := func(err error) {
		if c := exitCodeOf(err); worstErr == nil || exitPriority(c) > exitPriority(worst) {
			worst, worstErr = c, err
		}
	}
	mr := r.market
	for i, tgt := range targets {
		if i > 0 {
			_, _ = fmt.Fprintln(out)
		}
		rr := r
		if mr != nil {
			rr.pos = fmt.Sprintf("[%s / %s] ", groupDigits(i+1), groupDigits(len(targets)))
		}
		if rep.ev != nil {
			var siteID string
			if sc, err := scraper.ForURL(tgt.url); err == nil {
				siteID = sc.ID()
			}
			rep.ev.start(scrapeStartResult{URL: tgt.url, SiteID: siteID, Creator: tgt.creator, Mode: r.mode(), Index: i + 1, Count: len(targets)})
		}
		start := time.Now()
		var oc targetOutcome
		err := rr.one(ctx, st, tgt, &oc, func(err error) { r.record(ctx, st, tgt, &oc, err, start, time.Since(start)) })
		if err != nil {
			if !isReported(err) {
				_, _ = fmt.Fprintf(errOf(ctx), "error scraping %s: %v\n", tgt.url, httpx.RedactError(err))
			}
			if oc.refusal != "" {
				note(withReason(codeRefused, oc.refusal, err))
			} else {
				note(err)
			}
		}
		elapsed := time.Since(start)
		rep.ev.done()
		rep.target(ctx, r, tgt, &oc, err, elapsed)
		if mr != nil && mr.step(i, tgt, &oc, oc.statusOf(ctx, err)) {
			break
		}
		if ctx.Err() != nil {
			// A marketplace run reports what is left once, in its summary.
			if mr == nil {
				rep.skipped(r, targets[i+1:])
			}
			break
		}
	}
	interrupted := ctx.Err() != nil
	if interrupted {
		note(&exitError{code: ExitInterrupted, err: errors.New("interrupted")})
	}
	if mr != nil && (mr.tripped || interrupted && mr.finished < len(targets)) {
		mr.stop(rep)
		if mr.tripped && !interrupted {
			worst, worstErr = ExitFailure, withReason(codeTransport, reasonBlocked, fmt.Errorf(
				"stopped after %d creators in a row were refused with HTTP 403 or 429; run the same command again later to continue", mr.blocked))
		}
	}
	if worstErr == nil {
		rep.summary(nil)
		return nil
	}
	return rep.finish(&exitError{code: worst, err: worstErr, reported: true})
}

// siteSettings is the per-site knobs a run resolves once from config and flags:
// delay, cookie and content language.
type siteSettings struct {
	defaultDelay    time.Duration
	delays          map[string]int
	cookies         map[string]string
	defaultLanguage string
	languages       map[string]string
}

// scrapeRun is the per-invocation configuration shared by every target.
type scrapeRun struct {
	name, dbPath, outDir string
	formats              []string
	full, refresh        bool
	force, preserve      bool
	workers              int
	sites                siteSettings
	ov                   sceneOverrides
	// skipExport leaves the per-target export files out when a database is in use.
	skipExport   bool
	trashDropped bool       // scrapeOpts.trashDropped
	market       *marketRun // nil unless the run came from a marketplace's main page
	pos          string     // "[n / total] " before a marketplace target's header
	// pacers holds each host's schedule across the run's targets (paceKey);
	// nil gives every target a fresh one.
	pacers map[string]*sitePacer
}

// sitePacer is the schedule one site keeps across a run's targets.
type sitePacer struct {
	p     *scraper.Pacer
	delay time.Duration
}

// paceKey names the schedule a target's requests share: its host, lower-cased
// and without a leading www., since many scraper IDs can share one host.
// fallback (the scraper ID) is used when the URL has no host.
func paceKey(rawURL, fallback string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return fallback
	}
	return strings.TrimPrefix(strings.ToLower(u.Host), "www.")
}

// paceSite puts the run's pacer for a host on ctx, so a target's first request
// waits for the previous target's last on that host; the run's first request
// to each host goes at once. A target with another delay gets a pacer of its
// own once the previous one's next slot has come.
func (r scrapeRun) paceSite(ctx context.Context, key string, delay time.Duration) context.Context {
	if r.pacers == nil {
		return ctx
	}
	sp := r.pacers[key]
	switch {
	case sp == nil:
		sp = &sitePacer{p: scraper.NewPacer(delay), delay: delay}
		r.pacers[key] = sp
	case sp.delay != delay:
		sp.p.Wait(ctx)
		sp.p, sp.delay = scraper.NewPacer(delay), delay
	}
	return scraper.WithPacer(ctx, sp.p)
}

// exportsPerTarget is the one place that decides whether a target writes its
// export file(s) after saving.
func (r scrapeRun) exportsPerTarget() bool { return r.dbPath != "" && !r.skipExport }

func scrapeOne(ctx context.Context, st store.Store, tgt scrapeTarget, name, dbPath, outDir string, formats []string, full, refresh, force, preserve bool, workers int, sites siteSettings, ov sceneOverrides) error {
	return scrapeRun{name: name, dbPath: dbPath, outDir: outDir, formats: formats, full: full, refresh: refresh,
		force: force, preserve: preserve, workers: workers, sites: sites, ov: ov}.one(ctx, st, tgt, &targetOutcome{}, nil)
}

func scraperForTarget(studioURL string) (scraper.StudioScraper, error) {
	sc, err := scraper.ForURL(studioURL)
	if err != nil {
		if r := retiredFor(studioURL); r != nil {
			err = fmt.Errorf("%s; fss no longer scrapes it", r)
		}
		return nil, withCode(codeUnsupportedURL, err)
	}
	return sc, nil
}

// one scrapes a target under its studio lock. done, when set, runs with the
// result before the lock is released, so a run is recorded while fss forget
// still cannot delete the studio.
func (r scrapeRun) one(ctx context.Context, st store.Store, tgt scrapeTarget, oc *targetOutcome, done func(error)) (err error) {
	out := outOf(ctx)
	name, dbPath, outDir, formats := r.name, r.dbPath, r.outDir, r.formats
	full, refresh, force, preserve := r.full, r.refresh, r.force, r.preserve
	workers, sites, ov := r.workers, r.sites, r.ov
	start := time.Now()
	studioURL := tgt.url

	sc, err := scraperForTarget(studioURL)
	if err != nil {
		return err
	}
	oc.siteID = sc.ID()

	// A scraper that does not recognise a filtered URL falls through to its
	// whole catalogue and stores the result under the filtered URL's key,
	// which reads as a successful scrape of something else entirely. Patterns()
	// is what the scraper claims to accept, so a non-root URL matching none of
	// its non-root patterns is worth saying out loud — it is either a URL form
	// the scraper does not handle, or one it handles but never advertised.
	if scraper.URLLooksUnhandled(sc, studioURL) {
		scraper.WarnURLFallthrough(sc.ID(), studioURL)
		if scraper.URLHasNonRootPath(studioURL) {
			// Printed by the scraper package; only the event is added here.
			scrapeWarn(ctx, nil, levelWarn, "url_fallthrough", fmt.Sprintf(
				"%s: URL %q has a non-root path but was not recognised as a filtered view; falling through to a full-catalogue scrape", sc.ID(), studioURL))
		}
	}

	key := store.KeyFor(studioURL)
	unlock, err := st.LockContext(ctx, key)
	if err != nil {
		return fmt.Errorf("locking studio: %w", err)
	}
	defer func() { _ = unlock.Close() }()
	defer func() {
		if done != nil {
			done(err)
		}
	}()

	delay := resolveTargetDelay(tgt, sc.ID(), sites)
	scraper.Debugf(1, "scraper: %s, delay: %v, workers: %d (0 = scraper default)", sc.ID(), delay, workers)
	noticePacingIsRunWide(ctx, out, delay, workers)
	ctx = r.paceSite(ctx, paceKey(studioURL, sc.ID()), delay)

	lang, err := scraper.ResolveLanguage(sc, resolveTargetLanguage(tgt, sc.ID(), sites))
	if err != nil {
		return err
	}

	// One base ListOpts per run; the incremental mode adds KnownIDs to its copy.
	opts := scraper.ListOpts{Workers: workers, Delay: delay, Cookie: sites.cookies[sc.ID()], Language: lang}
	if opts.Cookie != "" {
		scraper.Debugf(1, "scraper: %s, operator-supplied cookie in use", sc.ID())
	}
	oc.language = lang
	if lang != "" {
		_, _ = fmt.Fprintf(out, "  language: %s\n", lang)
	}

	if !ov.empty() {
		_, _ = fmt.Fprintf(out, "  overriding: %s\n", ov.describe())
	}

	// marked: an earlier run left the mark, so this one repairs.
	marked, mErr := st.MarkInFlight(key, time.Now().UTC())
	wrote := mErr == nil
	if !wrote {
		scrapeWarn(ctx, errOf(ctx), levelWarn, "in_flight_mark", fmt.Sprintf("warning: could not record the scrape as in flight: %v\n", mErr))
		// An earlier run's mark still says this studio needs a repair.
		marked, _ = st.InFlight(key)
	}
	// The mark stays only while the store may hold scenes newer than a gap an
	// early stop would hide. A run that saves nothing, or adds no scene, leaves
	// it as it found it; a saved walk that missed nothing clears it. A run that
	// could not write the mark never clears one.
	keep := marked
	defer func() {
		oc.inFlight = keep
		if !wrote {
			oc.inFlight = marked
			return
		}
		if !keep {
			if mErr := st.ClearInFlight(key); mErr != nil {
				scrapeWarn(ctx, errOf(ctx), levelWarn, "in_flight_mark", fmt.Sprintf("warning: could not clear the in-flight mark: %v\n", mErr))
			}
		}
	}()

	var scenes []models.Scene
	var cov coverage
	switch {
	case full:
		_, _ = fmt.Fprintf(out, "%sFull scrape: %s\n", r.pos, tgt.label())
		scenes, cov, err = scrapeAll(ctx, sc, st, studioURL, opts, preserve, ov)
	case refresh:
		_, _ = fmt.Fprintf(out, "%sRefresh scrape: %s\n", r.pos, tgt.label())
		scenes, cov, err = scrapeRefresh(ctx, sc, st, studioURL, opts, preserve, ov)
	case marked:
		_, _ = fmt.Fprintf(out, "%sIncremental scrape: %s\n", r.pos, tgt.label())
		oc.repair = true
		scrapeWarn(ctx, errOf(ctx), levelNotice, "interrupted_repair", fmt.Sprintf(
			"  note: the last scrape of %s was cut off; walking its whole listing this time (stored scenes are kept)\n", studioURL))
		scenes, cov, err = scrapeRepair(ctx, sc, st, studioURL, opts, preserve, ov)
	default:
		_, _ = fmt.Fprintf(out, "%sIncremental scrape: %s\n", r.pos, tgt.label())
		scenes, cov, err = scrapeIncremental(ctx, sc, st, studioURL, opts, preserve, ov)
	}
	oc.cov, oc.haveCov = cov, true
	if err != nil {
		return err
	}

	if name == "" && len(scenes) > 0 && scenes[0].Studio != "" {
		name = derivedStudioName(st, key, scenes[0].Studio)
	}

	// A2: a clean 0-scene --full/--refresh would hard-delete (or soft-delete)
	// every stored scene — almost always an HTML/JSON drift, not a real empty
	// studio. Refuse the destructive Save when the studio already has data,
	// unless --force is given. (Incremental merges, so it is never destructive.)
	if cov.fresh == 0 && !cov.incomplete && (full || refresh) && !force {
		// --full hard-deletes every stored scene, deleted ones included;
		// --refresh only soft-deletes, so only live scenes are at stake.
		at := cov.storedAll
		if !full {
			at = cov.stored
		}
		if at > 0 {
			scrapeWarn(ctx, errOf(ctx), levelWarn, refusalZeroScenes, fmt.Sprintf(
				"warning: scrape returned 0 scenes but %d are already stored for %s — refusing destructive save (use --force to override)\n",
				at, studioURL))
			oc.refusal = refusalZeroScenes
			return &exitError{code: ExitRefused, err: fmt.Errorf("refused destructive save: 0 scenes scraped, %d stored", at), reported: true}
		}
	}

	// A scraper can break without failing: the site drops its pagination, a
	// redesign leaves one card template matching, a parser reads the wrong
	// element, or IDs start being derived differently. The 0-scene guard above
	// only catches the total loss. Everything short of that reaches here
	// looking like a clean run, so check it against what is already stored.
	if guards := guardsFired(cov, full || refresh); len(guards) > 0 {
		oc.guards = guards
		if !proceedAfterGuards(ctx, cov, guards, studioURL, sc.ID(), full || refresh, force) {
			oc.refusal = guards[0]
			return &exitError{code: ExitRefused, err: guardDeclined(guards[0], studioURL, cov), reported: true}
		}
	}

	// Normalise StudioURL to the URL being saved. Some scrapers stamp a
	// canonical/derived URL on each scene that differs from the requested
	// studioURL; the SQLite store keys rows by (id, site_id, studio_url) and
	// Load/delete filter on the Save parameter, so a mismatch would orphan the
	// rows. This also keeps the Flat store's stored StudioURL consistent.
	for i := range scenes {
		scenes[i].StudioURL = studioURL
	}

	if oc.trashCopy, err = r.keepDropped(st, key, cov, marked); err != nil {
		return err
	}
	if err := st.Save(key, scenes); err != nil {
		return fmt.Errorf("saving results: %w", err)
	}
	keep = (cov.unseen || ctx.Err() != nil) && (marked || cov.newScenes > 0)
	oc.saved = len(scenes)
	switch {
	case dbPath == "":
		oc.written = writtenPaths(studioURL, outDir, formats)
	case r.exportsPerTarget():
		oc.written = append([]string{dbPath}, writtenPaths(studioURL, outDir, formats)...)
	default:
		oc.written = []string{dbPath}
	}

	now := time.Now().UTC()
	var stamp *time.Time
	if !cov.incomplete && ctx.Err() == nil {
		stamp = &now
	}
	if uErr := st.UpsertStudio(key, models.Studio{
		URL:           studioURL,
		SiteID:        sc.ID(),
		Name:          name,
		AddedAt:       now,
		LastScrapedAt: stamp,
	}); uErr != nil {
		scrapeWarn(ctx, errOf(ctx), levelWarn, "studio_record", fmt.Sprintf("warning: could not update studio record: %v\n", uErr))
	}

	if r.exportsPerTarget() {
		_, eErr := exportStudio(ctx, st, store.NewFlat(outDir, nil), studioURL, outDir, formats, nil, false, !sameDir(outDir, filepath.Dir(dbPath)))
		if errors.Is(eErr, errExportRefused) {
			scrapeWarn(ctx, errOf(ctx), levelWarn, "export_refused", fmt.Sprintf("warning: %v\n", eErr))
			oc.written = []string{dbPath}
		} else if eErr != nil {
			return eErr
		}
	}

	elapsed := time.Since(start).Round(time.Second)
	if ctx.Err() != nil {
		_, _ = fmt.Fprintf(out, "Partial save complete: %d scenes (%s elapsed).\n", len(scenes), elapsed)
	} else {
		_, _ = fmt.Fprintf(out, "Done: %d scenes saved (%s elapsed).\n", len(scenes), elapsed)
	}
	if line := fillRateLine(cov); line != "" {
		_, _ = fmt.Fprintln(out, line)
	}
	return nil
}

// fillRateLine summarises how many of the run's fresh scenes had each field,
// or "" when nothing was collected.
func fillRateLine(c coverage) string {
	if c.fresh == 0 {
		return ""
	}
	parts := make([]string, 0, 8)
	for _, f := range c.filled.Fields() {
		parts = append(parts, fmt.Sprintf("%s %d%%", f.Name, f.N*100/c.fresh))
	}
	return fmt.Sprintf("  fill rates of %d fresh: %s", c.fresh, strings.Join(parts, ", "))
}

// derivedStudioName is the scene-derived name to store, or "" when the studio
// already has one: only --name overwrites an existing name. It looks the
// studio up by key on every target, so a name another process stored during a
// long run counts, and a run's cost does not grow with its targets.
func derivedStudioName(st store.Store, key store.StudioKey, derived string) string {
	s, err := st.Studio(key)
	if err != nil || s == nil || s.Name == "" {
		return derived
	}
	return ""
}

// scrapeAll does a full traversal — no KnownIDs early-stop hint. Scenes that no
// longer appear are dropped, unless the traversal was incomplete.
func scrapeAll(ctx context.Context, sc scraper.StudioScraper, st store.Store, studioURL string, opts scraper.ListOpts, preserve bool, ov sceneOverrides) ([]models.Scene, coverage, error) {
	return scrapeMode(ctx, sc, st, studioURL, opts, preserve, ov, absentDrop, false)
}

// scrapeIncremental passes stored IDs to the scraper as an early-stop hint
// (date-sorted sites), then merges fresh over existing.
func scrapeIncremental(ctx context.Context, sc scraper.StudioScraper, st store.Store, studioURL string, opts scraper.ListOpts, preserve bool, ov sceneOverrides) ([]models.Scene, coverage, error) {
	return scrapeMode(ctx, sc, st, studioURL, opts, preserve, ov, absentKeep, false)
}

// scrapeRepair is the incremental run of a studio whose last scrape was cut
// off: it walks the whole listing, since stopping at the stored scenes would
// never reach the ones the cut-off run missed, but keeps every stored scene.
func scrapeRepair(ctx context.Context, sc scraper.StudioScraper, st store.Store, studioURL string, opts scraper.ListOpts, preserve bool, ov sceneOverrides) ([]models.Scene, coverage, error) {
	return scrapeMode(ctx, sc, st, studioURL, opts, preserve, ov, absentKeep, true)
}

// scrapeRefresh re-fetches everything and soft-deletes scenes that disappeared.
func scrapeRefresh(ctx context.Context, sc scraper.StudioScraper, st store.Store, studioURL string, opts scraper.ListOpts, preserve bool, ov sceneOverrides) ([]models.Scene, coverage, error) {
	return scrapeMode(ctx, sc, st, studioURL, opts, preserve, ov, absentSoftDelete, false)
}

func scrapeMode(ctx context.Context, sc scraper.StudioScraper, st store.Store, studioURL string, opts scraper.ListOpts, preserve bool, ov sceneOverrides, policy absentPolicy, walkAll bool) ([]models.Scene, coverage, error) {
	existing, err := st.Load(store.KeyFor(studioURL))
	if err != nil {
		return nil, coverage{}, fmt.Errorf("loading existing scenes: %w", err)
	}

	if policy == absentKeep && !walkAll {
		var sites, retry int
		opts.KnownIDs, opts.KnownScenes, sites, retry = knownLookups(existing, time.Now().UTC())
		// KnownIDs is keyed on the bare ID, so on a studio holding several
		// SiteIDs a new scene could be taken for a stored one from another site.
		if sites > 1 {
			opts.KnownIDs = nil
			scrapeWarn(ctx, errOf(ctx), levelNotice, "multi_site", fmt.Sprintf("  note: stored scenes span %d sites; stored scenes are matched by site and ID\n", sites))
		}
		if retry > 0 {
			scrapeWarn(ctx, errOf(ctx), levelNotice, "detail_retry", fmt.Sprintf("  note: retrying %d scene(s) stored without their detail page\n", retry))
		}
	}

	fresh, tr, err := collectScenes(ctx, sc, studioURL, opts, ov)
	if err != nil {
		return nil, coverage{traversal: tr}, err
	}
	w := outOf(ctx)

	cr := churnRules{skipPerformers: len(ov.performers) > 0}
	if canon := ov.canon.For(studioURL); canon.Active() {
		cr.canon = canon.Apply
	}
	out := mergeRun(existing, fresh, tr, policy, preserve, time.Now().UTC(), cr)
	switch policy {
	case absentDrop:
		if tr.incomplete {
			scrapeWarn(ctx, errOf(ctx), levelWarn, "incomplete_traversal", fmt.Sprintf("warning: traversal incomplete — preserving %d existing scene(s) and skipping destructive --full delete\n", out.carried))
		}
	case absentKeep:
		_, _ = fmt.Fprintf(w, "  %d new, %d existing → %d total\n", out.newCount, len(existing), len(out.scenes))
	case absentSoftDelete:
		if tr.incomplete {
			scrapeWarn(ctx, errOf(ctx), levelWarn, "incomplete_traversal", "warning: traversal incomplete — skipping --refresh soft-delete of unreached scenes\n")
		}
		if out.newlyDeleted > 0 {
			_, _ = fmt.Fprintf(w, "  %d scenes no longer found, marked deleted\n", out.newlyDeleted)
		}
		_, _ = fmt.Fprintf(w, "  %d scraped, %d total\n", len(fresh), len(out.scenes))
	}
	if out.cov.detailMissing > 0 {
		_, _ = fmt.Fprintf(w, "  %d scene(s) stored without their detail page\n", out.cov.detailMissing)
	}
	return out.scenes, out.cov, nil
}

// knownLookups builds an incremental run's known scenes from the live stored
// ones, by bare ID and by (SiteID, ID), leaving out scenes whose detail page is
// to be retried. It also counts the distinct site IDs and the retried scenes.
func knownLookups(existing []models.Scene, now time.Time) (map[string]bool, map[scraper.SceneKey]bool, int, int) {
	ids := make(map[string]bool, len(existing))
	keys := make(map[scraper.SceneKey]bool, len(existing))
	sites := map[string]bool{}
	retry := 0
	for _, s := range existing {
		if s.DeletedAt != nil {
			continue
		}
		sites[s.SiteID] = true
		if retryDetail(s, now) {
			retry++
			continue
		}
		ids[s.ID] = true
		keys[scraper.SceneKey{SiteID: s.SiteID, ID: s.ID}] = true
	}
	return ids, keys, len(sites), retry
}

// detailRetryWindow bounds how long incremental runs keep fetching a scene
// stored without its detail page: a page that is still broken after this
// costs a request and a warning on every run for nothing.
const detailRetryWindow = 30 * 24 * time.Hour

// retryDetail reports whether an incremental run should leave a stored scene
// out of KnownIDs so the scraper sends it, and its detail page, again. A
// scene can only be marked from its first sighting on, so FirstSeenAt dates
// the mark; a zero FirstSeenAt counts as expired.
func retryDetail(s models.Scene, now time.Time) bool {
	return s.DetailMissing && !s.FirstSeenAt.IsZero() && now.Sub(s.FirstSeenAt) < detailRetryWindow
}

// collectScenes drains the scraper channel, printing a live count and warnings.
// The second return value reports whether the traversal was *incomplete* — any
// fetch error or a cancelled context — so authoritative-Save callers (--full /
// --refresh) can fall back to non-destructive merge semantics instead of
// treating a partial run as the studio's full state.
func collectScenes(ctx context.Context, sc scraper.StudioScraper, studioURL string, opts scraper.ListOpts, ov sceneOverrides) ([]models.Scene, traversal, error) {
	// One rate limiter for the whole run, shared by every goroutine the scraper
	// starts. Without it a pool of N workers each waited `--delay` between its
	// own requests, so the site saw bursts of N at a time — eight workers at the
	// 500ms default meant ~16 requests a second, not two.
	// `fss scrape` brings one Pacer per site for all its targets, so a
	// target's first request also waits for the previous target's last.
	if scraper.PacerFrom(ctx) == nil {
		ctx = scraper.WithPacer(ctx, scraper.NewPacer(opts.Delay))
	}

	ch, err := sc.ListScenes(ctx, studioURL, opts)
	if err != nil {
		return nil, traversal{incomplete: true, unseen: true, blocked: isBlockedStatus(err)}, fmt.Errorf("starting scrape: %w", err)
	}
	w := outOf(ctx)
	live := !jsonRun(ctx)
	warnPre := warnPrefix(ctx)
	ev := eventsOf(ctx)
	// Resolved once rather than per scene: whether a storefront belongs to a
	// creator is a property of the run, not of the results.
	canon := ov.canon.For(studioURL)
	if canon.Active() {
		_, _ = fmt.Fprintf(w, "  performer credits normalised to %q (creators.d)\n", canon.Name())
	}
	start := time.Now()
	var scenes []models.Scene
	errCount := 0
	missing := 0 // errors that cost us scenes — see scraper.FailureKind
	lost := 0    // of those, errors sent without a scene
	blocked := 0 // of the missing ones, HTTP 403 or 429
	byKind := map[scraper.FailureKind]int{}
	total := 0
	stoppedEarly := false
	countErr := func(err error) {
		errCount++
		kind := scraper.Classify(err)
		byKind[kind]++
		// A problem beside a complete scene (an unreadable date) is reported
		// and counted, but nothing is missing, so the run stays complete.
		if kind.MissingData() && !scraper.IsNonFatal(err) {
			missing++
			if isBlockedStatus(err) {
				blocked++
			}
		}
		scrapeWarn(ctx, errOf(ctx), levelWarn, "fetch_error", fmt.Sprintf("%swarning: %v\n", warnPre, httpx.RedactError(err)))
	}
	for result := range ch {
		switch result.Kind {
		case scraper.KindTotal:
			total = result.Total
			ev.setTotal(total)
			continue
		case scraper.KindStoppedEarly:
			stoppedEarly = true
			continue
		case scraper.KindError:
			before := missing
			countErr(result.Err)
			lost += missing - before
			continue
		case scraper.KindScene:
			// A scene sent without its detail page carries the error that
			// cost it; that is missing data like any other fetch error.
			if result.Err != nil {
				countErr(result.Err)
			}
		}
		sc := result.Scene
		sc.Performers = canon.Apply(sc.Studio, sc.Performers)
		scenes = append(scenes, ov.apply(sc))
		ev.scene(len(scenes))
		elapsed := time.Since(start).Round(time.Second)
		switch {
		case !live:
		case total > 0:
			_, _ = fmt.Fprintf(w, "\r  fetching: %d / %d scenes (%s elapsed)", len(scenes), total, elapsed)
		default:
			_, _ = fmt.Fprintf(w, "\r  fetching: %d scenes (%s elapsed)", len(scenes), elapsed)
		}
	}
	if live {
		_, _ = fmt.Fprintln(w) // end the progress line
	}
	if stoppedEarly {
		_, _ = fmt.Fprintln(w, "  stopped early at known ID — remaining scenes already stored")
	}
	if errCount > 0 {
		_, _ = fmt.Fprintf(errOf(ctx), "  %d fetch error(s) [%s] — see warnings above\n", errCount, summarizeFailures(byKind))
	}
	if ctx.Err() != nil {
		_, _ = fmt.Fprintf(w, "Interrupted — saving %d partial results...\n", len(scenes))
	}
	if missing > 0 && len(scenes) == 0 {
		return nil, traversal{incomplete: true, unseen: true, failures: failuresOf(byKind), blocked: blocked == missing}, fmt.Errorf("scrape failed with %d error(s) and 0 scenes", missing)
	}
	// Only failures that cost us scenes make a traversal incomplete. A run
	// whose sole errors were absent resources (an optional sub-listing the
	// site does not have) saw everything there was to see, and used to be
	// demoted to non-authoritative for no reason.
	return scenes, traversal{incomplete: missing > 0 || ctx.Err() != nil, unseen: lost > 0 || ctx.Err() != nil,
		stoppedEarly: stoppedEarly, failures: failuresOf(byKind), blocked: missing > 0 && blocked == missing}, nil
}

// summarizeFailures renders the per-kind error breakdown in a stable order, so
// "3 fetch error(s) [2 transport, 1 parse]" says at a glance whether to retry or
// to go and fix a parser.
func summarizeFailures(byKind map[scraper.FailureKind]int) string {
	order := []scraper.FailureKind{
		scraper.FailureTransport,
		scraper.FailureParse,
		scraper.FailureAbsent,
		scraper.FailureUnknown,
	}
	parts := make([]string, 0, len(order))
	for _, k := range order {
		if n := byKind[k]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, k))
		}
	}
	return strings.Join(parts, ", ")
}

// parseFormats splits "json,csv" into ["json","csv"], trimming spaces and deduplicating.
func parseFormats(s string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if f != "json" && f != "csv" {
			return nil, fmt.Errorf("unknown output format %q (valid: json, csv)", f)
		}
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out, nil
}

// mergeSiteDelays returns a single map of scraper-ID → delay-ms by overlaying
// CLI --site-delay entries (`name=ms` pairs) on top of the config map. Returns
// an error if any CLI entry is malformed.
func mergeSiteDelays(fromConfig map[string]int, cliPairs []string) (map[string]int, error) {
	out := make(map[string]int, len(fromConfig)+len(cliPairs))
	for k, v := range fromConfig {
		out[k] = v
	}
	for _, p := range cliPairs {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		eq := strings.IndexByte(p, '=')
		if eq < 1 || eq == len(p)-1 {
			return nil, fmt.Errorf("--site-delay: %q is not in name=ms form", p)
		}
		name := strings.TrimSpace(p[:eq])
		ms, err := strconv.Atoi(strings.TrimSpace(p[eq+1:]))
		if err != nil {
			return nil, fmt.Errorf("--site-delay %q: ms must be an integer: %w", p, err)
		}
		if ms < 0 {
			return nil, fmt.Errorf("--site-delay %q: ms must not be negative", p)
		}
		out[name] = ms
	}
	return out, nil
}

// mergeSiteCookies returns a single map of scraper-ID → Cookie header value by
// overlaying CLI --site-cookie entries (`name=cookies` pairs) on top of the
// config map. Only the first `=` separates the two, since a cookie value
// contains one of its own (`KEY=abc`).
func mergeSiteCookies(fromConfig map[string]string, cliPairs []string) (map[string]string, error) {
	out := make(map[string]string, len(fromConfig)+len(cliPairs))
	for k, v := range fromConfig {
		out[k] = v
	}
	for _, p := range cliPairs {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		eq := strings.IndexByte(p, '=')
		if eq < 1 || eq == len(p)-1 {
			return nil, fmt.Errorf("--site-cookie: expected name=cookies (value not shown)")
		}
		name := strings.TrimSpace(p[:eq])
		value := strings.TrimSpace(p[eq+1:])
		if strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("--site-cookie %q: value must not contain a newline", name)
		}
		out[name] = value
	}
	return out, nil
}

// mergeSiteLanguages overlays CLI --site-language entries on the config map,
// shape-checking each tag before anything is fetched.
func mergeSiteLanguages(fromConfig map[string]string, cliPairs []string) (map[string]string, error) {
	out := make(map[string]string, len(fromConfig)+len(cliPairs))
	for k, v := range fromConfig {
		tag, err := scraper.NormalizeLanguage(v)
		if err != nil {
			return nil, fmt.Errorf("site_languages.%s: %w", k, err)
		}
		out[k] = tag
	}
	for _, p := range cliPairs {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		name, value, ok := strings.Cut(p, "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !ok || name == "" || value == "" {
			return nil, fmt.Errorf("--site-language: %q is not in name=language form", p)
		}
		tag, err := scraper.NormalizeLanguage(value)
		if err != nil {
			return nil, fmt.Errorf("--site-language %s: %w", name, err)
		}
		out[name] = tag
	}
	return out, nil
}

// checkSiteIDs rejects an unknown scraper ID on a --site-* flag and warns about
// one in the config file: a typo there leaves the override silently inactive.
func checkSiteIDs(c *config.Config, cmd *cobra.Command) error {
	d, _ := cmd.Flags().GetStringSlice("site-delay")
	ck, _ := cmd.Flags().GetStringArray("site-cookie")
	l, _ := cmd.Flags().GetStringSlice("site-language")
	return checkSiteIDsFor(c, d, ck, l)
}

func checkSiteIDsFor(c *config.Config, delays, cookies, languages []string) error {
	for _, in := range []struct {
		flag  string
		pairs []string
	}{{"site-delay", delays}, {"site-cookie", cookies}, {"site-language", languages}} {
		flag := in.flag
		for _, p := range in.pairs {
			name, _, hasEq := strings.Cut(strings.TrimSpace(p), "=")
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			if flag == "site-cookie" && !hasEq {
				// Without a `name=` the whole value may be the cookie itself.
				return fmt.Errorf("--site-cookie: expected name=cookies (value not shown)")
			}
			if _, err := scraper.ForID(name); err != nil {
				return fmt.Errorf("--%s: unknown scraper ID %q (see `fss list-scrapers`)", flag, name)
			}
		}
	}
	for key, ids := range map[string][]string{
		"site_delays":    mapKeys(c.SiteDelays),
		"site_cookies":   mapKeys(c.SiteCookies),
		"site_languages": mapKeys(c.SiteLanguages),
	} {
		for _, id := range ids {
			if _, err := scraper.ForID(id); err != nil {
				fmt.Fprintf(os.Stderr, "warning: config %s: unknown scraper ID %q; the override will never apply\n", key, id)
			}
		}
	}
	return nil
}

func mapKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// resolveSiteDelay returns the per-site delay for siteID, falling back to
// defaultDelay when the site has no override. A site explicitly set to 0
// disables delay even when the global default is non-zero.
func resolveSiteDelay(siteID string, defaultDelay time.Duration, perSite map[string]int) time.Duration {
	if ms, ok := perSite[siteID]; ok {
		return time.Duration(ms) * time.Millisecond
	}
	return defaultDelay
}

// stdinIsTerminal and promptIn are indirected so tests can drive the prompt.
var (
	stdinIsTerminal = func() bool {
		fi, err := os.Stdin.Stat()
		return err == nil && fi.Mode()&os.ModeCharDevice != 0
	}
	promptIn io.Reader = os.Stdin
)

// guardsFired lists the save guards a run trips, most established first: the
// first one is the refusal reason when the save is declined.
func guardsFired(cov coverage, destructive bool) []string {
	var out []string
	if (cov.fresh > 0 || !destructive) && (cov.collapsed() || destructive && (cov.smallCollapsed() || cov.agedCollapsed())) {
		out = append(out, refusalCoverageCollapse)
	}
	if cov.allNew() {
		out = append(out, refusalAllNew)
	}
	if len(cov.churnedFields()) > 0 {
		out = append(out, refusalFieldChurn)
	}
	return out
}

// guardsBlock reports whether any fired guard asks before an authoritative
// save; date-only churn does not.
func guardsBlock(guards []string, cov coverage) bool {
	for _, g := range guards {
		if g != refusalFieldChurn || cov.churnBlocks() {
			return true
		}
	}
	return false
}

func guardDeclined(reason, studioURL string, cov coverage) error {
	switch reason {
	case refusalCoverageCollapse:
		if cov.onlyAgedCollapsed() {
			return fmt.Errorf("save declined: %s were not seen again for %s", cov.aged, studioURL)
		}
	case refusalAllNew:
		return fmt.Errorf("save declined: every scene is new to %s", studioURL)
	case refusalFieldChurn:
		return fmt.Errorf("save declined: re-collected scenes changed for %s", studioURL)
	}
	return fmt.Errorf("save declined: coverage collapsed for %s", studioURL)
}

// proceedAfterCollapse reports whether to go ahead with the save after a
// coverage collapse.
func proceedAfterCollapse(ctx context.Context, cov coverage, studioURL, siteID string, destructive, force bool) bool {
	return proceedAfterGuards(ctx, cov, []string{refusalCoverageCollapse}, studioURL, siteID, destructive, force)
}

// proceedAfterGuards reports whether to go ahead with the save after one or
// more guards fired. Incremental only reports; --full/--refresh hand the
// stored scenes to an authoritative Save and ask once for all of them.
func proceedAfterGuards(ctx context.Context, cov coverage, guards []string, studioURL, siteID string, destructive, force bool) bool {
	allNew := false
	for _, g := range guards {
		allNew = allNew || g == refusalAllNew
	}
	for _, g := range guards {
		var b strings.Builder
		w := &b
		switch g {
		case refusalCoverageCollapse:
			if cov.onlyAgedCollapsed() {
				_, _ = fmt.Fprintf(w,
					"\n[warn] %s: %s were not seen again in this scrape: the site or the scraper may have changed\n",
					siteID, cov.aged)
			} else {
				_, _ = fmt.Fprintf(w,
					"\n[warn] %s: this scrape re-saw %d of %d stored scenes (%d%%) — the site or the scraper may have changed\n",
					siteID, cov.seen, cov.stored, cov.percent())
			}
			switch {
			case destructive:
				_, _ = fmt.Fprintf(w, "       this is an authoritative save: --full would drop %d stored scene(s), --refresh would mark %d deleted\n", cov.dropped, cov.stored-cov.seen)
			case !allNew:
				_, _ = fmt.Fprintf(w, "       incremental keeps the other %d, so nothing is lost; check %s if this is unexpected\n",
					cov.stored-cov.seen, studioURL)
			}
		case refusalAllNew:
			_, _ = fmt.Fprintf(w,
				"\n[warn] %s: all %d scenes this scrape collected are new, and none of the %d stored scenes came back — the scraper may have changed how it derives scene IDs\n",
				siteID, cov.fresh, cov.stored)
			if destructive {
				_, _ = fmt.Fprintln(w, "       this is an authoritative save: the stored scenes would be replaced by these, losing their first-seen dates and price history")
			} else {
				_, _ = fmt.Fprintf(w, "       incremental adds them beside the stored scenes, so the store may now hold the catalogue twice; check %s if this is unexpected\n", studioURL)
			}
		case refusalFieldChurn:
			_, _ = fmt.Fprintf(w,
				"\n[warn] %s: re-collected scenes changed %s — the scraper may be reading the wrong part of the page\n",
				siteID, strings.Join(cov.churnedFields(), ", "))
			switch {
			case destructive && cov.churnBlocks():
				_, _ = fmt.Fprintln(w, "       this is an authoritative save: the new values would replace the stored ones")
			case destructive:
				_, _ = fmt.Fprintln(w, "       dates are reported, not asked about: sites that publish only \"3 days ago\" shift them on every scrape")
			default:
				_, _ = fmt.Fprintf(w, "       incremental saves the new values over the stored ones; check %s if this is unexpected\n", studioURL)
			}
		}
		scrapeWarn(ctx, errOf(ctx), levelWarn, g, b.String())
	}
	if !destructive || !guardsBlock(guards, cov) {
		return true
	}

	if force {
		_, _ = fmt.Fprintln(errOf(ctx), "       --force given, proceeding")
		return true
	}
	if ctx.Value(noPromptKey{}) != nil {
		_, _ = fmt.Fprintln(errOf(ctx), "       stdin is reserved for --cancel-on-stdin-eof — skipping the save (pass --force to allow it unattended)")
		return false
	}
	if jsonRun(ctx) || !stdinIsTerminal() {
		_, _ = fmt.Fprintln(errOf(ctx), "       not a terminal — skipping the save (pass --force to allow it unattended)")
		return false
	}

	_, _ = fmt.Fprint(errOf(ctx), "       proceed anyway? [y/N] ")
	type answer struct {
		line string
		err  error
	}
	in := promptIn
	answered := make(chan answer, 1)
	go func() {
		line, err := bufio.NewReader(in).ReadString('\n')
		answered <- answer{line, err}
	}()
	var line string
	var err error
	select {
	case a := <-answered:
		line, err = a.line, a.err
	case <-ctx.Done():
		_, _ = fmt.Fprintln(errOf(ctx), "\n       interrupted — skipping the save")
		return false
	}
	if err != nil && line == "" {
		_, _ = fmt.Fprintln(errOf(ctx), "       no answer — skipping the save")
		return false
	}
	// English-only, deliberately: translating the prompt without also
	// translating this parser is a bug. See docs/translations.md.
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	default:
		_, _ = fmt.Fprintln(errOf(ctx), "       skipping the save")
		return false
	}
}

// sameDir reports whether a and b name one directory; scrape --db already
// holds the SQLite lock, whose file is the flat lock when the two coincide.
func sameDir(a, b string) bool {
	if ai, err := os.Stat(a); err == nil {
		if bi, err := os.Stat(b); err == nil {
			return os.SameFile(ai, bi)
		}
	}
	aa, err1 := filepath.Abs(a)
	bb, err2 := filepath.Abs(b)
	return err1 == nil && err2 == nil && filepath.Clean(aa) == filepath.Clean(bb)
}
