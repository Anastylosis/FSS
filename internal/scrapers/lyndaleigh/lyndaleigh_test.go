package lyndaleigh

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const emptyMonth = `{"site":{"url":"https:\/\/lyndaleigh.com","name":"Lynda Leigh"},"date":"May 2016","items":[]}`

var testNow = time.Date(2026, time.December, 12, 9, 0, 0, 0, time.UTC)

// feedServer serves testdata/<year>-<month>.json for the K2 monthly feed and
// an empty month for every other month; override replaces a month's body.
type feedServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []string
}

func newFeedServer(t *testing.T, override map[string]string) *feedServer {
	t.Helper()
	fs := &feedServer{}
	fs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/tour/index.php" || q.Get("option") != "com_k2" || q.Get("format") != "json" || q.Get("task") != "date" {
			http.NotFound(w, r)
			return
		}
		var y, m int
		_, _ = fmt.Sscan(q.Get("year"), &y)
		_, _ = fmt.Sscan(q.Get("month"), &m)
		key := fmt.Sprintf("%d-%02d", y, m)
		fs.mu.Lock()
		fs.requests = append(fs.requests, key)
		fs.mu.Unlock()
		if body, ok := override[key]; ok {
			_, _ = w.Write([]byte(body))
			return
		}
		b, err := os.ReadFile("testdata/" + key + ".json")
		if err != nil {
			_, _ = w.Write([]byte(emptyMonth))
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(fs.Close)
	return fs
}

func (fs *feedServer) scraper() *Scraper {
	return &Scraper{client: fs.Client(), base: fs.URL, now: func() time.Time { return testNow }}
}

func (fs *feedServer) months() []string {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return append([]string(nil), fs.requests...)
}

func collect(t *testing.T, s *Scraper, opts scraper.ListOpts) ([]models.Scene, []error) {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), "https://lyndaleigh.com/", opts)
	if err != nil {
		t.Fatal(err)
	}
	var scenes []models.Scene
	var errs []error
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r.Scene)
		case scraper.KindError:
			errs = append(errs, r.Err)
		}
	}
	return scenes, errs
}

func TestListScenesWalksEveryMonth(t *testing.T) {
	fs := newFeedServer(t, nil)
	scenes, errs := collect(t, fs.scraper(), scraper.ListOpts{})
	for _, err := range errs {
		t.Errorf("unexpected error: %v", err)
	}

	months := fs.months()
	if len(months) != 146 || months[0] != "2026-12" || months[len(months)-1] != "2014-11" {
		t.Errorf("walked %d months, %v .. %v; want 146, 2026-12 .. 2014-11", len(months), months[0], months[len(months)-1])
	}

	// Photo updates (1980, and 1804 filed under the video category) are left out.
	var ids []string
	for _, sc := range scenes {
		ids = append(ids, sc.ID)
	}
	if got, want := strings.Join(ids, ","), "1981,1979,1794,1766,1565,1029,919,6,2"; got != want {
		t.Fatalf("scene IDs = %s, want %s", got, want)
	}

	sc := scenes[0]
	if sc.SiteID != siteID || sc.StudioURL != "https://lyndaleigh.com/" || sc.Studio != "Lynda Leigh" {
		t.Errorf("identity = %q %q %q", sc.SiteID, sc.StudioURL, sc.Studio)
	}
	if sc.URL != fs.URL+"/tour/latest-updates/item/1981-1965.html" {
		t.Errorf("URL = %q", sc.URL)
	}
	if len(sc.Performers) != 1 || sc.Performers[0] != "Lynda Leigh" {
		t.Errorf("performers = %v", sc.Performers)
	}
	if sc.ScrapedAt.IsZero() {
		t.Error("ScrapedAt unset")
	}
}

