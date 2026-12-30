package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/scaletest"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
)

// marketFixture is a server that offers marketplaces, with the site and the
// database of discoverSite: c was cut off, d was never scraped, b is old and a
// is fresh, so c, d and b are due.
type marketFixture struct {
	*jobsFixture
	site *mdSite
	db   string
}

func newMarketFixture(t *testing.T, withDB bool, change ...func(*config.Config)) *marketFixture {
	t.Helper()
	site, db := discoverSite(t, withDB)
	return newMarketServer(t, site, db, change...)
}

func newMarketServer(t *testing.T, site *mdSite, db string, change ...func(*config.Config)) *marketFixture {
	t.Helper()
	f := newJobsFixture(t, append([]func(*config.Config){allow(config.MCPAllowMarketplace), func(c *config.Config) {
		c.DB, c.Delay = &db, 500
	}}, change...)...)
	return &marketFixture{jobsFixture: f, site: site, db: db}
}

func (f *marketFixture) preview(args map[string]any) marketplacePreviewPage {
	f.t.Helper()
	a := map[string]any{"url": f.site.root()}
	for k, v := range args {
		a[k] = v
	}
	var out marketplacePreviewOutput
	f.ok(marketplacePreviewTool, a, &out)
	if out.Preview == nil || out.Job != nil {
		f.t.Fatalf("preview = %+v", out)
	}
	return *out.Preview
}

func (f *marketFixture) page(id string, args map[string]any) marketplacePreviewPage {
	f.t.Helper()
	a := map[string]any{"preview_id": id}
	for k, v := range args {
		a[k] = v
	}
	var out marketplacePreviewOutput
	f.ok(marketplacePreviewTool, a, &out)
	return *out.Preview
}

func (f *marketFixture) scrape(args map[string]any) *jobStatus {
	f.t.Helper()
	var out marketplaceScrapeOutput
	f.ok(marketplaceScrapeTool, args, &out)
	if out.Job == nil || out.Job.Kind != jobKindMarketplaceScrape || out.Job.MarketplaceScrape == nil || out.Job.Scrape != nil {
		f.t.Fatalf("job = %+v", out.Job)
	}
	return out.Job
}

func (f *marketFixture) look(id string, args map[string]any) (jobStatusResult, string) {
	f.t.Helper()
	a := map[string]any{"id": id}
	for k, v := range args {
		a[k] = v
	}
	var out jobStatusResult
	raw := f.ok(jobStatusTool, a, &out)
	return out, raw
}

func (f *marketFixture) finished(id string) jobStatusResult {
	f.t.Helper()
	f.awaitEnd(id)
	out, _ := f.look(id, nil)
	return out
}

// onCut is run when a creator is cut off (mdSite.cutAt).
func (f *marketFixture) onCut(slug string, do func()) {
	f.site.mu.Lock()
	defer f.site.mu.Unlock()
	f.site.cutAt, f.site.cancel = slug, do
}

// stopAll is stop_job for every job, from within one.
func (f *marketFixture) stopAll() {
	f.jobs.mu.Lock()
	all := slices.Clone(f.jobs.jobs)
	f.jobs.mu.Unlock()
	for _, j := range all {
		f.jobs.stop(j)
	}
}

func (f *marketFixture) scraped() []string {
	f.site.mu.Lock()
	defer f.site.mu.Unlock()
	return slices.Clone(f.site.order)
}

