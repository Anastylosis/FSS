package torrentscene

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/names"
	"github.com/Anastylosis/FSS/internal/torrent"
	"github.com/Anastylosis/FSS/internal/torrentmeta"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/nfo"
)

// The builders below write bencode. Keys of a dict must be given in order.

func str(s string) string { return fmt.Sprintf("%d:%s", len(s), s) }
func num(n int64) string  { return fmt.Sprintf("i%de", n) }

func dict(pairs ...string) string {
	var b strings.Builder
	b.WriteByte('d')
	for i := 0; i < len(pairs); i += 2 {
		b.WriteString(str(pairs[i]) + pairs[i+1])
	}
	return b.String() + "e"
}

type file struct {
	dir, name string
	size      int64  // used when body is nil
	body      []byte // gives the torrent piece hashes
}

type meta struct {
	title, description, cover string
	tags                      []string
}

type tor struct {
	name  string // of the folder; a torrent without it is a single file
	files []file
	meta  *meta
	made  time.Time
	piece int // length, else pieceLength
}

const pieceLength = 1 << 10

func (t tor) encode() string {
	var all []byte
	var list strings.Builder
	for _, f := range t.files {
		size := f.size
		if f.body != nil {
			size = int64(len(f.body))
			all = append(all, f.body...)
		}
		list.WriteString(dict("length", num(size), "path", "l"+str(f.dir)+str(f.name)+"e"))
	}
	name := t.name
	if name == "" {
		name = t.files[0].name
	}
	info := []string{"files", "l" + list.String() + "e", "name", str(name)}
	if all != nil {
		var sums []byte
		length := cmp.Or(t.piece, pieceLength)
		for part := range slices.Chunk(all, length) {
			sum := sha1.Sum(part)
			sums = append(sums, sum[:]...)
		}
		info = append(info, "piece length", num(int64(length)), "pieces", str(string(sums)))
	}
	top := []string{"announce", str("https://tracker.test/MARKERKEY/announce"), "comment", str("https://tracker.test/MARKERPAGE")}
	if !t.made.IsZero() {
		top = append(top, "creation date", num(t.made.Unix()))
	}
	top = append(top, "info", dict(info...))
	if t.meta != nil {
		var tags strings.Builder
		for _, tag := range t.meta.tags {
			tags.WriteString(str(tag))
		}
		top = append(top, "metadata", dict("cover url", str(t.meta.cover), "description", str(t.meta.description),
			"taglist", "l"+tags.String()+"e", "title", str(t.meta.title)))
	}
	return dict(top...)
}

