package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// resultsScraper sends a fixed list of results and records the KnownIDs it got.
type resultsScraper struct {
	id, url string
	results []scraper.SceneResult
	known   map[string]bool
}

func (f *resultsScraper) ID() string               { return f.id }
func (f *resultsScraper) Patterns() []string       { return nil }
func (f *resultsScraper) MatchesURL(s string) bool { return s == f.url }
func (f *resultsScraper) ListScenes(_ context.Context, _ string, o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	f.known = o.KnownIDs
	ch := make(chan scraper.SceneResult, len(f.results))
	for _, r := range f.results {
		ch <- r
	}
	close(ch)
	return ch, nil
}

// The error on a scene sent without its detail page is missing data, exactly
// like a standalone error: counted, and the traversal is incomplete. The scene
// itself is kept, marked.
func TestCollectScenesDetailErrorIsMissingData(t *testing.T) {
	sc := &resultsScraper{id: "dm", results: []scraper.SceneResult{
		scraper.Scene(models.Scene{ID: "1", SiteID: "dm"}),
		scraper.SceneWithoutDetail(models.Scene{ID: "2", SiteID: "dm"}, scraper.ParseError("https://example.com/v/2", errors.New("no video block"))),
	}}
	var errw bytes.Buffer
	ctx := withRunIO(context.Background(), &bytes.Buffer{}, &errw, false, nil)
	scenes, tr, err := collectScenes(ctx, sc, "https://example.com", scraper.ListOpts{}, sceneOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	if len(scenes) != 2 || scenes[0].DetailMissing || !scenes[1].DetailMissing {
		t.Fatalf("scenes = %+v, want 1 unmarked and 2 marked", scenes)
	}
	if !tr.incomplete || tr.failures.Parse != 1 {
		t.Errorf("traversal = %+v, want incomplete with one parse failure", tr)
	}
	if !strings.Contains(errw.String(), "no video block") {
		t.Errorf("warning not printed: %q", errw.String())
	}

	// An absent detail page costs no data, as for a standalone error.
	sc.results = []scraper.SceneResult{scraper.SceneWithoutDetail(models.Scene{ID: "3", SiteID: "dm"}, scraper.AbsentError("https://example.com/v/3", errors.New("HTTP 404")))}
	_, tr, err = collectScenes(ctx, sc, "https://example.com", scraper.ListOpts{}, sceneOverrides{})
	if err != nil || tr.incomplete || tr.failures.Absent != 1 {
		t.Errorf("absent detail: traversal %+v, err %v; want complete with one absent failure", tr, err)
	}
}

func TestCarryOverDetailMissing(t *testing.T) {
	complete := models.Scene{ID: "1", SiteID: "x", Title: "Stored", Description: "long", Performers: []string{"A"}}
	marked := models.Scene{ID: "1", SiteID: "x", Title: "Stored card", Thumbnail: "old.jpg", DetailMissing: true}
	card := models.Scene{ID: "1", SiteID: "x", Title: "Card title", Thumbnail: "new.jpg", DetailMissing: true}
	full := models.Scene{ID: "1", SiteID: "x", Title: "Full", Description: "fresh"}

	for _, preserve := range []bool{true, false} {
		// Without detail over a complete record: stored detail fills the gaps
		// even under --no-preserve, fresh card values win, and it is not marked.
		got := carryOver(card, complete, preserve)
		if got.DetailMissing || got.Description != "long" || len(got.Performers) != 1 || got.Title != "Card title" || got.Thumbnail != "new.jpg" {
			t.Errorf("preserve=%v, card over complete = %+v", preserve, got)
		}
		// A complete scene clears the mark.
		if got := carryOver(full, marked, preserve); got.DetailMissing {
			t.Errorf("preserve=%v, complete over marked stayed marked", preserve)
		}
	}
	// Without detail over a marked record stays marked; --no-preserve is honoured.
	if got := carryOver(models.Scene{ID: "1", SiteID: "x", DetailMissing: true}, marked, true); !got.DetailMissing || got.Thumbnail != "old.jpg" {
		t.Errorf("card over marked, preserve = %+v", got)
	}
	if got := carryOver(models.Scene{ID: "1", SiteID: "x", DetailMissing: true}, marked, false); !got.DetailMissing || got.Thumbnail != "" {
		t.Errorf("card over marked, no-preserve = %+v", got)
	}
	// With nothing stored the scene is new and keeps its mark (mergeRun).
	out := mergeRun(nil, []models.Scene{card}, traversal{}, absentKeep, true, time.Now(), churnRules{})
	if len(out.scenes) != 1 || !out.scenes[0].DetailMissing || out.cov.detailMissing != 1 {
		t.Errorf("new marked scene: %+v, count %d", out.scenes, out.cov.detailMissing)
	}
}

func TestRetryDetail(t *testing.T) {
	now := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name  string
		s     models.Scene
		retry bool
	}{
		{"unmarked", models.Scene{FirstSeenAt: now}, false},
		{"fresh", models.Scene{DetailMissing: true, FirstSeenAt: now.Add(-time.Hour)}, true},
		{"just inside", models.Scene{DetailMissing: true, FirstSeenAt: now.Add(-detailRetryWindow + time.Second)}, true},
		{"at the window", models.Scene{DetailMissing: true, FirstSeenAt: now.Add(-detailRetryWindow)}, false},
		{"zero first seen", models.Scene{DetailMissing: true}, false},
	} {
		if got := retryDetail(c.s, now); got != c.retry {
			t.Errorf("%s: retryDetail = %v, want %v", c.name, got, c.retry)
		}
	}
	if detailRetryWindow != 30*24*time.Hour {
		t.Errorf("window = %v, want 30 days", detailRetryWindow)
	}
}

