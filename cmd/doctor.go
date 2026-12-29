package cmd

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	cove "github.com/Anastylosis/cove-go"
	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/scraper"
)

var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Check environment health: config, database, Stash, Cove, tools",
	RunE:  runDoctor,
}

func init() {
	rootCmd.AddCommand(doctorCmd)
	doctorCmd.Flags().Bool("prune", false, "delete performer/tag/category rows no scene references any more")
	doctorCmd.Flags().StringSlice("ack", nil, "acknowledge a studio's flagged scrape history so it stops failing the check; repeatable")
	addFormatFlag(doctorCmd)
}

type doctorCheck struct {
	Section string `json:"section"`
	Name    string `json:"name"`
	// OK is false only for a failed check; a warning keeps it true.
	OK bool `json:"ok"`
	// Status is "ok", "warn" or "fail".
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
	// Acknowledged lists history flags covered by `fss doctor --ack`; they
	// are in Detail too and do not fail the check.
	Acknowledged []string `json:"acknowledged,omitempty"`
	// Notes are findings that do not fail the check: studios fss forget
	// removed whose JSON file is still in out_dir.
	Notes []string `json:"notes,omitempty"`
	// Interrupted lists every studio of the "interrupted scrapes" check;
	// Detail names only the first few.
	Interrupted []doctorInterrupted `json:"interrupted,omitempty"`
	// Duplicates lists every group of the "studios stored twice" check;
	// Detail names only the first few.
	Duplicates []doctorDuplicate `json:"duplicates,omitempty"`
}

// doctorInterrupted is one studio whose last scrape was cut off.
type doctorInterrupted struct {
	URL   string    `json:"url"`
	Since time.Time `json:"since"`
}

const (
	statusOK   = "ok"
	statusWarn = "warn"
	statusFail = "fail"
)

type doctorOpts struct {
	prune bool
	ack   []string // studio URLs to acknowledge instead of running the checks
	stash stashOpts
	cove  coveOpts
	w     io.Writer // streamed text; io.Discard when only the result matters
}

type doctorResult struct {
	AllOK  bool          `json:"allOk"` // false only when a check failed
	Checks []doctorCheck `json:"checks"`
}

// hasWarnings reports whether a passing run carried a warn check.
func (r doctorResult) hasWarnings() bool {
	for _, c := range r.Checks {
		if c.Status == statusWarn {
			return true
		}
	}
	return false
}

func doctorOptsFrom(cmd *cobra.Command) doctorOpts {
	o := doctorOpts{stash: stashOptsFrom(cmd), cove: coveOptsFrom(cmd), w: io.Discard}
	o.prune, _ = cmd.Flags().GetBool("prune")
	o.ack, _ = cmd.Flags().GetStringSlice("ack")
	return o
}

func runDoctor(cmd *cobra.Command, _ []string) error {
	o := doctorOptsFrom(cmd)
	if !jsonMode(cmd) {
		o.w = cmd.OutOrStdout()
	}
	if len(o.ack) > 0 {
		return runDoctorAck(cmd, o)
	}
	res := doctorCore(cmdContext(cmd), cfg, o)
	if jsonMode(cmd) {
		var err error
		if !res.AllOK {
			err = errors.New("one or more doctor checks failed")
		}
		return emitJSON(cmd, res, err)
	}
	w := o.w
	_, _ = fmt.Fprintln(w)
	switch {
	case res.AllOK && res.hasWarnings():
		_, _ = fmt.Fprintln(w, "Passed with warnings — see above.")
	case res.AllOK:
		_, _ = fmt.Fprintln(w, "All checks passed.")
	default:
		_, _ = fmt.Fprintln(w, "Some checks failed — see above.")
		return &exitError{code: ExitFailure, err: errors.New("one or more doctor checks failed"), reported: true}
	}
	return nil
}