func load(t *testing.T, torrents ...tor) *torrent.Set {
	t.Helper()
	dir := t.TempDir()
	for i, tr := range torrents {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("MARKERFILE%d.torrent", i)), []byte(tr.encode()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	set, problems, err := torrent.Load(t.Context(), []string{dir})
	if err != nil || len(problems) > 0 {
		t.Fatalf("Load: %v, problems %v", err, problems)
	}
	return set
}

func body(seed int64) []byte {
	b := make([]byte, 5*pieceLength)
	_, _ = rand.New(rand.NewSource(seed)).Read(b)
	return b
}

type nopCloser struct{ *bytes.Reader }

func (nopCloser) Close() error { return nil }

func opener(b []byte) func() (io.ReadSeekCloser, error) {
	return func() (io.ReadSeekCloser, error) { return nopCloser{bytes.NewReader(b)}, nil }
}

func local(name string, b []byte) Video {
	return Video{Name: name, Size: int64(len(b)), Open: opener(b)}
}

func resolve(t *testing.T, r *Resolver, v Video) Outcome {
	t.Helper()
	out, err := r.Resolve(t.Context(), v)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	check(t, out)
	return out
}

// check tests what holds for every outcome.
func check(t *testing.T, out Outcome) {
	t.Helper()
	if out.Reason == "" {
		t.Error("no reason")
	}
	if (out.Status == StatusMatched) != (out.Scene != nil) || (out.Scene == nil) != (out.FromTorrent == nil) {
		t.Errorf("status %q with scene %v and fields %v", out.Status, out.Scene, out.FromTorrent)
	}
	shown := fmt.Sprintf("%+v", out)
	if out.Scene == nil {
		if strings.Contains(shown, "MARKER") {
			t.Errorf("leak in %s", shown)
		}
		return
	}
	m := *out.Scene
	shown += fmt.Sprintf("%+v", m)
	if xml, err := nfo.Marshal(nfo.FromMergedScene(m)); err != nil {
		t.Error(err)
	} else {
		shown += string(xml)
	}
	if strings.Contains(shown, "MARKER") {
		t.Errorf("leak in %s", shown)
	}
	want := map[string]bool{}
	for field, set := range map[string]bool{
		"title": m.Title != "", "details": m.Description != "", "date": !m.Date.IsZero(), "tags": len(m.Tags) > 0,
		"performers": len(m.Performers) > 0, "studio": m.Studio != "", "cover": m.Thumbnail != "",
	} {
		if set {
			want[field] = true
		}
	}
	if !maps.Equal(out.FromTorrent, want) || len(want) == 0 {
		t.Errorf("FromTorrent %v, want %v", out.FromTorrent, want)
	}
	rest := m
	rest.Title, rest.Description, rest.Studio, rest.Thumbnail = "", "", "", ""
	rest.Date, rest.Tags, rest.Performers = time.Time{}, nil, nil
	if !reflect.DeepEqual(rest, match.MergedScene{}) {
		t.Errorf("other fields are set: %+v", rest)
	}
}

func want(t *testing.T, out Outcome, s Status, m torrent.Method, reason string) {
	t.Helper()
	if out.Status != s || out.Method != m || out.Reason != reason {
		t.Errorf("got %q %q %q, want %q %q %q", out.Status, out.Method, out.Reason, s, m, reason)
	}
}

func wantScene(t *testing.T, out Outcome, title, studio, date string, performers ...string) {
	t.Helper()
	if out.Scene == nil {
		t.Fatalf("no scene: %+v", out)
	}
	got := ""
	if !out.Scene.Date.IsZero() {
		got = out.Scene.Date.Format(time.DateOnly)
	}
	if out.Scene.Title != title || out.Scene.Studio != studio || got != date || !slices.Equal(out.Scene.Performers, performers) {
		t.Errorf("got %q %q %q %q, want %q %q %q %q",
			out.Scene.Title, out.Scene.Studio, got, out.Scene.Performers, title, studio, date, performers)
	}
}

const singleName = "harbour.mp4"

func harbour() *meta {
	return &meta{
		title:       "[Quillfeather] Hester Prynne - The Harbour Lantern Keeper (2026-04-15) [1080p]",
		description: "Description\nHester keeps the lantern burning until the last boat comes home.\n[url=https://tracker.test/MARKERLINK]more[/url]\nDuration: 00:31:07",
		cover:       "https://images.test/harbour.jpg",
		tags:        []string{"hester.prynne", "big.hat", "blonde"},
	}
}

func packMeta() *meta {
	return &meta{
		title:       "[Quillfeather] MARKERTITLE Hester Prynne 12 Videos (2026-01-02)",
		description: "Description\nMARKERTEXT is a long line about everything in this pack.\nDuration: 00:31:07",
		cover:       "https://images.test/MARKERCOVER.jpg",
		tags:        []string{"hester.prynne", "roger.chilling", "MARKERTAG", "blonde"},
	}
}

func TestSingle(t *testing.T) {
	b := body(1)
	r := New(load(t, tor{files: []file{{name: singleName, body: b}}, meta: harbour()}), nil)
	for name, tt := range map[string]struct {
		video  Video
		method torrent.Method
		reason string
	}{
		"exact":           {local(singleName, b), torrent.MethodExact, reasonExact},
		"exact, unopened": {Video{Name: singleName, Size: int64(len(b))}, torrent.MethodExact, reasonExact},
		"piece":           {local("x.mp4", b), torrent.MethodPiece, reasonPiece},
	} {
		t.Run(name, func(t *testing.T) {
			out := resolve(t, r, tt.video)
			want(t, out, StatusMatched, tt.method, tt.reason)
			wantScene(t, out, "The Harbour Lantern Keeper", "Quillfeather", "2026-04-15", "Hester Prynne")
			if out.Pack || out.Scene.Thumbnail != "https://images.test/harbour.jpg" ||
				!strings.HasPrefix(out.Scene.Description, "Hester keeps") || !slices.Contains(out.Scene.Tags, "blonde") {
				t.Errorf("got %+v", out.Scene)
			}
		})
	}
	out := resolve(t, r, local("x.mp4", body(2)))
	want(t, out, StatusNone, "", reasonNone)
}

func TestNothingToFind(t *testing.T) {
	empty := New(load(t), nil)
	full := New(load(t, tor{files: []file{{name: singleName, size: 5000}}, meta: harbour()}), nil)
	want(t, resolve(t, New(nil, nil), Video{Name: singleName, Size: 5000}), StatusNone, "", reasonNone)
	want(t, resolve(t, empty, Video{Name: singleName, Size: 5000}), StatusNone, "", reasonNone)
	want(t, resolve(t, full, Video{Name: singleName, Size: 4999}), StatusNone, "", reasonNone)
	want(t, resolve(t, full, Video{Name: singleName}), StatusNone, "", reasonNoSize)
	want(t, resolve(t, full, Video{Name: singleName, Size: -1}), StatusNone, "", reasonNoSize)
}

func TestSinglesAreAmbiguous(t *testing.T) {
	b := body(1)
	other := harbour()
	other.title = "[Inkwell] Roger Chilling - Another Thing Entirely"
	set := load(t,
		tor{files: []file{{name: singleName, body: b}}, meta: harbour()},
		tor{name: "folder", files: []file{{name: singleName, body: b}}, meta: other})
	want(t, resolve(t, New(set, nil), local(singleName, b)), StatusAmbiguous, torrent.MethodExact, reasonSingles)
	want(t, resolve(t, New(set, nil), local("x.mp4", b)), StatusAmbiguous, torrent.MethodPiece, reasonSingles)
}

const goodName = "[Quill And Feather] Hester Prynne - Lantern At Midnight (2026-03-04).mp4"

func TestPack(t *testing.T) {
	good, poor, shared := body(1), body(2), body(3)
	pack := tor{name: "MARKERFOLDER", meta: packMeta(), files: []file{
		{name: goodName, body: good},
		{name: "clip 07.mp4", body: poor},
		{name: "shared.mp4", body: shared},
	}}
	r := New(load(t, pack, tor{files: []file{{name: singleName, body: shared}}, meta: harbour()}), nil)

	t.Run("described by its name", func(t *testing.T) {
		for _, v := range []Video{local(goodName, good), local("x.mp4", good)} {
			out := resolve(t, r, v)
			reason := map[torrent.Method]string{torrent.MethodExact: reasonExact, torrent.MethodPiece: reasonPiece}[out.Method]
			want(t, out, StatusMatched, out.Method, reason+reasonPackSuffix)
			wantScene(t, out, "Lantern At Midnight", "Quill And Feather", "2026-03-04", "Hester Prynne")
			if !out.Pack || out.Scene.Tags != nil || out.Scene.Description != "" || out.Scene.Thumbnail != "" {
				t.Errorf("fields of the pack: %+v", out.Scene)
			}
		}
	})
	t.Run("name says too little", func(t *testing.T) {
		out := resolve(t, r, local("clip 07.mp4", poor))
		want(t, out, StatusPack, torrent.MethodExact, reasonPack)
		if !out.Pack {
			t.Error("not marked as a pack")
		}
		// The present name is not used: it came later.
		want(t, resolve(t, r, local("[Quill And Feather] Hester Prynne - Renamed Much Later.mp4", poor)), StatusPack, torrent.MethodPiece, reasonPack)
	})
	t.Run("a single torrent wins", func(t *testing.T) {
		out := resolve(t, r, local("shared.mp4", shared))
		want(t, out, StatusMatched, torrent.MethodPiece, reasonPiece)
		wantScene(t, out, "The Harbour Lantern Keeper", "Quillfeather", "2026-04-15", "Hester Prynne")
	})
}

func TestSeveralPacks(t *testing.T) {
	b := body(1)
	pack := func(name, file1 string, m *meta) tor {
		return tor{name: name, meta: m, files: []file{{name: file1, body: b}, {name: "other.mp4", body: body(9)}}}
	}
	t.Run("same fields", func(t *testing.T) {
		r := New(load(t, pack("one", goodName, packMeta()), pack("two", goodName, nil)), names.New([]names.Person{{Name: "Hester Prynne"}}))
		out := resolve(t, r, local(goodName, b))
		want(t, out, StatusMatched, torrent.MethodExact, reasonExact+reasonPackSuffix)
		wantScene(t, out, "Lantern At Midnight", "Quill And Feather", "2026-03-04", "Hester Prynne")
	})
	t.Run("different names", func(t *testing.T) {
		r := New(load(t, pack("one", goodName, packMeta()),
			pack("two", "[Quill And Feather] Hester Prynne - Something Else (2026-03-04).mp4", packMeta())), nil)
		want(t, resolve(t, r, local("x.mp4", b)), StatusAmbiguous, torrent.MethodPiece, reasonPacksDisagree)
	})
	t.Run("one is too short", func(t *testing.T) {
		for _, order := range [][]string{{goodName, "07.mp4"}, {"07.mp4", goodName}} {
			r := New(load(t, pack("one", order[0], packMeta()), pack("two", order[1], packMeta())), nil)
			want(t, resolve(t, r, local("x.mp4", b)), StatusAmbiguous, torrent.MethodPiece, reasonPacksDisagree)
		}
	})
	t.Run("all are too short", func(t *testing.T) {
		r := New(load(t, pack("one", "06.mp4", packMeta()), pack("two", "clip 07.mp4", packMeta())), nil)
		want(t, resolve(t, r, local("x.mp4", b)), StatusPack, torrent.MethodPiece, reasonPack)
	})
}

func TestWithoutMetadata(t *testing.T) {
	r := New(load(t,
		tor{name: "MARKERFOLDER", files: []file{{name: goodName, size: 5000}}},
		tor{files: []file{{name: "scan0001.mp4", size: 6000}}},
	), names.New([]names.Person{{Name: "Hester Prynne"}}))
	out := resolve(t, r, Video{Name: goodName, Size: 5000})
	want(t, out, StatusMatched, torrent.MethodExact, reasonExact+reasonPackSuffix)
	wantScene(t, out, "Lantern At Midnight", "Quill And Feather", "2026-03-04", "Hester Prynne")
	out = resolve(t, r, Video{Name: "scan0001.mp4", Size: 6000})
	want(t, out, StatusPack, torrent.MethodExact, reasonNoText)
	if out.Pack {
		t.Error("marked as a pack")
	}
}

func TestEmptyTitle(t *testing.T) {
	noTitle := harbour()
	noTitle.title = ""
	r := New(load(t,
		tor{files: []file{{name: goodName, size: 5000}}, meta: noTitle},
		tor{files: []file{{name: "scan0001.mp4", size: 6000}}, meta: noTitle},
		tor{files: []file{{name: "scan0002.mp4", size: 7000}}, meta: &meta{description: "Duration: 00:31:07"}},
	), nil)
	out := resolve(t, r, Video{Name: goodName, Size: 5000})
	want(t, out, StatusMatched, torrent.MethodExact, reasonExact)
	wantScene(t, out, "Lantern At Midnight", "Quill And Feather", "2026-03-04", "Hester Prynne")
	if out.Scene.Description == "" || out.Scene.Thumbnail == "" || slices.Contains(out.Scene.Tags, "hester prynne") {
		t.Errorf("got %+v", out.Scene)
	}
	out = resolve(t, r, Video{Name: "scan0001.mp4", Size: 6000})
	want(t, out, StatusMatched, torrent.MethodExact, reasonExact)
	wantScene(t, out, "", "", "")
	want(t, resolve(t, r, Video{Name: "scan0002.mp4", Size: 7000}), StatusPack, torrent.MethodExact, reasonNoText)
}

func TestDateAfterTheTorrent(t *testing.T) {
	made := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	r := New(load(t, tor{name: "folder", made: made, files: []file{
		{name: goodName, size: 5000}, {name: "Lantern At Midnight 2026-03-04.mp4", size: 6000},
	}}), nil)
	out := resolve(t, r, Video{Name: goodName, Size: 5000})
	wantScene(t, out, "Hester Prynne - Lantern At Midnight", "Quill And Feather", "")
	// The date was all there was beside the title.
	want(t, resolve(t, r, Video{Name: "Lantern At Midnight 2026-03-04.mp4", Size: 6000}), StatusPack, torrent.MethodExact, reasonPack)
}

func TestSizeDurations(t *testing.T) {
	minutes := harbour()
	minutes.description = "Duration: 31 min"
	unknown := harbour()
	unknown.description = ""
	r := New(load(t,
		tor{files: []file{{name: "a.mp4", size: 1000}}, meta: harbour()},
		tor{files: []file{{name: "b.mp4", size: 2000}}, meta: minutes},
		tor{files: []file{{name: "c.mp4", size: 3000}}, meta: unknown},
	), nil)
	const seconds = 31*60 + 7
	const telling = "Hester Prynne The Harbour Lantern Keeper.mp4"
	for _, tt := range []struct {
		name     string
		file     string
		size     int64
		duration float64
		status   Status
		reason   string
	}{
		{"equal", "x.mp4", 1000, seconds, StatusMatched, reasonDuration},
		{"two seconds", "x.mp4", 1000, seconds + 2, StatusMatched, reasonDuration},
		{"more than two", "x.mp4", 1000, seconds - 2.1, StatusUnverified, reasonDurations},
		{"minutes", "x.mp4", 2000, 31*60 + 60, StatusMatched, reasonDuration},
		{"more than a minute", "x.mp4", 2000, 31*60 + 60.5, StatusUnverified, reasonDurations},
		{"video unknown", "x.mp4", 1000, 0, StatusUnverified, reasonNoEvidence},
		{"torrent unknown", "x.mp4", 3000, seconds, StatusUnverified, reasonNoEvidence},
		{"not a number", "x.mp4", 1000, math.NaN(), StatusUnverified, reasonNoEvidence},
		{"infinite", telling, 1000, math.Inf(1), StatusUnverified, reasonDurations},
		{"wrong duration beats the name", telling, 1000, 600, StatusUnverified, reasonDurations},
		{"name, video unknown", telling, 1000, 0, StatusMatched, reasonName},
		{"name, torrent unknown", telling, 3000, 600, StatusMatched, reasonName},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out := resolve(t, r, Video{Name: tt.file, Size: tt.size, DurationSec: tt.duration})
			want(t, out, tt.status, torrent.MethodSize, tt.reason)
			if tt.status != StatusMatched && (out.Possible != nil || out.Ambiguous != nil) {
				t.Errorf("names from an unverified torrent: %+v", out)
			}
		})
	}
}

