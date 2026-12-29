package torrentscene

import (
	"bytes"
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/names"
	"github.com/Anastylosis/FSS/internal/torrent"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
)

func kept(t *testing.T, torrents ...tor) []*torrent.Torrent {
	t.Helper()
	return stored(t, Merge(nil, load(t, torrents...).Torrents()))
}

// stored puts torrents into their stored form and back.
func stored(t *testing.T, list []*torrent.Torrent) []*torrent.Torrent {
	t.Helper()
	var out []*torrent.Torrent
	for _, one := range list {
		data, err := Encode(one)
		if err != nil {
			t.Fatal(err)
		}
		back, err := Decode(one.ID, data)
		if err != nil {
			t.Fatal(err)
		}
		again, err := Encode(back)
		if err != nil || string(again) != string(data) {
			t.Fatalf("%v:\n%s\n%s", err, data, again)
		}
		out = append(out, back)
	}
	return out
}

func titled(title string) *meta { return &meta{title: title} }

func shown(list []*torrent.Torrent) string {
	var out []string
	for _, k := range list {
		out = append(out, fmt.Sprintf("%s %q %t %d %v %+v", k.ID, k.Name, k.Pack, k.Created.Unix(), k.Files, k.Meta))
	}
	slices.Sort(out)
	return strings.Join(out, "\n")
}

func permutations(list []tor) [][]tor {
	if len(list) == 0 {
		return [][]tor{nil}
	}
	var out [][]tor
	for i := range list {
		rest := slices.Delete(slices.Clone(list), i, i+1)
		for _, p := range permutations(rest) {
			out = append(out, append([]tor{list[i]}, p...))
		}
	}
	return out
}

// libraries are sets of torrents that share videos in every way. Bodies let the
// torrents check the contents.
func libraries() map[string][]tor {
	at := func(year int) time.Time { return time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC) }
	one, two := body(1), body(2)
	single := func(folder, name string, m *meta) tor {
		return tor{name: folder, files: []file{{name: name, body: one}}, meta: m}
	}
	pack := func(name string, m *meta, first string) tor {
		return tor{name: name, meta: m, files: []file{{name: first, body: one}, {name: "07.mp4", body: two[:len(two)-1]}}}
	}
	made := func(t tor, when time.Time) tor { t.made = when; return t }
	right, wrong := titled("[Quillfeather] Hester Prynne - The Harbour Lantern Keeper"), titled("[Inkwell] The Wrong Thing Entirely")
	right.description, wrong.description = "Duration: 00:20:00", "Duration: 00:20:00"
	right.tags = []string{"hester.prynne", "lantern"}
	return map[string][]tor{
		"one":              {single("a", "v.mp4", right)},
		"singles":          {single("a", "v.mp4", right), single("b", "v.mp4", wrong)},
		"singles, renamed": {single("a", "v.mp4", right), single("b", "w.mp4", wrong)},
		"copies": {
			made(single("a", "v.mp4", right), at(2024)), made(single("a", "v.mp4", titled("[Quillfeather] An Edited Title")), at(2025)),
			made(single("a", "v.mp4", titled("[Quillfeather] Another Edited Title")), at(2025)), single("a", "v.mp4", nil),
		},
		"copies and another": {single("a", "v.mp4", right), single("a", "v.mp4", nil), single("b", "v.mp4", wrong)},
		"copies of a pack": {
			pack("p", packMeta(), goodName), pack("p", nil, goodName),
			made(pack("p", titled("Everything of Hester Prynne"), goodName), at(2025)),
		},
		"copies in another order": {
			{name: "p", meta: packMeta(), files: []file{{name: "Caf\u00e9 b.mp4", size: 7}, {name: goodName, size: 9}}},
			{name: "p", meta: packMeta(), files: []file{{name: goodName, size: 9}, {name: "Cafe\u0301 b.mp4", size: 7}}},
		},
		"agreeing packs":     {pack("a", packMeta(), goodName), pack("b", packMeta(), goodName)},
		"disagreeing packs":  {pack("a", packMeta(), goodName), pack("b", packMeta(), "[Inkwell] Roger Chilling - Something Else (2020-01-01).mp4")},
		"single in a pack":   {pack("a", packMeta(), "v.mp4"), single("b", "v.mp4", right)},
		"single, other name": {pack("a", packMeta(), goodName), single("b", "v.mp4", right)},
		"no metadata":        {single("a", goodName, nil), single("b", "07.mp4", nil)},
		"twice in a pack":    {{name: "p", meta: packMeta(), files: []file{{dir: "x", name: goodName, size: 3 * int64(len(one))}, {dir: "y", name: goodName, size: 3 * int64(len(one))}}}},
		"future":             {made(single("a", "Quillfeather - The Letter Of 2031-02-03.mp4", nil), at(2024))},
	}
}

