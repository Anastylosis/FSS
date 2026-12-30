package match

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/Anastylosis/FSS/models"
)

// SceneIndex is a precomputed index of scene titles for fast filename matching.
type SceneIndex struct {
	byTitle             map[string][]models.Scene
	byTitleSanitized    map[string][]models.Scene // titles with noise words stripped
	byTitleNoTrailingID map[string][]models.Scene // titles with trailing number stripped
	all                 []models.Scene

	titleSubstrIdx        *substringIndex
	sanitizedSubstrIdx    *substringIndex
	noTrailingIDSubstrIdx *substringIndex
}

// substringIndex narrows the substring-match search from O(N_titles) to roughly
// O(rarest-word-bucket-size). Each title is filed under its lowest-frequency
// word; only that bucket is consulted when its key word appears in the
// filename. The full subset check still runs on the (small) shortlist.
type substringIndex struct {
	byRarestWord map[string][]indexedTitle
}

type indexedTitle struct {
	title string
	words []string
}

func newSubstringIndex(titleMap map[string][]models.Scene) *substringIndex {
	freq := make(map[string]int)
	for title := range titleMap {
		for _, w := range strings.Fields(title) {
			freq[w]++
		}
	}
	si := &substringIndex{byRarestWord: make(map[string][]indexedTitle)}
	for title := range titleMap {
		words := strings.Fields(title)
		if len(words) == 0 {
			continue
		}
		rarest := words[0]
		for _, w := range words[1:] {
			if freq[w] < freq[rarest] {
				rarest = w
			}
		}
		si.byRarestWord[rarest] = append(si.byRarestWord[rarest], indexedTitle{
			title: title,
			words: words,
		})
	}
	return si
}

// findCandidateTitles returns titles whose word-set is a subset of the
// filename's word-set and whose word count is ≥ minWordRatio of the filename's
// word count. Reached via the rarest-word inversion rather than a full scan.
func (si *substringIndex) findCandidateTitles(filenameWords []string, minWordRatio float64) []string {
	if len(filenameWords) == 0 {
		return nil
	}
	filenameSet := make(map[string]bool, len(filenameWords))
	for _, w := range filenameWords {
		filenameSet[w] = true
	}
	// Count only title-bearing words in the denominator. The dominant rip
	// naming Site.YY.MM.DD.Performer.Title.1080p embeds a date whose components
	// each count as words, inflating the filename length enough to push real
	// (short) titles below minWordRatio. Date tokens stay in filenameSet for the
	// subset check; they're just excluded from the ratio.
	minLen := float64(titleWordCount(filenameWords)) * minWordRatio
	seen := make(map[string]bool)
	var titles []string
	for w := range filenameSet {
		for _, it := range si.byRarestWord[w] {
			if seen[it.title] {
				continue
			}
			seen[it.title] = true
			if float64(len(it.words)) < minLen {
				continue
			}
			ok := true
			for _, tw := range it.words {
				if !filenameSet[tw] {
					ok = false
					break
				}
			}
			if ok {
				titles = append(titles, it.title)
			}
		}
	}
	return titles
}

// titleWordCount returns the number of words that carry title signal, excluding
// the components of any embedded date run (YY/YYYY MM DD and DD MM YYYY). Used
// as the minWordRatio denominator so release-style filenames don't reject short
// titles purely because their date inflates the word count.
func titleWordCount(words []string) int {
	return len(withoutDates(words))
}

func withoutDates(words []string) []string {
	skip := make([]bool, len(words))
	for i := 0; i+2 < len(words); i++ {
		if isDateRun(words[i], words[i+1], words[i+2]) {
			skip[i], skip[i+1], skip[i+2] = true, true, true
		}
	}
	out := make([]string, 0, len(words))
	for i, w := range words {
		if !skip[i] {
			out = append(out, w)
		}
	}
	return out
}

// isDateRun reports whether three consecutive numeric tokens form a plausible
// date: YYYY MM DD, YY MM DD, or DD MM YYYY.
func isDateRun(a, b, c string) bool {
	ai, err1 := strconv.Atoi(a)
	bi, err2 := strconv.Atoi(b)
	ci, err3 := strconv.Atoi(c)
	if err1 != nil || err2 != nil || err3 != nil {
		return false
	}
	month := bi >= 1 && bi <= 12
	isYear := func(tok string, n int) bool { return len(tok) == 4 && n >= 1900 && n <= 2100 }
	// YYYY MM DD or YY MM DD
	if month && ci >= 1 && ci <= 31 && (isYear(a, ai) || len(a) == 2) {
		return true
	}
	// DD MM YYYY
	if ai >= 1 && ai <= 31 && month && isYear(c, ci) {
		return true
	}
	return false
}