func (f *marketFixture) stamp(slugs ...string) {
	f.t.Helper()
	st, err := store.NewSQLite(f.db)
	if err != nil {
		f.t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, slug := range slugs {
		u := f.site.root() + "/c/" + slug
		if err := st.UpsertStudio(store.KeyFor(u), models.Studio{URL: u, SiteID: "mktdir", AddedAt: now, LastScrapedAt: &now}); err != nil {
			f.t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		f.t.Fatal(err)
	}
}

func slugsOf(s *mdSite, urls []string) []string {
	out := make([]string, len(urls))
	for i, u := range urls {
		out[i] = strings.TrimPrefix(u, s.root()+"/c/")
	}
	return out
}

func TestMCPMarketplacePreviewEqualsDiscover(t *testing.T) {
	for _, withDB := range []bool{true, false} {
		for _, stale := range []string{"", "30m"} {
			f := newMarketFixture(t, withDB)
			before := snapshotDir(t, filepath.Dir(f.db))
			args := map[string]any{}
			cli := []string{f.site.root(), "--due", "--format", "json", "--db=" + f.db}
			if stale != "" {
				args["stale"] = stale
				cli = append(cli, "--stale", stale)
			}
			got := f.preview(args)
			if after := snapshotDir(t, filepath.Dir(f.db)); !reflect.DeepEqual(before, after) {
				t.Errorf("the database directory changed: %d files, now %d", len(before), len(after))
			}
			args["background"], args["url"] = true, f.site.root()
			var started marketplacePreviewOutput
			f.ok(marketplacePreviewTool, args, &started)
			if started.Preview != nil || started.Job.Kind != jobKindMarketplacePreview || started.Job.MarketplacePreview == nil {
				t.Fatalf("background: %+v", started)
			}
			st := f.finished(started.Job.ID)
			if st.Job.State != jobDone || st.Job.MarketplacePreview.CreatorsListed != 5 || st.Job.MarketplacePreview.Preview == nil {
				t.Fatalf("job = %+v %+v", st.Job, st.Job.MarketplacePreview)
			}

			out, _, err := discoverRun(t, cli...)
			if err != nil {
				t.Fatal(err)
			}
			want := decodeDiscover(t, out)
			for how, p := range map[string]marketplacePreview{"call": got.marketplacePreview, "job": *st.Job.MarketplacePreview.Preview} {
				b, err := json.Marshal(p.discoverResult)
				if err != nil {
					t.Fatal(err)
				}
				var numbers discoverJSON
				if err := json.Unmarshal(b, &numbers); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(numbers, want) {
					t.Errorf("db %v, stale %q, %s:\n%+v\nfss discover:\n%+v", withDB, stale, how, numbers, want)
				}
				if p.PreviewID == "" || p.ExpiresAt == "" {
					t.Errorf("%s: no id: %+v", how, p)
				}
			}
			if got.Total != want.Due || got.Count != want.Due || st.Total != want.Due || got.HasMore {
				t.Errorf("pages: %+v %+v", got.pageJSON, st.pageJSON)
			}
			if f.site.sceneHits() != 0 {
				t.Errorf("hits = %v", f.site.hits)
			}
		}
	}
}

func TestMCPMarketplacePreviewPages(t *testing.T) {
	f := newMarketFixture(t, true)
	p := f.preview(map[string]any{"limit": 2})
	if got := slugsOf(f.site, *p.Creators); !slices.Equal(got, []string{"c", "d"}) || p.Total != 3 || !p.HasMore {
		t.Errorf("first page: %v %+v", got, p.pageJSON)
	}
	q := f.page(p.PreviewID, map[string]any{"limit": 2, "offset": 2})
	if got := slugsOf(f.site, *q.Creators); !slices.Equal(got, []string{"b"}) || q.HasMore || q.PreviewID != p.PreviewID || q.Due != 3 {
		t.Errorf("second page: %v %+v", got, q)
	}
	if q = f.page(p.PreviewID, map[string]any{"offset": 99}); q.Creators == nil || len(*q.Creators) != 0 || q.Total != 3 {
		t.Errorf("past the end: %+v", q)
	}
	if f.site.listCalls() != 1 {
		t.Errorf("listed %d times", f.site.listCalls())
	}

	// A new preview of the site takes the place of the old one.
	p2 := f.preview(nil)
	if je := f.fails(marketplacePreviewTool, map[string]any{"preview_id": p.PreviewID}); je.Code != codeInvalidArgs {
		t.Errorf("old preview: %+v", je)
	}
	f.page(p2.PreviewID, nil)
	if n := len(f.jobs.previews.kept); n != 1 {
		t.Errorf("%d previews kept", n)
	}
}

func TestMCPMarketplacePreviewArguments(t *testing.T) {
	f := newMarketFixture(t, false)
	root := f.site.root()
	for name, tc := range map[string]struct {
		args map[string]any
		code string
	}{
		"nothing":               {nil, codeInvalidArgs},
		"url and id":            {map[string]any{"url": root, "preview_id": "x"}, codeInvalidArgs},
		"id and stale":          {map[string]any{"preview_id": "x", "stale": "7d"}, codeInvalidArgs},
		"id and background":     {map[string]any{"preview_id": "x", "background": true}, codeInvalidArgs},
		"unknown id":            {map[string]any{"preview_id": "x"}, codeInvalidArgs},
		"bad stale":             {map[string]any{"url": root, "stale": "soon"}, codeInvalidArgs},
		"negative stale":        {map[string]any{"url": root, "stale": "-1h"}, codeInvalidArgs},
		"limit":                 {map[string]any{"url": root, "limit": pageMaxLimit + 1}, codeInvalidArgs},
		"offset":                {map[string]any{"url": root, "offset": -1}, codeInvalidArgs},
		"a creator":             {map[string]any{"url": root + "/c/a"}, codeUnsupportedURL},
		"another site":          {map[string]any{"url": "https://example.com"}, codeUnsupportedURL},
		"another site, waiting": {map[string]any{"url": "https://example.com", "background": true}, codeUnsupportedURL},
	} {
		if je := f.fails(marketplacePreviewTool, tc.args); je.Code != tc.code {
			t.Errorf("%s: %+v", name, je)
		}
	}
	if je := f.fails(marketplacePreviewTool, map[string]any{"url": "example.com"}); !strings.Contains(je.Message, "mktdir") {
		t.Errorf("the marketplaces are not named: %+v", je)
	}
	var list jobStatusResult
	f.ok(jobStatusTool, nil, &list)
	if f.site.total() != 0 || list.Total != 0 {
		t.Errorf("requests %v, %d jobs", f.site.hits, list.Total)
	}
	for _, tool := range []string{"scrape", testScraperTool} {
		args := map[string]any{"url": root}
		if tool == "scrape" {
			args = map[string]any{"urls": []string{root}}
		}
		if je := f.fails(tool, args); je.Code != codeUnsupportedURL || je.Reason != "marketplace_root" || !strings.Contains(je.Message, marketplacePreviewTool) {
			t.Errorf("%s: %+v", tool, je)
		}
	}
}

func TestMCPMarketplacePreviewNeedsJobStatusForBackground(t *testing.T) {
	f := newMarketFixture(t, false, func(c *config.Config) { c.MCP.DisabledTools = []string{jobStatusTool} })
	if je := f.fails(marketplacePreviewTool, map[string]any{"url": f.site.root(), "background": true}); je.Code != codeInvalidArgs {
		t.Errorf("error = %+v", je)
	}
}

func TestMCPMarketplaceNothingDue(t *testing.T) {
	f := newMarketFixture(t, false)
	f.stamp("a", "b", "c", "d")
	p := f.preview(nil)
	if p.PreviewID != "" || p.Due != 0 || p.UpToDate != 4 || p.Creators == nil || len(*p.Creators) != 0 {
		t.Errorf("preview = %+v", p)
	}
}

// A list that broke off is no list, in a call and in a job.
func TestMCPMarketplaceIncompleteList(t *testing.T) {
	f := newMarketFixture(t, false)
	f.site.failAfter = true
	if je := f.fails(marketplacePreviewTool, map[string]any{"url": f.site.root()}); !strings.Contains(je.Message, "incomplete") {
		t.Errorf("error = %+v", je)
	}
	var out marketplacePreviewOutput
	f.ok(marketplacePreviewTool, map[string]any{"url": f.site.root(), "background": true}, &out)
	st := f.finished(out.Job.ID)
	if st.Job.State != jobFailed || st.Job.Error == nil || st.Job.MarketplacePreview.Preview != nil {
		t.Errorf("job = %+v", st.Job)
	}
	if n := len(f.jobs.previews.kept); n != 0 {
		t.Errorf("%d previews kept", n)
	}
}

// The list is the site's word, and it must not lead the run elsewhere.
func TestMCPMarketplaceRefusesAForeignCreator(t *testing.T) {
	f := newMarketFixture(t, false)
	f.site.creators = append(f.site.creators, jobsURLs("elsewhere")...)
	if je := f.fails(marketplacePreviewTool, map[string]any{"url": f.site.root()}); je.Code != codeParse || !strings.Contains(je.Message, "not on it") {
		t.Errorf("error = %+v", je)
	}
	if n := len(f.jobs.previews.kept); n != 0 {
		t.Errorf("%d previews kept", n)
	}
}

func TestMCPMarketplacePreviewCanBeStopped(t *testing.T) {
	f := newMarketFixture(t, false)
	f.site.listHold = make(chan struct{}) // never released
	ctx, cancel := context.WithCancel(context.Background())
	_, _, err := previewMarketplaceNow(ctx, f.cfg, f.jobs.previews, f.site.root(), "", func(int) { cancel() })
	if toJSONError(err) == nil || toJSONError(err).Code != codeInterrupted {
		t.Errorf("cancelled call: %v", err)
	}
	var out marketplacePreviewOutput
	f.ok(marketplacePreviewTool, map[string]any{"url": f.site.root(), "background": true}, &out)
	f.stop(out.Job.ID)
	if st := f.finished(out.Job.ID); st.Job.State != jobStopped || st.Job.Error != nil || st.Job.MarketplacePreview.Preview != nil {
		t.Errorf("job = %+v", st.Job)
	}
	if n := len(f.jobs.previews.kept); n != 0 || f.site.sceneHits() != 0 {
		t.Errorf("%d previews, hits %v", n, f.site.hits)
	}
}

func TestMCPMarketplacePreviewProgress(t *testing.T) {
	site, db := discoverSite(t, false)
	c := newJobsConfig(t)
	c.DB, c.MCP.Allow = &db, []string{config.MCPAllowMarketplace}
	st, ct := mcp.NewInMemoryTransports()
	ss, err := newMCPServer(c).Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ss.Close() }()
	got := make(chan *mcp.ProgressNotificationParams, 10)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, r *mcp.ProgressNotificationClientRequest) { got <- r.Params },
	}).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	p := &mcp.CallToolParams{Name: marketplacePreviewTool, Arguments: map[string]any{"url": site.root()}}
	p.SetProgressToken("tok")
	if res, err := cs.CallTool(context.Background(), p); err != nil || res.IsError {
		t.Fatalf("%v %+v", err, res)
	}
	last := 0.0
	for last < 5 {
		n := <-got
		if n.ProgressToken != "tok" || n.Progress <= last || !strings.Contains(n.Message, "listed") {
			t.Errorf("after %v: %+v", last, n)
		}
		last = n.Progress
	}
}