// Whatever the order and however often torrents are added, what is stored is
// that of all of them at once.
func TestMergeLikeOneImport(t *testing.T) {
	for name, lib := range libraries() {
		t.Run(name, func(t *testing.T) {
			whole := shown(kept(t, lib...))
			if strings.Contains(whole, "MARKERLINK") || strings.Contains(whole, "MARKERTEXT") || strings.Contains(whole, "MARKERCOVER") {
				t.Errorf("stored text of a pack or a link:\n%s", whole)
			}
			for _, order := range permutations(lib) {
				for _, repeat := range []bool{false, true} {
					var list []*torrent.Torrent
					for i, one := range order {
						list = stored(t, Merge(list, load(t, one).Torrents()))
						if repeat {
							list = Merge(list, load(t, order[:i+1]...).Torrents())
						}
					}
					if got := shown(list); got != whole {
						t.Fatalf("repeat %v:\n got %s\nwant %s", repeat, got, whole)
					}
				}
			}
		})
	}
}

func TestCopiesOfOneTorrent(t *testing.T) {
	lib := libraries()["copies"]
	v := Video{Name: "v.mp4", Size: int64(len(body(1)))}
	full, m := lib[0], *lib[0].meta
	m.title = "[Quillfeather] Hester Prynne - An Edited Letter"
	full.meta, full.made = &m, day("2026-01-01")
	for _, tt := range []struct {
		name  string
		lib   []tor
		title string
	}{
		{"no metadata", []tor{lib[0], lib[3]}, "The Harbour Lantern Keeper"},
		{"a newer title alone", lib, "The Harbour Lantern Keeper"},
		{"as full and newer", []tor{lib[0], lib[1], full}, "An Edited Letter"},
		{"the same age", lib[1:], "An Edited Title"},
	} {
		for _, order := range permutations(tt.lib) {
			for how, r := range map[string]*Resolver{"files": New(load(t, order...), nil), "stored": NewWithStored(nil, kept(t, order...), nil)} {
				if out := resolve(t, r, v); out.Status != StatusMatched || out.Scene.Title != tt.title {
					t.Errorf("%s, %s: %+v", tt.name, how, out)
				}
			}
		}
	}
}

// splits calls f with every way to have each torrent as a file, stored or both.
func splits(lib []tor, f func(files, stored []tor)) {
	n := 1
	for range lib {
		n *= 3
	}
	for i := range n {
		var files, stored []tor
		for k, rest := 0, i; k < len(lib); k, rest = k+1, rest/3 {
			if rest%3 != 1 {
				files = append(files, lib[k])
			}
			if rest%3 != 0 {
				stored = append(stored, lib[k])
			}
		}
		f(files, stored)
	}
}

