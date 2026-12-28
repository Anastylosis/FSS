package cmd

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

var updateGolden = flag.Bool("update", false, "rewrite cmd/testdata/golden files")

// runGolden drives rootCmd and returns what reached stdout, whether written
// through the command's writer or straight to os.Stdout. Flag values persist on
// the shared command tree, so they are all put back afterwards.
func runGolden(t *testing.T, args ...string) (stdout string, err error) {
	t.Helper()
	t.Setenv("FSS_NO_NOTICES", "1")
	defer func() {
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		resetAllFlags(rootCmd)
	}()
	// Earlier tests leave writers and flag values on the shared tree.
	rootCmd.SetOut(nil)
	resetAllFlags(rootCmd)
	rootCmd.SetErr(&strings.Builder{})
	rootCmd.SetArgs(args)
	stdout = captureStdout(t, func() { err = rootCmd.Execute() })
	return stdout, err
}

func resetAllFlags(c *cobra.Command) {
	reset := func(f *pflag.Flag) {
		if sv, ok := f.Value.(pflag.SliceValue); ok {
			_ = sv.Replace(nil)
		} else {
			_ = f.Value.Set(f.DefValue)
		}
		f.Changed = false
	}
	c.Flags().VisitAll(reset)
	c.PersistentFlags().VisitAll(reset)
	for _, sub := range c.Commands() {
		resetAllFlags(sub)
	}
}

func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "golden", name)
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if string(want) != got {
		t.Errorf("output differs from %s (run with -update if intended)\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
	}
}

var (
	reTimestamp = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})`)
	reLoopback  = regexp.MustCompile(`127\.0\.0\.1:\d+`)
	reElapsedTx = regexp.MustCompile(`\d+(\.\d+)?m?s elapsed`)
	reElapsed   = regexp.MustCompile(`"elapsedSeconds":[0-9.eE+-]+`)
	reDirPath   = regexp.MustCompile(`<DIR[A-Z]>[^\s"]*`)
)

