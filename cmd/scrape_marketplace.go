package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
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
	// shortcut skips creators the site's activity source shows as unchanged
	// (--refresh-shortcut).
	shortcut bool

	dbPath       string
	dbDefaulted  bool   // no database configured or named: the default location
	exportDBFlag string // how `fss export` names this database
	outputFlag   string

	resolved, suggested, delay time.Duration
	explicitBy                 string         // the setting that chose the delay for this site, "" when none did
	pacer                      *scraper.Pacer // the listing and every creator share it
	progress                   io.Writer      // text-mode stderr for listing progress; nil for none

	repairs []scrapeTarget // queued creators an earlier run cut off; the queue's head
	// chronic holds the queued creators whose last run already ended
	// incomplete: a refusal from them is no evidence of a new block.
	chronic map[string]bool
}

const maxRepairsListed = 10

// listProgressEvery is how often a listing in progress says how far it got;
// tests shorten it.
var listProgressEvery = 30 * time.Second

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
	// Repairs is how many queued creators were cut off by an earlier run.
	Repairs int `json:"repairs,omitempty"`
	// Unchanged is how many creators past the window the refresh shortcut
	// skipped; RefreshShortcut says whether it was tried and how it went.
	Unchanged       int              `json:"unchanged,omitempty"`
	RefreshShortcut *refreshShortcut `json:"refreshShortcut,omitempty"`
	// Stopped is set when the run ended before its queue was done.
	Stopped *marketStop `json:"stopped,omitempty"`
}

// marketStop is how a marketplace run that ended early left its queue:
// finished + remaining is always queued.
type marketStop struct {
	Reason    string `json:"reason"` // stopInterrupted or stopBlocked
	Finished  int    `json:"finished"`
	Remaining int    `json:"remaining"`
	CutOff    string `json:"cutOff,omitempty"`
	Blocked   int    `json:"blocked,omitempty"`
}

const (
	stopInterrupted = "interrupted"
	stopBlocked     = "blocked"
	reasonBlocked   = "blocked"

	// blockBreakerAfter consecutive blocked creators stop a marketplace run.
	blockBreakerAfter = 3
)

// marketRun is a marketplace run's state across its targets; ordinary runs
// have none.
type marketRun struct {
	res         *marketplaceResult
	chronic     map[string]bool // marketplace.chronic
	finished    int
	blocked     int // consecutive creators that failed as blocked
	tripped     bool
	cutOff      string
	cutOffIndex int
}

// isBlockedStatus reports whether err carries an HTTP 403 or 429 anywhere in
// its tree: httpx ends a retried 429 in a join of its attempts.
func isBlockedStatus(err error) bool {
	if err == nil {
		return false
	}
	if se, ok := err.(*httpx.StatusError); ok { //nolint:errorlint // walks the tree itself
		return se.StatusCode == http.StatusForbidden || se.StatusCode == http.StatusTooManyRequests
	}
	switch u := err.(type) { //nolint:errorlint // walks the tree itself
	case interface{ Unwrap() []error }:
		for _, e := range u.Unwrap() {
			if isBlockedStatus(e) {
				return true
			}
		}
	case interface{ Unwrap() error }:
		return isBlockedStatus(u.Unwrap())
	}
	return false
}

// step accounts for one finished target and reports whether the breaker
// tripped. A creator that ended incomplete, failed or partial, with every
// lost page a 403 or 429 counts as blocked: a ban may let page 1 through.
// Only a change is evidence: a creator whose last run before this one already
// ended incomplete (a private or banned profile) neither counts nor resets.
// Anything else resets the count.
func (mr *marketRun) step(i int, tgt scrapeTarget, oc *targetOutcome, status string) bool {
	switch {
	case status != statusInterrupted:
		mr.finished++
	case oc.haveCov && oc.inFlight:
		mr.cutOff, mr.cutOffIndex = tgt.url, i+1
	}
	refused := endedIncomplete(status) && oc.haveCov && oc.cov.blocked
	switch {
	case refused && mr.chronic[output.CanonicalStudioURL(tgt.url)]:
	case refused:
		mr.blocked++
	default:
		mr.blocked = 0
	}
	mr.tripped = mr.blocked >= blockBreakerAfter
	return mr.tripped
}

