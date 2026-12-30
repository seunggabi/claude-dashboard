package handoff

import (
	"errors"
	"strings"
	"sync"
	"testing"
)

// approvedDesign returns a store with a link and a design that may be sent.
func approvedDesign(t *testing.T) (*Store, Link, DesignInput, DesignVersion) {
	t.Helper()
	s, dir := designStore(t)
	in := DesignInput{From: designer, Dir: dir, Body: designBody("g", []string{"a"}, []string{"A"})}
	v := mustSave(t, s, in)
	if _, err := s.ApproveDesign(v.ID, user, false); err != nil {
		t.Fatal(err)
	}
	return s, mustLink(t, s), in, v
}

func TestSendDesign(t *testing.T) {
	s, l, in, v := approvedDesign(t)
	from, to := l.Designer, l.Implementer
	in.Previous = v.ID
	draft := mustSave(t, s, in)
	for name, tc := range map[string]struct {
		version, link, server string
		from, to              Party
		want                  error
	}{
		"not approved":  {draft.ID, l.ID, l.Server, from, to, ErrRefused},
		"unknown":       {NewID(), l.ID, l.Server, from, to, ErrNotFound},
		"no link":       {v.ID, NewID(), l.Server, from, to, ErrNotFound},
		"other server":  {v.ID, l.ID, "other", from, to, ErrRefused},
		"other session": {v.ID, l.ID, l.Server, from, Party{ID: NewID(), Role: RoleImplementer}, ErrRefused},
		"wrong way":     {v.ID, l.ID, l.Server, to, from, ErrRefused},
		"user":          {v.ID, l.ID, l.Server, user, to, ErrRefused},
	} {
		if _, _, err := s.SendDesign(tc.version, tc.link, tc.server, tc.from, tc.to); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := len(mustState(t, s).Tasks()); n != 0 {
		t.Fatalf("%d tasks", n)
	}

	// Many at once make one task.
	var wg sync.WaitGroup
	sent := make([]Task, 6)
	made := make([]bool, len(sent))
	for i := range sent {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			if sent[i], made[i], err = s.SendDesign(v.ID, l.ID, l.Server, from, to); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	count := 0
	for i := range sent {
		if made[i] {
			count++
		}
		if sent[i].ID != sent[0].ID || sent[i].State != StateSent {
			t.Errorf("got %+v", sent[i])
		}
	}
	st := mustState(t, s)
	if count != 1 || len(st.Tasks()) != 1 || len(st.Unread(to.ID)) != 1 {
		t.Errorf("%d made, %d tasks", count, len(st.Tasks()))
	}
	if id, err := st.TaskVersion(sent[0].ID); err != nil || id != v.ID {
		t.Errorf("version %s, %v", id, err)
	}

	other := testEnds()
	other.Implementer.ID = NewID()
	l2, _, err := s.CreateLink(user, other)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SendDesign(v.ID, l2.ID, l2.Server, l2.Designer, l2.Implementer); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), sent[0].ID) {
		t.Errorf("to another implementer: %v", err)
	}
}

func TestCancelSentTask(t *testing.T) {
	s, l, _, v := approvedDesign(t)
	send := func() Task {
		t.Helper()
		task, made, err := s.SendDesign(v.ID, l.ID, l.Server, l.Designer, l.Implementer)
		if err != nil || !made {
			t.Fatalf("%v, %v", made, err)
		}
		return task
	}
	for _, by := range []Party{l.Designer, user} {
		task := send()
		if _, err := s.CancelSent(task.ID, l.Server, l.Implementer); !errors.Is(err, ErrRefused) {
			t.Errorf("the implementer cancelled: %v", err)
		}
		for range 2 { // the second changes nothing
			if got, err := s.CancelSent(task.ID, l.Server, by); err != nil || got.State != StateCancelled || len(got.Events) != 2 {
				t.Errorf("got %+v, %v", got, err)
			}
		}
		if got := mustState(t, s).Unread(l.Implementer.ID); len(got) != 0 {
			t.Errorf("the inbox holds %+v", got)
		}
	}
	task := send()
	if _, err := s.PauseLink(l.ID, user); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CancelSent(task.ID, l.Server, l.Designer); !errors.Is(err, ErrRefused) {
		t.Errorf("the designer cancelled over a paused link: %v", err)
	}
	if _, err := s.ResumeLink(l.ID, user); err != nil {
		t.Fatal(err)
	}
	accept := Draft{Kind: "task.accept", Link: l.ID, Task: task.ID, State: StateAccepted, From: l.Implementer, To: l.Designer}
	mustAppend(t, s, accept)
	if _, err := s.CancelSent(task.ID, l.Server, user); !errors.Is(err, ErrConflict) {
		t.Errorf("an accepted task: %v", err)
	}
	accept.State = StateInterrupted
	mustAppend(t, s, accept)
	if _, err := s.CancelSent(task.ID, l.Server, user); !errors.Is(err, ErrConflict) {
		t.Errorf("an interrupted task: %v", err)
	}
	if _, err := s.CancelSent(NewID(), l.Server, user); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown task: %v", err)
	}
}

func TestDamagedTaskMayHaveBeenThisVersion(t *testing.T) {
	s, l, in, v := approvedDesign(t)
	task, _, err := s.SendDesign(v.ID, l.ID, l.Server, l.Designer, l.Implementer)
	if err != nil {
		t.Fatal(err)
	}
	corrupt(t, s, task.ID)
	if _, _, err := s.SendDesign(v.ID, l.ID, l.Server, l.Designer, l.Implementer); !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), task.ID) {
		t.Errorf("got %v", err)
	}
	in.Previous = v.ID
	v2 := mustSave(t, s, in)
	if _, err := s.ApproveDesign(v2.ID, user, false); err != nil {
		t.Fatal(err)
	}
	if _, made, err := s.SendDesign(v2.ID, l.ID, l.Server, l.Designer, l.Implementer); err != nil || !made {
		t.Errorf("a newer version: %v, %v", made, err)
	}
}
