package handoff

import (
	"context"
	"fmt"
	"strings"
)

const (
	// KindTaskAccept starts the work on a task. Only one record of it can follow
	// the record that sent the task, so whoever wrote it is the only one to start.
	KindTaskAccept = "task.accept"
	// KindTaskReject declines a task. The body is the reason.
	KindTaskReject = "task.reject"
)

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

// AcceptInput is a request to start the work on a task.
type AcceptInput struct {
	Task   string
	Server string // the running tmux server, as for CheckLink
	By     Party
	Dir    string // a directory in the checkout that the work is done in
	// Head confirms a start on this commit although the design was written on
	// another one. It has to be the commit that the checkout is on.
	Head string
}

// AcceptTask starts the work on a task that waits for the implementer. When
// several processes try, also of the same session, one succeeds and the others
// get ErrConflict: an accepted task is not returned as a success, since the
// caller would then start the work a second time.
//
// Git is asked before the lock is taken, and only for a task that can be accepted.
func (s *Store) AcceptTask(ctx context.Context, in AcceptInput) (Task, error) {
	var v DesignVersion
	check := func(st *State, t Task) error {
		if t.State != StateSent && t.State != StateInterrupted {
			return fmt.Errorf("%w: task %s is %s: only a task that was sent or interrupted can be accepted", ErrConflict, in.Task, t.State)
		}
		// The task of a renamed record is not known. It may have been a start.
		for _, d := range st.Damaged {
			if d.ID == "" && leadingSeq(d.File) > t.Events[len(t.Events)-1].Seq {
				return fmt.Errorf("%w: %s may say that task %s was started already; the user can cancel the task, and the text can be sent as a new design", ErrDamaged, d.File, in.Task)
			}
		}
		version, err := st.TaskVersion(in.Task)
		if err == nil {
			v, err = st.ApprovedDesign(version)
		}
		return err
	}
	return s.answerTask(Draft{Kind: KindTaskAccept, Task: in.Task, State: StateAccepted, From: in.By}, in.Server, check, func() ([]byte, error) {
		top, inGit, err := s.checkout(in.Dir)
		if err != nil {
			return nil, err
		}
		start, err := readStart(ctx, in.Task, top, inGit, v, in.Head)
		if err != nil {
			return nil, err
		}
		return encode(start)
	})
}

// RejectTask declines a task that was sent to the implementer by. The reason goes
// to the designer. The version can then be sent again, also to another session.
func (s *Store) RejectTask(task, server string, by Party, reason string) (Task, error) {
	if strings.TrimSpace(reason) == "" {
		return Task{}, fmt.Errorf("%w: task %s: a rejection needs a reason", ErrInvalid, task)
	}
	return s.answerTask(Draft{Kind: KindTaskReject, Task: task, State: StateRejected, From: by, Body: reason}, server, nil, nil)
}

// Rejection returns the reason why the task was rejected, "" if it was not.
func (s *State) Rejection(task string) string {
	if t, ok := s.Task(task); ok && t.State == StateRejected {
		for _, e := range t.Events {
			if r, ok := s.Record(e.ID); ok && r.Kind == KindTaskReject {
				return r.Body
			}
		}
	}
	return ""
}

// answerTask adds what the implementer d.From sends to the designer of d.Task.
// check sees the task after the rules for tasks and links: once to refuse early,
// and again under the lock, which decides. In between, data makes the data of the
// record. Both may be nil.
func (s *Store) answerTask(d Draft, server string, check func(*State, Task) error, data func() ([]byte, error)) (Task, error) {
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
	allowed := func(st *State) error {
		if err := CheckLink(d.Link, server, d.From, d.To)(st); err != nil || check == nil {
			return err
		}
		t, _ := st.Task(d.Task)
		return check(st, t)
	}
	if data != nil {
		if err := st.admit(d); err != nil {
			return Task{}, err
		}
		if err := allowed(st); err != nil {
			return Task{}, err
		}
		if d.Data, err = data(); err != nil {
			return Task{}, err
		}
	}
	if _, err = s.Append(d, allowed); err != nil {
		return Task{}, err
	}
	if st, err = s.State(); err != nil {
		return Task{}, err
	}
	t, _ = st.Task(d.Task)
	return t, nil
}
