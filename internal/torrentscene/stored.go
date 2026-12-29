package torrentscene

import (
	"slices"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/torrentmeta"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
)

const (
	reasonNoStored       = ", and no stored scene fits its name"
	reasonStoredName     = "a stored scene fits the file name"
	reasonStoredUnproven = "; no torrent used: "
	reasonStoredNames    = "several stored scenes fit the file name"
	reasonStoredTitles   = "several stored scenes have the torrent's title"
	reasonStoredClash    = "one stored scene fits the file name, another the torrent"

	noteTitleOnly = "it has the torrent's title, but no length, date or performer confirms it"
	noteOther     = "it fits the file name, but the torrent has another date and other performers"
)

// StoredMatch says how a stored scene was found.
type StoredMatch string

// The ways. A stored scene is looked for by file name first.
const (
	StoredByFileName StoredMatch = "fileName"
	StoredByTitle    StoredMatch = "torrentTitle"
)

// Stored is a set of scraped scenes to join torrents with.
type Stored struct {
	index   *match.SceneIndex
	byTitle map[string][]models.Scene
}

// NewStored indexes scenes.
func NewStored(scenes []models.Scene) *Stored {
	s := &Stored{index: match.BuildIndex(scenes), byTitle: map[string][]models.Scene{}}
	for _, sc := range scenes {
		if key := match.Normalize(sc.Title); key != "" {
			s.byTitle[key] = append(s.byTitle[key], sc)
		}
	}
	return s
}

// Join adds the stored scene of a video to what Resolve said about it. The
// torrent then only fills what the stored scene lacks. A nil s changes nothing.
func (r *Resolver) Join(s *Stored, v Video, out Outcome) Outcome {
	if s == nil || out.Status == StatusAmbiguous && !out.Pack {
		return out
	}
	var f torrentmeta.Fields
	if out.Status == StatusMatched || out.Status == StatusPack {
		f = out.text
	}
	found := r.findStored(s, v, f)
	out.StoredNote = found.note
	switch {
	case found.ambiguous != "":
		out.Scene, out.FromTorrent, out.SiteStudio = nil, nil, false
		out.Candidates = found.candidates
		return out.without(StatusAmbiguous, found.ambiguous)
	case len(found.scenes) == 0:
		if out.Status == StatusNone {
			out.Reason += reasonNoStored
		}
		return out
	}

	merged := match.MergeScenes(found.scenes, time.Time{})
	joined := Outcome{
		Status: StatusMatched, Reason: reasonStoredName, Scene: &merged, FromTorrent: map[string]bool{},
		Stored: found.by, StoredConfidence: found.confidence, StoredScenes: found.scenes,
	}
	switch {
	case out.evidence != "":
		joined.Method, joined.Pack, joined.Reason = out.Method, out.Pack, out.evidence
	case out.Status == StatusUnverified:
		joined.Reason += reasonStoredUnproven + out.Reason
	}
	if out.Status == StatusMatched {
		f.Tags = without(f.Tags, merged.Performers)
		joined.FromTorrent = fill(&merged, f)
		joined.SiteStudio = f.StudioFromSite && joined.FromTorrent["studio"]
	}
	stored := func(name string) bool { return r.names(merged.Performers, name) }
	joined.Possible = slices.DeleteFunc(slices.Clone(out.Possible), stored)
	joined.Ambiguous = slices.DeleteFunc(slices.Clone(out.Ambiguous), stored)
	return joined
}

type storedHit struct {
	scenes     []models.Scene
	by         StoredMatch
	confidence match.MatchConfidence
	note       string // why a scene was left out
	ambiguous  string // the reason, when several scenes fit
	candidates int
}

