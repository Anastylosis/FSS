package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
)

// discoverRun drives the real command, keeping stderr apart from stdout.
func discoverRun(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	t.Setenv("FSS_NO_NOTICES", "1")
	var eb bytes.Buffer
	defer func() {
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		resetAllFlags(rootCmd)
	}()
	rootCmd.SetOut(nil)
	resetAllFlags(rootCmd)
	rootCmd.SetErr(&eb)
	rootCmd.SetArgs(append([]string{"discover"}, args...))
	stdout = captureStdout(t, func() { err = rootCmd.Execute() })
	return stdout, eb.String(), err
}

// discoverSite is a marketplace of a, b, c, d (and one empty creator) with a
// database: a is fresh, b is old, c was cut off, d was never scraped.
func discoverSite(t *testing.T, withDB bool) (s *mdSite, db string) {
	t.Helper()
	isolateConfig(t)
	s = useMarketplace(t, "a", "b", "c", "d")
	s.empty = 1
	db = filepath.Join(t.TempDir(), "m.db")
	if !withDB {
		return s, db
	}
	st, err := store.NewSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	recent := time.Now().UTC().Add(-time.Hour)
	old := recent.Add(-40 * 24 * time.Hour)
	for slug, at := range map[string]time.Time{"a": recent, "b": old, "c": recent} {
		u := s.root() + "/c/" + slug
		if err := st.UpsertStudio(store.KeyFor(u), models.Studio{URL: u, SiteID: "mktdir", AddedAt: at, LastScrapedAt: &at}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.MarkInFlight(store.KeyFor(s.root()+"/c/c"), recent); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	return s, db
}

func slugs(s *mdSite, out string) []string {
	var got []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if l != "" {
			got = append(got, strings.TrimPrefix(l, s.root()+"/c/"))
		}
	}
	return got
}

func TestDiscoverText(t *testing.T) {
	s, _ := discoverSite(t, false)
	out, errOut, err := discoverRun(t, s.root())
	if err != nil {
		t.Fatal(err)
	}
	if got := slugs(s, out); !reflect.DeepEqual(got, []string{"a", "b", "c", "d"}) {
		t.Errorf("stdout = %q", out)
	}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if !strings.HasPrefix(l, s.root()+"/c/") {
			t.Errorf("stdout carries more than creator URLs: %q", l)
		}
	}
	if want := "Listing the creators of " + s.root() + " ...\n4 creators (1 more with nothing to sell, not listed)\n"; errOut != want {
		t.Errorf("stderr = %q, want %q", errOut, want)
	}
	if s.total() != 1 || s.count("/creators") != 1 || s.sceneHits() != 0 {
		t.Errorf("requests = %v, want only the listing", s.hits)
	}

	out, _, err = discoverRun(t, s.root(), "--count")
	if err != nil || out != "4\n" {
		t.Errorf("--count: %q, %v", out, err)
	}
}

func TestDiscoverDueMatchesMarketQueue(t *testing.T) {
	s, db := discoverSite(t, true)
	out, errOut, err := discoverRun(t, s.root(), "--due", "--db="+db)
	if err != nil {
		t.Fatal(err)
	}

	creators := []scrapeTarget{{url: s.root() + "/c/a"}, {url: s.root() + "/c/b"}, {url: s.root() + "/c/c"}, {url: s.root() + "/c/d"}}
	q, err := readQueueState(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	due, upToDate, repairs := marketQueue(creators, q, defaultMarketWindow, time.Now().UTC())
	var want []string
	for _, d := range due {
		want = append(want, strings.TrimPrefix(d.url, s.root()+"/c/"))
	}
	if got := slugs(s, out); !reflect.DeepEqual(got, want) || !reflect.DeepEqual(want, []string{"c", "d", "b"}) {
		t.Errorf("--due = %v, marketQueue = %v", got, want)
	}
	if upToDate != 1 || repairs != 1 {
		t.Errorf("upToDate %d repairs %d", upToDate, repairs)
	}
	if want := "Listing the creators of " + s.root() + " ...\n3 of 4 creators due (1 more with nothing to sell, not listed)\n"; errOut != want {
		t.Errorf("stderr = %q", errOut)
	}

	out, _, err = discoverRun(t, s.root(), "--due", "--count", "--db="+db)
	if err != nil || out != "3\n" {
		t.Errorf("--due --count: %q, %v", out, err)
	}
	// A 30-minute window makes a (stamped an hour ago) due too.
	out, _, err = discoverRun(t, s.root(), "--due", "--stale", "30m", "--db="+db)
	if err != nil || !reflect.DeepEqual(slugs(s, out), []string{"c", "d", "b", "a"}) {
		t.Errorf("--stale 30m: %q, %v", out, err)
	}
	if _, _, err = discoverRun(t, s.root(), "--stale", "30m"); err == nil || toJSONError(err).Code != codeInvalidArgs {
		t.Errorf("--stale without --due: %v", err)
	}
}

func TestDiscoverDueWithoutDatabase(t *testing.T) {
	s, db := discoverSite(t, false)
	out, _, err := discoverRun(t, s.root(), "--due", "--db="+db)
	if err != nil || !reflect.DeepEqual(slugs(s, out), []string{"a", "b", "c", "d"}) {
		t.Fatalf("%q, %v", out, err)
	}
	if _, err := os.Stat(db); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("database created: %v", err)
	}
	// The default location is not created either.
	if _, _, err := discoverRun(t, s.root(), "--due"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(config.DefaultDBPath())); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("default database directory created: %v", err)
	}
}

