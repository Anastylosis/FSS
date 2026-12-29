package cmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrg/xdg"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// mdSite is one fake marketplace on a loopback server: the root is the
// server's URL, creators are <root>/c/<slug>. Every request is counted.
type mdSite struct {
	srv       *httptest.Server
	creators  []string
	empty     int  // creators the site reports as having nothing to sell
	failAfter bool // end the list with an error result
	suggested time.Duration
	paced     bool             // take a pacer slot before each request, as real scrapers do
	listPause time.Duration    // between listed creators
	listHold  chan struct{}    // when set, the listing waits for it after the first creator
	pacers    []*scraper.Pacer // the pacer each paced request found on its context

	at []time.Time // arrival of each request

	mu        sync.Mutex
	hits      map[string]int
	listed    int
	delays    map[string]time.Duration
	listDelay time.Duration

	order    []string         // creator slugs in the order their scrapes started
	fail     map[string]error // creator slug -> the error its listing sends; a "partial…" slug also sends a scene
	cutAt    string           // creator whose scrape is cut off after one scene
	cancelAt string           // creator whose scrape is cancelled before any scene
	cancel   context.CancelFunc
}

func (s *mdSite) root() string { return s.srv.URL }

func (s *mdSite) count(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[path]
}

func (s *mdSite) total() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, v := range s.hits {
		n += v
	}
	return n
}

// sceneHits counts the requests made by creator scrapes.
func (s *mdSite) sceneHits() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for p, v := range s.hits {
		if strings.HasPrefix(p, "/c/") {
			n += v
		}
	}
	return n
}

// pace takes a slot the way a real scraper's first request does: from the
// pacer on ctx only, so a creator given a fresh pacer goes out at once.
func (s *mdSite) pace(ctx context.Context) bool {
	if !s.paced {
		return true
	}
	p := scraper.PacerFrom(ctx)
	s.mu.Lock()
	s.pacers = append(s.pacers, p)
	s.mu.Unlock()
	return p == nil || p.Wait(ctx)
}

func (s *mdSite) listCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listed
}

// mdDir is registered once; it claims nothing unless a test has switched a
// site on, so other tests never see it.
type mdDir struct{ cur atomic.Pointer[mdSite] }

var mdSc = &mdDir{}

func init() { scraper.Register(mdSc) }

func useMarketplace(t *testing.T, creators ...string) *mdSite {
	t.Helper()
	s := &mdSite{creators: creators, suggested: 2 * time.Second, hits: map[string]int{}, delays: map[string]time.Duration{}, fail: map[string]error{}}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.hits[r.URL.Path]++
		s.at = append(s.at, time.Now())
		s.mu.Unlock()
		_, _ = io.WriteString(w, "ok")
	}))
	mdSc.cur.Store(s)
	t.Cleanup(func() {
		mdSc.cur.Store(nil)
		s.srv.Close()
	})
	return s
}

func (d *mdDir) ID() string                { return "mktdir" }
func (d *mdDir) Patterns() []string        { return nil }
func (d *mdDir) RecognizesURL(string) bool { return true }

func (d *mdDir) MatchesURL(u string) bool {
	s := d.cur.Load()
	return s != nil && strings.HasPrefix(u, s.root()+"/c/")
}

func (d *mdDir) MatchesRootURL(u string) bool {
	s := d.cur.Load()
	return s != nil && (u == s.root() || u == s.root()+"/")
}

func (d *mdDir) SuggestedDelay() time.Duration {
	if s := d.cur.Load(); s != nil {
		return s.suggested
	}
	return 0
}

