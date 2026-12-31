package handoff

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// sentDesign returns a store with a task that was sent and not accepted yet.
func sentDesign(t *testing.T) (*Store, Link, DesignInput, Task) {
	t.Helper()
	s, l, in, v := approvedDesign(t)
	task, _, err := s.SendDesign(v.ID, l.ID, l.Server, l.Designer, l.Implementer)
	if err != nil {
		t.Fatal(err)
	}
	return s, l, in, task
}

// accept starts a task in the checkout dir.
func accept(s *Store, task, server string, by Party, dir string) (Task, error) {
	return s.AcceptTask(context.Background(), AcceptInput{Task: task, Server: server, By: by, Dir: dir})
}

func TestWaiting(t *testing.T) {
	s, l, _, task := sentDesign(t)
	other := testEnds()
	other.Implementer.ID = NewID()
	l2, _, err := s.CreateLink(user, other)
	if err != nil {
		t.Fatal(err)
	}
	want := func(when string, first, second bool) {
		t.Helper()
		st := mustState(t, s)
		for p, want := range map[Party]bool{l.Implementer: first, l2.Implementer: second, l.Designer: false, user: false} {
			if got, stuck := st.Waiting(p.ID); len(stuck) > 0 || (len(got) == 1 && got[0].ID == task.ID) != want || len(got) > 1 {
				t.Errorf("%s: %s %s waits for %+v", when, p.Role, p.ID, got)
			}
		}
	}
	to := func(state TaskState, l Link) {
		t.Helper()
		mustAppend(t, s, Draft{Kind: "status", Link: l.ID, Task: task.ID, State: state, From: l.Implementer, To: l.Designer})
	}
	want("sent", true, false)
	to(StateAccepted, l)
	want("accepted", false, false)
	to(StateInterrupted, l)
	want("interrupted by itself", false, false)
	mustAppend(t, s, assign(task.ID, l2.ID, l2.Implementer))
	want("assigned to another one", false, true)
	to(StateAccepted, l2)
	want("accepted by that one", false, false)
	to(StateInterrupted, l2)
	want("interrupted again", false, false)
	mustAppend(t, s, assign(task.ID, l.ID, l.Implementer))
	want("given back", true, false)
	if _, err := s.CloseLink(l.ID, l.Server, user); err != nil {
		t.Fatal(err)
	}
	want("closed", false, false)
}

func TestWaitingLeavesDamagedTasksOut(t *testing.T) {
	s, l, _, task := sentDesign(t)
	note := mustAppend(t, s, Draft{Kind: KindMessage, Link: l.ID, Task: task.ID, From: l.Designer, To: l.Implementer})
	if got, _ := mustState(t, s).Waiting(l.Implementer.ID); !slices.ContainsFunc(got, func(w Task) bool { return w.ID == task.ID }) {
		t.Fatalf("got %+v", got)
	}
	corrupt(t, s, note.ID)
	if got, stuck := mustState(t, s).Waiting(l.Implementer.ID); len(got)+len(stuck) != 0 {
		t.Errorf("got %+v", got)
	}
}

func TestAcceptedOnce(t *testing.T) {
	s, l, in, task := sentDesign(t)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = accept(s, task.ID, l.Server, l.Implementer, in.Dir)
		}()
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		if err == nil {
			won++
		} else if !errors.Is(err, ErrConflict) {
			t.Error(err)
		}
	}
	got, _ := mustState(t, s).Task(task.ID)
	if won != 1 || got.State != StateAccepted || len(got.Events) != 2 {
		t.Errorf("%d started, %+v", won, got)
	}
}

func TestRenamedStartIsNotRepeated(t *testing.T) {
	s, l, in, task := sentDesign(t)
	started, err := accept(s, task.ID, l.Server, l.Implementer, in.Dir)
	if err != nil {
		t.Fatal(err)
	}
	// A later record that changes no state does not say that there was no start.
	mustAppend(t, s, Draft{Kind: KindMessage, Link: l.ID, Task: task.ID, From: l.Implementer, To: l.Designer})
	name := logFile(t, s, started.Events[1].ID)
	if err := os.Rename(name, name+".bak"); err != nil {
		t.Fatal(err)
	}
	if got, _ := mustState(t, s).Task(task.ID); got.State != StateSent {
		t.Fatalf("got %+v", got)
	}
	if _, err := accept(s, task.ID, l.Server, l.Implementer, in.Dir); !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), task.ID) {
		t.Errorf("started twice: %v", err)
	}
	if got, stuck := mustState(t, s).Waiting(l.Implementer.ID); len(got) != 0 || len(stuck) != 1 || !strings.Contains(stuck[0].Error(), filepath.Base(name)+".bak") {
		t.Errorf("got %+v, %v", got, stuck)
	}
}

