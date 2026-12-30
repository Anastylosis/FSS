package torrentscene

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/names"
	"github.com/Anastylosis/FSS/internal/scaletest"
	"github.com/Anastylosis/FSS/internal/torrent"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/nfo"
)

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

// shop is a stored scene with a value for every field, each other than harbour's.
func shop() models.Scene {
	return models.Scene{
		ID: "1", SiteID: "quillshop", StudioURL: "https://shop.test", URL: "https://shop.test/1",
		Title: "The Harbour Lantern Keeper", Description: "Short.", Date: day("2026-04-16"), Studio: "Quill Feather",
		Thumbnail: "https://shop.test/1.jpg", Performers: []string{"Hester Prynne", "Pearl Prynne"},
		Tags: []string{"Lantern"}, Categories: []string{"Harbour"}, Duration: 1867,
	}
}

// bare has only the fields every scene has.
func bare(id, title string) models.Scene {
	return models.Scene{ID: id, SiteID: "quillshop", StudioURL: "https://shop.test", URL: "https://shop.test/" + id, Title: title}
}

func join(t *testing.T, r *Resolver, v Video, scenes ...models.Scene) Outcome {
	t.Helper()
	out, err := r.Resolve(t.Context(), v)
	if err != nil {
		t.Fatal(err)
	}
	out = r.Join(NewStored(scenes), v, out)
	shown := fmt.Sprintf("%+v", out)
	if out.Scene != nil {
		shown += fmt.Sprintf("%+v", *out.Scene)
		xml, err := nfo.Marshal(nfo.FromMergedScene(*out.Scene))
		if err != nil {
			t.Error(err)
		}
		shown += string(xml)
	}
	if strings.Contains(shown, "MARKERKEY") || strings.Contains(shown, "MARKERPAGE") || strings.Contains(shown, "MARKERFILE") {
		t.Errorf("leak in %s", shown)
	}
	if (out.Status == StatusMatched) != (out.Scene != nil) || out.Reason == "" {
		t.Errorf("got %+v", out)
	}
	return out
}

func single(t *testing.T, name string, m *meta) (*Resolver, Video) {
	t.Helper()
	b := body(1)
	return New(load(t, tor{files: []file{{name: name, body: b}}, meta: m}), nil), local(name, b)
}

func filled(out Outcome) []string {
	var list []string
	for field := range out.FromTorrent {
		list = append(list, field)
	}
	slices.Sort(list)
	return list
}

func TestJoinPrefersTheStoredValue(t *testing.T) {
	r, v := single(t, singleName, harbour())
	out := join(t, r, v, shop())
	want(t, out, StatusMatched, torrent.MethodExact, reasonExact)
	m := match.MergeScenes([]models.Scene{shop()}, time.Time{})
	if !reflect.DeepEqual(*out.Scene, m) || len(out.FromTorrent) != 0 || out.Stored != StoredByTitle {
		t.Errorf("got %+v from %q, torrent gave %v", out.Scene, out.Stored, out.FromTorrent)
	}

	alone := resolve(t, r, v).Scene
	for field, tt := range map[string]struct {
		clear func(*models.Scene)
		got   func(match.MergedScene) any
		want  any
	}{
		"details":    {func(s *models.Scene) { s.Description = "" }, func(m match.MergedScene) any { return m.Description }, alone.Description},
		"date":       {func(s *models.Scene) { s.Date = time.Time{} }, func(m match.MergedScene) any { return m.Date }, alone.Date},
		"studio":     {func(s *models.Scene) { s.Studio = "" }, func(m match.MergedScene) any { return m.Studio }, alone.Studio},
		"cover":      {func(s *models.Scene) { s.Thumbnail = "" }, func(m match.MergedScene) any { return m.Thumbnail }, alone.Thumbnail},
		"performers": {func(s *models.Scene) { s.Performers = nil }, func(m match.MergedScene) any { return m.Performers }, alone.Performers},
		"tags":       {func(s *models.Scene) { s.Tags, s.Categories = nil, nil }, func(m match.MergedScene) any { return m.Tags }, alone.Tags},
	} {
		sc := shop()
		tt.clear(&sc)
		out := join(t, r, v, sc)
		if got := filled(out); !slices.Equal(got, []string{field}) || !reflect.DeepEqual(tt.got(*out.Scene), tt.want) {
			t.Errorf("%s: torrent gave %v, value %v", field, got, tt.got(*out.Scene))
		}
	}

	// Categories are written as tags, so they count as such.
	sc := shop()
	sc.Tags = nil
	if out := join(t, r, v, sc); len(out.Scene.Tags) != 0 || out.FromTorrent["tags"] {
		t.Errorf("tags = %v", out.Scene.Tags)
	}
	// The other shop's text is merged first, without a vote for the torrent.
	other := shop()
	other.ID, other.SiteID, other.Studio, other.Description = "2", "inkshop", "Quillfeather", "Shorter"
	out = join(t, r, v, shop(), other)
	if len(out.StoredScenes) != 2 || out.Scene.Studio != "Quill Feather" || out.Scene.Description != "Shorter" {
		t.Errorf("got %+v", out.Scene)
	}
}

