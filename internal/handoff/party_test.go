package handoff

import (
	"errors"
	"slices"
	"testing"
)

// The parties that may make each transition, written out again on purpose from
// docs/handoff.md. D is the designer, I the assignee, U the user.
var whoMay = map[TaskState]map[TaskState]string{
	StateSent:             {StateAccepted: "I", StateRejected: "I", StateCancelled: "DU"},
	StateAccepted:         {StateWaitingAnswer: "I", StateBlocked: "I", StateSubmitted: "I", StateInterrupted: "DIU", StateCancelRequested: "DU"},
	StateWaitingAnswer:    {StateAccepted: "D", StateInterrupted: "DIU", StateCancelRequested: "DU"},
	StateBlocked:          {StateAccepted: "DI", StateInterrupted: "DIU", StateCancelRequested: "DU"},
	StateSubmitted:        {StateChangesRequested: "D", StateDone: "D", StateCancelRequested: "DU"},
	StateChangesRequested: {StateAccepted: "I", StateSubmitted: "I", StateInterrupted: "DIU", StateCancelRequested: "DU"},
	StateInterrupted:      {StateAccepted: "I", StateCancelled: "DU"},
	StateCancelRequested:  {StateCancelled: "IU"},
}

func TestWhoMayMakeEachTransition(t *testing.T) {
	parties := map[string]Party{
		"D": designer,
		"I": implementer,
		"U": user,
		// Not part of the task, whatever they say they are.
		"other designer":          {ID: NewID(), Role: RoleDesigner},
		"other implementer":       {ID: NewID(), Role: RoleImplementer},
		"designer as implementer": {ID: designer.ID, Role: RoleImplementer},
		"implementer as designer": {ID: implementer.ID, Role: RoleDesigner},
		"nobody":                  {Role: RoleDesigner},
		"session as user":         {ID: NewID(), Role: RoleUser},
		"implementer as user":     {ID: implementer.ID, Role: RoleUser},
	}
	for from, nexts := range whoMay {
		for to, allowed := range nexts {
			for name, party := range parties {
				s := State{tasks: map[string]*Task{linkB: {ID: linkB, Link: linkA, State: from, Designer: designer, Assignee: implementer}}}
				d := move(linkB, to)
				d.From = party
				err := s.admit(d)
				if len(name) == 1 && slices.Contains([]byte(allowed), name[0]) {
					if err != nil {
						t.Errorf("%s -> %s by %s: %v", from, to, name, err)
					}
				} else if !errors.Is(err, ErrRefused) {
					t.Errorf("%s -> %s by %s: err = %v, want ErrRefused", from, to, name, err)
				}
			}
		}
	}
}

func TestTaskRecordsNeedItsLinkAndParties(t *testing.T) {
	s := newStore(t)
	task := newTask(t, s, StateAccepted)
	note := Draft{Kind: KindMessage, Link: linkA, Task: task, From: implementer, To: designer}
	mustAppend(t, s, note)
	stranger := Party{ID: NewID(), Role: RoleImplementer}
	for name, edit := range map[string]func(*Draft){
		"other link": func(d *Draft) { d.Link = linkB },
		"no link":    func(d *Draft) { d.Link = "" },
		"new link":   func(d *Draft) { d.Link = Self },
		"stranger":   func(d *Draft) { d.From = stranger },
	} {
		for _, d := range []Draft{note, move(task, StateSubmitted)} {
			edit(&d)
			if _, err := s.Append(d, nil); !errors.Is(err, ErrRefused) {
				t.Errorf("%s, state %q: err = %v, want ErrRefused", name, d.State, err)
			}
		}
	}
	note.From = user
	if _, err := s.Append(note, nil); !errors.Is(err, ErrRefused) {
		t.Errorf("message by the user: %v", err)
	}
	if got, _ := mustState(t, s).Task(task); got.State != StateAccepted || len(got.Events) != 3 {
		t.Errorf("task: %+v", got)
	}

	start := Draft{Kind: "task", Link: linkA, Task: Self, State: StateSent, From: designer, To: implementer}
	for name, tc := range map[string]struct {
		edit func(*Draft)
		want error
	}{
		"by an implementer": {func(d *Draft) { d.From = implementer }, ErrRefused},
		"by the user":       {func(d *Draft) { d.From = user }, ErrRefused},
		"by no session":     {func(d *Draft) { d.From.ID = "" }, ErrRefused},
		"to a designer":     {func(d *Draft) { d.To = designer }, ErrRefused},
		"to nobody":         {func(d *Draft) { d.To = Party{} }, ErrInvalid},
		"without a link":    {func(d *Draft) { d.Link = "" }, ErrInvalid},
	} {
		d := start
		tc.edit(&d)
		if _, err := s.Append(d, nil); !errors.Is(err, tc.want) {
			t.Errorf("task %s: err = %v, want %v", name, err, tc.want)
		}
	}
}