func TestScrapeIncremental_detailMissingNotKnown(t *testing.T) {
	const url = "https://example.com/detail-missing-known"
	now := time.Now().UTC()
	old := now.Add(-40 * 24 * time.Hour)
	st := store.NewFlat(t.TempDir(), []string{"json"})
	if err := st.Save(store.KeyFor(url), []models.Scene{
		{ID: "complete", SiteID: "dmk", Title: "C", URL: "u1", ScrapedAt: now},
		{ID: "recent", SiteID: "dmk", Title: "R", URL: "u2", ScrapedAt: now, FirstSeenAt: now.Add(-24 * time.Hour), DetailMissing: true},
		{ID: "old", SiteID: "dmk", Title: "O", URL: "u3", ScrapedAt: now, FirstSeenAt: old, DetailMissing: true},
	}); err != nil {
		t.Fatal(err)
	}
	sc := &resultsScraper{id: "dmk"}
	var buf bytes.Buffer
	ctx := withRunIO(context.Background(), &buf, &buf, false, nil)
	if _, cov, err := scrapeIncremental(ctx, sc, st, url, scraper.ListOpts{}, true, sceneOverrides{}); err != nil {
		t.Fatal(err)
	} else if cov.detailMissing != 2 {
		t.Errorf("detailMissing = %d, want 2 (both marked scenes are still stored)", cov.detailMissing)
	}
	if !sc.known["complete"] || sc.known["recent"] || !sc.known["old"] {
		t.Errorf("KnownIDs = %v, want complete and old, not recent", sc.known)
	}
	for _, want := range []string{"note: retrying 1 scene(s) stored without their detail page\n", "  2 scene(s) stored without their detail page\n"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("output %q lacks %q", buf.String(), want)
		}
	}

	// A studio spanning several sites still withholds KnownIDs entirely, but
	// the marked scene is still retried, so the retry notice prints after the
	// multi-site note.
	if err := st.Save(store.KeyFor(url), []models.Scene{
		{ID: "recent", SiteID: "dmk", Title: "R", URL: "u2", ScrapedAt: now, FirstSeenAt: now, DetailMissing: true},
		{ID: "other", SiteID: "dmk2", Title: "X", URL: "u4", ScrapedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if _, _, err := scrapeIncremental(ctx, sc, st, url, scraper.ListOpts{}, true, sceneOverrides{}); err != nil {
		t.Fatal(err)
	}
	span, retry := strings.Index(buf.String(), "stored scenes span 2 sites"), strings.Index(buf.String(), "note: retrying 1 scene(s) stored without their detail page")
	if sc.known != nil || span < 0 || retry < span {
		t.Errorf("multi-site: KnownIDs = %v, output %q", sc.known, buf.String())
	}
}

// Nothing marked: no note, no count line, so existing text output is unchanged.
func TestScrapeIncremental_noDetailMissingPrintsNothing(t *testing.T) {
	const url = "https://example.com/detail-missing-none"
	now := time.Now().UTC()
	st := store.NewFlat(t.TempDir(), []string{"json"})
	if err := st.Save(store.KeyFor(url), []models.Scene{{ID: "a", SiteID: "dmn", Title: "A", URL: "u", ScrapedAt: now}}); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	ctx := withRunIO(context.Background(), &buf, &buf, false, nil)
	sc := &resultsScraper{id: "dmn", results: []scraper.SceneResult{scraper.Scene(models.Scene{ID: "b", SiteID: "dmn", Title: "B"})}}
	if _, _, err := scrapeIncremental(ctx, sc, st, url, scraper.ListOpts{}, true, sceneOverrides{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "detail page") {
		t.Errorf("output mentions detail pages with nothing marked: %q", buf.String())
	}
}

// A detail error makes the run incomplete, so --full keeps the scenes it did
// not reach and the studio is not stamped; the mark is still saved.
func TestFullWithDetailErrorKeepsUnreachedAndSavesMark(t *testing.T) {
	const url = "https://example.com/detail-missing-full"
	now := time.Now().UTC().Truncate(time.Second)
	st, err := store.NewSQLite(filepath.Join(t.TempDir(), "fss.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if err := st.Save(store.KeyFor(url), []models.Scene{
		{ID: "a", SiteID: "dmf", Title: "A", URL: "u1", Description: "stored detail", ScrapedAt: now},
		{ID: "b", SiteID: "dmf", Title: "B", URL: "u2", ScrapedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	detailErr := scraper.TransportError("https://example.com/v", errors.New("HTTP 503"))
	scraper.Register(&resultsScraper{id: "dmf", url: url, results: []scraper.SceneResult{
		scraper.SceneWithoutDetail(models.Scene{ID: "a", SiteID: "dmf", Title: "A card", URL: "u1", ScrapedAt: now}, detailErr),
		scraper.SceneWithoutDetail(models.Scene{ID: "c", SiteID: "dmf", Title: "C card", URL: "u3", ScrapedAt: now}, detailErr),
	}})
	var buf bytes.Buffer
	ctx := withRunIO(context.Background(), &buf, &buf, false, nil)
	if err := scrapeOne(ctx, st, scrapeTarget{url: url}, "", "", t.TempDir(), []string{"json"},
		true, false, false, true, 1, siteSettings{}, sceneOverrides{}); err != nil {
		t.Fatalf("scrapeOne: %v\n%s", err, buf.String())
	}
	got := map[string]models.Scene{}
	scenes, err := st.Load(store.KeyFor(url))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range scenes {
		got[s.ID] = s
	}
	if _, ok := got["b"]; !ok {
		t.Error("unreached scene b dropped by an incomplete --full")
	}
	if a := got["a"]; a.DetailMissing || a.Description != "stored detail" || a.Title != "A card" {
		t.Errorf("a = %+v, want stored detail kept, card title, unmarked", a)
	}
	if !got["c"].DetailMissing {
		t.Error("new scene c saved without its mark")
	}
	studios, err := st.ListStudios()
	if err != nil || len(studios) != 1 || studios[0].LastScrapedAt != nil {
		t.Errorf("studios = %+v, %v; want one, not stamped", studios, err)
	}
	if !strings.Contains(buf.String(), "traversal incomplete") || !strings.Contains(buf.String(), "  1 scene(s) stored without their detail page\n") {
		t.Errorf("output = %q", buf.String())
	}
}

func TestTargetResultDetailMissingScenesOmittedAtZero(t *testing.T) {
	for _, n := range []int{0, 3} {
		oc := &targetOutcome{haveCov: true}
		oc.cov.detailMissing = n
		b, err := json.Marshal(buildTargetResult(scrapeRun{}, scrapeTarget{url: "https://x.example"}, oc, statusSaved, 0))
		if err != nil {
			t.Fatal(err)
		}
		has := strings.Contains(string(b), `"detailMissingScenes":3`)
		if absent := !strings.Contains(string(b), "detailMissingScenes"); (n == 0) != absent || (n == 3) != has {
			t.Errorf("n=%d: %s", n, b)
		}
	}
}

func TestCanaryCountsDetailErrors(t *testing.T) {
	const url = "https://detail.canary.example"
	scraper.Register(&resultsScraper{id: "dmcanary", url: url, results: []scraper.SceneResult{
		scraper.Scene(models.Scene{ID: "1", SiteID: "dmcanary", Title: "A"}),
		scraper.SceneWithoutDetail(models.Scene{ID: "2", SiteID: "dmcanary", Title: "B"}, scraper.ParseError(url+"/v/2", errors.New("no video block"))),
	}})
	res, err := canaryCore(context.Background(), &config.Config{}, canaryOpts{url: url, scenes: 5})
	if err != nil {
		t.Fatal(err)
	}
	if res.Canary.Scenes != 2 || res.Canary.Failures.Parse != 1 {
		t.Errorf("canary = %+v, want 2 scenes and one parse failure", res.Canary)
	}
}