func TestJoinByTitleNeedsAgreement(t *testing.T) {
	const title = "The Harbour Lantern Keeper"
	type change = func(*models.Scene)
	for name, tt := range map[string]struct {
		change change
		sec    float64
		ok     bool
	}{
		"title only":           {func(*models.Scene) {}, 0, false},
		"date":                 {func(s *models.Scene) { s.Date = day("2026-04-15") }, 0, true},
		"date, a day off":      {func(s *models.Scene) { s.Date = day("2026-04-14").Add(3 * time.Hour) }, 0, true},
		"date, three days off": {func(s *models.Scene) { s.Date = day("2026-04-18") }, 0, false},
		"performer":            {func(s *models.Scene) { s.Performers = []string{"hester  prynne"} }, 0, true},
		"other performer":      {func(s *models.Scene) { s.Performers = []string{"Pearl Prynne"} }, 0, false},
		"performer, other year": {func(s *models.Scene) {
			s.Performers, s.Date = []string{"Hester Prynne"}, day("2025-04-15")
		}, 0, false},
		"described length":  {func(s *models.Scene) { s.Duration = 1868 }, 0, true},
		"length":            {func(s *models.Scene) { s.Duration = 901 }, 902.4, true},
		"another length":    {func(s *models.Scene) { s.Duration = 901 }, 905, false},
		"rounded length":    {func(s *models.Scene) { s.Duration = 900 }, 940, true},
		"length, not title": {func(s *models.Scene) { s.Title, s.Duration = "The Harbour", 1867 }, 0, false},
		"length far off": {func(s *models.Scene) {
			s.Duration, s.Performers = 300, []string{"Hester Prynne"}
		}, 1867, false},
	} {
		t.Run(name, func(t *testing.T) {
			r, v := single(t, singleName, harbour())
			v.DurationSec = tt.sec
			sc := bare("1", title)
			tt.change(&sc)
			out := join(t, r, v, sc)
			if out.Status != StatusMatched || (out.Stored == StoredByTitle) != tt.ok || (len(out.Scene.URLs) == 1) != tt.ok {
				t.Errorf("stored = %q, scene = %+v", out.Stored, out.Scene)
			}
			if sc.Title == title && (out.StoredNote == "") != tt.ok {
				t.Errorf("note = %q", out.StoredNote)
			}
		})
	}
}

// A name that is only the words of the title says nothing new.
func TestJoinTitleThatIsAName(t *testing.T) {
	known := names.New([]names.Person{{Name: "Hester Prynne", Aliases: []string{"Miss Hester"}}, {Name: "Scarlet Thread"}})
	for name, tt := range map[string]struct {
		title, stored, performer string
		tags                     []string
		ok                       bool
	}{
		"only the name":      {"[Quillfeather] Hester Prynne", "Hester Prynne", "Hester Prynne", []string{"hester.prynne"}, false},
		"possible phrase":    {"[Quillfeather] The Scarlet Thread", "The Scarlet Thread", "Scarlet Thread", nil, false},
		"alias":              {"[Quillfeather] Hester Prynne - A Letter Home", "A Letter Home", "Miss Hester", []string{"hester.prynne"}, true},
		"unsure, confirmed":  {"[Quillfeather] Hester Prynne, Pearl Prynne - A Letter Home", "A Letter Home", "Pearl Prynne", []string{"hester.prynne"}, true},
		"name in both parts": {"[Quillfeather] Hester Prynne - Hester Prynne Writes Home", "Hester Prynne Writes Home", "Hester Prynne", []string{"hester.prynne"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			b := body(1)
			r := New(load(t, tor{files: []file{{name: "0042.mp4", body: b}}, meta: &meta{title: tt.title, tags: tt.tags}}), known)
			sc := bare("1", tt.stored)
			sc.Performers = []string{tt.performer}
			out := join(t, r, local("0042.mp4", b), sc)
			if (out.Stored != "") != tt.ok {
				t.Errorf("stored = %q, note = %q, performers %v, possible %v", out.Stored, out.StoredNote, out.Scene.Performers, out.Possible)
			}
			if tt.ok && (!slices.Equal(out.Scene.Performers, sc.Performers) || slices.Contains(out.Possible, tt.performer)) {
				t.Errorf("performers = %v, possible = %v", out.Scene.Performers, out.Possible)
			}
		})
	}
}

