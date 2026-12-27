package yourvids

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/creatoractivity"
	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
)

var _ creatoractivity.Lister = (*Scraper)(nil)

// recentSince is the RecentSince the tests read with.
var recentSince = utc("2026-11-15T00:00:00Z")

func readActivity(t *testing.T, s *Scraper) (creatoractivity.Activity, int, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return s.ListCreatorActivity(ctx, creatoractivity.Opts{RecentSince: recentSince})
}

func utc(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t.UTC()
}

// testdata/activity is the live index (2026-12-08) trimmed to six files, three
// of them video sitemaps trimmed to eight entries. amr's one video is a bare
// entry (no uploader), so amr is absent: unknown, not idle. Replay fails any
// request not recorded, so the creator and boutique files are not read.
func TestCreatorActivityFromLiveSitemaps(t *testing.T) {
	rt := httpx.ReplayFixtures(t, "testdata/activity")
	act, requests, err := readActivity(t, New())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]time.Time{
		"https://yourvids.com/creators/aerie":             utc("2026-01-31T22:17:50Z"),
		"https://yourvids.com/creators/rheasweet":         utc("2026-12-06T19:58:44Z"),
		"https://yourvids.com/creators/zuri-love":         utc("2026-12-07T14:00:02Z"),
		"https://yourvids.com/creators/mrs-betty-darling": utc("2026-12-08T02:05:56Z"),
	}
	if len(act.Newest) != len(want) {
		t.Errorf("newest = %v", act.Newest)
	}
	for c, at := range want {
		if got, ok := act.Newest[c]; !ok || !got.Equal(at) || got.Location() != time.UTC {
			t.Errorf("%s: newest %v, want %v", c, got, at)
		}
	}
	if requests != 4 || act.Entries != 8 || act.Unattributed != 1 || len(act.Undated) != 0 {
		t.Errorf("requests %d, entries %d, unattributed %d, undated %v", requests, act.Entries, act.Unattributed, act.Undated)
	}
	// The bare entry has no publication date: its <lastmod> (2026-11-08) dates it.
	act, _, err = New().ListCreatorActivity(context.Background(), creatoractivity.Opts{RecentSince: utc("2026-11-01T00:00:00Z")})
	if err != nil || act.Recent != 5 || act.RecentUnattributed != 1 {
		t.Errorf("recent %d, recent unattributed %d: %v", act.Recent, act.RecentUnattributed, err)
	}
	rt.AssertAllUsed()
}

func activitySite(t *testing.T, files map[string]string) *Scraper {
	t.Helper()
	index := `<sitemapindex>`
	for _, name := range []string{"/sitemap-creators.xml", "/sitemap-videos.xml", "/sitemap-videos-1.xml"} {
		index += `<sitemap><loc>{base}` + name + `</loc></sitemap>`
	}
	index += `</sitemapindex>`
	bodies := map[string]string{"/sitemap.xml": index}
	for k, v := range files {
		bodies[k] = v
	}
	srv, _ := creatorSite(t, bodies)
	s := New()
	s.apiBase = srv.URL
	return s
}

func videoEntry(loc, creator, date string) string {
	e := `<url><loc>{base}/vids/` + loc + `</loc><lastmod>2026-12-08T00:00:00+00:00</lastmod>`
	if creator != "" || date != "" {
		e += `<video:video>`
		if date != "" {
			e += `<video:publication_date>` + date + `</video:publication_date>`
		}
		if creator != "" {
			e += `<video:uploader info="` + creator + `">Name</video:uploader>`
		}
		e += `</video:video>`
	}
	return e + `</url>`
}