func doctorCore(ctx context.Context, c *config.Config, o doctorOpts) doctorResult {
	w := o.w
	if w == nil {
		w = io.Discard
	}
	allOK := true
	checks := []doctorCheck{}
	current := ""
	section := func(name string) {
		if current != "" {
			_, _ = fmt.Fprintln(w)
		}
		current = name
		_, _ = fmt.Fprintln(w, name+":")
	}

	checkS := func(name string, fn func() (string, string)) {
		detail, st := fn()
		checks = append(checks, doctorCheck{Section: current, Name: name, OK: st != statusFail, Status: st, Detail: detail})
		status := "ok"
		switch st {
		case statusWarn:
			status = "warn"
		case statusFail:
			status = "FAIL"
			allOK = false
		}
		if detail != "" {
			_, _ = fmt.Fprintf(w, "  %-22s %s  (%s)\n", name, status, detail)
		} else {
			_, _ = fmt.Fprintf(w, "  %-22s %s\n", name, status)
		}
	}

	check := func(name string, fn func() (string, bool)) {
		checkS(name, func() (string, string) {
			d, ok := fn()
			return d, passOrFail(ok)
		})
	}

	section("Config")
	checkS("config file", func() (string, string) {
		// Load's own search order, so a file found only in XDG_CONFIG_DIRS counts.
		for _, path := range config.SearchPaths() {
			if _, err := os.Stat(path); err == nil {
				return path, statusOK
			}
		}
		return config.DefaultPath() + " — not found", statusWarn
	})
	check("scrapers registered", func() (string, bool) {
		all := scraper.All()
		return fmt.Sprintf("%d", len(all)), len(all) > 0
	})

	section("Database")
	checkS("SQLite", func() (string, string) { return sqliteCheck(c) })
	check("active store", func() (string, bool) {
		// What `fss scrape` writes to. Distinct from the "SQLite" check above,
		// which only says whether a configured database is reachable — a
		// database can be present and healthy while the flat store is still
		// the one being written.
		path, set := "", false
		if c != nil {
			path, set = c.DBSetting()
		}
		switch {
		case !set:
			return "flat JSON (no `db:` configured)", true
		case path == "":
			return "flat JSON (`db: \"\"` — set deliberately)", true
		default:
			return "SQLite", true
		}
	})
	var storeNotes []string
	check("store contents", func() (string, bool) {
		db, _, err := openConfiguredDB(c, false)
		if err != nil {
			return err.Error(), false
		}
		if db == nil {
			// Nothing to compare against. Not a failure: the flat store on its
			// own is still the supported default.
			return "no database to compare against", true
		}
		defer func() { _ = db.Close() }()

		dir := "."
		if c != nil && c.OutDir != "" {
			dir = c.OutDir
		}
		flat, broken, names, err := scanFlat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			// A database-only setup has no out_dir to compare.
			flat, broken, names, err = studioInventory{}, nil, nil, nil
		}
		if err != nil {
			return err.Error(), false
		}
		inDB, err := dbInventory(db)
		if err != nil {
			return err.Error(), false
		}

		d := diffStores(flat, inDB)
		if forgotten, err := db.Forgotten(); err == nil {
			d.noteForgotten(forgotten, names, dir)
		}
		for _, f := range d.Forgotten {
			storeNotes = append(storeNotes, f.note(dir))
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%d studio(s) in JSON, %d in the database", len(flat), len(inDB))
		if len(broken) > 0 {
			fmt.Fprintf(&b, "\n    unreadable JSON (%d): %s", len(broken), strings.Join(broken, ", "))
		}
		if d.inSync() && len(d.OnlyInDB) == 0 && len(d.Forgotten) == 0 {
			b.WriteString(" — in sync")
			return b.String(), len(broken) == 0
		}
		d.summarize(&b, 10, dir)
		// Only-in-JSON is the one that costs data visibility after the switch,
		// so it is the only state that fails the check.
		return b.String(), len(d.OnlyInFlat) == 0 && len(broken) == 0
	})
	checks[len(checks)-1].Notes = storeNotes
	check("junction foreign keys", func() (string, bool) {
		db, _, err := openConfiguredDB(c, false)
		if err != nil {
			return err.Error(), false
		}
		if db == nil {
			return "no database", true
		}
		defer func() { _ = db.Close() }()
		missing, err := db.JunctionTablesMissingCascade()
		if err != nil {
			return err.Error(), false
		}
		if len(missing) > 0 {
			return "missing ON DELETE CASCADE on " + strings.Join(missing, ", "), false
		}
		return "scene_performers, scene_tags, scene_categories, scene_external_ids cascade", true
	})
	check("vocabulary", func() (string, bool) {
		db, _, err := openConfiguredDB(c, o.prune)
		if err != nil {
			return err.Error(), false
		}
		if db == nil {
			return "no database", true
		}
		defer func() { _ = db.Close() }()

		counts, err := db.UnreferencedVocabulary()
		if err != nil {
			return err.Error(), false
		}
		total := 0
		for _, n := range counts {
			total += n
		}
		if total == 0 {
			return "no unreferenced rows", true
		}
		if !o.prune {
			// Reported, not fixed: deleting rows is the operator's call, and
			// a count on its own is often the first sign of a parser that
			// briefly wrote mangled names.
			return fmt.Sprintf("%s unreferenced (run `fss doctor --prune` to remove)", describeCounts(counts)), true
		}
		removed, err := db.PruneVocabulary()
		if err != nil {
			return err.Error(), false
		}
		return "pruned " + describeCounts(removed), true
	})
	// Shown only when a studio is stored twice.
	duplicatesCheck(c, checkS, func(d []doctorDuplicate) { checks[len(checks)-1].Duplicates = d })
	checkS("output directory", func() (string, string) {
		dir := "."
		if c != nil && c.OutDir != "" {
			dir = c.OutDir
		}
		// With a database the export creates it on demand; one that exists
		// but is unusable still fails the export after each scrape.
		missing := statusFail
		if c != nil {
			if p, set := c.DBSetting(); set && p != "" {
				missing = statusWarn
			}
		}
		info, err := os.Stat(dir)
		if err != nil {
			return dir + " — not found", missing
		}
		if !info.IsDir() {
			return dir + " — not a directory", statusFail
		}
		f, err := os.CreateTemp(dir, ".fss-doctor-*")
		if err != nil {
			return dir + " — not writable", statusFail
		}
		name := f.Name()
		_ = f.Close()
		_ = os.Remove(name)
		return dir, statusOK
	})

	// Shown only once there is a history or a mark, so a store that never ran
	// a scrape since this landed reads exactly as before.
	runs, acks, histSrc, histErr := runHistoryFor(c)
	marksDetail, marks, marked := interruptedScrapes(c)
	if histErr != nil || len(runs) > 0 || marked {
		section("Scrape history")
		historyChecks(w, histSrc, runs, acks, histErr, check, func(a []string) { checks[len(checks)-1].Acknowledged = a })
		if marked {
			checkS("interrupted scrapes", func() (string, string) { return marksDetail, statusWarn })
			for _, m := range marks {
				checks[len(checks)-1].Interrupted = append(checks[len(checks)-1].Interrupted, doctorInterrupted{URL: m.StudioURL, Since: m.Since.UTC()})
			}
		}
	}

	section("Stash")
	checkS("stash connection", func() (string, string) { return stashCheck(ctx, c, o.stash) })

	section("Cove")
	checkS("cove connection", func() (string, string) { return coveCheck(ctx, c, o.cove) })

	section("Tools")
	check("ffprobe", func() (string, bool) {
		path, err := exec.LookPath("ffprobe")
		if err != nil {
			return "not found (optional, for fss identify)", true
		}
		return path, true
	})

	section("Network")
	checkS("HTTP egress", func() (string, string) { return egressCheck(ctx) })

	return doctorResult{AllOK: allOK, Checks: checks}
}

