package handoff

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// KindTaskCancelRequest asks the implementer to stop for good. The task is
// cancelled only when that is confirmed, with a record of kind KindTaskCancel.
const KindTaskCancelRequest = "task.cancel.request"

// CancelStarted cancels a task that was accepted. While it is interrupted, nobody
// works on it and it is over at once. Otherwise the implementer is asked to stop,
// and ConfirmCancel ends it. For a task that is sent see CancelSent.
func (s *Store) CancelStarted(task, server string, by Party) (Task, error) {
	st, err := s.State()
	if err != nil {
		return Task{}, err
	}
	d := Draft{Kind: KindTaskCancelRequest, Task: task, State: StateCancelRequested, From: by}
	if t, _ := st.Task(task); t.State == StateInterrupted || t.State == StateCancelled {
		d.Kind, d.State = KindTaskCancel, StateCancelled
	}
	return s.changeState(d, server)
}

// CloseCancel ends a task whose cancel was requested, for the user and without
// the implementer, who must be gone: the caller has looked for it. What is left of
// the work is then not known. With stated the caller could not tell, and the user
// says so, which is recorded.
func (s *Store) CloseCancel(task string, stated bool) (Task, error) {
	data, err := statement{ImplementerEnded: stated}.data()
	if err != nil {
		return Task{}, err
	}
	return s.changeState(Draft{Kind: KindTaskCancel, Task: task, State: StateCancelled, From: Party{Role: RoleUser}, Data: data}, "")
}

// Stop is what the implementer leaves behind. It is the data of the record that
// confirms a cancel. Its files stay as they are.
type Stop struct {
	Checkout string   `json:"checkout"`
	Git      *GitBase `json:"git,omitempty"` // nil outside git
	// Changes are the files that differ from that commit, nil outside git.
	Changes *Changes `json:"changes,omitempty"`
	// Unlisted is set when git could not tell them. That does not stop the end of
	// a task.
	Unlisted bool `json:"unlisted,omitempty"`
}

// ConfirmCancel ends a task after a cancel request. The body says what is left of
// the work; what differs in the checkout that contains dir is added.
func (s *Store) ConfirmCancel(ctx context.Context, task, server string, by Party, dir, body string) (Task, error) {
	if strings.TrimSpace(body) == "" {
		return Task{}, fmt.Errorf("%w: task %s: say what is left of the work, or None", ErrInvalid, task)
	}
	data := func() ([]byte, error) {
		top, inGit, err := s.checkout(dir)
		if err != nil {
			return nil, err
		}
		stop := Stop{Checkout: top}
		if inGit {
			if stop.Git, err = readGitBase(top); err == nil {
				stop.Changes, err = readChanges(ctx, top, stop.Git.Commit)
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			stop.Unlisted = err != nil
		}
		return encode(stop)
	}
	_, t, err := s.sendTask(Draft{Kind: KindTaskCancel, Task: task, State: StateCancelled, From: by, Body: body}, server, taskSend{data: data})
	return t, err
}

// Cancellation is how a task was cancelled.
type Cancellation struct {
	Time time.Time `json:"time"`
	By   Role      `json:"by"`
	// Started says whether the work had begun.
	Started bool `json:"started"`
	// Left is what the implementer says is left, nil when it said nothing: then it
	// is not known.
	Left *string `json:"left"`
	Stop *Stop   `json:"stop,omitempty"`
	// SaysEnded is as in Event.
	SaysEnded bool `json:"user_says_implementer_ended,omitempty"`
}

// Cancellation returns how the task was cancelled, or false if it was not.
func (s *State) Cancellation(task string) (Cancellation, bool) {
	t, _ := s.Task(task)
	if t.State != StateCancelled {
		return Cancellation{}, false
	}
	var c Cancellation
	for _, r := range s.taskRecords(task) {
		switch {
		case r.Kind == KindTaskAccept:
			c.Started = true
		case r.State == StateCancelled:
			c.Time, c.By, c.SaysEnded = r.Time, r.From.Role, r.saysEnded()
			if r.From.Role == RoleImplementer {
				c.Left = &r.Body
				var stop Stop
				if json.Unmarshal(r.Data, &stop) == nil {
					c.Stop = &stop
				}
			}
		}
	}
	return c, true
}
