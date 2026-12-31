package handoffcli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
	"github.com/seunggabi/claude-dashboard/internal/tmux"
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
	case errors.Is(err, tmux.ErrNoServer), errors.Is(err, tmux.ErrHangs):
		err = errNoAnswer
	case errors.As(err, &e):
		return &Error{Exit: e.Exit, Code: e.Code, Message: err.Error()}
	case errors.Is(err, context.Canceled):
		return &Error{Exit: exitInterrupted, Code: "interrupted", Message: "interrupted"}
	}
	for _, m := range []struct {
		to   func(string, ...any) *Error
		from []error
	}{
		{Refused, []error{handoff.ErrNotEnabled, handoff.ErrRefused}},
		{NotFound, []error{handoff.ErrNotFound}},
		{Conflict, []error{handoff.ErrConflict}},
		{Storage, []error{handoff.ErrDamaged, handoff.ErrUnsafePath, handoff.ErrUnsupported, handoff.ErrBusy}},
		{Invalid, []error{handoff.ErrInvalid}},
	} {
		for _, target := range m.from {
			if errors.Is(err, target) {
				return m.to("%v", err)
			}
		}
	}
	// What the system says about a file, such as a full disk, comes from the
	// store: the other work of a command is running tmux and ps.
	var file *fs.PathError
	var link *os.LinkError
	if errors.As(err, &file) && file.Op != "fork/exec" || errors.As(err, &link) {
		return Storage("%v", err)
	}
	return &Error{Exit: exitFailure, Code: "error", Message: err.Error()}
}
