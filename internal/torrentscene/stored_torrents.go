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
	kept.Copies = []torrent.Copy{{Created: t.Created, Meta: kept.Meta}}
	return kept
}

// Merge returns the torrents to store when fresh ones are added to old ones. The
// order in which torrents are added makes no difference, and neither does adding
// one again.
func Merge(old, fresh []*torrent.Torrent) []*torrent.Torrent {
	var list []*torrent.Torrent
	for _, copies := range byID(append(slices.Clip(old), fresh...)) {
		if t := joinCopies(copies); len(t.Files) > 0 {
			list = append(list, t)
		}
	}
	return list
}

// byID groups the copies of each torrent, in the order of their first one.
func byID(list []*torrent.Torrent) [][]*torrent.Torrent {
	var groups [][]*torrent.Torrent
	at := make(map[string]int, len(list))
	for _, t := range list {
		i, ok := at[t.ID]
		if !ok {
			i = len(groups)
			at[t.ID], groups = i, append(groups, nil)
		}
		groups[i] = append(groups[i], t)
	}
	return groups
}

// joinCopies is Keep for all copies of one torrent.
func joinCopies(copies []*torrent.Torrent) *torrent.Torrent {
	if len(copies) == 1 {
		return Keep(copies[0])
	}
	out := *Keep(copies[0])
	var texts []torrent.Copy
	for _, t := range copies {
		texts = append(texts, Keep(t).Copies...)
	}
	setCopies(&out, texts)
	return &out
}

// storedTorrent is the JSON form of what Keep returns.
type storedTorrent struct {
	Pack   bool         `json:"pack,omitempty"`
	Name   string       `json:"name,omitempty"`
	Files  []storedFile `json:"files"`
	Copies []storedCopy `json:"copies"`
}

type storedCopy struct {
	Created int64       `json:"created,omitempty"` // Unix time
	Meta    *storedMeta `json:"meta,omitempty"`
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
	for _, c := range t.Copies {
		var sc storedCopy
		if !c.Created.IsZero() {
			sc.Created = c.Created.Unix()
		}
		if m := c.Meta; m != nil {
			sc.Meta = &storedMeta{
				Title: m.Title, Description: m.Description, CoverURL: m.CoverURL, Tags: m.Tags,
				DurationSec: m.DurationSec, DurationExact: m.DurationExact,
			}
		}
		s.Copies = append(s.Copies, sc)
	}
	for _, f := range t.Files {
		s.Files = append(s.Files, storedFile{Name: f.Name, Size: f.Size})
	}
	return json.Marshal(s)
}

// Decode reads what Encode returned for the torrent with this ID. Its errors do
// not quote the data.
func Decode(id string, data json.RawMessage) (*torrent.Torrent, error) {
	var s storedTorrent
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("stored torrent %q: not the expected JSON", id)
	}
	if len(s.Files) == 0 || len(s.Copies) == 0 {
		return nil, fmt.Errorf("stored torrent %q: incomplete", id)
	}
	t := &torrent.Torrent{ID: id, Pack: s.Pack, Name: s.Name, Stored: true}
	for _, f := range s.Files {
		if f.Name == "" || f.Size <= 0 {
			return nil, fmt.Errorf("stored torrent %q: a file without a name or size", id)
		}
		t.Files = append(t.Files, torrent.File{Name: f.Name, Size: f.Size})
	}
	var copies []torrent.Copy
	for _, sc := range s.Copies {
		var c torrent.Copy
		if sc.Created != 0 {
			c.Created = time.Unix(sc.Created, 0).UTC()
		}
		if m := sc.Meta; m != nil {
			c.Meta = &torrent.Meta{
				Clean: true, Title: m.Title, Description: m.Description, CoverURL: m.CoverURL, Tags: m.Tags,
				DurationSec: m.DurationSec, DurationExact: m.DurationExact,
			}
		}
		copies = append(copies, c)
	}
	setCopies(t, copies)
	return t, nil
}
