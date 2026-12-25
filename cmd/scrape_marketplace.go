package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/output"
	"github.com/Anastylosis/FSS/scraper"
)

// defaultMarketWindow is how recently a creator must have been scraped for a
// marketplace run to skip it; --stale overrides it.
const defaultMarketWindow = 30 * 24 * time.Hour

var errMarketplaceNotAlone = errors.New("a marketplace's main page must be the only target of `fss scrape`: " +
	"it cannot be combined with other URLs, --targets-from, --creator or --all-creators")

// marketplace is a run started from a marketplace's main page: its creators are
// listed, the operator is asked, and each becomes an ordinary target.
type marketplace struct {
	root   string
	dir    scraper.CreatorDirectory
	window time.Duration
	limit  int // 0: no limit
	yes    bool

	dbPath       string
	dbDefaulted  bool   // no database configured or named: the default location
	exportDBFlag string // how `fss export` names this database
	outputFlag   string

	resolved, suggested, delay time.Duration
	explicitBy                 string         // the setting that chose the delay for this site, "" when none did
	pacer                      *scraper.Pacer // the listing and every creator share it
}

// marketplaceResult is the summary's account of a marketplace run.
type marketplaceResult struct {
	URL              string `json:"url"`
	SiteID           string `json:"siteId"`
	CreatorsFound    int    `json:"creatorsFound"`
	Empty            int    `json:"empty,omitempty"`
	UpToDate         int    `json:"upToDate"`
	Due              int    `json:"due"`
	Limit            int    `json:"limit,omitempty"`
	Queued           int    `json:"queued"`
	SuggestedDelayMs int64  `json:"suggestedDelayMs"`
	DelayMs          int64  `json:"delayMs"`
	Database         string `json:"database"`
}

// marketplaceFor returns the marketplace run the targets ask for, or nil, and
// rejects the flags that cannot apply to one. It makes no request.
func marketplaceFor(o scrapeOpts, targets []scrapeTarget) (*marketplace, error) {
	if len(targets) != 1 || targets[0].market == nil {
		if o.limit != nil {
			return nil, withCode(codeInvalidArgs, errors.New("--limit applies only to a marketplace's main page (e.g. `fss scrape https://yourvids.com --limit 100`)"))
		}
		return nil, nil
	}
	switch {
	case o.targetsFrom != "":
		return nil, withCode(codeInvalidArgs, errMarketplaceNotAlone)
	case o.limit != nil && *o.limit < 1:
		return nil, withCode(codeInvalidArgs, fmt.Errorf("--limit must be at least 1, got %d", *o.limit))
	case o.db != nil && *o.db == "":
		return nil, withCode(codeInvalidArgs, errors.New(`--db="" cannot be used with a marketplace's main page: a marketplace run always writes to the SQLite database`))
	case o.name != "":
		return nil, withCode(codeInvalidArgs, errors.New("--name labels one studio and cannot be used with a marketplace's main page"))
	case o.performers != nil || o.studio != nil:
		return nil, withCode(codeInvalidArgs, errors.New("--performer and --studio would relabel every creator on the marketplace and cannot be used with its main page"))
	}
	m := &marketplace{root: targets[0].url, dir: targets[0].market, window: defaultMarketWindow, yes: o.yes, exportDBFlag: "--db"}
	if o.limit != nil {
		m.limit = *o.limit
	}
	if o.db != nil && *o.db != "default" && *o.db != "true" {
		m.exportDBFlag = "--db=" + *o.db
	}
	return m, nil
}

func refuseMarketplace(msg string) error {
	return &exitError{code: ExitRefused, err: withReason(codeRefused, refusalNotConfirmed, errors.New(msg))}
}

// confirmable refuses, before any request, a run that could not be asked.
func (m *marketplace) confirmable(ctx context.Context, o scrapeOpts) error {
	if m.yes {
		return nil
	}
	var why string
	switch {
	case o.machine:
		why = "--format json never asks"
	case ctx.Value(noPromptKey{}) != nil:
		why = "stdin is reserved for --cancel-on-stdin-eof"
	case !stdinIsTerminal():
		why = "stdin is not a terminal"
	default:
		return nil
	}
	return refuseMarketplace(fmt.Sprintf("%s is a whole marketplace, and scraping every creator on it needs a yes: %s, so pass --yes (nothing was fetched)", m.root, why))
}

// resolveDelay follows the design: a delay chosen for this site (--delay,
// --site-delay or site_delays) is honoured even below the suggestion;
// otherwise the slower of the configured default and the suggestion wins.
func (m *marketplace) resolveDelay(cliDelay bool, sites siteSettings) {
	id := m.dir.ID()
	m.suggested = m.dir.SuggestedDelay()
	m.resolved = resolveSiteDelay(id, sites.defaultDelay, sites.delays)
	if _, ok := sites.delays[id]; ok {
		m.explicitBy = "--site-delay/site_delays"
	} else if cliDelay {
		m.explicitBy = "--delay"
	}
	m.delay = m.resolved
	if m.explicitBy == "" {
		m.delay = max(m.resolved, m.suggested)
	}
	m.pacer = scraper.NewPacer(m.delay)
}

