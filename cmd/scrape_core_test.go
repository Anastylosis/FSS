package cmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	pkgbFast  = "https://pkgb-fast.example/"
	pkgbBlock = "https://pkgb-block.example/studio"
)

// pkgbScraper emits scenes for URLs under its prefix. With block set it sends
// n scenes, signals emitted, then waits for cancellation.
type pkgbScraper struct {
	id, prefix string
	n          int
	block      bool
	emitted    chan struct{}
}

func (p *pkgbScraper) ID() string               { return p.id }
func (p *pkgbScraper) Patterns() []string       { return nil }
func (p *pkgbScraper) MatchesURL(s string) bool { return strings.HasPrefix(s, p.prefix) }
func (p *pkgbScraper) ListScenes(ctx context.Context, u string, _ scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	ch := make(chan scraper.SceneResult)
	go func() {
		defer close(ch)
		for i := 0; i < p.n; i++ {
			s := models.Scene{ID: strings.TrimPrefix(u, p.prefix) + string(rune('a'+i)), SiteID: p.id, StudioURL: u, Title: "t", URL: u + "/s", ScrapedAt: time.Now().UTC()}
			select {
			case ch <- scraper.Scene(s):
			case <-ctx.Done():
				return
			}
		}
		if p.block {
			close(p.emitted)
			<-ctx.Done()
		}
	}()
	return ch, nil
}

var (
	pkgbFastSc  = &pkgbScraper{id: "pkgbfast", prefix: pkgbFast, n: 5}
	pkgbEmptySc = &pkgbScraper{id: "pkgbempty", prefix: "https://pkgb-empty.example/"}
	pkgbBlockSc = &pkgbScraper{id: "pkgbblock", prefix: "https://pkgb-block.example/", n: 3, block: true}
)

func init() {
	scraper.Register(pkgbFastSc)
	scraper.Register(pkgbBlockSc)
	scraper.Register(pkgbEmptySc)
}

type pkgbEvent struct {
	typ    string
	ok     bool
	result any
	je     *jsonError
}

type pkgbSink struct {
	mu sync.Mutex
	ev []pkgbEvent
}

func (s *pkgbSink) emit(typ string, ok bool, result any, je *jsonError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ev = append(s.ev, pkgbEvent{typ, ok, result, je})
}

func pkgbOpts(t *testing.T, dir string, urls ...string) (scrapeOpts, *pkgbSink) {
	t.Helper()
	t.Setenv("FSS_NO_NOTICES", "1")
	db := ""
	zero := 0
	sink := &pkgbSink{}
	return scrapeOpts{
		urls: urls, creatorsDir: t.TempDir(), outDir: dir, output: "json", workers: 1,
		db: &db, delayMS: &zero, machine: true, stderr: io.Discard, emit: sink.emit,
	}, sink
}

func pkgbCfg() *config.Config { return &config.Config{Output: "json", OutDir: "."} }

func pkgbFlagCmd(args ...string) *cobra.Command {
	c := &cobra.Command{Use: "scrape"}
	f := c.Flags()
	f.String("db", "", "")
	f.Lookup("db").NoOptDefVal = "default"
	f.Int("delay", 0, "")
	f.String("content-language", "", "")
	f.StringArray("performer", nil, "")
	f.String("studio", "", "")
	f.StringArray("creator", nil, "")
	f.Bool("all-creators", false, "")
	f.Bool("full", false, "")
	f.StringSlice("site-delay", nil, "")
	if err := f.Parse(args); err != nil {
		panic(err)
	}
	return c
}

func TestScrapeOptsFrom_triState(t *testing.T) {
	str := func(s string) *string { return &s }
	i := func(n int) *int { return &n }
	tests := []struct {
		name string
		args []string
		db   *string
		dly  *int
		lang *string
		perf *[]string
		stu  *string
	}{
		{name: "absent"},
		{name: "empty", args: []string{"--db=", "--delay=0", "--content-language=", "--performer=", "--studio="},
			db: str(""), dly: i(0), lang: str(""), perf: &[]string{}, stu: str("")},
		{name: "bare db", args: []string{"--db"}, db: str("default")},
		{name: "values", args: []string{"--db=/x.db", "--delay=250", "--content-language=de", "--performer=A,B", "--performer=C", "--studio=S"},
			db: str("/x.db"), dly: i(250), lang: str("de"), perf: &[]string{"A,B", "C"}, stu: str("S")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := scrapeOptsFrom(pkgbFlagCmd(tt.args...), []string{"u"})
			if !reflect.DeepEqual(o.db, tt.db) || !reflect.DeepEqual(o.delayMS, tt.dly) ||
				!reflect.DeepEqual(o.contentLanguage, tt.lang) || !reflect.DeepEqual(o.performers, tt.perf) ||
				!reflect.DeepEqual(o.studio, tt.stu) {
				t.Errorf("got db=%v delay=%v lang=%v perf=%v studio=%v", o.db, o.delayMS, o.contentLanguage, o.performers, o.studio)
			}
			if !reflect.DeepEqual(o.urls, []string{"u"}) {
				t.Errorf("urls = %v", o.urls)
			}
		})
	}
}