func TestJoinByFileName(t *testing.T) {
	const name = "The Harbour Lantern Keeper.mp4"
	r, v := single(t, name, harbour())
	out := join(t, r, v, bare("1", "The Harbour Lantern Keeper"))
	if out.Stored != StoredByFileName || out.StoredConfidence != match.MatchExact || !slices.Equal(filled(out), []string{"cover", "date", "details", "performers", "studio", "tags"}) {
		t.Errorf("got %+v", out)
	}

	// No torrent: the stored scene alone, as in a run without torrents.
	out = join(t, r, local(name, []byte("short")), shop())
	want(t, out, StatusMatched, "", reasonStoredName)
	if len(out.FromTorrent) != 0 || !reflect.DeepEqual(*out.Scene, match.MergeScenes([]models.Scene{shop()}, time.Time{})) {
		t.Errorf("got %+v", out)
	}
	out = join(t, r, local("other.mp4", body(9)), shop())
	want(t, out, StatusNone, "", reasonNone+reasonNoStored)

	// A torrent of the same size that nothing confirms gives no field.
	unproven := Video{Name: "Keeper - The Harbour Lantern Keeper.mp4", Size: v.Size}
	out = join(t, r, unproven, shop())
	want(t, out, StatusMatched, "", reasonStoredName+reasonStoredUnproven+reasonNoEvidence)
	if len(out.FromTorrent) != 0 {
		t.Errorf("got %+v", out)
	}
}

func TestJoinNeverPicksAmongStoredScenes(t *testing.T) {
	const title = "The Harbour Lantern Keeper"
	dated := func(id, date string) models.Scene {
		sc := bare(id, title)
		sc.Date = day(date)
		return sc
	}
	r, v := single(t, singleName, harbour())
	named, nv := single(t, title+".mp4", harbour())
	clash, cv := single(t, "Market Day.mp4", harbour())
	other := bare("3", "Market Day")
	other.Date = day("2026-04-15")
	for name, tt := range map[string]struct {
		r      *Resolver
		v      Video
		scenes []models.Scene
		reason string
	}{
		"by title, two agree":    {r, v, []models.Scene{dated("1", "2026-04-14"), dated("2", "2026-04-16")}, reasonStoredTitles},
		"by name, two agree":     {named, nv, []models.Scene{dated("1", "2026-04-14"), dated("2", "2026-04-16")}, reasonStoredNames},
		"name and title clash":   {clash, cv, []models.Scene{dated("1", "2026-04-15"), other}, reasonStoredClash},
		"by name, no torrent":    {r, local(title+".mp4", body(9)), []models.Scene{dated("1", "2026-04-15"), dated("2", "2020-04-15")}, reasonStoredNames},
		"by title, none agrees":  {r, v, []models.Scene{dated("1", "2021-04-15"), dated("2", "2020-04-15")}, ""},
		"by title, one scene, 2": {r, v, []models.Scene{dated("1", "2026-04-15"), dated("2", "2026-04-15")}, ""},
	} {
		out := join(t, tt.r, tt.v, tt.scenes...)
		if tt.reason == "" {
			if out.Status != StatusMatched {
				t.Errorf("%s: got %+v", name, out)
			}
			continue
		}
		if out.Status != StatusAmbiguous || out.Reason != tt.reason || out.Candidates != 2 || out.Scene != nil {
			t.Errorf("%s: got %+v", name, out)
		}
	}
}