func snapshotDir(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	snap := map[string][]byte{}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		snap[e.Name()] = b
	}
	return snap
}

func TestDiscoverDueLeavesDatabaseUntouched(t *testing.T) {
	s, db := discoverSite(t, true)
	before := snapshotDir(t, filepath.Dir(db))
	for _, args := range [][]string{{"--due"}, {"--due", "--count"}, {"--format", "json"}} {
		if _, _, err := discoverRun(t, append([]string{s.root(), "--db=" + db}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	after := snapshotDir(t, filepath.Dir(db))
	if !reflect.DeepEqual(before, after) {
		var names []string
		for n := range after {
			names = append(names, n)
		}
		t.Errorf("database directory changed: before %d files, after %v", len(before), names)
	}
}

func TestDiscoverIncompleteListPrintsNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*mdSite)
		want string
	}{
		{"error after creators", func(s *mdSite) { s.failAfter = true }, "incomplete"},
		{"no creators", func(s *mdSite) { s.creators, s.empty = nil, 0 }, "listed no creators"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := discoverSite(t, false)
			tc.set(s)
			out, _, err := discoverRun(t, s.root())
			if err == nil || !strings.Contains(err.Error(), tc.want) || exitCodeOf(err) != ExitFailure {
				t.Fatalf("exit %d: %v", exitCodeOf(err), err)
			}
			if out != "" {
				t.Errorf("stdout carries a list: %q", out)
			}
			out, _, err = discoverRun(t, s.root(), "--format", "json")
			var env struct {
				OK     bool `json:"ok"`
				Result any  `json:"result"`
			}
			if jerr := json.Unmarshal([]byte(out), &env); jerr != nil || env.OK || env.Result != nil || err == nil {
				t.Errorf("json: %q, %v", out, err)
			}
		})
	}
}