type marketScene struct{ Studio, ID, Title string }

// marketRows is what a run leaves in a database, without its times.
func marketRows(t *testing.T, db string) (studios map[string]bool, scenes []marketScene, marks int) {
	t.Helper()
	st, err := store.NewSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	list, err := st.ListStudios()
	if err != nil {
		t.Fatal(err)
	}
	studios = map[string]bool{}
	for _, s := range list {
		studios[s.URL] = s.LastScrapedAt != nil
		got, err := st.Load(store.KeyFor(s.URL))
		if err != nil {
			t.Fatal(err)
		}
		for _, sc := range got {
			scenes = append(scenes, marketScene{sc.StudioURL, sc.ID, sc.Title})
		}
	}
	m, err := st.InFlightStudios()
	if err != nil {
		t.Fatal(err)
	}
	return studios, scenes, len(m)
}

func TestMCPMarketplaceScrapeEqualsTheCLI(t *testing.T) {
	for _, limit := range []int{0, 2} {
		site, db := discoverSite(t, true)
		site.fail["d"] = err404
		cliDB := filepath.Join(t.TempDir(), "m.db")
		b, err := os.ReadFile(db)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cliDB, b, 0o600); err != nil {
			t.Fatal(err)
		}
		cli := mdRun(t, site, filepath.Dir(cliDB), true, "", func(o *scrapeOpts) {
			mdJSON(o)
			if limit > 0 {
				o.limit = &limit
			}
		})
		cliOrder := slices.Clone(site.order)
		site.order = nil

		f := newMarketServer(t, site, db)
		args := map[string]any{"preview_id": f.preview(nil).PreviewID}
		if limit > 0 {
			args["limit"] = limit
		}
		var st jobStatusResult
		if out := captureStdout(t, func() { st = f.finished(f.scrape(args).ID) }); out != "" {
			t.Errorf("stdout got %q", out)
		}
		if got := f.scraped(); !slices.Equal(got, cliOrder) || limit > 0 && len(got) != limit {
			t.Errorf("limit %d: scraped %v, the CLI %v", limit, got, cliOrder)
		}
		m := st.Job.MarketplaceScrape
		want := cli.summary(t)
		cliErr := toJSONError(cli.err)
		if e := st.Job.Error; st.Job.State != jobFailed || cliErr == nil || e.Code != cliErr.Code || e.HTTPStatus != cliErr.HTTPStatus || !strings.Contains(e.Message, cliErr.Message) {
			t.Errorf("job = %+v %+v, the CLI's error %+v", st.Job, e, cliErr)
		}
		if m.Summary.Marketplace.Database != db {
			t.Errorf("database = %s", m.Summary.Marketplace.Database)
		}
		m.Summary.Marketplace.Database = want.Marketplace.Database
		if !reflect.DeepEqual(*m.Summary, want) {
			t.Errorf("limit %d: summary\n%+v %+v\nthe CLI's\n%+v %+v", limit, m.Summary, m.Summary.Marketplace, want, want.Marketplace)
		}
		if len(m.Targets) != len(cli.targets()) || m.TargetsTotal != len(m.Targets) || m.TargetsDone != len(m.Targets) {
			t.Fatalf("targets = %+v", m)
		}
		for i, c := range cli.targets() {
			if g := m.Targets[i]; g.URL != c.URL || g.Status != c.Status || g.ScenesSaved != c.ScenesSaved || (g.Error == nil) != (c.Status == statusSaved) {
				t.Errorf("target %d = %+v, the CLI's %+v", i, g, c)
			}
		}
		if m.ByStatus[statusFailed] != 1 || m.ByStatus[statusSaved] != len(m.Targets)-1 || len(m.Problems) != 1 || m.Problems[0].URL != site.root()+"/c/d" {
			t.Errorf("counts %v, problems %+v", m.ByStatus, m.Problems)
		}
		gotStudios, gotScenes, gotMarks := marketRows(t, db)
		wantStudios, wantScenes, wantMarks := marketRows(t, cliDB)
		if !reflect.DeepEqual(gotStudios, wantStudios) || !reflect.DeepEqual(gotScenes, wantScenes) || gotMarks != wantMarks {
			t.Errorf("limit %d: database %v %v %d, the CLI's %v %v %d", limit, gotStudios, gotScenes, gotMarks, wantStudios, wantScenes, wantMarks)
		}
		if files, _ := filepath.Glob(filepath.Join(f.dir, "*")); len(files) != 0 {
			t.Errorf("export files written: %v", files)
		}
		if n := site.listCalls(); n != 2 { // the CLI's and the preview's
			t.Errorf("the site was listed %d times", n)
		}
	}
}

