package cmd

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
)

// The --format json result of `fss stash import`; see docs/json-output.md.

type importResultJSON struct {
	Apply         bool                   `json:"apply"`
	Stats         importStatsJSON        `json:"stats"`
	Scenes        []importSceneJSON      `json:"scenes"`
	WouldCreate   *importWouldCreateJSON `json:"wouldCreate,omitempty"`
	Failures      []importFailureJSON    `json:"failures"`
	ChangelogPath string                 `json:"changelogPath,omitempty"`
	CoverKept     int                    `json:"-"` // Cove JSON only
	// Plan is set with --save-plan and --apply-plan.
	Plan *planInfoJSON `json:"plan,omitempty"`
	// madePlan is the plan itself, with makePlan.
	madePlan *importPlanFile
	// SkippedReasons splits Stats.Skipped; see the skip constants.
	SkippedReasons map[string]int `json:"skippedReasons,omitempty"`
	importTorrentsJSON
}

// importTorrentsJSON is set only with --torrents.
type importTorrentsJSON struct {
	TorrentProblems []torrentProblemJSON `json:"torrentProblems,omitempty"`
	// DroppedTags are not on the server, and DroppedStudios are not certain
	// enough to create.
	DroppedTags    []string `json:"droppedTags,omitempty"`
	DroppedStudios []string `json:"droppedStudios,omitempty"`
}

type importStatsJSON struct {
	Total     int `json:"total"`
	Matched   int `json:"matched"`
	Updated   int `json:"updated"`
	Skipped   int `json:"skipped"`
	Ambiguous int `json:"ambiguous"`
	UpToDate  int `json:"upToDate"`
	Partial   int `json:"partial"`
	Failed    int `json:"failed"`

	// Only with --apply-plan, and left out when zero.
	Changed        int `json:"changed,omitempty"`
	AlreadyApplied int `json:"alreadyApplied,omitempty"`
}

type importSceneJSON struct {
	StashSceneID string `json:"stashSceneId"`
	Filename     string `json:"filename"`
	MatchedTo    string `json:"matchedTo,omitempty"`
	Status       string `json:"status"`
	Candidates   int    `json:"candidates,omitempty"`
	// CandidateScenes are the first 20 of the scenes that fit an ambiguous one.
	CandidateScenes []candidateSceneJSON       `json:"candidateScenes,omitempty"`
	Changes         map[string]importFieldJSON `json:"changes,omitempty"`
	Conflicts       []importConflictJSON       `json:"conflicts,omitempty"`
	CoverKept       bool                       `json:"-"` // Cove JSON only
	// NotInPlan lists the fields that --save-plan left out.
	NotInPlan []string `json:"notInPlan,omitempty"`

	// Set only with --torrents; Reason also with --apply-plan.
	Method              string   `json:"method,omitempty"`
	Reason              string   `json:"reason,omitempty"`
	PossiblePerformers  []string `json:"possiblePerformers,omitempty"`
	AmbiguousPerformers []string `json:"ambiguousPerformers,omitempty"`
	joinedJSON
}

type candidateSceneJSON struct {
	Title    string `json:"title"`
	SiteID   string `json:"siteId"`
	URL      string `json:"url,omitempty"`
	Date     string `json:"date,omitempty"`
	Duration int    `json:"duration,omitempty"`
}

const maxCandidateScenes = 20

func candidateScenes(scenes []models.Scene) []candidateSceneJSON {
	var out []candidateSceneJSON
	for _, s := range scenes[:min(len(scenes), maxCandidateScenes)] {
		c := candidateSceneJSON{Title: s.Title, SiteID: s.SiteID, URL: s.URL, Duration: s.Duration}
		if !s.Date.IsZero() {
			c.Date = s.Date.Format(time.DateOnly)
		}
		out = append(out, c)
	}
	return out
}

// printCandidates names the first few scenes that fit an ambiguous file.
func printCandidates(w io.Writer, scenes []models.Scene) {
	const few = 5
	for _, c := range candidateScenes(scenes[:min(len(scenes), few)]) {
		facts := []string{c.SiteID}
		if c.Date != "" {
			facts = append(facts, c.Date)
		}
		if c.Duration > 0 {
			facts = append(facts, (time.Duration(c.Duration) * time.Second).String())
		}
		_, _ = fmt.Fprintf(w, "    ? %q (%s)  %s\n", c.Title, strings.Join(facts, ", "), c.URL)
	}
	if n := len(scenes) - few; n > 0 {
		_, _ = fmt.Fprintf(w, "    … and %d more\n", n)
	}
}