func TestSceneFieldsAcrossTemplates(t *testing.T) {
	fs := newFeedServer(t, nil)
	scenes, _ := collect(t, fs.scraper(), scraper.ListOpts{})
	byID := map[string]models.Scene{}
	for _, sc := range scenes {
		byID[sc.ID] = sc
	}
	cases := []struct {
		id, title, date string
		duration        int
		tags            string
		thumb, desc     string
	}{
		// Current template: badges, description in the INFO modal.
		{"1981", "Lynda Leigh’s Naughty Secret Affair", "2026-12-11", 593, "Cheater,Creampie,Blowjob", "/tour/updates/1965-poster.jpg", "Lynda Leigh is thrilled about their secret affair"},
		{"1979", "Therapist Turns Your Sessions Into Hot Sex", "2026-12-07", 625, "Dildo,Fantasy Fuck,Therapist", "/tour/images/updates/1963-poster.jpg", "In this steamy roleplay"},
		// <strong> closed by </h5>, its </strong> inside a comment.
		{"1794", "Taboo Strap-on Punishment", "2025-10-06", 367, "", "/tour/updates/1778-poster.jpg", "Your step mum is very disappointed"},
		// Title an <h3> inside <strong>; duration wrapped in its own tags.
		{"1766", "Cuckold", "2025-08-01", 906, "", "/tour/updates/1750-poster.jpg", "Lynda knows that your biggest fantasy"},
		// ADDED "26-ARP-24": unreadable month, so K2's created date.
		{"1565", "Let Me Show You How To Wank Properly", "2024-04-25", 492, "", "/tour/updates/1551-poster.jpg", "Your step mum is on the bed"},
		// ADDED "01-JAN-20" a year off created 2020-12-31: the year is a typo.
		{"1029", "Horny New Year!", "2020-12-31", 574, "", "/tour/updates/1018-poster.jpg", "Lynda is dressed in a Leopard print outfit"},
		// Video blog: <h2> title, description in the caption.
		{"919", "Personal Blog", "2020-04-17", 279, "", "/tour/images/blogs/40-lynda-blog.jpg", "Lynda has recorded a personal Video Blog for her members."},
		// 2015 template: DD-MM-YY, description in the caption; ADDED is
		// weeks after created, which is within the window.
		{"6", "Outdoor Domination", "2015-01-27", 315, "", "/tour/updates/0006-poster.jpg", "Making your mistress angry is not good"},
	}
	for _, c := range cases {
		sc, ok := byID[c.id]
		if !ok {
			t.Errorf("%s: not emitted", c.id)
			continue
		}
		if sc.Title != c.title {
			t.Errorf("%s: title = %q, want %q", c.id, sc.Title, c.title)
		}
		if got := sc.Date.Format("2006-01-02"); got != c.date {
			t.Errorf("%s: date = %s, want %s", c.id, got, c.date)
		}
		if sc.Duration != c.duration {
			t.Errorf("%s: duration = %d, want %d", c.id, sc.Duration, c.duration)
		}
		if got := strings.Join(sc.Tags, ","); got != c.tags {
			t.Errorf("%s: tags = %q, want %q", c.id, got, c.tags)
		}
		if sc.Thumbnail != fs.URL+c.thumb {
			t.Errorf("%s: thumbnail = %q, want %q", c.id, sc.Thumbnail, fs.URL+c.thumb)
		}
		if !strings.HasPrefix(sc.Description, c.desc) {
			t.Errorf("%s: description = %.80q, want prefix %q", c.id, sc.Description, c.desc)
		}
		for _, junk := range []string{"<", "Members Only", "JOIN NOW", "Video Description"} {
			if strings.Contains(sc.Description, junk) {
				t.Errorf("%s: description holds %q: %.200q", c.id, junk, sc.Description)
			}
		}
	}
}

// A stored scene ends the walk one month later: an incremental run costs two
// requests when nothing is new.
func TestKnownScenesStopTheWalk(t *testing.T) {
	fs := newFeedServer(t, nil)
	s := fs.scraper()
	testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		return s.ListScenes(context.Background(), "https://lyndaleigh.com/", o)
	}, scraper.ListOpts{})

	months := fs.months()
	// Run 1 walks all 146 months; runs 2 and 3 find December stored and read
	// November too.
	if len(months) != 150 {
		t.Errorf("made %d requests, want 150", len(months))
	}
}

// Items are filed under their created month and may go live days later, so
// a scene published after December's stored ones can sit in November.
func TestLatePublishedSceneInThePreviousMonth(t *testing.T) {
	nov, err := os.ReadFile("testdata/2025-10.json")
	if err != nil {
		t.Fatal(err)
	}
	fs := newFeedServer(t, map[string]string{"2026-11": string(nov)})
	known := map[scraper.SceneKey]bool{{SiteID: siteID, ID: "1981"}: true, {SiteID: siteID, ID: "1979"}: true}
	ch, err := fs.scraper().ListScenes(context.Background(), "https://lyndaleigh.com/", scraper.ListOpts{KnownScenes: known})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	stopped := false
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			ids = append(ids, r.Scene.ID)
		case scraper.KindStoppedEarly:
			stopped = true
		case scraper.KindError:
			t.Errorf("unexpected error: %v", r.Err)
		}
	}
	if got := strings.Join(ids, ","); got != "1794" || !stopped {
		t.Errorf("scenes = %q, stopped early = %v; want 1794, true", got, stopped)
	}
	if got := strings.Join(fs.months(), ","); got != "2026-12,2026-11" {
		t.Errorf("months = %s, want 2026-12,2026-11", got)
	}
}