func TestMCPMarketplaceSkipsWhatWasScrapedSince(t *testing.T) {
	for _, stale := range []string{"", "0s"} { // with 0s a stamp is too old at once
		f := newMarketFixture(t, false)
		p := f.preview(map[string]any{"stale": stale})
		f.stamp("a", "c")
		st := f.finished(f.scrape(map[string]any{"preview_id": p.PreviewID, "limit": 3}).ID)
		if got := f.scraped(); !slices.Equal(got, []string{"b", "d"}) {
			t.Errorf("stale %q: scraped %v", stale, got)
		}
		m := st.Job.MarketplaceScrape
		if sum := m.Summary.Marketplace; st.Job.State != jobDone || m.TargetsTotal != 2 || sum.CreatorsFound != 5 || sum.UpToDate != 2 || sum.Due != 2 || sum.Empty != 1 {
			t.Errorf("stale %q: job %+v, marketplace %+v", stale, m, sum)
		}

		p = f.preview(map[string]any{"stale": "0s"})
		f.stamp("a", "b", "c", "d")
		if st = f.finished(f.scrape(map[string]any{"preview_id": p.PreviewID}).ID); st.Job.State != jobDone || st.Job.MarketplaceScrape.TargetsTotal != 0 || len(f.scraped()) != 2 {
			t.Errorf("nothing left: %+v, scraped %v", st.Job, f.scraped())
		}
	}
}