// Stored torrents answer as their files do. Only the contents of a video cannot
// be compared with them, so what the files know by a piece may differ.
func TestSplitAnswersLikeAllFiles(t *testing.T) {
	size := int64(len(body(1)))
	var videos []Video
	for _, name := range []string{"v.mp4", "w.mp4", goodName, "07.mp4", "x.mp4", "Hester Prynne The Harbour Lantern Keeper.mp4", "Quillfeather - The Letter Of 2031-02-03.mp4"} {
		for _, seconds := range []float64{0, 1200} {
			for _, size := range []int64{size, size - 1, 3 * size} {
				videos = append(videos, Video{Name: name, Size: size, DurationSec: seconds})
			}
			for _, seed := range []int64{1, 9} { // 9 is in no torrent
				opened := local(name, body(seed))
				opened.DurationSec = seconds
				videos = append(videos, opened)
			}
		}
	}
	known := names.New([]names.Person{{Name: "Hester Prynne", Aliases: []string{"Lady Scarlet"}}, {Name: "Pearl Prynne"}})
	for name, lib := range libraries() {
		t.Run(name, func(t *testing.T) {
			for _, k := range []*names.Matcher{nil, known} {
				all := New(load(t, lib...), k)
				want := make([]Outcome, len(videos))
				for i, v := range videos {
					want[i] = resolve(t, all, v)
				}
				splits(lib, func(files, stored []tor) {
					r := NewWithStored(load(t, files...), kept(t, stored...), k)
					for i, v := range videos {
						a, b := want[i], resolve(t, r, v)
						if sameAnswer(a, b) {
							continue
						}
						if v.Open != nil && allowed(a, b) {
							continue
						}
						t.Errorf("%d files, %d stored, %q %d %v, open %v:\n files %+v\n split %+v", len(files), len(stored), v.Name, v.Size, v.DurationSec, v.Open != nil, a, b)
					}
				})
			}
		})
	}
}

func sameAnswer(a, b Outcome) bool {
	return a.Status == b.Status && a.Method == b.Method && a.Pack == b.Pack && a.Reason == b.Reason && a.SiteStudio == b.SiteStudio &&
		reflect.DeepEqual(a.Scene, b.Scene) && slices.Equal(a.Possible, b.Possible) && slices.Equal(a.Ambiguous, b.Ambiguous)
}

// allowed lists how an answer may differ when a video can be opened and only
// some torrents can check it.
func allowed(files, split Outcome) bool {
	switch {
	case files.Status == StatusNone && split.Method == torrent.MethodSize:
		return true // nothing shows that the contents are others
	case files.Method == torrent.MethodPiece && split.Status == StatusUnverified:
		return true // nothing confirms the size
	case files.Method == torrent.MethodPiece && split.Method == torrent.MethodSize && split.Status == files.Status:
		return reflect.DeepEqual(files.Scene, split.Scene) // confirmed by length or name
	case files.Status == StatusAmbiguous && files.Method == torrent.MethodPiece && split.Method == torrent.MethodPiece:
		return true // a stored torrent with another file name cannot disagree
	case files.Method == torrent.MethodPiece && !files.Pack && split.Pack:
		return true // nor can it go before a pack
	}
	return false
}

// Contents decide only for the torrents that can check them, and a stored one
// with the same names need not have the same contents.
func TestStoredTorrentBesideCheckedFile(t *testing.T) {
	twin := func(seed int64, title string) tor {
		return tor{name: "f", files: []file{{name: "scene 01.mp4", body: body(seed)}}, meta: titled(title), made: day(fmt.Sprintf("202%d-01-01", 3+seed))}
	}
	right, wrong := twin(1, "[Quillfeather] The Right Letter"), twin(2, "[Inkwell] The Wrong Letter")
	for how, r := range map[string]*Resolver{
		"files":        New(load(t, right, wrong), nil),
		"wrong stored": NewWithStored(load(t, right), kept(t, wrong), nil),
		"right stored": NewWithStored(load(t, wrong), kept(t, right), nil),
		"stored":       NewWithStored(nil, kept(t, right, wrong), nil),
	} {
		if out := resolve(t, r, local("scene 01.mp4", body(1))); out.Status != StatusAmbiguous {
			t.Errorf("%s, by name: %+v", how, out)
		}
		out := resolve(t, r, local("renamed.mp4", body(1)))
		if how == "files" || how == "wrong stored" {
			if out.Status != StatusMatched || out.Method != torrent.MethodPiece || out.Scene.Title != "The Right Letter" {
				t.Errorf("%s, renamed: %+v", how, out)
			}
		} else if out.Status == StatusMatched {
			t.Errorf("%s, renamed: %+v", how, out)
		}
	}
	// A copy lends its text to the file that has the pieces.
	bareRight := right
	bareRight.meta = nil
	out := resolve(t, NewWithStored(load(t, bareRight), kept(t, right), nil), local("renamed.mp4", body(1)))
	if out.Status != StatusMatched || out.Method != torrent.MethodPiece || out.Scene.Title != "The Right Letter" {
		t.Errorf("stored text of a copy: %+v", out)
	}
}

