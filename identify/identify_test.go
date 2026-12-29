package identify

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/videoprobe"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
)

func scene(id, siteID, title string) models.Scene {
	return models.Scene{
		ID:     id,
		SiteID: siteID,
		Title:  title,
		URL:    "https://example.com/" + id,
		Studio: "Test Studio",
	}
}

func TestFindVideos(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"scene1.mp4", "scene2.mkv", "readme.txt", "thumb.jpg"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sub := filepath.Join(dir, "subdir")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "nested.avi"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	videos, err := FindVideos(dir)
	if err != nil {
		t.Fatalf("FindVideos: %v", err)
	}
	if len(videos) != 3 {
		t.Errorf("found %d videos, want 3: %v", len(videos), videos)
	}
}

func TestFindVideosExtensions(t *testing.T) {
	dir := t.TempDir()
	exts := []string{".mp4", ".mkv", ".avi", ".wmv", ".mov", ".flv", ".webm", ".m4v", ".mpg", ".mpeg", ".ts"}
	for _, ext := range exts {
		if err := os.WriteFile(filepath.Join(dir, "test"+ext), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "test.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	videos, err := FindVideos(dir)
	if err != nil {
		t.Fatalf("FindVideos: %v", err)
	}
	if len(videos) != len(exts) {
		t.Errorf("found %d videos, want %d", len(videos), len(exts))
	}
}

func TestRunDryRun(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Fostering the Bully.mp4"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	idx := match.BuildIndex([]models.Scene{
		scene("1", "manyvids", "Fostering the Bully"),
	})

	videos := []string{filepath.Join(dir, "Fostering the Bully.mp4")}
	results := Run(videos, idx, Options{Apply: false})

	if len(results) != 1 {
		t.Fatalf("got %d results, want 1", len(results))
	}
	r := results[0]
	if r.Scene == nil {
		t.Fatal("expected a matched scene")
	}
	if r.Scene.Title != "Fostering the Bully" {
		t.Errorf("title = %q, want %q", r.Scene.Title, "Fostering the Bully")
	}

	nfoPath := filepath.Join(dir, "Fostering the Bully.nfo")
	if _, err := os.Stat(nfoPath); err == nil {
		t.Error("NFO file should not exist in dry-run mode")
	}
}

func TestRunSharedNFONameSkipsSecondVideo(t *testing.T) {
	dir := t.TempDir()
	mp4 := filepath.Join(dir, "scene.mp4")
	mkv := filepath.Join(dir, "scene.mkv")
	idx := match.BuildIndex([]models.Scene{scene("1", "manyvids", "scene")})
	results := Run([]string{mp4, mkv}, idx, Options{Apply: true, Force: true})
	if len(results) != 2 || results[0].Skipped || !results[1].Skipped {
		t.Fatalf("unexpected results: %+v", results)
	}
	if !strings.Contains(results[1].SkipReason, "scene.mp4") {
		t.Errorf("reason = %q", results[1].SkipReason)
	}
}

func TestRunApply(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Fostering the Bully.mp4"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	idx := match.BuildIndex([]models.Scene{
		scene("1", "manyvids", "Fostering the Bully"),
	})

	videos := []string{filepath.Join(dir, "Fostering the Bully.mp4")}
	results := Run(videos, idx, Options{Apply: true})

	if len(results) != 1 || results[0].Scene == nil {
		t.Fatal("expected 1 matched result")
	}

	nfoPath := filepath.Join(dir, "Fostering the Bully.nfo")
	data, err := os.ReadFile(nfoPath)
	if err != nil {
		t.Fatalf("NFO file not written: %v", err)
	}
	s := string(data)
	if !strings.Contains(s, "<title>Fostering the Bully</title>") {
		t.Errorf("NFO missing title: %s", s)
	}
	if !strings.Contains(s, `<?xml version="1.0" encoding="UTF-8"?>`) {
		t.Errorf("NFO missing XML declaration")
	}
	if !strings.Contains(s, "<movie>") {
		t.Errorf("NFO missing <movie> root")
	}
}

func TestRunSkipsExistingNFO(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "scene.mp4"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scene.nfo"), []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}

	idx := match.BuildIndex([]models.Scene{
		scene("1", "site", "scene"),
	})

	results := Run([]string{filepath.Join(dir, "scene.mp4")}, idx, Options{Apply: true})
	if len(results) != 1 || !results[0].Skipped {
		t.Errorf("expected skipped result, got %+v", results)
	}
	if results[0].SkipReason != "nfo exists" {
		t.Errorf("skip reason = %q, want %q", results[0].SkipReason, "nfo exists")
	}

	data, _ := os.ReadFile(filepath.Join(dir, "scene.nfo"))
	if string(data) != "existing" {
		t.Error("existing NFO was overwritten without --force")
	}
}