// MatchConfidence indicates how strong a filename-to-title match is.
type MatchConfidence int

// Confidence levels, ordered from strongest to weakest. MatchNone means no
// candidate matched; MatchAmbiguous means several distinct titles did and the
// caller must disambiguate.
const (
	MatchExact MatchConfidence = iota
	MatchSubstring
	MatchNone
	MatchAmbiguous
)

func (c MatchConfidence) String() string {
	switch c {
	case MatchExact:
		return "EXACT"
	case MatchSubstring:
		return "SUBSTR"
	case MatchAmbiguous:
		return "AMBIGUOUS"
	default:
		return "SKIP"
	}
}

// MatchResult holds the matched scenes and confidence level for a single filename lookup.
type MatchResult struct {
	Confidence MatchConfidence
	Scenes     []models.Scene // all matching FSS scenes (possibly from multiple sites)
	Candidates int            // for ambiguous: how many distinct titles matched
	Undecided  []models.Scene // for ambiguous: the scenes that fit
}

var (
	camelLowerUpper  = regexp.MustCompile(`([a-z])([A-Z])`)
	camelUpperSeries = regexp.MustCompile(`([A-Z]+)([A-Z][a-z])`)
	formatSuffixRe   = regexp.MustCompile(`(?i)\s*\(\s*(?:full\s+hd|4k|hd|mp4|mov|wmv|avi|mkv|1080p|720p|480p|sd)\s*\)\s*$`)
)

// accentFold decomposes s and drops combining marks that follow a Latin-script
// base letter (é→e, ñ→n), so accented and unaccented spellings of the same
// title match. Marks in every other script carry meaning (kana voicing,
// Cyrillic й, Indic and Thai vowel signs) and are kept.
func accentFold(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	latin := false
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) && latin {
			continue
		}
		latin = unicode.Is(unicode.Latin, r) && unicode.IsLetter(r)
		b.WriteRune(r)
	}
	return norm.NFC.String(b.String())
}

// Normalize lowercases, folds accents on Latin letters, splits camelCase, and collapses runs of
// non-letter/non-digit characters into single spaces. Unlike a plain [a-z0-9]
// strip it preserves letters and digits of every script, so Cyrillic and CJK
// titles survive instead of normalizing to an empty string.
func Normalize(s string) string {
	s = stripFormatSuffix(s)
	// Drop invalid UTF-8 up front so the fold sees only valid runes and the
	// result stays idempotent.
	s = strings.ToValidUTF8(s, "")
	s = accentFold(s)
	s = camelLowerUpper.ReplaceAllString(s, "${1} ${2}")
	s = camelUpperSeries.ReplaceAllString(s, "${1} ${2}")
	// Lowercasing can itself create a mark (İ -> i + U+0307), so fold again.
	return collapseToWords(accentFold(strings.ToLower(s)))
}

// collapseToWords keeps Unicode letters, digits and the combining marks that
// follow them, replacing every other run
// of characters with a single space and trimming the ends.
func collapseToWords(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	pendingSpace := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if pendingSpace && b.Len() > 0 {
				b.WriteByte(' ')
			}
			pendingSpace = false
			b.WriteRune(r)
		} else if unicode.IsMark(r) && !pendingSpace && b.Len() > 0 {
			b.WriteRune(r)
		} else {
			pendingSpace = true
		}
	}
	return b.String()
}

// stripFormatSuffix removes a single trailing format-tag suffix like " (4K)"
// or " (mp4)". One pass only — nested suffixes like "Title (HD) (4K)" are
// not produced by any FSS scraper in practice (Clips4Sale emits one row per
// format, each with a single suffix), so handling that case isn't worth the
// loop. If a nested case ever shows up, the inner suffix bleeds into the
// normalized title as an extra word, which is acceptable for matching.
func stripFormatSuffix(s string) string {
	return formatSuffixRe.ReplaceAllString(s, "")
}

