package torrent

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseSingle(t *testing.T) {
	d := single("plain.mp4", content(1, 100), 16)
	info(d)["name.utf-8"] = "Zoë.mp4"
	d["creation date"] = 1700000000
	d["metadata"] = dict{
		"title": "[Studio] Title", "description": "[b]text[/b]", "cover url": "https://img.test/1.jpg",
		"taglist": list{"big.tag", "example.test", 7}, "other": dict{"x": list{1}},
	}
	got := mustParse(t, d)
	if got.Name != "Zoë.mp4" || len(got.Files) != 1 || got.Files[0].Name != "Zoë.mp4" || got.Files[0].Size != 100 {
		t.Errorf("got %+v", got)
	}
	want := &Meta{Title: "[Studio] Title", Description: "[b]text[/b]", CoverURL: "https://img.test/1.jpg", Tags: []string{"big.tag", "example.test"}}
	if !reflect.DeepEqual(got.Meta, want) {
		t.Errorf("Meta = %+v", got.Meta)
	}
	if !got.Created.Equal(time.Unix(1700000000, 0)) {
		t.Errorf("Created = %v", got.Created)
	}
}

func TestParsePack(t *testing.T) {
	d := multi("Pack", 16,
		testFile{path: "a.MP4", content: content(1, 40)},
		testFile{path: "pad.mp4", content: make([]byte, 8), attr: "p"},
		testFile{path: "_____padding_file_0_x.mp4", content: make([]byte, 8)},
		testFile{path: "cover.jpg", content: content(2, 5)},
		testFile{path: "b.mkv", content: content(3, 50), attr: "x"},
	)
	info(d)["files"] = append(info(d)["files"].(list),
		dict{"attr": "l", "path": list{"link.mp4"}},
		dict{"length": 0, "path": list{"bad"}, "path.utf-8": list{"dir", "é.txt"}},
		dict{"length": 0, "path": list{"kept"}, "path.utf-8": list{"\xff"}},
	)
	got := mustParse(t, d)
	if len(got.Files) != 8 || got.Files[6].Name != "é.txt" || got.Files[7].Name != "kept" {
		t.Errorf("Files = %+v", got.Files)
	}
	var names []string
	for _, f := range got.Videos() {
		names = append(names, f.Name)
	}
	if !reflect.DeepEqual(names, []string{"a.MP4", "b.mkv"}) {
		t.Errorf("Videos = %q", names)
	}
	if got.Meta != nil || !got.Created.IsZero() {
		t.Errorf("unexpected metadata: %+v", got)
	}
}

func TestParseV2Only(t *testing.T) {
	d := dict{"info": dict{"name": "Pack", "meta version": 2, "piece length": 16384, "file tree": dict{
		"a.mp4": dict{"": dict{"length": 70000, "pieces root": strings.Repeat("r", 32)}},
		"sub":   dict{"b.mp4": dict{"": dict{"length": 5}}},
	}}}
	got := mustParse(t, d)
	want := []File{{Name: "a.mp4", Size: 70000}, {Name: "b.mp4", Size: 5}}
	if !reflect.DeepEqual(got.Files, want) {
		t.Errorf("Files = %+v", got.Files)
	}
}

func TestParseLenientExtras(t *testing.T) {
	for name, extra := range map[string]dict{
		"metadata not a dict": {"metadata": "text"},
		"wrong types":         {"metadata": dict{"title": 1, "description": list{}, "taglist": "a", "cover url": dict{}}},
		"empty metadata":      {"metadata": dict{}},
		"date text":           {"creation date": "yesterday"},
		"date too large":      {"creation date": raw("i99999999999999999999999e")},
		"date past year 9999": {"creation date": raw("i9223372036854775807e")},
		"date negative":       {"creation date": -5},
	} {
		d := single("a.mp4", content(1, 10), 16)
		for k, v := range extra {
			d[k] = v
		}
		if got := mustParse(t, d); got.Meta != nil || !got.Created.IsZero() {
			t.Errorf("%s: got %+v", name, got)
		}
	}
	d := with(single("a.mp4", content(1, 10), 16), "metadata", dict{"title": "a\xffb"})
	if got := mustParse(t, d); got.Meta.Title != "a\uFFFDb" {
		t.Errorf("title = %q", got.Meta.Title)
	}
}

func TestParseTrailingData(t *testing.T) {
	good := encode(single("a.mp4", content(1, 10), 16))
	if _, err := Parse([]byte(good + "\r\n")); err != nil {
		t.Errorf("final newline: %v", err)
	}
	for _, tail := range []string{"x", " ", "\x00", good} {
		if _, err := Parse([]byte(good + tail)); !errors.Is(err, errTrailing) {
			t.Errorf("tail of %d bytes: %v", len(tail), err)
		}
	}
}

