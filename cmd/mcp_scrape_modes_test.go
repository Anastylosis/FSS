package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const modesURL = "https://mcpmodes.example/studio"

// modesScraper sends the scenes a test gives it. With hold set, it closes
// started after the second one and waits for the end of the run.
type modesScraper struct {
	mu      sync.Mutex
	scenes  []models.Scene
	hold    bool
	started chan struct{}
}

var modesSc = &modesScraper{}

func init() { scraper.Register(modesSc) }

func (m *modesScraper) ID() string         { return "mcpmodes" }
func (m *modesScraper) Patterns() []string { return nil }
func (m *modesScraper) MatchesURL(s string) bool {
	return strings.HasPrefix(s, "https://mcpmodes.example/")
}

func (m *modesScraper) ListScenes(ctx context.Context, _ string, _ scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	m.mu.Lock()
	scenes, hold, started := slices.Clone(m.scenes), m.hold, m.started
	m.mu.Unlock()
	ch := make(chan scraper.SceneResult)
	go func() {
		defer close(ch)
		for i, s := range scenes {
			if hold && i == 2 {
				close(started)
				<-ctx.Done()
				return
			}
			select {
			case ch <- scraper.Scene(s):
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch, nil
}

func (m *modesScraper) set(scenes []models.Scene, hold bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.scenes, m.hold, m.started = scenes, hold, make(chan struct{})
}

func modesScenes(prefix string, n int) []models.Scene {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	out := make([]models.Scene, n)
	for i := range out {
		id := fmt.Sprint(prefix, i)
		out[i] = models.Scene{ID: id, SiteID: "mcpmodes", StudioURL: modesURL, Studio: "Studio", Title: "Title " + id,
			Description: "About " + id, URL: modesURL + "/" + id, Date: at, ScrapedAt: at, Performers: []string{"Pat Example"}}
	}
	return out
}

// modesStore is one server with the group on, and its store.
type modesStore struct {
	*jobsFixture
	db string
}

func newModesStore(t *testing.T, sqlite bool) *modesStore {
	t.Helper()
	s := &modesStore{}
	s.jobsFixture = newJobsFixture(t, allow(config.MCPAllowFullScrape), func(c *config.Config) {
		if sqlite {
			s.db = filepath.Join(t.TempDir(), "m.db")
			c.DB = &s.db
		}
	})
	return s
}

func (s *modesStore) open() store.Store {
	s.t.Helper()
	if s.db == "" {
		return store.NewFlat(s.dir, []string{"json"})
	}
	db, err := store.NewSQLite(s.db)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = db.Close() })
	return db
}

// stored returns the scenes by ID, with the times of this run left out.
func (s *modesStore) stored() map[string]models.Scene {
	s.t.Helper()
	list, err := s.open().Load(store.KeyFor(modesURL))
	if err != nil {
		s.t.Fatal(err)
	}
	out := map[string]models.Scene{}
	for _, sc := range list {
		sc.FirstSeenAt = time.Time{}
		if sc.DeletedAt != nil {
			sc.DeletedAt = &time.Time{}
		}
		out[sc.ID] = sc
	}
	return out
}

func (s *modesStore) cli(full, refresh bool) scrapeSummaryResult {
	s.t.Helper()
	sum, err := scrapeCore(context.Background(), s.cfg, scrapeOpts{urls: []string{modesURL}, full: full, refresh: refresh, machine: true})
	if err != nil {
		s.t.Fatal(err)
	}
	return sum
}

func (s *modesStore) args(mode string) map[string]any {
	return map[string]any{"urls": []string{modesURL}, "mode": mode}
}

func onBothStores(t *testing.T, f func(t *testing.T, sqlite bool)) {
	t.Run("json", func(t *testing.T) { f(t, false) })
	t.Run("sqlite", func(t *testing.T) { f(t, true) })
}

func TestMCPScrapeModesEqualTheCLI(t *testing.T) {
	onBothStores(t, func(t *testing.T, sqlite bool) {
		for _, mode := range []string{modeFull, modeRefresh, modeIncremental, ""} {
			viaCLI, viaMCP, viaJob := newModesStore(t, sqlite), newModesStore(t, sqlite), newModesStore(t, sqlite)
			modesSc.set(modesScenes("s", 12), false)
			for _, s := range []*modesStore{viaCLI, viaMCP, viaJob} {
				s.cli(false, false)
			}
			// Two scenes are gone, one is new, one has a new title and one has
			// lost its description.
			next := append(modesScenes("s", 10), modesScenes("new", 1)...)
			next[0].Title, next[1].Description = "Another title", ""
			modesSc.set(next, false)

			viaCLI.cli(mode == modeFull, mode == modeRefresh)
			args := viaMCP.args(mode)
			if mode == "" {
				delete(args, "mode")
			}
			var out scrapeOutput
			viaMCP.ok("scrape", args, &out)
			wantMode := mode
			if mode == "" {
				wantMode = modeIncremental
			}
			if len(out.Targets) != 1 || out.Targets[0].Mode != wantMode || out.Targets[0].Status != statusSaved {
				t.Errorf("%q: targets = %+v", mode, out.Targets)
			}
			args["background"] = true
			viaJob.ok("scrape", args, &out)
			viaJob.awaitEnd(out.Job.ID)
			if st := viaJob.status(out.Job.ID, nil); st.Job.State != jobDone || st.Job.Scrape.Targets[0].Mode != wantMode {
				t.Errorf("%q: job = %+v", mode, st.Job)
			}

			want := viaCLI.stored()
			for name, s := range map[string]*modesStore{"call": viaMCP, "job": viaJob} {
				if got := s.stored(); !reflect.DeepEqual(got, want) {
					t.Errorf("%q by %s: stored\n%+v\nwant\n%+v", mode, name, got, want)
				}
			}
			gone, there := want["s11"]
			switch mode {
			case modeFull:
				if there || len(want) != 11 {
					t.Errorf("full kept a scene the site no longer lists: %d scenes", len(want))
				}
			case modeRefresh:
				if gone.DeletedAt == nil || len(want) != 13 {
					t.Errorf("refresh: %d scenes, s11 = %+v", len(want), gone)
				}
			default:
				if !there || gone.DeletedAt != nil || len(want) != 13 {
					t.Errorf("incremental: %d scenes, s11 = %+v", len(want), gone)
				}
			}
			if want["s0"].Title != "Another title" || want["s1"].Description != "About s1" {
				t.Errorf("%q: %+v %+v", mode, want["s0"], want["s1"])
			}
		}
	})
}

func TestMCPScrapeGuardsRefuse(t *testing.T) {
	churned := modesScenes("s", 12)
	for i := range churned {
		churned[i].Title = fmt.Sprint("Menu ", i)
	}
	next := map[string][]models.Scene{
		refusalZeroScenes:       nil,
		refusalCoverageCollapse: modesScenes("s", 3),
		refusalAllNew:           modesScenes("other", 12),
		refusalFieldChurn:       churned,
	}
	onBothStores(t, func(t *testing.T, sqlite bool) {
		// A terminal is no reason to ask.
		withPrompt(t, true, "yes\nyes\nyes\nyes\n")
		s := newModesStore(t, sqlite)
		modesSc.set(modesScenes("s", 12), false)
		s.cli(false, false)
		before := s.stored()
		for reason, scenes := range next {
			modesSc.set(scenes, false)
			for _, mode := range []string{modeFull, modeRefresh} {
				check := func(how string, je *jsonError, targets []scrapeTargetResult) {
					t.Helper()
					if je == nil || je.Code != codeRefused || !strings.Contains(je.Message, "only the person can override this, on the command line") {
						t.Errorf("%s %s %s: error = %+v", reason, mode, how, je)
						return
					}
					if len(targets) != 1 || targets[0].Status != statusRefused || !slices.Contains(targets[0].GuardWarnings, reason) && targets[0].RefusalReason != reason {
						t.Errorf("%s %s %s: targets = %+v", reason, mode, how, targets)
					}
				}
				args := s.args(mode)
				res, err := jobsCall(context.Background(), s.cs, "scrape", args, &scrapeOutput{})
				if err == nil {
					t.Fatalf("%s %s: saved: %s", reason, mode, res)
				}
				var e struct {
					jsonError
					scrapeOutput
				}
				if err := json.Unmarshal([]byte(res), &e); err != nil {
					t.Fatal(err)
				}
				check("call", &e.jsonError, e.Targets)

				args["background"] = true
				var out scrapeOutput
				s.ok("scrape", args, &out)
				s.awaitEnd(out.Job.ID)
				st := s.status(out.Job.ID, nil)
				if st.Job.State != jobFailed {
					t.Errorf("%s %s: job = %+v", reason, mode, st.Job)
				}
				check("job", st.Job.Error, st.Job.Scrape.Targets)
				if got := s.stored(); !reflect.DeepEqual(got, before) {
					t.Errorf("%s %s changed the store", reason, mode)
				}
			}
		}
	})
}

// A client has no word for the flags that get past a guard or blank a field.
func TestMCPScrapeModesHaveNoWayPastAGuard(t *testing.T) {
	s := newModesStore(t, false)
	modesSc.set(modesScenes("s", 12), false)
	s.cli(false, false)
	before := s.stored()
	modesSc.set(nil, false)
	for _, extra := range []string{"force", "yes", "no_preserve", "noPreserve", "full", "refresh", "delay", "db", "out_dir"} {
		args := s.args(modeFull)
		args[extra] = true
		if text, err := jobsCall(context.Background(), s.cs, "scrape", args, &scrapeOutput{}); err == nil || !strings.Contains(text, "additional properties") {
			t.Errorf("%s: %q", extra, text)
		}
	}
	for _, mode := range []string{"force", "FULL", "full --force", "full\n", strings.Repeat("x", 10000)} {
		if je := s.fails("scrape", s.args(mode)); je.Code != codeInvalidArgs || len(je.Message) > 300 {
			t.Errorf("mode %.20q: %+v", mode, je)
		}
	}
	if got := s.stored(); !reflect.DeepEqual(got, before) {
		t.Error("the store changed")
	}
}

func TestMCPStoppedFullScrapeRemovesNothing(t *testing.T) {
	onBothStores(t, func(t *testing.T, sqlite bool) {
		for _, mode := range []string{modeFull, modeRefresh} {
			s := newModesStore(t, sqlite)
			modesSc.set(modesScenes("s", 12), false)
			s.cli(false, false)
			before := s.stored()
			modesSc.set(modesScenes("s", 12), true)
			args := s.args(mode)
			args["background"] = true
			var out scrapeOutput
			s.ok("scrape", args, &out)
			<-modesSc.started
			s.stop(out.Job.ID)
			s.awaitEnd(out.Job.ID)
			if st := s.status(out.Job.ID, nil); st.Job.State != jobStopped {
				t.Errorf("%s: job = %+v", mode, st.Job)
			}
			if got := s.stored(); !reflect.DeepEqual(got, before) {
				t.Errorf("%s: a stopped run changed the stored scenes", mode)
			}
		}
	})
}

func TestExplainRefusalOnlyWhereAGuardRefused(t *testing.T) {
	err := withReason(codeRefused, refusalZeroScenes, fmt.Errorf("refused"))
	refused, fine := scrapeSummaryResult{Targets: 2, Refused: 1, Failed: 1}, scrapeSummaryResult{Targets: 2, Failed: 1}
	if got := explainRefusal(modeFull, fine, err); got.Error() != err.Error() {
		t.Errorf("no refusal: %v", got)
	}
	if got := explainRefusal("", refused, err); got.Error() != err.Error() {
		t.Errorf("incremental: %v", got)
	}
	if explainRefusal(modeFull, refused, nil) != nil {
		t.Error("nil became an error")
	}
	// Another target failed, and its error is the one the run ends with.
	je := toJSONError(explainRefusal(modeRefresh, refused, withCode(codeTransport, fmt.Errorf("lost"))))
	if je.Code != codeTransport || !strings.Contains(je.Message, "1 of 2 studios") || !strings.Contains(je.Message, "--refresh --force") {
		t.Errorf("error = %+v", je)
	}
}
