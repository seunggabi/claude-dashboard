package handoffcli

import (
	"context"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
	"github.com/seunggabi/claude-dashboard/internal/monitor"
)

// presence says whether a session is there.
type presence string

const (
	sessionRunning presence = "running"
	sessionEnded   presence = "ended"
	// sessionUnknown is never taken for ended: nothing that needs a session to be
	// gone is done then.
	sessionUnknown presence = "unknown"
)

// presence looks for a session of a task. It has ended only when a tmux server
// answered and has no session with its ID, and that is the server it was on, or
// that one runs no more. The caller may be on another server than the session.
func (s scene) presence(st *handoff.State, p handoff.Party) presence {
	if _, ok := s.live(p); ok {
		return sessionRunning
	}
	// The ID of a session with a bad one is not known, so it may be this one.
	if s.server == "" || p.ID == "" || slices.ContainsFunc(s.sessions, func(l liveSession) bool { return l.badID }) {
		return sessionUnknown
	}
	on := st.SessionServer(p.ID)
	if on == s.server || on != "" && !serverRuns(on, s.server) {
		return sessionEnded
	}
	return sessionUnknown
}

// serverRuns reports whether the tmux server on may still run, when now is running
// and is another one. Two servers cannot have one pid at the same time.
func serverRuns(on, now string) bool {
	pid, _, _ := strings.Cut(on, "-")
	if p, _, _ := strings.Cut(now, "-"); p == pid {
		return false
	}
	table, err := monitor.ReadProcessTable()
	if err != nil || len(table) == 0 {
		return true
	}
	// On Linux a server calls itself "tmux: server".
	f := strings.Fields(table[pid].Args)
	return len(f) > 0 && strings.TrimSuffix(path.Base(f[0]), ":") == "tmux"
}

// taskSessions says for a task that is not over whether its sessions are there.
// This is only shown, so a failure of tmux makes it unknown and is no error.
func taskSessions(ctx context.Context, st *handoff.State, t handoff.Task) map[handoff.Role]presence {
	if t.State.Final() {
		return nil
	}
	now, err := look(ctx)
	if err != nil {
		now = scene{}
	}
	return map[handoff.Role]presence{
		handoff.RoleDesigner:    now.presence(st, t.Designer),
		handoff.RoleImplementer: now.presence(st, t.Assignee),
	}
}

// writeRecovery shows what keeps a task from going on, and what can be done.
func writeRecovery(w io.Writer, t handoff.Task, sessions map[handoff.Role]presence) {
	const cmd = "claude-dashboard handoff task "
	switch sessions[handoff.RoleImplementer] {
	case sessionEnded:
		fmt.Fprintf(w, "Its implementer, session %s, has ended", cell(t.Assignee.Name))
		switch t.State {
		case handoff.StateSent, handoff.StateSubmitted:
			fmt.Fprintln(w, ".")
		case handoff.StateInterrupted:
			fmt.Fprintf(w, ". The user can give the task to another one: %sassign %s implementer <link>\n", cmd, t.ID)
		case handoff.StateCancelRequested:
			fmt.Fprintf(w, " and cannot confirm the cancel. The user can: %scancel %s --without-implementer\n", cmd, t.ID)
		default:
			fmt.Fprintf(w, ": the work is interrupted. What it reported is kept. Record that with: %sinterrupt %s\n", cmd, t.ID)
		}
	case sessionUnknown:
		fmt.Fprintf(w, "It is not known whether its implementer, session %s, is still there.\n", cell(t.Assignee.Name))
	}
	if sessions[handoff.RoleDesigner] == sessionEnded {
		fmt.Fprintf(w, "Its designer, session %s, has ended. The user can name the new one: %sassign %s designer <link>\n", cell(t.Designer.Name), cmd, t.ID)
	}
	if t.State == handoff.StateCancelRequested {
		fmt.Fprintf(w, "A cancel was requested. The implementer stops, leaves all files as they are, and says what is left with: %sstop %s\n", cmd, t.ID)
	}
}

// taskActor finds out who acts on a task: the user, or one of its two sessions.
func taskActor(in invocation, id string) (by handoff.Party, now scene, st *handoff.State, t handoff.Task, err error) {
	who, err := currentActor(in.ctx)
	if err != nil {
		return
	}
	if now, err = look(in.ctx); err != nil {
		return
	}
	if st, err = in.store.State(); err != nil {
		return
	}
	if _, err = st.TaskVersion(id); err != nil {
		return
	}
	t, _ = st.Task(id)
	by = handoff.Party{ID: who.caller.Instance, Name: who.caller.Name}
	switch {
	case who.user:
		by.Role = handoff.RoleUser
	case by.ID != "" && by.ID == t.Designer.ID:
		by.Role = handoff.RoleDesigner
	case by.ID != "" && by.ID == t.Assignee.ID:
		by.Role = handoff.RoleImplementer
	default:
		err = Refused("session %s is not part of task %s: only its designer, its implementer and the user can do this", by.Name, id)
	}
	return
}

func runTaskInterrupt(in invocation) (result, error) {
	id, err := oneTask(in.args)
	if err != nil {
		return result{}, err
	}
	by, now, _, _, err := taskActor(in, id)
	if err != nil {
		return result{}, err
	}
	t, err := in.store.InterruptTask(id, now.server, by)
	if err != nil {
		return result{}, err
	}
	return answered(in, t, func(w io.Writer, _ *handoff.State) {
		fmt.Fprintf(w, "Task %s is %s. Session %s can accept it again, or the user gives it to another one.\n", id, t.State, cell(now.name(t.Assignee)))
	})
}