func TestParseTruncated(t *testing.T) {
	good := encode(with(single("a.mp4", content(1, 40), 16), "metadata", dict{"title": "T", "taglist": list{"a"}}))
	for i := range good {
		if _, err := Parse([]byte(good[:i])); err == nil {
			t.Fatalf("no error when cut at byte %d of %d", i, len(good))
		}
	}
}

func TestParseRejects(t *testing.T) {
	change := func(key string, v any) dict {
		d := single("a.mp4", content(1, 40), 16)
		info(d)[key] = v
		return d
	}
	without := func(key string) dict {
		d := single("a.mp4", content(1, 40), 16)
		delete(info(d), key)
		return d
	}
	files := func(entries ...any) dict {
		return dict{"info": dict{"name": "n", "files": list(entries)}}
	}
	tree := func(v any) dict { return dict{"info": dict{"name": "n", "file tree": v}} }
	huge := math.MaxInt64
	for name, tc := range map[string]struct {
		in   any
		want error
	}{
		"empty":                {raw(""), errTruncated},
		"not bencode":          {raw("<html>"), errType},
		"no info":              {dict{"a": 1}, errNoInfo},
		"info not a dict":      {dict{"info": "x"}, errType},
		"key not a string":     {raw("di1ei2ee"), errSyntax},
		"huge declared length": {raw("d1:a99999999999999999999999999:xe"), errTruncated},
		"length past the end":  {raw("d1:a9:xe"), errTruncated},
		"leading zero length":  {raw("d04:infodee"), errSyntax},
		"negative zero":        {raw("d1:ai-0ee"), errSyntax},
		"leading zero":         {raw("d1:ai01ee"), errSyntax},
		"empty number":         {raw("d1:aiee"), errSyntax},
		"bad number":           {raw("d1:ai1x2ee"), errSyntax},
		"unknown type":         {raw("d1:axe"), errSyntax},
		"oversize":             {raw(strings.Repeat("1", maxFileSize+1)), errTooLarge},
		"duplicate info":       {raw("d4:info" + encode(info(change("x", 1))) + "4:infodee"), errDuplicate},
		"duplicate length":     {raw("d4:infod6:lengthi1e6:lengthi2eee"), errDuplicate},
		"no name":              {without("name"), errNoName},
		"no files":             {without("length"), errNoFiles},
		"empty file list":      {files(), errNoFiles},
		"both layouts":         {change("files", list{}), errBothLayouts},
		"negative size":        {change("length", -1), errRange},
		"size overflow":        {change("length", raw("i9223372036854775808e")), errRange},
		"file without path":    {files(dict{"length": 1}), errNoName},
		"empty path":           {files(dict{"length": 1, "path": list{}}), errNoName},
		"file without length":  {files(dict{"path": list{"a"}}), errNoLength},
		"negative file size":   {files(dict{"length": -1, "path": list{"a"}}), errRange},
		"total overflow": {files(dict{"length": huge, "path": list{"a"}},
			dict{"length": 1, "path": list{"b"}}), errRange},
		"zero piece length":     {change("piece length", 0), errPieceLength},
		"negative piece length": {change("piece length", -16), errPieceLength},
		"absurd piece length":   {change("piece length", huge), errPieceLength},
		"no piece length":       {without("piece length"), errPieceLength},
		"pieces cut":            {change("pieces", strings.Repeat("x", 59)), errPieceCount},
		"too few pieces":        {change("pieces", strings.Repeat("x", 40)), errPieceCount},
		"too many pieces":       {change("pieces", strings.Repeat("x", 80)), errPieceCount},
		"no pieces for data":    {change("pieces", ""), errPieceCount},
		"huge size, few pieces": {change("length", huge), errPieceCount},
		"tree file at root":     {tree(dict{"": dict{"length": 1}}), errNoName},
		"tree without length":   {tree(dict{"a": dict{"": dict{}}}), errNoLength},
		"tree file and folder":  {tree(dict{"a": dict{"": dict{"length": 1}, "b": dict{}}}), errSyntax},
		"tree duplicate": {tree(raw("d1:ad0:d6:lengthi1eee1:ad0:d6:lengthi1eeee")),
			errSyntax},
	} {
		got, err := Parse([]byte(encode(tc.in)))
		if !errors.Is(err, tc.want) || got != nil {
			t.Errorf("%s: got %v, %v; want %v", name, got, err, tc.want)
		}
	}
}

func TestParseDepth(t *testing.T) {
	nested := func(n int) dict {
		return with(single("a.mp4", content(1, 10), 16), "x", raw(strings.Repeat("l", n)+strings.Repeat("e", n)))
	}
	mustParse(t, nested(maxDepth-1)) // the outer dict is one level
	for _, n := range []int{maxDepth, 1 << 20} {
		if _, err := Parse([]byte(encode(nested(n)))); !errors.Is(err, errDepth) {
			t.Errorf("depth %d: %v", n, err)
		}
	}
	deepTree := raw(strings.Repeat("d1:a", 1<<20))
	if _, err := Parse([]byte(encode(dict{"info": dict{"file tree": deepTree}}))); !errors.Is(err, errDepth) {
		t.Errorf("file tree: %v", err)
	}
}

