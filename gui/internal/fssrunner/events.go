package fssrunner

import (
	"bytes"
	"encoding/json"
)

type EventType string

// start, total, progress and warning appear only with `scrape --progress`.
const (
	EventTarget   EventType = "target"
	EventSummary  EventType = "summary"
	EventStart    EventType = "start"
	EventTotal    EventType = "total"
	EventProgress EventType = "progress"
	EventWarning  EventType = "warning"
	// EventUnknown is a line of a type this package does not know, or a line
	// that is not a JSON object. It is never an error.
	EventUnknown EventType = "unknown"
)

// Event is one line of the scrape stream. Exactly one payload pointer is set
// for a known type; none for EventUnknown.
type Event struct {
	Type          EventType  `json:"type"`
	LineType      string     `json:"lineType,omitempty"` // the type as written on the line
	FormatVersion int        `json:"formatVersion"`
	OK            bool       `json:"ok"`
	Error         *ErrorInfo `json:"error,omitempty"`

	Target   *TargetResult `json:"target,omitempty"`
	Summary  *Summary      `json:"summary,omitempty"`
	Start    *StartInfo    `json:"start,omitempty"`
	Total    *TotalInfo    `json:"total,omitempty"`
	Progress *ProgressInfo `json:"progress,omitempty"`
	Warning  *WarningInfo  `json:"warning,omitempty"`

	// DecodeError says why a line could not be read; the event is then
	// EventUnknown, or a known type with a nil payload.
	DecodeError string `json:"decodeError,omitempty"`
	Raw         []byte `json:"-"`
}

const (
	StatusSaved       = "saved"
	StatusPartial     = "partial"
	StatusRefused     = "refused"
	StatusFailed      = "failed"
	StatusInterrupted = "interrupted"
	StatusSkipped     = "skipped"
)

const (
	RefusalZeroScenes       = "zero_scenes"
	RefusalCoverageCollapse = "coverage_collapse"
)

// TargetResult is the result of a "target" line. Coverage, Filled and Complete are
// absent when the scrape never ran.
type TargetResult struct {
	URL            string    `json:"url"`
	SiteID         string    `json:"siteId,omitempty"`
	Creator        string    `json:"creator,omitempty"`
	Mode           string    `json:"mode"`
	Language       string    `json:"language,omitempty"`
	Status         string    `json:"status"`
	ScenesSaved    int       `json:"scenesSaved"`
	Coverage       *Coverage `json:"coverage,omitempty"`
	Filled         *Filled   `json:"filled,omitempty"`
	Complete       *bool     `json:"complete,omitempty"`
	StoppedEarly   bool      `json:"stoppedEarly"`
	Failures       Failures  `json:"failures"`
	Written        []string  `json:"written"`
	ElapsedSeconds float64   `json:"elapsedSeconds"`
	RefusalReason  string    `json:"refusalReason,omitempty"`
	// DetailMissingScenes: scenes stored without their detail page.
	DetailMissingScenes int `json:"detailMissingScenes,omitempty"`
	// Repair: the studio's whole listing was walked after a cut-off scrape.
	Repair bool `json:"repair,omitempty"`
}

type Coverage struct {
	Stored  int `json:"stored"`
	Seen    int `json:"seen"`
	Dropped int `json:"dropped"`
	Fresh   int `json:"fresh"`
}

// Filled counts the saved scenes that have each field populated.
type Filled struct {
	Title       int `json:"title"`
	Date        int `json:"date"`
	Performers  int `json:"performers"`
	Tags        int `json:"tags"`
	Duration    int `json:"duration"`
	Thumbnail   int `json:"thumbnail"`
	Description int `json:"description"`
	Price       int `json:"price"`
}

type Failures struct {
	Transport int `json:"transport"`
	Parse     int `json:"parse"`
	Absent    int `json:"absent"`
	Unknown   int `json:"unknown"`
}

type Summary struct {
	Targets     int  `json:"targets"`
	Saved       int  `json:"saved"`
	Failed      int  `json:"failed"`
	Refused     int  `json:"refused"`
	Skipped     int  `json:"skipped"`
	Interrupted bool `json:"interrupted"`
	// Marketplace is set when the run was a marketplace's main page.
	Marketplace *Marketplace `json:"marketplace,omitempty"`
}

