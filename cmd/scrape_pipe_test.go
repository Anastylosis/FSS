package cmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// pipeScraper stamps scenes with a studio name so the derived-name path runs.
type pipeScraper struct{}

func (pipeScraper) ID() string               { return "pipesite" }
func (pipeScraper) Patterns() []string       { return nil }
func (pipeScraper) MatchesURL(s string) bool { return strings.HasPrefix(s, "https://pipe.example/") }
func (pipeScraper) ListScenes(ctx context.Context, u string, _ scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	ch := make(chan scraper.SceneResult, 1)
	ch <- scraper.Scene(models.Scene{ID: "a", SiteID: "pipesite", StudioURL: u, Studio: "Derived Name", Title: "t", URL: u + "/s", ScrapedAt: time.Now().UTC()})
	close(ch)
	return ch, nil
}

func init() { scraper.Register(pipeScraper{}) }

func pipeStudioName(t *testing.T, dbPath, url string) (string, bool) {
	t.Helper()
	db, err := store.NewSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	studios, err := db.ListStudios()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range studios {
		if store.KeyFor(s.URL) == store.KeyFor(url) {
			return s.Name, true
		}
	}
	return "", false
}

func TestScrapeDerivedNameNeverOverwritesStoredName(t *testing.T) {
	const u = "https://pipe.example/name"
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "fss.db")
	run := func(name string) {
		t.Helper()
		o, _ := pkgbOpts(t, dir, u)
		o.db = &dbPath
		o.name = name
		if _, err := scrapeCore(context.Background(), pkgbCfg(), o); err != nil {
			t.Fatal(err)
		}
	}

	run("")
	if got, _ := pipeStudioName(t, dbPath, u); got != "Derived Name" {
		t.Fatalf("empty stored name should take the derived one, got %q", got)
	}
	run("Mine")
	run("")
	if got, _ := pipeStudioName(t, dbPath, u); got != "Mine" {
		t.Errorf("a scrape without --name overwrote the stored name: %q", got)
	}
}

func TestScrapeRecordsStudioBeforeExport(t *testing.T) {
	const u = "https://pipe.example/export"
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "fss.db")
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	o, _ := pkgbOpts(t, blocker, u)
	o.db = &dbPath
	if _, err := scrapeCore(context.Background(), pkgbCfg(), o); err == nil {
		t.Skip("export did not fail; cannot exercise the ordering")
	}
	if _, ok := pipeStudioName(t, dbPath, u); !ok {
		t.Error("export failed after Save and left scenes with no studios row")
	}
}

func TestScrapeBrokenCreatorsDirOnlyFailsCreatorRuns(t *testing.T) {
	const u = "https://pipe.example/creators"
	cdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cdir, "bad.yaml"), []byte("name: [unclosed\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	o, _ := pkgbOpts(t, t.TempDir(), u)
	o.creatorsDir = cdir
	var warn strings.Builder
	o.stderr = &warn
	if _, err := scrapeCore(context.Background(), pkgbCfg(), o); err != nil {
		t.Fatalf("a broken creators.d failed a run that selected no creator: %v", err)
	}
	if !strings.Contains(warn.String(), "bad.yaml") {
		t.Errorf("no warning naming the broken file: %q", warn.String())
	}

	o, _ = pkgbOpts(t, t.TempDir())
	o.creatorsDir = cdir
	o.creators = []string{"anyone"}
	if _, err := scrapeCore(context.Background(), pkgbCfg(), o); err == nil {
		t.Error("--creator with a broken creators.d must still fail")
	}
}

func TestSiteCookieKeepsCommasAndNeverEchoesValue(t *testing.T) {
	f := scrapeCmd.Flags().Lookup("site-cookie")
	if f == nil || f.Value.Type() != "stringArray" {
		t.Fatalf("--site-cookie must be a StringArray, got %v", f)
	}
	cmd := &cobra.Command{Use: "scrape"}
	cmd.Flags().StringArray("site-cookie", nil, "")
	if err := cmd.ParseFlags([]string{"--site-cookie", "mydirtyhobby=A=1,B=2"}); err != nil {
		t.Fatal(err)
	}
	got, _ := cmd.Flags().GetStringArray("site-cookie")
	if len(got) != 1 || got[0] != "mydirtyhobby=A=1,B=2" {
		t.Fatalf("cookie value was split: %q", got)
	}

	const secret = "SESSION-secret-1234"
	if _, err := mergeSiteCookies(nil, []string{secret}); err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("mergeSiteCookies error = %v", err)
	}
	if err := checkSiteIDsFor(&config.Config{}, nil, []string{secret}, nil); err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("checkSiteIDsFor error = %v", err)
	}
}

func TestScrapeRejectsNegativeWorkers(t *testing.T) {
	o, _ := pkgbOpts(t, t.TempDir(), pkgbFast+"w")
	o.workers = -4
	_, err := scrapeCore(context.Background(), pkgbCfg(), o)
	if err == nil || toJSONError(err).Code != codeInvalidArgs || !strings.Contains(err.Error(), "--workers") {
		t.Errorf("err = %v", err)
	}
}