// The site, the store and the pace are those of the preview, which are those
// of the configuration. No argument reaches them.
func TestMCPMarketplaceScrapeTakesNothingButThePreview(t *testing.T) {
	f := newMarketFixture(t, false)
	id := f.preview(nil).PreviewID
	for _, extra := range []string{"url", "urls", "delay", "delay_ms", "site_delay", "db", "database", "workers", "force", "yes", "mode", "stale", "background"} {
		if text, err := jobsCall(context.Background(), f.cs, marketplaceScrapeTool, map[string]any{"preview_id": id, extra: 1}, &marketplaceScrapeOutput{}); err == nil || !strings.Contains(text, "additional properties") {
			t.Errorf("%s: %q", extra, text)
		}
	}
	if text, err := jobsCall(context.Background(), f.cs, marketplaceScrapeTool, map[string]any{}, &marketplaceScrapeOutput{}); err == nil || !strings.Contains(text, "preview_id") {
		t.Errorf("no preview: %q", text)
	}
	foreign := f.jobs.previews.add("import", 7)
	for name, args := range map[string]map[string]any{
		"empty":          {"preview_id": ""},
		"made up":        {"preview_id": "yes"},
		"a URL":          {"preview_id": f.site.root()},
		"another kind":   {"preview_id": foreign},
		"limit 0":        {"preview_id": id, "limit": 0},
		"negative limit": {"preview_id": id, "limit": -1},
	} {
		if je := f.fails(marketplaceScrapeTool, args); je.Code != codeInvalidArgs {
			t.Errorf("%s: %+v", name, je)
		}
	}
	if je := f.fails(marketplacePreviewTool, map[string]any{"preview_id": foreign}); je.Code != codeInvalidArgs {
		t.Errorf("page of another kind: %+v", je)
	}
	if f.site.sceneHits() != 0 {
		t.Fatalf("hits = %v", f.site.hits)
	}
	// None of that used the preview up.
	f.finished(f.scrape(map[string]any{"preview_id": id}).ID)
	if je := f.fails(marketplaceScrapeTool, map[string]any{"preview_id": id}); je.Code != codeInvalidArgs || !strings.Contains(je.Message, "works once") {
		t.Errorf("second use: %+v", je)
	}

	id = f.preview(map[string]any{"stale": "0s"}).PreviewID
	now := time.Now()
	f.jobs.previews.now = func() time.Time { return now.Add(previewLife + time.Minute) }
	if je := f.fails(marketplaceScrapeTool, map[string]any{"preview_id": id}); je.Code != codeInvalidArgs {
		t.Errorf("expired: %+v", je)
	}
	if got := f.scraped(); len(got) != 4 {
		t.Errorf("scraped %v", got)
	}
}