func get(u string) error {
	resp, err := http.Get(u)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func (d *mdDir) ListCreators(ctx context.Context, opts scraper.DirectoryOpts) (<-chan scraper.CreatorResult, error) {
	s := d.cur.Load()
	s.mu.Lock()
	s.listed++
	s.listDelay = opts.Delay
	s.mu.Unlock()
	out := make(chan scraper.CreatorResult)
	go func() {
		defer close(out)
		send := func(r scraper.CreatorResult) bool {
			select {
			case out <- r:
				return true
			case <-ctx.Done():
				return false
			}
		}
		if !s.pace(ctx) {
			return
		}
		if err := get(s.root() + "/creators"); err != nil {
			send(scraper.CreatorResult{Err: err})
			return
		}
		for _, c := range s.creators {
			time.Sleep(s.listPause)
			u := s.root() + "/c/" + c
			if strings.HasPrefix(c, "https://") {
				u = c // a page that is not on the site
			}
			if !send(scraper.CreatorResult{URL: u}) {
				return
			}
			if s.listHold != nil {
				select {
				case <-s.listHold:
				case <-ctx.Done():
					return
				}
			}
		}
		for i := 0; i < s.empty; i++ {
			send(scraper.CreatorResult{URL: s.root() + "/c/empty" + string(rune('a'+i)), Empty: true})
		}
		if s.failAfter {
			send(scraper.CreatorResult{Err: scraper.ParseError(s.root()+"/creators2", errors.New("second creator file unreadable"))})
		}
	}()
	return out, nil
}

func (d *mdDir) ListScenes(ctx context.Context, u string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	s := d.cur.Load()
	slug := strings.TrimPrefix(u, s.root()+"/c/")
	s.mu.Lock()
	s.delays[u] = opts.Delay
	s.order = append(s.order, slug)
	ferr, cancel := s.fail[slug], s.cancel
	s.mu.Unlock()
	ch := make(chan scraper.SceneResult, 2)
	if !s.pace(ctx) {
		close(ch)
		return ch, nil
	}
	if err := get(u); err != nil {
		ch <- scraper.Error(err)
		close(ch)
		return ch, nil
	}
	if slug == s.cancelAt {
		cancel()
		close(ch)
		return ch, nil
	}
	if ferr != nil && !strings.HasPrefix(slug, "partial") {
		ch <- scraper.Error(ferr)
		close(ch)
		return ch, nil
	}
	if ferr != nil {
		ch <- scraper.Error(ferr) // a later page lost after this creator's first scene
	}
	ch <- scraper.Scene(models.Scene{ID: "1", SiteID: "mktdir", StudioURL: u, Studio: "S", Title: "t", URL: u + "/v/1", ScrapedAt: time.Now().UTC()})
	if slug == s.cutAt {
		cancel()
	}
	close(ch)
	return ch, nil
}

type mdResult struct {
	sum    scrapeSummaryResult
	err    error
	code   int
	stdout string
	stderr string
	events []pkgbEvent
}

func (r mdResult) targets() []scrapeTargetResult {
	var out []scrapeTargetResult
	for _, e := range r.events {
		if e.typ == lineTarget {
			out = append(out, e.result.(scrapeTargetResult))
		}
	}
	return out
}

// mdRun runs scrapeCore in text mode against the root, answering the prompt
// with answer when terminal is set. dir holds the database and exports.
func mdRun(t *testing.T, s *mdSite, dir string, terminal bool, answer string, mod func(*scrapeOpts)) mdResult {
	t.Helper()
	withPrompt(t, terminal, answer)
	o, sink := pkgbOpts(t, dir, s.root())
	db := filepath.Join(dir, "m.db")
	o.db, o.delayMS, o.output, o.machine, o.emit = &db, nil, "", false, nil
	var errBuf bytes.Buffer
	o.stderr = &errBuf
	if mod != nil {
		mod(&o)
	}
	if o.machine && o.emit == nil {
		o.emit = sink.emit
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.mu.Lock()
	s.cancel = cancel
	s.mu.Unlock()
	var r mdResult
	r.stdout = captureStdout(t, func() {
		_ = captureStderr(t, func() { r.sum, r.err = scrapeCore(ctx, pkgbCfg(), o) })
	})
	r.code, r.stderr, r.events = codeOf(r.err), errBuf.String(), sink.ev
	return r
}

func refusedNotConfirmed(t *testing.T, err error) {
	t.Helper()
	var ce *codedError
	if exitCodeOf(err) != ExitRefused || !errors.As(err, &ce) || ce.code != codeRefused || ce.reason != refusalNotConfirmed {
		t.Fatalf("want refused/not_confirmed exit 2, got exit %d: %v", exitCodeOf(err), err)
	}
}

func noMarketDB(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, "m.db")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("database created before a yes: %v", err)
	}
}

