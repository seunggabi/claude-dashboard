package handoff

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"
)

// routes leads a new task to every state.
var routes = map[TaskState][]TaskState{
	StateSent:             {},
	StateAccepted:         {StateAccepted},
	StateRejected:         {StateRejected},
	StateWaitingAnswer:    {StateAccepted, StateWaitingAnswer},
	StateBlocked:          {StateAccepted, StateBlocked},
	StateSubmitted:        {StateAccepted, StateSubmitted},
	StateChangesRequested: {StateAccepted, StateSubmitted, StateChangesRequested},
	StateInterrupted:      {StateAccepted, StateInterrupted},
	StateCancelRequested:  {StateAccepted, StateCancelRequested},
	StateCancelled:        {StateCancelled},
	StateDone:             {StateAccepted, StateSubmitted, StateDone},
}

func newTask(t *testing.T, s *Store, path ...TaskState) string {
	t.Helper()
	r := mustAppend(t, s, Draft{Kind: "task", Link: linkA, Task: Self, State: StateSent, From: designer, To: implementer})
	if r.Task != r.ID {
		t.Fatalf("task ID %q, record ID %q", r.Task, r.ID)
	}
	before := StateSent
	for _, state := range path {
		d := move(r.ID, state)
		if !slices.Contains(transitions[before][state], RoleImplementer) {
			d.From, d.To = designer, implementer
		}
		mustAppend(t, s, d)
		before = state
	}
	return r.ID
}

// move is a state change by the implementer.
func move(task string, state TaskState) Draft {
	return Draft{Kind: "status", Link: linkA, Task: task, State: state, From: implementer, To: designer}
}

var user = Party{Role: RoleUser}

// assign is what the user does to give a task to another session.
func assign(task, link string, to Party) Draft {
	return Draft{Kind: KindAssign, Link: link, Task: task, From: user, To: to}
}

func TestAppendKeepsStateOnIllegalTransition(t *testing.T) {
	s := newStore(t)
	for _, from := range allStates {
		task := newTask(t, s, routes[from]...)
		for _, to := range allStates {
			if from.CanBecome(to) || to == StateSent {
				continue
			}
			if _, err := s.Append(move(task, to), nil); !errors.Is(err, ErrConflict) {
				t.Errorf("%s -> %s: err = %v, want ErrConflict", from, to, err)
			}
		}
		if got, _ := mustState(t, s).Task(task); got.State != from || len(got.Events) != len(routes[from])+1 {
			t.Errorf("%s became %s with %d events", from, got.State, len(got.Events))
		}
	}
	if _, err := s.Append(move(linkB, StateAccepted), nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown task: err = %v", err)
	}
}

func TestTaskHistory(t *testing.T) {
	s := newStore(t)
	task := newTask(t, s, StateAccepted)
	newTask(t, s) // its records must not show up
	note := mustAppend(t, s, Draft{Kind: KindMessage, Link: linkA, Task: task, From: designer, To: implementer, Body: "note"})
	if err := s.Ack(note.ID, implementer.ID); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, s, move(task, StateSubmitted))
	done := move(task, StateDone)
	done.From, done.To = designer, implementer
	mustAppend(t, s, done)

	got, ok := mustState(t, s).Task(task)
	if !ok || got.Damaged {
		t.Fatalf("task: %+v, %v", got, ok)
	}
	var lines []string
	for i, e := range got.Events {
		lines = append(lines, fmt.Sprintf("%s %s %s>%s", e.Kind, e.From.Role, e.Before, e.After))
		if e.Time.IsZero() || i > 0 && (e.Seq <= got.Events[i-1].Seq || e.Time.Before(got.Events[i-1].Time)) {
			t.Errorf("event %d is out of order or has no time: %+v", i, e)
		}
	}
	want := []string{
		"task designer >sent",
		"status implementer sent>accepted",
		"message designer accepted>accepted",
		"status implementer accepted>submitted",
		"status designer submitted>done",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("history:\n%q\nwant:\n%q", lines, want)
	}
}