func TestMCPMarketplacePreviewStartsOneRun(t *testing.T) {
	f := newMarketFixture(t, false)
	args := map[string]any{"preview_id": f.preview(nil).PreviewID}
	var mu sync.Mutex
	var started []string
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			var out marketplaceScrapeOutput
			if _, err := jobsCall(context.Background(), f.cs, marketplaceScrapeTool, args, &out); err == nil {
				mu.Lock()
				defer mu.Unlock()
				started = append(started, out.Job.ID)
			}
		})
	}
	wg.Wait()
	if len(started) != 1 {
		t.Fatalf("%d runs from one preview", len(started))
	}
	f.awaitEnd(started[0])
	if got := f.scraped(); len(got) != 4 {
		t.Errorf("scraped %v", got)
	}
}

func TestMCPMarketplaceKeepsThePreviewOfARefusedJob(t *testing.T) {
	f := newMarketFixture(t, false)
	id := f.preview(nil).PreviewID
	held := jobsHold(t, "held")
	f.start("held")
	<-held.started
	for i := range maxWaitingJobs {
		f.start(fmt.Sprint("w", i))
	}
	if je := f.fails(marketplaceScrapeTool, map[string]any{"preview_id": id}); je.Reason != reasonTooManyJobs {
		t.Errorf("error = %+v", je)
	}
	if p := f.page(id, nil); p.PreviewID != id {
		t.Errorf("preview = %+v", p)
	}
	close(held.release)
	var list jobStatusResult
	f.ok(jobStatusTool, nil, &list)
	for _, j := range list.Jobs {
		f.awaitEnd(j.ID)
	}
	job := f.scrape(map[string]any{"preview_id": id})
	if st := f.finished(job.ID); st.Job.State != jobDone || len(f.scraped()) != 4 {
		t.Errorf("job = %+v, scraped %v", st.Job, f.scraped())
	}
	if jobsSc.overlap {
		t.Error("two jobs ran at once")
	}
}

func TestUsePreviewPutsItBack(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	s := newPreviewStore()
	s.now = func() time.Time { return now }
	id := s.add("x", 1)
	bad := errors.New("refused")
	err := usePreview(s, "x", id, func(int, *previewClaim) error {
		if _, err := lookPreview[int](s, "x", id); err == nil {
			t.Error("a preview in use can be taken again")
		}
		for range maxPreviews {
			now = now.Add(time.Second)
			s.add("x", 2)
		}
		return bad
	})
	if !errors.Is(err, bad) {
		t.Errorf("error = %v", err)
	}
	// It is the oldest of too many.
	if _, err := lookPreview[int](s, "x", id); err == nil || len(s.kept) != maxPreviews {
		t.Errorf("%d kept, %v", len(s.kept), err)
	}
	id = s.add("x", 3)
	_ = usePreview(s, "x", id, func(int, *previewClaim) error { return bad })
	now = now.Add(previewLife)
	if _, err := lookPreview[int](s, "x", id); err == nil {
		t.Error("putting a preview back made it younger")
	}
}

// The run goes on with the schedule of the listing, at the delay it had.
func TestMCPMarketplaceKeepsThePace(t *testing.T) {
	site, db := discoverSite(t, false)
	site.suggested, site.paced = time.Millisecond, true
	f := newMarketServer(t, site, db, func(c *config.Config) { c.Delay = 3 })
	p := f.preview(nil)
	f.finished(f.scrape(map[string]any{"preview_id": p.PreviewID}).ID)
	site.mu.Lock()
	defer site.mu.Unlock()
	if p.DelayMs != 3 || site.listDelay != 3*time.Millisecond || len(site.delays) != 4 || len(site.pacers) != 5 {
		t.Fatalf("delay %d, listing %v, creators %v, %d paced requests", p.DelayMs, site.listDelay, site.delays, len(site.pacers))
	}
	for u, d := range site.delays {
		if d != 3*time.Millisecond {
			t.Errorf("%s scraped at %v", u, d)
		}
	}
	for i, q := range site.pacers {
		if q == nil || q != site.pacers[0] {
			t.Errorf("request %d has a schedule of its own", i)
		}
	}
}

