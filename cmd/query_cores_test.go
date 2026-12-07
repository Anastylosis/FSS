package cmd

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/scraper"
)

func firstScraper(t *testing.T) scraper.StudioScraper {
	t.Helper()
	all := scraper.All()
	if len(all) == 0 {
		t.Skip("no scrapers registered")
	}
	return all[0]
}

func TestCheckCore(t *testing.T) {
	if got := checkCore("https://no-such-site.invalid/x"); got.Supported || got.RequestSupportURL == "" || got.Scraper != "" {
		t.Errorf("unsupported: %+v", got)
	}
	if r := listScrapersCore(listScrapersOpts{match: "manyvids.com"}); r.Count > 0 {
		got := checkCore("https://www.manyvids.com/Profile/1/x/Store/Videos/")
		if got.Scraper != "" && !got.Supported {
			t.Errorf("inconsistent: %+v", got)
		}
	}
	if got := checkCore("https://sexunderwater.com"); got.Retired == nil || got.RequestSupportURL != "" || got.Retired.Date != "2026-11-20" {
		t.Errorf("retired: %+v", got)
	}
	// A bare host is normalised to https before matching.
	got := checkCore("no-such-site.invalid")
	if got.URL != "https://no-such-site.invalid" {
		t.Errorf("URL not normalised: %q", got.URL)
	}
}

func TestDetectCore(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "<html>nothing to see</html>")
	}))
	defer srv.Close()
	res, err := detectCore(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if res.Supported || res.Platforms == nil || len(res.Platforms) != 0 {
		t.Errorf("want unsupported with empty non-nil platforms: %+v", res)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := detectCore(ctx, srv.URL); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled ctx: %v", err)
	}
}

func TestListScrapersCoreMatch(t *testing.T) {
	all := listScrapersCore(listScrapersOpts{})
	if all.Count != len(scraper.All()) || all.Count != len(all.Scrapers) {
		t.Fatalf("count %d vs %d", all.Count, len(scraper.All()))
	}
	s := firstScraper(t)

	id := strings.ToUpper(s.ID())
	byID := listScrapersCore(listScrapersOpts{match: id})
	found := false
	for _, x := range byID.Scrapers {
		if x.ID == s.ID() {
			found = true
		}
		if !strings.Contains(strings.ToLower(x.ID), strings.ToLower(id)) {
			t.Errorf("%s does not contain %q", x.ID, id)
		}
	}
	if !found {
		t.Errorf("ID match missed %s", s.ID())
	}

	none := listScrapersCore(listScrapersOpts{match: "zzz-no-such-scraper"})
	if none.Count != 0 || none.Scrapers == nil {
		t.Errorf("no-match must be an empty non-nil slice: %+v", none)
	}

	// A bare domain taken from a pattern, a full URL, and a www. variant all hit.
	var host string
	for _, p := range s.Patterns() {
		if h := patternHost(p); h != "" {
			host = h
			break
		}
	}
	if host == "" {
		t.Skip("no pattern host")
	}
	for _, m := range []string{host, "https://" + host + "/", "www." + host} {
		res := listScrapersCore(listScrapersOpts{match: m})
		ok := false
		for _, x := range res.Scrapers {
			ok = ok || x.ID == s.ID()
		}
		if !ok {
			t.Errorf("match %q missed %s", m, s.ID())
		}
	}
	if res := listScrapersCore(listScrapersOpts{match: "no-such-domain.invalid"}); res.Count != 0 {
		t.Errorf("unknown domain matched %d scrapers", res.Count)
	}
}

func TestListStudiosCore(t *testing.T) {
	c := &config.Config{}
	_, err := listStudiosCore(context.Background(), c, listStudiosOpts{db: nil})
	if err == nil || exitCodeOfCode(err) != codeInvalidArgs {
		t.Errorf("missing --db: %v", err)
	}
	empty := ""
	if _, err := listStudiosCore(context.Background(), c, listStudiosOpts{db: &empty}); err == nil {
		t.Error("empty --db must error")
	}

	db := t.TempDir() + "/s.db"
	res, err := listStudiosCore(context.Background(), c, listStudiosOpts{db: &db})
	if err != nil {
		t.Fatal(err)
	}
	if res.Count != 0 || res.Studios == nil {
		t.Errorf("empty db: %+v", res)
	}
}

func exitCodeOfCode(err error) string {
	var ce *codedError
	if errors.As(err, &ce) {
		return ce.code
	}
	return ""
}