func normalizeOut(s string, dirs ...string) string {
	for i, d := range dirs {
		tag := "<DIR" + string(rune('A'+i)) + ">"
		// JSON doubles a Windows path's backslashes.
		if q, err := json.Marshal(d); err == nil {
			s = strings.ReplaceAll(s, string(q[1:len(q)-1]), tag)
		}
		s = strings.ReplaceAll(s, d, tag)
	}
	s = reDirPath.ReplaceAllStringFunc(s, func(m string) string {
		return strings.ReplaceAll(strings.ReplaceAll(m, `\\`, "/"), `\`, "/")
	})
	s = reTimestamp.ReplaceAllString(s, "<TS>")
	s = reLoopback.ReplaceAllString(s, "<HOST>")
	s = reElapsedTx.ReplaceAllString(s, "<N>s elapsed")
	return reElapsed.ReplaceAllString(s, `"elapsedSeconds":0`)
}

func TestGoldenCheck(t *testing.T) {
	for _, tc := range []struct{ name, url string }{
		{"supported", "brazzers.com"},
		{"unsupported", "https://example.com/x"},
	} {
		out, err := runGolden(t, "check", tc.url)
		if err != nil {
			t.Fatal(err)
		}
		checkGolden(t, "check_"+tc.name+".text.golden", out)
		out, err = runGolden(t, "check", tc.url, "--format", "json")
		if err != nil {
			t.Fatal(err)
		}
		checkGolden(t, "check_"+tc.name+".json.golden", out)
	}
}

func TestGoldenDetectSupported(t *testing.T) {
	out, err := runGolden(t, "detect", "https://brazzers.com")
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "detect.text.golden", out)
	out, err = runGolden(t, "detect", "https://brazzers.com", "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "detect.json.golden", out)
}

// goldenScraperIDs is a fixed slice of the registry: the full list grows with
// every scraper, and other tests register fakes into it.
var goldenScraperIDs = map[string]bool{"brazzers": true, "defloration": true, "manyvids": true}

func TestGoldenListScrapers(t *testing.T) {
	out, err := runGolden(t, "list-scrapers", "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		FormatVersion int    `json:"formatVersion"`
		Command       string `json:"command"`
		OK            bool   `json:"ok"`
		Result        struct {
			Count    int           `json:"count"`
			Scrapers []scraperInfo `json:"scrapers"`
		} `json:"result"`
		Error *jsonError `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	if env.Result.Count != len(env.Result.Scrapers) || env.Result.Count < 100 {
		t.Fatalf("count = %d, scrapers = %d", env.Result.Count, len(env.Result.Scrapers))
	}
	var kept []scraperInfo
	for _, s := range env.Result.Scrapers {
		if goldenScraperIDs[s.ID] {
			kept = append(kept, s)
		}
	}
	if len(kept) != len(goldenScraperIDs) {
		t.Fatalf("kept %d of %d golden scrapers", len(kept), len(goldenScraperIDs))
	}
	env.Result.Count = len(kept)
	env.Result.Scrapers = kept
	b, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "list_scrapers.json.golden", string(b)+"\n")

	// A byte-level check of the unfiltered envelope: key order and the shape of
	// the first scraper entry.
	if !strings.HasPrefix(out, `{"formatVersion":1,"command":"list-scrapers","ok":true,"result":{"count":`) {
		t.Errorf("envelope prefix changed: %.120s", out)
	}
	if !strings.Contains(out, `,"scrapers":[{"id":"`) {
		t.Error("scrapers key order changed")
	}

	text, err := runGolden(t, "list-scrapers")
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "list_scrapers.text.golden", filterScraperText(text))
}

// filterScraperText keeps the text blocks of goldenScraperIDs. A block is an
// unindented "id:" line plus the indented lines under it.
func filterScraperText(s string) string {
	var out []string
	keep := false
	for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		if !strings.HasPrefix(l, " ") {
			keep = goldenScraperIDs[strings.TrimSuffix(l, ":")]
		}
		if keep {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n") + "\n"
}

func TestGoldenListStudios(t *testing.T) {
	db := filepath.Join(t.TempDir(), "golden.db")
	st, err := store.NewSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	for _, s := range []models.Studio{
		{URL: "https://b.example.com", SiteID: "bsite", Name: "Bee", AddedAt: ts, LastScrapedAt: &ts},
		{URL: "https://a.example.com", SiteID: "asite", AddedAt: ts},
	} {
		if err := st.UpsertStudio(store.KeyFor(s.URL), s); err != nil {
			t.Fatal(err)
		}
	}
	// a's first scrape was cut off.
	if _, err := st.MarkInFlight(store.KeyFor("https://a.example.com"), ts); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	out, err := runGolden(t, "list-studios", "--db="+db)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "list_studios.text.golden", normalizeOut(out, db))
	out, err = runGolden(t, "list-studios", "--db="+db, "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "list_studios.json.golden", normalizeOut(out, db))
}

// Doctor's checks on the config file, output directory, ffprobe, Stash and
// network depend on the machine, so their detail and status are blanked; the
// check names, sections and order are what the golden pins.
var doctorVolatile = map[string]bool{
	"config file": true, "output directory": true, "ffprobe": true,
	"stash connection": true, "cove connection": true, "HTTP egress": true,
	"scrapers registered": true, // other tests register fakes
}

func TestGoldenDoctor(t *testing.T) {
	out, _ := runGolden(t, "doctor", "--format", "json")
	var env map[string]any
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	res := env["result"].(map[string]any)
	for _, c := range res["checks"].([]any) {
		m := c.(map[string]any)
		if doctorVolatile[m["name"].(string)] {
			m["ok"] = true
			m["status"] = "ok"
			delete(m, "detail")
		}
	}
	res["allOk"] = true
	env["ok"] = true
	env["error"] = nil
	b, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "doctor.json.golden", string(b)+"\n")
	if !strings.HasPrefix(out, `{"formatVersion":1,"command":"doctor","ok":`) ||
		!strings.Contains(out, `,"result":{"allOk":`) || !strings.Contains(out, `,"checks":[{"section":"Config","name":"config file","ok":`) {
		t.Errorf("doctor envelope key order changed: %.200s", out)
	}

	text, _ := runGolden(t, "doctor")
	var lines []string
	for _, l := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		if f := strings.Fields(l); len(f) > 0 && strings.HasPrefix(l, "  ") {
			name := strings.TrimSpace(l[:min(24, len(l))])
			if doctorVolatile[name] {
				l = "  " + name + " <volatile>"
			}
		}
		if l == "All checks passed." || l == "Passed with warnings — see above." || l == "Some checks failed — see above." {
			l = "<verdict>"
		}
		lines = append(lines, l)
	}
	checkGolden(t, "doctor.text.golden", strings.Join(lines, "\n")+"\n")
}

