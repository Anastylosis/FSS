// Package torrent reads .torrent files and finds which of them holds a given
// video. It never contacts a tracker, and it drops the tracker addresses and
// the comment while parsing, because they carry the user's personal token. They
// are looked at once, to drop a cover link that would name the tracker's site.
// A cover link that holds the infohash is dropped as well.
package torrent

import (
	"bytes"
	"crypto/sha1" // BitTorrent v1 piece hashes are SHA-1
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/Anastylosis/FSS/internal/videoext"
)

const (
	maxFileSize    = 16 << 20
	maxPieceLength = 512 << 20
	maxUnixTime    = 253402300799 // end of year 9999
	maxFiles       = 100_000
	maxTags        = 1000
	maxText        = 256 << 10 // of one text in the metadata
)

var (
	errTooLarge    = errors.New("larger than 16 MB")
	errTrailing    = errors.New("unexpected data after the torrent")
	errNoInfo      = errors.New("no info dictionary")
	errNoName      = errors.New("no name")
	errNoLength    = errors.New("a file without a length")
	errNoFiles     = errors.New("no files")
	errManyFiles   = errors.New("too many files")
	errBothLayouts = errors.New("both a single file and a file list")
	errPieceLength = errors.New("invalid piece length")
	errPieceCount  = errors.New("piece hashes do not fit the file sizes")
)

// File is one file of a torrent. Name is its base name, without folders, and
// is untrusted: compare it, never build a path from it.
type File struct {
	Name string
	Size int64

	aux   bool        // padding or symlink, not real content
	piece *pieceCheck // nil when no full piece lies inside the file
	root  string      // the v2 hash of the contents, only while parsing
}

// pieceCheck is the one piece used to verify a file. It is kept instead of the
// whole hash list, and behind a pointer so that printing a File omits the hash.
type pieceCheck struct {
	offset, length int64 // within the file
	sum            [sha1.Size]byte
}

// Meta is the descriptive data some trackers add to their torrents, as found.
// The other fields are for torrentmeta.Clean, whose result has no raw text left.
type Meta struct {
	Title, Description, CoverURL string
	Tags                         []string

	Clean         bool
	DurationSec   int
	DurationExact bool
}

// Torrent is a parsed torrent. Meta is nil when it has no descriptive data,
// and Created is zero when the date is missing or absurd.
type Torrent struct {
	Name    string
	Files   []File
	Meta    *Meta
	Created time.Time

	// ID is the same for copies of one torrent: the same names, sizes and contents,
	// cut into the same pieces. It is not made from the infohash and does not
	// lead to it.
	ID string
	// Copies holds the texts that Meta was put together from, for a stored torrent.
	Copies []Copy
	// Pack is set when the torrent holds more than one video, so that its text
	// is not about a video alone.
	Pack bool
	// Stored is set for a torrent that comes from a database: it has only its
	// videos and nothing to check their contents with.
	Stored bool
}

// Copy is what copies of one torrent can differ in.
type Copy struct {
	Created time.Time
	Meta    *Meta
}

// Videos returns the video files, without padding files.
func (t *Torrent) Videos() []File {
	var videos []File
	for _, f := range t.Files {
		if f.isVideo() {
			videos = append(videos, f)
		}
	}
	return videos
}

// otherVideos are videos that fss does not handle itself, and disc images. They
// still make a torrent a pack.
var otherVideos = map[string]bool{
	".3g2": true, ".3gp": true, ".asf": true, ".divx": true, ".f4v": true, ".iso": true, ".m2ts": true, ".m2v": true,
	".mts": true, ".mxf": true, ".ogm": true, ".ogv": true, ".qt": true, ".rm": true, ".rmvb": true, ".vob": true,
}

var archives = map[string]bool{".7z": true, ".rar": true, ".tar": true, ".zip": true}

// isPack reports whether the text of the torrent describes more than one video.
// An archive larger than the video is taken for the main content.
func (t *Torrent) isPack() bool {
	videos := 0
	var size, archive int64
	for _, f := range t.Files {
		ext := strings.ToLower(path.Ext(f.Name))
		switch {
		case f.aux:
		case videoext.Is(ext):
			videos++
			size = f.Size
		case otherVideos[ext]:
			videos++
		case archives[ext]:
			archive = max(archive, f.Size)
		}
	}
	return videos > 1 || archive > size
}

// setID hashes the names, the sizes and the contents. With v1 pieces, those are
// the piece hashes and where each file begins; in a v2 torrent, the hash of each
// file. Everything else in the torrent, and the order of its keys, is left out.
func (t *Torrent) setID(pieceLength int64, pieces []byte) {
	files := make([]string, 0, len(t.Files))
	start := int64(0)
	for i := range t.Files {
		f := &t.Files[i]
		at := int64(-1)
		if pieces != nil {
			at, f.root = start, ""
		}
		if !f.aux {
			files = append(files, fmt.Sprintf("%q %d %d %x\n", norm.NFC.String(f.Name), f.Size, at, f.root))
		}
		start += f.Size
		f.root = ""
	}
	slices.Sort(files)
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%q %d %d\n", norm.NFC.String(t.Name), pieceLength, len(files))
	for _, f := range files {
		_, _ = io.WriteString(h, f)
	}
	_, _ = h.Write(pieces)
	t.ID = hex.EncodeToString(h.Sum(nil))
}