func TestMCPMarketplaceBlockBreaker(t *testing.T) {
	site, db := discoverSite(t, false)
	site.creators = []string{"a", "b", "c", "d", "e"}
	site.fail = map[string]error{"a": err403, "b": err429, "c": err403}
	f := newMarketServer(t, site, db)
	st := f.finished(f.scrape(map[string]any{"preview_id": f.preview(nil).PreviewID}).ID)
	if got := f.scraped(); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("scraped %v", got)
	}
	e := st.Job.Error
	if st.Job.State != jobFailed || e == nil || e.Code != codeTransport || e.Reason != reasonBlocked || !strings.Contains(e.Message, marketplacePreviewTool) {
		t.Errorf("job = %+v, error %+v", st.Job, e)
	}
	want := &marketStop{Reason: stopBlocked, Finished: 3, Remaining: 2, Blocked: 3}
	if m := st.Job.MarketplaceScrape; !reflect.DeepEqual(m.Summary.Marketplace.Stopped, want) || m.TargetsDone != 3 || m.TargetsTotal != 5 || m.ByStatus[statusFailed] != 3 {
		t.Errorf("result = %+v, stopped %+v", m, m.Summary.Marketplace.Stopped)
	}
}

func TestMCPMarketplaceStopAndContinue(t *testing.T) {
	for name, how := range map[string]func(*marketFixture) func(){
		"stop_job": func(f *marketFixture) func() { return f.stopAll },
		"shutdown": func(f *marketFixture) func() { return func() { f.jobs.close() } },
	} {
		t.Run(name, func(t *testing.T) {
			f := newMarketFixture(t, false)
			f.onCut("b", how(f))
			job := f.scrape(map[string]any{"preview_id": f.preview(nil).PreviewID})
			j, err := f.jobs.find(job.ID)
			if err != nil {
				t.Fatal(err)
			}
			<-j.over
			s, _ := f.jobs.view(j, &pageInput{Limit: 10})
			m := s.MarketplaceScrape
			want := &marketStop{Reason: stopInterrupted, Finished: 1, Remaining: 3, CutOff: f.site.root() + "/c/b"}
			if s.State != jobStopped || s.Error != nil || !reflect.DeepEqual(m.Summary.Marketplace.Stopped, want) {
				t.Errorf("job = %+v, stopped %+v", s, m.Summary.Marketplace.Stopped)
			}
			if m.TargetsDone != 2 || m.ByStatus[statusInterrupted] != 1 || m.CurrentTarget != nil {
				t.Errorf("result = %+v", m)
			}
			if _, scenes, marks := marketRows(t, f.db); len(scenes) != 2 || marks != 1 {
				t.Errorf("%d scenes and %d marks stored, want the partial save", len(scenes), marks)
			}

			// A server that starts later goes on where this one ended.
			f.onCut("", nil)
			f.site.order = nil
			g := newMarketServer(t, f.site, f.db)
			p := g.preview(nil)
			if p.Repairs != 1 || p.Due != 3 || p.UpToDate != 1 {
				t.Errorf("second preview = %+v", p)
			}
			st := g.finished(g.scrape(map[string]any{"preview_id": p.PreviewID}).ID)
			if got := g.scraped(); st.Job.State != jobDone || !slices.Equal(got, []string{"b", "c", "d"}) {
				t.Errorf("job = %+v, scraped %v", st.Job, got)
			}
		})
	}
}

// A preview asks the site for pages, so it waits for the scrape that runs.
func TestMCPMarketplacePreviewWaitsForAScrape(t *testing.T) {
	f := newMarketFixture(t, false)
	held := jobsHold(t, "held")
	f.start("held")
	<-held.started
	var out marketplacePreviewOutput
	f.ok(marketplacePreviewTool, map[string]any{"url": f.site.root(), "background": true}, &out)
	if out.Job.State != jobWaiting || f.site.listCalls() != 0 {
		t.Errorf("job = %+v, listed %d times", out.Job, f.site.listCalls())
	}
	close(held.release)
	st := f.finished(out.Job.ID)
	id := st.Job.MarketplacePreview.Preview.PreviewID
	f.finished(f.scrape(map[string]any{"preview_id": id}).ID)
	// The preview is used: its job keeps the numbers and offers no id.
	used, _ := f.look(out.Job.ID, nil)
	if p := used.Job.MarketplacePreview.Preview; p == nil || p.PreviewID != "" || p.Creators != nil || p.Due != 4 || used.Total != 0 {
		t.Errorf("used preview = %+v", p)
	}
}