// S1 + S4: only y/yes starts the run; before the answer the creator list is
// the only request, and a declined run leaves no database behind.
func TestMarketplacePromptAnswers(t *testing.T) {
	for _, tc := range []struct {
		name, answer string
		scrape       bool
	}{
		{"yes", "yes\n", true},
		{"y", "y\n", true},
		{"YES padded", "  YES \n", true},
		{"no", "no\n", false},
		{"n", "n\n", false},
		{"empty line", "\n", false},
		{"eof", "", false},
		{"garbage twice", "maybe\nsure\n", false},
		{"garbage then yes", "maybe\nyes\n", true},
		{"garbage then eof", "maybe\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := useMarketplace(t, "a", "b", "c")
			dir := t.TempDir()
			r := mdRun(t, s, dir, true, tc.answer, nil)
			if !strings.Contains(r.stderr, "Scrape all 3 creators? Type yes or no:") {
				t.Fatalf("no question in:\n%s", r.stderr)
			}
			if s.count("/creators") != 1 {
				t.Errorf("creator list fetched %d times", s.count("/creators"))
			}
			if !tc.scrape {
				refusedNotConfirmed(t, r.err)
				if s.total() != 1 || s.sceneHits() != 0 {
					t.Errorf("requests before/without a yes: %v", s.hits)
				}
				noMarketDB(t, dir)
				return
			}
			if r.err != nil {
				t.Fatal(r.err)
			}
			if s.sceneHits() != 3 || s.total() != 4 {
				t.Errorf("hits = %v, want the list and 3 creators", s.hits)
			}
		})
	}
}

// S1: Ctrl-C at the question scrapes nothing and exits 3.
func TestMarketplaceInterruptAtQuestion(t *testing.T) {
	s := useMarketplace(t, "a", "b")
	dir := t.TempDir()
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	withPrompt(t, true, "")
	promptIn = pr
	o, _ := pkgbOpts(t, dir, s.root())
	db := filepath.Join(dir, "m.db")
	var errBuf mdBuffer
	o.db, o.delayMS, o.output, o.machine, o.emit, o.stderr = &db, nil, "", false, nil, &errBuf
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := scrapeCore(ctx, pkgbCfg(), o)
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(errBuf.String(), "Type yes or no") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	var err error
	select {
	case err = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("run did not stop on cancel")
	}
	if exitCodeOf(err) != ExitInterrupted {
		t.Fatalf("exit %d: %v", exitCodeOf(err), err)
	}
	if s.sceneHits() != 0 {
		t.Errorf("creators scraped after an interrupt: %v", s.hits)
	}
	noMarketDB(t, dir)
}

type mdBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *mdBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *mdBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// S2: no terminal, --format json or a reserved stdin refuse without --yes,
// before any request; --force is not a yes.
func TestMarketplaceRefusesWithoutYes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		terminal bool
		mod      func(*scrapeOpts)
	}{
		{"not a terminal", false, nil},
		{"not a terminal with --force", false, func(o *scrapeOpts) { o.force = true }},
		{"json at a terminal", true, func(o *scrapeOpts) { o.machine = true }},
		{"json with --force", true, func(o *scrapeOpts) { o.machine, o.force = true, true }},
		{"cancel-on-stdin-eof", true, func(o *scrapeOpts) { o.cancelIn = strings.NewReader("") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := useMarketplace(t, "a")
			dir := t.TempDir()
			r := mdRun(t, s, dir, tc.terminal, "yes\n", tc.mod)
			refusedNotConfirmed(t, r.err)
			if !strings.Contains(r.err.Error(), "--yes") {
				t.Errorf("refusal does not name --yes: %v", r.err)
			}
			if s.total() != 0 || s.listCalls() != 0 {
				t.Errorf("requests before refusing: %v", s.hits)
			}
			noMarketDB(t, dir)
			if strings.Contains(r.stderr, "Type yes or no") {
				t.Error("prompted")
			}
		})
	}
}