// Random sets whose torrents share names and sizes but not always contents:
// files and stored copies agree, and what a piece confirms is right.
func TestStructuralTwins(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	fileNames := []string{"v.mp4", "w.mp4", goodName}
	bodies := map[int64][]byte{1: body(1), 2: body(2), 3: body(3)}
	var videos []Video
	seeds := map[int]int64{}
	for _, name := range append(slices.Clone(fileNames), "new.mp4") {
		videos = append(videos, Video{Name: name, Size: int64(len(bodies[1]))})
		for seed, b := range bodies {
			seeds[len(videos)] = seed
			videos = append(videos, local(name, b))
		}
	}
	for round := range 40 {
		var lib []tor
		holds := map[string]map[int64]bool{} // seeds by title
		for i := range 2 + rng.Intn(3) {
			seed := int64(1 + rng.Intn(2))
			title := fmt.Sprintf("The %s Letter", []string{"Harbour", "Lantern", "Market", "Garden"}[i])
			one := tor{name: "f", files: []file{{name: fileNames[rng.Intn(len(fileNames))], body: bodies[seed]}}, piece: pieceLength << rng.Intn(2)}
			if rng.Intn(4) > 0 {
				one.meta = titled("[Quillfeather] " + title)
			}
			if rng.Intn(3) == 0 {
				one.meta = &meta{description: "Duration: 00:20:00", tags: []string{"lantern"}}
			}
			if rng.Intn(4) == 0 {
				one.files = append(one.files, file{name: "07.mp4", body: bodies[2][:900]})
			}
			if rng.Intn(3) == 0 {
				one.made = day("2024-01-01")
			}
			if i > 0 && rng.Intn(4) == 0 { // a copy with another text
				made, m := one.made, one.meta
				one = lib[i-1]
				one.made, one.meta = made, m
				for s := range bodies {
					if bytes.Equal(one.files[0].body, bodies[s]) {
						seed = s
					}
				}
			}
			holds[title] = map[int64]bool{seed: true}
			lib = append(lib, one)
		}
		all := New(load(t, lib...), nil)
		want := make([]Outcome, len(videos))
		for i, v := range videos {
			want[i] = resolve(t, all, v)
		}
		splits(lib, func(files, stored []tor) {
			r := NewWithStored(load(t, files...), kept(t, stored...), nil)
			for i, v := range videos {
				got := resolve(t, r, v)
				if got.Method == torrent.MethodPiece && got.Status == StatusMatched && holds[got.Scene.Title] != nil && !holds[got.Scene.Title][seeds[i]] {
					t.Errorf("round %d, %q: the text of other contents: %+v", round, v.Name, got)
				}
				if !sameAnswer(want[i], got) && (v.Open == nil || !allowed(want[i], got)) {
					t.Errorf("round %d, %d files, %d stored, %q, open %v:\n files %+v\n split %+v", round, len(files), len(stored), v.Name, v.Open != nil, want[i], got)
				}
			}
		})
	}
}

