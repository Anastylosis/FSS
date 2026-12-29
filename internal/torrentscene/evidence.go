package torrentscene

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Anastylosis/FSS/internal/names"
	"github.com/Anastylosis/FSS/internal/torrent"
	"github.com/Anastylosis/FSS/internal/torrentmeta"
	"github.com/Anastylosis/FSS/match"
)

const (
	exactTolerance  = 2  // seconds
	minuteTolerance = 60 // for a duration given in minutes
	// minTitleWords is how many words of the title a file name must have. One
	// word is no evidence, however short the title.
	minTitleWords = 2
)

// bySize looks for more evidence that the video is a file of the same size.
func (r *Resolver) bySize(out Outcome, v Video, hits []torrent.Hit) Outcome {
	h := hits[0]
	for _, other := range hits[1:] {
		if other.Torrent != h.Torrent {
			return out.without(StatusUnverified, reasonSizeTorrents)
		}
	}
	// Counted here because Find lists files of one name only once.
	same := 0
	for _, f := range h.Torrent.Videos() {
		if f.Size == v.Size {
			same++
		}
	}
	if same > 1 {
		return out.without(StatusUnverified, reasonSizeFiles)
	}

	f, usable := r.describe(h)
	return r.weigh(out, v, f, usable, h.Torrent.Meta == nil)
}

// weigh accepts a file of the same size if its length or its name confirms it.
func (r *Resolver) weigh(out Outcome, v Video, f torrentmeta.Fields, usable, nameOnly bool) Outcome {
	switch known, agree := compareDurations(v.DurationSec, f); {
	case agree:
		out.Reason = reasonDuration
	case known:
		return out.without(StatusUnverified, reasonDurations)
	case usable && r.nameConfirms(v.Name, f):
		out.Reason = reasonName
	default:
		return out.without(StatusUnverified, reasonNoEvidence)
	}
	out.evidence = out.Reason
	return out.with(f, usable, nameOnly)
}

// compareDurations reports whether both durations are known, and whether they
// agree. A pack's own duration never gets here.
func compareDurations(video float64, f torrentmeta.Fields) (known, agree bool) {
	if !(video > 0) || f.DurationSec <= 0 { // the first also catches NaN
		return false, false
	}
	tolerance := float64(minuteTolerance)
	if f.DurationExact {
		tolerance = exactTolerance
	}
	return true, math.Abs(video-float64(f.DurationSec)) <= tolerance
}

// nameConfirms reports whether a file name has a performer and at least half
// of the words of the title.
func (r *Resolver) nameConfirms(name string, f torrentmeta.Fields) bool {
	var people []names.Person
	for _, p := range f.Performers {
		people = append(people, names.Person{Name: p})
	}
	found := names.New(people).Find(name, nil, nil).Certain
	if len(found) == 0 {
		// The file name may use an alias.
		for _, p := range r.known.Find(name, nil, nil).Certain {
			if containsName(f.Performers, p) {
				found = append(found, p)
			}
		}
	}
	if len(found) == 0 {
		return false
	}

	// The studio and the names are evidence of their own, not of the title.
	skip := words(f.Studio)
	for _, list := range [][]string{f.Performers, f.Possible, f.Ambiguous} {
		for _, p := range list {
			addWords(skip, p)
		}
	}
	have := words(name)
	total, hits := 0, 0
	for w := range words(strings.ToLower(f.Title)) {
		if skip[w] || !telling(w) {
			continue
		}
		total++
		if have[w] {
			hits++
		}
	}
	return hits >= minTitleWords && 2*hits >= total
}

// words returns the words of s, with camelCase words both whole and split.
func words(s string) map[string]bool {
	set := map[string]bool{}
	addWords(set, s)
	return set
}

var apostrophes = strings.NewReplacer("'", "", "\u2019", "", "\u2018", "", "`", "")

func addWords(set map[string]bool, s string) {
	s = apostrophes.Replace(s)
	for _, form := range []string{s, strings.ToLower(s)} {
		for w := range strings.FieldsSeq(match.Normalize(form)) {
			set[w] = true
		}
	}
}

// telling reports whether a word says something about which title it is from.
func telling(w string) bool {
	return utf8.RuneCountInString(w) > 1 && !strings.ContainsFunc(w, unicode.IsDigit) && !plainWords[w]
}

var plainWords = func() map[string]bool {
	set := map[string]bool{}
	for w := range strings.FieldsSeq(`
		an and the of in on at by with without for to from into onto as my your our his her hers their
		its he she it we you they me him us them is are was were be been am do does did has have had
		get gets got no not yes but or if when while how why what who where this that these those so
		too very all some any more most off out up down over under after before again vs can will
		dont cant wont im youre shes hes
		part vol volume episode ep season scene chapter clip video movie full hd uhd xxx feat ft
		mp4 mkv avi wmv mov flv webm mpg mpeg hevc com net org`) {
		set[w] = true
	}
	return set
}()