func TestReassignAfterInterruption(t *testing.T) {
	s := newStore(t)
	second := Party{ID: NewID(), Name: "second", Role: RoleImplementer}
	task := newTask(t, s, StateAccepted)
	question := mustAppend(t, s, Draft{Kind: "question", Link: linkA, Task: task, State: StateWaitingAnswer, From: implementer, To: designer})
	refuse := func(what string, d Draft, want error) {
		t.Helper()
		if _, err := s.Append(d, nil); !errors.Is(err, want) {
			t.Errorf("%s: err = %v, want %v", what, err, want)
		}
	}
	on := func(d Draft, link string, from Party) Draft {
		d.Link, d.From = link, from
		return d
	}
	refuse("assigned while someone works on it", assign(task, linkB, second), ErrConflict)
	mustAppend(t, s, on(move(task, StateInterrupted), linkA, user))
	refuse("taken without the user", on(move(task, StateAccepted), linkB, second), ErrRefused)
	for _, from := range []Party{second, designer, implementer} {
		d := assign(task, linkB, second)
		d.From = from
		refuse("assigned by the "+string(from.Role), d, ErrRefused)
	}
	bySession := assign(task, linkB, second)
	bySession.From.ID = second.ID
	refuse("assigned by a session as the user", bySession, ErrRefused)
	refuse("assigned to the user", assign(task, linkB, Party{ID: NewID(), Role: RoleUser}), ErrRefused)
	refuse("assigned to nobody", assign(task, linkB, Party{Role: RoleImplementer}), ErrInvalid)
	mustAppend(t, s, assign(task, linkB, second))

	refuse("old assignee, old link", move(task, StateAccepted), ErrRefused)
	refuse("old assignee, new link", on(move(task, StateAccepted), linkB, implementer), ErrRefused)
	refuse("designer, old link", on(move(task, StateCancelled), linkA, designer), ErrRefused)
	mustAppend(t, s, on(move(task, StateAccepted), linkB, second))
	refuse("late result", move(task, StateSubmitted), ErrRefused)
	refuse("late message", Draft{Kind: KindMessage, Link: linkA, Task: task, From: implementer, To: designer}, ErrRefused)

	// The question asked over the old link is answered over the new one only.
	answer := Draft{Kind: "answer", Link: linkB, Task: task, From: designer, To: second, ReplyTo: question.ID}
	mustAppend(t, s, answer)
	refuse("answer over the old link", Draft{Kind: "answer", Link: linkA, From: designer, To: implementer, ReplyTo: question.ID}, ErrRefused)

	mustAppend(t, s, on(move(task, StateSubmitted), linkB, second))
	got, _ := mustState(t, s).Task(task)
	if got.State != StateSubmitted || got.Assignee != second || got.Link != linkB || got.Damaged {
		t.Errorf("task: %+v", got)
	}
	if e := got.Events[4]; e.Kind != KindAssign || e.To != second || e.Before != StateInterrupted || e.After != StateInterrupted {
		t.Errorf("event: %+v", e)
	}
}

func TestDesignerReconnects(t *testing.T) {
	s := newStore(t)
	next := Party{ID: NewID(), Name: "again", Role: RoleDesigner}
	task := newTask(t, s, StateAccepted, StateSubmitted)
	done := move(task, StateDone)
	done.Link, done.From = linkB, next
	if _, err := s.Append(done, nil); !errors.Is(err, ErrRefused) {
		t.Errorf("before the user agreed: %v", err)
	}
	mustAppend(t, s, assign(task, linkB, next))
	old := move(task, StateDone)
	old.From = designer
	for _, link := range []string{linkA, linkB} {
		old.Link = link
		if _, err := s.Append(old, nil); !errors.Is(err, ErrRefused) {
			t.Errorf("old designer over %s: %v", link, err)
		}
	}
	mustAppend(t, s, done)
	got, _ := mustState(t, s).Task(task)
	if got.State != StateDone || got.Designer != next || got.Assignee != implementer {
		t.Errorf("task: %+v", got)
	}
	if _, err := s.Append(assign(task, linkA, designer), nil); !errors.Is(err, ErrConflict) {
		t.Errorf("assigned after the end: %v", err)
	}
}

