package torrentscene

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/torrent"
	"github.com/Anastylosis/FSS/internal/torrentmeta"
)

// text is one copy of a torrent with what orders it.
type text struct {
	torrent.Copy
	title int // 2 for one that names the scene, 1 for any other
}

func readText(c torrent.Copy) text {
	t := text{Copy: c}
	if c.Meta != nil && c.Meta.Title != "" {
		t.title = 1
		if torrentmeta.FromTorrent(*c.Meta, time.Time{}, nil).Title != "" {
			t.title = 2
		}
	}
	return t
}

func (t text) meta() torrent.Meta {
	if t.Meta == nil {
		return torrent.Meta{}
	}
	return *t.Meta
}

// compareTexts puts the fuller copy first, then the newer one.
func compareTexts(a, b text) int {
	x, y := a.meta(), b.meta()
	return cmp.Or(
		cmp.Compare(b.title, a.title),
		cmp.Compare(size(y.Description), size(x.Description)),
		cmp.Compare(size(y.CoverURL), size(x.CoverURL)),
		cmp.Compare(len(y.Tags), len(x.Tags)),
		cmp.Compare(min(y.DurationSec, 1), min(x.DurationSec, 1)),
		b.Created.Compare(a.Created),
		strings.Compare(x.Title, y.Title),
		strings.Compare(x.Description, y.Description),
		strings.Compare(x.CoverURL, y.CoverURL),
		slices.Compare(x.Tags, y.Tags),
		cmp.Compare(x.DurationSec, y.DurationSec),
	)
}

// size is 1 for any text: a longer one is not a better one.
func size(s string) int { return min(len(s), 1) }

// covers reports whether nothing of b is needed beside a, which comes first.
func covers(a, b text) bool {
	x, y := a.meta(), b.meta()
	return size(x.Description) >= size(y.Description) && size(x.CoverURL) >= size(y.CoverURL) &&
		min(len(x.Tags), 1) >= min(len(y.Tags), 1) && min(x.DurationSec, 1) >= min(y.DurationSec, 1)
}

// setCopies describes t by the best of its copies and fills what that one lacks
// from the next ones. Copies that add nothing are dropped. That leaves the same
// whatever the order in which copies arrive.
func setCopies(t *torrent.Torrent, copies []torrent.Copy) {
	if len(copies) == 1 { // nearly always; reading the title takes time
		t.Copies, t.Created, t.Meta = copies, copies[0].Created, copies[0].Meta
		return
	}
	texts := make([]text, len(copies))
	for i, c := range copies {
		texts[i] = readText(c)
	}
	slices.SortFunc(texts, compareTexts)
	var kept []text
	for _, c := range texts {
		if !slices.ContainsFunc(kept, func(k text) bool { return covers(k, c) }) {
			kept = append(kept, c)
		}
	}
	t.Copies = nil
	for _, c := range kept {
		t.Copies = append(t.Copies, c.Copy)
	}
	t.Created, t.Meta = kept[0].Created, kept[0].Meta
	if len(kept) == 1 {
		return
	}
	all := kept[0].meta()
	for _, c := range kept[1:] {
		m := c.meta()
		all.Description = cmp.Or(all.Description, m.Description)
		all.CoverURL = cmp.Or(all.CoverURL, m.CoverURL)
		if len(all.Tags) == 0 {
			all.Tags = m.Tags
		}
		if all.DurationSec == 0 {
			all.DurationSec, all.DurationExact = m.DurationSec, m.DurationExact
		}
	}
	t.Meta = &all
}