func TestAcceptAgainstCancel(t *testing.T) {
	s, l, in, v := approvedDesign(t)
	results := map[TaskState]int{}
	for i := range 12 {
		task, _, err := s.SendDesign(v.ID, l.ID, l.Server, l.Designer, l.Implementer)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var accepted, cancelled error
		wg.Add(2)
		go func() { defer wg.Done(); _, accepted = accept(s, task.ID, l.Server, l.Implementer, in.Dir) }()
		go func() {
			defer wg.Done()
			// Accepting asks git first: without a delay the cancel always wins.
			time.Sleep(time.Duration(i) * 30 * time.Millisecond)
			_, cancelled = s.CancelSent(task.ID, l.Server, l.Designer)
		}()
		wg.Wait()
		got, _ := mustState(t, s).Task(task.ID)
		results[got.State]++
		switch {
		case accepted == nil && got.State == StateAccepted && errors.Is(cancelled, ErrConflict):
			// Make room for the next round.
			for _, state := range []TaskState{StateInterrupted, StateCancelled} {
				from, to := l.Designer, l.Implementer
				mustAppend(t, s, Draft{Kind: "status", Link: l.ID, Task: task.ID, State: state, From: from, To: to})
			}
		case cancelled == nil && got.State == StateCancelled && errors.Is(accepted, ErrConflict):
		default:
			t.Fatalf("accept: %v, cancel: %v, %+v", accepted, cancelled, got)
		}
		if len(got.Events) != 2 {
			t.Errorf("events: %+v", got.Events)
		}
	}
	t.Log(results)
}

