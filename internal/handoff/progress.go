package handoff

import "fmt"

// KindTaskAccept starts the work on a task. Only one record of it can follow the
// record that sent the task, so whoever wrote it is the only one to start.
const KindTaskAccept = "task.accept"

// Waiting returns the tasks that wait for this implementer session to accept or
// reject them, oldest first: those sent to it, and interrupted ones that the user
// assigned to it since. A damaged task and one without an open link
// cannot be accepted and are left out.
func (s *State) Waiting(instance string) []Task {
	open := map[string]bool{}
	for _, l := range s.Links() {
		open[l.ID] = !l.Closed
	}
	var out []Task
	for _, t := range s.Tasks() {
		if instance == "" || t.Assignee.ID != instance || t.Damaged || !open[t.Link] {
			continue
		}
		if t.State == StateSent || t.State == StateInterrupted && t.handedOver() {
			out = append(out, t)
		}
	}
	return out
}

// handedOver reports whether the implementer was assigned after the last change
// of the state.
func (t Task) handedOver() bool {
	for i := len(t.Events) - 1; i >= 0; i-- {
		switch e := t.Events[i]; {
		case e.Kind == KindAssign && e.To.Role == RoleImplementer:
			return true
		case e.Before != e.After:
			return false
		}
	}
	return false
}

// AcceptTask starts the work on a task that waits for the implementer by. When
// several processes try, also of the same session, one succeeds and the others
// get ErrConflict: an accepted task is not returned as a success, since the
// caller would then start the work a second time.
func (s *Store) AcceptTask(task, server string, by Party) (Task, error) {
	return s.answerTask(Draft{Kind: KindTaskAccept, Task: task, State: StateAccepted, From: by}, server, func(st *State, t Task) error {
		if t.State != StateSent && t.State != StateInterrupted {
			return fmt.Errorf("%w: task %s is %s: only a task that was sent or interrupted can be accepted", ErrConflict, task, t.State)
		}
		version, err := st.TaskVersion(task)
		if err == nil {
			_, err = st.ApprovedDesign(version)
		}
		return err
	})
}

// answerTask adds what the implementer d.From sends to the designer of d.Task.
// check sees the task under the lock, after the rules for tasks and links.
func (s *Store) answerTask(d Draft, server string, check func(*State, Task) error) (Task, error) {
	st, err := s.State()
	if err != nil {
		return Task{}, err
	}
	if _, err := st.TaskVersion(d.Task); err != nil {
		return Task{}, err
	}
	t, _ := st.Task(d.Task)
	if d.From.Role != RoleImplementer || d.From.ID != t.Assignee.ID {
		return Task{}, fmt.Errorf("%w: only its implementer can answer task %s", ErrRefused, d.Task)
	}
	d.Link, d.To, d.ReplyTo = t.Link, t.Designer, t.ID
	if _, err = s.Append(d, func(st *State) error {
		t, _ := st.Task(d.Task)
		if check != nil {
			if err := check(st, t); err != nil {
				return err
			}
		}
		return CheckLink(d.Link, server, d.From, d.To)(st)
	}); err != nil {
		return Task{}, err
	}
	if st, err = s.State(); err != nil {
		return Task{}, err
	}
	t, _ = st.Task(d.Task)
	return t, nil
}
