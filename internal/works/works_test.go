package works

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scaletest"
	"github.com/Anastylosis/FSS/models"
)

const (
	storeA = "https://a.example/studio/7/jane-roe"
	storeB = "https://www.b.example/profile/jane"
)

func at(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func scene(store, id, title string, duration int) models.Scene {
	site := "a"
	if store == storeB {
		site = "b"
	}
	return models.Scene{ID: id, SiteID: site, StudioURL: store, Title: title, URL: store + "/" + id + "/slug", Duration: duration}
}

func one(scenes ...models.Scene) *Catalogue { return Group(scenes, Options{OneOwner: true}) }

func TestTitlesThatAreTheSame(t *testing.T) {
	for _, tc := range [][2]string{
		{"You're Mine Now", "You&#039;re Mine Now"},
		{"You're Mine Now", "You&amp;#039;re Mine Now"},
		{"You're Mine Now", "Youre Mine Now"},
		{"You're Mine Now", "You’re Mine Now"},
		{"You're Mine Now", "YOU`RE   MINE - NOW!!!"},
		{"The Garden Party", "The Garden Party HD"},
		{"The Garden Party", "The Garden Party (.wmv)"},
		{"The Garden Party", "The Garden Party (FULL HD)"},
		{"The Garden Party", "The Garden Party 720p_25"},
		{"The Garden Party", "The Garden Party 4k60"},
		{"The Garden Party", "The Garden Party [1080p MP4]"},
		{"The Garden Party", "The Garden Party 1920x1080 (WMV format)"},
		{"The Garden Party", "The Garden-Party (mp4"},
		{"The Garden Party Part II", "The Garden Party, Pt. 2 HD"},
		{"The Garden Party Part 1", "The Garden Party part one"},
		{"The Garden Party 1", "The Garden Party #01"},
		{"Stepmom Bakes a Cake", "Step-Mom Bakes a Cake"},
		{"Salt & Pepper", "Salt and Pepper"},
		{"Café Olé", "Cafe Ole"},
		{"Ｆｕｌｌ Width", "Full Width"},
		{"“Quoted” Title", `"Quoted" Title`},
		{"Garden Party ❤️", "Garden Party"},
		{"Winter Walk ☀️ with Friends", "Winter Walk ☀ with Friends"},
		{"Winter ☀️ Walk", "Winter Walk"},
		{"Garden Party 👍🏽👩‍❤️‍👩", "Garden Party"},
		{"Garden Party Part 1️⃣", "Garden Party Part 1"},
		{"ガーデン", "\u30ab\u3099ー\u30c6\u3099ン"},
		{"مرحبا بالعالم", "\u202bمرحبا بالعالم\u202c"},
	} {
		a, b := parseTitle(tc[0]).key(), parseTitle(tc[1]).key()
		if a != b || a == "" {
			t.Errorf("%q and %q: %q and %q", tc[0], tc[1], a, b)
		}
	}
}

func TestTitlesThatAreNotTheSame(t *testing.T) {
	for _, tc := range [][2]string{
		{"The Garden Party Part I", "The Garden Party Part II"},
		{"The Garden Party 1", "The Garden Party 2"},
		{"The Garden Party 1", "The Garden Party"},
		{"The Garden Party 1/2", "The Garden Party 2/2"},
		{"The Garden Party 1 2", "The Garden Party 12"},
		{"The Garden Party video a", "The Garden Party video b"},
		{"Hopping Mad", "Shopping Mad"},
		{"Reluctant Male", "Reluctant Female"},
		{"The Garden Party 25", "The Garden Party"},
		{"Step-Mom Bakes a Cake", "Mom Bakes a Cake"},
		{"Behind", "Behind Me"},
		{"パパ", "ハハ"},
		{"ガラス", "カラス"},
		{"किताब", "कताब"},
		{"น้ำ", "นำ"},
		{"Сад Ёлка", "Сад Елка"},
	} {
		if a, b := parseTitle(tc[0]).key(), parseTitle(tc[1]).key(); a == b {
			t.Errorf("%q and %q are both %q", tc[0], tc[1], a)
		}
	}
}

func TestTitlesWithoutAKey(t *testing.T) {
	for _, s := range []string{"", "   ", "!!! ... ???", "🙂🙂", "******* Garden Party", "The G***en Party", "The f*n Party", "&#039;"} {
		if k := parseTitle(s).key(); k != "" {
			t.Errorf("%q has the key %q", s, k)
		}
	}
	for s, want := range map[string]string{"4K": "4k", "HD": "hd", "* Sale * Garden": "salegarden", "Agent 007": "agent7"} {
		if k := parseTitle(s).key(); k != want {
			t.Errorf("%q has the key %q, want %q", s, k, want)
		}
	}
}

// worksOf lists the listing ids of each work.
func worksOf(c *Catalogue) []string {
	out := []string{}
	for _, w := range c.Works {
		var ids []string
		for _, l := range w.Listings {
			ids = append(ids, l.ID)
		}
		out = append(out, strings.Join(ids, "+"))
	}
	return out
}

func TestGroup(t *testing.T) {
	deleted := at("2024-05-05")
	with := func(sc models.Scene, f func(*models.Scene)) models.Scene { f(&sc); return sc }
	for _, tc := range []struct {
		name   string
		scenes []models.Scene
		want   []string
	}{
		{"same title and duration", []models.Scene{scene(storeA, "a01", "Garden Party", 600), scene(storeB, "b01", "Garden Party HD", 604)}, []string{"a01+b01"}},
		{"title collision", []models.Scene{scene(storeA, "a01", "Garden Party", 600), scene(storeB, "b01", "Garden Party", 900)}, []string{"a01", "b01"}},
		{"duration alone", []models.Scene{scene(storeA, "a01", "Garden Party", 1804), scene(storeB, "b01", "Winter Walk", 1804)}, []string{"a01", "b01"}},
		{"parts", []models.Scene{scene(storeA, "a01", "Garden Party Part 1", 600), scene(storeB, "b01", "Garden Party Part 2", 600)}, []string{"a01", "b01"}},
		{"another intro", []models.Scene{scene(storeA, "a01", "Garden Party", 1200), scene(storeB, "b01", "Garden Party", 1260)}, []string{"a01+b01"}},
		{"no duration on one side", []models.Scene{scene(storeA, "a01", "Garden Party", 1200), scene(storeB, "b01", "Garden Party", 0)}, []string{"a01+b01"}},
		{"no duration and a short title", []models.Scene{scene(storeA, "a01", "Preview", 1200), scene(storeB, "b01", "Preview", 0)}, []string{"a01", "b01"}},
		{"no duration, two ids in one store", []models.Scene{scene(storeA, "a01", "Garden Party", 0), scene(storeA, "a02", "Garden Party", 0)}, []string{"a01", "a02"}},
		{"near durations, two ids in one store", []models.Scene{scene(storeA, "a01", "Garden Party", 1200), scene(storeA, "a02", "Garden Party", 1300)}, []string{"a01", "a02"}},
		{"one duration, two ids in one store", []models.Scene{scene(storeA, "a01", "Garden Party", 1200), scene(storeA, "a02", "Garden Party", 0)}, []string{"a01", "a02"}},
		{"two formats in one store", []models.Scene{scene(storeA, "a01", "Garden Party (.wmv)", 1200), scene(storeA, "a02", "Garden Party (.mp4)", 1201)}, []string{"a01+a02"}},
		{"no duration, one here and two there", []models.Scene{scene(storeA, "a01", "Garden Party", 0), scene(storeB, "b01", "Garden Party", 0), scene(storeB, "b02", "Garden Party", 0)}, []string{"a01", "b01", "b02"}},
		{"one duration, one here and two there", []models.Scene{scene(storeA, "a01", "Garden Party", 1200), scene(storeB, "b01", "Garden Party", 0), scene(storeB, "b02", "Garden Party", 0)}, []string{"a01", "b01", "b02"}},
		{"the closest of two there", []models.Scene{scene(storeB, "b01", "Garden Party", 1240), scene(storeA, "a01", "Garden Party", 1200), scene(storeB, "b02", "Garden Party", 1203)}, []string{"b01", "a01+b02"}},
		{"both as close there", []models.Scene{scene(storeA, "a01", "Garden Party", 1200), scene(storeB, "b01", "Garden Party", 1190), scene(storeB, "b02", "Garden Party", 1210)}, []string{"a01", "b01", "b02"}},
		{"two here and two there", []models.Scene{scene(storeA, "a01", "Garden Party", 1200), scene(storeA, "a02", "Garden Party", 1240), scene(storeB, "b01", "Garden Party", 1241), scene(storeB, "b02", "Garden Party", 1201)}, []string{"a01+b02", "a02+b01"}},
		{"no duration and two works", []models.Scene{scene(storeA, "a01", "Garden Party", 600), scene(storeA, "a02", "Garden Party", 1200), scene(storeB, "b01", "Garden Party", 0)}, []string{"a01", "a02", "b01"}},
		{"one listing twice", []models.Scene{scene(storeA, "a01", "Garden Party", 600), with(scene(storeA, "a01", "Another Name", 700), func(s *models.Scene) { s.URL = "" })}, []string{"a01"}},
		{"one id on two sites of a network", []models.Scene{
			with(scene(storeA, "101", "Garden Party", 600), func(s *models.Scene) { s.SiteID = "net" }),
			with(scene(storeB, "101", "Winter Walk", 600), func(s *models.Scene) { s.SiteID = "net" })}, []string{"101", "101"}},
		{"one language each", []models.Scene{
			with(scene(storeB, "b01", "Garden Party", 600), func(s *models.Scene) { s.StudioURL += "/en" }),
			with(scene(storeB, "b01", "Gartenfest", 600), func(s *models.Scene) { s.StudioURL += "/de" })}, []string{"b01"}},
		{"address of the store on every scene", []models.Scene{
			with(scene(storeA, "a01", "Garden Party", 600), func(s *models.Scene) { s.URL = storeA }),
			with(scene(storeA, "a02", "Winter Walk", 600), func(s *models.Scene) { s.URL = storeA + "/" })}, []string{"a01", "a02"}},
		{"one metadata entry", []models.Scene{
			with(scene(storeA, "a01", "Garden Party", 600), func(s *models.Scene) { s.ExternalIDs = map[string]string{"tpdb": "9"} }),
			with(scene(storeB, "b01", "Renamed", 600), func(s *models.Scene) { s.ExternalIDs = map[string]string{"tpdb": "9"} })}, []string{"a01+b01"}},
		{"audio", []models.Scene{
			with(scene(storeA, "a01", "Garden Party", 600), func(s *models.Scene) { s.Format = "other" }),
			with(scene(storeB, "b01", "Garden Party", 600), func(s *models.Scene) { s.Format = "" })}, []string{"b01"}},
		{"starred out", []models.Scene{scene(storeA, "a01", "***** Party", 600), scene(storeB, "b01", "***** Party", 600)}, []string{"a01", "b01"}},
		{"deleted copy of a live listing", []models.Scene{
			with(scene(storeA, "a01", "Garden Party", 600), func(s *models.Scene) { s.DeletedAt = &deleted }),
			scene(storeA, "a01", "Garden Party", 600)}, []string{"a01"}},
	} {
		c := one(tc.scenes...)
		if got := worksOf(c); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
		for i := range c.Works {
			if c.Works[i].Gone() {
				t.Errorf("%s: %q is gone", tc.name, c.Works[i].Title)
			}
		}
	}
}

func TestGroupNeverSpansAClearDifference(t *testing.T) {
	// Each is near the next, but not the first near the last.
	c := one(scene(storeA, "a01", "Garden Party", 1000), scene(storeB, "b01", "Garden Party", 1085), scene(storeA, "a02", "Garden Party", 1180))
	if got := worksOf(c); !slices.Equal(got, []string{"a01+b01", "a02"}) {
		t.Errorf("works %q", got)
	}
	if got := c.Unsure(1); !slices.Equal(got, []int{0}) {
		t.Errorf("the last one may be the first: %v", got)
	}
}

// What cannot be told apart is in doubt, and each address owns its listing only.
func TestOneStoreSellsTwo(t *testing.T) {
	c := one(scene(storeA, "1001", "Custom Video", 0), scene(storeA, "1002", "Custom Video", 0), scene(storeB, "2001", "Custom Video", 0))
	if got := worksOf(c); !slices.Equal(got, []string{"1001", "1002", "2001"}) {
		t.Fatalf("works %q", got)
	}
	if l := c.Link(video("x", 600, storeA+"/1002/renamed")); l.Status != Linked || !slices.Equal(l.Works, []int{1}) {
		t.Errorf("address: %+v", l)
	}
	if got := c.Unsure(1); !slices.Equal(got, []int{0, 2}) {
		t.Errorf("unsure %v", got)
	}
	far := one(scene(storeA, "1", "Garden Party", 600), scene(storeA, "2", "Garden Party", 630), scene(storeA, "3", "Garden Party", 1800))
	if a, b := far.Unsure(0), far.Unsure(2); !slices.Equal(a, []int{1}) || b != nil {
		t.Errorf("lengths far apart: %v %v", a, b)
	}
}

func TestDatedBy(t *testing.T) {
	first, second, other := scene(storeA, "1001", "Garden Party", 600), scene(storeA, "1002", "Garden Party", 600), scene(storeB, "2001", "Garden Party", 600)
	first.Date, second.Date, other.Date = at("2020-01-01"), at("2022-01-01"), at("2021-01-01")
	w := &one(first, second, other).Works[0]
	for _, tc := range []struct{ url, want string }{
		{"", "2020-01-01"}, {storeA + "/1001/x", "2020-01-01"}, {storeA + "/1002/x", "2021-01-01"}, {storeB + "/2001/x", "2020-01-01"}, {storeA, "2020-01-01"},
	} {
		if _, got := w.DatedBy([]string{tc.url}); !got.Equal(at(tc.want)) {
			t.Errorf("%q: %v, want %s", tc.url, got, tc.want)
		}
	}
}

func TestLooseTitlesOnlyRaiseADoubt(t *testing.T) {
	for _, tc := range [][2]string{
		{"Garden Party 2", "Garden Party Part 2"},
		{"Garden Party (Part 1 of 2)", "Garden Party Part 1"},
		{"Garden Party II", "Garden Party 2"},
		{"Garden Party Chapter One", "Garden Party Chapter 1"},
		{"Сад Ёлка", "Сад Елка"},
	} {
		for _, p := range [][2]string{tc, {tc[1], tc[0]}} {
			c := one(scene(storeA, "1", p[0], 600))
			if l := c.Link(video(p[1], 601)); l.Status != Uncertain || l.Reason != SimilarTitle {
				t.Errorf("%q and %q: %+v", p[0], p[1], l)
			}
			if l := c.Link(video(p[1], 900)); l.Status != None {
				t.Errorf("%q and %q, another length: %+v", p[0], p[1], l)
			}
			two := one(scene(storeA, "1", p[0], 600), scene(storeB, "2", p[1], 600))
			if len(two.Works) != 2 || !slices.Equal(two.Alike(0), []int{1}) {
				t.Errorf("%q and %q: %d works, alike %v", p[0], p[1], len(two.Works), two.Alike(0))
			}
		}
	}
	c := one(scene(storeA, "1", "Garden Party Part 1", 600))
	for _, s := range []string{"Garden Party Part 2", "Garden Party", "Garden Party 2 of 1"} {
		if l := c.Link(video(s, 600)); l.Status != None {
			t.Errorf("%q: %+v", s, l)
		}
	}
}

func TestShortFileNames(t *testing.T) {
	jane := func(sc models.Scene) models.Scene { sc.Performers = []string{"Jane Roe"}; return sc }
	c := Group([]models.Scene{
		jane(scene(storeA, "1", "庭のパーティー", 600)), jane(scene(storeA, "2", "Halloween", 700)), jane(scene(storeA, "3", "海", 800)),
		jane(scene(storeA, "4", "Easter", 900)), jane(scene(storeA, "5", "Easter", 1500)), jane(scene(storeA, "6", "12", 950)),
	}, Options{})
	nobody := func(v Video) Video { v.Names = nil; return v }
	for _, tc := range []struct {
		name string
		v    Video
		want string
	}{
		{"Japanese", nobody(file("庭のパーティー.mp4", 601)), "1 file  [0]"},
		{"short", file("Halloween.mp4", 700), "1 file  [1]"},
		{"one character", file("海.mp4", 800), "1 file  [2]"},
		{"short, nobody named", nobody(file("Halloween.mp4", 700)), "2 file short_name [1]"},
		{"short, wrong length", file("Halloween.mp4", 900), "0   []"},
		{"short, no length", file("Halloween.mp4", 0), "0   []"},
		{"short, two works", file("Easter.mp4", 900), "2 file short_name [3]"},
		{"a number", file("12.mp4", 950), "2 file short_name [5]"},
		{"against a title", Video{Title: "Something Else", Names: []string{"Jane Roe"}, Files: []File{{"Halloween.mp4", 700}}}, "2 file other_title [1]"},
	} {
		l := c.Link(tc.v)
		if got := fmt.Sprintf("%d %s %s %v", l.Status, l.By, l.Reason, l.Works); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCommonCountsListings(t *testing.T) {
	var scenes []models.Scene
	for i := range commonTitle + 1 {
		scenes = append(scenes, scene([]string{storeA, storeB}[i%2], fmt.Sprint(1000+i), "Bonus Clip", 60))
	}
	c := one(scenes...)
	if len(c.Works) != len(scenes) || !c.Works[0].Common {
		t.Fatalf("%d works, common %v", len(c.Works), c.Works[0].Common)
	}
	c = one(scenes[1:]...)
	if len(c.Works) != 1 || c.Works[0].Common {
		t.Errorf("%d works, common %v", len(c.Works), c.Works[0].Common)
	}
}

func TestGroupKeepsTwoCreatorsApart(t *testing.T) {
	a, b := scene(storeA, "a01", "Garden Party", 600), scene(storeB, "b01", "Garden Party", 600)
	a.Performers, b.Performers = []string{"Jane Roe"}, []string{"Mary Major"}
	if got := worksOf(Group([]models.Scene{a, b}, Options{})); len(got) != 2 {
		t.Errorf("strangers: %q", got)
	}
	if got := worksOf(Group([]models.Scene{a, b}, Options{Owner: func(string) string { return "Jane" }})); len(got) != 1 {
		t.Errorf("stores of one creator: %q", got)
	}
	b.Performers = append(b.Performers, "JANE ROE")
	if got := worksOf(Group([]models.Scene{a, b}, Options{})); len(got) != 1 {
		t.Errorf("a shared performer: %q", got)
	}
}

func TestWorkFields(t *testing.T) {
	undated, late, early := scene(storeA, "a01", "Undated Name", 600), scene(storeB, "b01", "undated name", 601), scene(storeB, "b02", "UNDATED NAME", 600)
	late.Date, early.Date = at("2024-03-01"), at("2020-02-02")
	epoch := scene(storeA, "a02", "Undated name", 600)
	epoch.Date = time.Unix(0, 0).UTC()
	w := one(undated, late, epoch, early).Works[0]
	if !w.Date.Equal(early.Date) || w.Title != "UNDATED NAME" || len(w.Listings) != 4 {
		t.Errorf("date %v, title %q, %d listings", w.Date, w.Title, len(w.Listings))
	}
}

func TestWholeMinuteStores(t *testing.T) {
	got := WholeMinuteStores([]models.Scene{
		scene(storeA, "1", "x", 600), scene(storeA, "2", "x", 1200), scene(storeB, "3", "x", 600), scene(storeB, "4", "x", 601),
		scene("https://c.example", "5", "x", 600), scene("https://d.example", "6", "x", 0),
	})
	if len(got) != 1 || !got[storeA] {
		t.Errorf("whole-minute stores: %v", got)
	}
}

func video(title string, duration float64, urls ...string) Video {
	return Video{Title: title, URLs: urls, Files: []File{{Name: "/media/x1.mp4", Duration: duration}}, Names: []string{"Jane Roe"}}
}

func file(name string, duration float64) Video {
	return Video{Files: []File{{Name: name, Duration: duration}}, Names: []string{"Jane Roe"}}
}

func TestLink(t *testing.T) {
	jane := func(sc models.Scene) models.Scene { sc.Performers = []string{"Jane Roe"}; return sc }
	censored := jane(scene(storeB, "555", "********* Lady Shows Up", 700))
	prefixed := jane(scene(storeB, "666", "Jane Roe - Summer Rain Again", 803))
	renamed := jane(scene(storeA, "4711", "Teacher Brings the Lesson Home", 1500))
	c := Group([]models.Scene{
		0: jane(scene(storeA, "1001", "You&#039;re My Garden", 611)),
		1: jane(scene(storeA, "1002", "Winter Walk", 600)),
		2: jane(scene(storeA, "1003", "Winter Walk", 1500)),
		3: jane(scene(storeB, "2001", "No Length Given", 0)),
		4: renamed,
		5: censored,
		6: prefixed,
		7: jane(scene(storeB, "2002", "Step-Mom Bakes a Cake", 905)),
		8: jane(scene(storeB, "2003", "Milf", 907)),
		9: jane(scene(storeA, "1009", "Countdown 1", 333)),
	}, Options{WholeMinutes: map[string]bool{}})

	for _, tc := range []struct {
		name string
		v    Video
		want string
	}{
		{"title", video("Youre My Garden HD", 612), "1 title  [0]"},
		{"title, wrong length", video("You're My Garden", 1612), "2 title duration_differs [0]"},
		{"title, no length", video("You're My Garden", 0), "2 title duration_unknown [0]"},
		{"title of two works", video("Winter Walk", 1498), "1 title  [2]"},
		{"title of two works, no length", video("Winter Walk", 0), "2 title duration_unknown [1 2]"},
		{"store without lengths", video("No Length Given", 600), "2 title duration_unknown [3]"},
		{"renamed, by address", video("Lady Lesson", 1500, storeA+"/4711/old-slug"), "1 url  [4]"},
		{"address in another spelling", video("", 0, "HTTP://A.example/Studio/7/Jane-Roe/4711"), "1 url  [4]"},
		{"address before title", video("Winter Walk", 1500, storeA+"/4711/old-slug"), "1 url  [4]"},
		{"address, wrong length", video("Lady Lesson", 90, storeA+"/4711/slug"), "2 url duration_differs [4]"},
		{"two addresses", video("Lady Lesson", 0, storeA+"/4711/slug", storeA+"/1001/slug"), "2 url several_works [4 0]"},
		{"two addresses, one fits", video("Lady Lesson", 1500, storeA+"/4711/slug", storeA+"/1001/slug"), "1 url  [4]"},
		{"unknown address", video("You're My Garden", 611, "https://other.example/4711/slug"), "1 title  [0]"},
		{"starred out, by title", video("Friendly Lady Shows Up", 700), "0   []"},
		{"starred out, by address", video("Friendly Lady Shows Up", 700, storeB+"/555"), "1 url  [5]"},
		{"name in front of the listing", video("Summer Rain Again", 803), "1 title  [6]"},
		{"name in front of the video", video("Jane Roe: You're My Garden", 611), "1 title  [0]"},
		{"step", video("Mom Bakes a Cake", 905), "2 title step_prefix [7]"},
		{"step, wrong length", video("Mom Bakes a Cake", 100), "0   []"},
		{"other people", Video{Title: "You're My Garden", Names: []string{"Mary Major"}, Files: []File{{Duration: 611}}}, "2 title other_people [0]"},
		{"other people and length", Video{Title: "You're My Garden", Names: []string{"Mary Major"}, Files: []File{{Duration: 99}}}, "0   []"},
		{"other people, no length", Video{Title: "No Length Given", Names: []string{"Mary Major"}, Files: []File{{Duration: 99}}}, "2 title other_people [3]"},
		{"other people, no length and a short title", Video{Title: "Milf", Names: []string{"Mary Major"}, Files: []File{{Duration: 0}}}, "0   []"},
		{"nobody named", Video{Title: "You're My Garden", Files: []File{{Duration: 611}}}, "1 title  [0]"},
		{"same length only", video("Another Story", 611), "0   []"},
		{"file", file("Youre.My.Garden.720p_25.mp4", 611), "1 file  [0]"},
		{"dated file with a name", file("2014-07-05_Jane.Roe-You're.My.Garden_480p.mp4", 611), "1 file  [0]"},
		{"file without spaces", file(`C:\media\youremygarden.mp4`, 611), "1 file  [0]"},
		{"long file without spaces", file("teacherbringsthelessonhome.mp4", 1500), "1 file  [4]"},
		{"file, wrong length", file("Youre My Garden.mp4", 11), "2 file duration_differs [0]"},
		{"file, no length", file("Youre My Garden.mp4", 0), "2 file duration_unknown [0]"},
		{"file, short word left", file("Jane Roe Milf HD.mp4", 907), "2 file short_name [8]"},
		{"file, part number", file("Jane Roe Countdown 2.mp4", 333), "0   []"},
		{"file against a title", Video{Title: "Something Else", Files: []File{{"Youre My Garden.mp4", 611}}}, "2 file other_title [0]"},
		{"clip", Video{Title: "", Clip: true, Files: []File{{"Youre My Garden.mp4", 611}}}, "0   []"},
		{"clip with a title", Video{Title: "You're My Garden", Clip: true, Files: []File{{"x.mp4", 611}}}, "2 title duration_unknown [0]"},
		{"clip with an address", Video{Clip: true, URLs: []string{storeA + "/1001/x"}, Files: []File{{"x.mp4", 9999}}}, "1 url  [0]"},
		{"nothing", Video{}, "0   []"},
	} {
		l := c.Link(tc.v)
		if got := fmt.Sprintf("%d %s %s %v", l.Status, l.By, l.Reason, l.Works); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestLinkSharedAddress(t *testing.T) {
	a, b := scene(storeA, "1001", "Garden Party", 600), scene(storeA, "1002", "Winter Walk", 800)
	a.URL, b.URL = storeA+"/bundle", storeA+"/bundle"
	c := one(a, b)
	if l := c.Link(video("", 0, a.URL)); l.Status != Uncertain || l.Reason != SeveralWorks || len(l.Works) != 2 {
		t.Errorf("address alone: %+v", l)
	}
	if l := c.Link(video("Winter Walk", 801, a.URL)); l.Status != Linked || l.Works[0] != 1 {
		t.Errorf("address and title: %+v", l)
	}
}

func TestWholeMinuteTolerance(t *testing.T) {
	scenes := []models.Scene{scene(storeA, "1", "Garden Party", 660), scene(storeA, "2", "Winter Walk", 1200), scene(storeB, "3", "Summer Rain", 661), scene(storeB, "4", "Spring Song", 1201)}
	c := one(scenes...)
	for title, want := range map[string]Status{"Garden Party": Linked, "Summer Rain": Uncertain} {
		for _, d := range []float64{602, 718} {
			if l := c.Link(video(title, d)); l.Status != want {
				t.Errorf("%s at %v: %+v", title, d, l)
			}
		}
	}
	if l := c.Link(video("Garden Party", 730)); l.Status != Uncertain {
		t.Errorf("more than a minute: %+v", l)
	}
}

func TestLinkSeveralFiles(t *testing.T) {
	c := one(scene(storeA, "1", "Garden Party", 611), scene(storeA, "2", "Winter Walk", 922))
	v := Video{Files: []File{{"garden party 4k.mp4", 610}, {"garden party.wmv", 612}}}
	if l := c.Link(v); l.Status != Linked || l.Works[0] != 0 {
		t.Errorf("two files of one work: %+v", l)
	}
	v.Files[1] = File{"winter walk.mp4", 922}
	if l := c.Link(v); l.Status != Uncertain || l.Reason != SeveralWorks {
		t.Errorf("files of two works: %+v", l)
	}
}

func TestHostileTitles(t *testing.T) {
	titles := []string{
		strings.Repeat("a", 1<<16), strings.Repeat("a b ", 1<<14), strings.Repeat("&amp;", 1<<13), strings.Repeat("!", 1<<16),
		strings.Repeat("e\u0301", 1<<13), strings.Repeat("hd ", 1<<14), "\xff\xfe broken \x00", "\u202e\u200f", "part", "part part part", "step", "-",
	}
	var scenes []models.Scene
	for i, s := range titles {
		scenes = append(scenes, scene(storeA, fmt.Sprint(i+100), s, 600))
	}
	scenes = append(scenes, models.Scene{}, models.Scene{URL: "://", StudioURL: "%zz"})
	c := one(scenes...)
	for _, s := range titles {
		c.Link(video(s, 600, s, "://", "%zz", "https://"))
		c.Link(file(s, 600))
	}
}

func TestURLs(t *testing.T) {
	for _, tc := range [][2]string{
		{"https://www.A.example/Video/12/", "http://a.example/video/12#top"},
		{"a.example/video/12", "https://a.example:443/video/12?utm_source=x&ref=y"},
		{"https://a.example/v?id=1&b=2", "https://a.example/v?b=2&amp;id=1"},
	} {
		if a, b := URLKey(tc[0]), URLKey(tc[1]); a != b || a == "" {
			t.Errorf("%q and %q: %q and %q", tc[0], tc[1], a, b)
		}
	}
	if URLKey("https://a.example/v?id=1") == URLKey("https://a.example/v?id=2") {
		t.Error("an id in the query was dropped")
	}
	if !IsMainPage("https://www.a.example/") || IsMainPage("https://a.example/jane") || IsMainPage("") {
		t.Error("IsMainPage")
	}
}

func TestCommonTitle(t *testing.T) {
	var scenes []models.Scene
	for i := range commonTitle + 10 {
		scenes = append(scenes, scene(storeA, fmt.Sprint(1000+i), "Custom", 0))
	}
	c := one(scenes...)
	if len(c.Works) != len(scenes) || !c.Works[0].Common {
		t.Fatalf("%d works, common %v", len(c.Works), c.Works[0].Common)
	}
	if l := c.Link(video("Custom", 100)); l.Status != Uncertain || l.Reason != SeveralWorks || len(l.Works) != commonTitle {
		t.Errorf("%+v", l)
	}
}

func TestScale(t *testing.T) {
	for name, title := range map[string]func(i int) string{
		"different titles": func(i int) string { return fmt.Sprintf("Garden Party Number %d", i/2) },
		"one title":        func(int) string { return "Garden Party Again" },
		"one short title":  func(int) string { return "Custom" },
	} {
		for _, known := range []int{0, 1} {
			scaletest.Linear(t, name, 1200, func(n int) func() {
				scenes := make([]models.Scene, n)
				videos := make([]Video, n)
				for i := range scenes {
					scenes[i] = scene([]string{storeA, storeB}[i%2], fmt.Sprint(100000+i), title(i), known*(60+i*7%9000))
					scenes[i].Performers = []string{"Jane Roe"}
					videos[i] = video(title(i), float64(60+i*7%9000))
				}
				return func() {
					c := Group(scenes, Options{})
					for i := range videos {
						c.Link(videos[i])
						if !c.Works[i%len(c.Works)].Common {
							c.Unsure(i % len(c.Works))
						}
					}
				}
			})
		}
	}
}

func TestNamedIn(t *testing.T) {
	c := one(scene("shop.test", "1", "Painting the step-Fence for Uncle", 600), scene("shop.test", "2", "Party", 601), scene("shop.test", "3", "Quiet Garden Evening", 0))
	for _, tc := range []struct {
		work    int
		name    string
		seconds float64
		want    bool
	}{
		{0, "Jane-Roe---Painting-the-step-Fence-for-Uncle-4xYz.mp4", 601, true},
		{0, "Jane-Roe---Painting-the-step-Fence-for-Uncle-4xYz.mp4", 700, false},
		{0, "Jane-Roe---Painting-the-step-Fence-for-Uncle-4xYz.mp4", 0, false},
		{0, "Jane-Roe---Painting-the-Shed-for-Uncle.mp4", 600, false},
		{1, "Garden Party with Friends.mp4", 601, false}, // one short word
		{2, "Quiet Garden Evening again.mp4", 600, false},
		{0, "", 600, false},
	} {
		if got := c.Works[tc.work].NamedIn([]string{NameKey(tc.name)}, tc.seconds); got != tc.want {
			t.Errorf("%s in %q at %v: %v", c.Works[tc.work].Title, tc.name, tc.seconds, got)
		}
	}
	c = one(scene("shop.test", "1", "Waiting for Step-Mommy", 300))
	if !c.Works[0].NamedIn([]string{NameKey("Jane - Waiting for Mommy x9.mp4")}, 300) {
		t.Error("the step prefix hides the title")
	}
}