// listCreators drains the whole stream before anything else happens: a
// stalled reader can cut the list short. A list that ended with an error is
// never used, since a partial list would be scraped as if it were the site.
func (m *marketplace) listCreators(ctx context.Context) (urls []string, empty int, err error) {
	lctx, cancel := context.WithCancel(scraper.WithPacer(ctx, m.pacer))
	defer cancel()
	ch, err := m.dir.ListCreators(lctx, scraper.DirectoryOpts{Delay: m.delay})
	if err != nil {
		return nil, 0, fmt.Errorf("listing the creators of %s: %w", m.root, err)
	}
	var first error
	failed := 0
	for r := range ch {
		switch {
		case r.Err != nil:
			failed++
			if first == nil {
				first = r.Err
			}
		case r.Empty:
			empty++
		default:
			urls = append(urls, r.URL)
		}
	}
	if ctx.Err() != nil {
		return nil, 0, &exitError{code: ExitInterrupted, err: errors.New("interrupted while listing the creators; nothing was scraped")}
	}
	if first != nil {
		return nil, 0, fmt.Errorf("the creator list of %s is incomplete (%d error(s)), so nothing was scraped: %w", m.root, failed, first)
	}
	if len(urls)+empty == 0 {
		return nil, 0, fmt.Errorf("%s listed no creators, so nothing was scraped", m.root)
	}
	return urls, empty, nil
}

// lastScraped reads each studio's last complete scrape, leaving out studios
// marked in flight, without creating or locking the database, so a run that
// is declined leaves nothing behind.
func lastScraped(dbPath string) (map[string]time.Time, error) {
	if _, err := os.Stat(dbPath); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	db, err := openDBForRead(dbPath)
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}
	defer func() { _ = db.Close() }()
	studios, err := db.ListStudios()
	if err != nil {
		return nil, err
	}
	last := make(map[string]time.Time, len(studios))
	for _, s := range studios {
		if s.LastScrapedAt != nil {
			last[output.CanonicalStudioURL(s.URL)] = *s.LastScrapedAt
		}
	}
	// A studio cut off after an older complete scrape keeps that stamp; it is
	// due anyway, since the warning promises its repair on the next run.
	marks, err := db.InFlightStudios()
	if err != nil {
		return nil, err
	}
	for _, mk := range marks {
		delete(last, output.CanonicalStudioURL(mk.StudioURL))
	}
	return last, nil
}

// marketQueue splits the creators into those due and those scraped within the
// window, keeping the listing's order. T4 reorders this queue.
func marketQueue(creators []scrapeTarget, last map[string]time.Time, window time.Duration, now time.Time) (due []scrapeTarget, upToDate int) {
	for _, t := range creators {
		if when, ok := last[output.CanonicalStudioURL(t.url)]; ok && now.Sub(when) < window {
			upToDate++
			continue
		}
		due = append(due, t)
	}
	return due, upToDate
}

// expand lists the creators, warns, asks, and returns the targets to run. No
// targets and no error means there was nothing to do; the summary is written.
func (m *marketplace) expand(ctx context.Context, rep *scrapeReporter) ([]scrapeTarget, error) {
	urls, empty, err := m.listCreators(ctx)
	if err != nil {
		return nil, err
	}
	var ts targetSet
	for _, u := range urls {
		ts.add(scrapeTarget{url: normalizeInputURL(u)})
	}
	last, err := lastScraped(m.dbPath)
	if err != nil {
		return nil, err
	}
	due, upToDate := marketQueue(ts.list, last, m.window, time.Now().UTC())
	queue := due
	if m.limit > 0 && len(queue) > m.limit {
		queue = queue[:m.limit]
	}
	res := &marketplaceResult{URL: m.root, SiteID: m.dir.ID(), CreatorsFound: len(ts.list) + empty, Empty: empty,
		UpToDate: upToDate, Due: len(due), Limit: m.limit, Queued: len(queue),
		SuggestedDelayMs: m.suggested.Milliseconds(), DelayMs: m.delay.Milliseconds(), Database: m.dbPath}
	rep.sum.Marketplace = res

	if len(queue) == 0 {
		_, _ = fmt.Fprintf(rep.stderr, "%s: all %s creators were scraped within the last %s; nothing to do.\n",
			m.root, groupDigits(res.CreatorsFound-empty), humanAge(m.window))
		rep.summary(nil)
		return nil, nil
	}

	rep.warn("marketplace", m.warning(res))
	if m.outputFlag != "" {
		rep.warn("output_ignored", fmt.Sprintf("[notice] -o/--output %s is ignored: a marketplace run writes only to the database; `fss export` writes the files afterwards\n", m.outputFlag))
	}
	if m.yes {
		_, _ = fmt.Fprintln(rep.stderr, "       --yes given, starting.")
	} else if err := m.ask(ctx, rep.stderr, m.question(res)); err != nil {
		return nil, err
	}
	for i := range queue {
		d := m.delay
		queue[i].delay = &d
	}
	return queue, nil
}