func TestScrapeCore_triStateBehaviour(t *testing.T) {
	str := func(s string) *string { return &s }
	neg := -1
	o, _ := pkgbOpts(t, t.TempDir(), pkgbFast+"ts")
	o.delayMS = &neg
	if _, err := scrapeCore(context.Background(), pkgbCfg(), o); err == nil || toJSONError(err).Code != codeInvalidArgs {
		t.Errorf("negative delay: err = %v", err)
	}
	o, _ = pkgbOpts(t, t.TempDir(), pkgbFast+"ts")
	o.performers = &[]string{" , "}
	if _, err := scrapeCore(context.Background(), pkgbCfg(), o); err == nil || !strings.Contains(err.Error(), "--performer") {
		t.Errorf("blank performer: err = %v", err)
	}
	o, _ = pkgbOpts(t, t.TempDir(), pkgbFast+"ts")
	o.studio = str("")
	if _, err := scrapeCore(context.Background(), pkgbCfg(), o); err == nil || !strings.Contains(err.Error(), "--studio") {
		t.Errorf("blank studio: err = %v", err)
	}

	// An absent delay falls back to config; a present one wins.
	o, _ = pkgbOpts(t, t.TempDir(), pkgbFast+"ts2")
	o.delayMS = nil
	o.performers = &[]string{"X, Y"}
	if _, err := scrapeCore(context.Background(), &config.Config{Output: "json", Delay: 0}, o); err != nil {
		t.Fatal(err)
	}
	got, err := store.NewFlat(o.outDir, []string{"json"}).Load(store.KeyFor(pkgbFast + "ts2"))
	if err != nil || len(got) != 5 || !reflect.DeepEqual(got[0].Performers, []string{"X", "Y"}) {
		t.Errorf("override not applied: %v %+v", err, got)
	}
}

func TestScrapeCore_interruptMidTarget(t *testing.T) {
	dir := t.TempDir()
	pkgbBlockSc.emitted = make(chan struct{})
	o, sink := pkgbOpts(t, dir, pkgbBlock, pkgbFast+"after")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-pkgbBlockSc.emitted
		cancel()
	}()
	sum, err := scrapeCore(ctx, pkgbCfg(), o)
	if exitCodeOf(err) != ExitInterrupted {
		t.Fatalf("exit code = %d (%v), want %d", exitCodeOf(err), err, ExitInterrupted)
	}
	var kinds []string
	for _, e := range sink.ev {
		r, _ := e.result.(scrapeTargetResult)
		kinds = append(kinds, e.typ+"/"+r.Status)
	}
	want := []string{"target/interrupted", "target/skipped", "summary/"}
	if !reflect.DeepEqual(kinds, want) {
		t.Errorf("events = %v, want %v", kinds, want)
	}
	if !sum.Interrupted || sum.Skipped != 1 {
		t.Errorf("summary = %+v", sum)
	}
	got, err := store.NewFlat(dir, []string{"json"}).Load(store.KeyFor(pkgbBlock))
	if err != nil || len(got) != 3 {
		t.Errorf("partial file: %d scenes, err %v; want 3", len(got), err)
	}
	if _, err := os.Stat(writtenPaths(pkgbBlock, dir, []string{"json"})[0]); err != nil {
		t.Errorf("partial file missing: %v", err)
	}
}

func TestScrapeCore_cancelBeforeFirstTarget(t *testing.T) {
	dir := t.TempDir()
	o, sink := pkgbOpts(t, dir, pkgbFast+"c1", pkgbFast+"c2")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sum, err := scrapeCore(ctx, pkgbCfg(), o)
	if exitCodeOf(err) != ExitInterrupted {
		t.Fatalf("err = %v", err)
	}
	if len(sink.ev) != 3 || sink.ev[2].typ != "summary" {
		t.Fatalf("events = %+v", sink.ev)
	}
	for _, e := range sink.ev[:2] {
		if r := e.result.(scrapeTargetResult); r.Status != statusSkipped {
			t.Errorf("status = %s", r.Status)
		}
	}
	if sum.Skipped != 2 || !sum.Interrupted {
		t.Errorf("summary = %+v", sum)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Errorf("wrote %d files despite cancel", len(ents))
	}
}

type pkgbPrompt struct{ read bool }

func (p *pkgbPrompt) Read([]byte) (int, error) { p.read = true; return 0, io.EOF }

