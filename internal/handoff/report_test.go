package handoff

import (
	"errors"
	"slices"
	"sync"
	"testing"
)

// startedTask returns a store with a task that the implementer has accepted.
func startedTask(t *testing.T) (*Store, Link, DesignInput, Task) {
	t.Helper()
	s, l, in, task := sentDesign(t)
	task, err := accept(s, task.ID, l.Server, l.Implementer, in.Dir)
	if err != nil {
		t.Fatal(err)
	}
	return s, l, in, task
}

// enter puts a task into a state without the command for it.
func enter(t *testing.T, s *Store, l Link, task string, state TaskState, from, to Party) {
	t.Helper()
	mustAppend(t, s, Draft{Kind: "status", Link: l.ID, Task: task, State: state, From: from, To: to})
}

func TestProgress(t *testing.T) {
	s, l, in, task := sentDesign(t)
	const body = "파서 \n\n- tests\n- docs\n"
	report := func(by Party, body string) error {
		_, err := s.ReportProgress(task.ID, l.Server, by, body)
		return err
	}
	if err := report(l.Implementer, body); !errors.Is(err, ErrConflict) {
		t.Errorf("before the start: %v", err)
	}
	if _, err := accept(s, task.ID, l.Server, l.Implementer, in.Dir); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"", " \n ", "only a step", "\n\nonly a step\n"} {
		if err := report(l.Implementer, body); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: %v", body, err)
		}
	}
	for _, by := range []Party{l.Designer, user, {ID: NewID(), Role: RoleImplementer}} {
		if err := report(by, body); !errors.Is(err, ErrRefused) {
			t.Errorf("by %+v: %v", by, err)
		}
	}
	for _, body := range []string{"one\nall", body} {
		if err := report(l.Implementer, body); err != nil {
			t.Fatal(err)
		}
	}
	st := mustState(t, s)
	got := st.Progress(task.ID)
	if len(got) != 2 || got[1].Step != "파서" || got[1].Left != "- tests\n- docs" {
		t.Errorf("got %+v", got)
	}
	if now, _ := st.Task(task.ID); now.State != StateAccepted || now.Damaged || len(st.Unread(l.Designer.ID)) != 3 {
		t.Errorf("got %+v, %d unread", now, len(st.Unread(l.Designer.ID)))
	}
	// The rules hold for the log too, whoever wrote it.
	draft := Draft{Kind: KindTaskProgress, Link: l.ID, Task: task.ID, From: l.Designer, To: l.Implementer}
	if _, err := s.Append(draft, nil); !errors.Is(err, ErrRefused) {
		t.Errorf("written by the designer: %v", err)
	}
	draft.From, draft.To, draft.State = l.Implementer, l.Designer, StateSubmitted
	if _, err := s.Append(draft, nil); !errors.Is(err, ErrRefused) {
		t.Errorf("with a state: %v", err)
	}
	enter(t, s, l, task.ID, StateSubmitted, l.Implementer, l.Designer)
	if err := report(l.Implementer, body); !errors.Is(err, ErrConflict) {
		t.Errorf("after the result: %v", err)
	}
}

func TestQuestionsPauseOneTask(t *testing.T) {
	s, l, in, task := startedTask(t)
	in.Body = designBody("another", []string{"a"}, []string{"A"})
	v := mustSave(t, s, in)
	if _, err := s.ApproveDesign(v.ID, user, false); err != nil {
		t.Fatal(err)
	}
	other, _, err := s.SendDesign(v.ID, l.ID, l.Server, l.Designer, l.Implementer)
	if err == nil {
		other, err = accept(s, other.ID, l.Server, l.Implementer, in.Dir)
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AskQuestion(task.ID, l.Server, l.Implementer, " \n"); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty: %v", err)
	}
	for _, by := range []Party{l.Designer, user} {
		if _, _, err := s.AskQuestion(task.ID, l.Server, by, "?"); !errors.Is(err, ErrRefused) {
			t.Errorf("by the %s: %v", by.Role, err)
		}
	}

	// All of these are stored, whichever comes first and pauses the task.
	var wg sync.WaitGroup
	ids := make([]string, 6)
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			if ids[i], _, err = s.AskQuestion(task.ID, l.Server, l.Implementer, "왜?"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	st := mustState(t, s)
	got, _ := st.Task(task.ID)
	open := slices.Sorted(slices.Values(got.Open))
	if got.State != StateWaitingAnswer || got.Damaged || !slices.Equal(open, slices.Sorted(slices.Values(ids))) {
		t.Errorf("asked %v, got %+v", ids, got)
	}
	if q := st.Questions(task.ID); len(q) != len(ids) || q[0].Text != "왜?" || q[0].Answer != nil {
		t.Errorf("got %+v", q)
	}
	if got, _ := st.Task(other.ID); got.State != StateAccepted || len(got.Open) != 0 {
		t.Errorf("the other task: %+v", got)
	}
	enter(t, s, l, task.ID, StateInterrupted, l.Implementer, l.Designer)
	if _, _, err := s.AskQuestion(task.ID, l.Server, l.Implementer, "?"); !errors.Is(err, ErrConflict) {
		t.Errorf("interrupted: %v", err)
	}
}
