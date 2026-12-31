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

func TestAnswersLetTheTaskGoOn(t *testing.T) {
	s, l, in, task := startedTask(t)
	ask := func() string {
		t.Helper()
		id, _, err := s.AskQuestion(task.ID, l.Server, l.Implementer, "?")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	answer := func(question string, by Party) (Task, error) {
		return s.AnswerQuestion(question, l.Server, by, "답\n")
	}
	want := func(when string, state TaskState, open int) {
		t.Helper()
		if got, _ := mustState(t, s).Task(task.ID); got.State != state || len(got.Open) != open || got.Damaged {
			t.Errorf("%s: %+v", when, got)
		}
	}
	one, two := ask(), ask()
	for name, tc := range map[string]struct {
		question string
		by       Party
		want     error
	}{
		"implementer":    {one, l.Implementer, ErrRefused},
		"user":           {one, user, ErrRefused},
		"unknown":        {NewID(), l.Designer, ErrNotFound},
		"not a question": {task.ID, l.Designer, ErrNotFound},
	} {
		if _, err := answer(tc.question, tc.by); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.AnswerQuestion(one, l.Server, l.Designer, " "); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty: %v", err)
	}
	// Nothing goes on past an open question, whatever the kind of the record.
	for _, d := range []Draft{
		{Kind: "status", State: StateAccepted},
		{Kind: KindTaskAnswer, State: StateAccepted, ReplyTo: one},
	} {
		d.Link, d.Task, d.From, d.To = l.ID, task.ID, l.Designer, l.Implementer
		if _, err := s.Append(d, nil); !errors.Is(err, ErrConflict) {
			t.Errorf("%s: %v", d.Kind, err)
		}
	}
	want("asked twice", StateWaitingAnswer, 2)
	if _, err := answer(two, l.Designer); err != nil {
		t.Fatal(err)
	}
	want("one answer", StateWaitingAnswer, 1)
	if _, err := answer(two, l.Designer); !errors.Is(err, ErrConflict) {
		t.Errorf("answered twice: %v", err)
	}
	if _, err := answer(one, l.Designer); err != nil {
		t.Fatal(err)
	}
	want("all answers", StateAccepted, 0)
	if q := mustState(t, s).Questions(task.ID); len(q) != 2 || q[0].Answer == nil || q[0].Answer.Text != "답\n" || q[1].Answer.By != RoleDesigner {
		t.Errorf("got %+v", q)
	}

	// All answers at once: each is stored, and the last one lets the task go on.
	var ids []string
	for range 5 {
		ids = append(ids, ask())
	}
	var wg sync.WaitGroup
	for _, id := range append(ids, ids...) { // each one twice
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := answer(id, l.Designer); err != nil && !errors.Is(err, ErrConflict) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	want("many answers", StateAccepted, 0)
	answers := 0
	for _, r := range mustState(t, s).Records {
		if r.Kind == KindTaskAnswer {
			answers++
		}
	}
	if answers != 7 {
		t.Errorf("%d answers", answers)
	}

	// A question stays open over an interruption, and over a new start.
	late := ask()
	enter(t, s, l, task.ID, StateInterrupted, l.Designer, l.Implementer)
	want("interrupted", StateInterrupted, 1)
	if _, err := accept(s, task.ID, l.Server, l.Implementer, in.Dir); err != nil {
		t.Fatal(err)
	}
	next := ask()
	if _, err := answer(next, l.Designer); err != nil {
		t.Fatal(err)
	}
	want("an older one is open", StateWaitingAnswer, 1)
	if _, err := answer(late, l.Designer); err != nil {
		t.Fatal(err)
	}
	want("none is open", StateAccepted, 0)
	ask()
	enter(t, s, l, task.ID, StateCancelRequested, l.Designer, l.Implementer)
	if _, err := answer(mustState(t, s).Questions(task.ID)[9].ID, l.Designer); !errors.Is(err, ErrConflict) {
		t.Errorf("a cancel was requested: %v", err)
	}
}