func TestJoinPacks(t *testing.T) {
	b, c := body(1), body(2)
	const good, poor = "[Quillfeather] Hester Prynne - A Letter Home (2023-01-09).mp4", "Old Mill Walk.mp4"
	pack := tor{name: "MARKERPACK", files: []file{{name: good, body: b}, {name: poor, body: c}}, meta: packMeta()}
	r := New(load(t, pack), nil)

	// The file name says too little, but a stored scene fits it.
	out := join(t, r, local(poor, c), bare("1", "Old Mill Walk"))
	want(t, out, StatusMatched, torrent.MethodExact, reasonExact)
	if !out.Pack || len(out.FromTorrent) != 0 || out.Scene.Title != "Old Mill Walk" || out.Scene.Studio != "" {
		t.Errorf("got %+v", out.Scene)
	}
	// Renamed: the title in the pack finds it, if the length agrees.
	v := local("x.mp4", c)
	sc := bare("1", "Old Mill Walk")
	sc.Duration = 601
	want(t, join(t, r, v, sc), StatusPack, torrent.MethodPiece, reasonPack)
	v.DurationSec = 600
	if out := join(t, r, v, sc); out.Stored != StoredByTitle || len(out.FromTorrent) != 0 {
		t.Errorf("got %+v", out)
	}
	// What the file name says completes the stored scene; the pack's own text never does.
	sc = bare("2", "A Letter Home")
	sc.Performers = []string{"Hester Prynne"}
	out = join(t, r, local(good, b), sc)
	if got := filled(out); !slices.Equal(got, []string{"date", "studio"}) || strings.Contains(fmt.Sprintf("%+v", *out.Scene), "MARKER") {
		t.Errorf("filled %v in %+v", got, out.Scene)
	}

	// Packs that disagree about the file do not matter, as the store has it.
	other := tor{name: "other", files: []file{{name: "[Inkwell] Pearl Prynne - Old Mill Walk.mp4", body: c}, {name: "b.mp4", body: body(3)}}, meta: packMeta()}
	third := tor{name: "third", files: []file{{name: "[Marsh] Old Mill Walk (2020-01-02).mp4", body: c}, {name: "c.mp4", body: body(4)}}, meta: packMeta()}
	r = New(load(t, other, third), nil)
	want(t, resolve(t, r, local("Old Mill Walk.mp4", c)), StatusAmbiguous, torrent.MethodPiece, reasonPacksDisagree)
	out = join(t, r, local("Old Mill Walk.mp4", c), bare("1", "Old Mill Walk"))
	if out.Status != StatusMatched || len(out.FromTorrent) != 0 || out.Reason != reasonPiece {
		t.Errorf("got %+v", out)
	}
	// Two single-video torrents still do.
	one := tor{name: "one", files: []file{{name: poor, body: c}}, meta: &meta{title: "[Quillfeather] One Side of It"}}
	two := tor{files: []file{{name: poor, body: c}}, meta: &meta{title: "[Quillfeather] Another Side of It"}}
	r = New(load(t, one, two), nil)
	want(t, join(t, r, local(poor, c), bare("1", "Old Mill Walk")), StatusAmbiguous, torrent.MethodExact, reasonSingles)
}

func TestJoinWithoutStoredScenesChangesNothing(t *testing.T) {
	r, v := single(t, singleName, harbour())
	out := resolve(t, r, v)
	if got := r.Join(nil, v, out); !reflect.DeepEqual(got, out) {
		t.Errorf("got %+v, want %+v", got, out)
	}
}

// Tags that are a stored performer's name are not tags.
func TestJoinDropsPerformerTags(t *testing.T) {
	r, v := single(t, singleName, harbour())
	sc := bare("1", "The Harbour Lantern Keeper")
	sc.Date, sc.Performers = day("2026-04-15"), []string{"Hester Prynne", "Blonde"}
	if out := join(t, r, v, sc); !out.FromTorrent["tags"] || slices.Contains(out.Scene.Tags, "blonde") {
		t.Errorf("tags = %v", out.Scene.Tags)
	}
}