func TestRunForceOverwritesNFO(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "scene.mp4"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scene.nfo"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	idx := match.BuildIndex([]models.Scene{
		scene("1", "site", "scene"),
	})

	results := Run([]string{filepath.Join(dir, "scene.mp4")}, idx, Options{Apply: true, Force: true})
	if len(results) != 1 || results[0].Skipped {
		t.Errorf("expected non-skipped result, got %+v", results)
	}

	data, _ := os.ReadFile(filepath.Join(dir, "scene.nfo"))
	if string(data) == "old" {
		t.Error("NFO was not overwritten with --force")
	}
}

func TestRunNoMatch(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "unknown.mp4"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	idx := match.BuildIndex([]models.Scene{
		scene("1", "site", "Completely Different Title"),
	})

	results := Run([]string{filepath.Join(dir, "unknown.mp4")}, idx, Options{Apply: true})
	if len(results) != 1 {
		t.Fatalf("got %d results, want 1", len(results))
	}
	if results[0].Confidence != match.MatchNone {
		t.Errorf("confidence = %v, want NONE", results[0].Confidence)
	}
}

func TestSummarize(t *testing.T) {
	results := []Result{
		{Confidence: match.MatchExact, Scene: &match.MergedScene{}},
		{Confidence: match.MatchSubstring, Scene: &match.MergedScene{}},
		{Confidence: match.MatchNone},
		{Confidence: match.MatchAmbiguous},
		{Skipped: true, SkipReason: "nfo exists"},
	}

	s := Summarize(results)
	if s.Total != 5 {
		t.Errorf("total = %d, want 5", s.Total)
	}
	if s.Matched != 2 {
		t.Errorf("matched = %d, want 2", s.Matched)
	}
	if s.Unmatched != 1 {
		t.Errorf("unmatched = %d, want 1", s.Unmatched)
	}
	if s.Ambiguous != 1 {
		t.Errorf("ambiguous = %d, want 1", s.Ambiguous)
	}
	if s.Skipped != 1 {
		t.Errorf("skipped = %d, want 1", s.Skipped)
	}
}

func TestWriteReport(t *testing.T) {
	dir := t.TempDir()
	results := []Result{
		{VideoPath: filepath.Join(dir, "good-scene.mp4"), Confidence: match.MatchExact, Scene: &match.MergedScene{}},
		{VideoPath: filepath.Join(dir, "no-match.mp4"), Confidence: match.MatchNone},
		{VideoPath: filepath.Join(dir, "has-nfo.mp4"), Skipped: true, SkipReason: "nfo exists"},
	}

	if err := WriteReport(dir, results); err != nil {
		t.Fatalf("WriteReport: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "fss-report.txt"))
	if err != nil {
		t.Fatalf("report not written: %v", err)
	}
	s := string(data)
	if !strings.Contains(s, "no-match.mp4") {
		t.Error("report missing unmatched file")
	}
	if !strings.Contains(s, "has-nfo.mp4") {
		t.Error("report missing skipped file")
	}
	if strings.Contains(s, "good-scene.mp4") {
		t.Error("report should not contain matched files")
	}
}

func TestWriteReportListsAmbiguousSeparately(t *testing.T) {
	dir := t.TempDir()
	results := []Result{
		{VideoPath: filepath.Join(dir, "two-candidates.mp4"), Confidence: match.MatchAmbiguous},
	}
	if err := WriteReport(dir, results); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "fss-report.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if s := string(data); !strings.Contains(s, "## Ambiguous (1)\ntwo-candidates.mp4") || strings.Contains(s, "Unmatched") {
		t.Errorf("report:\n%s", s)
	}
}

func TestWriteSharedIsWorldReadableAndLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "scene.nfo")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeShared(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "new" {
		t.Errorf("content = %q", b)
	}
	fi, _ := os.Stat(path)
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o644 {
		t.Errorf("mode = %v, want 0644", fi.Mode().Perm())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("left %d entries in the directory", len(entries))
	}
}

func TestProbeDurationGivesUpWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := videoprobe.Duration(ctx, "/nonexistent.mp4"); got != 0 {
		t.Errorf("Duration = %v, want 0", got)
	}
}