func TestSizeIsNotUnique(t *testing.T) {
	pack := func(name string, files ...file) tor { return tor{name: name, meta: packMeta(), files: files} }
	r := New(load(t,
		tor{files: []file{{name: "a.mp4", size: 1000}}, meta: harbour()},
		pack("one", file{name: goodName, size: 1000}, file{name: "b.mp4", size: 1}),
		pack("two", file{name: goodName, size: 2000}, file{name: "c.mp4", size: 2000}),
		pack("three", file{dir: "x", name: goodName, size: 3000}, file{dir: "y", name: goodName, size: 3000}),
	), nil)
	const name = "Hester Prynne Lantern At Midnight.mp4"
	want(t, resolve(t, r, Video{Name: name, Size: 1000, DurationSec: 1867}), StatusUnverified, torrent.MethodSize, reasonSizeTorrents)
	want(t, resolve(t, r, Video{Name: name, Size: 2000}), StatusUnverified, torrent.MethodSize, reasonSizeFiles)
	want(t, resolve(t, r, Video{Name: name, Size: 3000}), StatusUnverified, torrent.MethodSize, reasonSizeFiles)
}

func TestSizeInPack(t *testing.T) {
	r := New(load(t, tor{name: "MARKERFOLDER", meta: packMeta(), files: []file{
		{name: goodName, size: 1000}, {name: "clip 07.mp4", size: 2000},
	}}), nil)
	out := resolve(t, r, Video{Name: "hester prynne lantern midnight.mp4", Size: 1000, DurationSec: 5})
	want(t, out, StatusMatched, torrent.MethodSize, reasonName+reasonPackSuffix)
	wantScene(t, out, "Lantern At Midnight", "Quill And Feather", "2026-03-04", "Hester Prynne")
	// The duration in the pack's text is not that of a file.
	want(t, resolve(t, r, Video{Name: "x.mp4", Size: 1000, DurationSec: 1867}), StatusUnverified, torrent.MethodSize, reasonNoEvidence)
	want(t, resolve(t, r, Video{Name: "clip 07 b.mp4", Size: 2000}), StatusUnverified, torrent.MethodSize, reasonNoEvidence)
}