// version's update check hits GitHub, so only the build identity is pinned: in
// JSON the fields the network decides are blanked, in text just the first line.
func TestGoldenVersion(t *testing.T) {
	prev := []string{buildVersion, buildCommit, buildDate, buildChannel}
	t.Cleanup(func() { buildVersion, buildCommit, buildDate, buildChannel = prev[0], prev[1], prev[2], prev[3] })
	buildVersion, buildCommit, buildDate, buildChannel = "v9.9.9", "abc1234", "2026-01-02", "test"

	out, err := runGolden(t, "version", "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	res := env["result"].(map[string]any)
	if _, ok := res["latest"]; !ok {
		t.Error("latest must be present even when null")
	}
	res["latest"], res["updateAvailable"] = nil, false
	delete(res, "updateCheckError")
	b, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "version.json.golden", string(b)+"\n")
	if !strings.Contains(out, `"result":{"version":"v9.9.9","commit":"abc1234","date":"2026-01-02","channel":"test","latest":`) {
		t.Errorf("version key order changed: %s", out)
	}

	text, err := runGolden(t, "version")
	if err != nil {
		t.Fatal(err)
	}
	first, _, _ := strings.Cut(text, "\n")
	checkGolden(t, "version.text.golden", first+"\n")
}

// --offline is local-only, so unlike the online form its whole output is pinned.
// The release endpoint points at a server that fails the test if it is reached.
func TestGoldenVersionOffline(t *testing.T) {
	prev := []string{buildVersion, buildCommit, buildDate, buildChannel}
	t.Cleanup(func() { buildVersion, buildCommit, buildDate, buildChannel = prev[0], prev[1], prev[2], prev[3] })
	buildVersion, buildCommit, buildDate, buildChannel = "v9.9.9", "abc1234", "2026-01-02", "test"

	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("--offline made a network request")
	}))
	defer ts.Close()
	prevURL, prevFetch := releasesURL, fetchLatestRelease
	t.Cleanup(func() { releasesURL, fetchLatestRelease = prevURL, prevFetch })
	releasesURL = ts.URL
	fetchLatestRelease = fetchLatestReleaseHTTP

	out, err := runGolden(t, "version", "--offline", "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	res := env["result"].(map[string]any)
	if res["os"] != runtime.GOOS || res["arch"] != runtime.GOARCH {
		t.Errorf("os/arch = %v/%v", res["os"], res["arch"])
	}
	res["os"], res["arch"] = "linux", "amd64"
	b, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "version-offline.json.golden", string(b)+"\n")
	if !strings.Contains(out, `"result":{"version":"v9.9.9","commit":"abc1234","date":"2026-01-02","channel":"test","os":`) {
		t.Errorf("version --offline key order changed: %s", out)
	}

	text, err := runGolden(t, "version", "--offline")
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "version-offline.text.golden", text)

	if _, err := runGolden(t, "version", "--offline", "--update"); err == nil {
		t.Error("--offline with --update must be an error")
	}
}

func goldenCompareFixture(t *testing.T) (dir, cdir string) {
	t.Helper()
	dir = t.TempDir()
	writeScenesFile(t, dir, "a.json", storeA, []models.Scene{
		priced(storeA, "Shared One", 30), priced(storeA, "A Exclusive", 5),
	})
	writeScenesFile(t, dir, "b.json", storeB, []models.Scene{priced(storeB, "Shared One", 10)})
	cdir = t.TempDir()
	yaml := "name: Someone\nstores:\n  - url: " + storeA + "\n  - url: " + storeB + "\n"
	if err := os.WriteFile(filepath.Join(cdir, "someone.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, cdir
}

func TestGoldenCompare(t *testing.T) {
	dir, cdir := goldenCompareFixture(t)
	base := []string{"compare", "--dir", dir, "--creators-dir", cdir, "--top", "5", "--exclusives"}
	out, err := runGolden(t, base...)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "compare.text.golden", normalizeOut(out, dir, cdir))
	out, err = runGolden(t, append(base, "--format", "json")...)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "compare.json.golden", normalizeOut(out, dir, cdir))
}

func TestGoldenStashImportDryRun(t *testing.T) {
	dir := t.TempDir()
	writeScenesFile(t, dir, "s.json", "https://example.com", []models.Scene{{
		ID: "1", SiteID: "example", StudioURL: "https://example.com", Title: "Some Title",
		URL: "https://example.com/1", Performers: []string{"Jane"}, Tags: []string{"Tag One"},
		ScrapedAt: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
	}})
	srv := stashJSONServer(t, `[{"id":"7","title":"","files":[{"path":"/v/Some Title.mp4","basename":"Some Title.mp4"}]}]`)
	args := []string{"stash", "import", "--dir", dir, "--url", srv.URL, "--tag", "fss-imported"}

	out, err := runGolden(t, args...)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "stash_import.text.golden", normalizeOut(out, dir))
	out, err = runGolden(t, append(args, "--format", "json")...)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "stash_import.json.golden", normalizeOut(out, dir))
}

var goldenScrapeOnce sync.Once