func TestWriteReportSkipsWhenAllMatched(t *testing.T) {
	dir := t.TempDir()
	results := []Result{
		{VideoPath: filepath.Join(dir, "matched.mp4"), Confidence: match.MatchExact, Scene: &match.MergedScene{}},
	}

	if err := WriteReport(dir, results); err != nil {
		t.Fatalf("WriteReport: %v", err)
	}

	if _, err := os.Stat(filepath.Join(dir, "fss-report.txt")); err == nil {
		t.Error("report should not be written when all files matched")
	}
}

// --poster is what makes the NFO thumbnail trustworthy: the file is downloaded
// and the NFO points at it, so the reference is present by construction.
func TestRunPosterDownloadsAndReferencesLocalFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("\xff\xd8\xffjpegdata"))
	}))
	defer srv.Close()

	dir := t.TempDir()
	video := filepath.Join(dir, "Fostering the Bully.mp4")
	if err := os.WriteFile(video, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}

	idx := match.BuildIndex([]models.Scene{{
		ID: "1", SiteID: "test", Title: "Fostering the Bully",
		URL: "https://example.com/1", Thumbnail: srv.URL + "/cover.jpg",
	}})

	results := RunContext(context.Background(), []string{video}, idx, Options{
		Apply: true, Poster: true, PosterAllowPrivate: true,
	})
	if len(results) != 1 {
		t.Fatalf("got %d results", len(results))
	}
	if results[0].PosterError != nil {
		t.Fatalf("PosterError = %v", results[0].PosterError)
	}

	posterPath := filepath.Join(dir, "Fostering the Bully-poster.jpg")
	data, err := os.ReadFile(posterPath)
	if err != nil {
		t.Fatalf("poster not written: %v", err)
	}
	if string(data) != "\xff\xd8\xffjpegdata" {
		t.Errorf("poster content = %q", data)
	}

	nfoData, err := os.ReadFile(filepath.Join(dir, "Fostering the Bully.nfo"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(nfoData), "Fostering the Bully-poster.jpg") {
		t.Errorf("NFO does not reference the local poster:\n%s", nfoData)
	}
	if strings.Contains(string(nfoData), srv.URL) {
		t.Errorf("NFO still contains the remote URL:\n%s", nfoData)
	}
}

// A dead thumbnail must not fail the identification, and must not leave a
// <thumb> pointing at something that isn't there.
func TestRunPosterFailureStillWritesNFO(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusGone)
	}))
	defer srv.Close()

	dir := t.TempDir()
	video := filepath.Join(dir, "Scene One.mp4")
	if err := os.WriteFile(video, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}

	idx := match.BuildIndex([]models.Scene{{
		ID: "1", SiteID: "test", Title: "Scene One",
		URL: "https://example.com/1", Thumbnail: srv.URL + "/gone.jpg",
	}})

	results := RunContext(context.Background(), []string{video}, idx, Options{
		Apply: true, Poster: true, PosterAllowPrivate: true,
	})
	if results[0].PosterError == nil {
		t.Error("expected a PosterError for a 410 thumbnail")
	}
	if results[0].Skipped {
		t.Error("a missing poster must not skip the scene")
	}

	nfoData, err := os.ReadFile(filepath.Join(dir, "Scene One.nfo"))
	if err != nil {
		t.Fatalf("NFO not written: %v", err)
	}
	if !strings.Contains(string(nfoData), "<title>Scene One</title>") {
		t.Errorf("NFO missing metadata:\n%s", nfoData)
	}
	if strings.Contains(string(nfoData), srv.URL+"/gone.jpg") {
		t.Errorf("NFO references a thumbnail that failed to download:\n%s", nfoData)
	}
}

// Without --poster nothing is fetched and no poster file appears.
func TestRunWithoutPosterDownloadsNothing(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write([]byte("x"))
	}))
	defer srv.Close()

	dir := t.TempDir()
	video := filepath.Join(dir, "Scene One.mp4")
	if err := os.WriteFile(video, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	idx := match.BuildIndex([]models.Scene{{
		ID: "1", SiteID: "test", Title: "Scene One",
		URL: "https://example.com/1", Thumbnail: srv.URL + "/cover.jpg",
	}})

	RunContext(context.Background(), []string{video}, idx, Options{Apply: true})

	if hits != 0 {
		t.Errorf("made %d requests without --poster, want 0", hits)
	}
	if entries, _ := filepath.Glob(filepath.Join(dir, "*-poster.*")); len(entries) != 0 {
		t.Errorf("poster files written without --poster: %v", entries)
	}
}