func TestMarketplaceJSONRefusalEnvelope(t *testing.T) {
	s := useMarketplace(t, "a")
	r := mdRun(t, s, t.TempDir(), true, "", func(o *scrapeOpts) { o.machine = true })
	if len(r.events) != 1 || r.events[0].typ != lineSummary || r.events[0].ok {
		t.Fatalf("events = %+v", r.events)
	}
	if je := r.events[0].je; je == nil || je.Code != codeRefused || je.Reason != refusalNotConfirmed {
		t.Fatalf("error = %+v", r.events[0].je)
	}
}

// S5: a root URL must be the only target; anything else is a usage error
// before any request.
func TestMarketplaceMustBeAlone(t *testing.T) {
	cdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cdir, "x.yaml"), []byte("name: X\nstores:\n  - url: "+pkgbFast+"x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		mod  func(*scrapeOpts, *mdSite)
	}{
		{"with another URL", func(o *scrapeOpts, _ *mdSite) { o.urls = append(o.urls, pkgbFast+"x") }},
		{"with one of its creators", func(o *scrapeOpts, s *mdSite) { o.urls = append(o.urls, s.root()+"/c/a") }},
		{"with --creator", func(o *scrapeOpts, _ *mdSite) { o.creatorsDir, o.creators = cdir, []string{"X"} }},
		{"with --all-creators", func(o *scrapeOpts, _ *mdSite) { o.creatorsDir, o.allCreators = cdir, true }},
		{"from --targets-from", func(o *scrapeOpts, s *mdSite) {
			f := filepath.Join(t.TempDir(), "t.txt")
			_ = os.WriteFile(f, []byte(s.root()+"\n"), 0o600)
			o.urls, o.targetsFrom = nil, f
		}},
		{"with --name", func(o *scrapeOpts, _ *mdSite) { o.name = "N" }},
		{"with --studio", func(o *scrapeOpts, _ *mdSite) { st := "S"; o.studio = &st }},
		{"--limit 0", func(o *scrapeOpts, _ *mdSite) { n := 0; o.limit = &n }},
		{`--db=""`, func(o *scrapeOpts, _ *mdSite) { e := ""; o.db = &e }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := useMarketplace(t, "a")
			r := mdRun(t, s, t.TempDir(), true, "yes\n", func(o *scrapeOpts) { o.yes = true; tc.mod(o, s) })
			var ce *codedError
			if !errors.As(r.err, &ce) || ce.code != codeInvalidArgs {
				t.Fatalf("want invalid_args, got %v", r.err)
			}
			if s.total() != 0 || s.listCalls() != 0 {
				t.Errorf("requests: %v", s.hits)
			}
		})
	}
}

// S8: --limit needs a root URL.
func TestLimitWithoutMarketplace(t *testing.T) {
	o, _ := pkgbOpts(t, t.TempDir(), pkgbFast+"lim")
	n := 2
	o.limit = &n
	_, err := scrapeCore(context.Background(), pkgbCfg(), o)
	var ce *codedError
	if !errors.As(err, &ce) || ce.code != codeInvalidArgs || !strings.Contains(err.Error(), "--limit") {
		t.Fatalf("got %v", err)
	}
}

// S8: --limit changes the count, the estimate and the question.
func TestMarketplaceLimit(t *testing.T) {
	s := useMarketplace(t, "a", "b", "c", "d", "e")
	dir := t.TempDir()
	r := mdRun(t, s, dir, true, "y\n", func(o *scrapeOpts) { n := 2; o.limit = &n })
	if r.err != nil {
		t.Fatal(r.err)
	}
	for _, want := range []string{
		"[warn] " + s.root() + " is the whole mktdir marketplace",
		"creators found:   5 (5 to scrape, 0 already up to date); --limit 2 scrapes the first 2",
		"estimated time:   at least 4s, realistically several times that",
		"Scrape the first 2 of 5 creators? Type yes or no:",
	} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("missing %q in:\n%s", want, r.stderr)
		}
	}
	if s.sceneHits() != 2 || s.count("/c/a") != 1 || s.count("/c/b") != 1 {
		t.Errorf("hits = %v, want a and b only", s.hits)
	}
}