func stripExtension(filename string) string {
	ext := filepath.Ext(filename)
	if ext == "" {
		return filename
	}
	return filename[:len(filename)-len(ext)]
}

var noiseWords = map[string]bool{
	"step": true,
}

func stripNoise(s string) string {
	words := strings.Fields(s)
	var out []string
	for _, w := range words {
		if !noiseWords[w] {
			out = append(out, w)
		}
	}
	return strings.Join(out, " ")
}

var trailingNumberRe = regexp.MustCompile(`\s+\d+$`)

func stripTrailingNumber(s string) string {
	return trailingNumberRe.ReplaceAllString(s, "")
}

// BuildIndex creates a SceneIndex from a slice of scenes, building exact and substring lookup tables.
func BuildIndex(scenes []models.Scene) *SceneIndex {
	idx := &SceneIndex{
		byTitle:             make(map[string][]models.Scene),
		byTitleSanitized:    make(map[string][]models.Scene),
		byTitleNoTrailingID: make(map[string][]models.Scene),
		all:                 scenes,
	}
	for _, s := range scenes {
		norm := Normalize(s.Title)
		if norm != "" {
			idx.byTitle[norm] = append(idx.byTitle[norm], s)
			sanitized := stripNoise(norm)
			if sanitized != "" {
				idx.byTitleSanitized[sanitized] = append(idx.byTitleSanitized[sanitized], s)
			}
			noID := stripTrailingNumber(norm)
			if noID != "" && noID != norm {
				idx.byTitleNoTrailingID[noID] = append(idx.byTitleNoTrailingID[noID], s)
			}
		}
	}
	idx.titleSubstrIdx = newSubstringIndex(idx.byTitle)
	idx.sanitizedSubstrIdx = newSubstringIndex(idx.byTitleSanitized)
	idx.noTrailingIDSubstrIdx = newSubstringIndex(idx.byTitleNoTrailingID)
	return idx
}

const maxJSONFileBytes = 256 << 20 // 256 MB

func readBounded(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("file exceeds %d bytes", limit)
	}
	return data, nil
}

// LoadJSONFiles reads FSS JSON files and returns all scenes. A file that is
// not a studio file is skipped with a "[warn]" line on stderr naming it, so a
// run never quietly matches against fewer studios.
func LoadJSONFiles(paths []string) ([]models.Scene, error) {
	scenes, skipped, err := LoadJSONFilesReport(paths)
	for _, s := range skipped {
		fmt.Fprintf(os.Stderr, "[warn] skipping %s: not a readable studio file (%v)\n", s.Path, s.Err)
	}
	return scenes, err
}

// SkippedFile names a file LoadJSONFilesReport could not parse.
type SkippedFile struct {
	Path string
	Err  error
}

// LoadJSONFilesReport is LoadJSONFiles that returns the unparseable files
// instead of printing them.
func LoadJSONFilesReport(paths []string) ([]models.Scene, []SkippedFile, error) {
	var all []models.Scene
	var skipped []SkippedFile
	for _, p := range paths {
		data, err := readBounded(p, maxJSONFileBytes)
		if err != nil {
			return nil, nil, fmt.Errorf("reading %s: %w", p, err)
		}
		var sf models.StudioFile
		if err := json.Unmarshal(data, &sf); err != nil {
			skipped = append(skipped, SkippedFile{Path: p, Err: err})
			continue
		}
		all = append(all, sf.Scenes...)
	}
	return all, skipped, nil
}

// changelogNames are the stash- and cove-import changelogs.
var changelogNames = []string{"fss-stashbox-changelog", "fss-cove-changelog"}

// isChangelogFile matches an import changelog and its corrupt backups, which
// live in out_dir beside the studio files but are not studio files.
func isChangelogFile(name string) bool {
	name = strings.ToLower(name)
	for _, n := range changelogNames {
		if name == n+".json" || strings.HasPrefix(name, n+".corrupt-") {
			return true
		}
	}
	return false
}

// LoadJSONDir reads all *.json files in a directory, except the stash-import
// changelog and its corrupt backups.
func LoadJSONDir(dir string) ([]models.Scene, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("reading directory %s: %w", dir, err)
	}
	var paths []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".json") && !isChangelogFile(e.Name()) {
			paths = append(paths, filepath.Join(dir, e.Name()))
		}
	}
	if len(paths) == 0 {
		return nil, nil
	}
	return LoadJSONFiles(paths)
}

