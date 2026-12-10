package bridge

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"time"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

// forgetRunner is the part of the real runner that removes and restores
// studios; tests provide a fake.
type forgetRunner interface {
	Forget(ctx context.Context, o fssrunner.ForgetOptions) (fssrunner.ForgetResult, error)
	Restore(ctx context.Context, db, name string, apply bool) (fssrunner.ForgetResult, error)
}

const (
	forgetPreviewTimeout = 10 * time.Minute
	// An --all apply copies the whole database first and shrinks it after.
	forgetTimeout = 6 * time.Hour
)

// RemoveRequest names what to remove: the studios by URL, or All.
type RemoveRequest struct {
	URLs []string `json:"urls"`
	All  bool     `json:"all"`
	// Files also removes the studios' exported JSON/CSV files.
	Files bool `json:"files"`
}

// RemoveOutcome is one `fss forget` run, a removal or a restore. fss fills in
// Result on a failure too, so a failure fss reported comes back here, with
// its error code and reason, rather than as an error.
type RemoveOutcome struct {
	Result fssrunner.ForgetResult `json:"result"`
	// TrashName is the trash folder this removal wrote; Undo restores it by name.
	TrashName string       `json:"trashName"`
	Code      string       `json:"code"`
	Reason    string       `json:"reason"`
	Error     *BridgeError `json:"error"`
}

// LastRemoval is the newest complete trash folder of this library, as fss
// lists it, with what restoring it would do now.
type LastRemoval struct {
	Backup *fssrunner.TrashEntry `json:"backup"`
	// Restorable counts the studios a restore would bring back now; the rest
	// are back in the library already, or skipped for fss's reason.
	Restorable int                        `json:"restorable"`
	Studios    []fssrunner.RestoredStudio `json:"studios"`
	Error      *BridgeError               `json:"error"`
}

// CodeTooManyStudios: the selection does not fit on one fss command line.
const CodeTooManyStudios = "too_many_studios"

func (s *Service) forgetter(ctx context.Context, files bool) (forgetRunner, error) {
	r, err := s.current()
	if err != nil {
		return nil, errOrNil(err)
	}
	fr, ok := r.(forgetRunner)
	if !ok {
		return nil, &BridgeError{Kind: KindInternal, Message: "This build cannot remove studios."}
	}
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	// Never let forget fall back to the JSON files in out_dir: the Library
	// shows the database, so that is what gets removed from.
	if _, err := configuredDB(cctx, r); err != nil {
		return nil, errOrNil(err)
	}
	if files {
		if err := needExportFolder(cctx, r); err != nil {
			return nil, err
		}
	}
	return fr, nil
}

func checkRemoveRequest(req RemoveRequest) error {
	switch {
	case req.All && len(req.URLs) > 0:
		return &BridgeError{Kind: KindInternal, Message: "Choose either some studios or the whole library."}
	case !req.All && len(req.URLs) == 0:
		return &BridgeError{Kind: KindCommand, Code: "nothing_selected", Message: "Choose at least one studio to remove."}
	}
	return nil
}

func forgetOptions(req RemoveRequest, apply bool) fssrunner.ForgetOptions {
	// The user typed DELETE in the app; that is the confirmation --yes stands for.
	return fssrunner.ForgetOptions{URLs: req.URLs, All: req.All, Files: req.Files, Apply: apply, Yes: apply && req.All}
}

// RemovePreview is the dry run: what `fss forget` would remove, changing nothing.
func (s *Service) RemovePreview(ctx context.Context, req RemoveRequest) (RemoveOutcome, error) {
	if err := checkRemoveRequest(req); err != nil {
		return RemoveOutcome{}, err
	}
	fr, err := s.forgetter(ctx, req.Files)
	if err != nil {
		return RemoveOutcome{}, err
	}
	pctx, cancel := context.WithTimeout(ctx, forgetPreviewTimeout)
	defer cancel()
	return forgetOutcome(fr.Forget(pctx, forgetOptions(req, false)))
}

// Remove runs `fss forget --apply`, which puts each studio in a trash folder
// before deleting it. Pass the URLs the preview listed, so exactly that set
// goes. All adds --yes: the app asked for DELETE itself.
func (s *Service) Remove(ctx context.Context, req RemoveRequest) (RemoveOutcome, error) {
	if err := checkRemoveRequest(req); err != nil {
		return RemoveOutcome{}, err
	}
	fr, err := s.forgetter(ctx, req.Files)
	if err != nil {
		return RemoveOutcome{}, err
	}
	var out RemoveOutcome
	err = s.whileForgetting(ctx, "remove", func(c context.Context) error {
		out, err = forgetOutcome(fr.Forget(c, forgetOptions(req, true)))
		return err
	})
	return out, err
}

