package handoff

import (
	"encoding/json"
	"errors"
	"fmt"
)

const (
	// KindTask starts a task: it sends an approved design version to the
	// implementer. The data names the version; the text stays in its own record.
	KindTask = "task"
	// KindTaskCancel takes back a task that was not accepted yet. It has no
	// receiver: there is nothing left for the implementer to do.
	KindTaskCancel = "task.cancel"
)

type taskData struct {
	Version string `json:"version"` // the ID of the design version
}

// TaskVersion returns the ID of the design version that a task was sent with.
func (s *State) TaskVersion(task string) (string, error) {
	r, err := s.lookup(task)
	if err != nil {
		return "", err
	}
	var data taskData
	if r.Kind != KindTask || r.Task != r.ID {
		return "", fmt.Errorf("%w: task %s", ErrNotFound, task)
	}
	if json.Unmarshal(r.Data, &data) != nil || !ValidID(data.Version) {
		return "", fmt.Errorf("%w: task %s", ErrDamaged, task)
	}
	return data.Version, nil
}

// sentTask returns the task that a version was sent as, unless that was rejected
// or cancelled. When a damaged record may be that task, it is an error.
func (s *State) sentTask(version DesignVersion) (Task, bool, error) {
	for _, t := range s.Tasks() {
		if id, err := s.TaskVersion(t.ID); err == nil && id == version.ID && t.State != StateRejected && t.State != StateCancelled {
			return t, true, nil
		}
	}
	for _, d := range s.Damaged {
		if d.ID != "" && d.ID == d.Task && d.Seq > version.seq {
			return Task{}, false, fmt.Errorf("%w: task %s may have been sent with this version; save and approve a new version to send it", ErrDamaged, d.ID)
		}
	}
	return Task{}, false, nil
}

// SendDesign sends an approved design version over a link, which starts a task
// for the implementer to. server is the running tmux server, as for CheckLink.
//
// A version has one task at a time. Sending it again to the same implementer
// returns that task, and made is false; to another one it is ErrConflict. Once
// the task was rejected or cancelled, the version can be sent again.
func (s *Store) SendDesign(version, link, server string, from, to Party) (t Task, made bool, err error) {
	data, err := encode(taskData{version})
	if err != nil {
		return Task{}, false, err
	}
	r, err := s.Append(Draft{Kind: KindTask, Link: link, Task: Self, State: StateSent, From: from, To: to, Data: data}, func(st *State) error {
		v, err := st.ApprovedDesign(version)
		if err != nil {
			return err
		}
		old, sent, err := st.sentTask(v)
		switch {
		case err != nil:
			return err
		case sent && old.Assignee.ID == to.ID && old.Designer.ID == from.ID:
			t = old
			return errNoChange
		case sent:
			return fmt.Errorf("%w: this version was sent as task %s between other sessions, which is %s", ErrConflict, old.ID, old.State)
		}
		return CheckLink(link, server, from, to)(st)
	})
	if errors.Is(err, errNoChange) {
		return t, false, nil
	}
	if err != nil {
		return Task{}, false, err
	}
	return Task{ID: r.ID, Link: r.Link, State: r.State, Designer: r.From, Assignee: r.To,
		Events: []Event{{ID: r.ID, Seq: r.Seq, Time: r.Time, Kind: r.Kind, From: r.From, To: r.To, After: r.State}}}, true, nil
}

// CancelSent takes back a task that the implementer has not accepted. It is then
// no longer among the unread records of the implementer. The user can do it over
// any link, the designer over an active one. Doing it again changes nothing.
func (s *Store) CancelSent(task, server string, by Party) (Task, error) {
	st, err := s.State()
	if err != nil {
		return Task{}, err
	}
	if _, err := st.TaskVersion(task); err != nil {
		return Task{}, err
	}
	t, _ := st.Task(task)
	if by.Role != RoleUser && by.ID != t.Designer.ID {
		return Task{}, fmt.Errorf("%w: only its designer and the user can cancel task %s", ErrRefused, task)
	}
	if t.State == StateCancelled {
		return t, nil
	}
	_, err = s.Append(Draft{Kind: KindTaskCancel, Link: t.Link, Task: task, State: StateCancelled, From: by}, func(st *State) error {
		t, _ := st.Task(task)
		if t.State != StateSent {
			return fmt.Errorf("%w: task %s is %s: only a task that was not accepted yet can be taken back", ErrConflict, task, t.State)
		}
		if by.Role == RoleUser {
			return nil
		}
		return CheckLink(t.Link, server, t.Designer, t.Assignee)(st)
	})
	if err != nil {
		return Task{}, err
	}
	if st, err = s.State(); err != nil {
		return Task{}, err
	}
	t, _ = st.Task(task)
	return t, nil
}