// Marketplace is the size of a whole-marketplace run. Delays are in milliseconds.
type Marketplace struct {
	URL              string `json:"url"`
	SiteID           string `json:"siteId"`
	CreatorsFound    int    `json:"creatorsFound"`
	Empty            int    `json:"empty,omitempty"`
	UpToDate         int    `json:"upToDate"`
	Due              int    `json:"due"`
	Limit            int    `json:"limit,omitempty"`
	Queued           int    `json:"queued"`
	SuggestedDelayMs int64  `json:"suggestedDelayMs"`
	DelayMs          int64  `json:"delayMs"`
	Database         string `json:"database"`
	// Unchanged: past-window creators the site's video sitemap cleared.
	Unchanged int `json:"unchanged,omitempty"`
	// RefreshShortcut is set when the run tried to skip unchanged creators.
	RefreshShortcut *RefreshShortcut `json:"refreshShortcut,omitempty"`
	// Repairs: cut-off creators the run scrapes first.
	Repairs int `json:"repairs,omitempty"`
	// Stopped is set when the run ended before its queue was done.
	Stopped *MarketStop `json:"stopped,omitempty"`
}

// RefreshShortcut says whether the video-sitemap shortcut was used. Reason
// is "failed", "implausible" or "stale" when it was not.
type RefreshShortcut struct {
	Used     bool   `json:"used"`
	Requests int    `json:"requests"`
	Reason   string `json:"reason,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

// MarketStop says how far a stopped marketplace run got. Reason is
// "interrupted" or "blocked"; CutOff is the creator left partly stored.
type MarketStop struct {
	Reason    string `json:"reason"`
	Finished  int    `json:"finished"`
	Remaining int    `json:"remaining"`
	CutOff    string `json:"cutOff,omitempty"`
	Blocked   int    `json:"blocked,omitempty"`
}

// StartInfo is a "start" line: a target began. Index is 1-based.
type StartInfo struct {
	URL     string `json:"url"`
	SiteID  string `json:"siteId,omitempty"`
	Creator string `json:"creator,omitempty"`
	Mode    string `json:"mode,omitempty"`
	Index   int    `json:"index"`
	Count   int    `json:"count"`
}

// TotalInfo is a "total" line: the scraper announced how many scenes to expect.
type TotalInfo struct {
	URL   string `json:"url,omitempty"`
	Total int    `json:"total"`
}

// ProgressInfo is a "progress" line. Final closes the target and is always
// sent, even with no scenes; Total is absent when the scraper reports none.
type ProgressInfo struct {
	URL    string `json:"url,omitempty"`
	Scenes int    `json:"scenes"`
	Total  int    `json:"total,omitempty"`
	Final  bool   `json:"final,omitempty"`
}

// WarningInfo is a "warning" line: what text mode prints as [warn] or
// [notice]. URL is absent for a warning about the whole run.
type WarningInfo struct {
	URL     string `json:"url,omitempty"`
	Level   string `json:"level,omitempty"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

type rawLine struct {
	FormatVersion int             `json:"formatVersion"`
	Command       string          `json:"command"`
	Type          string          `json:"type"`
	OK            bool            `json:"ok"`
	Result        json.RawMessage `json:"result"`
	Error         *ErrorInfo      `json:"error"`
}

// ParseLine decodes one line of the scrape stream. It never fails: anything
// it cannot read becomes EventUnknown.
func ParseLine(line []byte) Event {
	line = bytes.TrimSpace(line)
	ev := Event{Type: EventUnknown, Raw: line}
	var rl rawLine
	if err := json.Unmarshal(line, &rl); err != nil {
		ev.DecodeError = err.Error()
		return ev
	}
	ev.LineType, ev.FormatVersion, ev.OK, ev.Error = rl.Type, rl.FormatVersion, rl.OK, rl.Error

	var target any
	switch EventType(rl.Type) {
	case EventTarget:
		ev.Target = &TargetResult{}
		target = ev.Target
	case EventSummary:
		ev.Summary = &Summary{}
		target = ev.Summary
	case EventStart:
		ev.Start = &StartInfo{}
		target = ev.Start
	case EventTotal:
		ev.Total = &TotalInfo{}
		target = ev.Total
	case EventProgress:
		ev.Progress = &ProgressInfo{}
		target = ev.Progress
	case EventWarning:
		ev.Warning = &WarningInfo{}
		target = ev.Warning
	default:
		return ev
	}
	ev.Type = EventType(rl.Type)
	if len(rl.Result) == 0 || bytes.Equal(rl.Result, []byte("null")) {
		ev.clearPayload()
		return ev
	}
	if err := json.Unmarshal(rl.Result, target); err != nil {
		ev.clearPayload()
		ev.DecodeError = err.Error()
	}
	return ev
}

func (ev *Event) clearPayload() {
	ev.Target, ev.Summary, ev.Start, ev.Total, ev.Progress, ev.Warning = nil, nil, nil, nil, nil, nil
}