type importFieldJSON struct {
	From  any      `json:"from,omitempty"`
	To    any      `json:"to,omitempty"`
	Added []string `json:"added,omitempty"`
}

type importConflictJSON struct {
	Field   string   `json:"field"`
	Kept    string   `json:"kept"`
	Dropped []string `json:"dropped"`
}

type importWouldCreateJSON struct {
	Performers []string `json:"performers"`
	Tags       []string `json:"tags"`
	Studios    []string `json:"studios"`
}

type importFailureJSON struct {
	SceneID  string `json:"sceneId"`
	Filename string `json:"filename"`
	Op       string `json:"op"`
	Name     string `json:"name,omitempty"`
	Error    string `json:"error"`
}

// mergeConflicts lists the scalar fields where the contributing sites
// disagreed. Kept is empty when the value came from Stash itself.
func mergeConflicts(merged match.MergedScene) []importConflictJSON {
	var out []importConflictJSON
	for _, field := range []string{"title", "description", "date", "studio", "duration", "resolution"} {
		src, ok := merged.Sources[field]
		if !ok || !src.Conflicted() {
			continue
		}
		out = append(out, importConflictJSON{Field: field, Kept: src.Site, Dropped: src.Discarded})
	}
	return out
}

func jsonChanges(changes map[string]changelogFieldDiff) map[string]importFieldJSON {
	if len(changes) == 0 {
		return nil
	}
	out := make(map[string]importFieldJSON, len(changes))
	for field, d := range changes {
		out[field] = importFieldJSON{From: d.From, To: d.To, Added: d.Added}
	}
	return out
}

func newSceneRecord(sceneID, filename string, merged match.MergedScene, changes map[string]changelogFieldDiff) importSceneJSON {
	return importSceneJSON{
		StashSceneID: sceneID,
		Filename:     filename,
		MatchedTo:    merged.Title,
		Changes:      jsonChanges(changes),
		Conflicts:    mergeConflicts(merged),
	}
}

func (r *importRun) result() *importResultJSON {
	res := &importResultJSON{
		Apply: r.o.apply,
		Stats: importStatsJSON{
			Total: r.stats.total, Matched: r.stats.matched, Updated: r.stats.updated,
			Skipped: r.stats.skipped, Ambiguous: r.stats.ambiguous, UpToDate: r.stats.upToDate,
			Partial: r.stats.partial, Failed: r.stats.failed,
			Changed: r.stats.changed, AlreadyApplied: r.stats.alreadyApplied,
		},
		Plan:           r.planInfo,
		SkippedReasons: r.stats.skippedReasons,
		Scenes:         r.records,
		CoverKept:      r.stats.coverKept,
		Failures:       make([]importFailureJSON, 0, len(r.failures)),
	}
	if res.Scenes == nil {
		res.Scenes = []importSceneJSON{}
	}
	for _, f := range r.failures {
		res.Failures = append(res.Failures, importFailureJSON{
			SceneID: f.SceneID, Filename: f.Filename, Op: f.Op, Name: f.Name, Error: f.Err.Error(),
		})
	}
	if !r.o.apply {
		res.WouldCreate = &importWouldCreateJSON{
			Performers: nonNil(r.lookup.wouldCreate(r.lookup.performers)),
			Tags:       nonNil(r.lookup.wouldCreate(r.lookup.tags)),
			Studios:    nonNil(r.lookup.wouldCreate(r.lookup.studios)),
		}
	}
	if r.tor != nil {
		res.importTorrentsJSON = importTorrentsJSON{
			TorrentProblems: r.tor.problems, DroppedTags: sortedNames(r.tor.droppedTags), DroppedStudios: sortedNames(r.tor.droppedStudios),
		}
	}
	if r.clw.wrote {
		res.ChangelogPath = filepath.Join(r.clw.dir, r.clw.name)
	}
	return res
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
