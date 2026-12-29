package torrentscene

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/Anastylosis/FSS/internal/torrent"
	"github.com/Anastylosis/FSS/internal/torrentmeta"
)

// Record is what is kept of the torrents that have one video, so that they are
// no longer needed. It holds what is not certain as such, and nothing that
// leads to a torrent or a tracker.
type Record struct {
	Name string // NFC
	Size int64

	// Status is StatusMatched, StatusPack or StatusAmbiguous. Any other value
	// is taken for StatusAmbiguous.
	Status   Status
	Pack     bool // only packs have it
	NameOnly bool // a torrent without metadata: only the file name describes it
	// Shared is true when several files have this name and size. The size alone
	// is then no evidence.
	Shared bool
	// Sources tells the torrents of this record apart.
	Sources []string

	// Fields is empty unless Status is StatusMatched, but for the names that
	// are only possible or ambiguous.
	Fields torrentmeta.Fields
}

// Records describes every video of set. The names a server knows play no part:
// they can change after the record is made.
func Records(ctx context.Context, set *torrent.Set) ([]Record, error) {
	r := New(set, nil)
	var list []Record
	for _, v := range set.Videos() {
		hits, err := set.Find(ctx, torrent.Query{Name: v.Name, Size: v.Size})
		if err != nil {
			return nil, err
		}
		if len(hits) == 0 {
			continue
		}
		out, err := r.Resolve(ctx, Video{Name: v.Name, Size: v.Size})
		if err != nil {
			return nil, err
		}
		rec := Record{Name: v.Name, Size: v.Size, Status: out.Status, Pack: out.Pack, Shared: v.Shared}
		for _, h := range hits {
			rec.Sources = append(rec.Sources, sourceID(h.Torrent))
		}
		slices.Sort(rec.Sources)
		rec.Sources = slices.Compact(rec.Sources)
		if out.Status == StatusMatched {
			rec.Fields = out.text
		}
		rec.NameOnly = !out.Pack && len(hits) == 1 && hits[0].Torrent.Meta == nil
		rec.Fields.Performers = distinct(rec.Fields.Performers)
		rec.Fields.Tags = distinct(rec.Fields.Tags)
		rec.Fields.Possible, rec.Fields.Ambiguous = distinct(out.Possible), distinct(out.Ambiguous)
		list = append(list, rec)
	}
	return list, nil
}