func TestFeedProblemsAreErrors(t *testing.T) {
	var full strings.Builder
	full.WriteString(`{"items":[`)
	for i := range feedCap {
		if i > 0 {
			full.WriteString(",")
		}
		fmt.Fprintf(&full, `{"id":"%d","link":"/x","introtext":"","created":"2026-12-01 00:00:00"}`, i)
	}
	full.WriteString(`]}`)

	for name, body := range map[string]string{
		"html error page": "<!DOCTYPE html><html><body>Error</body></html>",
		"no items list":   `{"site":{"name":"Lynda Leigh"}}`,
		"capped month":    full.String(),
	} {
		t.Run(name, func(t *testing.T) {
			fs := newFeedServer(t, map[string]string{"2020-04": body})
			scenes, errs := collect(t, fs.scraper(), scraper.ListOpts{})
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), "parse") {
				t.Fatalf("errors = %v, want one parse error", errs)
			}
			if months := fs.months(); months[len(months)-1] != "2020-04" {
				t.Errorf("walk went past the broken month to %s", months[len(months)-1])
			}
			if len(scenes) != 6 {
				t.Errorf("got %d scenes before the broken month, want 6", len(scenes))
			}
		})
	}
}

func TestEmptyFeedIsAnError(t *testing.T) {
	override := map[string]string{}
	for _, m := range []string{"2026-12", "2025-10", "2025-07", "2024-04", "2020-12", "2020-04", "2014-11"} {
		override[m] = emptyMonth
	}
	fs := newFeedServer(t, override)
	scenes, errs := collect(t, fs.scraper(), scraper.ListOpts{})
	if len(scenes) != 0 || len(errs) != 1 || !strings.Contains(errs[0].Error(), "no video entries") {
		t.Errorf("scenes=%d errs=%v, want 0 and one 'no video entries' error", len(scenes), errs)
	}
}

func TestUntitledVideoIsReported(t *testing.T) {
	body := `{"items":[{"id":"7","link":"/tour/latest-updates/item/7-0007.html","created":"2020-04-01 00:00:00",
		"introtext":"<p><span>DURATION:</span> 5m 01sec<br/><span>ADDED:</span> 01-APR-20</p>"}]}`
	fs := newFeedServer(t, map[string]string{"2020-04": body})
	scenes, errs := collect(t, fs.scraper(), scraper.ListOpts{})
	if len(scenes) != 8 {
		t.Errorf("got %d scenes, want 8", len(scenes))
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "7-0007.html") {
		t.Errorf("errors = %v, want one naming the untitled entry", errs)
	}
}

func TestSceneDate(t *testing.T) {
	d := func(s string) time.Time { t, _ := time.Parse("2006-01-02", s); return t }
	cases := []struct {
		added   time.Time
		created string
		want    string
	}{
		{d("2026-12-11"), "2026-12-10 23:37:09", "2026-12-11"},
		{d("2016-05-02"), "2018-05-02 10:00:00", "2018-05-02"},
		{time.Time{}, "2024-04-25 09:00:00", "2024-04-25"},
		{d("2015-01-27"), "", "2015-01-27"},
		{time.Time{}, "", "0001-01-01"},
	}
	for _, c := range cases {
		if got := sceneDate(c.added, c.created).Format("2006-01-02"); got != c.want {
			t.Errorf("sceneDate(%v, %q) = %s, want %s", c.added, c.created, got, c.want)
		}
	}
}

func TestParseAdded(t *testing.T) {
	for in, want := range map[[3]string]string{
		{"11", "DEC", "26"}: "2026-12-11",
		{"8", "JULY", "19"}: "2019-07-08",
		{"27", "01", "15"}:  "2015-01-27",
		{"26", "ARP", "24"}: "0001-01-01",
		{"31", "FEB", "20"}: "0001-01-01",
		{"10", "13", "20"}:  "0001-01-01",
		{"0", "MAY", "20"}:  "0001-01-01",
	} {
		if got := parseAdded(in[0], in[1], in[2]).Format("2006-01-02"); got != want {
			t.Errorf("parseAdded%v = %s, want %s", in, got, want)
		}
	}
}

func TestMatchesURL(t *testing.T) {
	s := New()
	for _, u := range []string{"https://lyndaleigh.com", "https://lyndaleigh.com/", "https://www.lyndaleigh.com/tour/index.php", "http://lyndaleigh.com/tour/latest-updates.html"} {
		if !s.MatchesURL(u) {
			t.Errorf("should match %s", u)
		}
	}
	for _, u := range []string{"https://notlyndaleigh.com/", "https://example.com/lyndaleigh.com", "https://lyndaleigh.com.evil.example/"} {
		if s.MatchesURL(u) {
			t.Errorf("should not match %s", u)
		}
	}
}

func TestCancellable(t *testing.T) {
	fs := newFeedServer(t, nil)
	testutil.AssertCancellable(t, fs.scraper(), "https://lyndaleigh.com/", scraper.ListOpts{})
}
