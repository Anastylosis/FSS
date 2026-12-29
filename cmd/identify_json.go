package cmd

import (
	"path/filepath"

	"github.com/Anastylosis/FSS/identify"
	"github.com/Anastylosis/FSS/match"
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

	raw    []identify.Result
	absDir string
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
}

type identifyPostersJSON struct {
	Saved       int `json:"saved"`
	Unavailable int `json:"unavailable"`
}

type identifyFileJSON struct {
	File string `json:"file"`
	// Status is matched, unmatched, ambiguous, skipped or failed (matched,
	// but the .nfo could not be written). On a dry run matched means
	// "would be written".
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

	// Set only with --torrents.
	Method              string   `json:"method,omitempty"`
	Reason              string   `json:"reason,omitempty"`
	PossiblePerformers  []string `json:"possiblePerformers,omitempty"`
	AmbiguousPerformers []string `json:"ambiguousPerformers,omitempty"`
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
			f.Status = "ambiguous"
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
				f.Sources = append(f.Sources, identifySourceJSON{StudioURL: sc.StudioURL, SceneID: sc.ID, Title: sc.Title, URL: sc.URL})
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

func lowerConfidence(c match.MatchConfidence) string {
	if c == match.MatchExact {
		return "exact"
	}
	return "substring"
}
