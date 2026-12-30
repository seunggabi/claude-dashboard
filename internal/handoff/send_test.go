package handoff

import (
	"errors"
	"os"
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

// A renamed task record has no usable name, but its sequence still counts.
func TestRenamedTaskMayHaveBeenThisVersion(t *testing.T) {
	s, l, in, v := approvedDesign(t)
	send := func(v DesignVersion) (Task, error) {
		task, _, err := s.SendDesign(v.ID, l.ID, l.Server, l.Designer, l.Implementer)
		return task, err
	}
	// Neither a renamed record before the version nor a damaged one that is no
	// task stands in the way.
	early := mustSave(t, s, in)
	in.Previous = v.ID
	later := mustSave(t, s, in)
	if _, err := s.ApproveDesign(later.ID, user, false); err != nil {
		t.Fatal(err)
	}
	path := logFile(t, s, early.ID)
	if err := os.Rename(path, path+".bak"); err != nil {
		t.Fatal(err)
	}
	r := mustAppend(t, s, message("m"))
	corrupt(t, s, r.ID)
	task, err := send(later)
	if err != nil {
		t.Fatal(err)
	}

	path = logFile(t, s, task.ID)
	if err := os.Rename(path, path+".bak"); err != nil {
		t.Fatal(err)
	}
	if _, err := send(later); !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), task.ID) || !strings.Contains(err.Error(), "new design") {
		t.Errorf("got %v", err)
	}
	in.Previous = ""
	next := mustSave(t, s, in)
	if _, err := s.ApproveDesign(next.ID, user, false); err != nil {
		t.Fatal(err)
	}
	if _, err := send(next); err != nil {
		t.Errorf("a new design: %v", err)
	}
}

func TestResendOverANewLink(t *testing.T) {
	s, l, _, v := approvedDesign(t)
	old, _, err := s.SendDesign(v.ID, l.ID, l.Server, l.Designer, l.Implementer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CloseLink(l.ID, user); err != nil {
		t.Fatal(err)
	}
	l2 := mustLink(t, s)
	if l2.ID == l.ID {
		t.Fatal("the closed link came back")
	}
	if _, _, err := s.SendDesign(v.ID, l2.ID, l2.Server, l2.Designer, l2.Implementer); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "task cancel "+old.ID) {
		t.Errorf("got %v", err)
	}
	if _, err := s.CancelSent(old.ID, l2.Server, user); err != nil {
		t.Fatal(err)
	}
	task, made, err := s.SendDesign(v.ID, l2.ID, l2.Server, l2.Designer, l2.Implementer)
	if err != nil || !made || task.Link != l2.ID {
		t.Fatalf("got %+v, %v, %v", task, made, err)
	}
	// An accepted task cannot be taken back, so that is not offered.
	mustAppend(t, s, Draft{Kind: "task.accept", Link: l2.ID, Task: task.ID, State: StateAccepted, From: l2.Implementer, To: l2.Designer})
	if _, err := s.CloseLink(l2.ID, user); err != nil {
		t.Fatal(err)
	}
	l3 := mustLink(t, s)
	if _, _, err := s.SendDesign(v.ID, l3.ID, l3.Server, l3.Designer, l3.Implementer); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "accepted") || strings.Contains(err.Error(), "task cancel") {
		t.Errorf("got %v", err)
	}
}

// Processes that send one version race with processes that take it back: there is
// never more than one task at a time, and each is cancelled once.
func TestSendAgainstCancel(t *testing.T) {
	s, l, _, v := approvedDesign(t)
	all := []process{
		startHelper(t, "send-design", s, v.ID, "5"), startHelper(t, "send-design", s, v.ID, "5"),
		startHelper(t, "cancel-tasks", s, "10"), startHelper(t, "cancel-tasks", s, "10"),
	}
	for _, p := range all {
		p.start()
	}
	for _, p := range all {
		if err := p.cmd.Wait(); err != nil {
			t.Errorf("%v: %s", err, p.stderr)
		}
	}
	st := mustState(t, s)
	open, sent := "", 0
	for _, r := range st.Records {
		switch r.Kind {
		case KindTask:
			if open != "" {
				t.Errorf("task %s was sent while %s was open", r.ID, open)
			}
			open = r.ID
			sent++
		case KindTaskCancel:
			if r.Task != open {
				t.Errorf("task %s was cancelled while %q was open", r.Task, open)
			}
			open = ""
		}
	}
	if sent != 10 || open != "" || len(st.Unread(l.Implementer.ID)) != 0 {
		t.Errorf("%d tasks sent, %q is open", sent, open)
	}
}