// Match finds FSS scenes matching a filename. fileDurationSec is the
// duration of the Stash file in seconds (0 means unknown / skip check).
func (idx *SceneIndex) Match(filename string, fileDurationSec float64) MatchResult {
	raw := stripExtension(filename)
	norm := Normalize(raw)
	if norm == "" {
		return MatchResult{Confidence: MatchNone}
	}

	numbers := numbersIn(withoutDates(strings.Fields(norm)))

	// Pass 1: match against original titles.
	if r := matchAgainst(idx.byTitle, idx.titleSubstrIdx, norm, fileDurationSec, titleWordMinRatio, false, numbers); r.Confidence != MatchNone {
		return r
	}

	// Pass 2: try sanitized index (noise words like "step" stripped from titles).
	// The filename may or may not contain noise words — either way the
	// sanitized title index might match.
	sanitized := stripNoise(norm)
	if sanitized != "" {
		if r := matchAgainst(idx.byTitleSanitized, idx.sanitizedSubstrIdx, sanitized, fileDurationSec, titleWordMinRatio, false, numbers); r.Confidence != MatchNone {
			return r
		}
	}

	// Pass 3: strip trailing numbers from both sides. Handles sites where the
	// FSS title uses a per-performer sequence number (e.g. "Hester Prynne 1")
	// but the filename uses a site-wide episode number (e.g. "044"). The
	// performer name is the real match key; duration disambiguates. Only
	// attempted when file duration is known — without it, single-word names
	// like "Marsha" would match too broadly — and only against scenes with a
	// known duration, since a missing one cannot disambiguate.
	noID := stripTrailingNumber(norm)
	if noID != "" && noID != norm && fileDurationSec > 0 {
		if r := matchAgainst(idx.byTitleNoTrailingID, idx.noTrailingIDSubstrIdx, noID, fileDurationSec, 0, true, numbers); r.Confidence != MatchNone {
			return r
		}
	}

	return MatchResult{Confidence: MatchNone}
}

func matchAgainst(titleMap map[string][]models.Scene, si *substringIndex, norm string, fileDurationSec float64, minWordRatio float64, needKnownDuration bool, fileNumbers titleNumbers) MatchResult {
	if scenes, ok := titleMap[norm]; ok {
		filtered := filterByNumbers(filterByDuration(scenes, fileDurationSec, needKnownDuration), fileNumbers)
		if len(filtered) > 0 {
			// Multiple scenes share this normalized title. Only merge them
			// (MergeScenes unions casts/URLs onto one Stash scene) when they
			// plausibly are the same scene across sites — i.e. they don't
			// conflict on date or duration. Two genuinely different scenes that
			// happen to share a title (e.g. a yearly "Christmas Special") must
			// not be merged; report ambiguous so the import skips them.
			if exactScenesAgree(filtered) {
				return MatchResult{Confidence: MatchExact, Scenes: filtered}
			}
			return MatchResult{Confidence: MatchAmbiguous, Candidates: len(filtered), Undecided: filtered}
		}
		// An exact title exists but no scene's duration and numbers fit the
		// file. Don't declare NONE — fall through to the substring candidates, where a different
		// indexed title that is a subset of the filename may have the right
		// duration.
	}

	// Checked on the winner only: dropping a reordered title earlier would turn
	// an ambiguous filename into a confident match for the other title.
	accept := func(title string, scenes []models.Scene) MatchResult {
		if !containsPhrase(norm, title) && !durationConfirmed(scenes, fileDurationSec) {
			return MatchResult{Confidence: MatchNone}
		}
		return substringResult(scenes)
	}

	type candidate struct {
		title  string
		scenes []models.Scene
	}
	var candidates []candidate
	for _, title := range si.findCandidateTitles(strings.Fields(norm), minWordRatio) {
		scenes := titleMap[title]
		filtered := filterByNumbers(filterByDuration(scenes, fileDurationSec, needKnownDuration), fileNumbers)
		if len(filtered) > 0 {
			candidates = append(candidates, candidate{title: title, scenes: filtered})
		}
	}

	if len(candidates) == 0 {
		return MatchResult{Confidence: MatchNone}
	}

	if len(candidates) == 1 {
		return accept(candidates[0].title, candidates[0].scenes)
	}

	distinctTitles := map[string]bool{}
	for _, c := range candidates {
		distinctTitles[c.title] = true
	}

	if len(distinctTitles) == 1 {
		var allScenes []models.Scene
		for _, c := range candidates {
			allScenes = append(allScenes, c.scenes...)
		}
		return accept(candidates[0].title, allScenes)
	}

	// Pick the longest matching title as the most-specific match (more
	// characters = more discriminating). Length is in Unicode codepoints,
	// not bytes — `len(s)` would over-count multi-byte titles like "Café"
	// (5 bytes / 4 chars) and bias the tie-break against ASCII titles.
	// Two titles of equal codepoint length but different content stays
	// ambiguous (we can't pick one over the other without more signal).
	best := candidates[0]
	tied := false
	for _, c := range candidates[1:] {
		codepoints := countCodepoints(c.title)
		bestCodepoints := countCodepoints(best.title)
		if codepoints > bestCodepoints {
			best = c
			tied = false
		} else if codepoints == bestCodepoints && c.title != best.title {
			tied = true
		}
	}

	if tied {
		var all []models.Scene
		for _, c := range candidates {
			all = append(all, c.scenes...)
		}
		return MatchResult{
			Confidence: MatchAmbiguous,
			Candidates: len(distinctTitles),
			Undecided:  all,
		}
	}
	return accept(best.title, best.scenes)
}