// The rule of a run whose torrent certainly has the file. The lengths are those
// of the video, 900.4 s unless given.
func TestJoinRule(t *testing.T) {
	const title = "The Harbour Lantern Keeper"
	hester, pearl := []string{"Hester Prynne"}, []string{"Pearl Prynne"}
	type sc = models.Scene
	for name, tt := range map[string]struct {
		title  string // of the torrent, after the performer
		sec    float64
		scenes []sc
		used   string // the IDs of the stored scenes that go in
		note   string // part of it
		date   string
	}{
		"bare":                             {scenes: []sc{{}}, used: "1"},
		"date":                             {scenes: []sc{{Date: day("2019-01-01")}}, note: "another date"},
		"performers":                       {scenes: []sc{{Performers: pearl}}, note: "other performers"},
		"length":                           {scenes: []sc{{Duration: 905}}, note: "another length"},
		"date, length agrees":              {scenes: []sc{{Date: day("2019-01-01"), Duration: 901}}, note: "another date"},
		"date, performer agrees":           {scenes: []sc{{Date: day("2019-01-01"), Performers: hester}}, note: "another date"},
		"performers, length agrees":        {scenes: []sc{{Performers: pearl, Duration: 901}}, note: "other performers"},
		"performers, date agrees":          {scenes: []sc{{Performers: pearl, Date: day("2026-04-15")}}, note: "other performers"},
		"performers, date, length agrees":  {scenes: []sc{{Performers: pearl, Date: day("2019-01-01"), Duration: 901}}, note: "another date, other performers"},
		"length, date and performer agree": {scenes: []sc{{Performers: hester, Date: day("2026-04-15"), Duration: 905}}, note: "another length"},
		"all differ":                       {scenes: []sc{{Performers: pearl, Date: day("2019-01-01"), Duration: 300}}, note: "another length, another date, other performers"},

		"released again":                     {scenes: []sc{{Performers: hester, Date: day("2019-01-01"), Duration: 901}}, used: "1", date: "2026-04-15"},
		"released again, minutes":            {sec: 960, scenes: []sc{{Performers: hester, Date: day("2019-01-01"), Duration: 960}}, note: "another date"},
		"released again, both known":         {scenes: []sc{{Performers: hester, Date: day("2019-01-01"), Duration: 901}, {Date: day("2026-04-14")}}, used: "1 2", date: "2026-04-14"},
		"released again, no performer named": {scenes: []sc{{Date: day("2019-01-01"), Duration: 901}}, note: "another date"},

		"whole minutes":                    {sec: 940, scenes: []sc{{Duration: 900}}, used: "1"},
		"whole minutes, too far":           {sec: 961, scenes: []sc{{Duration: 900}}, note: "another length"},
		"whole minutes, other scene":       {sec: 955, scenes: []sc{{Performers: pearl, Date: day("2019-01-01"), Duration: 900}}, note: "another date, other performers"},
		"described length":                 {sec: -1, scenes: []sc{{Duration: 1868}}, used: "1"},
		"not the described length":         {sec: -1, scenes: []sc{{Duration: 1872}}, note: "another length"},
		"real length before the described": {scenes: []sc{{Duration: 1867}}, note: "another length"},

		"contradicted beside a bare one":       {scenes: []sc{{Performers: pearl, Date: day("2019-01-01")}, {}}, used: "2"},
		"agreeing beside a contradicted one":   {scenes: []sc{{Performers: pearl}, {Performers: hester, Date: day("2026-04-15")}}, used: "2"},
		"agreeing beside a bare one":           {scenes: []sc{{}, {Date: day("2026-04-15")}}, used: "2"},
		"yearly, one fits":                     {scenes: []sc{{Performers: hester, Date: day("2025-04-15")}, {Performers: hester, Date: day("2026-04-15")}}, used: "2"},
		"yearly, none fits":                    {scenes: []sc{{Performers: hester, Date: day("2025-04-15")}, {Performers: hester, Date: day("2024-04-15")}}, note: "another date"},
		"part one for part two":                {title: title + " Part Two", scenes: []sc{{Performers: hester}}, note: notePart},
		"part one for part two, date":          {title: title + " Part Two", scenes: []sc{{Performers: hester, Date: day("2025-04-15")}}, note: "another date"},
		"part one for part two, same day":      {title: title + " Part Two", scenes: []sc{{Performers: hester, Date: day("2026-04-15")}}, note: notePart},
		"part one for part two, same length":   {title: title + " Part Two", scenes: []sc{{Duration: 901}}, used: "1"},
		"titled as the performer":              {scenes: []sc{{Title: "Hester Prynne", Performers: hester}}, note: notePart},
		"titled as the performer, same length": {scenes: []sc{{Title: "Hester Prynne", Duration: 901}}, used: "1"},
	} {
		for _, way := range []string{"file name", "title"} {
			t.Run(name+"/"+way, func(t *testing.T) {
				full := title
				if tt.title != "" {
					full = tt.title
				}
				m := harbour()
				m.title = "[Quillfeather] Hester Prynne - " + full + " (2026-04-15)"
				file := full + ".mp4"
				if tt.scenes[0].Title != "" {
					file = tt.scenes[0].Title + " Lantern.mp4"
				}
				if way == "title" {
					file = "0042.mp4"
				}
				r, v := single(t, file, m)
				v.DurationSec = max(tt.sec, 0)
				if tt.sec == 0 {
					v.DurationSec = 900.4
				}
				var scenes []sc
				for i, s := range tt.scenes {
					id := fmt.Sprint(i + 1)
					s.ID, s.SiteID, s.StudioURL, s.URL = id, "shop"+id, "https://shop.test", "https://shop.test/"+id
					if s.Title == "" {
						s.Title = title
					}
					scenes = append(scenes, s)
				}
				used, note := tt.used, tt.note
				if way == "title" {
					switch {
					case tt.title != "" || tt.scenes[0].Title != "":
						used, note = "", "" // never found
					case name == "bare" || name == "contradicted beside a bare one":
						used, note = "", noteTitleOnly
						if name != "bare" {
							note = "another date"
						}
					}
				}
				out := join(t, r, v, scenes...)
				var ids []string
				for _, s := range out.StoredScenes {
					ids = append(ids, s.ID)
				}
				if got := strings.Join(ids, " "); out.Status != StatusMatched || got != used || (out.Stored != "") != (used != "") {
					t.Errorf("used %q, want %q; note %q", got, used, out.StoredNote)
				}
				if used != "" && out.StoredNote != "" || !strings.Contains(out.StoredNote, note) || used == "" && note == "" && out.StoredNote != "" {
					t.Errorf("note = %q, want %q", out.StoredNote, note)
				}
				if tt.date != "" && !out.Scene.Date.Equal(day(tt.date)) {
					t.Errorf("date = %v", out.Scene.Date)
				}
				if used == "" && !out.FromTorrent["title"] {
					t.Errorf("the torrent was not used alone: %v", out.FromTorrent)
				}
			})
		}
	}
}

