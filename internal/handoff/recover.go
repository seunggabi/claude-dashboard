package handoff

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// KindTaskInterrupt stops the work on a task without an end. Its implementer
// can accept it again, or the user assigns another one.
const KindTaskInterrupt = "task.interrupt"

// LinkedOn returns the tmux server on which a session was linked, "" when no
// readable record tells, and when that was first recorded: the session was there
// then. A confirmed link no longer names its earlier sessions.
func (s *State) LinkedOn(instance string) (server string, since time.Time) {
	for _, r := range s.Records {
		if r.Kind != KindLink && r.Kind != KindLinkConfirm {
			continue
		}
		if ends, err := decodeEnds(r.Data); err == nil && instance != "" && (ends.Designer.ID == instance || ends.Implementer.ID == instance) && ends.Server != server {
			server, since = ends.Server, r.Time
		}
	}
	return server, since
}

// statement is the data of a record of the user that rests on the word of the user:
// tmux could not tell that the implementer had ended.
type statement struct {
	ImplementerEnded bool `json:"user_says_implementer_ended,omitempty"`
}

func (st statement) data() ([]byte, error) {
	if st == (statement{}) {
		return nil, nil
	}
	return encode(st)
}

// saysEnded reports whether the user stated in r that the implementer had ended.
func (r Record) saysEnded() bool {
	var st statement
	return r.From.Role == RoleUser && json.Unmarshal(r.Data, &st) == nil && st.ImplementerEnded
}

// changeState adds a record of the user or one of the two sessions that takes the
// task to d.State. The user needs no active link, a session does. A task that is
// there already is returned as it is, also when another process was faster.
func (s *Store) changeState(d Draft, server string) (Task, error) {
	st, err := s.State()
	if err != nil {
		return Task{}, err
	}
	if _, err := st.TaskVersion(d.Task); err != nil {
		return Task{}, err
	}
	t, _ := st.Task(d.Task)
	if d.From.Role != RoleUser && d.From.ID != t.Designer.ID && d.From.ID != t.Assignee.ID {
		return Task{}, fmt.Errorf("%w: only its two sessions and the user can do this to task %s", ErrRefused, t.ID)
	}
	if t.State == d.State && !t.Damaged {
		return t, nil
	}
	if d.To = t.Assignee; d.From.ID == t.Assignee.ID {
		d.To = t.Designer
	}
	d.Link, d.ReplyTo = t.Link, t.ID
	_, failed := s.Append(d, func(st *State) error {
		if d.From.Role == RoleUser {
			return nil
		}
		return CheckLink(d.Link, server, d.From, d.To)(st)
	})
	if failed != nil && !errors.Is(failed, ErrConflict) {
		return Task{}, failed
	}
	if st, err = s.State(); err != nil {
		return Task{}, err
	}
	if t, _ = st.Task(d.Task); failed != nil && t.State != d.State {
		return Task{}, failed
	}
	return t, nil
}

// InterruptTask stops the work on a task for now. Nothing that was reported is
// lost. The user can do it over any link, for an implementer that is gone or a link
// that is closed.
func (s *Store) InterruptTask(task, server string, by Party) (Task, error) {
	return s.changeState(Draft{Kind: KindTaskInterrupt, Task: task, State: StateInterrupted, From: by}, server)
}

// AwaitsSince returns since when a task waits for its implementer to accept it, or
// false: since it was sent, or since the user assigned it after an interruption.
func (t Task) AwaitsSince() (time.Time, bool) {
	if t.State != StateSent && (t.State != StateInterrupted || !t.handedOver()) {
		return time.Time{}, false
	}
	var since time.Time
	for _, e := range t.Events {
		if e.ID == t.ID || e.Kind == KindAssign && e.To.Role == RoleImplementer {
			since = e.Time
		}
	}
	return since, !since.IsZero()
}
