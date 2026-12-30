package cmd

import (
	"path/filepath"

	"github.com/Anastylosis/FSS/identify"
	"github.com/Anastylosis/FSS/match"
	"github.com/Anastylosis/FSS/models"
)

// The --format json result of `fss identify`; see docs/json-output.md.

type identifyResultJSON struct {
	Directory   string               `json:"directory"`
	Source      scenesSource         `json:"source"`
	Apply       bool                 `json:"apply"`
	Found       int                  `json:"found"`
	Processed   int                  `json:"processed"`
	Interrupted bool                 `json:"interrupted"`
	Stats       identifyStatsJSON    `json:"stats"`
	Files       []identifyFileJSON   `json:"files"`
	Posters     *identifyPostersJSON `json:"posters,omitempty"`
	ReportPath  string               `json:"reportPath,omitempty"`
	// TorrentProblems lists what --torrents could not read.
	TorrentProblems []torrentProblemJSON `json:"torrentProblems,omitempty"`
	PerformersFrom  *performersFromJSON  `json:"performersFrom,omitempty"`
	// StoredSource is set when --torrents goes with stored scenes.
	StoredSource *scenesSource `json:"storedSource,omitempty"`
	// Plan is set with --save-plan and --apply-plan.
	Plan *planInfoJSON `json:"plan,omitempty"`

	raw    []identify.Result
	absDir string
	poster bool // of the applied plan

	madePlan *identifyPlanFile // the plan itself, with makePlan
}

// performersFromJSON says which server --performers-from read, and how many
// performers it has.
type performersFromJSON struct {
	Server string `json:"server"`
	Count  int    `json:"count"`
}

type torrentProblemJSON struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

type identifyStatsJSON struct {
	Total     int `json:"total"`
	Matched   int `json:"matched"`
	Unmatched int `json:"unmatched"`
	Ambiguous int `json:"ambiguous"`
	Skipped   int `json:"skipped"`
	// Failed is omitted when zero so runs without a write failure are unchanged.
	Failed int `json:"failed,omitempty"`
	// Only with --apply-plan, and left out when zero.
	Changed        int `json:"changed,omitempty"`
	AlreadyApplied int `json:"alreadyApplied,omitempty"`
}

type identifyPostersJSON struct {
	Saved       int `json:"saved"`
	Unavailable int `json:"unavailable"`
}

type identifyFileJSON struct {
	// ID is what --only takes. It is set for what is in a plan.
	ID   string `json:"id,omitempty"`
	File string `json:"file"`
	// Status is matched, unmatched, ambiguous, skipped or failed (matched,
	// but the .nfo could not be written). On a dry run matched means
	// "would be written". --apply-plan adds changed and alreadyApplied, with
	// the reason in SkipReason.
	Status      string               `json:"status"`
	Confidence  string               `json:"confidence,omitempty"`
	SkipReason  string               `json:"skipReason,omitempty"`
	Title       string               `json:"title,omitempty"`
	Sources     []identifySourceJSON `json:"sources,omitempty"`
	NFOPath     string               `json:"nfoPath,omitempty"`
	NFOWritten  bool                 `json:"nfoWritten"`
	PosterPath  string               `json:"posterPath,omitempty"`
	PosterError string               `json:"posterError,omitempty"`
	WriteError  string               `json:"writeError,omitempty"`
	// CandidateScenes are the scenes that fit an ambiguous file, at most 20.
	CandidateScenes []candidateSceneJSON `json:"candidateScenes,omitempty"`
	// NotInPlan lists what --save-plan left out.
	NotInPlan []string `json:"notInPlan,omitempty"`

	// Set only with --torrents, or a database that holds torrent data.
	Method              string   `json:"method,omitempty"`
	Reason              string   `json:"reason,omitempty"`
	PossiblePerformers  []string `json:"possiblePerformers,omitempty"`
	AmbiguousPerformers []string `json:"ambiguousPerformers,omitempty"`
	joinedJSON
}

type identifySourceJSON struct {
	StudioURL string `json:"studioUrl"`
	SceneID   string `json:"sceneId"`
	Title     string `json:"title"`
	URL       string `json:"url,omitempty"`
}