// stop records and prints how the run left its queue.
func (mr *marketRun) stop(rep *scrapeReporter) {
	queued := mr.res.Queued
	s := &marketStop{Reason: stopInterrupted, Finished: mr.finished, Remaining: queued - mr.finished, CutOff: mr.cutOff}
	if mr.tripped {
		s.Reason, s.Blocked = stopBlocked, mr.blocked
	}
	mr.res.Stopped = s
	fin := fmt.Sprintf("%s of %s creators finished, %s remain", groupDigits(s.Finished), groupDigits(queued), groupDigits(s.Remaining))
	var b strings.Builder
	switch {
	case mr.tripped:
		_, _ = fmt.Fprintf(&b, "\n[warn] stopped: %d creators in a row were refused with HTTP 403 or 429, so %s is probably blocking this run\n", s.Blocked, mr.res.SiteID)
		b.WriteString("       (a creator refused on its previous run too, such as a private profile, is not counted).\n")
		b.WriteString("       Carrying on against a ban only deepens it.\n")
		_, _ = fmt.Fprintf(&b, "       %s; the %d refused creators were not marked as scraped and will be retried.\n", fin, s.Blocked)
		b.WriteString("       Wait some hours, then run the same command again to continue; a longer --delay may help.\n")
	case s.CutOff != "":
		_, _ = fmt.Fprintf(&b, "\n[warn] interrupted while scraping %s\n", s.CutOff)
		_, _ = fmt.Fprintf(&b, "       (%s creator %s of %s): it is only partly stored.\n", mr.res.SiteID, groupDigits(mr.cutOffIndex), groupDigits(queued))
		_, _ = fmt.Fprintf(&b, "       %s. Run the same command again to continue;\n", fin)
		b.WriteString("       this creator will be re-scraped in full first.\n")
	default:
		_, _ = fmt.Fprintf(&b, "\n[warn] interrupted: %s.\n", fin)
		b.WriteString("       Run the same command again to continue.\n")
	}
	rep.warn("marketplace_stopped", b.String())
}