// historyChecks names what it read and adds the run-history checks; setAcked
// attaches the acknowledged flags to the check just added.
func historyChecks(w io.Writer, src string, runs []store.RunRecord, acks []store.RunAck, histErr error, check func(string, func() (string, bool)), setAcked func([]string)) {
	if histErr != nil || len(runs) > 0 {
		_, _ = fmt.Fprintf(w, "  read from %s\n", src)
	}
	if histErr != nil {
		check("run history", func() (string, bool) { return histErr.Error(), false })
		return
	}
	if len(runs) == 0 {
		return
	}
	order, _ := byStudio(runs)
	covered := acknowledged(runs, acks)
	history := func(name string, flags []string, okText string) {
		var acked []string
		check(name, func() (string, bool) {
			d, ok, a := historyDetail(flags, len(order), okText, covered)
			acked = a
			return d, ok
		})
		setAcked(acked)
	}
	history("fill rates", fillRateDrops(runs), "no field dropped")
	history("scene counts", shrinkingCounts(runs), "none shrinking")
	history("run outcomes", failingStreaks(runs), "none failing repeatedly")
}

// openConfiguredDB opens the database named in the config, or returns nil when
// none is configured or the file does not exist (it never creates one). write
// is for the paths that change the database. The caller must Close a non-nil result.
func openConfiguredDB(c *config.Config, write bool) (*store.SQLite, string, error) {
	path := ""
	if c != nil {
		path, _ = c.DBSetting()
	}
	path = config.ResolveDBPath(path)
	if path == "" {
		return nil, "", nil
	}
	if dbMissing(path) {
		return nil, path, nil
	}
	open := openDBForRead
	if write {
		open = store.NewSQLite
	}
	db, err := open(path)
	if err != nil {
		return nil, path, err
	}
	return db, path, nil
}

