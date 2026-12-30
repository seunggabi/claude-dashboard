package handoffcli

import (
	"context"
	"errors"
	"fmt"
)

// Exit codes, as fixed in docs/handoff.md.
const (
	exitOK          = 0
	exitFailure     = 1
	exitInvalid     = 2
	exitTimeout     = 3
	exitRefused     = 4
	exitNotFound    = 5
	exitConflict    = 6
	exitStorage     = 7
	exitInterrupted = 130
)

// Error is a failure with its own exit code. Code is the stable name that
// JSON output carries. The message must never hold body text.
type Error struct {
	Exit    int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func newError(exit int, code, format string, args []any) *Error {
	return &Error{Exit: exit, Code: code, Message: fmt.Sprintf(format, args...)}
}

// Invalid reports input that can never succeed as written.
func Invalid(format string, args ...any) *Error {
	return newError(exitInvalid, "invalid_input", format, args)
}

// TimedOut reports a wait that ran out of time.
func TimedOut(format string, args ...any) *Error {
	return newError(exitTimeout, "timeout", format, args)
}

// Refused reports an action that is not allowed: role, approval, a project
// that is not enabled or a link that is not active.
func Refused(format string, args ...any) *Error {
	return newError(exitRefused, "refused", format, args)
}

// NotFound reports a session, link, task or record that does not exist.
func NotFound(format string, args ...any) *Error {
	return newError(exitNotFound, "not_found", format, args)
}

// Conflict reports a state or request key conflict.
func Conflict(format string, args ...any) *Error {
	return newError(exitConflict, "conflict", format, args)
}

// Storage reports that stored data could not be read or written.
func Storage(format string, args ...any) *Error {
	return newError(exitStorage, "storage", format, args)
}

// asError gives every error its exit code. A wrapped *Error keeps its own.
func asError(err error) *Error {
	var e *Error
	switch {
	case errors.As(err, &e):
		return &Error{Exit: e.Exit, Code: e.Code, Message: err.Error()}
	case errors.Is(err, context.Canceled):
		return &Error{Exit: exitInterrupted, Code: "interrupted", Message: "interrupted"}
	}
	return &Error{Exit: exitFailure, Code: "error", Message: err.Error()}
}