// validName is applied to every name before it is compared, on both sides: a
// database keeps text only if it is valid UTF-8.
func validName(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }

func (f File) isVideo() bool {
	return !f.aux && videoext.Is(path.Ext(f.Name))
}

// Parse reads one torrent. The result does not alias data. Errors never quote
// the input.
func Parse(data []byte) (*Torrent, error) {
	if len(data) > maxFileSize {
		return nil, errTooLarge
	}
	d := &decoder{data: data}
	t := &Torrent{}
	hasInfo := false
	var info []byte
	var tracker siteSet
	err := d.fields([]string{"info", "metadata", "creation date", "announce", "announce-list", "comment", "comment.utf-8", "publisher-url"}, func(key string) error {
		switch key {
		case "announce", "announce-list", "comment", "comment.utf-8", "publisher-url":
			return tracker.read(d)
		case "info":
			hasInfo = true
			start := d.pos
			if err := t.readInfo(d); err != nil {
				return err
			}
			info = data[start:d.pos]
			return nil
		case "metadata":
			var err error
			t.Meta, err = readMeta(d)
			return err
		default:
			var err error
			t.Created, err = readDate(d)
			return err
		}
	})
	switch {
	case err != nil:
		return nil, err
	case len(bytes.Trim(data[d.pos:], "\r\n")) > 0:
		return nil, errTrailing
	case !hasInfo:
		return nil, errNoInfo
	}
	if t.Meta != nil && (tracker.has(t.Meta.CoverURL) || namesTorrent(t.Meta.CoverURL, info)) {
		t.Meta.CoverURL = ""
	}
	t.Pack = t.isPack()
	return t, nil
}

func readDate(d *decoder) (time.Time, error) {
	if !d.isKind('i') {
		return time.Time{}, d.skip()
	}
	n, err := d.int()
	if errors.Is(err, errRange) {
		return time.Time{}, nil
	}
	if err != nil || n <= 0 || n > maxUnixTime {
		return time.Time{}, err
	}
	return time.Unix(n, 0).UTC(), nil
}

// readMeta reads the non-standard metadata dict. No specification covers it,
// so a value of another type is ignored rather than refused.
func readMeta(d *decoder) (*Meta, error) {
	if !d.isKind('d') {
		return nil, d.skip()
	}
	m := &Meta{}
	text := func(dst *string) error {
		if !d.isString() {
			return d.skip()
		}
		b, err := d.str()
		*dst = strings.ToValidUTF8(string(b[:min(len(b), maxText)]), "\uFFFD")
		return err
	}
	err := d.fields([]string{"title", "description", "cover url", "taglist"}, func(key string) error {
		switch key {
		case "title":
			return text(&m.Title)
		case "description":
			return text(&m.Description)
		case "cover url":
			return text(&m.CoverURL)
		}
		if !d.isKind('l') {
			return d.skip()
		}
		return d.list(func() error {
			if len(m.Tags) >= maxTags {
				return d.skip()
			}
			var tag string
			err := text(&tag)
			if tag != "" {
				m.Tags = append(m.Tags, tag)
			}
			return err
		})
	})
	if err != nil {
		return nil, err
	}
	if m.Title == "" && m.Description == "" && m.CoverURL == "" && len(m.Tags) == 0 {
		return nil, nil
	}
	return m, nil
}

func (t *Torrent) readInfo(d *decoder) error {
	var (
		name, nameUTF8                                    []byte
		pieces                                            []byte
		pieceLength, length                               int64
		hasPieces, hasPieceLength, hasLength, hasFileList bool
		files, tree                                       []File
	)
	known := []string{"name", "name.utf-8", "piece length", "pieces", "length", "files", "file tree"}
	err := d.fields(known, func(key string) (err error) {
		switch key {
		case "name":
			name, err = d.str()
		case "name.utf-8":
			nameUTF8, err = d.str()
		case "piece length":
			hasPieceLength = true
			pieceLength, err = d.int()
		case "pieces":
			hasPieces = true
			pieces, err = d.str()
		case "length":
			hasLength = true
			length, err = d.size()
		case "files":
			hasFileList = true
			files, err = readFiles(d)
		case "file tree":
			tree, err = readTree(d, nil, "")
		}
		return err
	})
	if err != nil {
		return err
	}

	t.Name = preferUTF8(nameUTF8, name)
	if t.Name == "" {
		return errNoName
	}
	switch {
	case hasLength && hasFileList:
		return errBothLayouts
	case hasLength:
		t.Files = []File{{Name: t.Name, Size: length}}
	case hasFileList:
		t.Files = files
	default:
		// A v2-only torrent: names and sizes, but no v1 hashes to check.
		t.Files = tree
		hasPieces = false
	}
	if len(t.Files) == 0 {
		return errNoFiles
	}
	t.Name = validName(t.Name)
	for i := range t.Files {
		t.Files[i].Name = validName(t.Files[i].Name)
	}
	if (hasPieces || hasPieceLength) && (pieceLength <= 0 || pieceLength > maxPieceLength) {
		return errPieceLength
	}
	total, err := totalSize(t.Files)
	if err != nil {
		return err
	}
	if !hasPieces {
		t.setID(pieceLength, nil)
		return nil
	}
	count := total / pieceLength
	if total%pieceLength != 0 {
		count++
	}
	if len(pieces)%sha1.Size != 0 || int64(len(pieces)/sha1.Size) != count {
		return errPieceCount
	}
	t.setID(pieceLength, pieces)
	setPieces(t.Files, pieces, pieceLength)
	return nil
}