// describeCounts renders a per-table breakdown in a stable order.
func describeCounts(counts map[string]int) string {
	parts := make([]string, 0, len(counts))
	for _, name := range []string{"performers", "tags", "categories"} {
		if n := counts[name]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, name))
		}
	}
	if len(parts) == 0 {
		return "nothing"
	}
	return strings.Join(parts, ", ")
}

// sqliteCheck reports whether the configured database exists and has every table.
func sqliteCheck(c *config.Config) (string, string) {
	dbPath := ""
	if c != nil {
		dbPath, _ = c.DBSetting()
	}
	if dbPath == "" {
		return "disabled (flat JSON mode)", statusOK
	}
	dbPath = config.ResolveDBPath(dbPath)
	if dbMissing(dbPath) {
		return dbPath + " — does not exist yet; `fss scrape` or `fss import` with --db creates it", statusWarn
	}
	s, err := openDBForRead(dbPath)
	if err != nil {
		return dbPath + " — " + err.Error(), statusFail
	}
	defer func() { _ = s.Close() }()
	missing, err := s.MissingTables()
	if err != nil {
		return dbPath + " — " + err.Error(), statusFail
	}
	if len(missing) > 0 {
		return dbPath + " — missing table(s): " + strings.Join(missing, ", "), statusFail
	}
	return dbPath, statusOK
}

// egressURL is what the network check fetches; tests point it elsewhere.
var egressURL = "https://api.github.com/zen"

func passOrFail(ok bool) string {
	if ok {
		return statusOK
	}
	return statusFail
}

// unreachable reports a failure to reach the network at all (no route, DNS,
// refused, timeout). A reply with an HTTP status, or a certificate problem,
// means something answered and is not "offline".
func unreachable(err error) bool {
	var se *httpx.StatusError
	if errors.As(err, &se) {
		return false
	}
	var cv *tls.CertificateVerificationError
	var ua x509.UnknownAuthorityError
	var ci x509.CertificateInvalidError
	var hn x509.HostnameError
	if errors.As(err, &cv) || errors.As(err, &ua) || errors.As(err, &ci) || errors.As(err, &hn) {
		return false
	}
	var op *net.OpError
	var dns *net.DNSError
	return errors.As(err, &op) || errors.As(err, &dns) || errors.Is(err, context.DeadlineExceeded)
}