// With several files, what the text rules find must not depend on where the
// text comes from, whatever the server knows.
func TestTextRulesOnStoredTorrents(t *testing.T) {
	known := names.New([]names.Person{{Name: "Hester Prynne", Aliases: []string{"Hester P"}}, {Name: "Pearl Prynne"}, {Name: "Lucky Star"}})
	fileNames := []string{
		"Hester Prynne - Letter.mp4", "Quillfeather - Letter.mp4", "[Quillfeather] Hester Prynne - Letter.mp4", "Hester Prynne - The Harbour Letter.mp4",
		"2024-03-03 Letter.mp4", "2027-06-03 The Harbour Letter.mp4", "The Harbour Letter 2024-03-03.mp4", "[Quillfeather] The Harbour Letter.mp4",
		"hesterprynne - the harbour letter.mp4", "Lucky Star - The Harbour Letter.mp4", "Letter.mp4", "0042.mp4",
	}
	metas := []*meta{
		nil, {title: "[Quillfeather] Hester Prynne pack", tags: []string{"hester.prynne", "blonde"}},
		{title: "[Quillfeather] The Harbour Letter with Hester Prynne"}, {title: "x", tags: []string{"hester"}},
		{description: "Duration: 20:00", tags: []string{"hester.prynne"}},
	}
	scene := func(id, title string) models.Scene {
		sc := bare(id, title)
		sc.Performers = []string{"Pearl Prynne"}
		return sc
	}
	dated := scene("3", "0042")
	dated.Date, dated.Duration = day("2020-01-01"), 3000
	scenes := NewStored([]models.Scene{scene("1", "Letter"), scene("2", "The Harbour Letter"), dated})
	for _, name := range fileNames {
		for i, m := range metas {
			for _, k := range []*names.Matcher{nil, known} {
				for _, made := range []time.Time{{}, day("2023-01-01")} {
					for _, extra := range []int{0, 1} {
						one := tor{name: "Hester Prynne files", files: []file{{name: name, size: 5000}}, meta: m, made: made}
						if extra > 0 {
							one.files = append(one.files, file{name: "other.mp4", size: 9})
						}
						files, saved := New(load(t, one), k), NewWithStored(nil, kept(t, one), k)
						for _, sec := range []float64{0, 1200} {
							v := Video{Name: name, Size: 5000, DurationSec: sec}
							a, b := resolve(t, files, v), resolve(t, saved, v)
							ja, jb := files.Join(scenes, v, a), saved.Join(scenes, v, b)
							if !sameAnswer(a, b) || !sameAnswer(ja, jb) || ja.Stored != jb.Stored || ja.StoredNote != jb.StoredNote {
								t.Errorf("%q, metadata %d, known %v, made %v, extra %d:\n files %+v\n saved %+v", name, i, k != nil, made, extra, ja, jb)
							}
						}
					}
				}
			}
		}
	}
}

// Names that only the server knows keep a scene of someone else out.
func TestKnownNamesContradictWithStoredTorrents(t *testing.T) {
	known := names.New([]names.Person{{Name: "Hester Prynne"}})
	list := kept(t, tor{files: []file{{name: "The Harbour Letter.mp4", size: 5000}}, meta: titled("[Quillfeather] The Harbour Letter with Hester Prynne")})
	sc := bare("1", "The Harbour Letter")
	sc.Performers = []string{"Pearl Chilling"}
	v := Video{Name: "The Harbour Letter.mp4", Size: 5000}
	r := NewWithStored(nil, list, known)
	if out := r.Join(NewStored([]models.Scene{sc}), v, resolve(t, r, v)); out.Stored != "" || out.StoredNote == "" {
		t.Errorf("got %+v", out)
	}
}