func TestMarketplaceEstimate(t *testing.T) {
	for d, want := range map[time.Duration]string{
		30 * time.Second:                "30s",
		15394 * 2 * time.Second:         "8h 33m",
		134000 * 2 * time.Second:        "3d 2h",
		2360 * 2000 * time.Millisecond:  "1h 18m",
		10 * time.Minute:                "10m",
		15393 * 2000 * time.Millisecond: "8h 33m",
	} {
		if got := roughDuration(d); got != want {
			t.Errorf("roughDuration(%v) = %q, want %q", d, got, want)
		}
	}
	if got := groupDigits(15394); got != "15,394" {
		t.Errorf("groupDigits = %q", got)
	}
	if got := groupDigits(1234567); got != "1,234,567" {
		t.Errorf("groupDigits = %q", got)
	}
}

// S9: the delay a marketplace run uses, per the design's "Suggested delay".
func TestMarketplaceDelay(t *testing.T) {
	sug := 2 * time.Second
	for _, tc := range []struct {
		name      string
		cli       bool
		def       time.Duration
		perSite   map[string]int
		want      time.Duration
		explicit  bool
		wantWords string
	}{
		{"default below the suggestion", false, 500 * time.Millisecond, nil, sug, false, "(yours: 500 ms — the run will use 2000 ms)"},
		{"default above the suggestion", false, 5 * time.Second, nil, 5 * time.Second, false, "(yours: 5000 ms — the run will use 5000 ms)"},
		{"--delay below is honoured", true, 100 * time.Millisecond, nil, 100 * time.Millisecond, true, "set with --delay, is below the suggestion; the run will use 100 ms"},
		{"--delay above", true, 3 * time.Second, nil, 3 * time.Second, true, "set with --delay; the run will use 3000 ms"},
		{"site_delays below is honoured", false, 500 * time.Millisecond, map[string]int{"mktdir": 0}, 0, true, "set with --site-delay/site_delays, is below the suggestion; the run will use 0 ms"},
		{"other site's delay is not a choice", false, 500 * time.Millisecond, map[string]int{"pkgbfast": 0}, sug, false, "the run will use 2000 ms"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := useMarketplace(t, "a")
			m := &marketplace{root: s.root(), dir: mdSc}
			m.resolveDelay(tc.cli, siteSettings{defaultDelay: tc.def, delays: tc.perSite})
			if m.delay != tc.want || (m.explicitBy != "") != tc.explicit {
				t.Fatalf("delay = %v (explicit %q), want %v", m.delay, m.explicitBy, tc.want)
			}
			w := m.warning(&marketplaceResult{CreatorsFound: 1, Due: 1, Queued: 1})
			if !strings.Contains(w, "suggested delay:  2000 ms between requests") || !strings.Contains(w, tc.wantWords) {
				t.Errorf("warning:\n%s", w)
			}
		})
	}

	// The run carries the delay to every creator and paces the listing with it.
	s := useMarketplace(t, "a", "b")
	r := mdRun(t, s, t.TempDir(), true, "yes\n", nil)
	if r.err != nil {
		t.Fatal(r.err)
	}
	for u, d := range s.delays {
		if d != 2*time.Second {
			t.Errorf("%s scraped with delay %v, want the suggested 2s", u, d)
		}
	}
	if len(s.delays) != 2 || s.listDelay != 2*time.Second {
		t.Errorf("delays = %v, list delay %v", s.delays, s.listDelay)
	}
}