func TestNameConfirms(t *testing.T) {
	r := New(nil, names.New([]names.Person{{Name: "Hester Prynne", Aliases: []string{"Lady Scarlet"}}}))
	one := []string{"Hester Prynne"}
	for _, tt := range []struct {
		title      string
		performers []string
		file       string
		want       bool
	}{
		{"The Harbour Lantern Keeper", one, "Hester Prynne - The Harbour Lantern Keeper.mp4", true},
		{"The Harbour Lantern Keeper", one, "hesterprynne_harbour_lantern_1080p.mp4", true},
		{"The Harbour Lantern Keeper", one, "HesterPrynne-HarbourLantern.mp4", true},
		{"The Harbour Lantern Keeper", one, "lady.scarlet.harbour.keeper.mp4", true},
		{"The Harbour Lantern Keeper", one, "The Harbour Lantern Keeper.mp4", false},
		{"The Harbour Lantern Keeper", one, "Hester - The Harbour Lantern Keeper.mp4", false},
		{"The Harbour Lantern Keeper", one, "Hester Prynne.mp4", false},
		{"The Harbour Lantern Keeper", nil, "Hester Prynne - The Harbour Lantern Keeper.mp4", false},
		{"The Harbour Lantern Keeper", []string{"Roger Chilling"}, "Hester Prynne - The Harbour Lantern Keeper.mp4", false},
		{"Seven Boats Leave Before Dawn Breaks Again", one, "Hester Prynne seven boats.mp4", false}, // 2 of 6
		{"Seven Boats Leave Before Dawn Breaks Again", one, "Hester Prynne seven boats dawn.mp4", true},
		{"The Lantern", one, "Hester Prynne - The Lantern.mp4", false},
		{"Harbour Lantern", one, "Hester Prynne - Lantern.mp4", false},
		{"Harbour Lantern", one, "Hester Prynne - Harbour Lantern.mp4", true},
		{"What You Do For Me", one, "Hester Prynne - What You Do For Me.mp4", false},
		{"Hester Prynne Part 2 1080p", one, "Hester Prynne Part 2 1080p.mp4", false},
		{"Hester Prynne at Quillfeather Studios", one, "Quillfeather Hester Prynne.mp4", false},
		{"Don't Wake Zo\u00eb", one, "Hester Prynne dont wake zoe.mp4", true},
	} {
		f := torrentmeta.Fields{Title: tt.title, Performers: tt.performers, Studio: "Quillfeather"}
		if got := r.nameConfirms(tt.file, f); got != tt.want {
			t.Errorf("%q in %q: got %v", tt.title, tt.file, got)
		}
	}
}

