package torrent

import (
	"cmp"
	"context"
	"crypto/sha1" // BitTorrent v1 piece hashes are SHA-1
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// Problem is a torrent or folder that Load had to leave out. Err never quotes
// the file's contents.
type Problem struct {
	Path string
	Err  error
}

// Set is a collection of torrents indexed for Find. It is safe for concurrent
// use.
type Set struct {
	all    []*Torrent // copies included
	byName map[nameKey][]*entry
	bySize map[int64][]*entry
}

// Len returns the number of distinct video names and sizes in the torrents.
func (s *Set) Len() int { return len(s.byName) }

// Video is a name and size that at least one torrent has a video of.
type Video struct {
	Name string // NFC
	Size int64
}

// Videos lists every distinct name and size, in a fixed order.
func (s *Set) Videos() []Video {
	list := make([]Video, 0, len(s.byName))
	for k := range s.byName {
		list = append(list, Video{Name: k.name, Size: k.size})
	}
	slices.SortFunc(list, func(a, b Video) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), cmp.Compare(a.Size, b.Size))
	})
	return list
}

// Torrents returns what the set was made of, copies included.
func (s *Set) Torrents() []*Torrent {
	if s == nil {
		return nil
	}
	return slices.Clip(s.all)
}

// Order compares two copies of a torrent that both have descriptive data and
// were made at the same time. The one that sorts first is used.
type Order func(a, b *Torrent) int

// Merge returns one torrent per ID, in the order of the first copy: the one with
// descriptive data, of those the newest, of those the first by order. So the
// result does not depend on the order of the list.
func Merge(list []*Torrent, order Order) []*Torrent {
	copies := map[string][]*Torrent{}
	var ids []string
	for _, t := range list {
		if copies[t.ID] == nil {
			ids = append(ids, t.ID)
		}
		copies[t.ID] = append(copies[t.ID], t)
	}
	out := make([]*Torrent, 0, len(ids))
	for _, id := range ids {
		out = append(out, pick(copies[id], order))
	}
	return out
}

func pick(copies []*Torrent, order Order) *Torrent {
	best := slices.MinFunc(copies, func(a, b *Torrent) int {
		switch {
		case a.Meta == nil && b.Meta == nil:
			return b.Created.Compare(a.Created)
		case a.Meta == nil:
			return 1
		case b.Meta == nil:
			return -1
		}
		if c := b.Created.Compare(a.Created); c != 0 {
			return c
		}
		return order(a, b)
	})
	if best.hasPieces() {
		return best
	}
	// Another copy may still tell how to check the contents.
	for _, t := range copies {
		if t.hasPieces() {
			merged := *best
			merged.Files = t.Files
			return &merged
		}
	}
	return best
}

func (t *Torrent) hasPieces() bool {
	return slices.ContainsFunc(t.Files, func(f File) bool { return f.piece != nil })
}

// ByText is an Order: any fixed one will do.
func ByText(a, b *Torrent) int {
	text := func(m *Meta) string {
		return fmt.Sprintf("%q %q %q %q %d %t", m.Title, m.Description, m.CoverURL, m.Tags, m.DurationSec, m.DurationExact)
	}
	return strings.Compare(text(a.Meta), text(b.Meta))
}

type nameKey struct {
	name string // NFC
	size int64
}

type entry struct {
	torrent *Torrent
	file    File
	name    string // NFC
	pack    bool
	stored  bool // nothing is there to check the contents with
}

// Load reads the torrents in paths: folders are searched recursively for
// *.torrent, without following symlinked folders inside them, and a file is
// read whatever its extension. A path that cannot be opened is an error; a bad
// torrent or an unreadable subfolder is a Problem.
func Load(ctx context.Context, paths []string) (*Set, []Problem, error) {
	files, problems, err := findTorrents(ctx, paths)
	if err != nil {
		return nil, nil, err
	}
	var torrents []*Torrent
	for _, name := range files {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		t, err := readFile(name)
		if err != nil {
			problems = append(problems, Problem{Path: name, Err: withoutPath(err)})
			continue
		}
		torrents = append(torrents, t)
	}
	return NewSet(torrents, ByText), problems, nil
}

