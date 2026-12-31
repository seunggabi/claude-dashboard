package handoff

import (
	"context"
	"errors"
	"fmt"
	"slices"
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
// assigned to it since. A damaged task and one without an open link are left out.
// stuck says of each task that AcceptTask would refuse whatever the links do, why
// that is and what the user can do.
func (s *State) Waiting(instance string) (tasks []Task, stuck []error) {
	open := map[string]bool{}
	for _, l := range s.Links() {
		open[l.ID] = !l.Closed
	}
	for _, t := range s.Tasks() {
		if instance == "" || t.Assignee.ID != instance || t.Damaged || !open[t.Link] ||
			t.State != StateSent && (t.State != StateInterrupted || !t.handedOver()) && (t.State != StateChangesRequested || !t.NeedsStart()) {
			continue
		}
		if _, err := s.startable(t); err != nil {
			stuck = append(stuck, err)
		} else {
			tasks = append(tasks, t)
		}
	}
	return tasks, stuck
}

// startable returns the design of a task if the work on it can start, as far as
// the log tells. Links are for CheckLink.
func (s *State) startable(t Task) (DesignVersion, error) {
	if t.State != StateSent && t.State != StateInterrupted && (t.State != StateChangesRequested || !t.NeedsStart()) {
		return DesignVersion{}, fmt.Errorf("%w: task %s is %s: only a task that was sent or interrupted can be accepted", ErrConflict, t.ID, t.State)
	}
	wayOut := "the user can take it back outside tmux with \"claude-dashboard handoff task cancel " + t.ID + "\", and the text can be saved, approved and sent as a new design"
	if t.State != StateSent {
		wayOut = "the user has to restore that file"
	}
	// The task of a renamed record is not known. It may have been a start. Later
	// records do not rule that out unless they changed the state.
	var changed uint64
	for _, e := range t.Events {
		if e.Before != e.After {
			changed = e.Seq
		}
	}
	for _, d := range s.Damaged {
		if d.ID == "" && leadingSeq(d.File) > changed {
			return DesignVersion{}, fmt.Errorf("%w: task %s cannot be accepted: the file %s in the log may be a renamed record that says it was started already; %s", ErrDamaged, t.ID, d.File, wayOut)
		}
	}
	version, err := s.TaskVersion(t.ID)
	if err != nil {
		return DesignVersion{}, err
	}
	v, err := s.ApprovedDesign(version)
	if err == nil {
		return v, nil
	}
	// It was approved when it was sent, so one of its records is damaged.
	file := "of its design or approval"
	for _, d := range s.Damaged {
		if d.ID == version {
			file = d.File
		}
	}
	return DesignVersion{}, fmt.Errorf("%w: task %s cannot be accepted: the file %s in the log cannot be used; %s", ErrDamaged, t.ID, file, wayOut)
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

// NeedsStart reports whether the implementer was assigned after the last start of
// the work. It has to accept the task itself before it goes on, so that its own
// checkout is known.
func (t Task) NeedsStart() bool {
	for i := len(t.Events) - 1; i >= 0; i-- {
		switch e := t.Events[i]; {
		case e.Kind == KindTaskAccept:
			return false
		case e.Kind == KindAssign && e.To.Role == RoleImplementer:
			return true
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
	check := func(st *State, t Task) (err error) {
		v, err = st.startable(t)
		return err
	}
	data := func() ([]byte, error) {
		top, inGit, err := s.checkout(in.Dir)
		if err != nil {
			return nil, err
		}
		start, err := readStart(ctx, in.Task, top, inGit, v, in.Head)
		if err != nil {
			return nil, err
		}
		return encode(start)
	}
	_, t, err := s.sendTask(Draft{Kind: KindTaskAccept, Task: in.Task, State: StateAccepted, From: in.By}, in.Server, taskSend{check: check, data: data})
	if !errors.Is(err, ErrConflict) {
		return t, err
	}
	// Tell a session that has the task from one that comes too late.
	if st, failed := s.State(); failed == nil {
		t, _ := st.Task(in.Task)
		if t.State == StateSubmitted && t.Assignee.ID == in.By.ID && t.NeedsStart() {
			return Task{}, fmt.Errorf("%w: there is nothing to accept in task %s yet: the result of the implementer before you waits for the review. If the designer asks for changes, accept it then; wait for that with \"claude-dashboard handoff task wait %[2]s\"", ErrConflict, t.ID)
		}
		if t.startedBy(in.By.ID) && !t.NeedsStart() && !t.State.Final() && t.State != StateInterrupted {
			return Task{}, fmt.Errorf("%w: this session has task %s already, which is %s: see \"claude-dashboard handoff task show %s\"", ErrConflict, t.ID, t.State, t.ID)
		}
	}
	return Task{}, err
}

// startedBy reports whether this session has accepted the task.
func (t Task) startedBy(instance string) bool {
	return slices.ContainsFunc(t.Events, func(e Event) bool {
		return e.Kind == KindTaskAccept && !e.Damaged && instance != "" && e.From.ID == instance
	})
}

// RejectTask declines a task that was sent to the implementer by. The reason goes
// to the designer. The version can then be sent again, also to another session.
func (s *Store) RejectTask(task, server string, by Party, reason string) (Task, error) {
	if strings.TrimSpace(reason) == "" {
		return Task{}, fmt.Errorf("%w: task %s: a rejection needs a reason", ErrInvalid, task)
	}
	_, t, err := s.sendTask(Draft{Kind: KindTaskReject, Task: task, State: StateRejected, From: by, Body: reason}, server, taskSend{})
	return t, err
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

// taskSend is what sendTask needs besides the draft. Every field may be nil.
type taskSend struct {
	// check sees the task after the rules for tasks and links: once to refuse
	// early, and again under the lock, which decides.
	check func(*State, Task) error
	// data makes the data of the record, between these two.
	data func() ([]byte, error)
	// state is the state that the record leads to, where that depends on the
	// task. If another record gets in between, it is asked again. The state may
	// also have changed and changed back, so a few conflicts are not believed.
	state func(Task) TaskState
}

// sendTask adds what d.From, one of the two sessions of d.Task, sends to the
// other one.
func (s *Store) sendTask(d Draft, server string, with taskSend) (Record, Task, error) {
	st, err := s.State()
	if err != nil {
		return Record{}, Task{}, err
	}
	if _, err := st.TaskVersion(d.Task); err != nil {
		return Record{}, Task{}, err
	}
	t, _ := st.Task(d.Task)
	self, peer := t.Assignee, t.Designer
	if d.From.Role == RoleDesigner {
		self, peer = peer, self
	}
	if d.From.ID != self.ID || d.From.Role != self.Role {
		return Record{}, Task{}, fmt.Errorf("%w: only its %s can do this to task %s", ErrRefused, self.Role, d.Task)
	}
	d.Link, d.To = t.Link, peer
	if d.ReplyTo == "" {
		d.ReplyTo = t.ID
	}
	allowed := func(st *State) error {
		if err := CheckLink(d.Link, server, d.From, d.To)(st); err != nil || with.check == nil {
			return err
		}
		t, _ := st.Task(d.Task)
		return with.check(st, t)
	}
	if with.data != nil {
		if err := st.admit(d); err != nil {
			return Record{}, Task{}, err
		}
		if err := allowed(st); err != nil {
			return Record{}, Task{}, err
		}
		if d.Data, err = with.data(); err != nil {
			return Record{}, Task{}, err
		}
	}
	if with.state != nil {
		d.State = with.state(t)
	}
	for again := 3; ; {
		r, failed := s.Append(d, allowed)
		if failed != nil && !errors.Is(failed, ErrConflict) {
			return Record{}, Task{}, failed
		}
		if st, err = s.State(); err != nil {
			return Record{}, Task{}, err
		}
		t, _ = st.Task(d.Task)
		if failed == nil {
			return r, t, nil
		}
		if with.state == nil {
			return Record{}, Task{}, failed
		}
		if next := with.state(t); next != d.State {
			d.State = next
		} else if again--; again < 0 {
			return Record{}, Task{}, failed
		}
	}
}