func TestReportedNames(t *testing.T) {
	known := names.New([]names.Person{
		{Name: "Pearl Prynne", Aliases: []string{"Little Pearl"}},
		{Name: "Pearl Chilling", Aliases: []string{"Little Pearl"}},
		{Name: "Dimmesdale"},
	})
	m := harbour()
	m.title = "[Quillfeather] Hester Prynne - Dimmesdale Meets Little Pearl"
	r := New(load(t, tor{files: []file{{name: singleName, size: 5000}}, meta: m}), known)
	out := resolve(t, r, Video{Name: singleName, Size: 5000})
	if out.Status != StatusMatched || !slices.Equal(out.Possible, []string{"Dimmesdale"}) || !slices.Equal(out.Ambiguous, []string{"Little Pearl"}) {
		t.Errorf("got %+v", out)
	}
	if out.Scene != nil && !slices.Equal(out.Scene.Performers, []string{"Hester Prynne"}) {
		t.Errorf("performers %q", out.Scene.Performers)
	}
}

func TestErrors(t *testing.T) {
	r := New(load(t, tor{files: []file{{name: singleName, body: body(1)}}, meta: harbour()}), nil)
	size := int64(len(body(1)))
	failing := func(err error) Video {
		return Video{Name: "x.mp4", Size: size, Open: func() (io.ReadSeekCloser, error) { return nil, err }}
	}

	for _, cause := range []error{os.ErrPermission, context.Canceled} {
		out, err := r.Resolve(t.Context(), failing(cause))
		if !errors.Is(err, ErrUnreadable) || !errors.Is(err, cause) || !reflect.DeepEqual(out, Outcome{}) {
			t.Errorf("got %+v, %v", out, err)
		}
		if strings.Contains(err.Error(), "MARKER") {
			t.Errorf("leak in %v", err)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	v := failing(nil)
	v.Open = func() (io.ReadSeekCloser, error) { cancel(); return nil, os.ErrPermission }
	if _, err := r.Resolve(ctx, v); !errors.Is(err, context.Canceled) || errors.Is(err, ErrUnreadable) {
		t.Errorf("ended while reading: %v", err)
	}
	for _, r := range []*Resolver{r, New(nil, nil)} {
		if _, err := r.Resolve(ctx, Video{}); !errors.Is(err, context.Canceled) || errors.Is(err, ErrUnreadable) {
			t.Errorf("ended before: %v", err)
		}
	}
}

func TestFillKeepsWhatIsThere(t *testing.T) {
	day := time.Date(2026, 4, 15, 0, 0, 0, 0, time.UTC)
	f := torrentmeta.Fields{
		Title: "t", Studio: "s", Description: "a longer text", CoverURL: "https://images.test/t.jpg",
		Date: day, Performers: []string{"p"}, Tags: []string{"t"},
	}
	m := match.MergedScene{
		Title: "kept", Description: "kept", Thumbnail: "https://images.test/kept.jpg",
		Date: day.AddDate(0, 0, 1), Tags: []string{"kept"},
	}
	filled := fill(&m, f)
	if !maps.Equal(filled, map[string]bool{"studio": true, "performers": true}) {
		t.Errorf("filled %v", filled)
	}
	if m.Title != "kept" || m.Description != "kept" || m.Thumbnail != "https://images.test/kept.jpg" ||
		!m.Date.After(day) || !slices.Equal(m.Tags, []string{"kept"}) || m.Studio != "s" || !slices.Equal(m.Performers, []string{"p"}) {
		t.Errorf("got %+v", m)
	}
}

func TestConcurrentUse(t *testing.T) {
	b := body(1)
	r := New(load(t, tor{files: []file{{name: singleName, body: b}}, meta: harbour()}), names.New([]names.Person{{Name: "Hester Prynne"}}))
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for _, v := range []Video{local("x.mp4", b), {Name: "Hester Prynne harbour lantern.mp4", Size: int64(len(b))}} {
				out, err := r.Resolve(t.Context(), v)
				if err != nil || out.Status != StatusMatched {
					t.Errorf("got %+v, %v", out, err)
					return
				}
				out.Scene.Tags[0] = "changed" // each caller owns its scene
				out.FromTorrent["x"] = true
			}
		})
	}
	wg.Wait()
}

func TestSiteStudio(t *testing.T) {
	b := body(1)
	for title, site := range map[string]bool{"[Quillfeather] The Harbour Lantern Keeper": false, "The Harbour Lantern Keeper": true} {
		m := &meta{title: title, tags: []string{"quillfeather.com", "blonde"}}
		out := resolve(t, New(load(t, tor{files: []file{{name: singleName, body: b}}, meta: m}), nil), local(singleName, b))
		if out.SiteStudio != site || out.Scene.Studio == "" {
			t.Errorf("%s: studio %q, from a site tag: %v", title, out.Scene.Studio, out.SiteStudio)
		}
	}
}