// UndoRemove restores the studios of the named trash folder that are absent
// from the library now. It never picks a folder itself.
func (s *Service) UndoRemove(ctx context.Context, trashName string) (RemoveOutcome, error) {
	if trashName == "" || trashName != filepath.Base(trashName) {
		return RemoveOutcome{}, &BridgeError{Kind: KindInternal, Message: "There is nothing to undo."}
	}
	fr, err := s.forgetter(ctx, false)
	if err != nil {
		return RemoveOutcome{}, err
	}
	var out RemoveOutcome
	err = s.whileForgetting(ctx, "undo", func(c context.Context) error {
		out, err = forgetOutcome(fr.Restore(c, "", trashName, true))
		return err
	})
	return out, err
}

// LastRemoval asks fss for its trash folders and previews restoring them,
// newest first, until fss accepts one: a folder that came from another
// library is refused as other_store, and the app never compares store paths
// itself, because fss compares the files (symlinks, letter case). fss keeps a
// trash folder for 30 days; nothing about it is stored by the app.
func (s *Service) LastRemoval(ctx context.Context) (LastRemoval, error) {
	fr, err := s.forgetter(ctx, false)
	if err != nil {
		return LastRemoval{}, err
	}
	pctx, cancel := context.WithTimeout(ctx, forgetPreviewTimeout)
	defer cancel()
	res, err := fr.Restore(pctx, "", "", false)
	// A preview of the newest folder can fail (one from another library, say)
	// while the list itself is fine.
	if res.Restore == nil {
		return LastRemoval{}, errOrNil(err)
	}
	cands := slices.Clone(res.Restore.Available)
	cands = slices.DeleteFunc(cands, func(e fssrunner.TrashEntry) bool { return !e.Complete })
	slices.SortStableFunc(cands, func(a, b fssrunner.TrashEntry) int { return b.CreatedAt.Compare(a.CreatedAt) })
	for i := range cands {
		e := cands[i]
		pres := res
		perr := err
		if res.Restore.Chosen != e.Name || err != nil {
			pres, perr = fr.Restore(pctx, "", e.Name, false)
		}
		var ce *fssrunner.CommandError
		if errors.As(perr, &ce) && ce.Code == fssrunner.CodeRefused && ce.Reason == fssrunner.ReasonOtherStore {
			continue
		}
		out := LastRemoval{Backup: &e}
		if perr != nil || pres.Restore == nil {
			out.Error = MapError(perr)
			return out, nil
		}
		out.Studios = pres.Restore.Studios
		for _, st := range out.Studios {
			if st.Status == fssrunner.ForgetWouldRestore {
				out.Restorable++
			}
		}
		return out, nil
	}
	return LastRemoval{}, nil
}

// whileForgetting runs f with the forgetting flag set, refusing while
// anything else that writes is running. An app quit or the caller going away
// stops fss; a removal stopped part-way leaves each studio removed with its
// trash, or still in place.
func (s *Service) whileForgetting(ctx context.Context, what string, f func(context.Context) error) error {
	s.mu.Lock()
	switch {
	case s.run != nil:
		s.mu.Unlock()
		return busyError("An update is running. Try again when it has finished.")
	case s.updating:
		s.mu.Unlock()
		return busyError("fss is being updated. Try again when that has finished.")
	case s.importing:
		s.mu.Unlock()
		return busyError("Your studio files are being imported. Try again when that has finished.")
	case s.forgetting:
		s.mu.Unlock()
		return busyError("Studios are already being removed or brought back. Try again when that has finished.")
	}
	s.forgetting, s.forgetWhat = true, what
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.forgetting, s.forgetWhat = false, ""
		s.mu.Unlock()
	}()
	fctx, cancel := context.WithTimeout(s.ctx, forgetTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	return f(fctx)
}

func forgetOutcome(res fssrunner.ForgetResult, err error) (RemoveOutcome, error) {
	if errors.Is(err, fssrunner.ErrCommandLineTooLong) {
		return RemoveOutcome{}, &BridgeError{Kind: KindCommand, Code: CodeTooManyStudios,
			Message: "That is too many studios to remove at once. Select fewer, or clear the whole library in Settings."}
	}
	var ce *fssrunner.CommandError
	if err != nil && !errors.As(err, &ce) {
		return RemoveOutcome{}, errOrNil(err)
	}
	out := RemoveOutcome{Result: res, TrashName: res.TrashName()}
	if res.Studios == nil {
		out.Result.Studios = []fssrunner.ForgetStudio{}
	}
	if ce != nil {
		out.Code, out.Reason, out.Error = ce.Code, ce.Reason, MapError(ce)
	}
	return out, nil
}
