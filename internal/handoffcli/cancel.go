package handoffcli

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

const withoutImplementer = "--without-implementer"

func runTaskCancel(in invocation) (result, error) {
	args, set, err := options(in.args, withoutImplementer)
	if err != nil {
		return result{}, err
	}
	id, err := oneTask(append([]string{"--"}, args...))
	if err != nil {
		return result{}, err
	}
	by, now, st, t, err := taskActor(in, id)
	if err != nil {
		return result{}, err
	}
	if by.Role == handoff.RoleImplementer {
		return result{}, Refused("only its designer and the user can cancel task %s: the implementer confirms a request with \"handoff task stop\"", id)
	}
	switch {
	case set[withoutImplementer]:
		if by.Role != handoff.RoleUser {
			return result{}, userOnly("cancel a task without its implementer")
		}
		if t.State != handoff.StateCancelRequested && t.State != handoff.StateCancelled {
			return result{}, Conflict("task %s is %s: %s is for a cancel that was requested and that nobody can confirm", id, t.State, withoutImplementer)
		}
		switch now.presence(st, t.Assignee) {
		case sessionRunning:
			return result{}, Refused("session %s is still there: it has to stop and confirm the cancel of task %s", t.Assignee.Name, id)
		case sessionUnknown:
			return result{}, Refused("cannot tell whether session %s has ended: task %s stays as it is", t.Assignee.Name, id)
		}
		t, err = in.store.CloseCancel(id)
	case t.State == handoff.StateSent:
		t, err = in.store.CancelSent(id, now.server, by)
	default:
		t, err = in.store.CancelStarted(id, now.server, by)
	}
	if err != nil {
		return result{}, err
	}
	return cancelled(in, t, now)
}

// cancelled shows a task after a cancel or a request for one.
func cancelled(in invocation, t handoff.Task, now scene) (result, error) {
	var sessions map[handoff.Role]presence
	res, err := answered(in, t, func(w io.Writer, st *handoff.State) {
		fmt.Fprintf(w, "Task %s is %s.\n", t.ID, t.State)
		writeRecovery(w, t, sessions)
		writeCancellation(w, st, t.ID)
	})
	if err != nil {
		return result{}, err
	}
	st, err := in.store.State()
	if err != nil {
		return result{}, err
	}
	data := res.data.(map[string]any)
	if t.State == handoff.StateCancelRequested {
		sessions = map[handoff.Role]presence{handoff.RoleImplementer: now.presence(st, t.Assignee)}
		data["sessions"] = sessions
	}
	if c, ok := st.Cancellation(t.ID); ok {
		data["cancellation"] = c
	}
	return res, nil
}

// runTaskStop confirms a cancel request. It works when the designer has ended: the
// user reads the result then.
func runTaskStop(in invocation) (result, error) {
	id, err := oneTask(in.args)
	if err != nil {
		return result{}, err
	}
	by, now, _, _, err := taskActor(in, id)
	if err != nil {
		return result{}, err
	}
	if by.Role != handoff.RoleImplementer {
		return result{}, Refused("only the implementer session of task %s can confirm that it stopped", id)
	}
	body, err := readBody(in)
	if err != nil {
		return result{}, err
	}
	dir, err := os.Getwd()
	if err != nil {
		return result{}, err
	}
	t, err := in.store.ConfirmCancel(in.ctx, id, now.server, by, dir, body)
	if err != nil {
		return result{}, err
	}
	return cancelled(in, t, now)
}

func writeStop(w io.Writer, s handoff.Stop) {
	fmt.Fprintf(w, "Stopped in %s", cell(s.Checkout))
	if s.Git != nil {
		fmt.Fprintf(w, ", on %s", cell(gitBase(*s.Git)))
	}
	fmt.Fprintln(w)
	if s.Unlisted {
		fmt.Fprintln(w, "The changed files could not be listed.")
	}
	if s.Changes != nil {
		writeChanges(w, "Files that differ from that commit", *s.Changes)
	}
}

// writeCancellation shows how a task was cancelled, if it was.
func writeCancellation(w io.Writer, st *handoff.State, task string) {
	if c, ok := st.Cancellation(task); ok {
		fmt.Fprintf(w, "Cancelled by the %s at %s.\n", c.By, c.Time.Local().Format(time.DateTime))
		switch {
		case c.Left != nil:
			writeQuoted(w, "What is left", *c.Left)
			if c.Stop != nil {
				writeStop(w, *c.Stop)
			}
		case c.Started:
			fmt.Fprintln(w, "What is left of the work is not known: the implementer did not report it.")
		}
	}
}
