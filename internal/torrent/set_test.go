package torrent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func find(t *testing.T, s *Set, name string, size int, v *video) []Hit {
	t.Helper()
	q := Query{Name: name, Size: int64(size)}
	if v != nil {
		q.Open = v.open
	}
	hits, err := s.Find(t.Context(), q)
	if err != nil {
		t.Fatalf("Find(%q): %v", name, err)
	}
	if v != nil && v.opened != v.closed {
		t.Errorf("opened %d times, closed %d", v.opened, v.closed)
	}
	return hits
}

// describe is "method:torrent/file", with a star for a pack.
func describe(hits []Hit) string {
	var parts []string
	for _, h := range hits {
		s := fmt.Sprintf("%s:%s/%s", h.Method, h.Torrent.Name, h.File.Name)
		if h.Pack {
			s += "*"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " ")
}

func pack(name string, files ...testFile) dict {
	return multi(name, 16, append(files, testFile{path: "filler of " + name + ".mp4", content: content(99, 7)})...)
}

func TestFind(t *testing.T) {
	body, other := content(1, 200), content(2, 200)
	file := func(name string, b []byte) testFile { return testFile{path: name, content: b} }
	padded := multi("Padded", 16, file("x.txt", content(5, 10)),
		testFile{path: "pad", content: make([]byte, 6), attr: "p"}, file("a.mp4", body), file("b.mp4", other))
	v2 := dict{"info": dict{"name": "V2", "file tree": dict{"a.mp4": dict{"": dict{"length": 200}}}}}

	for _, tc := range []struct {
		name     string
		torrents []dict
		query    string
		noOpen   bool
		want     string
	}{
		{"exact", []dict{single("a.mp4", body, 16)}, "a.mp4", false, "exact:a.mp4/a.mp4"},
		{"exact without contents", []dict{single("a.mp4", body, 16)}, "a.mp4", true, "exact:a.mp4/a.mp4"},
		{"NFC torrent, NFD file", []dict{single("Zo\u00eb.mp4", body, 16)}, "Zoe\u0308.mp4", false, "exact:Zo\u00eb.mp4/Zo\u00eb.mp4"},
		{"NFD torrent, NFC file", []dict{single("Zoe\u0308.mp4", body, 16)}, "Zo\u00eb.mp4", false, "exact:Zoe\u0308.mp4/Zoe\u0308.mp4"},
		{"case differs", []dict{single("A.mp4", other, 16)}, "a.mp4", false, ""},
		{"exact in a pack", []dict{pack("P", file("a.mp4", body))}, "a.mp4", false, "exact:P/a.mp4*"},
		{"one video beside other files", []dict{multi("S", 16, file("a.mp4", body), file("c.jpg", other))}, "a.mp4", false, "exact:S/a.mp4"},
		{"single beats pack", []dict{pack("P", file("a.mp4", body)), single("a.mp4", body, 16)}, "a.mp4", false, "exact:a.mp4/a.mp4"},
		{"exact beats piece", []dict{single("b.mp4", body, 16), single("a.mp4", body, 16)}, "a.mp4", false, "exact:a.mp4/a.mp4"},
		{"two singles", []dict{single("a.mp4", body, 16), multi("S", 16, file("a.mp4", body))}, "a.mp4", false, "exact:a.mp4/a.mp4 exact:S/a.mp4"},
		{"two copies", []dict{single("a.mp4", body, 16), single("a.mp4", body, 16)}, "a.mp4", false, "exact:a.mp4/a.mp4"},
		{"the same names, other contents", []dict{single("a.mp4", body, 16), single("a.mp4", other, 16)}, "a.mp4", false, "exact:a.mp4/a.mp4 exact:a.mp4/a.mp4"},
		{"the same names, other pieces", []dict{single("a.mp4", body, 16), single("a.mp4", body, 32)}, "a.mp4", false, "exact:a.mp4/a.mp4 exact:a.mp4/a.mp4"},
		{"the same names, other contents, renamed", []dict{single("a.mp4", body, 16), single("a.mp4", other, 16)}, "b.mp4", false, "piece:a.mp4/a.mp4"},
		{"renamed", []dict{single("b.mp4", other, 16), single("c.mp4", body, 16)}, "a.mp4", false, "piece:c.mp4/c.mp4"},
		{"renamed, wrong contents", []dict{single("b.mp4", other, 16)}, "a.mp4", false, ""},
		{"renamed in a padded pack", []dict{padded}, "new.mp4", false, "piece:Padded/a.mp4*"},
		{"renamed, single beats pack", []dict{pack("P", file("p.mp4", body)), single("s.mp4", body, 16)}, "a.mp4", false, "piece:s.mp4/s.mp4"},
		{"renamed, two singles", []dict{single("b.mp4", body, 16), single("c.mp4", body, 16)}, "a.mp4", false, "piece:b.mp4/b.mp4 piece:c.mp4/c.mp4"},
		{"exact in a pack, renamed single", []dict{pack("P", file("a.mp4", body)), single("s.mp4", body, 16)}, "a.mp4", false, "piece:s.mp4/s.mp4"},
		{"exact in a pack, other single", []dict{pack("P", file("a.mp4", body)), single("s.mp4", other, 16)}, "a.mp4", false, "exact:P/a.mp4*"},
		{"exact in a pack, unreadable", []dict{pack("P", file("a.mp4", body)), single("s.mp4", body, 16)}, "a.mp4", true, "exact:P/a.mp4*"},
		{"no full piece", []dict{single("b.mp4", body, 512)}, "a.mp4", false, ""},
		{"v2 only, exact", []dict{v2}, "a.mp4", false, "exact:V2/a.mp4"},
		{"v2 only, renamed", []dict{v2}, "b.mp4", false, ""},
		{"size only", []dict{pack("P", file("p.mp4", body)), single("s.mp4", other, 512)}, "a.mp4", true, "size:s.mp4/s.mp4 size:P/p.mp4*"},
		{"no such size", []dict{single("a.mp4", body[:100], 16)}, "a.mp4", true, ""},
		{"same file in two folders", []dict{pack("P", file("a.mp4", body), file("a.mp4", body))}, "a.mp4", false, "exact:P/a.mp4*"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var v *video
			if !tc.noOpen {
				v = newVideo(body)
			}
			if got := describe(find(t, loadSet(t, tc.torrents...), tc.query, len(body), v)); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFindReadsOnlyOnePiece(t *testing.T) {
	body := content(1, 1<<20)
	v := newVideo(body)
	set := loadSet(t, single("b.mp4", body, 1024), single("c.mp4", content(2, 1<<20), 1024))
	if got := describe(find(t, set, "a.mp4", len(body), v)); got != "piece:b.mp4/b.mp4" {
		t.Fatalf("got %q", got)
	}
	if v.opened != 1 || v.got != 1024 {
		t.Errorf("opened %d times, read %d bytes", v.opened, v.got)
	}

	v = newVideo(body)
	find(t, loadSet(t, single("a.mp4", body, 1024)), "a.mp4", len(body), v)
	find(t, loadSet(t, single("b.mp4", body, 1<<21)), "a.mp4", len(body), v)
	if v.opened != 0 {
		t.Error("opened a video with nothing to check")
	}
}

func TestFindEmptyVideoNeverMatches(t *testing.T) {
	set := loadSet(t, single("a.mp4", nil, 16))
	for _, size := range []int{0, -1} {
		if hits := find(t, set, "a.mp4", size, nil); hits != nil {
			t.Errorf("size %d: %v", size, describe(hits))
		}
	}
}

func TestFindErrors(t *testing.T) {
	body := content(1, 200)
	renamed := loadSet(t, single("b.mp4", body, 16))
	broken := errors.New("disk gone")
	fail := func() (io.ReadSeekCloser, error) { return nil, broken }
	if _, err := renamed.Find(t.Context(), Query{"a.mp4", 200, fail}); !errors.Is(err, broken) {
		t.Errorf("open failure: %v", err)
	}
	// A pack's exact match stands without the extra look at single torrents.
	both := loadSet(t, single("b.mp4", body, 16), pack("P", testFile{path: "a.mp4", content: body}))
	hits, err := both.Find(t.Context(), Query{"a.mp4", 200, fail})
	if err != nil || describe(hits) != "exact:P/a.mp4*" {
		t.Errorf("got %q, %v", describe(hits), err)
	}
	if hits := find(t, renamed, "a.mp4", 200, newVideo(body[:50])); hits != nil {
		t.Errorf("a file shorter than its size matched: %v", describe(hits))
	}

	ctx, cancel := context.WithCancel(t.Context())
	during := func() (io.ReadSeekCloser, error) { cancel(); return newVideo(body).open() }
	if _, err := both.Find(ctx, Query{"a.mp4", 200, during}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled while reading: %v", err)
	}
	if _, err := both.Find(ctx, Query{"a.mp4", 200, nil}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled before: %v", err)
	}
}

func TestLoadCopiesCountOnce(t *testing.T) {
	body := content(1, 200)
	plain := single("a.mp4", body, 16)
	rich := with(with(single("a.mp4", body, 16), "metadata", dict{"title": "T"}), "announce", "https://tracker.test/x")
	hits := find(t, loadSet(t, plain, rich, plain), "a.mp4", 200, nil)
	if len(hits) != 1 {
		t.Errorf("got %d hits, want one", len(hits))
	}
}

func symlink(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
}

func TestLoadPaths(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	torrent := func(name string) string { return encode(single(name, content(1, 50), 16)) }
	write(t, filepath.Join(root, "a.torrent"), torrent("a.mp4"))
	write(t, filepath.Join(root, "sub", "b.TORRENT"), torrent("b.mp4"))
	write(t, filepath.Join(root, "sub", "ignored.txt"), "text")
	bad := write(t, filepath.Join(root, "sub", "bad.torrent"), "d8:announce99:https://tracker.test/SECRETMARK")
	big := write(t, filepath.Join(root, "sub", "big.torrent"), strings.Repeat("1", maxFileSize+1))
	write(t, filepath.Join(outside, "c.torrent"), torrent("c.mp4"))
	linked := write(t, filepath.Join(outside, "d.torrent"), torrent("d.mp4"))
	explicit := write(t, filepath.Join(outside, "e.dat"), torrent("e.mp4"))
	symlink(t, outside, filepath.Join(root, "linkdir"))
	symlink(t, outside, filepath.Join(root, "linkdir.torrent"))
	symlink(t, linked, filepath.Join(root, "d.torrent"))
	symlink(t, filepath.Join(root, "gone"), filepath.Join(root, "dangling.torrent"))
	rootLink := filepath.Join(outside, "rootlink")
	symlink(t, root, rootLink)

	set, problems, err := Load(t.Context(), []string{root, filepath.Join(root, "sub"), rootLink, bad, explicit})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"a.mp4": true, "b.mp4": true, "c.mp4": false, "d.mp4": true, "e.mp4": true} {
		if got := set.byName[nameKey{name, 50}]; (len(got) == 1) != want || len(got) > 1 {
			t.Errorf("%s: %d entries, want present %v", name, len(got), want)
		}
	}
	got := map[string]error{}
	for _, p := range problems {
		got[p.Path] = p.Err
		if strings.Contains(p.Err.Error(), "SECRETMARK") || strings.Contains(p.Err.Error(), root) {
			t.Errorf("problem text: %v", p.Err)
		}
	}
	if len(problems) != 3 || !errors.Is(got[bad], errTruncated) || !errors.Is(got[big], errTooLarge) ||
		!errors.Is(got[filepath.Join(root, "dangling.torrent")], fs.ErrNotExist) {
		t.Errorf("problems = %v", problems)
	}
}

func TestLoadErrors(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.torrent"), encode(single("a.mp4", content(1, 50), 16)))
	if _, _, err := Load(t.Context(), []string{dir, filepath.Join(dir, "missing")}); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing path: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, p := range []string{dir, filepath.Join(dir, "a.torrent")} {
		if _, _, err := Load(ctx, []string{p}); !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled: %v", err)
		}
	}
	set, problems, err := Load(t.Context(), nil)
	if err != nil || problems != nil || find(t, set, "a.mp4", 50, nil) != nil {
		t.Errorf("no paths: %v, %v", problems, err)
	}
}

func TestLoadUnreadableFolder(t *testing.T) {
	dir := t.TempDir()
	locked := filepath.Join(dir, "locked")
	write(t, filepath.Join(locked, "a.torrent"), "x")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	if _, err := os.ReadDir(locked); err == nil {
		t.Skip("permissions are not enforced here")
	}
	_, problems, err := Load(t.Context(), []string{dir, dir})
	if err != nil || len(problems) != 1 || problems[0].Path != locked || !errors.Is(problems[0].Err, fs.ErrPermission) {
		t.Errorf("got %v, %v", problems, err)
	}
	if _, _, err := Load(t.Context(), []string{locked}); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("unreadable argument: %v", err)
	}
}

// Every lookup must touch only the entries of its own name or size.
func TestIndex(t *testing.T) {
	var torrents []*Torrent
	for i := range 5000 {
		torrents = append(torrents, &Torrent{ID: fmt.Sprint(i), Name: "t", Files: []File{{Name: fmt.Sprintf("%d.mp4", i), Size: int64(i + 1)}}})
	}
	set := NewSet(torrents)
	if len(set.byName) != 5000 || len(set.bySize) != 5000 {
		t.Fatalf("index sizes %d and %d", len(set.byName), len(set.bySize))
	}
	hits := find(t, set, "4000.mp4", 4001, nil)
	if len(hits) != 1 || !reflect.DeepEqual(hits[0].Torrent, torrents[4000]) {
		t.Errorf("got %v", describe(hits))
	}
}

func TestSetLen(t *testing.T) {
	s, _, err := Load(context.Background(), nil)
	if err != nil || s.Len() != 0 {
		t.Fatalf("empty: %d, %v", s.Len(), err)
	}
	s = NewSet([]*Torrent{{Files: []File{{Name: "a.mp4", Size: 1}, {Name: "b.mkv", Size: 0}, {Name: "c.txt", Size: 2}}}})
	if s.Len() != 1 {
		t.Errorf("got %d, want 1: empty files and other types do not count", s.Len())
	}
}

func TestPackWithOtherContent(t *testing.T) {
	small, big := content(1, 100), content(2, 300)
	tests := []struct {
		name  string
		other testFile
		pack  bool
	}{
		{"a video type fss does not handle", testFile{path: "disc1.m2ts", content: small}, true},
		{"a disc image", testFile{path: "DISC.ISO", content: small}, true},
		{"a larger archive", testFile{path: "scenes.zip", content: big}, true},
		{"a smaller archive", testFile{path: "pictures.zip", content: small[:50]}, false},
		{"a text file", testFile{path: "readme.txt", content: big}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			set := loadSet(t, multi("n", 16, testFile{path: "a.mp4", content: small}, tt.other))
			hits, err := set.Find(t.Context(), Query{Name: "a.mp4", Size: 100})
			if err != nil || len(hits) != 1 {
				t.Fatalf("Find = %v, %v", hits, err)
			}
			if hits[0].Pack != tt.pack {
				t.Errorf("Pack = %v, want %v", hits[0].Pack, tt.pack)
			}
		})
	}
}