func TestWhoMayAccept(t *testing.T) {
	s, l, in, task := sentDesign(t)
	refused := func(name string, want error, id, server string, by Party) {
		t.Helper()
		if _, err := accept(s, id, server, by, in.Dir); !errors.Is(err, want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	stranger := Party{ID: NewID(), Role: RoleImplementer}
	asDesigner := l.Implementer
	asDesigner.Role = RoleDesigner
	refused("designer", ErrRefused, task.ID, l.Server, l.Designer)
	refused("user", ErrRefused, task.ID, l.Server, user)
	refused("another session", ErrRefused, task.ID, l.Server, stranger)
	refused("wrong role", ErrRefused, task.ID, l.Server, asDesigner)
	refused("no session", ErrRefused, task.ID, l.Server, Party{Role: RoleImplementer})
	refused("another server", ErrRefused, task.ID, "other", l.Implementer)
	refused("unknown", ErrNotFound, NewID(), l.Server, l.Implementer)
	if _, err := s.PauseLink(l.ID, l.Designer); err != nil {
		t.Fatal(err)
	}
	refused("paused", ErrRefused, task.ID, l.Server, l.Implementer)
	if _, err := s.ResumeLink(l.ID, l.Designer); err != nil {
		t.Fatal(err)
	}
	if got, _ := mustState(t, s).Task(task.ID); got.State != StateSent || len(got.Events) != 1 {
		t.Fatalf("a refused request changed the task: %+v", got)
	}

	if _, err := accept(s, task.ID, l.Server, l.Implementer, in.Dir); err != nil {
		t.Fatal(err)
	}
	// The table allows blocked -> accepted, but that is no new start.
	step := func(state TaskState) {
		t.Helper()
		mustAppend(t, s, Draft{Kind: "status", Link: l.ID, Task: task.ID, State: state, From: l.Implementer, To: l.Designer})
	}
	step(StateBlocked)
	refused("blocked", ErrConflict, task.ID, l.Server, l.Implementer)
	step(StateInterrupted)
	if got, err := accept(s, task.ID, l.Server, l.Implementer, in.Dir); err != nil || got.State != StateAccepted {
		t.Errorf("after an interruption: %+v, %v", got, err)
	}
}

// What changes while git is asked counts too: the lock decides.
func TestAcceptIsDecidedUnderTheLock(t *testing.T) {
	s, l, _, task := sentDesign(t)
	draft := Draft{Kind: KindTaskAccept, Task: task.ID, State: StateAccepted, From: l.Implementer}
	_, _, err := s.sendTask(draft, l.Server, taskSend{data: func() ([]byte, error) {
		_, err := s.PauseLink(l.ID, user)
		return nil, err
	}})
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "paused") {
		t.Errorf("paused meanwhile: %v", err)
	}
	if _, err := s.ResumeLink(l.ID, user); err != nil {
		t.Fatal(err)
	}
	_, _, err = s.sendTask(draft, l.Server, taskSend{data: func() ([]byte, error) {
		_, err := s.CancelSent(task.ID, l.Server, l.Designer)
		return nil, err
	}})
	if !errors.Is(err, ErrConflict) {
		t.Errorf("cancelled meanwhile: %v", err)
	}
}

func TestAcceptNeedsAUsableDesign(t *testing.T) {
	s, l, in, task := sentDesign(t)
	version, err := mustState(t, s).TaskVersion(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	corrupt(t, s, version)
	if _, err := accept(s, task.ID, l.Server, l.Implementer, in.Dir); !errors.Is(err, ErrDamaged) {
		t.Errorf("got %v", err)
	}
	corrupt(t, s, task.ID)
	if _, err := accept(s, task.ID, l.Server, l.Implementer, in.Dir); !errors.Is(err, ErrDamaged) {
		t.Errorf("got %v", err)
	}
}

func TestRejectTask(t *testing.T) {
	s, l, in, task := sentDesign(t)
	const reason = "이미 있음 \x1b[1m\n"
	for name, tc := range map[string]struct {
		by     Party
		reason string
		want   error
	}{
		"no reason": {l.Implementer, " \n", ErrInvalid},
		"not UTF-8": {l.Implementer, "\xff", ErrInvalid},
		"too large": {l.Implementer, strings.Repeat("x", MaxBody+1), ErrTooLarge},
		"designer":  {l.Designer, reason, ErrRefused},
		"user":      {user, reason, ErrRefused},
	} {
		if _, err := s.RejectTask(task.ID, l.Server, tc.by, tc.reason); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got, err := s.RejectTask(task.ID, l.Server, l.Implementer, reason); err != nil || got.State != StateRejected {
		t.Fatalf("got %+v, %v", got, err)
	}
	st := mustState(t, s)
	if got := st.Unread(l.Designer.ID); len(got) != 1 || got[0].Body != reason || got[0].Task != task.ID || st.Rejection(task.ID) != reason {
		t.Errorf("the designer got %+v", got)
	}
	if left, stuck := st.Waiting(l.Implementer.ID); len(st.Unread(l.Implementer.ID))+len(left)+len(stuck) != 0 {
		t.Error("the implementer still has the task")
	}
	if _, err := s.RejectTask(task.ID, l.Server, l.Implementer, reason); !errors.Is(err, ErrConflict) {
		t.Errorf("rejected twice: %v", err)
	}
	if _, err := accept(s, task.ID, l.Server, l.Implementer, in.Dir); !errors.Is(err, ErrConflict) {
		t.Errorf("accepted after a rejection: %v", err)
	}

	version, err := st.TaskVersion(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	next, made, err := s.SendDesign(version, l.ID, l.Server, l.Designer, l.Implementer)
	if err != nil || !made || mustState(t, s).Rejection(next.ID) != "" {
		t.Fatalf("sent again: %+v, %v, %v", next, made, err)
	}
	if _, err := accept(s, next.ID, l.Server, l.Implementer, in.Dir); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RejectTask(next.ID, l.Server, l.Implementer, reason); !errors.Is(err, ErrConflict) {
		t.Errorf("rejected after the start: %v", err)
	}
}

// The record that sent a task is handled once the task is accepted. It stays in
// the history, and is new for whoever gets the task next.
func TestAcceptedTaskIsNotUnread(t *testing.T) {
	s, l, in, task := sentDesign(t)
	if n := len(mustState(t, s).Unread(l.Implementer.ID)); n != 1 {
		t.Fatalf("%d unread", n)
	}
	if _, err := accept(s, task.ID, l.Server, l.Implementer, in.Dir); err != nil {
		t.Fatal(err)
	}
	note := mustAppend(t, s, Draft{Kind: KindMessage, Link: l.ID, Task: task.ID, From: l.Designer, To: l.Implementer})
	st := mustState(t, s)
	if got := st.Unread(l.Implementer.ID); len(got) != 1 || got[0].ID != note.ID {
		t.Errorf("got %+v", got)
	}
	if thread, err := st.Thread(task.ID); err != nil || len(thread) == 0 || thread[0].ID != task.ID || st.Read(task.ID) {
		t.Errorf("got %+v, %v", thread, err)
	}
	page, err := s.List(Query{To: l.Implementer.ID})
	if err != nil || len(page.Records) != 2 {
		t.Errorf("the history has %+v, %v", page.Records, err)
	}
}