// Content types that are not images are refused rather than saved under a
// misleading extension.
func TestRunPosterRejectsNonImage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>login</html>"))
	}))
	defer srv.Close()

	dir := t.TempDir()
	video := filepath.Join(dir, "Scene One.mp4")
	if err := os.WriteFile(video, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	idx := match.BuildIndex([]models.Scene{{
		ID: "1", SiteID: "test", Title: "Scene One",
		URL: "https://example.com/1", Thumbnail: srv.URL + "/cover.jpg",
	}})

	results := RunContext(context.Background(), []string{video}, idx, Options{
		Apply: true, Poster: true, PosterAllowPrivate: true,
	})
	if results[0].PosterError == nil {
		t.Error("expected an HTML response to be refused as a poster")
	}
	if entries, _ := filepath.Glob(filepath.Join(dir, "*-poster.*")); len(entries) != 0 {
		t.Errorf("wrote a poster from a non-image response: %v", entries)
	}
}

func posterRun(t *testing.T, force bool) (dir string, fetched *int) {
	t.Helper()
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n++
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("\xff\xd8\xffnew"))
	}))
	t.Cleanup(srv.Close)
	dir = t.TempDir()
	video := filepath.Join(dir, "Fostering the Bully.mp4")
	for name, data := range map[string]string{video: "video", filepath.Join(dir, "Fostering the Bully-poster.png"): "mine"} {
		if err := os.WriteFile(name, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	idx := match.BuildIndex([]models.Scene{{
		ID: "1", SiteID: "test", Title: "Fostering the Bully",
		URL: "https://example.com/1", Thumbnail: srv.URL + "/cover.jpg",
	}})
	r := RunContext(context.Background(), []string{video}, idx, Options{
		Apply: true, Force: force, Poster: true, PosterAllowPrivate: true,
	})
	if r[0].PosterError != nil {
		t.Fatal(r[0].PosterError)
	}
	return dir, &n
}

func TestRunPosterKeepsAnExistingPoster(t *testing.T) {
	dir, fetched := posterRun(t, false)
	if *fetched != 0 {
		t.Errorf("fetched the poster %d times", *fetched)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "Fostering the Bully-poster.png")); string(b) != "mine" {
		t.Errorf("existing poster changed: %q", b)
	}
	nfoData, _ := os.ReadFile(filepath.Join(dir, "Fostering the Bully.nfo"))
	if !strings.Contains(string(nfoData), "Fostering the Bully-poster.png") {
		t.Errorf("NFO does not reference the existing poster:\n%s", nfoData)
	}
}

func TestRunPosterForceReplacesAnExistingPoster(t *testing.T) {
	dir, _ := posterRun(t, true)
	if _, err := os.Stat(filepath.Join(dir, "Fostering the Bully-poster.png")); !os.IsNotExist(err) {
		t.Errorf("old poster left behind: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "Fostering the Bully-poster.jpg")); string(b) != "\xff\xd8\xffnew" {
		t.Errorf("new poster = %q", b)
	}
}

func TestFindVideosSkipsUnreadableDirectory(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs POSIX permissions as a non-root user")
	}
	dir := t.TempDir()
	locked := filepath.Join(dir, "lost+found")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.mp4"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	videos, err := FindVideos(dir)
	if err != nil || len(videos) != 1 {
		t.Fatalf("FindVideos = %v, %v", videos, err)
	}
}

func TestFindVideosSymlinkedRoot(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "real")
	if err := os.MkdirAll(filepath.Join(target, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"a.mp4", filepath.Join("sub", "b.mkv")} {
		if err := os.WriteFile(filepath.Join(target, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	// A symlinked directory inside the tree stays unfollowed.
	if err := os.Symlink(target, filepath.Join(target, "loop")); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}

	videos, err := FindVideos(link)
	if err != nil {
		t.Fatalf("FindVideos: %v", err)
	}
	want := []string{filepath.Join(link, "a.mp4"), filepath.Join(link, "sub", "b.mkv")}
	if len(videos) != len(want) {
		t.Fatalf("videos = %v, want %v", videos, want)
	}
	for i := range want {
		if videos[i] != want[i] {
			t.Errorf("videos[%d] = %q, want %q", i, videos[i], want[i])
		}
	}
}