// S9: the delay spaces the whole run, from the listing through every
// creator, not only the requests within one creator.
func TestMarketplacePacesAcrossCreators(t *testing.T) {
	s := useMarketplace(t, "a", "b", "c", "d")
	s.suggested, s.paced = 60*time.Millisecond, true
	start := time.Now()
	r := mdRun(t, s, t.TempDir(), true, "yes\n", nil)
	if r.err != nil {
		t.Fatal(r.err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.at) != 5 {
		t.Fatalf("requests = %d", len(s.at))
	}
	for i, p := range s.pacers {
		if p == nil || p != s.pacers[0] {
			t.Errorf("request %d paced by %p, want the listing's pacer %p", i, p, s.pacers[0])
		}
	}
	for i := 1; i < len(s.at); i++ {
		// From the start, not the previous arrival: one late request would
		// shorten the gap that follows it.
		if at, want := s.at[i].Sub(start), time.Duration(i)*s.suggested; at < want-want/10 {
			t.Errorf("request %d came %v after the start, want at least %v", i, at, want)
		}
	}
}

// S10: an incomplete or empty list scrapes nothing.
func TestMarketplaceIncompleteOrEmptyList(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*mdSite)
		want string
	}{
		{"error after creators", func(s *mdSite) { s.failAfter = true }, "incomplete"},
		{"no creators", func(s *mdSite) { s.creators = nil }, "listed no creators"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := useMarketplace(t, "a", "b")
			tc.set(s)
			dir := t.TempDir()
			r := mdRun(t, s, dir, true, "yes\n", func(o *scrapeOpts) { o.yes = true })
			if r.err == nil || !strings.Contains(r.err.Error(), tc.want) || r.code != ExitFailure {
				t.Fatalf("got exit %d: %v", r.code, r.err)
			}
			if s.sceneHits() != 0 {
				t.Errorf("scraped from a bad list: %v", s.hits)
			}
			noMarketDB(t, dir)
		})
	}
}

