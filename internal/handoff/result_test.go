package handoff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// filledForm is the form of a task with a summary.
func filledForm(t *testing.T, s *Store, task string) string {
	t.Helper()
	form, err := mustState(t, s).ResultForm(task)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Replace(form, "## Tests", "Parser added.\n\n## Tests", 1)
}

func submit(s *Store, l Link, by Party, task, dir, text string) (Result, Task, error) {
	return s.SubmitResult(context.Background(), SubmitInput{Task: task, Server: l.Server, By: by, Dir: dir, Text: text})
}

func TestSubmitAResult(t *testing.T) {
	s, l, in, task := sentDesign(t)
	form := filledForm(t, s, task.ID)
	refused := func(name string, by Party, dir, text string, want error) {
		t.Helper()
		if _, _, err := submit(s, l, by, task.ID, dir, text); !errors.Is(err, want) || strings.Contains(err.Error(), "Parser") {
			t.Errorf("%s: %v, want %v", name, err, want)
		}
	}
	refused("before the start", l.Implementer, in.Dir, form, ErrConflict)
	if _, err := accept(s, task.ID, l.Server, l.Implementer, in.Dir); err != nil {
		t.Fatal(err)
	}
	for _, by := range []Party{l.Designer, user, {ID: NewID(), Role: RoleImplementer}} {
		refused("by "+string(by.Role), by, in.Dir, form, ErrRefused)
	}
	refused("empty", l.Implementer, in.Dir, "", ErrInvalid)
	other := filepath.Join(t.TempDir(), "other")
	git(t, in.Dir, "worktree", "add", "-q", other)
	refused("another checkout", l.Implementer, other, form, ErrRefused)
	if got := mustState(t, s).Reviews(""); len(got) != 0 {
		t.Errorf("to review: %+v", got)
	}

	write(t, "x", in.Dir, "a")
	write(t, "x", in.Dir, "b")
	r, got, err := submit(s, l, l.Implementer, task.ID, in.Dir, form)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateSubmitted || r.Body != form || r.Summary != "Parser added." || r.Git.Commit != headOf(t, in.Dir) || r.By.ID != l.Implementer.ID {
		t.Errorf("got %+v", r)
	}
	sameList(t, "changed", r.Files.Changed, "added a u", "added b u OUT")
	refused("again", l.Implementer, in.Dir, form, ErrConflict)

	st := mustState(t, s)
	if all := st.Results(task.ID); len(all) != 1 || !reflect.DeepEqual(all[0], r) {
		t.Errorf("read again: %+v", all)
	}
	for who, want := range map[string]int{l.Designer.ID: 1, "": 1, l.Implementer.ID: 0} {
		if all := st.Reviews(who); len(all) != want || want == 1 && all[0].Submitted.ID != r.ID {
			t.Errorf("%q reviews %+v", who, all)
		}
	}
	enter(t, s, l, task.ID, StateChangesRequested, l.Designer, l.Implementer)
	if all := mustState(t, s).Reviews(l.Designer.ID); len(all) != 0 {
		t.Errorf("after the review: %+v", all)
	}
	second, _, err := submit(s, l, l.Implementer, task.ID, in.Dir, form)
	if err != nil {
		t.Fatal(err)
	}
	if all := mustState(t, s).Reviews(l.Designer.ID); len(all) != 1 || all[0].Submitted.ID != second.ID {
		t.Errorf("submitted again: %+v", all)
	}
	enter(t, s, l, task.ID, StateCancelRequested, l.Designer, l.Implementer)
	refused("after a cancel request", l.Implementer, in.Dir, form, ErrConflict)
	enter(t, s, l, task.ID, StateCancelled, l.Implementer, l.Designer)
	refused("after the cancellation", l.Implementer, in.Dir, form, ErrConflict)

	// The rules hold for the log too, whoever wrote it.
	s, l, _, task = startedTask(t)
	for _, d := range []Draft{
		{Kind: KindTaskSubmit, Link: l.ID, Task: task.ID, From: l.Implementer, To: l.Designer},
		{Kind: KindTaskSubmit, Link: l.ID, Task: task.ID, State: StateSubmitted, From: l.Designer, To: l.Implementer},
	} {
		if _, err := s.Append(d, nil); !errors.Is(err, ErrRefused) {
			t.Errorf("%+v: %v", d, err)
		}
	}
}

func TestSubmitTwiceAtOnce(t *testing.T) {
	s, l, in, task := startedTask(t)
	form := filledForm(t, s, task.ID)
	errs := make([]error, 6)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, errs[i] = submit(s, l, l.Implementer, task.ID, in.Dir, form)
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
	if n := len(mustState(t, s).Results(task.ID)); won != 1 || n != 1 {
		t.Errorf("%d won, %d results", won, n)
	}
}

// What was done before an interruption belongs to the task.
func TestResultAfterAnInterruption(t *testing.T) {
	s, l, in, task := startedTask(t)
	write(t, "x", in.Dir, "a")
	enter(t, s, l, task.ID, StateInterrupted, l.Implementer, l.Designer)
	if _, err := accept(s, task.ID, l.Server, l.Implementer, in.Dir); err != nil {
		t.Fatal(err)
	}
	r, _, err := submit(s, l, l.Implementer, task.ID, in.Dir, filledForm(t, s, task.ID))
	if err != nil {
		t.Fatal(err)
	}
	sameList(t, "changed", r.Files.Changed, "added a u")

	// In another checkout the comparison starts there.
	enter(t, s, l, task.ID, StateChangesRequested, l.Designer, l.Implementer)
	enter(t, s, l, task.ID, StateInterrupted, l.Implementer, l.Designer)
	other := filepath.Join(t.TempDir(), "other")
	git(t, in.Dir, "worktree", "add", "-q", other)
	write(t, "x", other, "old")
	if _, err := accept(s, task.ID, l.Server, l.Implementer, other); err != nil {
		t.Fatal(err)
	}
	write(t, "x", other, "new")
	if r, _, err = submit(s, l, l.Implementer, task.ID, other, filledForm(t, s, task.ID)); err != nil {
		t.Fatal(err)
	}
	sameList(t, "changed", r.Files.Changed, "added new u OUT")
	sameList(t, "earlier", r.Files.Earlier, "untracked old u before")
}

func TestResultWithTooManyFiles(t *testing.T) {
	s, l, in, task := startedTask(t)
	const n = 2000
	for i := range n {
		write(t, "x", in.Dir, "a", fmt.Sprintf("%04d-%s", i, strings.Repeat("n", 100)))
	}
	write(t, "x", in.Dir, "z")
	r, _, err := submit(s, l, l.Implementer, task.ID, in.Dir, filledForm(t, s, task.ID)+strings.Repeat("\n", maxForm/2))
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(r.resultData)
	if f := r.Files; err != nil || len(data) > MaxData || f.NotListed == 0 || len(f.Changed)+f.NotListed != n+1 || f.Outside != 1 || f.Changed[0].Path != "z" {
		t.Errorf("%d listed, %d not, %d bytes, first %+v", len(f.Changed), f.NotListed, len(data), f.Changed[0])
	}
}