func findTorrents(ctx context.Context, paths []string) (files []string, problems []Problem, err error) {
	seen := map[string]bool{} // resolved paths, for overlapping arguments
	firstTime := func(resolved string) bool {
		if seen[resolved] {
			return false
		}
		seen[resolved] = true
		return true
	}
	for _, given := range paths {
		info, err := os.Stat(given)
		if err != nil {
			return nil, nil, err
		}
		root, err := filepath.EvalSymlinks(given)
		if err != nil {
			return nil, nil, err
		}
		if root, err = filepath.Abs(root); err != nil {
			return nil, nil, err
		}
		if !info.IsDir() {
			if !info.Mode().IsRegular() {
				return nil, nil, fmt.Errorf("%s: not a file or folder", given)
			}
			if firstTime(root) {
				files = append(files, given)
			}
			continue
		}
		err = filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			shown := name
			if rel, relErr := filepath.Rel(root, name); relErr == nil {
				shown = filepath.Join(given, rel)
			}
			if err != nil {
				if name == root {
					return err
				}
				if firstTime(name) {
					problems = append(problems, Problem{Path: shown, Err: withoutPath(err)})
				}
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() || !strings.EqualFold(filepath.Ext(name), ".torrent") {
				return nil
			}
			resolved := name
			if d.Type()&fs.ModeSymlink != 0 {
				target, err := os.Stat(name)
				if err == nil && !target.Mode().IsRegular() {
					return nil
				}
				if err == nil {
					resolved, err = filepath.EvalSymlinks(name)
				}
				if err != nil {
					if firstTime(name) {
						problems = append(problems, Problem{Path: shown, Err: withoutPath(err)})
					}
					return nil
				}
			} else if !d.Type().IsRegular() {
				return nil
			}
			if firstTime(resolved) {
				files = append(files, shown)
			}
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
	}
	return files, problems, nil
}

func readFile(name string) (*Torrent, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

// withoutPath drops the path an os error repeats; Problem.Path has it.
func withoutPath(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	return err
}

// NewSet indexes torrents. Copies of one torrent count once, see Merge.
func NewSet(torrents []*Torrent, order Order) *Set {
	s := &Set{all: torrents, byName: map[nameKey][]*entry{}, bySize: map[int64][]*entry{}}
	for _, t := range Merge(torrents, order) {
		stored := t.Stored && !t.hasPieces()
		for _, f := range t.Videos() {
			// An empty file says nothing about which video it is.
			if f.Size == 0 {
				continue
			}
			e := &entry{torrent: t, file: f, name: norm.NFC.String(f.Name), pack: t.Pack, stored: stored}
			key := nameKey{e.name, f.Size}
			s.byName[key] = append(s.byName[key], e)
			s.bySize[f.Size] = append(s.bySize[f.Size], e)
		}
	}
	return s
}

// Query describes a video. Name is its base name. Open gives access to its
// contents and may be nil when they cannot be read here.
type Query struct {
	Name string
	Size int64
	Open func() (io.ReadSeekCloser, error)
}

// Method says how a torrent file was matched to a video.
type Method string

// The methods, strictest first. MethodSize is not verified: the caller needs
// more evidence before using such a hit.
const (
	MethodExact Method = "exact" // same name and size
	MethodPiece Method = "piece" // same size, and one piece has the right hash
	MethodSize  Method = "size"  // same size only
)

// Hit is a torrent file that may be the video. Pack is set when its torrent
// holds more than that video, so that its text is not about the video alone.
type Hit struct {
	Torrent *Torrent
	File    File
	Method  Method
	Pack    bool
}

// Find returns the torrent files that match a video, all by the same method.
//
// Exact and piece hits come from single-video torrents if any match, else from
// packs, so more than one hit means the choice is ambiguous. When only packs
// match exactly, a single-video torrent that passes the piece check still wins.
//
// Size hits are returned when q.Open is nil, or when a stored torrent has a
// file of that size, whose contents cannot be checked. They list every torrent
// file of that size that the check did not rule out, packs included, with
// single-video torrents first.
//
// An error means the video could not be read or ctx ended.
func (s *Set) Find(ctx context.Context, q Query) (hits []Hit, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if q.Size <= 0 {
		return nil, nil
	}
	exactSingles, exactPacks := split(s.byName[nameKey{norm.NFC.String(validName(q.Name)), q.Size}])
	if len(exactSingles) > 0 {
		return toHits(exactSingles, MethodExact), nil
	}
	singles, packs := split(s.bySize[q.Size])
	if q.Open == nil {
		if len(exactPacks) > 0 {
			return toHits(exactPacks, MethodExact), nil
		}
		return toHits(append(singles, packs...), MethodSize), nil
	}

	v := &verifier{ctx: ctx, open: q.Open, sums: map[span][sha1.Size]byte{}, wrong: map[*entry]bool{}}
	defer v.close()
	passed, err := v.filter(singles)
	if err != nil && (len(exactPacks) == 0 || ctx.Err() != nil) {
		return nil, err
	}
	if len(passed) > 0 {
		return toHits(s.withStored(passed), MethodPiece), nil
	}
	if len(exactPacks) > 0 {
		return toHits(exactPacks, MethodExact), nil
	}
	if passed, err = v.filter(packs); err != nil {
		return nil, err
	}
	if len(passed) > 0 {
		return toHits(s.withStored(passed), MethodPiece), nil
	}
	left := slices.DeleteFunc(append(singles, packs...), func(e *entry) bool { return v.wrong[e] })
	if !slices.ContainsFunc(left, func(e *entry) bool { return e.stored }) {
		return nil, nil
	}
	return toHits(left, MethodSize), nil
}

// withStored adds the files of stored torrents that have the name and size of a
// checked one, so are the same file. Then single-video torrents go first again.
func (s *Set) withStored(passed []*entry) []*entry {
	out := passed
	seen := map[nameKey]bool{}
	for _, e := range passed {
		key := nameKey{e.name, e.file.Size}
		if seen[key] {
			continue
		}
		seen[key] = true
		for _, other := range s.byName[key] {
			if other.stored && !slices.Contains(out, other) {
				out = append(out, other)
			}
		}
	}
	if singles, _ := split(out); len(singles) > 0 {
		return singles
	}
	return out
}

func split(entries []*entry) (singles, packs []*entry) {
	for _, e := range entries {
		if e.pack {
			packs = append(packs, e)
		} else {
			singles = append(singles, e)
		}
	}
	return singles, packs
}

// toHits lists a file once when its torrent holds it in several folders, but
// not for MethodSize: which of them it is would then stay open.
func toHits(entries []*entry, method Method) []Hit {
	type key struct {
		torrent *Torrent
		name    string
	}
	seen := map[key]bool{}
	var hits []Hit
	for _, e := range entries {
		k := key{e.torrent, e.name}
		if seen[k] && method != MethodSize {
			continue
		}
		seen[k] = true
		hits = append(hits, Hit{Torrent: e.torrent, File: e.file, Method: method, Pack: e.pack})
	}
	return hits
}

// maxReads bounds the pieces read of one video: a hostile torrent can list
// thousands of files of one size, each with its own piece.
const maxReads = 16

type span struct{ offset, length int64 }

// verifier hashes pieces of one video, opening it only when needed and reading
// each piece once.
type verifier struct {
	ctx  context.Context
	open func() (io.ReadSeekCloser, error)
	file io.ReadSeekCloser
	sums map[span][sha1.Size]byte
	// wrong holds the entries that turned out to have other contents.
	wrong map[*entry]bool
}

func (v *verifier) close() {
	if v.file != nil {
		_ = v.file.Close()
	}
}

func (v *verifier) filter(entries []*entry) ([]*entry, error) {
	var passed []*entry
	for _, e := range entries {
		p := e.file.piece
		if p == nil {
			continue
		}
		s := span{p.offset, p.length}
		if _, done := v.sums[s]; !done && len(v.sums) >= maxReads {
			continue
		}
		sum, err := v.sum(s)
		if errors.Is(err, io.EOF) {
			v.wrong[e] = true
			continue // shorter than the caller said, so not this file
		}
		if err != nil {
			return nil, err
		}
		if sum != p.sum {
			v.wrong[e] = true
			continue
		}
		passed = append(passed, e)
	}
	return passed, nil
}

func (v *verifier) sum(s span) (sum [sha1.Size]byte, err error) {
	if sum, ok := v.sums[s]; ok {
		return sum, nil
	}
	if v.file == nil {
		if v.file, err = v.open(); err != nil {
			v.file = nil
			return sum, err
		}
	}
	if _, err = v.file.Seek(s.offset, io.SeekStart); err != nil {
		return sum, err
	}
	h := sha1.New()
	if _, err = io.CopyN(h, ctxReader{v.ctx, v.file}, s.length); err != nil {
		return sum, err
	}
	copy(sum[:], h.Sum(nil))
	v.sums[s] = sum
	return sum, nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r ctxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