// Creators stamped within the window are skipped; --stale moves the window.
func TestMarketplaceSkipsUpToDate(t *testing.T) {
	s := useMarketplace(t, "a", "b", "c")
	dir := t.TempDir()
	db := filepath.Join(dir, "m.db")
	st, err := store.NewSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	recent := time.Now().UTC().Add(-time.Hour)
	old := recent.Add(-40 * 24 * time.Hour)
	for u, at := range map[string]time.Time{s.root() + "/c/a": recent, s.root() + "/c/b": old} {
		if err := st.UpsertStudio(store.KeyFor(u), models.Studio{URL: u, SiteID: "mktdir", AddedAt: at, LastScrapedAt: &at}); err != nil {
			t.Fatal(err)
		}
	}
	// c was cut off after a recent complete scrape: it is due all the same.
	cURL := s.root() + "/c/c"
	if err := st.UpsertStudio(store.KeyFor(cURL), models.Studio{URL: cURL, SiteID: "mktdir", AddedAt: recent, LastScrapedAt: &recent}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MarkInFlight(store.KeyFor(cURL), recent); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	r := mdRun(t, s, dir, true, "yes\n", nil)
	if r.err != nil {
		t.Fatal(r.err)
	}
	if !strings.Contains(r.stderr, "creators found:   3 (2 to scrape, 1 already up to date)") ||
		!strings.Contains(r.stderr, "Scrape the 2 creators due?") {
		t.Errorf("warning:\n%s", r.stderr)
	}
	if s.count("/c/a") != 0 || s.count("/c/b") != 1 || s.count("/c/c") != 1 {
		t.Errorf("hits = %v", s.hits)
	}

	// Everything is now fresh: nothing to do, no question.
	r = mdRun(t, s, dir, true, "", nil)
	if r.err != nil || !strings.Contains(r.stderr, "nothing to do") || strings.Contains(r.stderr, "Type yes") {
		t.Fatalf("err %v, stderr:\n%s", r.err, r.stderr)
	}
	r = mdRun(t, s, dir, true, "yes\n", func(o *scrapeOpts) { o.stale = "30m" })
	if r.err != nil {
		t.Fatal(r.err)
	}
	if s.count("/c/a") != 1 {
		t.Errorf("--stale 30m did not make a due: %v", s.hits)
	}
}

// S7: no database configured means the default one, named in the warning;
// no export file is written or claimed; -o gets a notice.
func TestMarketplaceUsesDefaultDatabase(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	xdg.Reload()
	t.Cleanup(xdg.Reload)
	s := useMarketplace(t, "a", "b")
	out := t.TempDir()
	r := mdRun(t, s, out, true, "yes\n", func(o *scrapeOpts) {
		o.db, o.output, o.machine, o.yes = nil, "json,csv", true, true
	})
	if r.err != nil {
		t.Fatal(r.err)
	}
	def := config.DefaultDBPath()
	if !strings.HasPrefix(def, data) {
		t.Fatalf("default db %s not under %s", def, data)
	}
	if _, err := os.Stat(def); err != nil {
		t.Fatalf("default database not written: %v", err)
	}
	if !strings.Contains(r.stderr, "the SQLite database at "+def+" (no database is configured, so the default location)") {
		t.Errorf("warning:\n%s", r.stderr)
	}
	if !strings.Contains(r.stderr, "[notice] -o/--output json,csv is ignored") {
		t.Errorf("no -o notice:\n%s", r.stderr)
	}
	tg := r.targets()
	if len(tg) != 2 {
		t.Fatalf("targets = %d", len(tg))
	}
	for _, x := range tg {
		if len(x.Written) != 1 || x.Written[0] != def {
			t.Errorf("written = %v, want only the database", x.Written)
		}
	}
	files, _ := filepath.Glob(filepath.Join(out, "*"))
	if len(files) != 0 {
		t.Errorf("export files written: %v", files)
	}
	m := r.sum.Marketplace
	if m == nil || m.CreatorsFound != 2 || m.Due != 2 || m.Queued != 2 || m.DelayMs != 2000 || m.SuggestedDelayMs != 2000 || m.Database != def {
		t.Errorf("summary marketplace = %+v", m)
	}
}

// S3: the MCP scrape tool refuses a root URL outright, and no URL-taking tool
// lists creators.
func TestMCPRefusesMarketplace(t *testing.T) {
	s := useMarketplace(t, "a")
	c := &config.Config{OutDir: t.TempDir(), CreatorsDir: t.TempDir()}
	cs := connectMCP(t, c)
	call := func(name string, args map[string]any) *mcp.CallToolResult {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res
	}
	res := call("scrape", map[string]any{"urls": []string{s.root()}})
	if !res.IsError || !strings.Contains(textOf(res), "fss scrape") || !strings.Contains(textOf(res), `"marketplace_root"`) {
		t.Fatalf("scrape: %v %s", res.IsError, textOf(res))
	}
	res = call("check_url", map[string]any{"url": s.root()})
	if res.IsError || !strings.Contains(textOf(res), `"supported":false`) {
		t.Errorf("check_url: %s", textOf(res))
	}
	_ = call("detect_platform", map[string]any{"url": s.root()})
	_ = call("list_scrapers", map[string]any{"match": s.root()})
	if s.listCalls() != 0 || s.sceneHits() != 0 || s.count("/creators") != 0 {
		t.Errorf("an MCP tool enumerated creators: list calls %d, hits %v", s.listCalls(), s.hits)
	}
}

// S6: nothing but scrape, discover and two MCP files looks at directories, and
// only the marketplace code they share lists creators. mcp_scrape.go refuses a
// main page. mcp_marketplace.go is offered only under mcp.allow: marketplace;
// it checks the URL of a preview before any request, lists through discoverCore,
// and is the only code that hands a run a saved list.
func TestOnlyScrapeAndDiscoverUseCreatorDirectories(t *testing.T) {
	allowed := map[string]map[string]bool{
		"DirectoryForURL(":  {"scrapetargets.go": true, "mcp_scrape.go": true, "discover.go": true, "mcp_marketplace.go": true},
		"discoverCore(":     {"discover.go": true, "mcp_marketplace.go": true},
		"savedMarketplace{": {"mcp_marketplace.go": true},
		".ListCreators(":    {"scrape_marketplace.go": true},
	}
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for call, ok := range allowed {
			if bytes.Contains(b, []byte(call)) && !ok[f] {
				t.Errorf("%s calls %s; only %v may", f, call, ok)
			}
		}
	}
}