func TestStateIsRestoredFromTheLog(t *testing.T) {
	s := newStore(t)
	want := map[string]TaskState{}
	for _, state := range allStates {
		want[newTask(t, s, routes[state]...)] = state
	}
	resumed := newTask(t, s, StateAccepted, StateInterrupted)
	other := Party{ID: NewID(), Name: "impl2", Role: RoleImplementer}
	mustAppend(t, s, assign(resumed, linkB, other))
	d := move(resumed, StateAccepted)
	d.From, d.Link = other, linkB
	mustAppend(t, s, d)
	want[resumed] = StateAccepted

	// Only the log goes to the new place: nothing else holds state.
	fresh := newStore(t)
	entries, err := os.ReadDir(s.path("log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, err := os.ReadFile(s.path("log", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fresh.path("log", e.Name()), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before, after := mustState(t, s), mustState(t, fresh)
	if !reflect.DeepEqual(before, after) {
		t.Error("the restored state differs")
	}
	if len(after.Tasks()) != len(want) {
		t.Errorf("%d tasks, want %d", len(after.Tasks()), len(want))
	}
	for _, task := range after.Tasks() {
		if task.State != want[task.ID] || task.Designer != designer {
			t.Errorf("task %+v, want %s", task, want[task.ID])
		}
		who, link := implementer, linkA
		if task.ID == resumed {
			who, link = other, linkB
		}
		if task.Assignee != who || task.Link != link {
			t.Errorf("assignee %+v on %s, want %+v on %s", task.Assignee, task.Link, who, link)
		}
	}
}

func TestFoldKeepsLastValidState(t *testing.T) {
	s := newStore(t)
	task := newTask(t, s, StateAccepted, StateSubmitted, StateDone)
	st := mustState(t, s)
	// done -> accepted, as a faulty program could have written it.
	bad := Record{V: Version, ID: NewID(), Seq: 5, Time: st.Records[0].Time, Draft: move(task, StateAccepted)}
	got, _ := fold(append(st.Records, bad), nil).Task(task)
	if got.State != StateDone || !got.Damaged {
		t.Errorf("state %s, damaged %v", got.State, got.Damaged)
	}
	// A stranger's record, put into the log by hand.
	open := newTask(t, s, StateAccepted)
	st = mustState(t, s)
	bad = Record{V: Version, ID: NewID(), Seq: 99, Time: st.Records[0].Time, Draft: move(open, StateSubmitted)}
	bad.From.ID = NewID()
	if got, _ := fold(append(st.Records, bad), nil).Task(open); got.State != StateAccepted || !got.Damaged {
		t.Errorf("a stranger made it %s, damaged %v", got.State, got.Damaged)
	}
	// A log that lost the start of the task.
	got, _ = fold(st.Records[1:2], nil).Task(task)
	if !got.Damaged || got.State != "" {
		t.Errorf("without a start: %+v", got)
	}
}

func TestDamagedRecordStopsItsTaskOnly(t *testing.T) {
	s := newStore(t)
	hurt := newTask(t, s, StateAccepted, StateSubmitted)
	fine := newTask(t, s, StateAccepted)
	events := mustState(t, s).tasks[hurt].Events
	corrupt(t, s, events[2].ID)
	got, _ := mustState(t, s).Task(hurt)
	if !got.Damaged || got.State != StateAccepted || !got.Events[2].Damaged || got.Events[2].ID != events[2].ID {
		t.Errorf("task: %+v", got)
	}
	if _, err := s.Append(move(hurt, StateBlocked), nil); !errors.Is(err, ErrDamaged) {
		t.Errorf("err = %v, want ErrDamaged", err)
	}
	mustAppend(t, s, move(fine, StateSubmitted))

	// Damage in the middle: the record after it tells the state.
	s2 := newStore(t)
	task := newTask(t, s2, StateAccepted, StateSubmitted)
	corrupt(t, s2, mustState(t, s2).tasks[task].Events[1].ID)
	if got, _ := mustState(t, s2).Task(task); got.State != StateSubmitted || !got.Damaged {
		t.Errorf("task: %+v", got)
	}
}

func TestThread(t *testing.T) {
	s := newStore(t)
	say := func(from, to Party, replyTo, body string) Record {
		return mustAppend(t, s, Draft{Kind: KindMessage, Link: linkA, From: from, To: to, ReplyTo: replyTo, Body: body})
	}
	root := say(designer, implementer, "", "root")
	q1 := say(implementer, designer, root.ID, "q1")
	say(designer, implementer, "", "unrelated")
	q2 := say(implementer, designer, root.ID, "q2")
	say(designer, implementer, q2.ID, "a2")
	say(designer, implementer, q1.ID, "a1")
	if err := s.Ack(q1.ID, designer.ID); err != nil {
		t.Fatal(err)
	}
	thread, err := mustState(t, s).Thread(root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := bodies(thread); !slices.Equal(got, []string{"root", "q1", "q2", "a2", "a1"}) {
		t.Errorf("thread = %q", got)
	}
	if _, err := mustState(t, s).Thread(linkB); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown record: err = %v", err)
	}
	for _, link := range []string{linkB, "", Self} {
		d := message("x")
		d.Link, d.ReplyTo = link, root.ID
		if _, err := s.Append(d, nil); !errors.Is(err, ErrRefused) {
			t.Errorf("reply from link %q: err = %v, want ErrRefused", link, err)
		}
	}
	d := message("x")
	d.ReplyTo = NewID()
	if _, err := s.Append(d, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("reply to nothing: err = %v", err)
	}
	corrupt(t, s, q1.ID)
	d.ReplyTo = q1.ID
	if _, err := s.Append(d, nil); !errors.Is(err, ErrDamaged) {
		t.Errorf("reply to a damaged record: err = %v", err)
	}
}
