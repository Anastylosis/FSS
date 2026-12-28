package fssrunner

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"
)

// Studio statuses in a forget result (docs/json-output.md#forget).
const (
	ForgetWouldRemove   = "would_remove"
	ForgetRemoved       = "removed"
	ForgetNotFound      = "not_found"
	ForgetNotRemoved    = "not_removed"
	ForgetPartlyRemoved = "partly_removed"
	// A studio holding only an interrupted-scrape mark: success, nothing removed.
	ForgetWouldClearMark = "would_clear_mark"
	ForgetMarkCleared    = "mark_cleared"
	ForgetWouldRestore   = "would_restore"
	ForgetRestored       = "restored"
	ForgetSkipped        = "skipped"
	ForgetFailed         = "failed"
)

// Reasons of a forget's "refused" error.
const (
	ReasonNotConfirmed = "not_confirmed"
	ReasonNoSpace      = "insufficient_space"
	ReasonOtherStore   = "other_store"
)

// ErrNoTrashName: a restore must name its trash folder, never "the newest".
var ErrNoTrashName = errors.New("fssrunner: a restore needs the trash folder's name")

type ForgetStore struct {
	Kind string `json:"kind"` // "sqlite" or "flat"
	Path string `json:"path"`
}

type ForgetStudio struct {
	Input          string   `json:"input,omitempty"`
	URL            string   `json:"url"`
	Name           string   `json:"name,omitempty"`
	Status         string   `json:"status"`
	Scenes         int      `json:"scenes"`
	SoftDeleted    int      `json:"softDeleted"`
	PriceSnapshots int      `json:"priceSnapshots"`
	Runs           int      `json:"runs"`
	Files          []string `json:"files,omitempty"`
	Exports        []string `json:"exports,omitempty"`
	TrashFiles     []string `json:"trashFiles,omitempty"`
	Error          string   `json:"error,omitempty"`
}

type ForgetTotals struct {
	Studios        int `json:"studios"`
	Scenes         int `json:"scenes"`
	PriceSnapshots int `json:"priceSnapshots"`
	Runs           int `json:"runs"`
	Exports        int `json:"exports"`
	NotFound       int `json:"notFound"`
}

// ForgetDatabase is set with --all on a database.
type ForgetDatabase struct {
	Path         string  `json:"path"`
	Bytes        int64   `json:"bytes"`
	FreeBytes    *uint64 `json:"freeBytes"`
	Copy         string  `json:"copy,omitempty"`
	Reclaimed    bool    `json:"reclaimed,omitempty"`
	BytesAfter   int64   `json:"bytesAfter,omitempty"`
	ReclaimError string  `json:"reclaimError,omitempty"`
}

type TrashEntry struct {
	Name      string      `json:"name"`
	Path      string      `json:"path"`
	CreatedAt time.Time   `json:"createdAt"`
	Store     ForgetStore `json:"store"`
	All       bool        `json:"all"`
	Studios   int         `json:"studios"`
	Scenes    int         `json:"scenes"`
	Complete  bool        `json:"complete"`
}

type RestoredStudio struct {
	URL     string `json:"url"`
	Name    string `json:"name,omitempty"`
	Status  string `json:"status"`
	Scenes  int    `json:"scenes"`
	Runs    int    `json:"runs"`
	Reason  string `json:"reason,omitempty"`
	Error   string `json:"error,omitempty"`
	Warning string `json:"warning,omitempty"`
}

type RestoreInfo struct {
	Root      string           `json:"root"`
	Available []TrashEntry     `json:"available"`
	Chosen    string           `json:"chosen,omitempty"`
	Studios   []RestoredStudio `json:"studios"`
}

// ForgetResult is `fss forget --format json`, in both modes.
type ForgetResult struct {
	Mode         string          `json:"mode"` // "forget" or "restore"
	Applied      bool            `json:"applied"`
	Store        ForgetStore     `json:"store"`
	All          bool            `json:"all,omitempty"`
	Studios      []ForgetStudio  `json:"studios"`
	Totals       ForgetTotals    `json:"totals"`
	Trash        string          `json:"trash,omitempty"`
	Database     *ForgetDatabase `json:"database,omitempty"`
	Swept        []string        `json:"swept"`
	Pruned       map[string]int  `json:"vocabularyPruned,omitempty"`
	SkippedFiles []string        `json:"skippedFiles,omitempty"`
	Restore      *RestoreInfo    `json:"restore,omitempty"`
}

// TrashName is the trash folder's name, which is what a restore takes.
func (r ForgetResult) TrashName() string {
	if r.Trash == "" {
		return ""
	}
	// fss may run on another OS than the one that built this, in tests.
	return filepath.Base(strings.ReplaceAll(r.Trash, `\`, "/"))
}

type ForgetOptions struct {
	DB    string // "" means the configured database
	URLs  []string
	All   bool
	Apply bool
	Files bool
	// Yes confirms --all --apply, which fss refuses in JSON mode without it.
	Yes bool
}

// Forget runs `fss forget`. fss fills in the result on a failure too, so it
// comes back together with a *CommandError. URLs that do not fit on one
// command line are ErrCommandLineTooLong: forget has no --targets-from, and
// splitting would make several trash folders.
func (r *Runner) Forget(ctx context.Context, o ForgetOptions) (ForgetResult, error) {
	args := []string{"forget", dbFlag(o.DB)}
	args = appendBool(args, "all", o.All)
	args = appendBool(args, "apply", o.Apply)
	args = appendBool(args, "files", o.Files)
	args = appendBool(args, "yes", o.Yes)
	if len(o.URLs) > 0 {
		args = append(append(args, "--"), o.URLs...)
	}
	limit := r.CommandLineLimit
	if limit <= 0 {
		limit = DefaultCommandLineLimit
	}
	if commandLineLength(r.Path, args) > limit {
		return ForgetResult{}, ErrCommandLineTooLong
	}
	return result(Call[ForgetResult](ctx, r, args...))
}

// Restore runs `fss forget --restore <name>`. An empty name is the dry run
// that lists the trash (and previews the newest complete folder); an apply
// always needs the name.
func (r *Runner) Restore(ctx context.Context, db, name string, apply bool) (ForgetResult, error) {
	if apply && name == "" {
		return ForgetResult{}, ErrNoTrashName
	}
	args := []string{"forget", dbFlag(db), "--restore"}
	args = appendBool(args, "apply", apply)
	if name != "" {
		args = append(args, "--", name)
	}
	return result(Call[ForgetResult](ctx, r, args...))
}