func TestScrapeCore_machineNeverTouchesStdoutOrStdin(t *testing.T) {
	dir := t.TempDir()
	url := pkgbFast + "hyg"
	seed := make([]models.Scene, 20)
	for i := range seed {
		seed[i] = models.Scene{ID: "old" + string(rune('a'+i)), SiteID: "pkgbfast", StudioURL: url, Title: "t", URL: "u", ScrapedAt: time.Now().UTC()}
	}
	if err := store.NewFlat(dir, []string{"json"}).Save(store.KeyFor(url), seed); err != nil {
		t.Fatal(err)
	}

	pp := &pkgbPrompt{}
	oldIn, oldTTY, oldOut := promptIn, stdinIsTerminal, os.Stdout
	promptIn, stdinIsTerminal = pp, func() bool { return true }
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	var captured bytes.Buffer
	done := make(chan struct{})
	go func() { _, _ = io.Copy(&captured, r); close(done) }()
	defer func() { promptIn, stdinIsTerminal, os.Stdout = oldIn, oldTTY, oldOut }()

	o, _ := pkgbOpts(t, dir, url)
	o.refresh = true
	o.name = "N"
	_, runErr := scrapeCore(context.Background(), pkgbCfg(), o)

	os.Stdout = oldOut
	_ = w.Close()
	<-done
	if exitCodeOf(runErr) != ExitRefused {
		t.Errorf("err = %v, want refused (collapse declined)", runErr)
	}
	if captured.Len() != 0 {
		t.Errorf("core wrote %d bytes to stdout: %q", captured.Len(), captured.String())
	}
	if pp.read {
		t.Error("core read the prompt input")
	}
}

func TestScrapeCore_concurrentRuns(t *testing.T) {
	run := func(t *testing.T, dir string, urlsA, urlsB string) {
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, u := range []string{urlsA, urlsB} {
			o, _ := pkgbOpts(t, dir, u)
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, errs[i] = scrapeCore(context.Background(), pkgbCfg(), o)
			}()
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		for _, u := range []string{urlsA, urlsB} {
			got, err := store.NewFlat(dir, []string{"json"}).Load(store.KeyFor(u))
			if err != nil || len(got) != 5 {
				t.Errorf("%s: %d scenes, err %v", u, len(got), err)
			}
			seen := map[string]bool{}
			for _, s := range got {
				if seen[s.ID] {
					t.Errorf("%s: duplicate %s", u, s.ID)
				}
				seen[s.ID] = true
			}
		}
	}
	t.Run("same studio", func(t *testing.T) { run(t, t.TempDir(), pkgbFast+"same", pkgbFast+"same") })
	t.Run("different studios", func(t *testing.T) { run(t, t.TempDir(), pkgbFast+"one", pkgbFast+"two") })
}

func TestScrapeCore_validationErrorIsReported(t *testing.T) {
	o, sink := pkgbOpts(t, t.TempDir(), pkgbFast+"v")
	o.full, o.refresh = true, true
	_, err := scrapeCore(context.Background(), pkgbCfg(), o)
	var ee *exitError
	if !errors.As(err, &ee) || !ee.reported || len(sink.ev) != 1 || sink.ev[0].typ != "summary" || sink.ev[0].ok {
		t.Errorf("err = %v, events = %+v", err, sink.ev)
	}
}

func TestScrapeCore_machineWarningsGoToBoundStderr(t *testing.T) {
	dir := t.TempDir()
	collapse, empty := pkgbFast, "https://pkgb-empty.example/"
	for _, u := range []struct{ url, site string }{{collapse, "pkgbfast"}, {empty, "pkgbempty"}} {
		seed := make([]models.Scene, 20)
		for i := range seed {
			seed[i] = models.Scene{ID: "old" + string(rune('a'+i)), SiteID: u.site, StudioURL: u.url, Title: "t", URL: "u", ScrapedAt: time.Now().UTC()}
		}
		if err := store.NewFlat(dir, []string{"json"}).Save(store.KeyFor(u.url), seed); err != nil {
			t.Fatal(err)
		}
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldErr := os.Stderr
	os.Stderr = w
	var leaked bytes.Buffer
	done := make(chan struct{})
	go func() { _, _ = io.Copy(&leaked, r); close(done) }()
	defer func() { os.Stderr = oldErr }()

	var buf bytes.Buffer
	o, _ := pkgbOpts(t, dir, collapse, empty)
	o.stderr = &buf
	o.refresh = true
	o.full = false
	_, _ = scrapeCore(context.Background(), pkgbCfg(), o)
	o2, _ := pkgbOpts(t, dir, empty)
	o2.stderr = &buf
	o2.full = true
	_, _ = scrapeCore(context.Background(), pkgbCfg(), o2)

	os.Stderr = oldErr
	_ = w.Close()
	<-done
	if leaked.Len() != 0 {
		t.Errorf("wrote to leaked stderr: %q", leaked.String())
	}
	for _, want := range []string{"re-saw 0 of 20", "scrape returned 0 scenes"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("bound stderr lacks %q:\n%s", want, buf.String())
		}
	}
}