func TestDoctorCore(t *testing.T) {
	var sb strings.Builder
	c := &config.Config{OutDir: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // keeps the network check off the wire
	res := doctorCore(ctx, c, doctorOpts{w: &sb})
	if len(res.Checks) == 0 {
		t.Fatal("no checks")
	}
	for _, ch := range res.Checks {
		if !strings.Contains(sb.String(), ch.Name) {
			t.Errorf("text stream lacks %q", ch.Name)
		}
	}
	// Nil writer and nil config must not panic.
	res = doctorCore(ctx, nil, doctorOpts{})
	if len(res.Checks) == 0 {
		t.Error("nil cfg: no checks")
	}
	for _, ch := range res.Checks {
		if ch.Name == "HTTP egress" && ch.OK {
			t.Error("cancelled ctx should fail egress")
		}
	}
}

func TestVersionCore(t *testing.T) {
	prev := fetchLatestRelease
	t.Cleanup(func() { fetchLatestRelease = prev })
	pb := buildVersion
	t.Cleanup(func() { buildVersion = pb })
	buildVersion = "v1.0.0"

	fetchLatestRelease = func(context.Context) (latestRelease, error) {
		return latestRelease{TagName: "v1.2.0"}, nil
	}
	res := versionCore(context.Background())
	if res.Latest == nil || *res.Latest != "v1.2.0" || !res.UpdateAvailable {
		t.Errorf("update case: %+v", res)
	}

	fetchLatestRelease = func(context.Context) (latestRelease, error) {
		return latestRelease{}, errors.New("offline")
	}
	res = versionCore(context.Background())
	if res.Latest != nil || res.UpdateCheckError != "offline" || res.UpdateAvailable {
		t.Errorf("error case: %+v", res)
	}
}

func TestCompareCore(t *testing.T) {
	dir, cdir := goldenCompareFixture(t)
	t.Setenv("FSS_NO_NOTICES", "1")
	c := &config.Config{OutDir: dir}
	o := compareOpts{src: sourceOpts{dir: dir, creatorsDir: cdir}, top: 5, exclusives: true}
	res, reports, err := compareCore(context.Background(), c, o)
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 1 || len(res.Creators) != 1 || res.Creators[0].Name != "Someone" {
		t.Fatalf("reports: %+v", res)
	}
	if len(res.Creators[0].Exclusives) == 0 {
		t.Error("exclusives requested but absent")
	}

	o.exclusives = false
	o.csv = t.TempDir() + "/out.csv"
	res, _, err = compareCore(context.Background(), c, o)
	if err != nil || res.CSVPath != o.csv {
		t.Fatalf("csv: %v %+v", err, res)
	}
	if _, err := os.Stat(o.csv); err != nil {
		t.Error(err)
	}

	o.csv = t.TempDir() + "/missing/dir/out.csv"
	res, reports, err = compareCore(context.Background(), c, o)
	if err == nil || reports == nil || len(res.Creators) != 1 {
		t.Errorf("csv failure must keep the report: %v", err)
	}

	o = compareOpts{src: sourceOpts{dir: t.TempDir()}}
	if _, _, err := compareCore(context.Background(), c, o); err == nil {
		t.Error("empty dir must error")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := compareCore(ctx, c, compareOpts{src: sourceOpts{dir: dir, creatorsDir: cdir}}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

// Cores run inside a stdio MCP server, where stdout is the protocol channel.
func TestPkgACoresWriteNothingToStdout(t *testing.T) {
	dir, cdir := goldenCompareFixture(t)
	c := &config.Config{OutDir: dir}
	db := t.TempDir() + "/s.db"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "<html></html>")
	}))
	defer srv.Close()
	prev := fetchLatestRelease
	t.Cleanup(func() { fetchLatestRelease = prev })
	fetchLatestRelease = func(context.Context) (latestRelease, error) { return latestRelease{TagName: "v9"}, nil }
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	t.Setenv("FSS_NO_NOTICES", "")

	out := captureStdout(t, func() {
		checkCore("https://example.invalid/")
		_, _ = detectCore(context.Background(), srv.URL)
		listScrapersCore(listScrapersOpts{match: "a"})
		_, _ = listStudiosCore(context.Background(), c, listStudiosOpts{db: &db})
		doctorCore(dead, c, doctorOpts{w: io.Discard})
		versionCore(context.Background())
		_, _, _ = compareCore(context.Background(), c, compareOpts{src: sourceOpts{dir: dir, creatorsDir: cdir}, top: 3, csv: t.TempDir() + "/x.csv"})
	})
	if out != "" {
		t.Errorf("cores wrote to stdout: %q", out)
	}
}
