package handoff

import (
	"fmt"
	"slices"
	"strings"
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

// transitions is the one table of allowed state changes, with the parties that
// may make each one. The implementer is always the current assignee. A new task
// starts as sent, by the designer.
var transitions = map[TaskState]map[TaskState][]Role{
	StateSent: {
		StateAccepted:  {RoleImplementer},
		StateRejected:  {RoleImplementer},
		StateCancelled: {RoleDesigner, RoleUser},
	},
	StateAccepted: {
		StateWaitingAnswer:   {RoleImplementer},
		StateBlocked:         {RoleImplementer},
		StateSubmitted:       {RoleImplementer},
		StateInterrupted:     {RoleDesigner, RoleImplementer, RoleUser},
		StateCancelRequested: {RoleDesigner, RoleUser},
	},
	StateWaitingAnswer: {
		StateAccepted:        {RoleDesigner},
		StateInterrupted:     {RoleDesigner, RoleImplementer, RoleUser},
		StateCancelRequested: {RoleDesigner, RoleUser},
	},
	StateBlocked: {
		StateAccepted:        {RoleDesigner, RoleImplementer},
		StateInterrupted:     {RoleDesigner, RoleImplementer, RoleUser},
		StateCancelRequested: {RoleDesigner, RoleUser},
	},
	StateSubmitted: {
		StateChangesRequested: {RoleDesigner},
		StateDone:             {RoleDesigner},
		StateCancelRequested:  {RoleDesigner, RoleUser},
	},
	StateChangesRequested: {
		StateAccepted:        {RoleImplementer},
		StateSubmitted:       {RoleImplementer},
		StateInterrupted:     {RoleDesigner, RoleImplementer, RoleUser},
		StateCancelRequested: {RoleDesigner, RoleUser},
	},
	StateInterrupted: {
		StateAccepted:  {RoleImplementer},
		StateCancelled: {RoleDesigner, RoleUser},
	},
	StateCancelRequested: {
		// By the user when the implementer is gone. What is left of the work is
		// then not known: only a record from the implementer reports it.
		StateCancelled: {RoleImplementer, RoleUser},
	},
	StateRejected:  {},
	StateCancelled: {},
	StateDone:      {},
}

// CanBecome reports whether a task may go from s to next.
func (s TaskState) CanBecome(next TaskState) bool {
	_, ok := transitions[s][next]
	return ok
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
	To      Party     `json:"to,omitzero"`
	Before  TaskState `json:"before,omitempty"`
	After   TaskState `json:"after,omitempty"`
	Damaged bool      `json:"damaged,omitempty"`
	// SaysEnded is set when the user stated that the implementer had ended, which
	// tmux could not tell.
	SaysEnded bool `json:"user_says_implementer_ended,omitempty"`
}

// Task is the current state of one task.
type Task struct {
	ID       string    `json:"id"`
	Link     string    `json:"link,omitempty"` // the only link it is worked on over
	State    TaskState `json:"state,omitempty"`
	Designer Party     `json:"designer"`
	// Assignee is the implementer the task was sent or last assigned to.
	Assignee Party `json:"assignee"`
	// Open are the IDs of the questions that have no answer, oldest first.
	Open []string `json:"open_questions,omitempty"`
	// Result is the ID of the latest result, "" before the first one.
	Result string `json:"result,omitempty"`
	// Damaged is set when a record of the task cannot be used. State is then
	// the last one that is known, and no change is accepted.
	Damaged bool `json:"damaged,omitempty"`
	// Pruned is set when only the first and the last record of a task that is done
	// are left: see State.pruneGroups.
	Pruned bool    `json:"pruned,omitempty"`
	Events []Event `json:"events"` // in sequence order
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
		case !gap[r.Task] && t.State == StateSent && r.State == StateDone && r.From.Role == RoleDesigner:
			// Append refuses this step, so what was between was pruned. The task may
			// have been assigned to others there.
			t.Pruned, t.State, t.Link, t.Designer = true, r.State, r.Link, r.From
			if r.To.Role == RoleImplementer {
				t.Assignee = r.To
			}
		case !gap[r.Task] && t.admit(r.Draft) != nil:
			// Append never writes this. Keep the last valid state.
			t.Damaged = true
		case r.Kind == KindAssign:
			t.Link = r.Link
			if r.To.Role == RoleDesigner {
				t.Designer = r.To
			} else {
				t.Assignee = r.To
			}
		case r.State != "":
			t.State = r.State
			delete(gap, r.Task)
		}
		t.track(r)
		t.Events = append(t.Events, Event{ID: r.ID, Seq: r.Seq, Time: r.Time, Kind: r.Kind, From: r.From, To: r.To, Before: before, After: t.State, SaysEnded: r.saysEnded()})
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

// Unread returns the records sent to this session that it has not marked as
// read, in sequence order. The record that sent a task is left out when the task
// is over, so one that was cancelled before it was accepted leaves nothing behind,
// and when this session has accepted it, which it cannot do unread. So is a record
// that was answered.
func (s *State) Unread(instance string) []Record {
	var out []Record
	for _, r := range s.Records {
		if t := s.tasks[r.Task]; t != nil && r.ID == r.Task && (t.State.Final() || t.startedBy(instance)) {
			continue
		} else if t != nil && t.answered(r) {
			continue
		}
		if instance != "" && r.To.ID == instance && !s.read[r.ID] {
			out = append(out, r)
		}
	}
	return out
}

// Thread returns the record and every reply below it, in sequence order,
// without read marks. For a task these are all its records, also those that name
// no record they reply to.
func (s *State) Thread(id string) ([]Record, error) {
	start, err := s.lookup(id)
	if err != nil {
		return nil, err
	}
	in := map[string]bool{id: true}
	out := []Record{start}
	// A reply is always newer than the record it answers.
	for _, r := range s.Records[s.byID[id]+1:] {
		if (in[r.ReplyTo] || start.Task == id && r.Task == id) && r.Kind != KindRead {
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
		if target.Task != "" && d.Kind != KindRead {
			// Task.admit below checks the sender, and the link: an open
			// question moves with its task.
			if d.Task != target.Task {
				return fmt.Errorf("%w: record %s belongs to task %s", ErrRefused, d.ReplyTo, target.Task)
			}
		} else if target.Link != d.Link {
			return fmt.Errorf("%w: record %s belongs to another link", ErrRefused, d.ReplyTo)
		}
		if d.Kind == KindRead && (target.To.ID == "" || target.To.ID != d.From.ID) {
			return fmt.Errorf("%w: only the receiver can mark record %s as read", ErrRefused, d.ReplyTo)
		}
	} else if d.Kind == KindRead {
		return fmt.Errorf("%w: a read mark without a record", ErrInvalid)
	}
	switch d.Task {
	case "":
		return nil
	case Self:
		if d.From.Role != RoleDesigner || d.From.ID == "" || d.To.Role != RoleImplementer {
			return fmt.Errorf("%w: a task goes from a designer session to an implementer", ErrRefused)
		}
		return nil
	}
	t := s.tasks[d.Task]
	if t == nil {
		return fmt.Errorf("%w: task %s", ErrNotFound, d.Task)
	}
	if t.Damaged {
		return fmt.Errorf("%w: task %s accepts no records", ErrDamaged, d.Task)
	}
	return t.admit(d)
}

// admit applies the rules for who may add what to a task that exists.
//
// Every record comes over the task's link, from its designer, its assignee or
// the user, who has no session ID. The user only changes the state where the table says so, and writes
// assignments. An assignment is the one record that names another link: from
// then on the old link, and the party that was replaced, are refused. A new
// implementer can only be assigned while the task is interrupted, and then
// accepts it like the first one did, or while it is submitted: AssignTask allows
// that only when the old one is gone. A new designer can be assigned until the
// task is over.
func (t *Task) admit(d Draft) error {
	refused := func(why string) error { return fmt.Errorf("%w: task %s: %s", ErrRefused, t.ID, why) }
	conflict := func(what string) error {
		return fmt.Errorf("%w: task %s is %s and cannot %s", ErrConflict, t.ID, t.State, what)
	}
	if d.From.Role == RoleUser && d.From.ID != "" {
		return refused("a session cannot act as the user")
	}
	if d.Kind == KindAssign {
		switch {
		case d.From.Role != RoleUser:
			return refused("only the user can assign it")
		case d.To.Role != RoleDesigner && d.To.Role != RoleImplementer:
			return refused("it can be assigned to a designer or an implementer only")
		case t.State.Final() || d.To.Role == RoleImplementer && t.State != StateInterrupted && t.State != StateSubmitted:
			return conflict("be assigned")
		}
		return nil
	}
	if d.Link != t.Link {
		return refused("it belongs to another link")
	}
	is := func(p Party) bool { return p.ID != "" && p.ID == d.From.ID && p.Role == d.From.Role }
	user := d.From.Role == RoleUser
	if !user && !is(t.Designer) && !is(t.Assignee) {
		return refused("the sender is neither its designer nor its assignee")
	}
	if d.State == "" && user {
		return refused("the user can only change its state")
	}
	if err := t.admitKind(d, refused, conflict); err != nil || d.State == "" {
		return err
	}
	who, ok := transitions[t.State][d.State]
	if !ok {
		return conflict("become " + string(d.State))
	}
	if !slices.Contains(who, d.From.Role) {
		return refused(fmt.Sprintf("the %s cannot make it %s", d.From.Role, d.State))
	}
	return nil
}

// admitKind applies the rules of single kinds, which the table of states does
// not hold. refused and conflict make the errors.
func (t *Task) admitKind(d Draft, refused, conflict func(string) error) error {
	if t.State == StateChangesRequested && d.From.Role == RoleImplementer && d.State != StateInterrupted {
		switch accepts, needs := d.Kind == KindTaskAccept, t.NeedsStart(); {
		case accepts && !needs:
			return conflict("be accepted again")
		case needs && !accepts:
			return refused("its implementer has not started yet: accept the task first")
		}
	}
	switch d.Kind {
	case KindTaskProgress:
		switch {
		case d.From.Role != RoleImplementer || d.State != "" && d.State != StateAccepted:
			return refused("only its implementer reports progress, which at most takes up the work again")
		case t.State != StateAccepted && t.State != StateChangesRequested:
			return conflict("make progress")
		case d.State != t.afterProgress():
			return conflict("change like this with a progress report")
		}
	case KindTaskBlock:
		if d.State != StateBlocked {
			return refused("a blocker makes it blocked")
		}
	case KindTaskResolve:
		if t.State != StateBlocked || d.State != StateAccepted {
			return conflict("have its blocker resolved")
		}
	case KindTaskSubmit:
		if d.State != StateSubmitted {
			return refused("a result makes it submitted")
		}
	case KindTaskChanges, KindTaskApprove:
		switch {
		case d.Kind == KindTaskChanges && d.State != StateChangesRequested, d.Kind == KindTaskApprove && d.State != StateDone:
			return refused("a review makes it changes_requested or done")
		case t.State == StateSubmitted && d.ReplyTo != t.Result:
			return fmt.Errorf("%w: task %s has a newer result: %s", ErrConflict, t.ID, t.Result)
		}
	case KindTaskQuestion:
		switch {
		case d.From.Role != RoleImplementer:
			return refused("only its implementer asks questions")
		case t.State == StateWaitingAnswer && d.State == "" || d.State == StateWaitingAnswer:
			// The table decides the second case.
		default:
			return conflict("wait for an answer")
		}
	case KindTaskAnswer:
		switch {
		case d.From.Role != RoleDesigner:
			return refused("only its designer answers questions")
		case !slices.Contains(t.Open, d.ReplyTo):
			return fmt.Errorf("%w: task %s: question %s is not open", ErrConflict, t.ID, d.ReplyTo)
		case !slices.Contains([]TaskState{StateWaitingAnswer, StateAccepted, StateBlocked, StateInterrupted}, t.State):
			return conflict("get an answer")
		case d.State != t.afterAnswer(d.ReplyTo):
			return fmt.Errorf("%w: task %s goes on with the answer to its last open question, and only then", ErrConflict, t.ID)
		}
		return nil
	}
	if t.State == StateWaitingAnswer && d.State == StateAccepted && len(t.Open) > 0 {
		return fmt.Errorf("%w: task %s has open questions: %s", ErrConflict, t.ID, strings.Join(t.Open, ", "))
	}
	return nil
}
