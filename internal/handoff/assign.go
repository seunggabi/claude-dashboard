package handoff

import (
	"errors"
	"fmt"
	"slices"
)

// Assignment is the wish of the user to give a task to the session that has this
// role on a link.
type Assignment struct {
	Task   string
	Role   Role
	Link   string
	Server string // the running tmux server, as for CheckLink
	// Gone are the instance IDs of the sessions of the task that have ended. A link
	// may join another session than one of these, which is assigned next, and a
	// submitted task may get a new implementer in its place.
	Gone []string
	// Stated is set when the implementer is among them only because the user says so.
	Stated bool
}

// has reports whether the task is with this session, over this link.
func (t Task) has(p Party, link string) bool {
	return t.Link == link && (t.Designer.ID == p.ID || t.Assignee.ID == p.ID)
}

// admitsImplementer says whether a new implementer can take the task as it is.
func (a Assignment) admitsImplementer(t Task, to Party) error {
	if a.Role != RoleImplementer || t.Damaged || t.State.Final() || t.State == StateInterrupted ||
		t.State == StateSubmitted && (slices.Contains(a.Gone, t.Assignee.ID) || t.has(to, a.Link)) {
		return nil // the rest is for Task.admit
	}
	if t.State == StateSubmitted {
		return fmt.Errorf("%w: task %s is submitted: it can go to another implementer only when session %s has ended", ErrConflict, t.ID, t.Assignee.Name)
	}
	return fmt.Errorf("%w: task %s is %s: only an interrupted task can go to another implementer", ErrConflict, t.ID, t.State)
}

// check decides under the lock whether session to can take the task.
func (a Assignment) check(st *State, t Task, to Party) error {
	l, err := st.Link(a.Link)
	if err != nil {
		return err
	}
	// A paused link will deliver again, and the user decides here.
	if state := l.State(a.Server); state != LinkActive && state != LinkPaused {
		return fmt.Errorf("%w: task %s cannot go to link %s: %s", ErrRefused, a.Task, l.ID, l.Reason(a.Server))
	}
	if err := a.admitsImplementer(t, to); err != nil {
		return err
	}
	end, other, otherEnd := l.Implementer, t.Designer, l.Designer
	if a.Role == RoleDesigner {
		end, other, otherEnd = otherEnd, t.Assignee, end
	}
	if end.ID != to.ID {
		return fmt.Errorf("%w: link %s was changed meanwhile: try again", ErrConflict, l.ID)
	}
	if other.ID != otherEnd.ID && !slices.Contains(a.Gone, other.ID) {
		return fmt.Errorf("%w: link %s does not join the %s of task %s, session %s", ErrRefused, l.ID, other.Role, t.ID, other.Name)
	}
	// Given again to its interrupted implementer, the task waits for it again.
	if t.has(to, l.ID) && (t.State != StateInterrupted || a.Role == RoleDesigner || t.handedOver()) {
		return errNoChange
	}
	return nil
}

// AssignTask puts a session in the place of the designer or the implementer, and
// moves the task to the link. From then on every record of the replaced session is
// refused, which is decided under the lock like the assignment itself. State,
// questions and reports stay. made is false when nothing had to change.
func (s *Store) AssignTask(a Assignment) (t Task, made bool, err error) {
	st, err := s.State()
	if err != nil {
		return Task{}, false, err
	}
	if _, err := st.TaskVersion(a.Task); err != nil {
		return Task{}, false, err
	}
	l, err := st.Link(a.Link)
	if err != nil {
		return Task{}, false, err
	}
	to := l.Implementer
	if a.Role == RoleDesigner {
		to = l.Designer
	}
	data, err := statement{ImplementerEnded: a.Stated}.data()
	if err != nil {
		return Task{}, false, err
	}
	check := func(st *State) error {
		t, _ = st.Task(a.Task)
		return a.check(st, t, to)
	}
	t, _ = st.Task(a.Task)
	if err := a.admitsImplementer(t, to); err != nil {
		return Task{}, false, err
	}
	_, err = s.Append(Draft{Kind: KindAssign, Link: a.Link, Task: a.Task, ReplyTo: a.Task, From: Party{Role: RoleUser}, To: to, Data: data}, check)
	if errors.Is(err, errNoChange) {
		return t, false, nil
	}
	if err != nil {
		return Task{}, false, err
	}
	if st, err = s.State(); err != nil {
		return Task{}, false, err
	}
	t, _ = st.Task(a.Task)
	return t, true, nil
}
