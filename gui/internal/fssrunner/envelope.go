// Package fssrunner runs the fss CLI as a subprocess and decodes its
// --format json output (docs/json-output.md). It has no GUI dependency.
package fssrunner

import (
	"errors"
	"fmt"
)

// Error codes from docs/json-output.md.
const (
	CodeInvalidArgs      = "invalid_args"
	CodeConfig           = "config"
	CodeUnsupportedURL   = "unsupported_url"
	CodeTransport        = "transport"
	CodeParse            = "parse"
	CodeRefused          = "refused"
	CodeInterrupted      = "interrupted"
	CodeStashUnreachable = "stash_unreachable"
	CodeError            = "error"
)

type Envelope[T any] struct {
	FormatVersion int        `json:"formatVersion"`
	Command       string     `json:"command"`
	Type          string     `json:"type,omitempty"`
	OK            bool       `json:"ok"`
	Result        T          `json:"result"`
	Error         *ErrorInfo `json:"error"`
}

type ErrorInfo struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	Reason     string `json:"reason,omitempty"`
	HTTPStatus int    `json:"httpStatus,omitempty"`
}

type Outcome string

// Outcomes, from the exit codes in docs/json-output.md plus a kill by the runner.
const (
	OutcomeSuccess     Outcome = "success"
	OutcomeFailure     Outcome = "failure"
	OutcomeRefused     Outcome = "refused"
	OutcomeInterrupted Outcome = "interrupted"
	OutcomeKilled      Outcome = "killed"
	OutcomeUnknown     Outcome = "unknown"
)

func OutcomeOf(exitCode int) Outcome {
	switch exitCode {
	case 0:
		return OutcomeSuccess
	case 1:
		return OutcomeFailure
	case 2:
		return OutcomeRefused
	case 3:
		return OutcomeInterrupted
	}
	return OutcomeUnknown
}

var ErrBusy = errors.New("fssrunner: a scrape is already running")

// CommandError is an envelope with ok=false: fss ran and reported a failure.
type CommandError struct {
	Command    string
	Code       string
	Message    string
	Reason     string
	HTTPStatus int
	ExitCode   int
	Stderr     string
}

func (e *CommandError) Error() string {
	return fmt.Sprintf("fss %s: %s (%s)", e.Command, e.Message, e.Code)
}

// ProcessError means fss did not produce a usable envelope: it could not be
// started, crashed, or printed something that is not JSON.
type ProcessError struct {
	Args     []string
	ExitCode int
	Stderr   string
	Err      error
}

func (e *ProcessError) Error() string {
	msg := fmt.Sprintf("fss %v: exit code %d", e.Args, e.ExitCode)
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *ProcessError) Unwrap() error { return e.Err }

func commandError(command string, info *ErrorInfo, exitCode int, stderr string) *CommandError {
	ce := &CommandError{Command: command, ExitCode: exitCode, Stderr: stderr, Code: CodeError}
	if info != nil {
		ce.Code, ce.Message, ce.Reason, ce.HTTPStatus = info.Code, info.Message, info.Reason, info.HTTPStatus
	}
	return ce
}