func totalSize(files []File) (int64, error) {
	var total int64
	for _, f := range files {
		if f.Size > math.MaxInt64-total {
			return 0, errRange
		}
		total += f.Size
	}
	return total, nil
}

// setPieces picks, for each video, the full piece inside it nearest its middle.
// Offsets count every file, padding included.
func setPieces(files []File, pieces []byte, pieceLength int64) {
	var start int64
	for i := range files {
		f := &files[i]
		end := start + f.Size
		if f.isVideo() {
			first := start / pieceLength
			if start%pieceLength != 0 {
				first++
			}
			last := end/pieceLength - 1
			if first <= last {
				n := min(max((start+f.Size/2)/pieceLength, first), last)
				f.piece = &pieceCheck{offset: n*pieceLength - start, length: pieceLength}
				copy(f.piece.sum[:], pieces[n*sha1.Size:])
			}
		}
		start = end
	}
}

func readFiles(d *decoder) ([]File, error) {
	var files []File
	err := d.list(func() error {
		var (
			name, nameUTF8, attr []byte
			size                 int64
			hasSize              bool
		)
		err := d.fields([]string{"length", "path", "path.utf-8", "attr"}, func(key string) (err error) {
			switch key {
			case "length":
				hasSize = true
				size, err = d.size()
			case "path":
				name, err = lastElement(d)
			case "path.utf-8":
				nameUTF8, err = lastElement(d)
			case "attr":
				attr, err = d.str()
			}
			return err
		})
		if err != nil {
			return err
		}
		f := newFile(preferUTF8(nameUTF8, name), size, attr)
		if f.Name == "" {
			return errNoName
		}
		if !hasSize && !f.aux {
			return errNoLength
		}
		if len(files) >= maxFiles {
			return errManyFiles
		}
		files = append(files, f)
		return nil
	})
	return files, err
}

func lastElement(d *decoder) (last []byte, err error) {
	err = d.list(func() error {
		var err error
		last, err = d.str()
		return err
	})
	return last, err
}

// readTree reads a v2 "file tree": folders are dicts keyed by name, and a file
// is a dict whose only key is empty. Keys must ascend, as the format demands,
// which also rules out duplicates.
func readTree(d *decoder, files []File, name string) ([]File, error) {
	prev, first := "", true
	err := d.dict(func(key []byte) (err error) {
		k := string(key)
		if !first && (k <= prev || prev == "") {
			return errSyntax
		}
		prev, first = k, false
		if k != "" {
			files, err = readTree(d, files, k)
			return err
		}
		if name == "" {
			return errNoName
		}
		var (
			attr, root []byte
			size       int64
			hasSize    bool
		)
		err = d.fields([]string{"length", "attr", "pieces root"}, func(key string) (err error) {
			switch key {
			case "length":
				hasSize = true
				size, err = d.size()
			case "attr":
				attr, err = d.str()
			case "pieces root":
				if !d.isString() {
					return d.skip()
				}
				root, err = d.str()
			}
			return err
		})
		if err != nil {
			return err
		}
		f := newFile(name, size, attr)
		f.root = string(root)
		if !hasSize && !f.aux {
			return errNoLength
		}
		if len(files) >= maxFiles {
			return errManyFiles
		}
		files = append(files, f)
		return nil
	})
	return files, err
}

// newFile recognises padding by the BEP 47 attribute or by the name older
// clients gave it, and symlinks by their attribute.
func newFile(name string, size int64, attr []byte) File {
	return File{
		Name: name,
		Size: size,
		aux:  strings.ContainsAny(string(attr), "pl") || strings.HasPrefix(name, "_____padding_file_"),
	}
}

func preferUTF8(marked, plain []byte) string {
	if len(marked) > 0 && utf8.Valid(marked) {
		return string(marked)
	}
	return string(plain)
}