// The time per file of a pack must not grow with the pack. Compared with a
// smaller pack, so that a slow machine does not matter.
func TestLargePack(t *testing.T) {
	once := load(t, tor{name: "p", files: []file{{name: "a.mp4", size: 5}, {name: "b.mp4", size: 6}}, meta: packMeta()})
	r, one := New(once, nil), once.Torrents()[0]
	if first := r.keep(one); r.keep(one) != first {
		t.Error("a torrent is reduced for every question")
	}
	run := func(n int) time.Duration {
		files := make([]file, 0, n)
		for i := range n {
			files = append(files, file{dir: "d", name: fmt.Sprintf("Quillfeather - Hester Prynne - The Letter Number %d.mp4", i), size: int64(100_000 + i)})
		}
		set := load(t, tor{name: "p", files: files, meta: packMeta()})
		best := time.Duration(1 << 62)
		for range 2 {
			start := time.Now()
			for _, r := range []*Resolver{New(set, nil), NewWithStored(nil, Merge(nil, set.Torrents()), nil)} {
				for _, v := range set.Videos() {
					if out := resolve(t, r, Video{Name: v.Name, Size: v.Size}); out.Status != StatusMatched {
						t.Fatalf("got %+v", out)
					}
				}
			}
			best = min(best, time.Since(start))
		}
		return best
	}
	small, large := run(200), run(2000)
	t.Logf("200 files %v, 2000 files %v", small, large)
	if large > 40*small {
		t.Errorf("200 files take %v and 2000 take %v", small, large)
	}
}

func complete(t *testing.T, r *Resolver, v Video, scenes ...models.Scene) Outcome {
	t.Helper()
	out, err := r.Resolve(t.Context(), v)
	if err != nil {
		t.Fatal(err)
	}
	return r.Complete(NewStored(scenes), v, out)
}

func TestComplete(t *testing.T) {
	const name = "Hester Prynne - The Harbour Lantern Keeper.mp4"
	v := Video{Name: name, Size: 1000}
	of := func(title string) *Resolver {
		m := harbour()
		m.title = title
		return NewWithStored(nil, kept(t, tor{files: []file{{name: name, size: 1000}}, meta: m}), nil)
	}
	agrees := of("[Quillfeather] Hester Prynne - The Harbour Lantern Keeper (2026-04-16)")

	full := shop()
	today := match.BuildIndex([]models.Scene{full}).Match(v.Name, 0)
	if len(today.Scenes) != 1 {
		t.Fatalf("the fixture does not match: %+v", today)
	}
	plain := match.MergeScenes(today.Scenes, full.ScrapedAt)

	t.Run("nothing to fill", func(t *testing.T) {
		out := complete(t, agrees, v, full)
		if out.Status != StatusMatched || out.Method != "" || len(out.FromTorrent) != 0 || !reflect.DeepEqual(*out.Scene, plain) {
			t.Errorf("got %+v", out)
		}
	})
	t.Run("a gap", func(t *testing.T) {
		gap := full
		gap.Description = ""
		out := complete(t, agrees, v, gap)
		if out.Method != torrent.MethodExact || !reflect.DeepEqual(out.FromTorrent, map[string]bool{"details": true}) {
			t.Fatalf("got %+v", out)
		}
		if !strings.HasPrefix(out.Scene.Description, "Hester keeps") {
			t.Errorf("description = %q", out.Scene.Description)
		}
		got := *out.Scene
		got.Description, got.Sources = plain.Description, plain.Sources
		if !reflect.DeepEqual(got, plain) {
			t.Errorf("more than the gap changed:\n got %+v\nwant %+v", got, plain)
		}
	})
	t.Run("another scene", func(t *testing.T) {
		gap := full
		gap.Description = ""
		out := complete(t, of("[Inkwell] Roger Chilling - Something Else Entirely (2019-01-01)"), v, gap)
		if out.Status != StatusMatched || out.Method != "" || out.Scene.Description != "" {
			t.Errorf("a torrent that contradicts the scene is used: %+v", out)
		}
	})
	t.Run("no scene", func(t *testing.T) {
		out := complete(t, agrees, v)
		if out.Status != StatusMatched || out.Method != torrent.MethodExact || out.Scene.Title != "The Harbour Lantern Keeper" {
			t.Errorf("got %+v", out)
		}
	})
	t.Run("no torrent", func(t *testing.T) {
		if out := complete(t, agrees, Video{Name: "x.mp4", Size: 7}, full); out.Status != StatusNone {
			t.Errorf("got %+v", out)
		}
	})
}