func manyCreators(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("creator%06d", i)
	}
	return out
}

func TestMCPMarketplaceAnswersStaySmall(t *testing.T) {
	const n, most = 10000, 64 << 10
	f := newMarketFixture(t, false)
	f.site.creators = manyCreators(n)
	var out marketplacePreviewOutput
	raw := f.ok(marketplacePreviewTool, map[string]any{"url": f.site.root()}, &out)
	if out.Preview.Due != n || out.Preview.Count != pageDefaultLimit || len(raw) > most {
		t.Errorf("preview: %d due, %d on the page, %d bytes", out.Preview.Due, out.Preview.Count, len(raw))
	}
	p := f.page(out.Preview.PreviewID, map[string]any{"limit": pageMaxLimit, "offset": n - 1})
	if got := slugsOf(f.site, *p.Creators); !slices.Equal(got, []string{fmt.Sprintf("creator%06d", n-1)}) {
		t.Errorf("last page: %v", got)
	}

	d := &marketplaceScrapeJob{total: n, byStatus: map[string]int{}}
	feedMarketplaceJob(d, n)
	s, err := f.jobs.start(jobKindMarketplaceScrape, d, func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	f.awaitEnd(s.ID)
	st, raw := f.look(s.ID, nil)
	m := st.Job.MarketplaceScrape
	if st.Total != n || len(m.Targets) != pageDefaultLimit || m.ByStatus[statusSaved]+m.ByStatus[statusFailed] != n || len(raw) > most {
		t.Errorf("job: %+v, %v, %d bytes", st.pageJSON, m.ByStatus, len(raw))
	}
	if len(m.Problems) != marketplaceProblems || m.Problems[0].URL != fmt.Sprint("https://market.test/", n-1) {
		t.Errorf("problems = %+v", m.Problems)
	}
	var list jobStatusResult
	if raw = f.ok(jobStatusTool, nil, &list); len(raw) > 2<<10 {
		t.Errorf("the list of jobs has %d bytes", len(raw))
	}
}

// feedMarketplaceJob reports n finished creators, every other one failed.
func feedMarketplaceJob(d *marketplaceScrapeJob, n int) {
	for i := range n {
		r, je := scrapeTargetResult{URL: fmt.Sprint("https://market.test/", i), Status: statusSaved, ScenesSaved: 1}, (*jsonError)(nil)
		if i%2 == 1 {
			r.Status, je = statusFailed, &jsonError{Code: codeTransport, Message: strings.Repeat("é", 5000)}
		}
		d.emit(lineTarget, je == nil, r, je)
	}
}

func TestMCPMarketplaceGrowth(t *testing.T) {
	f := newMarketFixture(t, false)
	scaletest.Linear(t, "preview", 500, func(n int) func() {
		f.site.creators = manyCreators(n)
		return func() {
			id, k, err := previewMarketplaceNow(context.Background(), f.cfg, f.jobs.previews, f.site.root(), "", nil)
			if err != nil || id == "" || len(k.due) != n {
				t.Fatal(id, err)
			}
		}
	})
	scaletest.Linear(t, "progress of a run", 1000, func(n int) func() {
		return func() {
			d := &marketplaceScrapeJob{byStatus: map[string]int{}}
			feedMarketplaceJob(d, n)
			d.fill(&jobStatus{}, &pageInput{Limit: pageDefaultLimit})
		}
	})
	// A run in which every creator is up to date by now.
	scaletest.Linear(t, "a run from a preview", 500, func(n int) func() {
		k := &keptMarketplace{numbers: discoverResult{URL: f.site.root()}}
		slugs := manyCreators(n)
		for _, s := range slugs {
			k.due = append(k.due, f.site.root()+"/c/"+s)
		}
		f.db = filepath.Join(t.TempDir(), "m.db")
		f.stamp(slugs...)
		return func() {
			o := marketplaceRunOpts(k, nil)
			if sum, err := scrapeCore(context.Background(), &config.Config{DB: &f.db, CreatorsDir: f.cfg.CreatorsDir, Output: "json"}, o); err != nil || sum.Marketplace.UpToDate != n {
				t.Fatal(err, sum.Marketplace)
			}
		}
	})
}