// findStored looks by file name, as a run without torrents does, and then by
// the title of the torrent, which needs something else to agree.
func (r *Resolver) findStored(s *Stored, v Video, f torrentmeta.Fields) storedHit {
	length := max(v.DurationSec, 0)
	if !(length > 0) { // also NaN
		length = 0
		if f.DurationExact {
			length = float64(f.DurationSec)
		}
	}
	agrees := func(sc models.Scene) bool { return r.agrees(sc, v, f) }

	named := s.index.Match(v.Name, length)
	if named.Confidence == match.MatchAmbiguous {
		return storedHit{ambiguous: reasonStoredNames, candidates: named.Candidates}
	}
	hit := storedHit{scenes: named.Scenes, by: StoredByFileName, confidence: named.Confidence}
	if slices.ContainsFunc(named.Scenes, agrees) {
		return hit
	}
	if len(named.Scenes) > 0 && !slices.ContainsFunc(named.Scenes, func(sc models.Scene) bool { return !r.isOther(sc, f) }) {
		hit = storedHit{note: noteOther}
	}

	titled := s.byTitle[match.Normalize(f.Title)]
	if len(titled) == 0 {
		return hit
	}
	// The matcher decides whether these are one scene on several sites. It cuts
	// an extension off.
	result := match.BuildIndex(titled).Match(f.Title+".mp4", length)
	if result.Confidence == match.MatchAmbiguous && slices.ContainsFunc(titled, agrees) {
		return storedHit{ambiguous: reasonStoredTitles, candidates: result.Candidates}
	}
	var confirmed []models.Scene
	for _, sc := range result.Scenes {
		if agrees(sc) {
			confirmed = append(confirmed, sc)
		}
	}
	switch {
	case len(confirmed) > 0 && len(hit.scenes) > 0:
		return storedHit{ambiguous: reasonStoredClash, candidates: 2}
	case len(confirmed) > 0:
		return storedHit{scenes: confirmed, by: StoredByTitle, confidence: match.MatchExact}
	case len(hit.scenes) == 0 && hit.note == "":
		hit.note = noteTitleOnly
	}
	return hit
}

// agrees reports whether something beside the title says that a stored scene
// and a torrent are about the same video: the length, the date or a performer.
func (r *Resolver) agrees(sc models.Scene, v Video, f torrentmeta.Fields) bool {
	length, exact := v.DurationSec, true
	if !(length > 0) {
		length, exact = float64(f.DurationSec), f.DurationExact
	}
	if sc.Duration > 0 && length > 0 {
		// A shop that rounds gives whole minutes.
		stored := torrentmeta.Fields{DurationSec: sc.Duration, DurationExact: exact && sc.Duration%60 != 0}
		if _, ok := compareDurations(length, stored); ok {
			return true
		}
	}
	if !sc.Date.IsZero() && !f.Date.IsZero() {
		// One performer can have a scene of the same title every year.
		return sameDay(sc.Date, f.Date)
	}
	return r.sharesPerformer(sc, f) && saysMore(f.Title, sc.Performers, f.Performers)
}

// isOther reports whether everything known contradicts a stored scene.
func (r *Resolver) isOther(sc models.Scene, f torrentmeta.Fields) bool {
	return !sc.Date.IsZero() && !f.Date.IsZero() && !sameDay(sc.Date, f.Date) &&
		len(sc.Performers) > 0 && len(f.Performers) > 0 && !r.sharesPerformer(sc, f)
}

// sameDay allows a day for time zones.
func sameDay(a, b time.Time) bool {
	day := func(t time.Time) time.Time { return t.UTC().Truncate(24 * time.Hour) }
	return day(a).Sub(day(b)).Abs() <= 24*time.Hour
}

// sharesPerformer also takes a name the torrent was not sure about, unless it
// may only be words of the title.
func (r *Resolver) sharesPerformer(sc models.Scene, f torrentmeta.Fields) bool {
	title := " " + match.Normalize(f.Title) + " "
	return slices.ContainsFunc(f.Performers, func(p string) bool { return r.names(sc.Performers, p) }) ||
		slices.ContainsFunc(f.Possible, func(p string) bool {
			return !strings.Contains(title, " "+match.Normalize(p)+" ") && r.names(sc.Performers, p)
		})
}

// names reports whether name is one of people, by any known alias.
func (r *Resolver) names(people []string, name string) bool {
	person := func(name string) string {
		if known := r.known.Find("", nil, []string{name}).Certain; len(known) == 1 {
			name = known[0]
		}
		return match.NormalizeName(name)
	}
	return slices.ContainsFunc(people, func(p string) bool { return person(p) == person(name) })
}

// saysMore reports whether a title is more than the names of its performers.
func saysMore(title string, people ...[]string) bool {
	named := map[string]bool{}
	for _, p := range slices.Concat(people...) {
		addWords(named, p)
	}
	for w := range words(title) {
		if telling(w) && !named[w] {
			return true
		}
	}
	return false
}
