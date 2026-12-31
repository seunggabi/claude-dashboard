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
}

// admitsImplementer says whether a new implementer can take the task as it is.
func (a Assignment) admitsImplementer(t Task) error {
	if a.Role != RoleImplementer || t.Damaged || t.State.Final() || t.State == StateInterrupted ||
		t.State == StateSubmitted && slices.Contains(a.Gone, t.Assignee.ID) {
		return nil // the rest is for Task.admit
	}
	if t.State == StateSubmitted {
		return fmt.Errorf("%w: task %s is submitted: it can go to another implementer only when session %s has ended", ErrConflict, t.ID, t.Assignee.Name)
	}
	return fmt.Errorf("%w: task %s is %s: only an interrupted task can go to another implementer", ErrConflict, t.ID, t.State)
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
	check := func(st *State) error {
		l, err := st.Link(a.Link)
		if err != nil {
			return err
		}
		// A paused link will deliver again, and the user decides here.
		if state := l.State(a.Server); state != LinkActive && state != LinkPaused {
			return fmt.Errorf("%w: task %s cannot go to link %s: %s", ErrRefused, a.Task, l.ID, l.Reason(a.Server))
		}
		t, _ = st.Task(a.Task)
		if err := a.admitsImplementer(t); err != nil {
			return err
		}
		now, end, other, otherEnd := t.Assignee, l.Implementer, t.Designer, l.Designer
		if a.Role == RoleDesigner {
			now, end, other, otherEnd = other, otherEnd, now, end
		}
		if end.ID != to.ID {
			return fmt.Errorf("%w: link %s was changed meanwhile: try again", ErrConflict, l.ID)
		}
		if other.ID != otherEnd.ID && !slices.Contains(a.Gone, other.ID) {
			return fmt.Errorf("%w: link %s does not join the %s of task %s, session %s", ErrRefused, l.ID, other.Role, t.ID, other.Name)
		}
		// Given again to its interrupted implementer, the task waits for it again.
		if now.ID == to.ID && t.Link == l.ID && (a.Role == RoleDesigner || t.handedOver()) {
			return errNoChange
		}
		return nil
	}
	t, _ = st.Task(a.Task)
	if err := a.admitsImplementer(t); err != nil {
		return Task{}, false, err
	}
	_, err = s.Append(Draft{Kind: KindAssign, Link: a.Link, Task: a.Task, ReplyTo: a.Task, From: Party{Role: RoleUser}, To: to}, check)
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