// A title that is all of the file name, but no more than a name.
func TestJoinFileNameThatIsAName(t *testing.T) {
	r, v := single(t, "Hester Prynne.mp4", harbour())
	sc := bare("1", "Hester Prynne")
	sc.Performers = []string{"Hester Prynne"}
	if out := join(t, r, v, sc); out.Stored != "" || out.StoredNote != noteNames {
		t.Errorf("stored = %q, note = %q", out.Stored, out.StoredNote)
	}
	sc.Date = day("2026-04-15")
	if out := join(t, r, v, sc); out.Stored != StoredByFileName {
		t.Errorf("note = %q", out.StoredNote)
	}
}

// Without a torrent a file name decides alone, as in a run without torrents.
func TestJoinWithoutATorrentKeepsTheMatcher(t *testing.T) {
	r, v := single(t, singleName, harbour())
	sc := bare("1", "The Harbour Lantern Keeper")
	sc.Performers, sc.Date = []string{"Pearl Prynne"}, day("2019-01-01")
	for _, video := range []Video{local("The Harbour Lantern Keeper Part Two.mp4", body(9)), {Name: "The Harbour Lantern Keeper Part Two.mp4", Size: v.Size}} {
		if out := join(t, r, video, sc); out.Stored != StoredByFileName || out.StoredConfidence != match.MatchSubstring {
			t.Errorf("got %+v", out)
		}
	}
}

func TestJoinManyScenesOfOneTitle(t *testing.T) {
	const title = "The Harbour Lantern Keeper"
	for name, change := range map[string]func(i int, sc *models.Scene){
		"bare":             func(int, *models.Scene) {},
		"other performers": func(i int, sc *models.Scene) { sc.Performers = []string{fmt.Sprintf("Pearl Prynne %d", i)} },
		"shared performer": func(_ int, sc *models.Scene) { sc.Performers = []string{"Hester Prynne"} },
		"other dates":      func(i int, sc *models.Scene) { sc.Date = day("2000-01-01").AddDate(0, 0, i) },
		"other lengths":    func(i int, sc *models.Scene) { sc.Duration = 1700 + i%300 },
		"one day, other performers": func(i int, sc *models.Scene) {
			sc.Date, sc.Duration, sc.Performers = day("2024-03-02"), 1801, []string{fmt.Sprintf("Pearl Prynne %d", i)}
		},
		"length and person": func(i int, sc *models.Scene) { sc.Duration, sc.Performers = 1700+i%300, []string{"Hester Prynne"} },
	} {
		for _, file := range []string{singleName, title + ".mp4"} {
			r, v := single(t, file, harbour())
			v.DurationSec = 1801
			out := resolve(t, r, v)
			scaletest.Linear(t, name+", "+file, 600, func(n int) func() {
				var scenes []models.Scene
				for i := range n {
					sc := bare(fmt.Sprint(i), title)
					change(i, &sc)
					scenes = append(scenes, sc)
				}
				stored := NewStored(scenes)
				return func() { r.Join(stored, v, out) }
			})
		}
	}
}
