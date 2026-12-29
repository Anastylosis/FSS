package torrentscene

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/Anastylosis/FSS/internal/torrent"
	"github.com/Anastylosis/FSS/internal/torrentmeta"
)

// Keep reduces a torrent to what a Resolver uses and a database may hold: the
// names and sizes of its videos, and its cleaned text. The text is kept instead
// of the fields read from it, because reading it depends on the performers a
// server knows.
func Keep(t *torrent.Torrent) *torrent.Torrent {
	if t.Stored {
		return t
	}
	kept := &torrent.Torrent{ID: t.ID, Pack: t.Pack, Created: t.Created, Stored: true}
	for _, f := range t.Videos() {
		if f.Size > 0 {
			kept.Files = append(kept.Files, torrent.File{Name: norm.NFC.String(f.Name), Size: f.Size})
		}
	}
	slices.SortFunc(kept.Files, func(a, b torrent.File) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), cmp.Compare(a.Size, b.Size))
	})
	if t.Meta != nil {
		m := torrentmeta.Clean(*t.Meta)
		kept.Meta = &m
	}
	if t.Pack { // only its files are described, with these as hints
		kept.Name = torrentmeta.CleanName(t.Name)
		if m := kept.Meta; m != nil {
			m.Description, m.CoverURL, m.DurationSec, m.DurationExact = "", "", 0, false
		}
	}
	return kept
}

// Merge returns the torrents to store when fresh ones are added to old ones. The
// order in which torrents are added makes no difference, and neither does adding
// one again.
func Merge(old, fresh []*torrent.Torrent) []*torrent.Torrent {
	var list []*torrent.Torrent
	for _, t := range append(old[:len(old):len(old)], fresh...) {
		if t = Keep(t); len(t.Files) > 0 {
			list = append(list, t)
		}
	}
	return torrent.Merge(list, byKeptText)
}

// byKeptText compares what is kept, so that it decides the same for a file and
// for its stored form.
func byKeptText(a, b *torrent.Torrent) int {
	return torrent.ByText(Keep(a), Keep(b))
}

// storedTorrent is the JSON form of what Keep returns.
type storedTorrent struct {
	Pack    bool         `json:"pack,omitempty"`
	Name    string       `json:"name,omitempty"`
	Created int64        `json:"created,omitempty"` // Unix time
	Meta    *storedMeta  `json:"meta,omitempty"`
	Files   []storedFile `json:"files"`
}

type storedMeta struct {
	Title         string   `json:"title,omitempty"`
	Description   string   `json:"description,omitempty"`
	CoverURL      string   `json:"coverUrl,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	DurationSec   int      `json:"durationSec,omitempty"`
	DurationExact bool     `json:"durationExact,omitempty"`
}

type storedFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// Encode returns the data to store for a torrent, which Keep reduces first.
func Encode(t *torrent.Torrent) (json.RawMessage, error) {
	t = Keep(t)
	s := storedTorrent{Pack: t.Pack, Name: t.Name}
	if !t.Created.IsZero() {
		s.Created = t.Created.Unix()
	}
	if m := t.Meta; m != nil {
		s.Meta = &storedMeta{
			Title: m.Title, Description: m.Description, CoverURL: m.CoverURL, Tags: m.Tags,
			DurationSec: m.DurationSec, DurationExact: m.DurationExact,
		}
	}
	for _, f := range t.Files {
		s.Files = append(s.Files, storedFile{Name: f.Name, Size: f.Size})
	}
	return json.Marshal(s)
}

// Decode reads what Encode returned for the torrent with this ID.
func Decode(id string, data json.RawMessage) (*torrent.Torrent, error) {
	var s storedTorrent
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("stored torrent %s: %w", id, err)
	}
	t := &torrent.Torrent{ID: id, Pack: s.Pack, Name: s.Name, Stored: true}
	if s.Created != 0 {
		t.Created = time.Unix(s.Created, 0).UTC()
	}
	if m := s.Meta; m != nil {
		t.Meta = &torrent.Meta{
			Clean: true, Title: m.Title, Description: m.Description, CoverURL: m.CoverURL, Tags: m.Tags,
			DurationSec: m.DurationSec, DurationExact: m.DurationExact,
		}
	}
	for _, f := range s.Files {
		t.Files = append(t.Files, torrent.File{Name: f.Name, Size: f.Size})
	}
	return t, nil
}