// sourceID is the same for a torrent that is read again, also when its tags or
// its description were edited. It is made only of the names, sizes and title,
// so it cannot be traced to the torrent's infohash.
func sourceID(t *torrent.Torrent) string {
	h := sha256.New()
	title := ""
	if t.Meta != nil {
		title = t.Meta.Title
	}
	_, _ = fmt.Fprintf(h, "%q %q\n", t.Name, title)
	for _, f := range t.Files {
		_, _ = fmt.Fprintf(h, "%q %d\n", f.Name, f.Size)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func distinct(list []string) []string {
	var out []string
	for _, s := range list {
		if s = strings.ToValidUTF8(s, "\uFFFD"); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// Update returns what to keep of a video when old is stored and fresh was just
// read. Torrents that come one after the other give what they would give
// together, and reading the same ones again changes nothing.
func (old Record) Update(fresh Record) Record {
	out := old.update(fresh)
	out.Shared = out.Shared || old.Shared || fresh.Shared
	return out
}

func (old Record) update(fresh Record) Record {
	switch {
	case old.Pack != fresh.Pack: // a torrent of the video alone goes first
		out := old
		if old.Pack {
			out = fresh
		}
		out.Shared = true
		return out
	case containsAll(fresh.Sources, old.Sources):
		return fresh
	case containsAll(old.Sources, fresh.Sources):
		return old
	}

	out := old
	out.Shared = true
	out.Sources = slices.Concat(old.Sources, fresh.Sources)
	slices.Sort(out.Sources)
	out.Sources = slices.Compact(out.Sources)
	agree := old.Pack && old.Status == fresh.Status &&
		(old.Status == StatusPack || old.Status == StatusMatched && sameFields(old.Fields, fresh.Fields))
	possible := distinct(slices.Concat(old.Fields.Possible, fresh.Fields.Possible))
	ambiguous := distinct(slices.Concat(old.Fields.Ambiguous, fresh.Fields.Ambiguous))
	if !agree {
		out.Status, out.NameOnly, out.Fields = StatusAmbiguous, false, torrentmeta.Fields{}
	}
	out.Fields.Possible, out.Fields.Ambiguous = possible, ambiguous
	return out
}

func containsAll(list, part []string) bool {
	return !slices.ContainsFunc(part, func(s string) bool { return !slices.Contains(list, s) })
}

// Equal reports whether two records say the same.
func (old Record) Equal(o Record) bool {
	a, b := old.Fields, o.Fields
	return old.Name == o.Name && old.Size == o.Size && old.Status == o.Status &&
		old.Pack == o.Pack && old.NameOnly == o.NameOnly && old.Shared == o.Shared && slices.Equal(old.Sources, o.Sources) &&
		a.Title == b.Title && a.Studio == b.Studio && a.StudioFromSite == b.StudioFromSite &&
		a.Description == b.Description && a.CoverURL == b.CoverURL && a.Date.Equal(b.Date) &&
		a.DurationSec == b.DurationSec && a.DurationExact == b.DurationExact &&
		slices.Equal(a.Performers, b.Performers) && slices.Equal(a.Tags, b.Tags) &&
		slices.Equal(a.Possible, b.Possible) && slices.Equal(a.Ambiguous, b.Ambiguous)
}

type savedKey struct {
	name string // NFC
	size int64
}

// Saved is a set of records indexed for Resolver.WithSaved.
type Saved struct {
	byName map[savedKey]*Record
	bySize map[int64][]*Record
}

// NewSaved indexes records.
func NewSaved(records []Record) *Saved {
	s := &Saved{byName: map[savedKey]*Record{}, bySize: map[int64][]*Record{}}
	for i := range records {
		rec := &records[i]
		s.byName[savedKey{rec.Name, rec.Size}] = rec
		s.bySize[rec.Size] = append(s.bySize[rec.Size], rec)
	}
	return s
}

// Len returns the number of records.
func (s *Saved) Len() int { return len(s.byName) }

// resolveSaved is Resolve for the records. They hold no piece to compare, so a
// renamed video needs the evidence that one which cannot be read needs.
func (r *Resolver) resolveSaved(v Video) Outcome {
	if rec := r.saved.byName[savedKey{norm.NFC.String(v.Name), v.Size}]; rec != nil {
		out := Outcome{Method: torrent.MethodExact, Pack: rec.Pack, Reason: reasonExact, evidence: reasonExact}
		f, usable := r.recorded(rec)
		if rec.Status != StatusMatched && rec.Status != StatusPack {
			reason := reasonDisagree
			if rec.Pack {
				reason = reasonPacksDisagree
			}
			return out.without(StatusAmbiguous, reason)
		}
		return out.with(f, usable, rec.NameOnly)
	}

	list := r.saved.bySize[v.Size]
	if len(list) == 0 {
		return Outcome{Status: StatusNone, Reason: reasonNone}
	}
	rec := list[0]
	out := Outcome{Method: torrent.MethodSize, Pack: rec.Pack}
	if len(list) > 1 || rec.Shared || rec.Status != StatusMatched && rec.Status != StatusPack {
		return out.without(StatusUnverified, reasonSizeTorrents)
	}
	f, usable := r.recorded(rec)
	return r.weigh(out, v, f, usable, rec.NameOnly)
}

// recorded returns the fields of a record, and whether they are enough to use.
// Of a file name that says too little, only the name is kept.
func (r *Resolver) recorded(rec *Record) (torrentmeta.Fields, bool) {
	if rec.Status == StatusMatched {
		return rec.Fields, true
	}
	f, _ := torrentmeta.FromFileName(rec.Name, nil, r.known)
	if f.Date.After(time.Now().Add(24 * time.Hour)) {
		f.Date = time.Time{}
	}
	f.Possible, f.Ambiguous = rec.Fields.Possible, rec.Fields.Ambiguous
	return f, false
}
