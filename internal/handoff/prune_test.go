package handoff

import (
	"errors"
	"os"
	"slices"
	"testing"
	"time"
)

func planIDs(p Plan) []string {
	ids := []string{}
	for _, r := range p.Records {
		ids = append(ids, r.ID)
	}
	return ids
}

func mustPlan(t *testing.T, s *Store, before time.Time) Plan {
	t.Helper()
	plan, err := s.PrunePlan(before)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestPruneRemovesExactlyThePlan(t *testing.T) {
	s := newStore(t)
	keep := map[string]bool{}
	add := func(kept bool, d Draft) Record {
		t.Helper()
		r := mustAppend(t, s, d)
		keep[r.ID] = kept
		return r
	}
	for _, state := range allStates { // tasks in every state
		task := newTask(t, s, routes[state]...)
		note := add(!state.Final(), Draft{Kind: KindMessage, Link: linkA, Task: task, From: designer, To: implementer})
		if err := s.Ack(note.ID, implementer.ID); err != nil {
			t.Fatal(err)
		}
		for _, r := range mustState(t, s).Records {
			if r.Task == task || r.ReplyTo == note.ID {
				keep[r.ID] = !state.Final()
			}
		}
	}
	link := add(true, Draft{Kind: "link", Link: Self, From: designer})
	add(true, message("unread"))
	add(false, Draft{Kind: KindMessage, From: designer, Body: "for nobody"})
	add(false, Draft{Kind: KindMessage, Link: link.ID, From: designer, ReplyTo: link.ID, Body: "answers a link record"})
	read := add(false, message("read"))
	question := add(true, message("read, but with an unread answer"))
	for _, r := range []Record{read, question} {
		if err := s.Ack(r.ID, implementer.ID); err != nil {
			t.Fatal(err)
		}
	}
	st := mustState(t, s)
	for _, r := range st.Records {
		if r.Kind == KindRead && (r.ReplyTo == read.ID || r.ReplyTo == question.ID) {
			keep[r.ID] = r.ReplyTo == question.ID
		}
	}
	add(true, Draft{Kind: KindMessage, Link: linkA, From: implementer, To: designer, ReplyTo: question.ID})
	st = mustState(t, s)
	last := st.Records[len(st.Records)-1].Seq

	if plan := mustPlan(t, s, st.Records[0].Time); len(plan.Records) != 0 {
		t.Errorf("nothing is old enough, but the plan has %d records", len(plan.Records))
	}
	plan := mustPlan(t, s, time.Now().Add(time.Hour))
	if !slices.EqualFunc(mustState(t, s).Records, st.Records, func(a, b Record) bool { return a.ID == b.ID }) {
		t.Error("the preview changed the log")
	}
	var want, left []string
	for _, r := range st.Records {
		if keep[r.ID] {
			left = append(left, r.ID)
		} else {
			want = append(want, r.ID)
		}
	}
	if got := planIDs(plan); !slices.Equal(got, want) || len(want) == 0 {
		t.Fatalf("plan  %v\nwant %v", got, want)
	}
	if err := s.Prune(plan); err != nil {
		t.Fatal(err)
	}
	after := mustState(t, s)
	if got := planIDs(Plan{Records: after.Records}); !slices.Equal(got, left) {
		t.Errorf("left %v\nwant %v", got, left)
	}
	if n := len(dirNames(t, s.path("log"))); n != len(left) {
		t.Errorf("%d files, want %d", n, len(left))
	}
	for _, task := range after.Tasks() {
		if task.Damaged || task.State.Final() {
			t.Errorf("task left as %+v", task)
		}
	}
	if r := mustAppend(t, s, message("next")); r.Seq != last+1 {
		t.Errorf("sequence %d, want %d", r.Seq, last+1)
	}
}

func TestPruneKeepsTaskWithNewRecord(t *testing.T) {
	s := newStore(t)
	task := newTask(t, s, StateRejected)
	cutoff := time.Now()
	time.Sleep(time.Millisecond)
	if got := len(mustPlan(t, s, cutoff).Records); got != 2 {
		t.Fatalf("plan has %d records, want 2", got)
	}
	mustAppend(t, s, Draft{Kind: KindMessage, Link: linkA, Task: task, From: designer, To: implementer})
	if got := len(mustPlan(t, s, cutoff).Records); got != 0 {
		t.Errorf("plan has %d records of a task that is still used", got)
	}
}

func TestPruneRefusesAnOldPlan(t *testing.T) {
	s := newStore(t)
	mustAppend(t, s, Draft{Kind: KindMessage, From: designer})
	future := time.Now().Add(time.Hour)
	plan := mustPlan(t, s, future)
	mustAppend(t, s, Draft{Kind: KindMessage, From: designer})
	if err := s.Prune(plan); !errors.Is(err, ErrConflict) {
		t.Errorf("err = %v, want ErrConflict", err)
	}
	if n := len(mustState(t, s).Records); n != 2 {
		t.Errorf("%d records, want 2", n)
	}
	if err := s.Prune(mustPlan(t, s, future)); err != nil {
		t.Fatal(err)
	}
}

func TestSequenceIsNotReusedAfterPrune(t *testing.T) {
	s := newStore(t)
	for want := uint64(1); want <= 6; want += 2 {
		for i := range uint64(2) {
			if r := mustAppend(t, s, Draft{Kind: KindMessage, From: designer}); r.Seq != want+i {
				t.Fatalf("sequence %d, want %d", r.Seq, want+i)
			}
		}
		if err := s.Prune(mustPlan(t, s, time.Now().Add(time.Hour))); err != nil {
			t.Fatal(err)
		}
		if n := len(dirNames(t, s.path("log"))); n != 0 {
			t.Fatalf("%d files left", n)
		}
	}
	if err := os.WriteFile(s.path("seq"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(message("x"), nil); !errors.Is(err, ErrDamaged) {
		t.Errorf("unreadable sequence: err = %v, want ErrDamaged", err)
	}
}

func TestPruneKeepsDamagedTask(t *testing.T) {
	s := newStore(t)
	task := newTask(t, s, StateAccepted, StateSubmitted, StateDone)
	corrupt(t, s, mustState(t, s).tasks[task].Events[1].ID)
	if plan := mustPlan(t, s, time.Now().Add(time.Hour)); len(plan.Records) != 0 {
		t.Errorf("plan = %v", planIDs(plan))
	}
}

// A prune that dies half-way must not bring back a finished task as one in
// progress.
func TestKilledPruneIsFinishedLater(t *testing.T) {
	s := newStore(t)
	done := newTask(t, s, StateAccepted, StateSubmitted, StateDone)
	open := newTask(t, s, StateAccepted)
	files := dirNames(t, s.path("log"))
	startHelper(t, "hang-prune", s).kill()
	// As if it had removed the newest record already.
	if err := os.Remove(s.path("log", files[3])); err != nil {
		t.Fatal(err)
	}
	st := mustState(t, s)
	if _, ok := st.Task(done); ok || len(st.Records) != 2 {
		t.Errorf("a reader sees %d records, want only the open task", len(st.Records))
	}
	mustAppend(t, s, move(open, StateSubmitted))
	if n := len(dirNames(t, s.path("log"))); n != 3 {
		t.Errorf("%d files, want 3", n)
	}
	if _, err := os.Lstat(s.path("pruning")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("pruning is still there: %v", err)
	}
}

func TestPruneListCannotLeaveTheLog(t *testing.T) {
	s := newStore(t)
	if err := os.WriteFile(s.path("pruning"), []byte(`["../project.json"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(message("x"), nil); !errors.Is(err, ErrDamaged) {
		t.Errorf("err = %v, want ErrDamaged", err)
	}
	if on, err := s.Enabled(); !on || err != nil {
		t.Errorf("project.json is gone: %v, %v", on, err)
	}
}

func TestPruneWhileReading(t *testing.T) {
	s := newStore(t)
	stop := make(chan struct{})
	failed := make(chan string, 1)
	go func() {
		defer close(failed)
		for {
			select {
			case <-stop:
				return
			default:
			}
			st, err := s.State()
			if err != nil || len(st.Damaged) > 0 {
				failed <- "a reader failed"
				return
			}
			for _, task := range st.Tasks() {
				if task.Damaged {
					failed <- "a reader saw half a task"
					return
				}
			}
		}
	}()
	for range 10 {
		newTask(t, s, StateAccepted, StateSubmitted, StateDone)
		if err := s.Prune(mustPlan(t, s, time.Now().Add(time.Hour))); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	if msg, ok := <-failed; ok {
		t.Error(msg)
	}
}

func TestPruneKeepsReadMarkOfKeptRecord(t *testing.T) {
	s := newStore(t)
	r := mustAppend(t, s, Draft{Kind: "design", Link: linkA, From: designer, To: implementer})
	if err := s.Ack(r.ID, implementer.ID); err != nil {
		t.Fatal(err)
	}
	if plan := mustPlan(t, s, time.Now().Add(time.Hour)); len(plan.Records) != 0 {
		t.Errorf("plan = %v, want nothing", planIDs(plan))
	}
}
