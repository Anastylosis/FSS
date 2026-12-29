// Package torrentscene decides which torrent, if any, describes a video, and
// turns what it says into a scene. When it is not sure, it gives no scene.
package torrentscene

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/Anastylosis/FSS/internal/names"
	"github.com/Anastylosis/FSS/internal/torrent"
	"github.com/Anastylosis/FSS/internal/torrentmeta"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
)

// ErrUnreadable marks an error about one video. Any other error from Resolve
// means that ctx ended.
var ErrUnreadable = errors.New("cannot read the video")

// Status is the result for one video. Only StatusMatched comes with a scene.
type Status string

// The statuses.
const (
	StatusMatched    Status = "matched"
	StatusPack       Status = "pack"       // found, but only a file name describes it, and that says too little
	StatusUnverified Status = "unverified" // the size fits, without enough other evidence
	StatusAmbiguous  Status = "ambiguous"  // several torrents fit
	StatusNone       Status = "none"
)

// The reasons are fixed texts, so nothing from a torrent can get into them.
const (
	reasonExact         = "same name and size"
	reasonPiece         = "same size and content, different name"
	reasonDuration      = "same size and duration"
	reasonName          = "same size, and the file name has a performer and the title"
	reasonPackSuffix    = "; described by its file name only"
	reasonNoSize        = "the video is empty or its size is unknown"
	reasonNone          = "no torrent has this file"
	reasonSingles       = "several torrents have this file"
	reasonPacksDisagree = "several packs have this file and describe it differently"
	reasonPack          = "in a pack, and the file name says too little"
	reasonNoText        = "the torrent and its file name say too little"
	reasonSizeTorrents  = "several torrents have a file of this size"
	reasonSizeFiles     = "several files in one pack have this size"
	reasonDurations     = "a torrent has this size, but another duration"
	reasonNoEvidence    = "a torrent has this size, but nothing else confirms it"
	reasonDisagree      = "several torrents have this file and describe it differently"
)

// Video is the video to describe. Name is its base name. DurationSec is zero
// when unknown. Open is nil when the contents cannot be read here.
type Video struct {
	Name        string
	Size        int64
	DurationSec float64
	Open        func() (io.ReadSeekCloser, error)
}

// Outcome is what Resolve found. Reason is a short text for the user.
type Outcome struct {
	Status Status
	Method torrent.Method // empty for StatusNone
	Pack   bool           // the torrent holds more than this video
	Reason string

	// Scene has no URL, site or duration: a torrent is not a store page, and
	// its duration is only evidence.
	Scene *match.MergedScene
	// FromTorrent holds the fields of Scene that the torrent filled, by the
	// names that --fields uses.
	FromTorrent map[string]bool
	// SiteStudio is true when the studio is only the name in a site tag: lower
	// case and run together, so not a name to create a studio with.
	SiteStudio bool

	// Possible and Ambiguous are names to report, never to write.
	Possible, Ambiguous []string

	// The rest is set only by Join. Stored is empty when no stored scene is part
	// of Scene; StoredNote then may say why one was left out. Method is empty
	// when only a stored scene describes the video.
	Stored           StoredMatch
	StoredConfidence match.MatchConfidence
	StoredScenes     []models.Scene
	StoredNote       string
	Candidates       int // for StatusAmbiguous: how many stored scenes fit

	text     torrentmeta.Fields // what the torrent says, also when that is too little
	evidence string             // why the torrent has this file; empty when that is not certain
}

// Resolver matches videos to a set of torrents. It is safe for concurrent use.
type Resolver struct {
	set   *torrent.Set
	saved *Saved
	known *names.Matcher
}

// New returns a Resolver. Both arguments may be nil.
func New(set *torrent.Set, known *names.Matcher) *Resolver {
	return &Resolver{set: set, known: known}
}

// WithSaved returns a Resolver that also knows the torrents in saved, for the
// videos that no torrent of its set has.
func (r *Resolver) WithSaved(saved *Saved) *Resolver {
	c := *r
	c.saved = saved
	return &c
}

// Resolve describes one video. An error is ErrUnreadable or that of ctx.
func (r *Resolver) Resolve(ctx context.Context, v Video) (Outcome, error) {
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	if v.Size <= 0 {
		return Outcome{Status: StatusNone, Reason: reasonNoSize}, nil
	}
	out, err := r.resolveSet(ctx, v)
	if err != nil || r.saved == nil {
		return out, err
	}
	switch out.Status {
	case StatusNone:
		return r.resolveSaved(v), nil
	case StatusUnverified:
		if s := r.resolveSaved(v); s.Method == torrent.MethodExact {
			return s, nil
		}
	}
	return out, nil
}

// resolveSet is Resolve for the torrents that were read from files.
func (r *Resolver) resolveSet(ctx context.Context, v Video) (Outcome, error) {
	if r.set == nil {
		return Outcome{Status: StatusNone, Reason: reasonNone}, nil
	}
	hits, err := r.set.Find(ctx, torrent.Query{Name: v.Name, Size: v.Size, Open: v.Open})
	if err != nil {
		if ctx.Err() != nil {
			return Outcome{}, ctx.Err()
		}
		return Outcome{}, fmt.Errorf("%w: %w", ErrUnreadable, err)
	}
	if len(hits) == 0 {
		return Outcome{Status: StatusNone, Reason: reasonNone}, nil
	}

	out := Outcome{Method: hits[0].Method, Pack: hits[0].Pack}
	switch out.Method {
	case torrent.MethodSize:
		return r.bySize(out, v, hits), nil
	case torrent.MethodExact:
		out.Reason = reasonExact
	default:
		out.Reason = reasonPiece
	}
	out.evidence = out.Reason
	if len(hits) > 1 && !out.Pack {
		return out.without(StatusAmbiguous, reasonSingles), nil
	}
	return r.verified(out, hits), nil
}