func TestParseDoesNotTrustDeclaredLengths(t *testing.T) {
	in := []byte("d1:a2000000000:x")
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range 100 {
		_, _ = Parse(in)
	}
	runtime.ReadMemStats(&after)
	if n := after.TotalAlloc - before.TotalAlloc; n > 1<<20 {
		t.Errorf("allocated %d bytes for a %d byte input", n, len(in))
	}
}

func TestPieceIsNearestTheMiddle(t *testing.T) {
	for _, tc := range []struct {
		before, size int
		offset       int64 // -1: no full piece inside
	}{
		{0, 160, 80},
		{0, 16, 0},
		{0, 15, -1},
		{0, 31, 0},
		{8, 16, -1},
		{8, 24, 8},
		{8, 31, 8},
		{5, 100, 43},
		{16, 40, 16},
	} {
		body := content(1, tc.size)
		tor := mustParse(t, multi("P", 16, testFile{path: "x.txt", content: content(2, tc.before)},
			testFile{path: "a.mp4", content: body}, testFile{path: "z.txt", content: content(3, 9)}))
		p := tor.Files[1].piece
		if p == nil {
			if tc.offset != -1 {
				t.Errorf("%+v: no piece", tc)
			}
			continue
		}
		if p.offset != tc.offset || p.length != 16 {
			t.Errorf("%+v: got offset %d, length %d", tc, p.offset, p.length)
			continue
		}
		if p.sum != sha1.Sum(body[p.offset:p.offset+p.length]) {
			t.Errorf("%+v: wrong hash", tc)
		}
	}
}

func TestSecretsAreNotKept(t *testing.T) {
	const marker = "SECRETMARK"
	d := with(single("a.mp4", content(1, 100), 16), "metadata", dict{"title": "T"})
	d["announce"] = "https://tracker.test/" + marker + "/announce"
	d["announce-list"] = list{list{"https://tracker.test/" + marker}}
	d["comment"] = "https://tracker.test/page/" + marker
	d["comment.utf-8"] = marker
	d["created by"] = marker
	info(d)["source"] = marker
	hash := sha1.Sum([]byte(encode(d["info"])))
	piece := mustParse(t, d).Files[0].piece.sum

	set := loadSet(t, d)
	hits, err := set.Find(t.Context(), Query{Name: "a.mp4", Size: 100})
	if err != nil || len(hits) != 1 {
		t.Fatalf("Find = %v, %v", hits, err)
	}
	for _, v := range []any{hits[0].Torrent, *hits[0].Torrent, hits, hits[0].File, set, *set, *set.byName[nameKey{"a.mp4", 100}][0]} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x"} {
			assertClean(t, fmt.Sprintf(verb, v), marker, hash[:])
		}
		// The piece hash is no secret, but does not belong in a debug line.
		for _, verb := range []string{"%v", "%+v", "%#v"} {
			assertClean(t, fmt.Sprintf(verb, v), marker, piece[:])
		}
	}

	// Broken in ways that stop the parser inside or beside a secret.
	good := encode(d)
	for i := range good {
		if _, err := Parse([]byte(good[:i])); err != nil {
			assertClean(t, err.Error(), marker, hash[:], piece[:])
		}
		if _, err := Parse([]byte(good[:i] + "?" + good[i+1:])); err != nil {
			assertClean(t, err.Error(), marker, hash[:], piece[:])
		}
	}
}