// S6 + S11: a root URL is still no studio: ForURL fails, check says
// unsupported, and the YourVids scraper's MatchesURL rejects every root
// spelling, so no stored studio key can be a root.
func TestMarketplaceRootIsNoStudio(t *testing.T) {
	s := useMarketplace(t, "a")
	if _, err := scraper.ForURL(s.root()); err == nil {
		t.Error("ForURL claims the fake root")
	}
	yv, err := scraper.ForID("yourvids")
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"https://yourvids.com", "https://yourvids.com/", "https://www.yourvids.com", "http://www.yourvids.com/"} {
		if yv.MatchesURL(u) {
			t.Errorf("yourvids MatchesURL(%q)", u)
		}
		if _, err := scraper.ForURL(u); err == nil {
			t.Errorf("ForURL(%q) succeeded", u)
		}
		if d, err := scraper.DirectoryForURL(u); err != nil || d.ID() != "yourvids" {
			t.Errorf("DirectoryForURL(%q) = %v", u, err)
		}
	}
	out, err := runGolden(t, "check", "yourvids.com", "--format", "json")
	if err != nil || !strings.Contains(out, `"supported":false`) {
		t.Errorf("check yourvids.com: %v %s", err, out)
	}
}

var reHostPort = regexp.MustCompile(`127\.0\.0\.1:\d+`)

// runMarketGolden is runGolden with the command's stderr kept.
func runMarketGolden(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	t.Setenv("FSS_NO_NOTICES", "1")
	var errBuf strings.Builder
	defer func() {
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		resetAllFlags(rootCmd)
	}()
	rootCmd.SetOut(nil)
	resetAllFlags(rootCmd)
	rootCmd.SetErr(&errBuf)
	rootCmd.SetArgs(args)
	stdout = captureStdout(t, func() { err = rootCmd.Execute() })
	return stdout, errBuf.String(), err
}

func TestGoldenScrapeMarketplace(t *testing.T) {
	withPrompt(t, false, "")
	s := useMarketplace(t, "alpha", "beta", "gamma")
	dir := t.TempDir()
	norm := func(x string) string { return reHostPort.ReplaceAllString(normalizeOut(x, dir), "<HOST>") }

	out, _, err := runMarketGolden(t, "scrape", s.root(), "--format", "json", "--db="+filepath.Join(dir, "m.db"))
	if exitCodeOf(err) != ExitRefused {
		t.Fatalf("refusal exit %d: %v", exitCodeOf(err), err)
	}
	checkGolden(t, "scrape_marketplace_refused.json.golden", norm(out))
	if s.total() != 0 {
		t.Fatalf("requests: %v", s.hits)
	}

	base := []string{"scrape", s.root(), "--yes", "--limit", "2", "--delay", "2000", "--creators-dir", t.TempDir(), "--out-dir", dir}
	out, _, err = runMarketGolden(t, append(base, "--format", "json", "--db="+filepath.Join(dir, "j.db"))...)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "scrape_marketplace.json.golden", norm(out))

	out, errText, err := runMarketGolden(t, append(base, "--db="+filepath.Join(dir, "t.db"))...)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "scrape_marketplace.text.golden", norm(out+"--- stderr ---\n"+errText))
}

// A listing says it started and, while it runs, how many creators it found,
// on stderr in text mode only.
func TestMarketplaceListingProgress(t *testing.T) {
	defer func(d time.Duration) { listProgressEvery = d }(listProgressEvery)
	listProgressEvery = 20 * time.Millisecond
	s := useMarketplace(t, "a", "b", "c", "d")
	s.listPause = 30 * time.Millisecond
	r := mdRun(t, s, t.TempDir(), true, "yes\n", nil)
	if r.err != nil {
		t.Fatal(r.err)
	}
	start := "Listing the creators of " + s.root() + " ...\n"
	if !strings.HasPrefix(r.stderr, start) || !regexp.MustCompile(`\n  \d creators found so far \(\d+s elapsed\)\n`).MatchString(r.stderr) {
		t.Errorf("stderr:\n%s", r.stderr)
	}
	if strings.Contains(r.stdout, "creators found so far") {
		t.Error("listing progress on stdout")
	}

	s = useMarketplace(t, "a", "b")
	s.listPause = 30 * time.Millisecond
	r = mdRun(t, s, t.TempDir(), true, "", mdJSON)
	if r.err != nil {
		t.Fatal(r.err)
	}
	if strings.Contains(r.stderr, "Listing the creators") || strings.Contains(r.stderr, "found so far") {
		t.Errorf("JSON mode printed listing progress:\n%s", r.stderr)
	}
}
