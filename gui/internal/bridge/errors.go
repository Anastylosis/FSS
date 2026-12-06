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

// BridgeError is the only error shape that crosses to the frontend.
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
		return &BridgeError{Kind: KindNotFound, Code: "not_found", Message: nf.Error(), Detail: strings.Join(nf.Tried, "\n")}
	case errors.Is(err, fssrunner.ErrBusy):
		return &BridgeError{Kind: KindBusy, Code: "busy", Message: "A scrape is already running."}
	case errors.Is(err, context.DeadlineExceeded):
		return &BridgeError{Kind: KindTimeout, Code: "timeout", Message: err.Error()}
	case errors.Is(err, context.Canceled):
		return &BridgeError{Kind: KindCanceled, Code: "canceled", Message: err.Error()}
	case errors.As(err, &pe):
		msg := "fss did not return a usable answer"
		if pe.Err != nil {
			msg += ": " + pe.Err.Error()
		}
		return &BridgeError{Kind: KindProcess, Message: msg, Detail: pe.Stderr}
	}
	return &BridgeError{Kind: KindInternal, Message: err.Error()}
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
