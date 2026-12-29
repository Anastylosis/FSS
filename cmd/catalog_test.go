package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/scaletest"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/internal/works"
	"github.com/Anastylosis/FSS/models"
)

var catServers = []string{"stash", "cove"}

func (f *catFixture) gaps(t *testing.T, o catalogGapsOpts) *catalogGapsResult {
	t.Helper()
	res, err := catalogGapsCore(context.Background(), f.cfg, o)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func byCreator(server string) catalogGapsOpts {
	return catalogGapsOpts{catalogOpts: catalogOpts{server: server, src: sourceOpts{creators: []string{"Jane Roe"}}}}
}

// brief is "bucket title [videos] (candidates) reason" of every entry.
func brief(res *catalogGapsResult) []string {
	ids := func(list []catalogVideo) string {
		var out []string
		for _, v := range list {
			out = append(out, v.ID)
		}
		return strings.Join(out, " ")
	}
	out := []string{}
	for _, e := range res.Entries {
		out = append(out, strings.TrimSpace(fmt.Sprintf("%s %s [%s] (%s) %s", e.Bucket, e.Title, ids(e.Videos), ids(e.Candidates), e.Reason)))
	}
	return out
}

func wantLines(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got %s\nwant %s", what, strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}

func TestCatalogGaps(t *testing.T) {
	f := newCatFixture(t)
	for _, server := range catServers {
		res := f.gaps(t, byCreator(server))
		wantLines(t, server, brief(res), []string{
			"missing Winter Walk Part 1 [] ()",
			"missing Half Gone Story [] ()",
			"gone Lost Forever [] ()",
			"uncertain ******* Night [] (4) hidden_title",
			"uncertain Two Lengths [] (3) duration_differs",
			"local_only Holiday at Home [4] ()",
			"owned Renamed by the Store [2] ()",
			"owned Winter Walk Part 2 [5] ()",
			"owned You're My Garden HD [1] ()",
		})
		if n := res.Counts.LocalOnly; n == nil || *n != 1 {
			t.Errorf("%s: local_only %v", server, n)
		}
		res.Counts.LocalOnly = nil
		want := catalogCounts{Works: 8, Owned: 3, OwnedNotLinked: 2, Missing: 2, Gone: 1, Uncertain: 2, VideosRead: 5, UncertainVideos: 1, NotVideo: 1}
		if res.Counts != want {
			t.Errorf("%s: counts %+v, want %+v", server, res.Counts, want)
		}
		if len(res.Stores) != 3 || res.Stores[1].URL != catNever || res.Stores[1].Status != storeNeverScraped || res.Stores[2].Gone != 2 {
			t.Errorf("%s: stores %+v", server, res.Stores)
		}
		if !strings.Contains(strings.Join(res.Notices, "\n"), catNever+" was never scraped") ||
			!strings.Contains(strings.Join(res.Notices, "\n"), `only the 5`) {
			t.Errorf("%s: notices %q", server, res.Notices)
		}
	}
}

// Both servers give one answer, down to the ids.
func TestCatalogServersAgree(t *testing.T) {
	f := newCatFixture(t)
	same := func(name string, stash, cove any) {
		t.Helper()
		text := func(v any, base, video string) string {
			b, _ := json.Marshal(v)
			return strings.NewReplacer(base, "", video, "/video/", `"library":"stash"`, "", `"library":"cove"`, "", "scenes", "videos").Replace(string(b))
		}
		if a, b := text(stash, f.stash.URL, "/scenes/"), text(cove, f.cove.srv.URL, "/video/"); a != b {
			t.Errorf("%s:\nstash %s\n cove %s", name, a, b)
		}
	}
	for _, whole := range []bool{false, true} {
		var gaps []*catalogGapsResult
		var dates []*catalogDatesResult
		for _, server := range catServers {
			o := byCreator(server)
			o.whole = whole
			gaps = append(gaps, f.gaps(t, o))
			d, err := catalogDatesCore(context.Background(), f.cfg, catalogDatesOpts{catalogOpts: o.catalogOpts, oneDay: true})
			if err != nil {
				t.Fatal(err)
			}
			dates = append(dates, d)
		}
		same("gaps", gaps[0], gaps[1])
		same("dates", dates[0], dates[1])
	}
}

func TestCatalogGapsWholeLibrary(t *testing.T) {
	f := newCatFixture(t)
	for _, server := range catServers {
		o := byCreator(server)
		o.whole = true
		res := f.gaps(t, o)
		got := brief(res)
		for _, want := range []string{
			"owned Winter Walk Part 1 [7] ()",            // nobody is named on the video
			"uncertain Lost Forever [] (6) other_people", // somebody else is
			"local_only Holiday at Home [4] ()",
		} {
			if !slices.Contains(got, want) {
				t.Errorf("%s: no %q in %q", server, want, got)
			}
		}
		if res.Counts.VideosRead != 7 || *res.Counts.LocalOnly != 1 || strings.Contains(strings.Join(res.Notices, " "), "were looked at") {
			t.Errorf("%s: %+v %q", server, res.Counts, res.Notices)
		}
	}
}

func TestCatalogGapsScopes(t *testing.T) {
	f := newCatFixture(t)
	for _, server := range catServers {
		for _, tc := range []struct {
			name      string
			src       sourceOpts
			read      int
			works     int
			localOnly string // the reason it was not computed
		}{
			{"performer", sourceOpts{performers: []string{"jane roe"}}, 5, 8, ""},
			{"studio", sourceOpts{studios: []string{"Jane Roe Films"}}, 5, 8, ""},
			{"studio address", sourceOpts{studios: []string{catClips}}, 7, 2, "by its address"},
			{"performer in a store", sourceOpts{performers: []string{"Jane Roe"}, studios: []string{catClips}}, 5, 2, "within certain stores"},
			{"two performers", sourceOpts{performers: []string{"Jane Roe", "Mary Major"}}, 6, 9, ""},
		} {
			res := f.gaps(t, catalogGapsOpts{catalogOpts: catalogOpts{server: server, src: tc.src}})
			if res.Counts.VideosRead != tc.read || res.Counts.Works != tc.works ||
				(tc.localOnly == "") != (res.NoLocalOnly == "") || !strings.Contains(res.NoLocalOnly, tc.localOnly) {
				t.Errorf("%s, %s: %+v, no local_only: %q", server, tc.name, res.Counts, res.NoLocalOnly)
			}
			if (tc.localOnly == "") != (res.Counts.LocalOnly != nil) {
				t.Errorf("%s, %s: %v local_only", server, tc.name, res.Counts.LocalOnly)
			}
		}
	}
	// A name the server lacks is looked for in the whole library.
	f.stash.lib.people[0].name, f.stash.lib.studios[0] = "J. Roe", "JRF"
	res := f.gaps(t, byCreator("stash"))
	if res.Counts.VideosRead != 7 || !strings.Contains(res.NoLocalOnly, `no performer or studio "Jane Roe"`) {
		t.Errorf("unknown name: %+v %q", res.Counts, res.NoLocalOnly)
	}
}

func TestCatalogGapsFilters(t *testing.T) {
	f := newCatFixture(t)
	all := f.gaps(t, byCreator("cove"))
	for _, b := range gapBuckets {
		o := byCreator("cove")
		o.buckets = []string{b}
		res := f.gaps(t, o)
		n := 0
		for _, e := range all.Entries {
			if e.Bucket == b {
				n++
			}
		}
		if res.Total != n || n == 0 || !reflect.DeepEqual(res.Counts, all.Counts) || slices.ContainsFunc(res.Entries, func(e catalogEntry) bool { return e.Bucket != b }) {
			t.Errorf("%s: %d entries, want %d", b, res.Total, n)
		}
	}
	o := byCreator("cove")
	o.notLinked = true
	wantLines(t, "not linked", brief(f.gaps(t, o)), []string{"owned Renamed by the Store [2] ()", "owned Winter Walk Part 2 [5] ()"})

	var paged []catalogEntry
	for offset := 0; ; offset += 2 {
		o := byCreator("cove")
		o.limit, o.offset = 2, offset
		res := f.gaps(t, o)
		if res.Total != len(all.Entries) || !reflect.DeepEqual(res.Counts, all.Counts) {
			t.Fatalf("page at %d: %+v", offset, res.pageJSON)
		}
		paged = append(paged, res.Entries...)
		if !res.HasMore {
			break
		}
	}
	if !reflect.DeepEqual(paged, all.Entries) {
		t.Errorf("the pages hold %d entries, not the %d of the whole", len(paged), len(all.Entries))
	}
}

func TestCatalogListing(t *testing.T) {
	f := newCatFixture(t)
	o := byCreator("stash")
	o.buckets = []string{bucketMissing}
	res := f.gaps(t, o)
	l := res.Entries[0].Listings
	if len(l) != 1 || l[0].Price == nil || *l[0].Price != 9.99 || l[0].Currency != "EUR" || l[0].Gone {
		t.Errorf("listing %+v", l)
	}
	half := res.Entries[1]
	if len(half.Listings) != 2 || half.Listings[0].Gone == half.Listings[1].Gone || half.Date != "2020-06-01" {
		t.Errorf("a work gone from one store: %+v", half)
	}
}

func TestCatalogErrors(t *testing.T) {
	f := newCatFixture(t)
	ask := func(c *config.Config, mod func(*catalogGapsOpts)) error {
		o := byCreator("cove")
		mod(&o)
		_, err := catalogGapsCore(context.Background(), c, o)
		return err
	}
	for name, tc := range map[string]struct {
		mod  func(*catalogGapsOpts)
		code string
		text string
	}{
		"no scope":        {func(o *catalogGapsOpts) { o.src = sourceOpts{} }, codeInvalidArgs, "--from-creator"},
		"no server":       {func(o *catalogGapsOpts) { o.server = "" }, codeInvalidArgs, "neither Stash nor Cove"},
		"unknown server":  {func(o *catalogGapsOpts) { o.server = "plex" }, codeInvalidArgs, `"plex"`},
		"unknown bucket":  {func(o *catalogGapsOpts) { o.buckets = []string{"lost"} }, codeInvalidArgs, `"lost"`},
		"two filters":     {func(o *catalogGapsOpts) { o.buckets, o.notLinked = []string{bucketGone}, true }, codeInvalidArgs, "owned works only"},
		"negative limit":  {func(o *catalogGapsOpts) { o.limit = -1 }, codeInvalidArgs, "--limit"},
		"negative offset": {func(o *catalogGapsOpts) { o.offset = -1 }, codeInvalidArgs, "--offset"},
		"unknown creator": {func(o *catalogGapsOpts) { o.src.creators = []string{"Nobody"} }, codeError, "Nobody"},
		"unknown studio":  {func(o *catalogGapsOpts) { o.src = sourceOpts{studios: []string{"Nowhere"}} }, codeError, "available studios"},
		"two sources": {func(o *catalogGapsOpts) {
			db := "x.db"
			o.src.db, o.src.dir = &db, "y"
		}, codeInvalidArgs, "--db cannot be combined"},
	} {
		err := ask(f.cfg, tc.mod)
		if err == nil || toJSONError(err).Code != tc.code || !strings.Contains(err.Error(), tc.text) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for server, code := range map[string]string{"stash": codeStashUnreachable, "cove": codeCoveUnreachable} {
		c := *f.cfg
		c.Stash.URL, c.Cove.URL = "http://127.0.0.1:1", "http://127.0.0.1:1"
		if err := ask(&c, func(o *catalogGapsOpts) { o.server = server }); err == nil || toJSONError(err).Code != code {
			t.Errorf("%s unreachable: %v", server, err)
		}
	}
	c := *f.cfg
	c.Cove.APIToken = "wrong"
	if err := ask(&c, func(*catalogGapsOpts) {}); err == nil || toJSONError(err).Code != codeConfig {
		t.Errorf("refused token: %v", err)
	}
	c = *f.cfg
	c.OutDir = t.TempDir()
	if err := ask(&c, func(*catalogGapsOpts) {}); err == nil || toJSONError(err).Code != toJSONError(codeSourceError(&noScenesError{"x"})).Code {
		t.Errorf("no scenes: %v", err)
	}
}

func TestCatalogServerFromConfigFile(t *testing.T) {
	f := newCatFixture(t)
	for _, tc := range []struct {
		servers []string
		want    string
	}{{[]string{"stash"}, "stash"}, {[]string{"cove"}, "cove"}, {catServers, ""}, {nil, ""}} {
		c, err := config.LoadFile(f.file(t, tc.servers...))
		if err != nil {
			t.Fatal(err)
		}
		s, err := catalogServerFor(c, "")
		if s.name != tc.want || (tc.want == "") != (err != nil) {
			t.Errorf("%v: %q, %v", tc.servers, s.name, err)
		}
	}
}

// A page that skipped a video would make its work look missing.
func TestCatalogRefusesAnIncompleteList(t *testing.T) {
	f := newCatFixture(t)
	for i := range 1500 {
		f.stash.lib.videos = append(f.stash.lib.videos, catVideo{id: 100 + i, title: fmt.Sprint("Filler ", i), file: "f.mp4", performers: []string{"Jane Roe"}})
	}
	f.stash.repeat = true
	if _, err := catalogGapsCore(context.Background(), f.cfg, byCreator("stash")); err == nil || !strings.Contains(err.Error(), "listed only") {
		t.Errorf("err = %v", err)
	}
}

func TestCatalogCancelled(t *testing.T) {
	f := newCatFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hang := make(chan struct{})
	f.stash.hang = hang
	go func() { <-hang; cancel() }()
	_, err := catalogGapsCore(ctx, f.cfg, byCreator("stash"))
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != ExitInterrupted {
		t.Errorf("err = %v", err)
	}
}

func TestCatalogStoreStates(t *testing.T) {
	f := newCatFixture(t)
	at := func(s string) time.Time { return day(s).Add(time.Hour) }
	runs := []store.RunRecord{
		{StudioURL: catShop, StartedAt: at("2026-06-10"), Status: statusSaved},
		{StudioURL: catClips, StartedAt: at("2026-06-10"), Status: statusSaved},
		{StudioURL: catClips, StartedAt: at("2026-06-20"), Status: statusFailed},
	}
	flat := store.NewFlat(f.dir, nil)
	for _, r := range runs {
		if err := flat.RecordRun(store.KeyFor(r.StudioURL), r); err != nil {
			t.Fatal(err)
		}
	}
	state := func(u string) catalogStore {
		res := f.gaps(t, byCreator("cove"))
		for _, s := range res.Stores {
			if s.URL == u {
				return s
			}
		}
		t.Fatalf("no store %s", u)
		return catalogStore{}
	}
	if s := state(catShop); s.Status != storeScraped || s.LastScraped == nil || !s.LastScraped.Equal(at("2026-06-10")) {
		t.Errorf("saved: %+v", s)
	}
	if s := state(catClips); s.Status != storeFailed || !s.LastScraped.Equal(at("2026-06-10")) {
		t.Errorf("failed since: %+v", s)
	}
	if _, err := flat.MarkInFlight(store.KeyFor(catShop), at("2026-06-25")); err != nil {
		t.Fatal(err)
	}
	if s := state(catShop); s.Status != storeCutOff {
		t.Errorf("cut off: %+v", s)
	}
}

func TestCatalogFromDatabase(t *testing.T) {
	f := newCatFixture(t)
	path := t.TempDir() + "/s.db"
	sq, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	last := day("2026-06-10")
	stores := map[string][]models.Scene{}
	for _, sc := range catCatalogue() {
		stores[sc.StudioURL] = append(stores[sc.StudioURL], sc)
	}
	for u, scenes := range stores {
		if err := sq.UpsertStudio(store.KeyFor(u), models.Studio{URL: u, SiteID: scenes[0].SiteID, AddedAt: last, LastScrapedAt: &last}); err != nil {
			t.Fatal(err)
		}
		if err := sq.Save(store.KeyFor(u), scenes); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := sq.MarkInFlight(store.KeyFor(catClips), last); err != nil {
		t.Fatal(err)
	}
	_ = sq.Close()

	o := byCreator("cove")
	json := f.gaps(t, o)
	o.src.db = &path
	db := f.gaps(t, o)
	if !reflect.DeepEqual(json.Counts, db.Counts) || db.Source.Kind != "db" {
		t.Errorf("JSON %+v, database %+v", json.Counts, db.Counts)
	}
	for _, s := range db.Stores {
		want := map[string]string{catShop: storeScraped, catClips: storeCutOff, catNever: storeNeverScraped}[s.URL]
		if s.Status != want {
			t.Errorf("%s is %s, want %s", s.URL, s.Status, want)
		}
	}
}

func TestCatalogDates(t *testing.T) {
	f := newCatFixture(t)
	for _, server := range catServers {
		ask := func(oneDay bool, status ...string) []string {
			o := catalogDatesOpts{catalogOpts: byCreator(server).catalogOpts, oneDay: oneDay, status: status}
			o.whole = true
			res, err := catalogDatesCore(context.Background(), f.cfg, o)
			if err != nil {
				t.Fatal(err)
			}
			if c := res.Counts; c.OneDay != 1 || c.NoDate != 1 || c.Uncertain != 2 || c.Compared != 4 {
				t.Errorf("%s: counts %+v", server, c)
			}
			out := []string{}
			for _, e := range res.Videos {
				line := fmt.Sprintf("%s %s %s %d", e.Status, e.ID, e.Earliest, e.DaysLate)
				for _, d := range e.Dates {
					line += " " + d.Date
				}
				out = append(out, line)
			}
			return out
		}
		wantLines(t, server, ask(false), []string{"later 1 2018-07-08 605 2018-07-08 2020-03-04", "no_date 5 2021-02-01 0 2021-02-01"})
		wantLines(t, server+", one day", ask(true, dateLater), []string{"later 1 2018-07-08 605 2018-07-08 2020-03-04", "later 7 2021-01-01 1 2021-01-01"})
	}
}

func TestCheckDate(t *testing.T) {
	late := time.Date(2020, 5, 31, 23, 30, 0, 0, time.FixedZone("", -5*3600)) // 1 June in UTC
	for _, tc := range []struct {
		have, earliest string
		days           int // -1: not reported
	}{
		{"2020-05-05", "2020-05-05", -1}, {"2020-05-06", "2020-05-05", -1}, {"2020-05-07", "2020-05-05", 2}, {"2020-05-01", "2020-05-05", -1},
		{"2020", "2020-05-05", -1}, {"2020-05", "2020-05-05", -1}, {"2021", "2020-05-05", 241}, {"2020-06", "2020-05-05", 27},
		{"2019", "2020-05-05", -1}, {"2020-06", "2020-05-31", -1}, {"yesterday", "2020-05-05", -1}, {"2020-13-40", "2020-05-05", -1},
	} {
		var n dateCounts
		sc := catScene(catShop, "1001", "Garden Party", tc.earliest, 600)
		cat := groupOne(sc)
		e, ok := checkDate(targetScene{Date: tc.have}, &cat.Works[0], false, &n)
		if ok != (tc.days >= 0) || ok && e.DaysLate != tc.days {
			t.Errorf("%s against %s: %v, %d days", tc.have, tc.earliest, ok, e.DaysLate)
		}
	}
	sc := catScene(catShop, "1001", "Garden Party", "", 600)
	sc.Date = late
	var n dateCounts
	if e, ok := checkDate(targetScene{Date: "2020-06-03"}, &groupOne(sc).Works[0], false, &n); !ok || e.Earliest != "2020-06-01" || e.DaysLate != 2 {
		t.Errorf("a store date with a clock: %+v", e)
	}
	sc.Date = time.Unix(0, 0)
	if _, ok := checkDate(targetScene{}, &groupOne(sc).Works[0], false, &n); ok {
		t.Error("the epoch counts as a date")
	}
}

func TestCatalogDatesWithoutScope(t *testing.T) {
	f := newCatFixture(t)
	res, err := catalogDatesCore(context.Background(), f.cfg, catalogDatesOpts{catalogOpts: catalogOpts{server: "stash"}})
	if err != nil {
		t.Fatal(err)
	}
	// Mary Major's work of the same title, from 2010, is another one.
	if len(res.Videos) != 2 || res.Videos[0].Earliest != "2018-07-08" || res.Counts.VideosRead != 7 {
		t.Errorf("%+v", res)
	}
}

func TestCatalogStores(t *testing.T) {
	f := newCatFixture(t)
	f.stash.lib.people[0].urls = []string{
		"https://www.shop.test/studio/077/jane", "https://www.shop.test/studio/99/jane-again", "https://www.shop.test/", "https://social.example/jane",
		"https://social.example/", "https://wide.test/models/jane", "not an address", "javascript:alert(1)", "clips.example/profile/jane/",
	}
	f.stash.lib.videos[1].urls = append(f.stash.lib.videos[1].urls, "https://wide.test/some-title", "https://tube.example/one-title",
		"https://www.shop.test/studio/99/4242/a-clip", "https://fans.example/jane", "https://wide.test/")
	f.stash.lib.videos[2].urls = []string{"https://fans.example/jane/", "https://fans.example/video/12"}
	f.cove = newCatCove(t, f.stash.lib)
	f.cfg.Cove.URL = f.cove.srv.URL
	for _, server := range catServers {
		res, err := catalogStoresCore(context.Background(), f.cfg, catalogStoresOpts{catalogOpts: catalogOpts{server: server}, minVideos: 2})
		if err != nil {
			t.Fatal(err)
		}
		if res.Total != 1 || res.Performers[0].Name != "Jane Roe" || res.Performers[0].Unlinked != 4 {
			t.Fatalf("%s: %+v", server, res)
		}
		p := res.Performers[0]
		var got []string
		for _, g := range p.Pages {
			got = append(got, strings.TrimSpace(fmt.Sprintf("%s %s %v %d %s", g.Status, g.URL, g.OnPerformer, g.OnVideos, g.StoredAs)))
		}
		wantLines(t, server, got, []string{
			"supported https://wide.test/models/jane true 0",
			"supported https://www.shop.test/studio/99/jane-again true 0",
			"supported https://wide.test/ false 1",
			"scraped https://clips.example/profile/jane/ true 0 " + catClips,
			"scraped https://www.shop.test/studio/077/jane true 0 " + catShop,
			"unsupported https://social.example/jane true 0",
			"unsupported https://fans.example/jane false 2",
		})
		if p.SingleVideos != 5 || p.MainPages != 2 {
			t.Errorf("%s: %d single videos, %d main pages", server, p.SingleVideos, p.MainPages)
		}
	}
}

func TestCatalogStoresOnePerformer(t *testing.T) {
	f := newCatFixture(t)
	ask := func(server, name string) (*catalogStoresResult, error) {
		return catalogStoresCore(context.Background(), f.cfg, catalogStoresOpts{catalogOpts: catalogOpts{server: server}, minVideos: 10, performer: name})
	}
	for _, server := range catServers {
		for name, n := range map[string]int{"JANE ROE": 4, "Janie": 4, "Mary Major": 1} {
			res, err := ask(server, name)
			if err != nil || res.Count != 1 || res.Performers[0].Unlinked != n {
				t.Errorf("%s, %s: %+v, %v", server, name, res, err)
			}
		}
		if _, err := ask(server, "Nobody"); err == nil || toJSONError(err).Code != codeInvalidArgs {
			t.Errorf("%s, unknown performer: %v", server, err)
		}
	}
	f.stash.lib.people = append(f.stash.lib.people, catPerson{name: "Jane Roe"})
	if _, err := ask("stash", "Jane Roe"); err == nil || !strings.Contains(err.Error(), "2 performers") {
		t.Errorf("two of one name: %v", err)
	}
	if _, err := catalogStoresCore(context.Background(), f.cfg, catalogStoresOpts{catalogOpts: catalogOpts{server: "stash"}}); err == nil || toJSONError(err).Code != codeInvalidArgs {
		t.Errorf("no threshold: %v", err)
	}
	f.cfg.OutDir = t.TempDir()
	res, err := ask("stash", "Mary Major")
	if err != nil || len(res.Notices) != 1 {
		t.Errorf("nothing scraped: %+v, %v", res, err)
	}
}

func TestLooksLikeVideo(t *testing.T) {
	for u, want := range map[string]bool{
		"https://a.example/video/12/title":             true,
		"https://a.example/studio/1/22/title":          true,
		"https://a.example/studio/1/jane":              false,
		"https://a.example/profile/1/jane/videos":      false,
		"https://a.example/jane/videos/page/2":         false,
		"https://a.example/profile/1/jane/store/clips": false,
		"https://a.example/view_video.php?id=1":        true,
		"https://a.example/watch?v=1":                  true,
		"https://a.example/jane":                       false,
		"https://a.example/":                           false,
	} {
		if got := looksLikeVideo(u); got != want {
			t.Errorf("%s: %v", u, got)
		}
	}
}

func TestVideoURLHidesCredentials(t *testing.T) {
	c := &config.Config{Stash: config.StashConfig{URL: "http://user:hunter2@127.0.0.1:9999"}}
	s, err := catalogServerFor(c, "stash")
	if err != nil {
		t.Fatal(err)
	}
	if got := s.videoURL("7"); got != "http://127.0.0.1:9999/scenes/7" {
		t.Errorf("videoURL = %s", got)
	}
}

func TestGapEntriesScale(t *testing.T) {
	for name, title := range map[string]func(int) string{
		"titles": func(i int) string { return fmt.Sprint("Garden Party Number ", i) },
		"hidden": func(int) string { return "******* Party" },
		"common": func(int) string { return "Custom" },
	} {
		scaletest.Linear(t, name, 1500, func(n int) func() {
			scenes, lib := make([]models.Scene, n), &library{inScope: func(targetScene) bool { return true }}
			for i := range scenes {
				scenes[i] = catScene(catShop, fmt.Sprint(100000+i), title(i), "2020-01-01", 60+i*7%9000)
				if i%2 == 0 {
					lib.videos = append(lib.videos, targetScene{ID: fmt.Sprint(i), Title: fmt.Sprint("Garden Party Number ", i), Files: []targetFile{{Duration: float64(60 + i*7%9000)}}})
				}
			}
			sv := catalogServer{name: "stash", target: stashTarget{base: "http://stash.example"}}
			return func() { gapEntries(sv, groupOne(scenes...), lib, &catalogGapsResult{}) }
		})
	}
}

func TestRenderGapsWithHostileTitles(t *testing.T) {
	var b strings.Builder
	res := &catalogGapsResult{pageJSON: pageJSON{Total: 1, Count: 1}, Entries: []catalogEntry{
		{Bucket: bucketMissing, Title: "\x1b[2Jone\r\ntwo\u202e\u2066 three\x00 " + strings.Repeat("\u05d0", 5000)},
	}}
	renderGaps(&b, res)
	if s := b.String(); strings.ContainsAny(s, "\x1b\r\x00\u202e\u2066") || len(s) > 1000 || !strings.Contains(s, "[2Jone two three") {
		t.Errorf("%d bytes: %.300q", len(s), s)
	}
}

func TestCatalogTitleInsideAFileName(t *testing.T) {
	cat := works.Group([]models.Scene{
		{ID: "1", SiteID: "shop", StudioURL: "https://shop.test/jane", Title: "Painting the Long Fence", Duration: 600},
		{ID: "2", SiteID: "shop", StudioURL: "https://shop.test/jane", Title: "Painting the Garden Shed", Duration: 900},
	}, works.Options{OneOwner: true})
	f := newCatFixture(t)
	sv, err := catalogServerFor(f.cfg, "stash")
	if err != nil {
		t.Fatal(err)
	}
	lib := &library{whole: true, videos: []targetScene{
		{ID: "7", Files: []targetFile{{Basename: "Jane-Roe---Painting-the-Long-Fence-4xYz.mp4", Duration: 600}}},
		{ID: "8", Files: []targetFile{{Basename: "Jane-Roe---Painting-the-Garden-Shed-4xYz.mp4", Duration: 700}}},
	}}
	res := &catalogGapsResult{}
	res.Entries = gapEntries(sv, cat, lib, res)
	wantLines(t, "stash", brief(res), []string{
		"missing Painting the Garden Shed [] ()",
		"uncertain Painting the Long Fence [] (7) title_inside",
	})
}

func TestCatalogHiddenTitleCandidates(t *testing.T) {
	cat := works.Group([]models.Scene{
		{ID: "1", SiteID: "shop", StudioURL: "https://shop.test/jane", Title: "***", Duration: 600, Performers: []string{"Jane Roe"}},
	}, works.Options{OneOwner: true})
	video := func(id string, seconds float64, who string) targetScene {
		return targetScene{ID: id, Title: "Clip " + id, Files: []targetFile{{Duration: seconds}}, Performers: []targetEntity{{ID: who, Name: who}}}
	}
	lib := &library{whole: true, videos: []targetScene{
		video("1", 560, "Jane Roe"), video("2", 602, "Jane Roe"), video("3", 600, "Ann Poe"),
		video("4", 0, "Jane Roe"), video("5", 595, "Jane Roe"), video("6", 900, "Jane Roe"),
	}}
	sv := catalogServer{name: "stash", target: stashTarget{base: "http://stash.example"}}
	res := &catalogGapsResult{}
	res.Entries = gapEntries(sv, cat, lib, res)
	wantLines(t, "stash", brief(res), []string{"uncertain *** [] (2 5 1 4) hidden_title"})
}