func buildIdentifyResult(absDir string, src sceneSource, o identifyOpts, videos []string, results []identify.Result) *identifyResultJSON {
	s := identify.Summarize(results)
	res := &identifyResultJSON{
		Directory: absDir,
		Source:    scenesSource{Kind: src.kind, Path: src.desc},
		Apply:     o.apply,
		Found:     len(videos),
		Processed: len(results),
		Stats:     identifyStatsJSON{Total: s.Total, Matched: s.Matched, Unmatched: s.Unmatched, Ambiguous: s.Ambiguous, Skipped: s.Skipped, Failed: s.Failed},
		Files:     []identifyFileJSON{},
	}
	var saved, failed int
	for _, r := range results {
		rel, err := filepath.Rel(absDir, r.VideoPath)
		if err != nil || rel == "" {
			rel = r.VideoPath
		}
		f := identifyFileJSON{
			File:                filepath.ToSlash(rel),
			Method:              r.Method,
			Reason:              r.Reason,
			PossiblePerformers:  r.PossiblePerformers,
			AmbiguousPerformers: r.AmbiguousPerformers,
		}
		switch {
		case r.Skipped:
			f.Status, f.SkipReason = "skipped", r.SkipReason
		case r.Confidence == match.MatchAmbiguous:
			f.Status, f.CandidateScenes = "ambiguous", candidateScenes(r.Undecided)
		case r.Scene == nil:
			f.Status = "unmatched"
		default:
			f.Status = "matched"
			if r.Failed {
				f.Status = "failed"
				f.WriteError = r.WriteError.Error()
			}
			f.Confidence = lowerConfidence(r.Confidence)
			f.Title = r.Scene.Title
			f.NFOPath = r.NFOPath
			f.NFOWritten = o.apply && !r.Failed
			f.PosterPath = r.PosterPath
			for _, sc := range r.Matched {
				f.Sources = append(f.Sources, newIdentifySource(sc))
			}
			if r.PosterError != nil {
				f.PosterError = r.PosterError.Error()
				failed++
			} else if r.PosterPath != "" {
				saved++
			}
		}
		res.Files = append(res.Files, f)
	}
	if o.poster && o.apply {
		res.Posters = &identifyPostersJSON{Saved: saved, Unavailable: failed}
	}
	return res
}

// addJoined records what the stored scenes gave beside the torrents.
func (res *identifyResultJSON) addJoined(l *torrentLookup) {
	if l.stored == nil {
		return
	}
	if !l.storedFirst {
		res.StoredSource = &scenesSource{Kind: l.storedSource.kind, Path: l.storedSource.desc}
	}
	for i, r := range res.raw {
		f, found := &res.Files[i], l.joined[r.VideoPath]
		f.joinedJSON = found.joinedJSON
		if r.Scene == nil {
			f.StoredMatch, f.FromStored, f.FromTorrent = "", nil, nil
			continue
		}
		if l.storedFirst {
			continue // see restoreMatches
		}
		if r.Method == "" {
			f.Confidence = lowerConfidence(found.confidence)
		}
		for _, sc := range found.scenes {
			f.Sources = append(f.Sources, newIdentifySource(sc))
		}
	}
}

func (res *identifyResultJSON) joinedAt(i int) joinedJSON {
	if i < len(res.Files) {
		return res.Files[i].joinedJSON
	}
	return joinedJSON{}
}

// skipLabel names why the text output leaves a file out.
func (res *identifyResultJSON) skipLabel(i int) string {
	if i < len(res.Files) {
		switch res.Files[i].Status {
		case "changed":
			return "CHANGED"
		case "alreadyApplied":
			return "APPLIED"
		}
	}
	return "SKIP"
}

func newIdentifySource(sc models.Scene) identifySourceJSON {
	return identifySourceJSON{StudioURL: sc.StudioURL, SceneID: sc.ID, Title: sc.Title, URL: sc.URL}
}

func lowerConfidence(c match.MatchConfidence) string {
	if c == match.MatchExact {
		return "exact"
	}
	return "substring"
}