func TestReadsOfOneVideoAreBounded(t *testing.T) {
	// Files of one size behind paddings that shift each one's piece.
	const size, pieceLength = 200, 64
	var files []testFile
	for i := range 60 {
		files = append(files,
			testFile{path: fmt.Sprintf("p%d", i), content: make([]byte, 1), attr: "p"},
			testFile{path: fmt.Sprintf("%d.mp4", i), content: content(int64(i), size)})
	}
	set := loadSet(t, multi("n", pieceLength, files...))
	v := newVideo(content(1000, size))
	reads := &countingReads{}
	hits, err := set.Find(t.Context(), Query{Name: "x.mp4", Size: size, Open: func() (io.ReadSeekCloser, error) {
		f, err := v.open()
		reads.ReadSeekCloser = f
		return reads, err
	}})
	if err != nil || len(hits) != 0 {
		t.Fatalf("Find = %v, %v", hits, err)
	}
	if reads.seeks == 0 || reads.seeks > maxReads {
		t.Errorf("%d pieces read, want 1 to %d", reads.seeks, maxReads)
	}
}

type countingReads struct {
	io.ReadSeekCloser
	seeks int
}

func (c *countingReads) Seek(offset int64, whence int) (int64, error) {
	c.seeks++
	return c.ReadSeekCloser.Seek(offset, whence)
}