// substringResult applies the same-title guard of the exact path: scenes that
// conflict on date or duration are different scenes, so the match is ambiguous.
func substringResult(scenes []models.Scene) MatchResult {
	if !exactScenesAgree(scenes) {
		return MatchResult{Confidence: MatchAmbiguous, Candidates: len(scenes), Undecided: scenes}
	}
	return MatchResult{Confidence: MatchSubstring, Scenes: scenes}
}

// sceneDateTolerance is how far two scenes' dates may differ and still be
// treated as the same scene across sites. Cross-site release dates can lag by a
// day; a larger gap signals genuinely different scenes.
const sceneDateTolerance = 36 * time.Hour

// exactScenesAgree reports whether every pair of scenes sharing one normalized
// title is mutually compatible (could be the same scene on different sites). A
// single conflicting pair makes the whole set ambiguous — conservative, but it
// prevents unrelated same-title scenes from being merged.
func exactScenesAgree(scenes []models.Scene) bool {
	scenes = distinctScenes(scenes)
	for i := 0; i < len(scenes); i++ {
		for j := i + 1; j < len(scenes); j++ {
			if !scenesCompatible(scenes[i], scenes[j]) {
				return false
			}
		}
	}
	return true
}

// Stores round a length differently by a second or two, and some give whole
// minutes, rounded up.
const (
	sameLengthSec       = 2
	wholeMinuteDateSpan = 180 * 24 * time.Hour
)

// soldInTwoStores reports whether two scenes with one title and dates far apart
// are one work that a creator put into a second store later. It takes two
// stores, a performer in common and the same length. A length in whole minutes
// says less, so the dates may then be at most half a year apart: a yearly
// special can be as long as the last one.
func soldInTwoStores(a, b models.Scene, gap time.Duration) bool {
	if a.SiteID == "" || b.SiteID == "" || a.SiteID == b.SiteID || a.Duration <= 0 || b.Duration <= 0 {
		return false
	}
	if !slices.ContainsFunc(a.Performers, func(p string) bool {
		return normName(p) != "" && slices.ContainsFunc(b.Performers, func(q string) bool { return normName(p) == normName(q) })
	}) {
		return false
	}
	short, long := min(a.Duration, b.Duration), max(a.Duration, b.Duration)
	return long-short <= sameLengthSec || long%60 == 0 && long-short < 60 && gap <= wholeMinuteDateSpan
}