// marketplaceFor returns the marketplace run the targets ask for, or nil, and
// rejects the flags that cannot apply to one. It makes no request.
func marketplaceFor(o scrapeOpts, targets []scrapeTarget) (*marketplace, error) {
	if len(targets) != 1 || targets[0].market == nil {
		if o.limit != nil {
			return nil, withCode(codeInvalidArgs, errors.New("--limit applies only to a marketplace's main page (e.g. `fss scrape https://yourvids.com --limit 100`)"))
		}
		if o.shortcut {
			return nil, withCode(codeInvalidArgs, errors.New("--refresh-shortcut applies only to a marketplace's main page"))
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
	m := &marketplace{root: targets[0].url, dir: targets[0].market, window: defaultMarketWindow, yes: o.yes, shortcut: o.shortcut, exportDBFlag: "--db"}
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
	start := time.Now()
	var tick <-chan time.Time
	if m.progress != nil {
		_, _ = fmt.Fprintf(m.progress, "Listing the creators of %s ...\n", m.root)
		t := time.NewTicker(listProgressEvery)
		defer t.Stop()
		tick = t.C
	}
	for {
		var r scraper.CreatorResult
		var ok bool
		select {
		case r, ok = <-ch:
		case <-tick:
			_, _ = fmt.Fprintf(m.progress, "  %s creators found so far (%s elapsed)\n",
				groupDigits(len(urls)+empty), time.Since(start).Round(time.Second))
			continue
		}
		if !ok {
			break
		}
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

// queueState is what the database says about the studios a marketplace run
// orders: keyed by canonical studio URL.
type queueState struct {
	last    map[string]time.Time     // last complete scrape
	runs    map[string]store.LastRun // last run and last attempt; interrupts are no attempt
	marked  map[string]bool          // cut off mid-scrape
	studios []models.Studio
	rows    map[string]bool // canonical URLs with a studio row

	// For a creator with no studio row, its runs and mark under another
	// spelling, keyed by identity; nil without an identifier.
	idf        studioIdentifier
	runsByID   map[string]store.LastRun
	markedByID map[string]bool
}

// readQueueState reads the studios, their marks and their last runs in one
// open, without creating or locking the database, so a run that is declined
// leaves nothing behind. A missing database is an empty state. idf may be nil.
func readQueueState(dbPath string, idf studioIdentifier) (queueState, error) {
	q := queueState{idf: idf}
	if _, err := os.Stat(dbPath); errors.Is(err, fs.ErrNotExist) {
		return q, nil
	}
	db, err := openDBForRead(dbPath)
	if err != nil {
		return q, fmt.Errorf("opening database: %w", err)
	}
	defer func() { _ = db.Close() }()
	if q.studios, err = db.ListStudios(); err != nil {
		return q, err
	}
	q.last = make(map[string]time.Time, len(q.studios))
	q.rows = make(map[string]bool, len(q.studios))
	for _, s := range q.studios {
		key := output.CanonicalStudioURL(s.URL)
		q.rows[key] = true
		if s.LastScrapedAt != nil {
			q.last[key] = *s.LastScrapedAt
		}
	}
	marks, err := db.InFlightStudios()
	if err != nil {
		return q, err
	}
	q.marked = make(map[string]bool, len(marks))
	for _, mk := range marks {
		q.marked[output.CanonicalStudioURL(mk.StudioURL)] = true
	}
	// An interrupt says nothing about the creator, so it is no attempt.
	runs, err := db.LastRuns(statusInterrupted)
	if err != nil {
		return q, err
	}
	q.runs = make(map[string]store.LastRun, len(runs))
	for u, r := range runs {
		q.runs[output.CanonicalStudioURL(u)] = r
	}
	if idf != nil {
		q.runsByID, q.markedByID = map[string]store.LastRun{}, map[string]bool{}
		for u, r := range q.runs {
			id := idf.StudioIdentity(u)
			if prev, seen := q.runsByID[id]; id != "" && (!seen || r.Started.After(prev.Started)) {
				q.runsByID[id] = r
			}
		}
		for u := range q.marked {
			if id := idf.StudioIdentity(u); id != "" {
				q.markedByID[id] = true
			}
		}
	}
	return q, nil
}

// creator is what the state says about one listed creator. A creator with
// no studio row is matched by identity too, so an always-failing creator
// keeps its history when the listing respells it.
func (q queueState) creator(u string) (stamp time.Time, stamped, marked bool, run store.LastRun) {
	key := output.CanonicalStudioURL(u)
	stamp, stamped = q.last[key]
	marked, run = q.marked[key], q.runs[key]
	if q.idf == nil || q.rows[key] {
		return stamp, stamped, marked, run
	}
	if id := q.idf.StudioIdentity(u); id != "" {
		marked = marked || q.markedByID[id]
		if r, ok := q.runsByID[id]; ok && (run.Latest == "" || r.Started.After(run.Started)) {
			run = r
		}
	}
	return stamp, stamped, marked, run
}

// endedIncomplete reports a run status that lost something.
func endedIncomplete(status string) bool { return status == statusFailed || status == statusPartial }

// marketQueue orders the creators due: those cut off mid-scrape first (always
// due, whatever their stamp), then those never scraped and never tried, then
// the stale ones oldest first, then those never scraped whose last attempt
// failed, oldest attempt first, then those cut off whose repair has since
// failed again; otherwise the listing's order holds. A creator that always
// fails so never holds the head of the queue. Creators scraped within the
// window are left out. The first repairs entries are the cut-off ones.
func marketQueue(creators []scrapeTarget, q queueState, window time.Duration, now time.Time) (due []scrapeTarget, upToDate, repairs int) {
	type entry struct {
		t     scrapeTarget
		group int
		when  time.Time
	}
	var es []entry
	for _, t := range creators {
		when, ok, marked, run := q.creator(t.url)
		switch {
		case marked && endedIncomplete(run.Latest):
			es = append(es, entry{t: t, group: 4})
		case marked:
			es = append(es, entry{t: t, group: 0})
			repairs++
		case !ok && run.Status != "":
			es = append(es, entry{t: t, group: 3, when: run.Started})
		case !ok:
			es = append(es, entry{t: t, group: 1})
		case now.Sub(when) < window:
			upToDate++
		default:
			es = append(es, entry{t: t, group: 2, when: when})
		}
	}
	sort.SliceStable(es, func(i, j int) bool {
		if es[i].group != es[j].group {
			return es[i].group < es[j].group
		}
		return es[i].when.Before(es[j].when)
	})
	due = make([]scrapeTarget, len(es))
	for i, e := range es {
		due[i] = e.t
	}
	return due, upToDate, repairs
}

// targets lists the creators as ordinary targets, in the listing's order,
// each normalised and de-duplicated as `fss scrape` adds them.
func (m *marketplace) targets(ctx context.Context) (creators []scrapeTarget, empty int, err error) {
	urls, empty, err := m.listCreators(ctx)
	if err != nil {
		return nil, 0, err
	}
	ts := targetSet{prefer: m.preferredURL}
	for _, u := range urls {
		ts.add(scrapeTarget{url: normalizeInputURL(u)})
	}
	return ts.list, empty, nil
}

// preferredURL is scraper.PreferredStudioURL without its registry scan: the
// scraper is already known. A URL it does not claim takes the generic path.
func (m *marketplace) preferredURL(u string) string {
	if !m.dir.MatchesURL(u) {
		return scraper.PreferredStudioURL(u)
	}
	if c, ok := m.dir.(scraper.StudioURLCanonicalizer); ok {
		if p := c.PreferredStudioURL(u); p != "" {
			return p
		}
	}
	return u
}

// dueFrom is the queue a run would scrape now, read from the database
// without writing to it; a missing database makes every creator due. Creators
// the refresh shortcut clears are left out of the queue and counted apart.
func (m *marketplace) dueFrom(ctx context.Context, creators []scrapeTarget) (dueQueue, error) {
	var dq dueQueue
	idf, _ := m.dir.(studioIdentifier)
	q, err := readQueueState(m.dbPath, idf)
	if err != nil {
		return dq, err
	}
	if idf != nil {
		creators = adoptStoredSpellings(creators, idf, storedSpellings(q.studios, idf))
	}
	now := time.Now().UTC()
	skip, sc, err := m.unchangedCreators(ctx, creators, q, now)
	if err != nil {
		return dq, err
	}
	dq.shortcut = sc
	if len(skip) > 0 {
		kept := make([]scrapeTarget, 0, len(creators))
		for _, t := range creators {
			if skip[m.identityOf(t.url)] {
				dq.unchanged++
				continue
			}
			kept = append(kept, t)
		}
		creators = kept
	}
	dq.due, dq.upToDate, dq.repairs = marketQueue(creators, q, m.window, now)
	m.chronic = map[string]bool{}
	for _, t := range dq.due {
		if _, _, _, run := q.creator(t.url); endedIncomplete(run.Status) {
			m.chronic[output.CanonicalStudioURL(t.url)] = true
		}
	}
	return dq, nil
}

// expand lists the creators, warns, asks, and returns the targets to run. No
// targets and no error means there was nothing to do; the summary is written.
func (m *marketplace) expand(ctx context.Context, rep *scrapeReporter) ([]scrapeTarget, error) {
	creators, empty, err := m.targets(ctx)
	if err != nil {
		return nil, err
	}
	dq, err := m.dueFrom(ctx, creators)
	if err != nil {
		return nil, err
	}
	due, upToDate, repairs := dq.due, dq.upToDate, dq.repairs
	queue := due
	if m.limit > 0 && len(queue) > m.limit {
		queue = queue[:m.limit]
	}
	repairs = min(repairs, len(queue))
	res := &marketplaceResult{URL: m.root, SiteID: m.dir.ID(), CreatorsFound: len(creators) + empty, Empty: empty,
		UpToDate: upToDate, Due: len(due), Limit: m.limit, Queued: len(queue),
		SuggestedDelayMs: m.suggested.Milliseconds(), DelayMs: m.delay.Milliseconds(), Database: m.dbPath,
		Repairs: repairs, Unchanged: dq.unchanged, RefreshShortcut: dq.shortcut}
	rep.sum.Marketplace = res
	m.repairs = queue[:repairs]

	switch {
	case len(queue) == 0 && res.Unchanged > 0:
		_, _ = fmt.Fprintf(rep.stderr, "%s: nothing to do: of %s creators, %s were scraped within the last %s and %s have no video newer than\n"+
			"their last scrape in the site's video sitemap (without --refresh-shortcut they are visited).\n",
			m.root, groupDigits(res.CreatorsFound-empty), groupDigits(upToDate), humanAge(m.window), groupDigits(res.Unchanged))
		rep.summary(nil)
		return nil, nil
	case len(queue) == 0:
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
	if r.Unchanged > 0 {
		found += fmt.Sprintf(", %s unchanged", groupDigits(r.Unchanged))
	}
	if r.Empty > 0 {
		found += fmt.Sprintf(", %s with nothing to sell", groupDigits(r.Empty))
	}
	found += ")"
	if r.Limit > 0 && r.Queued < r.Due {
		found += fmt.Sprintf("; --limit %d scrapes the first %s", r.Limit, groupDigits(r.Queued))
	}
	_, _ = fmt.Fprintf(&b, "       creators found:   %s\n", found)
	b.WriteString(shortcutLine(r.RefreshShortcut, r.Unchanged))
	if n := len(m.repairs); n > 0 {
		_, _ = fmt.Fprintf(&b, "       repaired first:   %s cut off mid-scrape by an earlier run, re-scraped in full:\n", groupDigits(n)+" "+nounFor(n, "creator"))
		for i, t := range m.repairs {
			if i == maxRepairsListed {
				_, _ = fmt.Fprintf(&b, "                             and %s more\n", groupDigits(n-i))
				break
			}
			_, _ = fmt.Fprintf(&b, "                             %s\n", t.url)
		}
	}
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
	b.WriteString("                         (a floor of one request per creator; more on some sites)\n")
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

// studioIdentifier is implemented by a directory whose site serves one studio
// at several URLs (a slug that changes, a bare ID form). The identity is only
// compared, never stored.
type studioIdentifier interface {
	StudioIdentity(studioURL string) string
}

// storedSpellings maps each stored studio's identity to the URL it is stored
// under; of two rows for one studio, the one scraped last wins.
func storedSpellings(studios []models.Studio, idf studioIdentifier) map[string]string {
	out := map[string]string{}
	when := map[string]time.Time{}
	for _, s := range studios {
		id := idf.StudioIdentity(s.URL)
		if id == "" {
			continue
		}
		var t time.Time
		if s.LastScrapedAt != nil {
			t = *s.LastScrapedAt
		}
		if prev, ok := out[id]; !ok || t.After(when[id]) || (t.Equal(when[id]) && s.URL < prev) {
			out[id], when[id] = s.URL, t
		}
	}
	return out
}

// adoptStoredSpellings scrapes a listed creator under the URL it is already
// stored under, so a new spelling never becomes a second studio.
func adoptStoredSpellings(creators []scrapeTarget, idf studioIdentifier, stored map[string]string) []scrapeTarget {
	if len(stored) == 0 {
		return creators
	}
	out := slices.Clone(creators)
	for i := range out {
		if u, ok := stored[idf.StudioIdentity(out[i].url)]; ok {
			out[i].url = u
		}
	}
	return out
}
