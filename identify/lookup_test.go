package identify

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/match"
)

type lookupFunc func(ctx context.Context, path string) (Found, error)

func (f lookupFunc) Lookup(ctx context.Context, path string) (Found, error) { return f(ctx, path) }

// answers maps base names to what the lookup says, and records the calls.
type answers struct {
	found map[string]Found
	errs  map[string]error
	asked []string
}

func (a *answers) Lookup(_ context.Context, path string) (Found, error) {
	name := filepath.Base(path)
	a.asked = append(a.asked, name)
	return a.found[name], a.errs[name]
}

func touch(t *testing.T, dir string, names ...string) []string {
	t.Helper()
	var paths []string
	for _, n := range names {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	return paths
}

func titled(title string) *match.MergedScene { return &match.MergedScene{Title: title} }

func TestLookupStatuses(t *testing.T) {
	dir := t.TempDir()
	a := &answers{
		found: map[string]Found{
			"hit.mp4":     {Status: FoundScene, Scene: titled("Some Title"), Method: "piece", Reason: "same content", PossiblePerformers: []string{"Hester"}},
			"miss.mp4":    {Status: FoundNothing, Reason: "nothing has it"},
			"many.mp4":    {Status: FoundAmbiguous, Method: "exact", Reason: "two have it", AmbiguousPerformers: []string{"Pearl"}},
			"thin.mp4":    {Status: FoundUnusable, Method: "exact", Reason: "says too little"},
			"untitled.ts": {Status: FoundScene, Scene: titled(" "), Method: "exact", Reason: "same name"},
			"nil.mp4":     {Status: FoundScene, Method: "exact"},
			"odd.mp4":     {Status: "new", Scene: titled("Ignored")},
		},
		errs: map[string]error{"locked.mp4": errors.New("cannot read it")},
	}
	videos := touch(t, dir, "hit.mp4", "miss.mp4", "many.mp4", "thin.mp4", "untitled.ts", "nil.mp4", "odd.mp4", "zero.mp4", "locked.mp4", "done.mp4")
	touch(t, dir, "done.nfo")

	results := RunContext(t.Context(), videos, nil, Options{Apply: true, Lookup: a})

	type row struct {
		Confidence         match.MatchConfidence
		Skipped            bool
		SkipReason, Reason string
		Method             string
	}
	want := map[string]row{
		"hit.mp4":     {Confidence: match.MatchExact, Method: "piece", Reason: "same content"},
		"miss.mp4":    {Confidence: match.MatchNone, Reason: "nothing has it"},
		"many.mp4":    {Confidence: match.MatchAmbiguous, Method: "exact", Reason: "two have it"},
		"thin.mp4":    {Confidence: match.MatchNone, Skipped: true, SkipReason: "says too little", Method: "exact"},
		"untitled.ts": {Confidence: match.MatchNone, Skipped: true, SkipReason: "no title found", Method: "exact"},
		"nil.mp4":     {Confidence: match.MatchNone, Method: "exact"},
		"odd.mp4":     {Confidence: match.MatchNone},
		"zero.mp4":    {Confidence: match.MatchNone},
		"locked.mp4":  {Confidence: match.MatchNone, Skipped: true, SkipReason: "cannot read it"},
		"done.mp4":    {Confidence: match.MatchNone, Skipped: true, SkipReason: "nfo exists"},
	}
	got := map[string]row{}
	for _, r := range results {
		name := filepath.Base(r.VideoPath)
		got[name] = row{r.Confidence, r.Skipped, r.SkipReason, r.Reason, r.Method}
		_, err := os.Stat(r.NFOPath)
		if wrote := err == nil; wrote != (name == "hit.mp4" || name == "done.mp4") {
			t.Errorf("%s: .nfo there = %v", name, wrote)
		}
		if (r.Scene != nil) != (name == "hit.mp4") {
			t.Errorf("%s: scene = %v", name, r.Scene)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("results\n got %+v\nwant %+v", got, want)
	}
	if s := Summarize(results); s != (Stats{Total: 10, Matched: 1, Unmatched: 4, Ambiguous: 1, Skipped: 4}) {
		t.Errorf("stats = %+v", s)
	}
	for _, name := range a.asked {
		if name == "done.mp4" {
			t.Error("asked about a video that has an .nfo")
		}
	}

	if err := WriteReport(dir, results); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "fss-report.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"\nmiss.mp4 (nothing has it)\n", "\nzero.mp4\n", "\nmany.mp4 (two have it)\n",
		"\nthin.mp4 (says too little)\n", "\nuntitled.ts (no title found)\n", "\nlocked.mp4 (cannot read it)\n",
	} {
		if !strings.Contains(string(b), line) {
			t.Errorf("report lacks %q:\n%s", line, b)
		}
	}
}

func TestLookupNFOHasNoEmptyElements(t *testing.T) {
	dir := t.TempDir()
	videos := touch(t, dir, "a.mp4")
	a := &answers{found: map[string]Found{"a.mp4": {Status: FoundScene, Scene: titled("Some Title")}}}
	RunContext(t.Context(), videos, nil, Options{Apply: true, Lookup: a})
	b, err := os.ReadFile(filepath.Join(dir, "a.nfo"))
	if err != nil {
		t.Fatal(err)
	}
	want := "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<movie>\n  <title>Some Title</title>\n</movie>"
	if string(b) != want {
		t.Errorf("nfo = %s", b)
	}
}

func TestLookupForceAsksAndOverwrites(t *testing.T) {
	dir := t.TempDir()
	videos := touch(t, dir, "a.mp4")
	touch(t, dir, "a.nfo")
	a := &answers{found: map[string]Found{"a.mp4": {Status: FoundScene, Scene: titled("Some Title")}}}
	results := RunContext(t.Context(), videos, nil, Options{Apply: true, Force: true, Lookup: a})
	b, _ := os.ReadFile(filepath.Join(dir, "a.nfo"))
	if results[0].Skipped || !strings.Contains(string(b), "Some Title") {
		t.Errorf("result = %+v, nfo = %q", results[0], b)
	}
}

func TestLookupWriteFailureIsFailed(t *testing.T) {
	dir := t.TempDir()
	videos := touch(t, dir, "a.mp4")
	if err := os.Mkdir(filepath.Join(dir, "a.nfo"), 0o755); err != nil { // cannot be replaced by a file
		t.Fatal(err)
	}
	a := &answers{found: map[string]Found{"a.mp4": {Status: FoundScene, Scene: titled("Some Title"), Method: "exact"}}}
	results := RunContext(t.Context(), videos, nil, Options{Apply: true, Force: true, Lookup: a})
	if r := results[0]; !r.Failed || r.WriteError == nil || r.Skipped {
		t.Errorf("result = %+v", r)
	}
	if s := Summarize(results); s != (Stats{Total: 1, Failed: 1}) {
		t.Errorf("stats = %+v", s)
	}
}

func TestLookupStopsWhenCancelled(t *testing.T) {
	dir := t.TempDir()
	videos := touch(t, dir, "a.mp4", "b.mp4", "c.mp4")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	results := RunContext(ctx, videos, nil, Options{Apply: true, Lookup: lookupFunc(func(ctx context.Context, _ string) (Found, error) {
		if calls++; calls == 2 {
			cancel()
			return Found{}, ctx.Err()
		}
		return Found{Status: FoundScene, Scene: titled("Some Title")}, nil
	})})
	if len(results) != 1 || calls != 2 {
		t.Errorf("%d results after %d calls, want 1 and 2", len(results), calls)
	}
}

func TestLookupPoster(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("\xff\xd8\xffjpegdata"))
	}))
	defer srv.Close()
	dir := t.TempDir()
	videos := touch(t, dir, "a.mp4")
	sc := titled("Some Title")
	sc.Thumbnail = srv.URL + "/cover.jpg"
	a := &answers{found: map[string]Found{"a.mp4": {Status: FoundScene, Scene: sc}}}
	results := RunContext(t.Context(), videos, nil, Options{Apply: true, Poster: true, PosterAllowPrivate: true, Lookup: a})
	b, _ := os.ReadFile(filepath.Join(dir, "a.nfo"))
	if results[0].PosterPath != filepath.Join(dir, "a-poster.jpg") || !strings.Contains(string(b), ">a-poster.jpg<") {
		t.Errorf("result = %+v, nfo = %s", results[0], b)
	}
}

