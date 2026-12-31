package handoffcli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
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

// sighting is what is known about a session of a task. Why and MaybeIt explain
// sessionUnknown: MaybeIt are the live sessions that could be the one looked for.
type sighting struct {
	presence presence
	Why      string      `json:"why"`
	MaybeIt  []maybeInfo `json:"could_be"`
	// silent is set when no server answered and one may be busy. That passes, so the
	// word of the user is not asked for then.
	silent bool
}

type maybeInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (s sighting) names() string {
	names := make([]string, len(s.MaybeIt))
	for i, m := range s.MaybeIt {
		names[i] = m.Name + " (" + m.ID + ")"
	}
	return strings.Join(names, ", ")
}

// reason is Why with the sessions, for a message.
func (s sighting) reason() string {
	if len(s.MaybeIt) == 0 {
		return s.Why
	}
	return s.Why + ": " + s.names()
}

// lookFor looks for a session of a task. It has ended only when the tmux server it was
// on runs no more, or answered and does not have the tmux session it was linked as, nor
// a view of it. The caller may be on another server, or there may be none.
func (s scene) lookFor(st *handoff.State, p handoff.Party) sighting {
	if _, ok := s.live(p); ok {
		return sighting{presence: sessionRunning}
	}
	unknown := func(why string, maybe []liveSession) sighting {
		u := sighting{presence: sessionUnknown, Why: why, MaybeIt: []maybeInfo{}}
		for _, l := range maybe {
			u.MaybeIt = append(u.MaybeIt, maybeInfo{ID: l.ID, Name: l.Name})
		}
		return u
	}
	at := st.Place(p.ID)
	switch {
	case s.server == "" && at.Server != "" && !serverRuns(at.Server, ""):
		return sighting{presence: sessionEnded}
	case s.server == "" && s.noSocket:
		return unknown("no tmux server runs here, and it is not known whether the one it was on has ended", nil)
	case s.server == "":
		u := unknown("no tmux server answered: try again, and start tmux if it is not running", nil)
		u.silent = true
		return u
	case at.Server == "":
		return unknown("no readable record says which tmux server it was on", nil)
	case at.Server != s.server && serverRuns(at.Server, s.server):
		return unknown("it was on another tmux server, and a process with the ID of that one is running", nil)
	case at.Server != s.server:
		return sighting{presence: sessionEnded}
	case at.Session == "":
		return unknown("its link does not say which tmux session it was", nil)
	}
	if l, ok := s.linked(p); ok {
		return unknown("its tmux session is there but does not carry its instance ID", []liveSession{l})
	}
	if views := s.views(st); len(views) > 0 {
		return unknown("its panes may live on in a session group", views)
	}
	return sighting{presence: sessionEnded}
}

func (s scene) presence(st *handoff.State, p handoff.Party) presence {
	return s.lookFor(st, p).presence
}

// views returns the sessions of groups in which no session was linked. Such a group
// may have been made from a linked session that ended, and keeps its panes then.
func (s scene) views(st *handoff.State) []liveSession {
	linked := map[string]bool{}
	for _, l := range st.Links() {
		for _, p := range []handoff.Party{l.Designer, l.Implementer} {
			if one, ok := s.linked(p); ok {
				linked[one.group] = true
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(s.sessions), func(l liveSession) bool { return l.group == "" || linked[l.group] })
}

// serverRuns reports whether the tmux server on may still run, when now is another one
// that is running, or "" for none. Two servers cannot have one pid at the same time. A server can
// have any name, so whatever has its pid may be it.
func serverRuns(on, now string) bool {
	pid, _, _ := strings.Cut(on, "-")
	if p, _, _ := strings.Cut(now, "-"); p == pid && now != "" {
		return false
	}
	n, err := strconv.Atoi(pid)
	return err != nil || n <= 0 || !errors.Is(syscall.Kill(n, 0), syscall.ESRCH) // signal 0 only asks
}

// taskSessions looks for the sessions of a task that is not over. This is only
// shown, so a failure of tmux makes it unknown and is no error.
func taskSessions(ctx context.Context, st *handoff.State, t handoff.Task) map[handoff.Role]sighting {
	if t.State.Final() {
		return nil
	}
	now, err := look(ctx)
	if err != nil {
		now = scene{}
	}
	return map[handoff.Role]sighting{
		handoff.RoleDesigner:    now.lookFor(st, t.Designer),
		handoff.RoleImplementer: now.lookFor(st, t.Assignee),
	}
}

// sessionData adds sightings to the data of an answer.
func sessionData(data map[string]any, sessions map[handoff.Role]sighting) {
	there, unknown := map[handoff.Role]presence{}, map[handoff.Role]sighting{}
	for role, s := range sessions {
		if there[role] = s.presence; s.presence == sessionUnknown {
			unknown[role] = s
		}
	}
	data["sessions"], data["unknown_sessions"] = there, unknown
}

const implementerEnded = "--implementer-ended"

// checkStated refuses the word of the user that the implementer has ended when tmux
// can tell: it is only for what nobody else knows.
func (s scene) checkStated(st *handoff.State, t handoff.Task) error {
	seen := s.lookFor(st, t.Assignee)
	if seen.silent {
		return errNoAnswer // with an answer it may be known
	}
	switch seen.presence {
	case sessionRunning:
		return Refused("session %s is still there: %s cannot be used for task %s", t.Assignee.Name, implementerEnded, t.ID)
	case sessionEnded:
		return Refused("it is known that session %s has ended: %s is not needed for task %s", t.Assignee.Name, implementerEnded, t.ID)
	}
	return nil
}

// writeRecovery shows what keeps a task from going on, and what can be done.
func writeRecovery(w io.Writer, t handoff.Task, sessions map[handoff.Role]sighting) {
	const cmd = "claude-dashboard handoff task "
	implementer := sessions[handoff.RoleImplementer]
	switch implementer.presence {
	case sessionEnded:
		fmt.Fprintf(w, "Its implementer, session %s, has ended", cell(t.Assignee.Name))
		switch t.State {
		case handoff.StateSent:
			fmt.Fprintln(w, ".")
		case handoff.StateInterrupted, handoff.StateSubmitted:
			fmt.Fprintf(w, ". The user can give the task to another one: %sassign %s implementer <link>\n", cmd, t.ID)
		case handoff.StateCancelRequested:
			fmt.Fprintf(w, " and cannot confirm the cancel. The user can: %scancel %s --without-implementer\n", cmd, t.ID)
		default:
			fmt.Fprintf(w, ": the work is interrupted. What it reported is kept. Record that with: %sinterrupt %s\n", cmd, t.ID)
		}
	case sessionUnknown:
		fmt.Fprintf(w, "It is not known whether its implementer, session %s, is still there: %s.\n", cell(t.Assignee.Name), cell(implementer.reason()))
		const last = "If you know that it has ended, the user can say so: "
		switch {
		case implementer.silent:
		case t.State == handoff.StateCancelRequested:
			fmt.Fprintf(w, "%s%scancel %s %s\n", last, cmd, t.ID, implementerEnded)
		case t.State == handoff.StateSubmitted:
			fmt.Fprintf(w, "%s%sassign %s implementer <link> %s\n", last, cmd, t.ID, implementerEnded)
		}
	}
	if sessions[handoff.RoleDesigner].presence == sessionEnded {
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
		if err = lostID(st, who.caller); err != nil {
			return
		}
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
