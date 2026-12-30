package handoff

import (
	"fmt"
	"slices"
	"time"
)

// TaskState is where a task stands.
type TaskState string

const (
	StateSent             TaskState = "sent"
	StateAccepted         TaskState = "accepted"
	StateRejected         TaskState = "rejected"
	StateWaitingAnswer    TaskState = "waiting_answer"
	StateBlocked          TaskState = "blocked"
	StateSubmitted        TaskState = "submitted"
	StateChangesRequested TaskState = "changes_requested"
	StateInterrupted      TaskState = "interrupted"
	StateCancelRequested  TaskState = "cancel_requested"
	StateCancelled        TaskState = "cancelled"
	StateDone             TaskState = "done"
)

// transitions is the one table of allowed state changes. A new task starts as
// sent.
var transitions = map[TaskState][]TaskState{
	StateSent:             {StateAccepted, StateRejected, StateCancelled},
	StateAccepted:         {StateWaitingAnswer, StateBlocked, StateSubmitted, StateInterrupted, StateCancelRequested},
	StateWaitingAnswer:    {StateAccepted, StateInterrupted, StateCancelRequested},
	StateBlocked:          {StateAccepted, StateInterrupted, StateCancelRequested},
	StateSubmitted:        {StateChangesRequested, StateDone, StateCancelRequested},
	StateChangesRequested: {StateAccepted, StateSubmitted, StateInterrupted, StateCancelRequested},
	StateInterrupted:      {StateAccepted, StateCancelled},
	StateCancelRequested:  {StateCancelled},
	StateRejected:         {},
	StateCancelled:        {},
	StateDone:             {},
}

// CanBecome reports whether a task may go from s to next.
func (s TaskState) CanBecome(next TaskState) bool {
	return slices.Contains(transitions[s], next)
}

// Final reports whether no change can follow s.
func (s TaskState) Final() bool {
	next, ok := transitions[s]
	return ok && len(next) == 0
}

// Event is one line of a task's history. Before and After are equal when the
// record did not change the state.
type Event struct {
	ID      string    `json:"id"`
	Seq     uint64    `json:"seq"`
	Time    time.Time `json:"time,omitzero"`
	Kind    string    `json:"kind,omitempty"`
	From    Party     `json:"from,omitzero"`
	Before  TaskState `json:"before,omitempty"`
	After   TaskState `json:"after,omitempty"`
	Damaged bool      `json:"damaged,omitempty"`
}

// Task is the current state of one task.
type Task struct {
	ID       string    `json:"id"`
	Link     string    `json:"link,omitempty"` // link it was sent over
	State    TaskState `json:"state,omitempty"`
	Designer Party     `json:"designer"`
	// Assignee is the receiver of the task, or the implementer who took it up
	// after an interruption. Append does not check it; use a precondition.
	Assignee Party `json:"assignee"`
	// Damaged is set when a record of the task cannot be used. State is then
	// the last one that is known, and no change is accepted.
	Damaged bool    `json:"damaged,omitempty"`
	Events  []Event `json:"events"` // in sequence order
}

// State is the fold over the log.
type State struct {
	Records []Record  // in sequence order
	Damaged []Damaged // in file name order

	byID  map[string]int
	read  map[string]bool
	tasks map[string]*Task
	order []string // task IDs, oldest first
}