// A poorer copy never takes anything away, whatever the order.
func TestCopiesFillEachOther(t *testing.T) {
	const story = "Description\nHester walks to the market and she reads the letter that was left there for her."
	with := func(m *meta, made string) tor {
		c := tor{files: []file{{name: "v.mp4", body: body(1)}}, meta: m}
		if made != "" {
			c.made = day(made)
		}
		return c
	}
	full := with(&meta{title: "[Quillfeather] The Harbour Letter", description: story, cover: "https://img.test/a.jpg", tags: []string{"lantern", "solo"}}, "2024-01-01")
	poor := map[string]tor{
		"bare": with(nil, "2026-01-01"), "tags": with(&meta{tags: []string{"blonde"}}, "2026-01-01"), "title": with(titled("[Quillfeather] The Edited Letter"), "2026-01-01"),
		"no description": with(&meta{title: full.meta.title, cover: full.meta.cover, tags: full.meta.tags}, "2026-01-01"), "useless title": with(titled("0042"), "2026-01-01"),
	}
	v := Video{Name: "v.mp4", Size: int64(len(body(1)))}
	want := resolve(t, New(load(t, full), nil), v)
	if want.Scene == nil || want.Scene.Description == "" || want.Scene.Thumbnail == "" {
		t.Fatalf("got %+v", want)
	}
	for name, p := range poor {
		for _, order := range permutations([]tor{full, p}) {
			list := kept(t, order[0])
			list = stored(t, Merge(list, load(t, order[1]).Torrents()))
			for how, r := range map[string]*Resolver{"stored": NewWithStored(nil, list, nil), "files": New(load(t, order...), nil), "both": NewWithStored(load(t, order[0]), kept(t, order[1]), nil)} {
				if got := resolve(t, r, v); !sameAnswer(got, want) {
					t.Errorf("%s, %s: %+v", name, how, got.Scene)
				}
			}
		}
	}
	// Neither has all of it.
	parts := []tor{poor["title"], with(&meta{description: story}, ""), with(&meta{cover: "https://img.test/a.jpg"}, "2025-01-01"), poor["tags"]}
	whole := shown(kept(t, parts...))
	for _, order := range permutations(parts) {
		var list []*torrent.Torrent
		for _, one := range order {
			list = stored(t, Merge(list, load(t, one).Torrents()))
		}
		sc := resolve(t, NewWithStored(nil, list, nil), v).Scene
		if shown(list) != whole || sc == nil || sc.Title != "The Edited Letter" || sc.Description == "" || sc.Thumbnail == "" || !slices.Equal(sc.Tags, []string{"blonde"}) {
			t.Fatalf("got %+v", sc)
		}
	}
}

func TestDecodeRefusesDamage(t *testing.T) {
	good, err := Encode(load(t, tor{files: []file{{name: "v.mp4", size: 5}}}).Torrents()[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decode("a", good); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{
		"", "null", "[]", "{}", `"x"`, `{"files":[`, `{"files":"x"}`, `{"files":[],"copies":[{}]}`, `{"files":[{"name":"q.mp4","size":5}]}`,
		`{"files":[{"name":"SECRETNAME","size":-5}],"copies":[{}]}`, `{"files":[{"name":"","size":5}],"copies":[{}]}`,
		`{"files":[{"name":"q.mp4","size":5}],"copies":[{"meta":"SECRETNAME"}]}`,
	} {
		if one, err := Decode("a", []byte(data)); err == nil || strings.Contains(err.Error(), "SECRETNAME") {
			t.Errorf("%s: %+v, %v", data, one, err)
		}
	}
}