func TestUserClosesCancelWithoutImplementer(t *testing.T) {
	s := newStore(t)
	task := newTask(t, s, StateAccepted, StateCancelRequested)
	byUser := func(state TaskState) Draft {
		d := move(task, state)
		d.From, d.To = user, Party{}
		return d
	}
	if _, err := s.Append(byUser(StateAccepted), nil); !errors.Is(err, ErrConflict) {
		t.Errorf("back to accepted: err = %v, want ErrConflict", err)
	}
	byDesigner := byUser(StateCancelled)
	byDesigner.From = designer
	if _, err := s.Append(byDesigner, nil); !errors.Is(err, ErrRefused) {
		t.Errorf("closed by the designer: err = %v, want ErrRefused", err)
	}
	mustAppend(t, s, byUser(StateCancelled))
	got, _ := mustState(t, s).Task(task)
	// The history tells that this is not the implementer's report.
	last := got.Events[len(got.Events)-1]
	if got.State != StateCancelled || last.Before != StateCancelRequested || last.From != user {
		t.Errorf("state %s, last event %+v", got.State, last)
	}
	if _, err := s.Append(move(task, StateCancelled), nil); !errors.Is(err, ErrConflict) {
		t.Errorf("late report: err = %v, want ErrConflict", err)
	}
}

// A reply is part of the task of the record it answers, so it cannot get around
// the rules of that task by leaving the task out or naming another one.
func TestReplyStaysInTheTask(t *testing.T) {
	s := newStore(t)
	task, other := newTask(t, s, StateAccepted), newTask(t, s, StateAccepted)
	question := mustAppend(t, s, Draft{Kind: "question", Link: linkA, Task: task, State: StateWaitingAnswer, From: implementer, To: designer})
	reply := Draft{Kind: "answer", Link: linkA, Task: task, From: designer, To: implementer, ReplyTo: question.ID}
	for name, from := range map[string]Party{
		"designer": designer, "stranger": {ID: NewID(), Role: RoleDesigner}, "user": user,
	} {
		for _, in := range []string{"", other} {
			d := reply
			d.From, d.Task = from, in
			if _, err := s.Append(d, nil); !errors.Is(err, ErrRefused) {
				t.Errorf("%s, task %q: err = %v, want ErrRefused", name, in, err)
			}
		}
	}
	follow := Draft{Kind: "task", Link: linkA, Task: Self, State: StateSent, From: designer, To: implementer, ReplyTo: question.ID}
	if _, err := s.Append(follow, nil); !errors.Is(err, ErrRefused) {
		t.Errorf("new task as a reply: err = %v, want ErrRefused", err)
	}
	mustAppend(t, s, reply)
	if err := s.Ack(question.ID, designer.ID); err != nil { // a mark has no task
		t.Error(err)
	}
	thread, err := mustState(t, s).Thread(question.ID)
	if err != nil || len(thread) != 2 {
		t.Errorf("thread has %d records, %v; want 2", len(thread), err)
	}
}

// The proof that the old implementer is gone counts for the state under the lock.
func TestAssignASubmittedTask(t *testing.T) {
	s := newStore(t)
	second := Party{ID: NewID(), Name: "second", Role: RoleImplementer}
	for state, path := range map[TaskState][]TaskState{
		StateAccepted: {StateAccepted}, StateSubmitted: {StateAccepted, StateSubmitted},
		StateChangesRequested: {StateAccepted, StateSubmitted, StateChangesRequested},
	} {
		id := newTask(t, s, path...)
		task, _ := mustState(t, s).Task(id)
		for _, gone := range [][]string{nil, {designer.ID}, {implementer.ID}} {
			err := Assignment{Role: RoleImplementer, Gone: gone}.admitsImplementer(task, second)
			if ok := state == StateSubmitted && slices.Contains(gone, implementer.ID); ok != (err == nil) || err != nil && !errors.Is(err, ErrConflict) {
				t.Errorf("%s, gone %v: %v", state, gone, err)
			}
		}
		if _, err := s.Append(assign(id, linkB, second), nil); (err == nil) != (state == StateSubmitted) {
			t.Errorf("%s: %v", state, err)
		}
	}
}

// The link can be confirmed for new sessions between the look at it and the lock.
func TestAssignLooksAtTheLinkAgain(t *testing.T) {
	s := newStore(t)
	ends := LinkEnds{Server: "1-1", Designer: designer, Implementer: implementer}
	data, err := encode(ends)
	if err != nil {
		t.Fatal(err)
	}
	l := mustAppend(t, s, Draft{Kind: KindLink, Link: Self, From: user, Data: data})
	id := newTask(t, s, StateAccepted, StateInterrupted)
	st := mustState(t, s)
	task, _ := st.Task(id)
	a := Assignment{Task: id, Role: RoleImplementer, Link: l.ID, Server: "1-1"}
	if err := a.check(st, task, implementer); err != nil {
		t.Error(err)
	}
	if err := a.check(st, task, Party{ID: NewID(), Role: RoleImplementer}); !errors.Is(err, ErrConflict) {
		t.Errorf("err = %v, want ErrConflict", err)
	}
}
