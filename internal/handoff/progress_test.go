package handoff

import (
	"slices"
	"testing"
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
			if got := st.Waiting(p.ID); (len(got) == 1 && got[0].ID == task.ID) != want || len(got) > 1 {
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
	if _, err := s.CloseLink(l.ID, user); err != nil {
		t.Fatal(err)
	}
	want("closed", false, false)
}

func TestWaitingLeavesDamagedTasksOut(t *testing.T) {
	s, l, _, task := sentDesign(t)
	note := mustAppend(t, s, Draft{Kind: KindMessage, Link: l.ID, Task: task.ID, From: l.Designer, To: l.Implementer})
	if got := mustState(t, s).Waiting(l.Implementer.ID); !slices.ContainsFunc(got, func(w Task) bool { return w.ID == task.ID }) {
		t.Fatalf("got %+v", got)
	}
	corrupt(t, s, note.ID)
	if got := mustState(t, s).Waiting(l.Implementer.ID); len(got) != 0 {
		t.Errorf("got %+v", got)
	}
}