func videoFile(entries ...string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:video="http://www.google.com/schemas/sitemap-video/1.1">` +
		strings.Join(entries, "\n") + `</urlset>`
}

// A creator with any unreadable or missing date is left out of Newest, whatever
// its other entries say: never skip on bad data. Offsets are read as such.
func TestCreatorActivityDates(t *testing.T) {
	s := activitySite(t, map[string]string{
		"/sitemap-videos.xml": videoFile(
			videoEntry("a1", "{base}/creators/alpha", "2026-12-01T10:00:00+02:00"),
			videoEntry("a2", "{base}/creators/alpha", "2026-11-01T10:00:00Z"),
			videoEntry("b1", "{base}/creators/beta", "2026-12-01T10:00:00Z"),
			videoEntry("b2", "{base}/creators/beta", "yesterday"),
			videoEntry("c1", "{base}/creators/gamma", ""),
			videoEntry("d1", "https://elsewhere.test/creators/delta", "2026-12-01T10:00:00Z"),
			videoEntry("e1", "", "2026-12-01T10:00:00Z"),
			videoEntry("bare", "", ""),
		),
		"/sitemap-videos-1.xml": videoFile(videoEntry("g2", "{base}/creators/gamma", "2026-12-02T10:00:00Z")),
	})
	act, requests, err := readActivity(t, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(act.Newest) != 1 || !act.Newest["https://yourvids.com/creators/alpha"].Equal(utc("2026-12-01T08:00:00Z")) {
		t.Errorf("newest = %v", act.Newest)
	}
	if want := []string{"https://yourvids.com/creators/beta", "https://yourvids.com/creators/gamma"}; !slices.Equal(act.Undated, want) {
		t.Errorf("undated = %v, want %v", act.Undated, want)
	}
	if act.Entries != 9 || act.Unattributed != 3 || requests != 3 {
		t.Errorf("entries %d, unattributed %d, requests %d", act.Entries, act.Unattributed, requests)
	}
	// Dated after recentSince: a1, b1, d1, e1, g2 by publication date, and
	// b2, c1 and bare by <lastmod>, having none readable; d1 (another host), e1
	// and bare name no creator.
	if act.Recent != 8 || act.RecentUnattributed != 3 {
		t.Errorf("recent %d, recent unattributed %d", act.Recent, act.RecentUnattributed)
	}
}

// Anything short of every video file read in full is an error, never a
// shorter list of creators.
func TestCreatorActivityIncomplete(t *testing.T) {
	good := videoFile(videoEntry("a1", "{base}/creators/alpha", "2026-12-01T10:00:00Z"))
	full := videoFile(
		videoEntry("a1", "{base}/creators/alpha", "2026-12-01T10:00:00Z"),
		videoEntry("b1", "{base}/creators/beta", "2026-12-01T10:00:00Z"),
	)
	for name, files := range map[string]map[string]string{
		"a file missing":   {"/sitemap-videos.xml": good},
		"an empty file":    {"/sitemap-videos.xml": good, "/sitemap-videos-1.xml": videoFile()},
		"a file cut off":   {"/sitemap-videos.xml": good, "/sitemap-videos-1.xml": full[:len(full)-40]},
		"an HTML page":     {"/sitemap-videos.xml": good, "/sitemap-videos-1.xml": "<!DOCTYPE html><html><body>busy</body></html>"},
		"no creator":       {"/sitemap-videos.xml": videoFile(videoEntry("x", "", "")), "/sitemap-videos-1.xml": videoFile(videoEntry("y", "", ""))},
		"index unreadable": {"/sitemap.xml": "<html>"},
	} {
		t.Run(name, func(t *testing.T) {
			s := activitySite(t, files)
			act, requests, err := readActivity(t, s)
			if err == nil {
				t.Errorf("no error; got %+v", act)
			}
			// Only the request count is valid with an error.
			if requests < 1 || act.Entries != 0 || act.Newest != nil {
				t.Errorf("with the error: requests %d, activity %+v", requests, act)
			}
		})
	}
	t.Run("no video file", func(t *testing.T) {
		srv, _ := creatorSite(t, map[string]string{"/sitemap.xml": twoFileIndex[:strings.Index(twoFileIndex, "  <sitemap><loc>{base}/sitemap-videos.xml")] + "</sitemapindex>",
			"/sitemap-creators.xml": `<urlset><url><loc>{base}/creators/cattie</loc></url></urlset>`})
		s := New()
		s.apiBase = srv.URL
		if _, _, err := readActivity(t, s); err == nil || !strings.Contains(err.Error(), "no sitemap-videos file") {
			t.Errorf("err = %v", err)
		}
	})
}

func TestCreatorActivityStopsOnCancel(t *testing.T) {
	httpx.ReplayFixtures(t, "testdata/activity")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := New().ListCreatorActivity(ctx, creatoractivity.Opts{}); err != context.Canceled { //nolint:errorlint // returned as is
		t.Errorf("err = %v", err)
	}
}

func TestCreatorActivityTakesOneSlotPerRequest(t *testing.T) {
	var hits testutil.RequestCounter
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Hit()
		if r.URL.Path == "/sitemap.xml" {
			_, _ = w.Write([]byte(`<sitemapindex><sitemap><loc>` + ts.URL + `/sitemap-videos.xml</loc></sitemap><sitemap><loc>` + ts.URL + `/sitemap-videos-1.xml</loc></sitemap></sitemapindex>`))
			return
		}
		_, _ = w.Write([]byte(strings.ReplaceAll(videoFile(videoEntry("a", "{base}/creators/alpha", "2026-12-01T10:00:00Z")), "{base}", ts.URL)))
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client(), apiBase: ts.URL}
	testutil.AssertOneSlotPerRequest(t, 150*time.Millisecond, &hits, func(ctx context.Context) {
		if _, requests, err := s.ListCreatorActivity(ctx, creatoractivity.Opts{Delay: 150 * time.Millisecond}); err != nil || requests != 3 {
			t.Errorf("requests %d: %v", requests, err)
		}
	})
}
