package torrentscene

import (
	"fmt"
	"path"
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
	notePart      = "only part of the name is its title, and no length or date confirms it"
	noteNames     = "its title is only a performer's name, and no length or date confirms it"
	noteOther     = "it does not fit the video: " // and what differs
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
	found := r.findStored(s, v, f, out.evidence != "")
	out.StoredNote = found.note
	switch {
	case found.ambiguous != "":
		out.Scene, out.FromTorrent, out.SiteStudio = nil, nil, false
		out.Candidates, out.Undecided = found.candidates, found.undecided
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

// Complete is Join for a run that goes by the stored scenes. A scene that fits
// the file name stays the answer, whatever a torrent says, and the torrent only
// fills its gaps, if nothing about it contradicts the scene.
func (r *Resolver) Complete(s *Stored, v Video, out Outcome) Outcome {
	named := s.index.Match(v.Name, v.DurationSec)
	joined := r.Join(s, v, out)
	if len(named.Scenes) == 0 {
		return joined
	}
	merged := match.MergeScenes(named.Scenes, time.Time{})
	res := Outcome{
		Status: StatusMatched, Reason: reasonStoredName, Scene: &merged, FromTorrent: map[string]bool{},
		Stored: StoredByFileName, StoredConfidence: named.Confidence, StoredScenes: named.Scenes,
	}
	if out.Status != StatusMatched || joined.Stored != StoredByFileName || !sameScenes(joined.StoredScenes, named.Scenes) {
		return res
	}
	f := out.text
	f.Tags = without(f.Tags, merged.Performers)
	filled := fill(&merged, f)
	if len(filled) == 0 {
		return res
	}
	joined.Scene, joined.FromTorrent = &merged, filled
	joined.StoredScenes, joined.StoredConfidence = named.Scenes, named.Confidence
	joined.SiteStudio = f.StudioFromSite && filled["studio"]
	return joined
}

func sameScenes(a, b []models.Scene) bool {
	return slices.EqualFunc(a, b, func(x, y models.Scene) bool {
		return x.ID == y.ID && x.SiteID == y.SiteID && x.StudioURL == y.StudioURL
	})
}

type storedHit struct {
	scenes     []models.Scene
	by         StoredMatch
	confidence match.MatchConfidence
	note       string // why a scene was left out
	ambiguous  string // the reason, when several scenes fit
	candidates int
	undecided  []models.Scene
}

// findStored looks by file name, as a run without torrents does. With a
// torrent that has this file it also looks by title, and nothing that is known
// about the video may contradict the scene.
func (r *Resolver) findStored(s *Stored, v Video, f torrentmeta.Fields, sure bool) storedHit {
	length := max(v.DurationSec, 0)
	if !(length > 0) { // also NaN
		length = 0
		if f.DurationExact {
			length = float64(f.DurationSec)
		}
	}
	named := s.index.Match(v.Name, length)
	if !sure {
		if named.Confidence == match.MatchAmbiguous {
			return storedHit{ambiguous: reasonStoredNames, candidates: named.Candidates, undecided: named.Undecided}
		}
		return storedHit{scenes: named.Scenes, by: StoredByFileName, confidence: named.Confidence}
	}

	j := r.newJudge(v, f)
	groups := s.namedGroups(v.Name, named)
	unseen := named.Confidence == match.MatchAmbiguous && len(groups) == 0
	if titled := s.byTitle[j.title]; len(titled) > 0 && !slices.ContainsFunc(groups, func(g storedGroup) bool {
		return slices.ContainsFunc(g.scenes, func(sc models.Scene) bool { return j.key(sc.Title) == j.title })
	}) {
		groups = append(groups, storedGroup{scenes: titled, by: StoredByTitle, confidence: match.MatchExact})
	}

	var agreeing, plain []storedGroup
	note, differences := "", 0
	for _, g := range groups {
		agree, fits := g, g
		agree.scenes, fits.scenes = nil, nil
		for _, sc := range g.scenes {
			differs := j.differs(&sc)
			why := ""
			switch {
			case len(differs) > 0:
				// Of several, the scene that is nearest says most.
				if note == "" || differences > len(differs) {
					note, differences = noteOther+strings.Join(differs, ", "), len(differs)
				}
				continue
			case j.agrees(sc):
				agree.scenes = append(agree.scenes, sc)
				continue
			case g.by == StoredByTitle:
				why = noteTitleOnly
			case !j.isTitle(sc.Title):
				why = notePart
			case j.onlyNames(sc):
				why = noteNames
			default:
				fits.scenes = append(fits.scenes, sc)
				continue
			}
			if note == "" {
				note = why
			}
		}
		if len(agree.scenes) > 0 {
			agreeing = append(agreeing, agree)
		}
		if len(fits.scenes) > 0 {
			plain = append(plain, fits)
		}
	}

	left := agreeing
	if len(left) == 0 {
		left = plain
	}
	if len(left) > 1 {
		whole := slices.DeleteFunc(slices.Clone(left), func(g storedGroup) bool { return !j.isTitle(g.scenes[0].Title) })
		if len(whole) > 0 {
			left = whole
		}
	}
	switch {
	case len(left) == 0 && unseen:
		return storedHit{ambiguous: reasonStoredNames, candidates: named.Candidates, undecided: named.Undecided}
	case len(left) == 0:
		return storedHit{note: note}
	case len(left) > 1:
		var all []models.Scene
		for _, g := range left {
			all = append(all, g.scenes...)
		}
		reason := reasonStoredNames
		if left[len(left)-1].by == StoredByTitle {
			reason = reasonStoredClash
		}
		return storedHit{ambiguous: reason, candidates: len(all), undecided: all}
	}
	g := left[0]
	if !oneScene(g.scenes) {
		reason := reasonStoredNames
		if g.by == StoredByTitle {
			reason = reasonStoredTitles
		}
		return storedHit{ambiguous: reason, candidates: len(g.scenes), undecided: g.scenes}
	}
	return storedHit{scenes: g.scenes, by: g.by, confidence: g.confidence}
}

// storedGroup is what the matcher takes for one title.
type storedGroup struct {
	scenes     []models.Scene
	by         StoredMatch
	confidence match.MatchConfidence
}

// namedGroups returns the scenes that fit a file name. The matcher does not say
// which scenes it could not decide between, so those are looked up here.
func (s *Stored) namedGroups(name string, named match.MatchResult) []storedGroup {
	if len(named.Scenes) > 0 {
		return []storedGroup{{scenes: named.Scenes, by: StoredByFileName, confidence: named.Confidence}}
	}
	if named.Confidence != match.MatchAmbiguous {
		return nil
	}
	var groups []storedGroup
	list := strings.Fields(baseKey(name))
	seen := map[string]bool{}
	for size := len(list); size > 0; size-- {
		for i := 0; i+size <= len(list); i++ {
			title := strings.Join(list[i:i+size], " ")
			scenes := s.byTitle[title]
			if len(scenes) == 0 || seen[title] {
				continue
			}
			seen[title] = true
			one := match.BuildIndex([]models.Scene{{Title: title}}).Match(name, 0)
			if one.Confidence != match.MatchNone {
				groups = append(groups, storedGroup{scenes: scenes, by: StoredByFileName, confidence: one.Confidence})
			}
		}
	}
	return groups
}

// oneScene asks the matcher whether scenes of one title are one scene on
// several sites. It compares only these fields.
func oneScene(scenes []models.Scene) bool {
	if len(scenes) < 2 {
		return true
	}
	const title = "scene"
	var bare []models.Scene
	seen := map[string]bool{}
	for _, sc := range scenes {
		b := models.Scene{Title: title, Date: sc.Date, Duration: sc.Duration, ExternalIDs: sc.ExternalIDs}
		if !sc.Date.IsZero() && sc.Duration > 0 { // else they decide nothing
			b.SiteID, b.Performers = sc.SiteID, sc.Performers
		}
		if key := fmt.Sprint(b.Date.Unix(), b.Date.Nanosecond(), b.Duration, b.ExternalIDs, b.SiteID, b.Performers); !seen[key] {
			seen[key] = true
			bare = append(bare, b)
		}
	}
	return match.BuildIndex(bare).Match(title, 0).Confidence == match.MatchExact
}

// judge compares stored scenes with one video and its torrent.
type judge struct {
	r       *Resolver
	f       torrentmeta.Fields
	length  float64
	exact   bool // length is not rounded
	title   string
	names   map[string]bool   // what else may be the whole title
	keys    map[string]string // normalized titles
	persons map[string]string // by spelling
	more    map[string]bool   // see saysMore
	certain map[string]bool   // persons of the torrent
	unsure  map[string]bool   // those that are not just words of the title
}

func (r *Resolver) newJudge(v Video, f torrentmeta.Fields) *judge {
	j := &judge{
		r: r, f: f, length: v.DurationSec, exact: true, title: match.Normalize(f.Title),
		keys: map[string]string{}, persons: map[string]string{}, more: map[string]bool{}, certain: map[string]bool{}, unsure: map[string]bool{},
	}
	if !(j.length > 0) {
		j.length, j.exact = float64(f.DurationSec), f.DurationExact
	}
	cleaned, _ := torrentmeta.FromFileName(v.Name, slices.Concat(f.Performers, f.Tags), r.known)
	j.names = map[string]bool{baseKey(v.Name): true, match.Normalize(cleaned.Title): true}
	for _, p := range f.Performers {
		j.certain[j.person(p)] = true
	}
	title := " " + j.title + " "
	for _, p := range f.Possible {
		if !strings.Contains(title, " "+match.Normalize(p)+" ") {
			j.unsure[j.person(p)] = true
		}
	}
	return j
}

// baseKey is a file name without its extension, as titles are compared.
func baseKey(name string) string {
	return match.Normalize(strings.TrimSuffix(name, path.Ext(name)))
}

func (j *judge) key(title string) string {
	k, ok := j.keys[title]
	if !ok {
		k = match.Normalize(title)
		j.keys[title] = k
	}
	return k
}

func (j *judge) person(name string) string {
	p, ok := j.persons[name]
	if !ok {
		p = j.r.person(name)
		j.persons[name] = p
	}
	return p
}

// isTitle reports whether a stored title is all of the torrent's title or of
// the file name.
func (j *judge) isTitle(title string) bool {
	key := j.key(title)
	return key != "" && (key == j.title || j.names[key])
}

// lengths reports whether both lengths are known and whether they agree.
// precise is true when they do and neither is rounded.
func (j *judge) lengths(sc models.Scene) (known, agree, precise bool) {
	// A shop that rounds gives whole minutes.
	exact := j.exact && sc.Duration%60 != 0
	known, agree = compareDurations(j.length, torrentmeta.Fields{DurationSec: sc.Duration, DurationExact: exact})
	return known, agree, agree && exact
}

// sharesPerformer also takes a name the torrent was not sure about.
func (j *judge) sharesPerformer(sc models.Scene) bool {
	return slices.ContainsFunc(sc.Performers, func(p string) bool {
		p = j.person(p)
		return j.certain[p] || j.unsure[p]
	})
}

// differs says what contradicts a stored scene. A shop may release a scene
// again: if everything else agrees, only its date is dropped.
func (j *judge) differs(sc *models.Scene) []string {
	var list []string
	known, agree, precise := j.lengths(*sc)
	if known && !agree {
		list = append(list, "another length")
	}
	if !sc.Date.IsZero() && !j.f.Date.IsZero() && !sameDay(sc.Date, j.f.Date) {
		if precise && j.sharesPerformer(*sc) {
			sc.Date = time.Time{}
			return nil
		}
		list = append(list, "another date")
	}
	if len(sc.Performers) > 0 && len(j.f.Performers) > 0 && !j.sharesPerformer(*sc) {
		list = append(list, "other performers")
	}
	return list
}

// agrees reports whether something beside the title says that a scene that
// differs in nothing is the video: the length, the date or a performer. Another
// part has the same performer and often the same date, so those count only for
// the whole title.
func (j *judge) agrees(sc models.Scene) bool {
	if _, agree, _ := j.lengths(sc); agree {
		return true
	}
	return j.isTitle(sc.Title) &&
		(!sc.Date.IsZero() && !j.f.Date.IsZero() || j.sharesPerformer(sc) && j.saysMore(sc))
}

// sameDay allows a day for time zones.
func sameDay(a, b time.Time) bool {
	day := func(t time.Time) time.Time { return t.UTC().Truncate(24 * time.Hour) }
	return day(a).Sub(day(b)).Abs() <= 24*time.Hour
}

// names reports whether name is one of people, by any known alias.
func (r *Resolver) names(people []string, name string) bool {
	return slices.ContainsFunc(people, func(p string) bool { return r.person(p) == r.person(name) })
}

// person is what all known names of one performer have in common.
func (r *Resolver) person(name string) string {
	if known := r.known.Find("", nil, []string{name}).Certain; len(known) == 1 {
		name = known[0]
	}
	return match.NormalizeName(name)
}

// saysMore reports whether a title is more than the names of its performers.
func (j *judge) saysMore(sc models.Scene) bool {
	key := sc.Title + "\x00" + strings.Join(sc.Performers, "\x00")
	more, ok := j.more[key]
	if !ok {
		named := j.named(sc)
		for w := range words(sc.Title) {
			more = more || telling(w) && !named[w]
		}
		j.more[key] = more
	}
	return more
}

// onlyNames reports whether a title names one of its performers and says
// nothing else.
func (j *judge) onlyNames(sc models.Scene) bool {
	if j.saysMore(sc) {
		return false
	}
	named := j.named(sc)
	for w := range words(sc.Title) {
		if named[w] {
			return true
		}
	}
	return false
}

func (j *judge) named(sc models.Scene) map[string]bool {
	set := map[string]bool{}
	for _, p := range slices.Concat(sc.Performers, j.f.Performers) {
		addWords(set, p)
	}
	return set
}