func assertClean(t *testing.T, out, marker string, sums ...[]byte) {
	t.Helper()
	// %x also prints strings as hex.
	bad := []string{marker, hex.EncodeToString([]byte(marker))}
	for _, sum := range sums {
		bad = append(bad, string(sum), hex.EncodeToString(sum), strings.Trim(fmt.Sprintf("%d", sum), "[]"),
			strings.TrimSuffix(strings.TrimPrefix(fmt.Sprintf("%#v", sum), "[]byte{"), "}"))
	}
	for _, b := range bad {
		if strings.Contains(strings.ToLower(out), strings.ToLower(b)) {
			t.Fatalf("output holds a secret or a hash: %q", out)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(encode(with(single("a.mp4", content(1, 40), 16), "metadata",
		dict{"title": "T", "description": "D", "cover url": "u", "taglist": list{"a"}}))))
	f.Add([]byte(encode(multi("P", 16, testFile{path: "a.mp4", content: content(1, 40)},
		testFile{path: "p", content: make([]byte, 8), attr: "p"}, testFile{path: "b.mkv", content: content(2, 50)}))))
	f.Add([]byte(encode(dict{"info": dict{"name": "n", "file tree": dict{"a.mp4": dict{"": dict{"length": 5}}}}})))
	f.Add([]byte("d1:a99999999999:xe"))
	f.Fuzz(func(t *testing.T, data []byte) {
		tor, err := Parse(data)
		if (tor == nil) == (err == nil) {
			t.Fatalf("got %v, %v", tor, err)
		}
		if err != nil {
			return
		}
		if tor.Name == "" || len(tor.Files) == 0 {
			t.Fatalf("incomplete torrent: %+v", tor)
		}
		var total int64
		for _, file := range tor.Files {
			if file.Name == "" || file.Size < 0 {
				t.Fatalf("bad file: %+v", file)
			}
			if total += file.Size; total < 0 {
				t.Fatal("total size overflows")
			}
			if p := file.piece; p != nil && (p.offset < 0 || p.length <= 0 || p.length > file.Size-p.offset) {
				t.Fatalf("piece %d+%d outside a file of %d", p.offset, p.length, file.Size)
			}
		}
		if set := NewSet([]*Torrent{tor}); len(tor.Videos()) > 0 && tor.Videos()[0].Size > 0 {
			v := tor.Videos()[0]
			hits, err := set.Find(t.Context(), Query{Name: v.Name, Size: v.Size})
			if err != nil || len(hits) == 0 || hits[0].Method != MethodExact {
				t.Fatalf("own file not found: %+v, %v", hits, err)
			}
		}
	})
}

func TestMetadataIsCapped(t *testing.T) {
	tags := list{}
	for i := range maxTags + 50 {
		tags = append(tags, fmt.Sprintf("tag.%d", i))
	}
	m := mustParse(t, with(single("a.mp4", content(1, 40), 16), "metadata", dict{
		"title": "A Title", "description": strings.Repeat("ä", maxText), "taglist": tags,
	})).Meta
	if len(m.Tags) != maxTags {
		t.Errorf("%d tags", len(m.Tags))
	}
	if n := len(m.Description); n > maxText+3 || n < maxText {
		t.Errorf("%d bytes of description", n)
	}
}

func TestParseRefusesTooManyFiles(t *testing.T) {
	one := encode(dict{"length": 1, "path": list{"a"}})
	in := "d4:infod5:filesl" + strings.Repeat(one, maxFiles+1) + "e4:name1:nee"
	if _, err := Parse([]byte(in)); !errors.Is(err, errManyFiles) {
		t.Errorf("got %v", err)
	}
}

// Only copies have the same ID: the same names, sizes, contents and pieces.
func TestID(t *testing.T) {
	a, b, note := content(1, 200), content(2, 200), content(3, 50)
	info := func(d dict, key string, value any) dict {
		d["info"].(dict)[key] = value
		return d
	}
	id := func(d dict) string { return mustParse(t, d).ID }
	two := func(first, second []byte) dict {
		return multi("P", 16, testFile{path: "a.mp4", content: first}, testFile{path: "b.mp4", content: second})
	}
	v2 := func(root string, pieceLength int) dict {
		return dict{"info": dict{"name": "a.mp4", "meta version": 2, "piece length": pieceLength, "file tree": dict{
			"a.mp4": dict{"": dict{"length": 200, "pieces root": strings.Repeat(root, 32)}},
		}}}
	}
	for name, same := range map[string][2]dict{
		"source":   {single("a.mp4", a, 16), info(single("a.mp4", a, 16), "source", "TRK")},
		"private":  {single("a.mp4", a, 16), info(single("a.mp4", a, 16), "private", 1)},
		"metadata": {single("a.mp4", a, 16), with(single("a.mp4", a, 16), "metadata", dict{"title": "T"})},
		"names":    {single("Zo\u00eb.mp4", a, 16), single("Zoe\u0308.mp4", a, 16)},
		"v2":       {v2("r", 16384), info(v2("r", 16384), "source", "TRK")},
	} {
		if id(same[0]) != id(same[1]) {
			t.Errorf("%s: the IDs differ", name)
		}
	}
	seen := map[string]string{}
	for name, d := range map[string]dict{
		"one": single("a.mp4", a, 16), "contents": single("a.mp4", b, 16), "pieces": single("a.mp4", a, 32), "name": single("b.mp4", a, 16),
		"pack": two(a, b), "swapped": two(b, a), "another file": multi("P", 16, testFile{path: "a.mp4", content: a}, testFile{path: "c.txt", content: note}),
		"v2": v2("r", 16384), "v2 contents": v2("s", 16384), "v2 pieces": v2("r", 32768),
	} {
		got := id(d)
		if other, ok := seen[got]; ok || len(got) != 64 {
			t.Errorf("%s has the ID of %q: %s", name, other, got)
		}
		seen[got] = name
	}
}
