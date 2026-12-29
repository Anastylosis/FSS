package torrent

import (
	"bytes"
	"crypto/sha1"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

type (
	dict map[string]any
	list []any
	raw  string // already encoded
)

func encode(v any) string {
	switch v := v.(type) {
	case raw:
		return string(v)
	case string:
		return fmt.Sprintf("%d:%s", len(v), v)
	case int:
		return fmt.Sprintf("i%de", v)
	case list:
		s := "l"
		for _, e := range v {
			s += encode(e)
		}
		return s + "e"
	case dict:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		s := "d"
		for _, k := range keys {
			s += encode(k) + encode(v[k])
		}
		return s + "e"
	}
	panic(fmt.Sprintf("cannot encode %T", v))
}

type testFile struct {
	path    string
	content []byte
	attr    string
}

func content(seed int64, size int) []byte {
	b := make([]byte, size)
	_, _ = rand.New(rand.NewSource(seed)).Read(b)
	return b
}

func hashes(all []byte, pieceLength int) string {
	var s []byte
	for len(all) > 0 {
		n := min(pieceLength, len(all))
		sum := sha1.Sum(all[:n])
		s = append(s, sum[:]...)
		all = all[n:]
	}
	return string(s)
}

func single(name string, body []byte, pieceLength int) dict {
	return dict{"info": dict{
		"name": name, "length": len(body), "piece length": pieceLength, "pieces": hashes(body, pieceLength),
	}}
}

func multi(name string, pieceLength int, files ...testFile) dict {
	var all []byte
	entries := list{}
	for _, f := range files {
		all = append(all, f.content...)
		e := dict{"length": len(f.content), "path": list{"folder", f.path}}
		if f.attr != "" {
			e["attr"] = f.attr
		}
		entries = append(entries, e)
	}
	return dict{"info": dict{
		"name": name, "files": entries, "piece length": pieceLength, "pieces": hashes(all, pieceLength),
	}}
}

func with(d dict, key string, v any) dict {
	d[key] = v
	return d
}

func info(d dict) dict { return d["info"].(dict) }

func mustParse(t *testing.T, v any) *Torrent {
	t.Helper()
	tor, err := Parse([]byte(encode(v)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return tor
}

func write(t *testing.T, name, data string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

// loadSet writes the torrents to a folder and loads it.
func loadSet(t *testing.T, torrents ...dict) *Set {
	t.Helper()
	dir := t.TempDir()
	for i, d := range torrents {
		write(t, filepath.Join(dir, fmt.Sprintf("%03d.torrent", i)), encode(d))
	}
	set, problems, err := Load(t.Context(), []string{dir})
	if err != nil || len(problems) > 0 {
		t.Fatalf("Load: %v, problems %v", err, problems)
	}
	return set
}

// video is an opener that records how it was used.
type video struct {
	*bytes.Reader
	body                []byte
	opened, closed, got int
}

func newVideo(body []byte) *video { return &video{body: body} }

func (v *video) open() (io.ReadSeekCloser, error) {
	v.opened++
	v.Reader = bytes.NewReader(v.body)
	return v, nil
}

func (v *video) Read(p []byte) (int, error) {
	n, err := v.Reader.Read(p)
	v.got += n
	return n, err
}

// WriteTo would let io.Copy bypass Read.
func (v *video) WriteTo(io.Writer) (int64, error) { panic("unused") }

func (v *video) Close() error { v.closed++; return nil }