// distinctScenes drops scenes that scenesCompatible cannot tell from an earlier
// one, as thousands of scenes may share a title.
func distinctScenes(scenes []models.Scene) []models.Scene {
	const few = 16
	if len(scenes) <= few {
		return scenes
	}
	type facts struct {
		sec            int64
		nsec, duration int
		ids            string
		site, people   string
	}
	// Stores and performers count only between dates far apart.
	var first, last time.Time
	for i := range scenes {
		d := scenes[i].Date
		if d.IsZero() {
			continue
		}
		if first.IsZero() || d.Before(first) {
			first = d
		}
		if d.After(last) {
			last = d
		}
	}
	farApart := last.Sub(first) > sceneDateTolerance

	var out []models.Scene
	seen := map[facts]bool{}
	for i := range scenes {
		s := &scenes[i]
		key := facts{sec: s.Date.Unix(), nsec: s.Date.Nanosecond(), duration: max(s.Duration, 0)}
		if farApart && !s.Date.IsZero() && s.Duration > 0 {
			key.site, key.people = s.SiteID, strings.Join(s.Performers, "\x00")
		}
		if len(s.ExternalIDs) > 0 {
			key.ids = fmt.Sprint(s.ExternalIDs) // in key order
		}
		if !seen[key] {
			seen[key] = true
			out = append(out, *s)
		}
	}
	return out
}

// scenesCompatible reports whether two scenes could be the same underlying
// scene. Known durations that aren't close, or known dates more than
// sceneDateTolerance apart (but see soldInTwoStores), mark them as different.
// Missing data can't disagree, so it never blocks a legitimate cross-site merge.
func scenesCompatible(a, b models.Scene) bool {
	if same, known := externalIDsAgree(a, b); known {
		return same
	}
	if a.Duration > 0 && b.Duration > 0 && !durationClose(a.Duration, float64(b.Duration)) {
		return false
	}
	if !a.Date.IsZero() && !b.Date.IsZero() {
		gap := a.Date.Sub(b.Date)
		if gap < 0 {
			gap = -gap
		}
		if gap > sceneDateTolerance && !soldInTwoStores(a, b, gap) {
			return false
		}
	}
	return true
}

// titleWordMinRatio is the share of filename words a title must cover in passes 1 and 2.
const titleWordMinRatio = 0.5

const durationTolerancePct = 0.10
const durationToleranceMin = 30.0

func durationClose(fssDuration int, fileDuration float64) bool {
	if fssDuration == 0 || fileDuration == 0 {
		return true
	}
	diff := fileDuration - float64(fssDuration)
	if diff < 0 {
		diff = -diff
	}
	tolerance := fileDuration * durationTolerancePct
	if tolerance < durationToleranceMin {
		tolerance = durationToleranceMin
	}
	return diff <= tolerance
}

// filterByDuration keeps scenes whose duration is close to the file's. With
// needKnown, a scene without a duration is dropped instead of passing.
func filterByDuration(scenes []models.Scene, fileDuration float64, needKnown bool) []models.Scene {
	if fileDuration == 0 {
		return scenes
	}
	var out []models.Scene
	for _, s := range scenes {
		if needKnown && s.Duration <= 0 {
			continue
		}
		if durationClose(s.Duration, fileDuration) {
			out = append(out, s)
		}
	}
	return out
}

// durationConfirmed reports whether a known runtime backs any of the scenes,
// which filterByDuration has already checked against the file.
func durationConfirmed(scenes []models.Scene, fileDuration float64) bool {
	return fileDuration > 0 && slices.ContainsFunc(scenes, func(s models.Scene) bool { return s.Duration > 0 })
}

// containsPhrase reports whether title's words appear in s in order and
// without a gap. Both are normalized.
func containsPhrase(s, title string) bool {
	return strings.Contains(" "+s+" ", " "+title+" ")
}

// countCodepoints returns the number of Unicode codepoints (runes) in s.
// `range string` walks runes, so this avoids the allocation of `len([]rune(s))`
// while still being correct for non-ASCII input where `len(s)` (byte count)
// would be wrong.
func countCodepoints(s string) int {
	n := 0
	for range s {
		n++
	}
	return n
}

// externalIDsAgree compares the cross-site IDs two scenes both carry. known is
// false when they share no source, so the date/duration heuristics decide; a
// shared ID settles it, and a differing ID for one source means different scenes.
func externalIDsAgree(a, b models.Scene) (same, known bool) {
	for src, av := range a.ExternalIDs {
		if bv, ok := b.ExternalIDs[src]; ok && av != "" && bv != "" {
			if av == bv {
				return true, true
			}
			known = true
		}
	}
	return false, known
}