func (m *marketplace) warning(r *marketplaceResult) string {
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "\n[warn] %s is the whole %s marketplace, not one studio.\n", m.root, m.dir.ID())
	found := fmt.Sprintf("%s (%s to scrape, %s already up to date", groupDigits(r.CreatorsFound), groupDigits(r.Due), groupDigits(r.UpToDate))
	if r.Empty > 0 {
		found += fmt.Sprintf(", %s with nothing to sell", groupDigits(r.Empty))
	}
	found += ")"
	if r.Limit > 0 && r.Queued < r.Due {
		found += fmt.Sprintf("; --limit %d scrapes the first %s", r.Limit, groupDigits(r.Queued))
	}
	_, _ = fmt.Fprintf(&b, "       creators found:   %s\n", found)
	yours := fmt.Sprintf("yours: %d ms", m.resolved.Milliseconds())
	switch {
	case m.explicitBy != "" && m.delay < m.suggested:
		yours += fmt.Sprintf(", set with %s, is below the suggestion; the run will use %d ms", m.explicitBy, m.delay.Milliseconds())
	case m.explicitBy != "":
		yours += fmt.Sprintf(", set with %s; the run will use %d ms", m.explicitBy, m.delay.Milliseconds())
	default:
		yours += fmt.Sprintf(" — the run will use %d ms", m.delay.Milliseconds())
	}
	_, _ = fmt.Fprintf(&b, "       suggested delay:  %d ms between requests (%s)\n", m.suggested.Milliseconds(), yours)
	_, _ = fmt.Fprintf(&b, "       estimated time:   at least %s, realistically several times that\n", roughDuration(time.Duration(r.Queued)*m.delay))
	where := "the SQLite database at " + m.dbPath
	if m.dbDefaulted {
		where += " (no database is configured, so the default location)"
	}
	_, _ = fmt.Fprintf(&b, "       storage:          %s, not JSON files.\n", where)
	_, _ = fmt.Fprintf(&b, "                         JSON / CSV files can be written from it at any time:\n")
	_, _ = fmt.Fprintf(&b, "                             fss export %s -o json,csv --out-dir <dir>\n", m.exportDBFlag)
	b.WriteString("       This is a very large operation. It can be interrupted and resumed by\n" +
		"       running the same command again. A creator that is interrupted mid-scrape\n" +
		"       is only partly stored; fss records it and re-scrapes it in full next time.\n")
	return b.String()
}

func (m *marketplace) question(r *marketplaceResult) string {
	switch {
	case r.Queued < r.Due && r.Due == r.CreatorsFound:
		return fmt.Sprintf("Scrape the first %s of %s creators?", groupDigits(r.Queued), groupDigits(r.Due))
	case r.Queued < r.Due:
		return fmt.Sprintf("Scrape the first %s of the %s creators due?", groupDigits(r.Queued), groupDigits(r.Due))
	case r.Due == r.CreatorsFound:
		return fmt.Sprintf("Scrape all %s creators?", groupDigits(r.Queued))
	}
	return fmt.Sprintf("Scrape the %s creators due?", groupDigits(r.Queued))
}

// ask reads one answer, re-asking once. Only y/yes starts the run; the parser
// is English-only, like proceedAfterGuards'.
func (m *marketplace) ask(ctx context.Context, w io.Writer, question string) error {
	in := bufio.NewReader(promptIn)
	prompt := "       " + question + " Type yes or no: "
	for attempt := 0; attempt < 2; attempt++ {
		_, _ = fmt.Fprint(w, prompt)
		a, interrupted := readAnswer(ctx, in)
		line, err := a.line, a.err
		if interrupted {
			_, _ = fmt.Fprintln(w)
			return &exitError{code: ExitInterrupted, err: errors.New("interrupted at the marketplace question; nothing was scraped")}
		}
		if err != nil && line == "" {
			_, _ = fmt.Fprintln(w)
			return refuseMarketplace("no answer to the marketplace question; nothing was scraped")
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "y", "yes":
			return nil
		case "", "n", "no":
			return refuseMarketplace("not confirmed; nothing was scraped")
		}
		prompt = "       Please type yes or no: "
	}
	return refuseMarketplace("no yes or no answer; nothing was scraped")
}

type promptAnswer struct {
	line string
	err  error
}

func readAnswer(ctx context.Context, in *bufio.Reader) (promptAnswer, bool) {
	got := make(chan promptAnswer, 1)
	go func() {
		l, e := in.ReadString('\n')
		got <- promptAnswer{l, e}
	}()
	select {
	case a := <-got:
		return a, false
	case <-ctx.Done():
		return promptAnswer{}, true
	}
}

// groupDigits writes 15394 as 15,394.
func groupDigits(n int) string {
	s := fmt.Sprint(n)
	if n < 0 {
		return "-" + groupDigits(-n)
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// roughDuration renders an estimate at two units at most: "8h 33m", "3d 2h".
func roughDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd %dh", int(d.Hours())/24, int(d.Hours())%24)
}