// fold builds the state from the log alone. Both lists are in sequence order.
func fold(records []Record, damaged []Damaged) *State {
	st := &State{
		Records: records,
		Damaged: damaged,
		byID:    make(map[string]int, len(records)),
		read:    map[string]bool{},
		tasks:   map[string]*Task{},
	}
	rest := damaged
	// gap holds tasks whose newest record is damaged: the state before the next
	// record is not known, so that record is believed.
	gap := map[string]bool{}
	addDamaged := func(before uint64) {
		for len(rest) > 0 && rest[0].Seq < before {
			if d := rest[0]; d.Task != "" {
				t := st.task(d.Task)
				t.Damaged = true
				gap[d.Task] = true
				t.Events = append(t.Events, Event{ID: d.ID, Seq: d.Seq, Before: t.State, After: t.State, Damaged: true})
			}
			rest = rest[1:]
		}
	}
	for i, r := range records {
		addDamaged(r.Seq)
		st.byID[r.ID] = i
		if r.Kind == KindRead {
			st.read[r.ReplyTo] = true
		}
		if r.Task == "" {
			continue
		}
		t := st.task(r.Task)
		before := t.State
		switch {
		case r.Task == r.ID:
			t.Link, t.State, t.Designer, t.Assignee = r.Link, r.State, r.From, r.To
		case r.State == "":
			t.Damaged = t.Damaged || before == "" // its first record is gone
		case gap[r.Task] || before.CanBecome(r.State):
			t.State = r.State
			delete(gap, r.Task)
			if before == StateInterrupted && r.State == StateAccepted {
				if r.From.Role == RoleImplementer {
					t.Assignee = r.From
				} else if r.To.Role == RoleImplementer {
					t.Assignee = r.To
				}
			}
		default:
			// Append never writes this. Keep the last valid state.
			t.Damaged = true
		}
		t.Events = append(t.Events, Event{ID: r.ID, Seq: r.Seq, Time: r.Time, Kind: r.Kind, From: r.From, Before: before, After: t.State})
	}
	addDamaged(1 << 63)
	return st
}

func (s *State) task(id string) *Task {
	t := s.tasks[id]
	if t == nil {
		t = &Task{ID: id}
		s.tasks[id] = t
		s.order = append(s.order, id)
	}
	return t
}

// Record returns the record with this ID.
func (s *State) Record(id string) (Record, bool) {
	i, ok := s.byID[id]
	if !ok {
		return Record{}, false
	}
	return s.Records[i], true
}

// Task returns a task with its history.
func (s *State) Task(id string) (Task, bool) {
	t := s.tasks[id]
	if t == nil {
		return Task{}, false
	}
	return *t, true
}

// Tasks returns all tasks, oldest first.
func (s *State) Tasks() []Task {
	out := make([]Task, len(s.order))
	for i, id := range s.order {
		out[i] = *s.tasks[id]
	}
	return out
}

// Read reports whether the receiver has marked the record as read.
func (s *State) Read(id string) bool { return s.read[id] }

// Thread returns the record and every reply below it, in sequence order,
// without read marks.
func (s *State) Thread(id string) ([]Record, error) {
	start, err := s.lookup(id)
	if err != nil {
		return nil, err
	}
	in := map[string]bool{id: true}
	out := []Record{start}
	// A reply is always newer than the record it answers.
	for _, r := range s.Records[s.byID[id]+1:] {
		if in[r.ReplyTo] && r.Kind != KindRead {
			in[r.ID] = true
			out = append(out, r)
		}
	}
	return out, nil
}

// lookup finds a record that must exist and be readable.
func (s *State) lookup(id string) (Record, error) {
	if err := checkID("record", id); err != nil {
		return Record{}, err
	}
	if r, ok := s.Record(id); ok {
		return r, nil
	}
	for _, d := range s.Damaged {
		if d.ID == id {
			return Record{}, fmt.Errorf("%w: %s", ErrDamaged, id)
		}
	}
	return Record{}, fmt.Errorf("%w: record %s", ErrNotFound, id)
}

// admit checks a valid draft against the state it will be added to.
func (s *State) admit(d Draft) error {
	if d.ReplyTo != "" {
		target, err := s.lookup(d.ReplyTo)
		if err != nil {
			return err
		}
		if target.Link != d.Link {
			return fmt.Errorf("%w: record %s belongs to another link", ErrRefused, d.ReplyTo)
		}
		if d.Kind == KindRead && (target.To.ID == "" || target.To.ID != d.From.ID) {
			return fmt.Errorf("%w: only the receiver can mark record %s as read", ErrRefused, d.ReplyTo)
		}
	} else if d.Kind == KindRead {
		return fmt.Errorf("%w: a read mark without a record", ErrInvalid)
	}
	if d.Task == "" || d.Task == Self {
		return nil
	}
	t := s.tasks[d.Task]
	if t == nil {
		return fmt.Errorf("%w: task %s", ErrNotFound, d.Task)
	}
	if d.State == "" {
		return nil
	}
	if t.Damaged {
		return fmt.Errorf("%w: task %s cannot change state", ErrDamaged, d.Task)
	}
	if !t.State.CanBecome(d.State) {
		return fmt.Errorf("%w: task %s is %s and cannot become %s", ErrConflict, d.Task, t.State, d.State)
	}
	return nil
}