func TestGoldenScrape(t *testing.T) {
	const url = "https://example.com/golden-scrape"
	goldenScrapeOnce.Do(func() {
		scraper.Register(&urlStampScraper{id: "goldenscrape", matchURL: url, stampURL: url, sceneID: "1", siteID: "goldensite"})
	})

	for _, mode := range []string{"text", "json"} {
		dir := t.TempDir()
		args := []string{"scrape", "--delay", "0", "--db=", "--creators-dir", t.TempDir(), "--out-dir", dir}
		if mode == "json" {
			args = append(args, "--format", "json", "--output", "json")
		}
		out, err := runGolden(t, append(args, url)...)
		if err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		sort.Strings(files)
		out = normalizeOut(out, dir)
		if mode == "text" {
			out += "files: " + strings.Join(baseNames(files), ",") + "\n"
		}
		checkGolden(t, "scrape."+mode+".golden", out)
	}
}

func baseNames(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = filepath.Base(p)
	}
	return out
}

var goldenGuardOnce sync.Once

// The guards' warnings go to stderr, so the text goldens hold both streams.
func TestGoldenScrapeGuards(t *testing.T) {
	const churnURL, newURL = "https://goldenchurn.example.com", "https://goldenallnew.example.com"
	day := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	seed := func(url, site string) []models.Scene {
		var out []models.Scene
		for i := 0; i < 12; i++ {
			out = append(out, models.Scene{ID: fmt.Sprint(i), SiteID: site, StudioURL: url, Title: fmt.Sprintf("Scene %d", i),
				URL: fmt.Sprintf("%s/v/%d", url, i), Date: day.AddDate(0, 0, i), ScrapedAt: day})
		}
		return out
	}
	goldenGuardOnce.Do(func() {
		churned := seed(churnURL, "goldenchurn")
		for i := range churned {
			churned[i].Title = "Golden Site"
		}
		renamed := seed(newURL, "goldenallnew")
		for i := range renamed {
			renamed[i].ID = "n" + renamed[i].ID
		}
		scraper.Register(&fakePartial{id: "goldenchurn", url: churnURL, scenes: churned})
		scraper.Register(&fakePartial{id: "goldenallnew", url: newURL, scenes: renamed})
	})
	withPrompt(t, false, "")

	for _, tc := range []struct{ name, url, site, mode string }{
		{"scrape_churn", churnURL, "goldenchurn", "--refresh"},
		{"scrape_allnew", newURL, "goldenallnew", ""},
	} {
		for _, format := range []string{"text", "json"} {
			dir := t.TempDir()
			if err := store.NewFlat(dir, []string{"json"}).Save(store.KeyFor(tc.url), seed(tc.url, tc.site)); err != nil {
				t.Fatal(err)
			}
			args := []string{"scrape", "--delay", "0", "--db=", "--creators-dir", t.TempDir(), "--out-dir", dir, "--output", "json"}
			if tc.mode != "" {
				args = append(args, tc.mode)
			}
			if format == "json" {
				args = append(args, "--format", "json")
			}
			var out string
			stderr := captureStderr(t, func() { out, _ = runGolden(t, append(args, tc.url)...) })
			if format == "text" {
				out += "--- stderr ---\n" + stderr
			}
			checkGolden(t, tc.name+"."+format+".golden", normalizeOut(out, dir))
		}
	}
}

func TestGoldenIdentify(t *testing.T) {
	cases := []struct {
		name  string
		thumb string
		args  []string
	}{
		{"dry", "https://example.invalid/", nil},
		{"dry-poster", "https://example.invalid/", []string{"--poster"}},
		{"apply", "https://example.invalid/", []string{"--apply"}},
		{"apply-force", "https://example.invalid/", []string{"--apply", "--force", "--no-report"}},
		{"apply-poster", "", []string{"--apply", "--poster"}},
		{"apply-poster-refused", "http://127.0.0.1:1/", []string{"--apply", "--poster", "--force"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			videos, jsonFile := identifyGoldenFixture(t, tc.thumb)
			args := append([]string{"identify", videos, "--json", jsonFile}, tc.args...)
			out, err := runGolden(t, args...)
			if err != nil {
				t.Fatal(err)
			}
			checkGolden(t, "identify."+tc.name+".text.golden", normalizeOut(out, videos))
			if tc.name != "dry" && tc.name != "apply" && tc.name != "apply-poster-refused" {
				return
			}
			videos, jsonFile = identifyGoldenFixture(t, tc.thumb)
			args = append([]string{"identify", videos, "--json", jsonFile, "--format", "json"}, tc.args...)
			out, err = runGolden(t, args...)
			if err != nil {
				t.Fatal(err)
			}
			checkGolden(t, "identify."+tc.name+".json.golden", normalizeOut(out, videos))
		})
	}
}
