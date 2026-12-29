package torrentscene

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/torrent"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
)

func records(t *testing.T, torrents ...tor) []Record {
	t.Helper()
	list, err := Records(t.Context(), load(t, torrents...))
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range list {
		if strings.Contains(fmt.Sprintf("%+v", rec), "MARKER") {
			t.Errorf("leak in %+v", rec)
		}
	}
	return list
}

// merged imports the torrents one after the other.
func merged(t *testing.T, torrents ...tor) []Record {
	t.Helper()
	kept := map[string]Record{}
	var order []string
	for _, one := range torrents {
		for _, rec := range records(t, one) {
			k := fmt.Sprint(rec.Name, rec.Size)
			if old, ok := kept[k]; ok {
				rec = old.Update(rec)
			} else {
				order = append(order, k)
			}
			kept[k] = rec
		}
	}
	slices.Sort(order)
	var list []Record
	for _, k := range order {
		list = append(list, kept[k])
	}
	return list
}

func titled(title string) *meta { return &meta{title: title} }

// libraries are sets of torrents that share videos in every way.
func libraries() map[string][]tor {
	pack := func(name string, files ...file) tor { return tor{name: name, meta: packMeta(), files: files} }
	single := func(folder, title string) tor {
		return tor{name: folder, files: []file{{name: "v.mp4", size: 1000}}, meta: titled(title)}
	}
	good, poor := file{name: goodName, size: 2000}, file{name: "07.mp4", size: 3000}
	return map[string][]tor{
		"one":                 {single("a", "[Quillfeather] Hester Prynne - The Letter")},
		"singles":             {single("a", "[Quillfeather] The Letter"), single("b", "[Inkwell] Another Thing")},
		"three singles":       {single("a", "[Quillfeather] The Letter"), single("b", "[Inkwell] Another Thing"), single("c", "[Inkwell] A Third Thing")},
		"agreeing packs":      {pack("a", good, poor), pack("b", good, poor)},
		"agreeing, same size": {pack("a", good, file{name: "x.mp4", size: 2000}), pack("b", good, file{name: "09.mp4", size: 9000})},
		"single in a pack":    {pack("a", good, poor), {files: []file{good}, meta: harbour()}, pack("b", good, file{name: "09.mp4", size: 9000})},
		"no metadata":         {{files: []file{good}}, {files: []file{poor}}},
		"with and without":    {{files: []file{good}}, {name: "b", files: []file{good}, meta: harbour()}},
	}
}

// Whatever the order and however often torrents are imported, the records are
// those of all the torrents together.
func TestRecordsMergeLikeOneImport(t *testing.T) {
	for name, lib := range libraries() {
		t.Run(name, func(t *testing.T) {
			whole := records(t, lib...)
			backward := slices.Clone(lib)
			slices.Reverse(backward)
			for how, got := range map[string][]Record{
				"in order": merged(t, lib...), "backward": merged(t, backward...), "twice": merged(t, slices.Concat(lib, lib)...),
			} {
				if len(got) != len(whole) {
					t.Fatalf("%s: %d records, want %d", how, len(got), len(whole))
				}
				for _, w := range whole {
					i := slices.IndexFunc(got, func(r Record) bool { return r.Name == w.Name && r.Size == w.Size })
					if i < 0 || !got[i].Equal(w) {
						t.Errorf("%s:\n got %+v\nwant %+v", how, got, w)
					}
				}
			}
			for _, w := range whole {
				if again := w.Update(w); !again.Equal(w) {
					t.Errorf("the same again changes %+v to %+v", w, again)
				}
			}
		})
	}
}

// A record answers as its torrents do for a video that cannot be opened.
func TestSavedAnswersLikeTheTorrents(t *testing.T) {
	videos := []Video{
		{Name: "v.mp4", Size: 1000}, {Name: goodName, Size: 2000}, {Name: "07.mp4", Size: 3000},
		{Name: "x.mp4", Size: 1000}, {Name: "x.mp4", Size: 2000, DurationSec: 1867}, {Name: "x.mp4", Size: 4},
		{Name: "Hester Prynne Lantern At Midnight.mp4", Size: 2000}, {Name: "Hester Prynne The Harbour Lantern Keeper.mp4", Size: 2000},
	}
	for name, lib := range libraries() {
		t.Run(name, func(t *testing.T) {
			files := New(load(t, lib...), nil)
			saved := New(nil, nil).WithSaved(NewSaved(records(t, lib...)))
			for _, v := range videos {
				a, b := resolve(t, files, v), resolve(t, saved, v)
				if a.Status != b.Status || a.Method != b.Method || !reflect.DeepEqual(a.Scene, b.Scene) || a.SiteStudio != b.SiteStudio {
					t.Errorf("%s, %d:\n files %+v\n saved %+v", v.Name, v.Size, a, b)
				}
			}
		})
	}
}

func TestFilesGoBeforeSaved(t *testing.T) {
	old := NewSaved(records(t,
		tor{files: []file{{name: "a.mp4", size: 1000}}, meta: titled("[Quillfeather] The Stored Letter")},
		tor{files: []file{{name: "b.mp4", size: 2000}}, meta: titled("[Quillfeather] The Stored Lantern")},
	))
	r := New(load(t,
		tor{files: []file{{name: "a.mp4", size: 1000}}, meta: titled("[Quillfeather] The Fresh Letter")},
		tor{files: []file{{name: "c.mp4", size: 2000}}, meta: titled("[Quillfeather] The Fresh Lantern")},
	), nil).WithSaved(old)
	for name, tt := range map[string]struct {
		size  int64
		title string
	}{"a.mp4": {1000, "The Fresh Letter"}, "b.mp4": {2000, "The Stored Lantern"}, "c.mp4": {2000, "The Fresh Lantern"}} {
		out := resolve(t, r, Video{Name: name, Size: tt.size})
		if out.Scene == nil || out.Scene.Title != tt.title {
			t.Errorf("%s: %+v", name, out)
		}
	}
}

func TestUnknownStatusIsAmbiguous(t *testing.T) {
	r := New(nil, nil).WithSaved(NewSaved([]Record{{Name: "a.mp4", Size: 1, Status: "later"}}))
	want(t, resolve(t, r, Video{Name: "a.mp4", Size: 1}), StatusAmbiguous, torrent.MethodExact, reasonDisagree)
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
		return New(nil, nil).WithSaved(NewSaved(records(t, tor{files: []file{{name: name, size: 1000}}, meta: m})))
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