func TestDiscoverInterruptedPrintsNothing(t *testing.T) {
	s, _ := discoverSite(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := discoverCore(ctx, pkgbCfg(), discoverOpts{url: s.root()})
	if exitCodeOf(err) != ExitInterrupted || len(res.listed) != 0 || res.Creators != nil {
		t.Errorf("exit %d, %d listed: %v", exitCodeOf(err), len(res.listed), err)
	}
}

func TestDiscoverUnsupportedURL(t *testing.T) {
	isolateConfig(t)
	out, _, err := discoverRun(t, "https://example.com/")
	if err == nil || toJSONError(err).Code != codeUnsupportedURL || exitCodeOf(err) != ExitFailure || out != "" {
		t.Fatalf("exit %d, stdout %q: %v", exitCodeOf(err), out, err)
	}
	for _, id := range []string{"yourvids", "mktdir"} {
		if !strings.Contains(err.Error(), id) {
			t.Errorf("%q is not listed as a supported marketplace: %v", id, err)
		}
	}
	// A creator's page is no marketplace either.
	if _, _, err := discoverRun(t, "https://yourvids.com/somecreator"); err == nil || toJSONError(err).Code != codeUnsupportedURL {
		t.Errorf("creator page: %v", err)
	}
	for _, args := range [][]string{{}, {"a", "b"}} {
		if _, _, err := discoverRun(t, args...); err == nil || toJSONError(classifyPreRun(err)).Code != codeInvalidArgs {
			t.Errorf("%d arguments: %v", len(args), err)
		}
	}
}

func TestDiscoverDelayResolvesLikeScrape(t *testing.T) {
	s, db := discoverSite(t, false)
	s.suggested = 2 * time.Second
	decode := func(args ...string) discoverJSON {
		t.Helper()
		out, _, err := discoverRun(t, append([]string{s.root(), "--format", "json", "--db=" + db}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return decodeDiscover(t, out)
	}
	if r := decode(); r.DelayMs != 2000 || r.YourDelayMs != 500 || r.DelaySetBy != "" || r.EstimateSeconds != 8 {
		t.Errorf("default: %+v", r)
	}
	if r := decode("--delay", "100"); r.DelayMs != 100 || r.DelaySetBy != "--delay" || r.EstimateSeconds != 0 {
		t.Errorf("--delay: %+v", r)
	}
	if r := decode("--delay", "100", "--site-delay", "mktdir=3000"); r.DelayMs != 3000 || r.DelaySetBy != "--site-delay/site_delays" || r.EstimateSeconds != 12 {
		t.Errorf("--site-delay: %+v", r)
	}
	if s.listDelay != 3000*time.Millisecond {
		t.Errorf("the listing used %s", s.listDelay)
	}
	if _, _, err := discoverRun(t, s.root(), "--site-delay", "nosuch=1"); err == nil || toJSONError(err).Code != codeInvalidArgs {
		t.Errorf("unknown site: %v", err)
	}
}

type discoverJSON struct {
	URL               string    `json:"url"`
	SiteID            string    `json:"siteId"`
	CreatorsFound     int       `json:"creatorsFound"`
	Empty             int       `json:"empty"`
	UpToDate          int       `json:"upToDate"`
	Due               int       `json:"due"`
	Repairs           int       `json:"repairs"`
	RepairURLs        []string  `json:"repairUrls"`
	SuggestedDelayMs  int64     `json:"suggestedDelayMs"`
	YourDelayMs       int64     `json:"yourDelayMs"`
	DelayMs           int64     `json:"delayMs"`
	DelaySetBy        string    `json:"delaySetBy"`
	EstimateSeconds   int64     `json:"estimateSeconds"`
	Database          string    `json:"database"`
	DatabaseDefaulted bool      `json:"databaseDefaulted"`
	Creators          *[]string `json:"creators"`
}

func decodeDiscover(t *testing.T, out string) discoverJSON {
	t.Helper()
	var env struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || !env.OK {
		t.Fatalf("envelope %q: %v", out, err)
	}
	var r discoverJSON
	dec := json.NewDecoder(bytes.NewReader(env.Result))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		t.Fatalf("result %s: %v", env.Result, err)
	}
	return r
}

func TestDiscoverJSONNumbersMatchTheScrapeWarning(t *testing.T) {
	s, db := discoverSite(t, true)
	out, _, err := discoverRun(t, s.root(), "--format", "json", "--db="+db)
	if err != nil {
		t.Fatal(err)
	}
	r := decodeDiscover(t, out)
	if r.CreatorsFound != 5 || r.Empty != 1 || r.UpToDate != 1 || r.Due != 3 || r.Repairs != 1 ||
		len(r.RepairURLs) != 1 || r.EstimateSeconds != 6 || r.Creators == nil || len(*r.Creators) != 4 {
		t.Errorf("%+v", r)
	}

	// The same database through the scrape warning.
	run := mdRun(t, s, filepath.Dir(db), true, "no\n", func(o *scrapeOpts) { o.db = &db })
	for _, want := range []string{"creators found:   5 (3 to scrape, 1 already up to date, 1 with nothing to sell)", "at least 6s", "the run will use 2000 ms"} {
		if !strings.Contains(run.stderr, want) {
			t.Errorf("warning lacks %q:\n%s", want, run.stderr)
		}
	}

	out, _, err = discoverRun(t, s.root(), "--format", "json", "--db="+db, "--due")
	if err != nil {
		t.Fatal(err)
	}
	if r = decodeDiscover(t, out); r.Creators == nil || len(*r.Creators) != 3 || r.Due != 3 {
		t.Errorf("--due: %+v", r)
	}
	out, _, err = discoverRun(t, s.root(), "--format", "json", "--db="+db, "--count")
	if err != nil || strings.Contains(out, `"creators"`) {
		t.Errorf("--count: %q, %v", out, err)
	}
}

var reMarketList = regexp.MustCompile(`works on: [a-z0-9, ]+`)

func TestGoldenDiscover(t *testing.T) {
	s, db := discoverSite(t, true)
	dir := filepath.Dir(db)
	norm := func(out string) string {
		return normalizeOut(reMarketList.ReplaceAllString(out, "works on: <IDS>"), dir)
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"discover.text", []string{s.root()}},
		{"discover_count.text", []string{s.root(), "--count"}},
		{"discover_due.text", []string{s.root(), "--due", "--db=" + db}},
		{"discover.json", []string{s.root(), "--format", "json", "--db=" + db}},
		{"discover_due.json", []string{s.root(), "--format", "json", "--due", "--db=" + db}},
		{"discover_count.json", []string{s.root(), "--format", "json", "--count", "--db=" + db}},
		{"discover_unsupported.json", []string{"https://example.com/", "--format", "json"}},
	} {
		out, _, err := discoverRun(t, tc.args...)
		if err != nil && !strings.Contains(tc.name, "unsupported") {
			t.Fatalf("%s: %v", tc.name, err)
		}
		checkGolden(t, tc.name+".golden", norm(out))
	}
}

// fss discover says on stderr that the listing started and how far it got;
// stdout stays the bare list, and JSON mode prints no progress.
func TestDiscoverListingProgress(t *testing.T) {
	defer func(d time.Duration) { listProgressEvery = d }(listProgressEvery)
	listProgressEvery = 20 * time.Millisecond
	s, _ := discoverSite(t, false)
	s.listPause = 30 * time.Millisecond
	out, errOut, err := discoverRun(t, s.root())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(errOut, "Listing the creators of "+s.root()+" ...\n") || !strings.Contains(errOut, " creators found so far (") {
		t.Errorf("stderr:\n%s", errOut)
	}
	if strings.Contains(out, "Listing") || strings.Contains(out, "found so far") {
		t.Errorf("stdout:\n%s", out)
	}
	_, errOut, err = discoverRun(t, s.root(), "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(errOut, "Listing the creators") {
		t.Errorf("JSON mode stderr:\n%s", errOut)
	}
}