// defaultStashURL mirrors the config default, which is set even when the
// operator has no Stash.
const defaultStashURL = "http://localhost:9999"

// stashIsBuiltInDefault is true only when nothing named the Stash URL: a
// config that sets stash.url or stash.api_key says the operator uses Stash.
func stashIsBuiltInDefault(c *config.Config, o stashOpts, u string) bool {
	return o.url == "" && u == defaultStashURL && !c.StashSetInFile()
}

func stashCheck(ctx context.Context, c *config.Config, o stashOpts) (string, string) {
	u := stashURLFor(c, o)
	if u == "" {
		return "not configured", statusOK
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	client := stashClientFor(c, o)
	if err := client.Ping(pctx); err != nil {
		// The built-in default answers only for operators who run Stash.
		if stashIsBuiltInDefault(c, o, u) {
			return u + " — not reachable (the default; set stash.url if you use Stash)", statusWarn
		}
		return u + " — not reachable", statusFail
	}
	// A build from source has no version to compare.
	if v, err := client.ServerVersion(pctx); err == nil && v.Version != "" {
		return stashVersionStatus(u, v.Version)
	}
	return u, statusOK
}

// testedStashVersion is the Stash release stash-go's queries are written for.
const testedStashVersion = "v0.32.1"

// stashVersionStatus fails on a Stash older than the tested release: it
// rejects a whole query over one field it does not have.
func stashVersionStatus(u, version string) (string, string) {
	var major, minor, wantMajor, wantMinor int
	if _, err := fmt.Sscanf(version, "v%d.%d", &major, &minor); err != nil {
		return u, statusOK
	}
	_, _ = fmt.Sscanf(testedStashVersion, "v%d.%d", &wantMajor, &wantMinor)
	switch cmp.Or(cmp.Compare(major, wantMajor), cmp.Compare(minor, wantMinor)) {
	case -1:
		return fmt.Sprintf("%s — Stash %s is too old; fss needs v%d.%d or newer", u, version, wantMajor, wantMinor), statusFail
	case 1:
		return fmt.Sprintf("%s — Stash %s; fss is tested against %s", u, version, testedStashVersion), statusWarn
	}
	return u, statusOK
}

// defaultCoveURL mirrors the config default, set even when the operator has no
// Cove.
const defaultCoveURL = "http://localhost:5073"

func coveIsBuiltInDefault(c *config.Config, o coveOpts, u string) bool {
	return o.url == "" && u == defaultCoveURL && !c.CoveSetInFile()
}

// coveCheck proves the token as well as the server: Status answers without
// one, so Probe adds an authenticated call. The token is never printed.
func coveCheck(ctx context.Context, c *config.Config, o coveOpts) (string, string) {
	u := coveURLFor(c, o)
	if u == "" {
		return "not configured", statusOK
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	st, err := newCoveTargetFor(c, o).Probe(pctx)
	if st == nil {
		if coveIsBuiltInDefault(c, o, u) {
			return u + " — not reachable (the default; set cove.url if you use Cove)", statusWarn
		}
		return u + " — not reachable", statusFail
	}
	switch {
	case st.AuthEnabled && coveAPITokenFor(c, o) == "":
		return u + " — authentication is on and no API token is set (cove.api_token or FSS_COVE_API_TOKEN)", statusFail
	case errors.Is(err, errCoveToken):
		return u + " — the API token was rejected", statusFail
	case err != nil:
		return u + " — " + err.Error(), statusFail
	case st.Version != cove.TestedCoveVersion:
		return fmt.Sprintf("%s — Cove %s; fss is tested against %s", u, st.Version, cove.TestedCoveVersion), statusWarn
	}
	return u, statusOK
}

func egressCheck(ctx context.Context) (string, string) {
	hctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := httpx.Do(hctx, client, httpx.Request{URL: egressURL, MaxAttempts: 1})
	if err != nil {
		if unreachable(err) {
			return err.Error(), statusWarn
		}
		return err.Error(), statusFail
	}
	_ = resp.Body.Close()
	return "github.com reachable", statusOK
}