// verified describes a video that is certainly the file of every hit. Several
// hits are packs, which must agree.
func (r *Resolver) verified(out Outcome, hits []torrent.Hit) Outcome {
	first, usable := r.describe(hits[0])
	agree, anyUsable := true, usable
	for _, h := range hits[1:] {
		f, ok := r.describe(h)
		agree = agree && ok == usable && sameFields(f, first)
		anyUsable = anyUsable || ok
		first.Possible = appendNew(first.Possible, f.Possible)
		first.Ambiguous = appendNew(first.Ambiguous, f.Ambiguous)
	}
	if anyUsable && !agree {
		return out.without(StatusAmbiguous, reasonPacksDisagree)
	}
	return out.with(first, usable, hits[0].Torrent.Meta == nil)
}

// describe reads the fields of a torrent file. The result is false when they
// are too few to use.
func (r *Resolver) describe(h torrent.Hit) (torrentmeta.Fields, bool) {
	t := h.Torrent
	if h.Pack {
		hints := []string{t.Name}
		if t.Meta != nil {
			hints = append(hints, t.Meta.Title)
			hints = append(hints, t.Meta.Tags...)
		}
		return r.describeName(h, hints)
	}
	if t.Meta == nil {
		return r.describeName(h, nil)
	}
	f := torrentmeta.FromTorrent(*t.Meta, t.Created, r.known)
	if f.Title == "" {
		if named, ok := r.describeName(h, t.Meta.Tags); ok {
			f = addNamed(f, named)
		}
	}
	return f, len(fill(&match.MergedScene{}, f)) > 0
}

// describeName uses the name in the torrent, which is older than any renaming.
func (r *Resolver) describeName(h torrent.Hit, hints []string) (torrentmeta.Fields, bool) {
	f, ok := torrentmeta.FromFileName(h.File.Name, hints, r.known)
	if made := h.Torrent.Created; !made.IsZero() && f.Date.After(made.Add(24*time.Hour)) {
		f.Date = time.Time{}
		ok = ok && (f.Studio != "" || len(f.Performers) > 0)
	}
	return f, ok
}

// addNamed completes the fields of a torrent whose metadata has no title.
func addNamed(f, named torrentmeta.Fields) torrentmeta.Fields {
	f.Title = named.Title
	if f.Studio == "" {
		f.Studio = named.Studio
	}
	if f.Date.IsZero() {
		f.Date = named.Date
	}
	f.Performers = appendNew(f.Performers, named.Performers)
	f.Possible = without(appendNew(f.Possible, named.Possible), f.Performers)
	f.Ambiguous = appendNew(f.Ambiguous, named.Ambiguous)
	f.Tags = without(f.Tags, f.Performers)
	return f
}

func (o Outcome) without(s Status, reason string) Outcome {
	o.Status, o.Reason = s, reason
	return o
}

// with adds what a torrent says. nameOnly means that it has no metadata, only
// the name of the file.
func (o Outcome) with(f torrentmeta.Fields, usable, nameOnly bool) Outcome {
	o.Possible, o.Ambiguous, o.text = f.Possible, f.Ambiguous, f
	if !usable {
		if o.Pack {
			return o.without(StatusPack, reasonPack)
		}
		return o.without(StatusPack, reasonNoText)
	}
	o.Status = StatusMatched
	if o.Pack || nameOnly {
		o.Reason += reasonPackSuffix
	}
	o.Scene = &match.MergedScene{}
	o.FromTorrent = fill(o.Scene, f)
	o.SiteStudio = f.StudioFromSite && o.FromTorrent["studio"]
	return o
}

// fill sets the empty fields of m and returns the names of those it set.
func fill(m *match.MergedScene, f torrentmeta.Fields) map[string]bool {
	filled := map[string]bool{}
	text := func(field string, to *string, value string) {
		if *to == "" && value != "" {
			*to = value
			filled[field] = true
		}
	}
	list := func(field string, to *[]string, value []string) {
		if len(*to) == 0 && len(value) > 0 {
			*to = value
			filled[field] = true
		}
	}
	text("title", &m.Title, f.Title)
	text("details", &m.Description, f.Description)
	text("studio", &m.Studio, f.Studio)
	text("cover", &m.Thumbnail, f.CoverURL)
	if len(m.Categories) == 0 { // written as tags too
		list("tags", &m.Tags, f.Tags)
	}
	list("performers", &m.Performers, f.Performers)
	if m.Date.IsZero() && !f.Date.IsZero() {
		m.Date = f.Date
		filled["date"] = true
	}
	return filled
}

func sameFields(a, b torrentmeta.Fields) bool {
	return a.Title == b.Title && a.Studio == b.Studio && a.Date.Equal(b.Date) &&
		slices.Equal(a.Performers, b.Performers)
}

func appendNew(list, more []string) []string {
	return append(slices.Clip(list), without(more, list)...)
}

func without(list, drop []string) []string {
	var out []string
	for _, s := range list {
		if !containsName(drop, s) {
			out = append(out, s)
		}
	}
	return out
}

func containsName(list []string, name string) bool {
	return slices.ContainsFunc(list, func(s string) bool {
		return match.NormalizeName(s) == match.NormalizeName(name)
	})
}