// A duration cannot change what a Lookup says, so ffprobe must not run.
func TestLookupDoesNotProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script")
	}
	bin, dir := t.TempDir(), t.TempDir()
	mark := filepath.Join(bin, "ran")
	if err := os.WriteFile(filepath.Join(bin, "ffprobe"), []byte("#!/bin/sh\n: > '"+mark+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	videos := touch(t, dir, "a.mp4")

	RunContext(t.Context(), videos, nil, Options{Lookup: &answers{}})
	if _, err := os.Stat(mark); err == nil {
		t.Error("ffprobe ran for a Lookup")
	}
	RunContext(t.Context(), videos, match.BuildIndex(nil), Options{})
	if _, err := os.Stat(mark); err != nil {
		t.Error("ffprobe did not run without a Lookup, so this test proves nothing")
	}
}

func TestLookupUnmatchedFileKeepsNoNFOName(t *testing.T) {
	dir := t.TempDir()
	videos := touch(t, dir, "Movie.avi", "Movie.mp4", "Movie.wmv")
	a := &answers{found: map[string]Found{
		"Movie.mp4": {Status: FoundScene, Scene: titled("The Scarlet Thread")},
		"Movie.wmv": {Status: FoundScene, Scene: titled("Another Thread")},
	}}
	res := RunContext(t.Context(), videos, nil, Options{Lookup: a, Apply: true})
	if len(res) != 3 || res[0].Skipped || res[1].Scene == nil || !res[2].Skipped {
		t.Fatalf("got %+v", res)
	}
	data, err := os.ReadFile(filepath.Join(dir, "Movie.nfo"))
	if err != nil || !strings.Contains(string(data), "The Scarlet Thread") {
		t.Errorf("nfo %q, %v", data, err)
	}
}

func TestExpiredPosterAdvice(t *testing.T) {
	scene := titled("The Scarlet Thread")
	scene.Thumbnail = "https://img.test/a.jpg?Expires=1000000000"
	videos := touch(t, t.TempDir(), "a.mp4")
	res := RunContext(t.Context(), videos, nil, Options{Apply: true, Poster: true,
		Lookup: &answers{found: map[string]Found{"a.mp4": {Status: FoundScene, Scene: scene}}}})
	if err := res[0].PosterError; err == nil || strings.Contains(err.Error(), "studio") {
		t.Errorf("got %v", err)
	}

	res = RunContext(t.Context(), videos, nil, Options{Apply: true, Force: true, Poster: true,
		Lookup: &answers{found: map[string]Found{"a.mp4": {Status: FoundScene, Scene: scene, ScrapedCover: true}}}})
	if err := res[0].PosterError; err == nil || !strings.Contains(err.Error(), "re-scrape the studio") {
		t.Errorf("a scraped cover: got %v", err)
	}
}

func TestLookupKeepName(t *testing.T) {
	videos := touch(t, t.TempDir(), "Movie.avi", "Movie.mp4")
	a := &answers{found: map[string]Found{"Movie.avi": {KeepName: true}, "Movie.mp4": {Status: FoundScene, Scene: titled("The Scarlet Thread")}}}
	if res := RunContext(t.Context(), videos, nil, Options{Lookup: a}); len(res) != 2 || res[0].Skipped || res[1].SkipReason != "same NFO name as Movie.avi" {
		t.Errorf("got %+v", res)
	}
}
