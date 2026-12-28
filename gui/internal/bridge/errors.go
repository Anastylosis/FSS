package bridge

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

// Error kinds the frontend can switch on.
const (
	KindCommand  = "command"   // fss ran and reported a failure; Code is its error code
	KindProcess  = "process"   // fss could not be started or printed nothing usable
	KindNotFound = "not_found" // no fss at the configured or default places
	KindBusy     = "busy"      // a scrape is already running
	KindTimeout  = "timeout"
	KindCanceled = "canceled"
	KindSettings = "settings"
	KindInternal = "internal"
)

// Codes the bridge sets itself; fss's own come from docs/json-output.md.
const (
	CodeNotSetUp       = "not_set_up"       // no database configured: no library to read
	CodeTooManyTargets = "too_many_targets" // fssrunner.ErrCommandLineTooLong
)

// BridgeError is the only error shape that crosses to the frontend. Message is
// for people only when the bridge wrote it; fss's own text (KindCommand with an
// fss code) and Go errors stay out of sight, in Message or Detail.
type BridgeError struct {
	Kind    string `json:"kind"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Detail  string `json:"detail"`
}

func (e *BridgeError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("%s: %s (%s)", e.Kind, e.Message, e.Code)
	}
	return e.Kind + ": " + e.Message
}

// MapError converts anything the runner returns; nil stays nil.
func MapError(err error) *BridgeError {
	if err == nil {
		return nil
	}
	var be *BridgeError
	if errors.As(err, &be) {
		return be
	}
	var ce *fssrunner.CommandError
	var pe *fssrunner.ProcessError
	var nf *fssrunner.NotFoundError
	switch {
	case errors.As(err, &ce):
		return &BridgeError{Kind: KindCommand, Code: ce.Code, Message: ce.Message, Detail: joinDetail(ce.Reason, ce.Stderr)}
	case errors.As(err, &nf):
		return &BridgeError{Kind: KindNotFound, Code: "not_found", Message: "The fss program could not be found.", Detail: joinDetail(nf.Error(), strings.Join(nf.Tried, "\n"))}
	case errors.Is(err, fssrunner.ErrBusy):
		return &BridgeError{Kind: KindBusy, Code: "busy", Message: "A scrape is already running."}
	case errors.Is(err, fssrunner.ErrCommandLineTooLong):
		return &BridgeError{Kind: KindCommand, Code: CodeTooManyTargets, Message: "That is too many studios for one update with this version of fss. Update fss in Settings, or update fewer studios at a time."}
	case errors.Is(err, context.DeadlineExceeded):
		return &BridgeError{Kind: KindTimeout, Code: "timeout", Message: "fss took too long to answer.", Detail: err.Error()}
	case errors.Is(err, context.Canceled):
		return &BridgeError{Kind: KindCanceled, Code: "canceled", Message: "The request was cancelled.", Detail: err.Error()}
	case errors.As(err, &pe):
		return &BridgeError{Kind: KindProcess, Message: "fss did not give a usable answer.", Detail: joinDetail(pe.Error(), pe.Stderr)}
	}
	return &BridgeError{Kind: KindInternal, Message: "Something went wrong inside the app.", Detail: err.Error()}
}

func joinDetail(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "\n")
}

// errOrNil keeps a typed nil *BridgeError out of an error interface.
func errOrNil(err error) error {
	if be := MapError(err); be != nil {
		return be
	}
	return nil
}
